package main

// Go 重写 crates/yanban-core/src/update/client.rs（B 类：旧签名通道客户端余部）。
//
// Rust 文件头自述定位：legacy signed-channel updater，桌面壳实际走
// auto::AutoUpdater（Go 侧对应 wails_update_online.go + wails_update_wire.go
// 已接线）；本文件保留其确定性本地演练 harness 与历史 API 语义，状态机、
// state.json 落盘形状、检查/下载/断点续传/回滚拒绝规则与错误文案逐条对齐。
// 生产流量只许官方 GitHub Release 端点；回环 HTTP 清单仅供本地演练
// （serve-local，见 wails_release_tools.go）。
//
// 差异（如实标注）：
//   - async/await 改同步阻塞调用（调用方自行放 goroutine）；busy 互斥、
//     阶段推进与落盘时机与 Rust 版一致。
//   - reqwest 重定向策略用 http.Client.CheckRedirect 等价实现：仅钉住的
//     官方 GitHub 起点可重定向、目标只许 github.com / api.github.com /
//     *.githubusercontent.com 的 HTTPS 且无 userinfo/fragment，最多 6 跳。
//   - 网络错误分类（classify_net）按 Go 错误类型近似映射超时/连接/重定向。
//   - UPDATE_CHANNEL 编译期常量改常量 "stable"（与 version.json channel
//     一致；version.json 解析校验见 wails_release_smalltools.go 的
//     expertPackParseVersionJSON，build.rs 等价路径）。
//   - validated_artifact 中 Rust 源码有一处 mojibake（"点重��继续下载"），
//     这里按原意写"点重试继续下载"。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// GitHub API endpoint used to resolve the current release's asset URLs when
// the `releases/latest/download/...` alias is not reachable directly.
const legacyUpdateGitHubAPIRelease = "https://api.github.com/repos/MrChen0210/yanban/releases/latest"
const legacyUpdateCheckAttempts = 3

var legacyUpdateCheckBackoffMs = [2]uint64{300, 800}

const legacyUpdateManifestMax = 256 * 1024
const legacyUpdateAPIMax = 512 * 1024

// legacyUpdateChannel 对齐 Rust crate::UPDATE_CHANNEL（build.rs 由
// version.json channel 注入；当前 version.json 为 stable）。
const legacyUpdateChannel = "stable"

func legacyUpdateIsProduction(rawURL string) bool {
	return updateProtocolValidateProductionURL(rawURL) == nil
}

var errLegacyUpdateRedirect = errors.New("禁止的更新重定向")

func legacyUpdateClassifyNet(err error) string {
	if errors.Is(err, errLegacyUpdateRedirect) {
		return "重定向被拒绝"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "连接超时"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "连接超时"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return "无法建立连接"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "无法建立连接"
	}
	return "网络错误"
}

// legacyUpdatePhase 对齐 Rust Phase（serde snake_case）。
type legacyUpdatePhase string

const (
	legacyPhaseIdle           legacyUpdatePhase = "idle"
	legacyPhaseChecking       legacyUpdatePhase = "checking"
	legacyPhaseLatest         legacyUpdatePhase = "latest"
	legacyPhaseAvailable      legacyUpdatePhase = "available"
	legacyPhaseDownloading    legacyUpdatePhase = "downloading"
	legacyPhaseVerifying      legacyUpdatePhase = "verifying"
	legacyPhasePendingRestart legacyUpdatePhase = "pending_restart"
	legacyPhasePendingSystem  legacyUpdatePhase = "pending_system"
	legacyPhaseInstalling     legacyUpdatePhase = "installing"
	legacyPhasePostRestart    legacyUpdatePhase = "post_restart"
	legacyPhaseComplete       legacyUpdatePhase = "complete"
	legacyPhaseRollingBack    legacyUpdatePhase = "rolling_back"
	legacyPhaseRolledBack     legacyUpdatePhase = "rolled_back"
	legacyPhaseFailed         legacyUpdatePhase = "failed"
)

// legacyUpdateStatus 对齐 Rust Status 的 JSON 形状（state.json 可互读）。
type legacyUpdateStatus struct {
	CurrentVersion   string            `json:"current_version"`
	Channel          string            `json:"channel"`
	Platform         string            `json:"platform"`
	Phase            legacyUpdatePhase `json:"phase"`
	AvailableVersion *string           `json:"available_version"`
	Downloaded       uint64            `json:"downloaded"`
	Total            uint64            `json:"total"`
	Retries          uint32            `json:"retries"`
	ReleaseNotes     string            `json:"release_notes"`
	Error            *string           `json:"error"`
	Automatic        bool              `json:"automatic"`
	Preview          bool              `json:"preview"`
}

// legacyUpdateConfig 对齐 Rust Config（deny_unknown_fields）。
type legacyUpdateConfig struct {
	Endpoint string              `json:"endpoint"`
	Trust    updateProtocolTrust `json:"trust"`
}

// legacyUpdateProductionConfig 对齐 Rust production_config()：生产信任根
// 三公钥已在 wails_update_wire.go 逐字复制自 client.rs，这里直接复用。
func legacyUpdateProductionConfig() legacyUpdateConfig {
	return legacyUpdateConfig{
		Endpoint: updateProtocolProductionEndpoint,
		Trust:    updateProductionTrust(),
	}
}

// legacyUpdateJournal 对齐 Rust Journal。
type legacyUpdateJournal struct {
	Status  legacyUpdateStatus     `json:"status"`
	Release *updateProtocolRelease `json:"release"`
}

// legacyUpdater 对齐 Rust Updater。
type legacyUpdater struct {
	Root   string
	Config *legacyUpdateConfig

	mu    sync.Mutex
	state legacyUpdateJournal
	busy  atomic.Bool

	// 测试注入点（Rust 版无此字段；默认 nil 时行为与 Rust 版一致）：
	// sleep 替代 tokio::time::sleep，nowMs 替代 now_ms()。
	sleep func(time.Duration)
	nowMs func() uint64
}

func (u *legacyUpdater) now() uint64 {
	if u.nowMs != nil {
		return u.nowMs()
	}
	return uint64(time.Now().UnixMilli())
}

func (u *legacyUpdater) sleepFor(d time.Duration) {
	if u.sleep != nil {
		u.sleep(d)
		return
	}
	time.Sleep(d)
}

// legacyUpdateOpen 对齐 Updater::open。
func legacyUpdateOpen(root string, config *legacyUpdateConfig, platform, current string, preview bool) (*legacyUpdater, error) {
	if _, err := updateProtocolParseVersion(current); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, errors.New("无法创建更新缓存")
	}
	if config != nil {
		if err := updateProtocolValidateChannelURL(config.Endpoint); err != nil {
			return nil, err
		}
		if _, err := updateProtocolUnhex(config.Trust.ReleasePublicKey, 32); err != nil {
			return nil, err
		}
		if _, err := updateProtocolUnhex(config.Trust.MusePublicKey, 32); err != nil {
			return nil, err
		}
	}
	statePath := filepath.Join(root, "state.json")
	var journal legacyUpdateJournal
	if _, err := os.Stat(statePath); err == nil {
		raw, err := os.ReadFile(statePath)
		if err != nil {
			return nil, errors.New("更新日志不可读")
		}
		if err := json.Unmarshal(raw, &journal); err != nil {
			return nil, errors.New("更新日志损坏，需修复")
		}
	} else {
		journal = legacyUpdateJournal{
			Status: legacyUpdateStatus{
				CurrentVersion: current,
				Channel:        legacyUpdateChannel,
				Platform:       platform,
				Phase:          legacyPhaseIdle,
				Automatic:      true,
				Preview:        preview,
			},
		}
	}
	if journal.Status.Platform != platform {
		return nil, errors.New("更新缓存平台不符")
	}
	updater := &legacyUpdater{Root: root, Config: config, state: journal}
	if journal.Status.Phase == legacyPhasePendingSystem &&
		journal.Status.AvailableVersion != nil &&
		*journal.Status.AvailableVersion == current {
		if journal.Release == nil {
			return nil, errors.New("安装记录缺失")
		}
		if config == nil {
			return nil, errors.New("安装信任根缺失")
		}
		trust := config.Trust
		if err := updateProtocolValidateRelease(journal.Release, &trust, updater.now(), false); err != nil {
			return nil, err
		}
		updater.state.Status.Phase = legacyPhaseComplete
	}
	updater.state.Status.CurrentVersion = current
	updater.state.Status.Automatic = config != nil
	updater.state.Status.Preview = preview
	switch updater.state.Status.Phase {
	case legacyPhaseChecking, legacyPhaseDownloading, legacyPhaseVerifying:
		updater.state.Status.Phase = legacyPhaseFailed
		msg := "上次检查 / 下载被中断，可断点重试"
		updater.state.Status.Error = &msg
	}
	// Pending binaries are always revalidated at install, including after process death.
	if err := updater.Change(func(*legacyUpdateJournal) {}); err != nil {
		return nil, err
	}
	return updater, nil
}

// Status 对齐 Updater::status。
func (u *legacyUpdater) Status() legacyUpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state.Status
}

// Journal 对齐 Updater::journal。
func (u *legacyUpdater) Journal() legacyUpdateJournal {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state
}

// Change 对齐 Updater::change：改状态并原子落盘 state.json。
func (u *legacyUpdater) Change(edit func(*legacyUpdateJournal)) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	edit(&u.state)
	return updateGateAtomicJSON(filepath.Join(u.Root, "state.json"), &u.state)
}

func (u *legacyUpdater) acquire() (func(), error) {
	if !u.busy.CompareAndSwap(false, true) {
		return nil, errors.New("更新正在进行")
	}
	return func() { u.busy.Store(false) }, nil
}

// Fail 对齐 Updater::fail。
func (u *legacyUpdater) Fail(message string) {
	_ = u.Change(func(j *legacyUpdateJournal) {
		j.Status.Phase = legacyPhaseFailed
		msg := message
		j.Status.Error = &msg
	})
}

// httpClient 对齐 Updater::http：无代理、重定向策略、5s 连接超时、
// 90s 总超时、yanban-updater/<version> UA。
func (u *legacyUpdater) httpClient() *http.Client {
	return &http.Client{
		Timeout: 90 * time.Second,
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, // no_proxy
			DialContext: (&net.Dialer{
				Timeout: 5 * time.Second,
			}).DialContext,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 6 {
				return fmt.Errorf("%w：重定向次数过多", errLegacyUpdateRedirect)
			}
			next := req.URL
			host := next.Hostname()
			allowedTarget := next.Scheme == "https" &&
				next.User == nil &&
				next.Fragment == "" && !strings.Contains(next.String(), "#") &&
				(host == "github.com" || host == "api.github.com" ||
					strings.HasSuffix(host, ".githubusercontent.com"))
			// Only the pinned official GitHub release origin may redirect,
			// and only to official GitHub HTTPS hosts. Local test channels
			// keep their no-redirect behaviour.
			pinnedOrigin := len(via) > 0 &&
				updateProtocolValidateProductionURL(via[0].URL.String()) == nil
			if allowedTarget && pinnedOrigin {
				return nil
			}
			return errLegacyUpdateRedirect
		},
	}
}

func (u *legacyUpdater) newRequest(ctx context.Context, rawURL, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "yanban-updater/"+currentVersion())
	return req, nil
}

// fetchBytes 对齐 fetch_bytes：有界读取响应体。
func (u *legacyUpdater) fetchBytes(rawURL string, secs uint64, accept string, max int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	req, err := u.newRequest(ctx, rawURL, accept)
	if err != nil {
		return nil, errors.New(legacyUpdateClassifyNet(err))
	}
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return nil, errors.New(legacyUpdateClassifyNet(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body []byte
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if len(body)+n > max {
				return nil, errors.New("响应过大")
			}
			body = append(body, buf[:n]...)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, errors.New("读取中断")
		}
	}
	return body, nil
}

// resolveAssetViaAPI 对齐 resolve_asset_via_api。
func (u *legacyUpdater) resolveAssetViaAPI() (string, error) {
	body, err := u.fetchBytes(legacyUpdateGitHubAPIRelease, 12, "application/vnd.github+json", legacyUpdateAPIMax)
	if err != nil {
		return "", err
	}
	var value struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &value); err != nil {
		return "", errors.New("GitHub API 响应非 JSON")
	}
	assetURL := ""
	for _, asset := range value.Assets {
		if asset.Name == "update-stable.json" && asset.BrowserDownloadURL != "" {
			assetURL = asset.BrowserDownloadURL
			break
		}
	}
	if assetURL == "" {
		return "", errors.New("GitHub API 未找到 update-stable.json 资产")
	}
	if !legacyUpdateIsProduction(assetURL) {
		return "", errors.New("GitHub API 资产地址非受信来源")
	}
	return assetURL, nil
}

// fetchManifest 对齐 fetch_manifest：直连优先，生产通道失败后经 GitHub
// API 解析资产地址；每条传输有界重试（300/800ms 退避）。
func (u *legacyUpdater) fetchManifest(endpoint string) ([]byte, error) {
	production := legacyUpdateIsProduction(endpoint)
	accept := "application/octet-stream, application/json"
	var errs []string
	for attempt := 0; attempt < legacyUpdateCheckAttempts; attempt++ {
		body, err := u.fetchBytes(endpoint, 15, accept, legacyUpdateManifestMax)
		if err == nil {
			return body, nil
		}
		errs = append(errs, fmt.Sprintf("直连 [%s]：%s", endpoint, err))
		if production {
			apiURL, apiErr := u.resolveAssetViaAPI()
			if apiErr != nil {
				errs = append(errs, fmt.Sprintf("GitHub API 解析：%s", apiErr))
			} else if body, err := u.fetchBytes(apiURL, 15, accept, legacyUpdateManifestMax); err == nil {
				return body, nil
			} else {
				errs = append(errs, fmt.Sprintf("GitHub API 资产 [%s]：%s", apiURL, err))
			}
		}
		if attempt+1 < legacyUpdateCheckAttempts {
			u.sleepFor(time.Duration(legacyUpdateCheckBackoffMs[attempt]) * time.Millisecond)
		}
	}
	return nil, fmt.Errorf("更新通道连接失败（已尝试 %d 次官方地址）：%s",
		legacyUpdateCheckAttempts, strings.Join(errs, "；"))
}

// Check 对齐 Updater::check。
func (u *legacyUpdater) Check() (legacyUpdateStatus, error) {
	release, err := u.acquire()
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	defer release()
	switch u.Status().Phase {
	case legacyPhaseInstalling, legacyPhasePostRestart, legacyPhasePendingRestart, legacyPhasePendingSystem:
		return u.Status(), nil
	}
	if err := u.Change(func(j *legacyUpdateJournal) {
		j.Status.Phase = legacyPhaseChecking
		j.Status.Error = nil
	}); err != nil {
		return legacyUpdateStatus{}, err
	}
	status, err := u.checkInner()
	if err != nil {
		u.Fail(err.Error())
	}
	return status, err
}

func (u *legacyUpdater) checkInner() (legacyUpdateStatus, error) {
	if u.Config == nil {
		return legacyUpdateStatus{}, errors.New("尚未配置经过 Muse 验证的更新通道")
	}
	config := u.Config
	body, err := u.fetchManifest(config.Endpoint)
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	release, err := decodeUpdateProtocolRelease(body)
	if err != nil {
		return legacyUpdateStatus{}, errors.New("更新清单格式 / Muse 证明缺失")
	}
	trust := config.Trust
	if err := updateProtocolValidateRelease(&release, &trust, u.now(), false); err != nil {
		return legacyUpdateStatus{}, err
	}
	if err := u.RejectFailedRelease(&release); err != nil {
		return legacyUpdateStatus{}, err
	}
	current := u.Status().CurrentVersion
	currentVer, err := updateProtocolParseVersion(current)
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	minVer, err := updateProtocolParseVersion(release.Manifest.Payload.MinCompatibleVersion)
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	if currentVer.cmp(minVer) < 0 {
		return legacyUpdateStatus{}, errors.New("当前版本低于最低兼容版本，请先安装兼容版本")
	}
	isNew, err := updateProtocolNewer(release.Manifest.Payload.Version, current)
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	err = u.Change(func(j *legacyUpdateJournal) {
		if j.Release == nil || j.Release.Manifest.Signature != release.Manifest.Signature {
			j.Status.Downloaded = 0
			j.Status.Retries = 0
		}
		if isNew {
			j.Status.Phase = legacyPhaseAvailable
			version := release.Manifest.Payload.Version
			j.Status.AvailableVersion = &version
		} else {
			j.Status.Phase = legacyPhaseLatest
			j.Status.AvailableVersion = nil
		}
		if artifact, ok := release.Manifest.Payload.Artifacts[j.Status.Platform]; ok {
			j.Status.Total = artifact.Size
		} else {
			j.Status.Total = 0
		}
		j.Status.ReleaseNotes = release.Manifest.Payload.ReleaseNotes
		rel := release
		j.Release = &rel
	})
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	return u.Status(), nil
}

// ArtifactPath 对齐 Updater::artifact_path。
func (u *legacyUpdater) ArtifactPath() (string, error) {
	j := u.Journal()
	if j.Release == nil {
		return "", errors.New("尚无候选更新")
	}
	artifact, ok := j.Release.Manifest.Payload.Artifacts[j.Status.Platform]
	if !ok {
		return "", errors.New("平台缺包")
	}
	return filepath.Join(u.Root, artifact.SHA256+".part"), nil
}

// ValidatedArtifact 对齐 Updater::validated_artifact。
func (u *legacyUpdater) ValidatedArtifact() (*updateProtocolRelease, string, error) {
	j := u.Journal()
	if j.Release == nil {
		return nil, "", errors.New("没有待安装更新")
	}
	release := j.Release
	if err := u.RejectFailedRelease(release); err != nil {
		return nil, "", err
	}
	if u.Config == nil {
		return nil, "", errors.New("更新通道未配置")
	}
	trust := u.Config.Trust
	if err := updateProtocolValidateRelease(release, &trust, u.now(), false); err != nil {
		return nil, "", err
	}
	current := u.Status().CurrentVersion
	if _, err := updateProtocolParseVersion(current); err != nil {
		return nil, "", err
	}
	currentVer, _ := updateProtocolParseVersion(current)
	minVer, err := updateProtocolParseVersion(release.Manifest.Payload.MinCompatibleVersion)
	if err != nil {
		return nil, "", err
	}
	newer, err := updateProtocolNewer(release.Manifest.Payload.Version, current)
	if err != nil {
		return nil, "", err
	}
	if currentVer.cmp(minVer) < 0 || !newer {
		return nil, "", errors.New("待安装版本已失效，请重新检查更新")
	}
	platform := u.Status().Platform
	finalPath := filepath.Join(u.Root, "setup.exe")
	if info, err := os.Stat(finalPath); err == nil && !info.IsDir() {
		if updateProtocolVerifyArtifact(&release.Manifest.Payload, platform, finalPath, &trust) == nil {
			return release, finalPath, nil
		}
		_ = os.Remove(finalPath)
	}
	part, err := u.ArtifactPath()
	if err != nil {
		return nil, "", err
	}
	if info, err := os.Stat(part); err != nil || info.IsDir() {
		return nil, "", errors.New("安装包尚未下载完成，点重试继续下载")
	}
	if err := updateProtocolVerifyArtifact(&release.Manifest.Payload, platform, part, &trust); err != nil {
		return nil, "", err
	}
	if _, err := os.Stat(finalPath); err == nil {
		if err := os.Remove(finalPath); err != nil {
			return nil, "", errors.New("旧安装包无法替换，点重试继续")
		}
	}
	if err := os.Rename(part, finalPath); err != nil {
		return nil, "", errors.New("安装包改名失败，点重试继续")
	}
	return release, finalPath, nil
}

// Download 对齐 Updater::download。
func (u *legacyUpdater) Download() (legacyUpdateStatus, error) {
	release, err := u.acquire()
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	defer release()
	status, err := u.downloadInner()
	if err != nil {
		u.Fail(err.Error())
	}
	return status, err
}

func (u *legacyUpdater) downloadInner() (legacyUpdateStatus, error) {
	j := u.Journal()
	if j.Release == nil {
		return legacyUpdateStatus{}, errors.New("请先检查更新")
	}
	release := j.Release
	if err := u.RejectFailedRelease(release); err != nil {
		return legacyUpdateStatus{}, err
	}
	if u.Config == nil {
		return legacyUpdateStatus{}, errors.New("更新通道未配置")
	}
	config := u.Config
	trust := config.Trust
	if err := updateProtocolValidateRelease(release, &trust, u.now(), false); err != nil {
		return legacyUpdateStatus{}, err
	}
	newer, err := updateProtocolNewer(release.Manifest.Payload.Version, u.Status().CurrentVersion)
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	if !newer {
		return legacyUpdateStatus{}, errors.New("已是最新版本")
	}
	artifact, ok := release.Manifest.Payload.Artifacts[u.Status().Platform]
	if !ok {
		return legacyUpdateStatus{}, errors.New("平台缺包")
	}
	path, err := u.ArtifactPath()
	if err != nil {
		return legacyUpdateStatus{}, err
	}
	if err := u.Change(func(j *legacyUpdateJournal) {
		j.Status.Phase = legacyPhaseDownloading
		j.Status.Error = nil
	}); err != nil {
		return legacyUpdateStatus{}, err
	}
	// Artifacts are downloaded only from the official release URL in the
	// signed manifest. Signature and SHA-256 are checked below.
	production := legacyUpdateIsProduction(artifact.URL)
	last := ""
	var attempt uint32
	for retry := 0; retry < 3; retry++ {
		retries := attempt
		if err := u.Change(func(j *legacyUpdateJournal) { j.Status.Retries = retries }); err != nil {
			return legacyUpdateStatus{}, err
		}
		if err := u.downloadAttempt(&artifact, path, artifact.URL); err == nil {
			last = ""
			break
		} else {
			last = fmt.Sprintf("%s：%s", artifact.URL, err)
			attempt++
			if retry < 2 {
				var delay uint64
				if production {
					delay = [2]uint64{300, 800}[retry]
				} else {
					delay = 250 * uint64(retry+1)
				}
				u.sleepFor(time.Duration(delay) * time.Millisecond)
			}
		}
	}
	if last != "" {
		return legacyUpdateStatus{}, errors.New(last)
	}
	if err := u.Change(func(j *legacyUpdateJournal) { j.Status.Phase = legacyPhaseVerifying }); err != nil {
		return legacyUpdateStatus{}, err
	}
	if err := updateProtocolVerifyArtifact(&release.Manifest.Payload, u.Status().Platform, path, &trust); err != nil {
		_ = os.Remove(path)
		return legacyUpdateStatus{}, err
	}
	if err := u.Change(func(j *legacyUpdateJournal) { j.Status.Phase = legacyPhasePendingRestart }); err != nil {
		return legacyUpdateStatus{}, err
	}
	return u.Status(), nil
}

// RejectFailedRelease 对齐 Updater::reject_failed_release。
func (u *legacyUpdater) RejectFailedRelease(release *updateProtocolRelease) error {
	marker := filepath.Join(u.Root, "rolled-back.json")
	if _, err := os.Stat(marker); err == nil {
		raw, err := os.ReadFile(marker)
		if err != nil {
			return errors.New("回滚拒绝记录不可读")
		}
		var value struct {
			FailedVersion *string `json:"failed_version"`
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			return errors.New("回滚拒绝记录损坏，需修复")
		}
		cached := u.Journal().Status.AvailableVersion
		version := release.Manifest.Payload.Version
		if (value.FailedVersion != nil && *value.FailedVersion == version) ||
			(value.FailedVersion == nil && cached != nil && *cached == version) {
			return errors.New("此版本曾重启验证失败，已停止更新；等待修复后的新版本和新 Muse 证明")
		}
	}
	return nil
}

// downloadAttempt 对齐 download_attempt：Range 断点续传，206 必须带精确
// Content-Range，200 则从头写，超过声明大小拒绝。
func (u *legacyUpdater) downloadAttempt(artifact *updateProtocolArtifact, path, rawURL string) error {
	var offset uint64
	if info, err := os.Stat(path); err == nil {
		offset = uint64(info.Size())
	}
	if offset > artifact.Size {
		if err := os.Remove(path); err != nil {
			return errors.New("缓存不可重置")
		}
		offset = 0
	}
	if offset == artifact.Size {
		return nil
	}
	req, err := u.newRequest(context.Background(), rawURL, "")
	if err != nil {
		return errors.New("下载连接失败 / 超时（保留断点）")
	}
	req.Header.Del("Accept")
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return errors.New("下载连接失败 / 超时（保留断点）")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPartialContent {
		expected := fmt.Sprintf("bytes %d-%d/%d", offset, artifact.Size-1, artifact.Size)
		if resp.Header.Get("Content-Range") != expected {
			return errors.New("下载断点 Content-Range 不匹配")
		}
	} else if resp.StatusCode == http.StatusOK {
		offset = 0
	} else {
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	file, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return errors.New("缓存不可写")
	}
	received := offset
	saved := offset
	buf := make([]byte, 64*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if received+uint64(n) > artifact.Size {
				_ = file.Close()
				return errors.New("下载超过声明大小")
			}
			if _, err := file.Write(buf[:n]); err != nil {
				_ = file.Close()
				return errors.New("下载写入失败")
			}
			received += uint64(n)
			if received-saved > 256*1024 || received == artifact.Size {
				progress := received
				if err := u.Change(func(j *legacyUpdateJournal) { j.Status.Downloaded = progress }); err != nil {
					_ = file.Close()
					return err
				}
				saved = received
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = file.Close()
			return errors.New("下载中断（保留断点，可重试）")
		}
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return errors.New("下载落盘失败")
	}
	if err := file.Close(); err != nil {
		return errors.New("下载落盘失败")
	}
	if received != artifact.Size {
		return errors.New("下载不完整（保留断点，可重试）")
	}
	return nil
}

// decodeLegacyUpdateConfig 严格解码 Config（deny_unknown_fields 等价）。
func decodeLegacyUpdateConfig(raw []byte) (legacyUpdateConfig, error) {
	var config legacyUpdateConfig
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil {
		return config, err
	}
	return config, nil
}
