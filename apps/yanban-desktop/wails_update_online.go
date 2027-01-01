package main

// 在线升级最小真链路（P0-2）：
//   检查更新 -> 下载 GitHub Release 的 setup 并验 SHA-256 -> 点击安装后
//   静默运行 setup（--silent-update）自动关旧版、覆盖安装、自动重启。
// 前端只经 POST /migration/update 驱动，状态字段与旧 task15 渲染一致。
//
// 检查源：官方仓库 latest release 的 update-stable.json（发版时随
// setup 一起上传，内含 setup 的文件名/大小/SHA-256）。只接受官方
// github.com/MrChen0210/yanban 地址；下载重定向只许 GitHub 资产域名
// （releaseAssetRedirect）。哈希与清单不一致一律拒绝安装、保留旧版。
// 测试钩子：环境变量 YANBAN_UPDATE_MANIFEST_URL 只许指向本机回环
// 地址（127.0.0.1/localhost），供服务器上真测旧版升级，不放宽公网来源。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
)

const officialUpdateManifestURL = "https://github.com/" + yanbanReleaseRepo + "/releases/latest/download/update-stable.json"

type onlineReleaseNotes struct {
	New      []string `json:"new,omitempty"`
	Improved []string `json:"improved,omitempty"`
	Fixed    []string `json:"fixed,omitempty"`
}

type onlineUpdateManifest struct {
	SchemaVersion int                `json:"schema_version"`
	Version       string             `json:"version"`
	PublishedAt   string             `json:"published_at,omitempty"`
	ReleaseNotes  onlineReleaseNotes `json:"release_notes,omitempty"`
	FullChangelog string             `json:"full_changelog_url,omitempty"`
	Windows       struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
		// Delta 差分补丁（可选）：以已装主程序 exe 为基线打补丁得到新版
		// 主程序，体积远小于全量 setup。基线哈希不符/补丁校验失败时
		// 自动回退全量 setup 下载，绝不装半成品。
		Delta *onlineDelta `json:"delta,omitempty"`
	} `json:"windows"`
}

type onlineDelta struct {
	FromVersion  string `json:"from_version"`
	BaseSHA256   string `json:"base_sha256"` // 已装 yanban-desktop.exe 哈希
	Name         string `json:"name"`        // yanban-<from>-to-<to>.delta
	URL          string `json:"url"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`        // 补丁文件哈希
	TargetSize   int64  `json:"target_size"`   // 打补丁后新主程序大小
	TargetSHA256 string `json:"target_sha256"` // 打补丁后新主程序哈希
}

type onlineUpdateStatus struct {
	CurrentVersion   string              `json:"current_version"`
	Channel          string              `json:"channel"`
	Phase            string              `json:"phase"` // idle|checking|latest|available|downloading|verifying|pending_restart|installing|failed
	AvailableVersion string              `json:"available_version,omitempty"`
	Downloaded       int64               `json:"downloaded"`
	Total            int64               `json:"total"`
	Speed            int64               `json:"speed"`     // 当前下载速度（字节/秒，BATCH7）
	Resumable        bool                `json:"resumable"` // 是否存在可续传的 .part（BATCH7）
	ErrorCode        string              `json:"error_code,omitempty"`
	Error            string              `json:"error,omitempty"`
	ErrorKind        string              `json:"error_kind,omitempty"`
	DownloadMode     string              `json:"download_mode,omitempty"`         // delta|full
	DeltaFallback    string              `json:"delta_fallback_reason,omitempty"` // 差分不适用/失败回退全量原因
	ReleaseNotes     *onlineReleaseNotes `json:"release_notes,omitempty"`
	PublishedAt      string              `json:"published_at,omitempty"`
	FullChangelogURL string              `json:"full_changelog_url,omitempty"`
	WhatsNew         *whatsNewPayload    `json:"whats_new,omitempty"`
	LastResult       *updateResultFile   `json:"last_result,omitempty"`
	// BATCH10: 安装阶段事务状态（来自 updates/install-journal.json，真实落盘可查）。
	InstallStage          string `json:"install_stage,omitempty"`
	InstallRolledBack     bool   `json:"install_rolled_back"`
	InstallErrorCode      string `json:"install_error_code,omitempty"`
	InstallBackupDir      string `json:"install_backup_dir,omitempty"`
	InstallManualNextStep string `json:"install_manual_next_step,omitempty"`
	InstallLockBusy       bool   `json:"install_lock_busy"`
}

type whatsNewPayload struct {
	Version          string             `json:"version"`
	PublishedAt      string             `json:"published_at,omitempty"`
	Notes            onlineReleaseNotes `json:"notes"`
	FullChangelogURL string             `json:"full_changelog_url,omitempty"`
}

// updateResultFile 与安装器 --silent-update 写回的 update-result.json 同构。
type updateResultFile struct {
	Status   string `json:"status"` // ok | failed
	Version  string `json:"version,omitempty"`
	Previous string `json:"previous_version,omitempty"`
	Reason   string `json:"reason,omitempty"`
	At       string `json:"at,omitempty"`
}

type onlineUpdater struct {
	mu       sync.Mutex
	stateDir string // 应用状态目录（updates 子目录放下载与结果）
	network  *http.Client
	// 可注入以便测试；默认走真实环境。
	manifestURL func() string
	executable  func() (string, error)
	// BATCH12: 更新清单检查幂等 GET 有界重试（默认最多 3 次、200ms 起始退避；测试可缩短）。
	checkMaxAttempts  int
	checkRetryBackoff time.Duration
	launchSetup       func(setupPath string, args []string, elevate bool) error
	isElevated        func() bool
	currentVer        func() string
	freeSpace         func(dir string) (int64, error)
	phase             string
	manifest          *onlineUpdateManifest
	downloaded        int64
	total             int64
	speed             int64
	resumable         bool
	errText           string
	errKind           string
	errCode           string
	setupPath         string
	deltaMode         bool // setupPath 是差分得到的新主程序 exe，经 Uninstall 核心覆盖
	downloadMode      string
	deltaFallback     string
	downloadCtx       context.Context
	downloadCancel    context.CancelFunc
	cancelRequested   bool
	lastSampleAt      time.Time
	lastSampleBytes   int64
	busy              bool
	whatsNewSeen      bool // 本进程已决定过 whats_new，避免每次轮询重复算
	whatsNew          *whatsNewPayload
}

func newOnlineUpdater(stateDir string) *onlineUpdater {
	return &onlineUpdater{
		stateDir:    stateDir,
		manifestURL: updateManifestURLFromEnv,
		executable:  os.Executable,
		launchSetup: platformLaunchSetup,
		isElevated:  platformIsElevated,
		currentVer:  currentVersion,
		freeSpace:   updatePlatformFreeSpace,
		phase:       "idle",
	}
}

func (u *onlineUpdater) updatesDir() string { return filepath.Join(u.stateDir, "updates") }
func (u *onlineUpdater) resultPath() string {
	return filepath.Join(u.updatesDir(), "update-result.json")
}

func updateManifestURLFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("YANBAN_UPDATE_MANIFEST_URL")); v != "" && isLoopbackURL(v) {
		return v
	}
	return officialUpdateManifestURL
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// validateOnlineManifest 校验检查清单：版本、资产名、官方地址、大小、哈希。
// loopbackTest 为真时资产地址只许回环（服务器真测），否则必须与官方
// Release 地址逐字一致，清单被篡改也指不到别处下载。
func validateOnlineManifest(m onlineUpdateManifest, loopbackTest bool) error {
	if m.SchemaVersion != 1 {
		return errors.New("更新信息版本不受支持，请稍后再试")
	}
	if _, _, err := parseVersionParts(m.Version); err != nil || strings.Contains(m.Version, "-") {
		return errors.New("更新信息里的版本号无法识别，已拒绝")
	}
	wantName := "yanban-" + m.Version + "-setup.exe"
	if m.Windows.Name != wantName {
		return errors.New("更新信息里的安装包名称不对，已拒绝")
	}
	if m.Windows.Size <= 0 || m.Windows.Size > updateMaxBytes {
		return errors.New("更新信息里的安装包大小不对，已拒绝")
	}
	if !validUpdateHash(strings.ToLower(m.Windows.SHA256)) {
		return errors.New("更新信息缺少安装包校验值，已拒绝")
	}
	if d := m.Windows.Delta; d != nil {
		wantDelta := "yanban-" + d.FromVersion + "-to-" + m.Version + ".delta"
		if d.Name != wantDelta || d.Size <= 0 || d.Size >= m.Windows.Size ||
			!validUpdateHash(strings.ToLower(d.SHA256)) ||
			!validUpdateHash(strings.ToLower(d.BaseSHA256)) ||
			!validUpdateHash(strings.ToLower(d.TargetSHA256)) ||
			d.TargetSize <= 0 || d.TargetSize > updateMaxBytes {
			return errors.New("更新信息里的差分补丁不对，已拒绝")
		}
		if loopbackTest {
			if !isLoopbackURL(d.URL) {
				return errors.New("测试差分地址不是本机地址，已拒绝")
			}
		} else {
			official, err := officialUpdateURL("v"+m.Version, d.Name)
			if err != nil || d.URL != official {
				return errors.New("差分补丁下载地址不是研伴官方地址，已拒绝")
			}
		}
	}
	if loopbackTest {
		if !isLoopbackURL(m.Windows.URL) {
			return errors.New("测试更新地址不是本机地址，已拒绝")
		}
		return nil
	}
	official, err := officialUpdateURL("v"+m.Version, m.Windows.Name)
	if err != nil || m.Windows.URL != official {
		return errors.New("更新信息里的下载地址不是研伴官方地址，已拒绝")
	}
	return nil
}

func (u *onlineUpdater) httpClient() *http.Client {
	c := http.Client{Timeout: 30 * time.Second}
	if u.network != nil {
		c = *u.network
	}
	if c.Timeout <= 0 {
		c.Timeout = 30 * time.Second
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("重定向次数过多")
		}
		// 回环测试地址允许在本机内跳转；公网只许 GitHub 官方域名。
		if isLoopbackURL(req.URL.String()) && isLoopbackURL(via[0].URL.String()) {
			return nil
		}
		host := req.URL.Hostname()
		if req.URL.Scheme == "https" && (host == "github.com" ||
			host == "release-assets.githubusercontent.com" ||
			host == "objects.githubusercontent.com") {
			return nil
		}
		return errors.New("更新地址跳转到了非官方域名，已拒绝")
	}
	return &c
}

func friendlyUpdateError(kind string, err error) string {
	switch kind {
	case "network":
		return "连不上更新服务器（断网或代理不可用），请检查网络后重试。旧版本可继续使用。"
	case "manifest_missing":
		return "暂时取不到更新信息，请稍后再试。旧版本可继续使用。"
	case "manifest_invalid":
		return err.Error()
	case "checksum_mismatch":
		return "下载的安装包校验没通过（可能下载损坏或上游内容不符），已隔离为 .bad-<时间戳> 并拒绝安装，旧版本未受影响。请重新下载。"
	case "disk_space_insufficient":
		return "磁盘可用空间不足，已取消下载预检。请清理系统盘空间后重试。"
	case "download_cancelled":
		return "下载已取消，已下载部分已保留，可再次下载续传。"
	case "download":
		return "下载更新失败：" + err.Error() + "。旧版本可继续使用，可稍后重试。"
	case "install":
		return err.Error()
	default:
		return err.Error()
	}
}

func (u *onlineUpdater) setFailedLocked(kind string, err error) {
	u.phase = "failed"
	u.errKind = kind
	u.errCode = kind
	u.errText = friendlyUpdateError(kind, err)
}

// fetchUpdateManifest 对幂等 GET 清单做有界重试：网络错误/读取失败或 429/5xx 可重试，
// 404/4xx 与 URL/清单内容错误不重试；返回实际 HTTP 尝试次数供账本记录 attempts/retries。
func (u *onlineUpdater) fetchUpdateManifest(ctx context.Context, manifestURL string) (raw []byte, attempts int, kind string, err error) {
	maxAttempts := u.checkMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	if maxAttempts > 5 {
		maxAttempts = 5
	}
	backoff := u.checkRetryBackoff
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	sleep := func(attempt int) bool {
		timer := time.NewTimer(backoff * time.Duration(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
			return true
		}
	}
	client := u.httpClient()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
		if rerr != nil {
			return nil, attempts, "manifest_invalid", errors.New("更新地址无效，已拒绝")
		}
		req.Header.Set("Accept", "application/json")
		attempts = attempt
		resp, doErr := client.Do(req)
		if doErr != nil {
			retryable := ctx.Err() == nil && !strings.Contains(doErr.Error(), "更新地址跳转到了非官方域名")
			if !retryable || attempt == maxAttempts {
				return nil, attempts, "network", doErr
			}
			if !sleep(attempt) {
				return nil, attempts, "network", ctx.Err()
			}
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			return nil, attempts, "manifest_missing", errors.New("not found")
		}
		if resp.StatusCode != http.StatusOK {
			retryable := browserRetryableStatus(resp.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			if !retryable || attempt == maxAttempts {
				return nil, attempts, "manifest_missing", fmt.Errorf("http %d", resp.StatusCode)
			}
			if !sleep(attempt) {
				return nil, attempts, "network", ctx.Err()
			}
			continue
		}
		raw, rerr = io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		_ = resp.Body.Close()
		if rerr != nil {
			if attempt < maxAttempts && ctx.Err() == nil && sleep(attempt) {
				continue
			}
			return nil, attempts, "network", rerr
		}
		return raw, attempts, "", nil
	}
	return nil, attempts, "network", errors.New("更新清单请求失败")
}

// check 拉取清单并与当前版本比较。同步执行（清单很小），失败写人话错误。
func (u *onlineUpdater) check(ctx context.Context) {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return
	}
	u.busy = true
	u.phase = "checking"
	u.errText, u.errKind, u.errCode = "", "", ""
	u.deltaFallback = ""
	u.downloadMode = ""
	u.mu.Unlock()
	attempts := 0
	startedAt := time.Now()
	defer func() {
		u.mu.Lock()
		phase, code, errText := u.phase, u.errCode, u.errText
		u.mu.Unlock()
		success := code == "" && phase != "failed"
		status, final := "failed", "failed"
		if success {
			status, final = "success", "success"
		}
		callLedgerRecord(u.stateDir, "update", "update", "", "update_check", "update_check",
			status, final, code, errText, startedAt, time.Now(), success, attempts > 0, attempts)
	}()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()

	manifestURL := u.manifestURL()
	raw, nAttempts, failKind, err := u.fetchUpdateManifest(ctx, manifestURL)
	attempts = nAttempts
	if err != nil {
		// 清单资产缺失时（1.3.28 发版漏传 update-stable.json）回退到
		// GitHub API 的 latest release：用资产 digest 作 SHA-256 构造清单，
		// 仍走 validateOnlineManifest 的官方地址校验，不放宽来源。
		if failKind == "manifest_missing" && !isLoopbackURL(manifestURL) {
			if m, ferr := u.fetchLatestReleaseManifest(ctx); ferr == nil {
				raw, _ = json.Marshal(m)
				err = nil
			} else {
				u.fail(failKind, err)
				return
			}
		} else {
			u.fail(failKind, err)
			return
		}
	}
	// 签名形态清单（manifest+proof）先用生产信任根验签再转换，
	// 验不过拒绝且不降级；简单清单维持原解析（wails_update_wire.go）。
	m, perr := parseOnlineManifestBytes(raw, isLoopbackURL(manifestURL), uint64(time.Now().UnixMilli()))
	if perr != nil {
		u.fail("manifest_invalid", perr)
		return
	}
	if err := validateOnlineManifest(m, isLoopbackURL(manifestURL)); err != nil {
		u.fail("manifest_invalid", err)
		return
	}
	cmp, err := compareVersions(m.Version, u.currentVer())
	if err != nil {
		u.fail("manifest_invalid", errors.New("当前版本号无法识别，无法判断更新"))
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.manifest = &m
	u.total = m.Windows.Size
	if cmp <= 0 {
		u.phase = "latest"
		u.downloaded = 0
		u.resumable = false
		u.speed = 0
		u.errText, u.errKind, u.errCode = "", "", ""
		u.deltaFallback, u.downloadMode = "", ""
		// 已是最新：顺手清掉过期的待装包记录，避免误装旧包。
		u.setupPath = ""
		return
	}
	// 若该版本安装包此前已下载校验过，直接进入待重启，不重复下载。
	if path := u.verifiedSetupPath(m); path != "" {
		u.setupPath = path
		u.downloaded = m.Windows.Size
		u.resumable = false
		u.speed = 0
		u.phase = "pending_restart"
		return
	}
	// 若已有合法的 .part（取消/中断保留），如实标记可续传。
	part := filepath.Join(u.updatesDir(), m.Windows.Name+".part")
	u.resumable = false
	if info, e := os.Stat(part); e == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() < m.Windows.Size {
		u.resumable = true
	}
	u.phase = "available"
	u.downloaded = 0
	u.setupPath = ""
	u.speed = 0
}

func (u *onlineUpdater) fail(kind string, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.setFailedLocked(kind, err)
}

func (u *onlineUpdater) verifiedSetupPath(m onlineUpdateManifest) string {
	path := filepath.Join(u.updatesDir(), m.Windows.Name)
	if err := verifyStagedFile(updateBlob{Asset: m.Windows.Name, SHA256: m.Windows.SHA256, Bytes: m.Windows.Size}, path); err != nil {
		return ""
	}
	return path
}

// download 异步下载 setup 并验 SHA-256；进度经 status 轮询。
// 同一时刻只允许一个下载任务（busy/phase 在锁内原子占位）；并发重复触发由
// startDownload 返回 already=true 合并到现有任务。
func (u *onlineUpdater) download() {
	_, _, _ = u.startDownload()
}

func (u *onlineUpdater) startDownload() (started bool, already bool, err error) {
	u.mu.Lock()
	if u.phase == "downloading" || u.phase == "verifying" {
		u.mu.Unlock()
		return false, true, nil
	}
	if u.busy {
		u.mu.Unlock()
		return false, false, errors.New("更新正在处理中，请稍后再试")
	}
	if u.manifest == nil {
		u.mu.Unlock()
		return false, false, errors.New("没有可用更新清单，请先调用 update_check")
	}
	m := *u.manifest
	if cmp, err := compareVersions(m.Version, u.currentVer()); err != nil || cmp <= 0 {
		u.mu.Unlock()
		return false, false, errors.New("更新清单版本不高于当前版本，没有可下载的更新")
	}
	u.busy = true
	u.phase = "downloading"
	u.errText, u.errKind, u.errCode = "", "", ""
	u.deltaFallback, u.downloadMode = "", ""
	u.total = m.Windows.Size
	u.downloaded = 0
	u.speed = 0
	u.cancelRequested = false
	u.lastSampleAt = time.Time{}
	u.lastSampleBytes = 0
	u.setupPath = ""
	u.deltaMode = false
	part := filepath.Join(u.updatesDir(), m.Windows.Name+".part")
	u.resumable = false
	if info, e := os.Stat(part); e == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() < m.Windows.Size {
		u.resumable = true
	}
	baseCtx, timeoutCancel := context.WithTimeout(context.Background(), 15*time.Minute)
	ctx, cancel := context.WithCancel(baseCtx)
	u.downloadCtx = ctx
	u.downloadCancel = func() {
		cancel()
		timeoutCancel()
	}
	u.mu.Unlock()
	go u.runDownload(ctx, m, cancel, timeoutCancel)
	return true, false, nil
}

func (u *onlineUpdater) runDownload(ctx context.Context, m onlineUpdateManifest, cancels ...context.CancelFunc) {
	startedAt := time.Now()
	u.runDownloadInner(ctx, m, cancels...)
	u.mu.Lock()
	phase, code, errText, setup := u.phase, u.errCode, u.errText, u.setupPath
	u.mu.Unlock()
	success := phase == "pending_restart" && setup != "" && code == ""
	status, final := "failed", "failed"
	switch {
	case success:
		status, final = "success", "success"
	case code == "download_cancelled":
		status, final = "cancelled", "cancelled"
	}
	upstream := code != "disk_space_insufficient"
	callLedgerRecord(u.stateDir, "update", "update", "", "update_download", "update_download",
		status, final, code, errText, startedAt, time.Now(), success, upstream, 1)
}

func (u *onlineUpdater) runDownloadInner(ctx context.Context, m onlineUpdateManifest, cancels ...context.CancelFunc) {
	defer func() {
		for _, c := range cancels {
			c()
		}
		u.mu.Lock()
		u.busy = false
		u.downloadCtx = nil
		u.downloadCancel = nil
		u.speed = 0
		u.mu.Unlock()
	}()
	path, deltaMode, err := u.downloadUpdate(ctx, m)
	if err != nil {
		cancelled := ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) || errors.Is(err, errDownloadCancelled)
		if cancelled {
			u.mu.Lock()
			part := filepath.Join(u.updatesDir(), m.Windows.Name+".part")
			u.resumable = false
			if info, se := os.Stat(part); se == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() < m.Windows.Size {
				u.resumable = true
			}
			u.phase = "available"
			u.errKind = "download_cancelled"
			u.errCode = "download_cancelled"
			u.errText = friendlyUpdateError("download_cancelled", err)
			u.setupPath = ""
			u.speed = 0
			u.mu.Unlock()
			return
		}
		kind := "download"
		switch {
		case errors.Is(err, errChecksumMismatch):
			kind = "checksum_mismatch"
		case errors.Is(err, errInsufficientDiskSpace):
			kind = "disk_space_insufficient"
		}
		u.fail(kind, err)
		u.mu.Lock()
		part := filepath.Join(u.updatesDir(), m.Windows.Name+".part")
		u.resumable = false
		if info, se := os.Stat(part); se == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() < m.Windows.Size {
			u.resumable = true
		}
		u.speed = 0
		u.mu.Unlock()
		return
	}
	// 记下更新说明，重启后首次打开弹「更新日志」。
	_ = u.savePendingNotes(m)
	u.mu.Lock()
	u.setupPath = path
	u.deltaMode = deltaMode
	u.downloaded = u.total
	u.resumable = false
	u.speed = 0
	u.errText, u.errKind, u.errCode = "", "", ""
	u.phase = "pending_restart"
	u.mu.Unlock()
}

// cancelDownload 取消当前下载：通过 context 传播中止上游请求与文件写入，
// 已写入的 .part 保留；runDownload 将阶段恢复为 available（error_code=
// download_cancelled），再次 update_download 可 Range 续传。
func (u *onlineUpdater) cancelDownload() error {
	u.mu.Lock()
	if !u.busy || u.phase != "downloading" && u.phase != "verifying" || u.downloadCancel == nil {
		u.mu.Unlock()
		return errors.New("当前没有正在进行的更新下载，无需取消")
	}
	u.cancelRequested = true
	fn := u.downloadCancel
	u.mu.Unlock()
	fn()
	return nil
}

var errChecksumMismatch = errors.New("checksum mismatch")
var errDownloadCancelled = errors.New("download cancelled")
var errInsufficientDiskSpace = errors.New("insufficient disk space")

// planUpdateDownload 只做差分适用性判定，不发起任何网络请求、不下载全量大包：
// 返回 mode=delta（基线版本与已装主程序哈希均匹配）或 mode=full（附人话原因）。
func (u *onlineUpdater) planUpdateDownload(m onlineUpdateManifest) (mode, reason string) {
	d := m.Windows.Delta
	if d == nil {
		return "full", "清单未提供差分补丁"
	}
	if d.FromVersion != u.currentVer() {
		return "full", fmt.Sprintf("差分基线版本不匹配（当前 %s，差分要求 %s）", u.currentVer(), d.FromVersion)
	}
	exeFn := u.executable
	if exeFn == nil {
		exeFn = os.Executable
	}
	exe, err := exeFn()
	if err != nil {
		return "full", "无法定位已装主程序：" + err.Error()
	}
	f, err := os.Open(exe)
	if err != nil {
		return "full", "无法读取已装主程序：" + err.Error()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > updateMaxBytes {
		return "full", "已装主程序不可读或大小异常"
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, updateMaxBytes+1))
	if err != nil || n != info.Size() {
		return "full", "已装主程序读取不完整"
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(d.BaseSHA256) {
		return "full", "已装主程序哈希与差分基线不一致，回退全量"
	}
	return "delta", ""
}

// downloadUpdate 先判定差分适用性并尝试差分，不适用/失败时回退全量 setup；
// 全程只使用调用方 context（支持取消）。
func (u *onlineUpdater) downloadUpdate(ctx context.Context, m onlineUpdateManifest) (string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mode, reason := u.planUpdateDownload(m)
	u.mu.Lock()
	u.downloadMode = mode
	u.deltaFallback = reason
	u.mu.Unlock()
	if mode == "delta" {
		if path, err := u.tryDelta(ctx, m); err == nil && path != "" {
			return path, true, nil
		} else if ctx.Err() != nil {
			return "", false, ctx.Err()
		} else {
			u.mu.Lock()
			u.downloadMode = "full"
			u.deltaFallback = "差分补丁不适用或失败，回退全量：" + err.Error()
			u.mu.Unlock()
		}
	}
	u.mu.Lock()
	u.total = m.Windows.Size
	u.downloaded = 0
	u.speed = 0
	u.mu.Unlock()
	path, err := u.downloadBlob(ctx, m.Windows.Name, m.Windows.URL, m.Windows.Size, m.Windows.SHA256)
	return path, false, err
}

// tryDelta 差分路径：基线=已装主程序 exe，哈希与清单一致才下载补丁
// （断点续传+验补丁哈希），打补丁到临时文件并验目标哈希，全部通过
// 才返回新主程序路径；不适用/失败返回 error，由调用方回退全量。
func (u *onlineUpdater) tryDelta(ctx context.Context, m onlineUpdateManifest) (string, error) {
	d := m.Windows.Delta
	if d == nil || d.FromVersion != u.currentVer() {
		return "", errors.New("无适用差分补丁")
	}
	exe, err := u.executable()
	if err != nil {
		return "", err
	}
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	base, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer base.Close()
	info, err := base.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > updateMaxBytes {
		return "", errors.New("已装主程序不可读")
	}
	baseBytes, err := io.ReadAll(io.LimitReader(base, updateMaxBytes+1))
	if err != nil || int64(len(baseBytes)) != info.Size() {
		return "", errors.New("已装主程序不可读")
	}
	sum := sha256.Sum256(baseBytes)
	if hex.EncodeToString(sum[:]) != strings.ToLower(d.BaseSHA256) {
		return "", errors.New("已装版本与差分基线不一致，回退全量")
	}
	u.mu.Lock()
	u.total = d.Size
	u.downloaded = 0
	u.speed = 0
	u.mu.Unlock()
	patchPath, err := u.downloadBlob(ctx, d.Name, d.URL, d.Size, d.SHA256)
	if err != nil {
		return "", err
	}
	patch, err := os.Open(patchPath)
	if err != nil {
		return "", err
	}
	defer patch.Close()
	dir := u.updatesDir()
	target := filepath.Join(dir, "yanban-desktop-"+m.Version+".exe")
	if err := verifyStagedFile(updateBlob{Asset: "yanban-desktop.exe", SHA256: d.TargetSHA256, Bytes: d.TargetSize}, target); err == nil {
		return target, nil
	}
	tmp, err := os.CreateTemp(dir, ".delta-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	dec, err := zstd.NewReader(patch, zstd.WithDecoderDictRaw(0, baseBytes), zstd.WithDecoderMaxWindow(1<<27))
	if err != nil {
		tmp.Close()
		return "", err
	}
	written, err := io.Copy(tmp, io.LimitReader(dec, d.TargetSize+1))
	dec.Close()
	if err != nil || written != d.TargetSize {
		tmp.Close()
		return "", errors.New("差分补丁应用失败，回退全量")
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := verifyStagedFile(updateBlob{Asset: "yanban-desktop.exe", SHA256: d.TargetSHA256, Bytes: d.TargetSize}, tmp.Name()); err != nil {
		return "", errChecksumMismatch
	}
	_ = os.Remove(target)
	if err := os.Rename(tmp.Name(), target); err != nil {
		return "", err
	}
	return target, nil
}

// updateParseContentRangeStart 解析 Content-Range: bytes <start>-<end>/<total> 的 start。
func updateParseContentRangeStart(v string) (int64, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	if !strings.HasPrefix(v, "bytes ") {
		return 0, false
	}
	spec := strings.TrimSpace(v[len("bytes "):])
	if i := strings.IndexByte(spec, '/'); i >= 0 {
		spec = spec[:i]
	}
	if i := strings.IndexByte(spec, '-'); i > 0 {
		spec = spec[:i]
	} else {
		return 0, false
	}
	n, e := strconv.ParseInt(strings.TrimSpace(spec), 10, 64)
	return n, e == nil && n >= 0
}

// updateQuarantineBadFile 将哈希不符的完整 .part 移入 .bad-<时间戳> 隔离，
// 不进入待安装状态，也不当作正常安装包。
func updateQuarantineBadFile(partial string) (string, error) {
	final := strings.TrimSuffix(partial, ".part")
	base := final + ".bad-" + time.Now().Format("20060102-150405")
	for i := 0; i < 1000; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s-%03d", base, i)
		}
		if _, e := os.Stat(candidate); errors.Is(e, os.ErrNotExist) {
			if re := os.Rename(partial, candidate); re != nil {
				return "", re
			}
			return candidate, nil
		}
	}
	return "", errors.New("无法生成 .bad 隔离文件名")
}

func (u *onlineUpdater) preflightDiskSpace(dir string, need int64) error {
	if u.freeSpace == nil {
		return nil
	}
	free, e := u.freeSpace(dir)
	if e != nil {
		return fmt.Errorf("无法检测更新目录可用磁盘空间：%v", e)
	}
	if need < 1 {
		need = 1
	}
	const margin int64 = 64 << 10
	if free < need+margin {
		return fmt.Errorf("%w：需要约 %d KB（含 64KB 安全余量），当前可用 %d KB", errInsufficientDiskSpace, (need+margin)>>10, free>>10)
	}
	return nil
}

// downloadBlob 断点续传下载单个资产并验 SHA-256（全量与差分共用）。
//   - offset>0 时发 Range，206 校验 Content-Range；服务器忽略 Range 返回 200 则从头重下；
//   - 取消/中断保留 .part 供续传；哈希不符隔离为 .bad-<时间戳>，绝不进入待安装；
//   - 下载前按剩余字节数 + 64KB 余量做磁盘空间预检。
func (u *onlineUpdater) downloadBlob(ctx context.Context, name, url string, size int64, sha string) (string, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
	}
	dir := u.updatesDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", errors.New("无法创建更新下载目录")
	}
	final := filepath.Join(dir, name)
	if err := verifyStagedFile(updateBlob{Asset: name, SHA256: sha, Bytes: size}, final); err == nil {
		return final, nil
	}
	partial := final + ".part"
	var offset int64
	if info, err := os.Stat(partial); err == nil && info.Mode().IsRegular() {
		if info.Size() == size {
			if verifyStagedFile(updateBlob{Asset: name, SHA256: sha, Bytes: size}, partial) == nil {
				_ = os.Remove(final)
				if re := os.Rename(partial, final); re == nil {
					return final, nil
				}
			}
			if _, qe := updateQuarantineBadFile(partial); qe == nil {
				offset = 0
			} else {
				// 无法隔离旧坏文件时移除，避免继续拼坏数据。
				_ = os.Remove(partial)
				offset = 0
			}
		} else if info.Size() < size {
			offset = info.Size()
		} else {
			_ = os.Remove(partial)
		}
	} else {
		_ = os.Remove(partial)
	}
	if err := u.preflightDiskSpace(dir, size-offset); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", errors.New("下载地址无效")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	client := u.httpClient()
	client.Timeout = 15 * time.Minute
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
			return "", context.Canceled
		}
		if ctx.Err() == context.DeadlineExceeded {
			return "", context.DeadlineExceeded
		}
		return "", errors.New("网络中断，下载未完成")
	}
	defer resp.Body.Close()
	if offset > 0 {
		switch resp.StatusCode {
		case http.StatusPartialContent:
			if cr := resp.Header.Get("Content-Range"); strings.TrimSpace(cr) == "" {
				return "", errors.New("服务器 206 响应缺少 Content-Range，续传校验失败")
			} else if start, ok := updateParseContentRangeStart(cr); !ok || start != offset {
				return "", fmt.Errorf("服务器 206 Content-Range 与本地续传偏移不一致（%s）", cr)
			}
		case http.StatusOK:
			// 服务器不支持或忽略 Range：丢弃旧片段，从头下载并覆盖 .part。
			offset = 0
		default:
			return "", fmt.Errorf("服务器返回 %d，续传失败，请重试", resp.StatusCode)
		}
	} else if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("服务器返回 %d，请稍后重试", resp.StatusCode)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(partial, flags, 0600)
	if err != nil {
		return "", errors.New("无法写入下载文件（磁盘空间或权限问题）")
	}
	u.mu.Lock()
	u.downloaded = offset
	u.speed = 0
	u.lastSampleAt = time.Now()
	u.lastSampleBytes = offset
	if offset > 0 {
		u.resumable = true
	}
	u.mu.Unlock()
	written, copyErr := io.Copy(f, io.LimitReader(&progressReader{r: resp.Body, u: u}, size-offset+1))
	if copyErr == nil {
		copyErr = f.Sync()
	}
	if cerr := f.Close(); copyErr == nil {
		copyErr = cerr
	}
	if ctx.Err() == context.Canceled {
		return "", context.Canceled
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "", context.DeadlineExceeded
	}
	if copyErr != nil {
		return "", errors.New("网络中断，下载未完成（已下载部分已保留，重试可续传）")
	}
	if offset+written != size {
		if offset+written > size {
			return "", errors.New("服务器返回内容超过声明大小，下载已中止（部分文件保留用于排查）")
		}
		return "", errors.New("网络中断，下载未完成（已下载部分已保留，重试可续传）")
	}
	u.mu.Lock()
	u.phase = "verifying"
	u.downloaded = size
	u.speed = 0
	u.mu.Unlock()
	if err := verifyStagedFile(updateBlob{Asset: name, SHA256: sha, Bytes: size}, partial); err != nil {
		if _, qe := updateQuarantineBadFile(partial); qe != nil {
			_ = os.Remove(partial)
			return "", fmt.Errorf("%w（哈希不符文件隔离失败：%v）", errChecksumMismatch, qe)
		}
		return "", errChecksumMismatch
	}
	_ = os.Remove(final)
	if err := os.Rename(partial, final); err != nil {
		return "", errors.New("下载完成但无法保存安装包，请重试")
	}
	u.mu.Lock()
	u.resumable = false
	u.mu.Unlock()
	return final, nil
}

type progressReader struct {
	r io.Reader
	u *onlineUpdater
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		now := time.Now()
		p.u.mu.Lock()
		p.u.downloaded += int64(n)
		p.u.resumable = true
		if !p.u.lastSampleAt.IsZero() {
			dt := now.Sub(p.u.lastSampleAt).Seconds()
			if dt > 0 {
				inst := int64(float64(p.u.downloaded-p.u.lastSampleBytes) / dt)
				if inst < 0 {
					inst = 0
				}
				if p.u.speed == 0 {
					p.u.speed = inst
				} else {
					p.u.speed = (p.u.speed + inst) / 2
				}
			}
		}
		p.u.lastSampleAt = now
		p.u.lastSampleBytes = p.u.downloaded
		p.u.mu.Unlock()
	}
	return n, err
}

// install 启动已校验的 setup 静默覆盖安装。setup 会自动关闭旧版、
// 覆盖、重启新版；失败时写 update-result.json 并重新打开旧版。
// 所有用户档且当前未提权时经系统管理员确认（UAC）启动 setup，
// 用户取消则旧版原样继续运行并给出人话提示。
func (u *onlineUpdater) install() error {
	u.mu.Lock()
	if u.busy || u.phase != "pending_restart" || u.manifest == nil || u.setupPath == "" {
		u.mu.Unlock()
		return errors.New("更新包还没下载校验完成，不能安装")
	}
	m := *u.manifest
	setupPath := u.setupPath
	deltaMode := u.deltaMode
	u.mu.Unlock()

	// BATCH10: 更新锁防并发安装（同一进程/跨调用均经独占锁文件串行）；
	// 锁仅覆盖校验+启动安装器阶段，启动成功或失败后释放，避免残留死锁。
	installLock, lockErr := acquireUpdateInstallLock(u.updatesDir())
	if lockErr != nil {
		msg := "已有更新安装正在进行，请稍后再试"
		if !errors.Is(lockErr, errUpdateInstallLocked) {
			msg = "无法获取更新安装锁：" + lockErr.Error()
		}
		u.mu.Lock()
		u.setFailedLocked("install", errors.New(msg))
		u.mu.Unlock()
		return errors.New(msg)
	}
	defer installLock.release()

	// 装前再验一次哈希，防下载后文件被换。差分验新主程序，全量验 setup。
	wantBlob := updateBlob{Asset: m.Windows.Name, SHA256: m.Windows.SHA256, Bytes: m.Windows.Size}
	if deltaMode && m.Windows.Delta != nil {
		wantBlob = updateBlob{Asset: "yanban-desktop.exe", SHA256: m.Windows.Delta.TargetSHA256, Bytes: m.Windows.Delta.TargetSize}
	}
	if err := verifyStagedFile(wantBlob, setupPath); err != nil {
		_ = os.Remove(setupPath)
		u.mu.Lock()
		u.setupPath = ""
		u.setFailedLocked("checksum_mismatch", err)
		u.mu.Unlock()
		return errors.New(friendlyUpdateError("checksum_mismatch", err))
	}
	exe, err := u.executable()
	if err != nil {
		return errors.New("找不到当前程序位置，无法在线升级，请下载安装包手动覆盖安装")
	}
	installDir := filepath.Dir(exe)
	scope, ok := readInstallScope(installDir)
	if !ok {
		return errors.New("当前运行的不是正式安装版（找不到安装记录），无法在线升级。请下载新版安装包手动安装，项目和设置会保留。")
	}
	// 差分：经已装 Uninstall.exe（安装核心）覆盖新主程序，--no-self
	// 保留卸载程序本身；全量：NSIS setup --silent-update 转发核心。
	// 两条路都自动关旧版、覆盖、重启、写结果，失败重开旧版。
	launchPath := setupPath
	args := []string{"--silent-update", "--target", installDir, "--scope", scope,
		"--restart", "--result-file", u.resultPath()}
	if deltaMode {
		launchPath = filepath.Join(installDir, "Uninstall.exe")
		args = []string{"install", "--payload", setupPath, "--version", m.Version,
			"--scope", scope, "--target", installDir, "--no-self",
			"--restart", "--result-file", u.resultPath()}
		if scope == "all-users" {
			args = append(args, "--register-update-task")
		}
	}
	elevate := scope == "all-users" && !u.isElevated()
	launchErr := u.launchSetup(launchPath, args, elevate)
	if launchErr != nil && !elevate && isElevationRequiredError(launchErr) {
		// setup / 卸载程序清单是 highestAvailable：未提权进程用 CreateProcess 启动会被系统以
		// ERROR_ELEVATION_REQUIRED 拒绝（表现为「没能启动更新安装程序」）。这里回退为管理员确认
		// 启动，并按全用户范围落盘修复（旧版 1.3.35 以及受影响的安装记录会把 Program Files 里的
		// 正式安装误记成当前用户，导致更新不申请提权、既启动不了也写不进程序目录）。
		args = replaceArgValue(args, "--scope", "all-users")
		elevate = true
		launchErr = u.launchSetup(launchPath, args, true)
	}
	if launchErr != nil {
		msg := "没能启动更新安装程序，旧版本未受影响。可以稍后重试，或下载安装包手动覆盖安装。"
		if elevate {
			msg = "管理员确认未通过（可能点了取消），更新没有开始，旧版本可继续使用。准备好后再点一次「安装并重启」。"
		}
		u.mu.Lock()
		u.setFailedLocked("install", errors.New(msg))
		u.mu.Unlock()
		return errors.New(msg)
	}
	u.mu.Lock()
	u.phase = "installing"
	u.errText, u.errKind = "", ""
	u.mu.Unlock()
	return nil
}

// readInstallScope 从安装目录 install.json 读范围：Machine->all-users。
func readInstallScope(installDir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(installDir, "install.json"))
	if err != nil {
		return "", false
	}
	var rec struct {
		Scope       string `json:"scope"`
		InstallMode string `json:"install_mode"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return "", false
	}
	return effectiveInstallScope(rec.Scope, rec.InstallMode, installDir, os.Getenv)
}

// effectiveInstallScope 归一 install.json 里的安装范围。旧版静默更新因 NSIS 参数解析
// 把全用户安装误写成了 scope=User/install_mode=current，而文件实际装在受保护的程序目录
// （Program Files / Program Files (x86)）：这种安装仍按全用户处理，否则更新时不会申请
// 管理员权限，既写不进程序目录，也会再次生成用户级快捷方式。
func effectiveInstallScope(scope, installMode, installDir string, getenv func(string) string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(scope))
	if norm == "" {
		switch strings.ToLower(strings.TrimSpace(installMode)) {
		case "all":
			norm = "machine"
		case "current":
			norm = "user"
		}
	}
	switch norm {
	case "machine", "all-users", "all":
		return "all-users", true
	case "user", "current-user", "current":
		if dirUnderProgramFiles(installDir, getenv) {
			return "all-users", true
		}
		return "current-user", true
	}
	return "", false
}

// dirUnderProgramFiles 判断目录是否位于系统程序目录（Program Files / Program Files (x86)）之内。
func dirUnderProgramFiles(dir string, getenv func(string) string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" || getenv == nil {
		return false
	}
	cleanPath := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return strings.ToLower(filepath.Clean(p))
	}
	d := cleanPath(dir)
	for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		root := cleanPath(getenv(envName))
		if root != "" && (d == root || strings.HasPrefix(d, root+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

// isElevationRequiredError 判断进程启动失败是否因为目标程序需要管理员权限
// （Windows ERROR_ELEVATION_REQUIRED = 740）。CreateProcess 无法弹 UAC，只能改用 ShellExecute runas。
func isElevationRequiredError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && uintptr(errno) == 740 {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "requires elevation") || strings.Contains(lower, "elevation required")
}

// replaceArgValue 替换参数列表里 --name 后紧跟的取值（找不到则原样返回副本）。
func replaceArgValue(args []string, name, value string) []string {
	out := append([]string{}, args...)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == name {
			out[i+1] = value
			return out
		}
	}
	return out
}

// ---- 更新日志（更新后只弹一次）----

func (u *onlineUpdater) seenVersionPath() string {
	return filepath.Join(u.stateDir, "whatsnew-seen.json")
}
func (u *onlineUpdater) pendingNotesPath() string {
	return filepath.Join(u.updatesDir(), "pending-notes.json")
}

func (u *onlineUpdater) savePendingNotes(m onlineUpdateManifest) error {
	raw, _ := json.Marshal(whatsNewPayload{Version: m.Version, PublishedAt: m.PublishedAt,
		Notes: m.ReleaseNotes, FullChangelogURL: m.FullChangelog})
	return durableAtomicWrite(u.pendingNotesPath(), raw, 0600)
}

// whatsNewLocked 首次运行只记版本不弹窗；升级后首次打开且有待显示
// 说明时返回弹窗内容，关闭时经 whatsnew-ack 记已看，同版不再弹。
func (u *onlineUpdater) whatsNewLocked() *whatsNewPayload {
	if u.whatsNewSeen {
		return u.whatsNew
	}
	u.whatsNewSeen = true
	cur := u.currentVer()
	raw, err := os.ReadFile(u.seenVersionPath())
	if err != nil {
		u.writeSeenVersion(cur) // 全新安装/首次运行：不弹
		return nil
	}
	var seen struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &seen) != nil || seen.Version == cur {
		return nil
	}
	notesRaw, err := os.ReadFile(u.pendingNotesPath())
	if err != nil {
		u.writeSeenVersion(cur)
		return nil
	}
	var payload whatsNewPayload
	if json.Unmarshal(notesRaw, &payload) != nil || payload.Version != cur {
		u.writeSeenVersion(cur)
		return nil
	}
	u.whatsNew = &payload
	return u.whatsNew
}

func (u *onlineUpdater) writeSeenVersion(v string) {
	raw, _ := json.Marshal(map[string]string{"version": v})
	_ = durableAtomicWrite(u.seenVersionPath(), raw, 0600)
}

func (u *onlineUpdater) ackWhatsNew() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.whatsNew = nil
	u.writeSeenVersion(u.currentVer())
	_ = os.Remove(u.pendingNotesPath())
}

func (u *onlineUpdater) lastResult() *updateResultFile {
	raw, err := os.ReadFile(u.resultPath())
	if err != nil {
		return nil
	}
	var r updateResultFile
	if json.Unmarshal(raw, &r) != nil || r.Status == "" {
		return nil
	}
	// 成功且已是该版本：结果已达成，不再提示，直接清理。
	if r.Status == "ok" && r.Version == u.currentVer() {
		_ = os.Remove(u.resultPath())
		return nil
	}
	return &r
}

func (u *onlineUpdater) status() onlineUpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := onlineUpdateStatus{
		CurrentVersion: u.currentVer(),
		Channel:        "stable",
		Phase:          u.phase,
		Downloaded:     u.downloaded,
		Total:          u.total,
		Speed:          u.speed,
		Resumable:      u.resumable,
		Error:          u.errText,
		ErrorKind:      u.errKind,
		ErrorCode:      u.errCode,
		DownloadMode:   u.downloadMode,
		DeltaFallback:  u.deltaFallback,
		WhatsNew:       u.whatsNewLocked(),
		LastResult:     u.lastResult(),
	}
	if j, err := readUpdateInstallJournal(u.updatesDir()); err == nil {
		s.InstallStage = j.Stage
		s.InstallRolledBack = j.RolledBack
		s.InstallErrorCode = j.ErrorCode
		s.InstallBackupDir = j.BackupDir
		s.InstallManualNextStep = j.ManualNextStep
	}
	if _, err := os.Stat(updateInstallLockPath(u.updatesDir())); err == nil {
		s.InstallLockBusy = true
	}
	if u.manifest != nil {
		s.PublishedAt = u.manifest.PublishedAt
		s.FullChangelogURL = u.manifest.FullChangelog
		notes := u.manifest.ReleaseNotes
		s.ReleaseNotes = &notes
		if cmp, err := compareVersions(u.manifest.Version, s.CurrentVersion); err == nil && cmp > 0 {
			s.AvailableVersion = u.manifest.Version
		}
	}
	return s
}

func (u *onlineUpdater) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/update" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return
		}
		defer r.Body.Close()
		var body struct {
			Action string `json:"action"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var actionErr error
		switch body.Action {
		case "status":
		case "check":
			ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
			u.check(ctx)
			cancel()
		case "download":
			u.download()
		case "cancel":
			actionErr = u.cancelDownload()
		case "install":
			actionErr = u.install()
		case "whatsnew-ack":
			u.ackWhatsNew()
		case "result-ack":
			_ = os.Remove(u.resultPath())
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
			return
		}
		s := u.status()
		if actionErr != nil && s.Error == "" {
			s.Error = actionErr.Error()
			s.ErrorKind = "install"
			if s.Phase == "pending_restart" {
				s.Phase = "failed"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s)
	})
}

// fetchLatestReleaseManifest 从 GitHub API latest release 构造更新清单。
// 只接受官方仓库、tag vX.Y.Z、资产名 yanban-X.Y.Z-setup.exe 且带
// sha256 digest；构造结果仍经 validateOnlineManifest 校验官方下载地址。
func (u *onlineUpdater) fetchLatestReleaseManifest(ctx context.Context) (onlineUpdateManifest, error) {
	var m onlineUpdateManifest
	apiURL := "https://api.github.com/repos/" + yanbanReleaseRepo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return m, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return m, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m, fmt.Errorf("github api http %d", resp.StatusCode)
	}
	var rel struct {
		TagName     string `json:"tag_name"`
		PublishedAt string `json:"published_at"`
		HTMLURL     string `json:"html_url"`
		Assets      []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			Digest string `json:"digest"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&rel); err != nil {
		return m, err
	}
	version := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	want := "yanban-" + version + "-setup.exe"
	for _, a := range rel.Assets {
		if a.Name != want {
			continue
		}
		digest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a.Digest)), "sha256:")
		if !validUpdateHash(digest) {
			return m, errors.New("最新版安装包缺少校验值，已拒绝")
		}
		m.SchemaVersion = 1
		m.Version = version
		m.PublishedAt = rel.PublishedAt
		m.FullChangelog = rel.HTMLURL
		m.Windows.Name = a.Name
		m.Windows.URL = a.URL
		m.Windows.Size = a.Size
		m.Windows.SHA256 = digest
		return m, validateOnlineManifest(m, false)
	}
	return m, errors.New("最新版没有 Windows 安装包")
}
