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
	"strings"
	"sync"
	"time"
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
	} `json:"windows"`
}

type onlineUpdateStatus struct {
	CurrentVersion   string              `json:"current_version"`
	Channel          string              `json:"channel"`
	Phase            string              `json:"phase"` // idle|checking|latest|available|downloading|verifying|pending_restart|installing|failed
	AvailableVersion string              `json:"available_version,omitempty"`
	Downloaded       int64               `json:"downloaded"`
	Total            int64               `json:"total"`
	Error            string              `json:"error,omitempty"`
	ErrorKind        string              `json:"error_kind,omitempty"`
	ReleaseNotes     *onlineReleaseNotes `json:"release_notes,omitempty"`
	PublishedAt      string              `json:"published_at,omitempty"`
	FullChangelogURL string              `json:"full_changelog_url,omitempty"`
	WhatsNew         *whatsNewPayload    `json:"whats_new,omitempty"`
	LastResult       *updateResultFile   `json:"last_result,omitempty"`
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
	manifestURL  func() string
	executable   func() (string, error)
	launchSetup  func(setupPath string, args []string, elevate bool) error
	isElevated   func() bool
	currentVer   func() string
	phase        string
	manifest     *onlineUpdateManifest
	downloaded   int64
	total        int64
	errText      string
	errKind      string
	setupPath    string
	busy         bool
	whatsNewSeen bool // 本进程已决定过 whats_new，避免每次轮询重复算
	whatsNew     *whatsNewPayload
}

func newOnlineUpdater(stateDir string) *onlineUpdater {
	return &onlineUpdater{
		stateDir:    stateDir,
		manifestURL: updateManifestURLFromEnv,
		executable:  os.Executable,
		launchSetup: platformLaunchSetup,
		isElevated:  platformIsElevated,
		currentVer:  currentVersion,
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
		return "下载的安装包校验没通过（可能下载损坏），已删除并拒绝安装，旧版本未受影响。请重新下载。"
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
	u.errText = friendlyUpdateError(kind, err)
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
	u.errText, u.errKind = "", ""
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()

	manifestURL := u.manifestURL()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		u.fail("manifest_invalid", errors.New("更新地址无效，已拒绝"))
		return
	}
	req.Header.Set("Accept", "application/json")
	resp, err := u.httpClient().Do(req)
	if err != nil {
		u.fail("network", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		u.fail("manifest_missing", errors.New("not found"))
		return
	}
	if resp.StatusCode != http.StatusOK {
		u.fail("manifest_missing", fmt.Errorf("http %d", resp.StatusCode))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		u.fail("network", err)
		return
	}
	var m onlineUpdateManifest
	if json.Unmarshal(raw, &m) != nil {
		u.fail("manifest_invalid", errors.New("更新信息格式不对，已拒绝，请稍后再试"))
		return
	}
	m.Windows.SHA256 = strings.ToLower(m.Windows.SHA256)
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
		// 已是最新：顺手清掉过期的待装包记录，避免误装旧包。
		u.setupPath = ""
		return
	}
	// 若该版本安装包此前已下载校验过，直接进入待重启，不重复下载。
	if path := u.verifiedSetupPath(m); path != "" {
		u.setupPath = path
		u.downloaded = m.Windows.Size
		u.phase = "pending_restart"
		return
	}
	u.phase = "available"
	u.downloaded = 0
	u.setupPath = ""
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
func (u *onlineUpdater) download() {
	u.mu.Lock()
	if u.busy || u.manifest == nil {
		u.mu.Unlock()
		return
	}
	m := *u.manifest
	if cmp, err := compareVersions(m.Version, u.currentVer()); err != nil || cmp <= 0 {
		u.mu.Unlock()
		return
	}
	u.busy = true
	u.phase = "downloading"
	u.errText, u.errKind = "", ""
	u.total = m.Windows.Size
	u.downloaded = 0
	u.mu.Unlock()
	go func() {
		defer func() {
			u.mu.Lock()
			u.busy = false
			u.mu.Unlock()
		}()
		path, err := u.downloadSetup(m)
		if err != nil {
			kind := "download"
			if errors.Is(err, errChecksumMismatch) {
				kind = "checksum_mismatch"
			}
			u.fail(kind, err)
			return
		}
		// 记下更新说明，重启后首次打开弹「更新日志」。
		_ = u.savePendingNotes(m)
		u.mu.Lock()
		u.setupPath = path
		u.downloaded = m.Windows.Size
		u.phase = "pending_restart"
		u.mu.Unlock()
	}()
}

var errChecksumMismatch = errors.New("checksum mismatch")

func (u *onlineUpdater) downloadSetup(m onlineUpdateManifest) (string, error) {
	dir := u.updatesDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", errors.New("无法创建更新下载目录")
	}
	final := filepath.Join(dir, m.Windows.Name)
	if err := verifyStagedFile(updateBlob{Asset: m.Windows.Name, SHA256: m.Windows.SHA256, Bytes: m.Windows.Size}, final); err == nil {
		return final, nil
	}
	partial := final + ".part"
	var offset int64
	if info, err := os.Stat(partial); err == nil && info.Mode().IsRegular() && info.Size() < m.Windows.Size {
		offset = info.Size()
	} else {
		_ = os.Remove(partial)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.Windows.URL, nil)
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
		return "", errors.New("网络中断，下载未完成")
	}
	defer resp.Body.Close()
	if offset > 0 && resp.StatusCode == http.StatusOK {
		offset = 0 // 服务器不支持续传，从头下
		_ = os.Remove(partial)
	} else if offset > 0 && resp.StatusCode != http.StatusPartialContent {
		return "", fmt.Errorf("服务器返回 %d，续传失败，请重试", resp.StatusCode)
	} else if offset == 0 && resp.StatusCode != http.StatusOK {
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
	u.mu.Unlock()
	written, copyErr := io.Copy(f, io.LimitReader(&progressReader{r: resp.Body, u: u}, m.Windows.Size-offset+1))
	if copyErr == nil {
		copyErr = f.Sync()
	}
	if cerr := f.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil || offset+written != m.Windows.Size {
		return "", errors.New("网络中断，下载未完成（已下载部分已保留，重试可续传）")
	}
	u.mu.Lock()
	u.phase = "verifying"
	u.downloaded = m.Windows.Size
	u.mu.Unlock()
	if err := verifyStagedFile(updateBlob{Asset: m.Windows.Name, SHA256: m.Windows.SHA256, Bytes: m.Windows.Size}, partial); err != nil {
		_ = os.Remove(partial)
		return "", errChecksumMismatch
	}
	_ = os.Remove(final)
	if err := os.Rename(partial, final); err != nil {
		return "", errors.New("下载完成但无法保存安装包，请重试")
	}
	return final, nil
}

type progressReader struct {
	r io.Reader
	u *onlineUpdater
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.u.mu.Lock()
		p.u.downloaded += int64(n)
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
	u.mu.Unlock()

	// 装前再验一次哈希，防下载后文件被换。
	if err := verifyStagedFile(updateBlob{Asset: m.Windows.Name, SHA256: m.Windows.SHA256, Bytes: m.Windows.Size}, setupPath); err != nil {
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
	args := []string{"--silent-update", "--target", installDir, "--scope", scope,
		"--restart", "--result-file", u.resultPath()}
	elevate := scope == "all-users" && !u.isElevated()
	if err := u.launchSetup(setupPath, args, elevate); err != nil {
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
		Scope string `json:"scope"`
	}
	if json.Unmarshal(raw, &rec) != nil {
		return "", false
	}
	switch strings.ToLower(rec.Scope) {
	case "machine", "all-users":
		return "all-users", true
	case "user", "current-user":
		return "current-user", true
	}
	return "", false
}

// ---- 更新日志（更新后只弹一次）----

func (u *onlineUpdater) seenVersionPath() string {
	return filepath.Join(u.stateDir, "whatsnew-seen.json")
}
func (u *onlineUpdater) pendingNotesPath() string {
	return filepath.Join(u.updatesDir(), "pending-notes.json")
}

func (u *onlineUpdater) savePendingNotes(m onlineUpdateManifest) error {
	if err := os.MkdirAll(u.updatesDir(), 0700); err != nil {
		return err
	}
	raw, _ := json.Marshal(whatsNewPayload{Version: m.Version, PublishedAt: m.PublishedAt,
		Notes: m.ReleaseNotes, FullChangelogURL: m.FullChangelog})
	return os.WriteFile(u.pendingNotesPath(), raw, 0600)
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
	_ = os.MkdirAll(u.stateDir, 0700)
	raw, _ := json.Marshal(map[string]string{"version": v})
	_ = os.WriteFile(u.seenVersionPath(), raw, 0600)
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
		Error:          u.errText,
		ErrorKind:      u.errKind,
		WhatsNew:       u.whatsNewLocked(),
		LastResult:     u.lastResult(),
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
