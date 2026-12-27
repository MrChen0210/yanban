package main

// 第五批桌面只读 / 更新服务桥接 action：
//   - update_status / update_check：读取/触发既有 onlineUpdater（不重复造下载/安装逻辑）
//   - update_download / update_install：校验前置状态后只触发既有 updater.download()/install()，
//     并回读真实状态与 updates/update-result.json；未装配 updater 时明确报错。
//   - probe_filesystem：白名单目录只读元数据探针；禁止 .. 越界、符号链接逃逸、UNC/设备路径，
//     禁止探测密钥/凭据类文件（目录列表跳过并计数，不读文件内容）。
//   - desktop_session：只读单实例互斥量/可见「研伴」窗口/微信登录态/进程版本；
//     不提供窗口控制、键鼠输入或远程桌面接管。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type desktopWindowRow struct {
	Title   string `json:"title"`
	PID     uint32 `json:"pid"`
	HWND    uint64 `json:"hwnd"`
	Visible bool   `json:"visible"`
}

func (s *ecosystemService) requireUpdater() (*onlineUpdater, error) {
	if s.updater == nil {
		return nil, errors.New("更新服务未初始化（未装配在桌面应用主进程），无法提供真实更新状态")
	}
	return s.updater, nil
}

func readUpdateResultRaw(path string) map[string]any {
	raw, e := os.ReadFile(path)
	if e != nil || len(raw) == 0 || len(raw) > 64<<10 {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

func updateActionView(u *onlineUpdater) map[string]any {
	st := u.status()
	u.mu.Lock()
	busy := u.busy
	latestVersion := ""
	deltaAvailable := false
	deltaFrom := ""
	pendingReady := false
	source := ""
	if u.manifestURL != nil {
		source = u.manifestURL()
	}
	if u.manifest != nil {
		latestVersion = u.manifest.Version
		if d := u.manifest.Windows.Delta; d != nil && d.FromVersion == st.CurrentVersion {
			deltaAvailable = true
			deltaFrom = d.FromVersion
		}
	}
	if u.phase == "pending_restart" && u.setupPath != "" {
		pendingReady = true
	}
	u.mu.Unlock()
	progress := 0.0
	if st.Total > 0 {
		progress = math.Round(float64(st.Downloaded)/float64(st.Total)*1000) / 10
	}
	view := map[string]any{
		"current_version":       st.CurrentVersion,
		"channel":               st.Channel,
		"phase":                 st.Phase,
		"latest_version":        latestVersion,
		"available_version":     st.AvailableVersion,
		"delta_available":       deltaAvailable,
		"delta_from_version":    deltaFrom,
		"downloaded":            st.Downloaded,
		"total":                 st.Total,
		"speed":                 st.Speed,
		"resumable":             st.Resumable,
		"download_mode":         st.DownloadMode,
		"delta_fallback_reason": st.DeltaFallback,
		"progress_percent":      progress,
		"busy":                  busy,
		"pending_install_ready": pendingReady,
		"error":                 st.Error,
		"error_kind":            st.ErrorKind,
		"error_code":            st.ErrorCode,
		"release_notes":         st.ReleaseNotes,
		"published_at":          st.PublishedAt,
		"full_changelog_url":    st.FullChangelogURL,
		"last_result":           st.LastResult,
		"update_source":         source,
		"has_update_source":     strings.TrimSpace(source) != "",
	}
	if st.WhatsNew != nil {
		view["whats_new"] = st.WhatsNew
	}
	return view
}

func (s *ecosystemService) actionUpdateStatus(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	u, e := s.requireUpdater()
	if e != nil {
		return nil, true, e
	}
	if u.manifestURL == nil {
		return nil, true, errors.New("未配置更新源，无法读取更新状态")
	}
	view := updateActionView(u)
	if ok, _ := view["has_update_source"].(bool); !ok {
		return nil, true, errors.New("未配置更新源，无法读取更新状态")
	}
	return map[string]any{"ok": true, "read_only": true, "action": "update_status", "status": view}, true, nil
}

func (s *ecosystemService) actionUpdateCheck(raw json.RawMessage) (any, bool, error) {
	var in struct {
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	u, e := s.requireUpdater()
	if e != nil {
		return nil, true, e
	}
	if u.manifestURL == nil {
		return nil, true, errors.New("未配置更新源，无法检查更新")
	}
	source := u.manifestURL()
	if strings.TrimSpace(source) == "" {
		return nil, true, errors.New("未配置更新源，无法检查更新")
	}
	timeout := in.TimeoutSeconds
	if timeout <= 0 {
		timeout = 35
	}
	if timeout > 120 {
		timeout = 120
	}
	u.mu.Lock()
	busy := u.busy
	u.mu.Unlock()
	if busy {
		return nil, true, errors.New("更新正在进行中（检查/下载/安装），请稍后再试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	u.check(ctx)
	cancel()
	view := updateActionView(u)
	if view["phase"] == "failed" || fmt.Sprint(view["error"]) != "" {
		kind := fmt.Sprint(view["error_kind"])
		if kind == "" {
			kind = "update"
		}
		return nil, true, fmt.Errorf("更新检查失败（%s）：%v", kind, view["error"])
	}
	return map[string]any{"ok": true, "action": "update_check", "status": view}, true, nil
}

func (s *ecosystemService) actionUpdateDownload(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	u, e := s.requireUpdater()
	if e != nil {
		return nil, true, e
	}
	u.mu.Lock()
	busy := u.busy
	phase := u.phase
	hasManifest := u.manifest != nil
	manifestVersion := ""
	if u.manifest != nil {
		manifestVersion = u.manifest.Version
	}
	u.mu.Unlock()
	if busy {
		return nil, true, fmt.Errorf("更新正在处理中（当前阶段 %s），不能重复触发下载", phase)
	}
	switch phase {
	case "available":
		if !hasManifest {
			return nil, true, errors.New("没有可用的更新清单，请先调用 update_check")
		}
	case "pending_restart":
		return map[string]any{
			"ok": true, "action": "update_download", "triggered": false, "already_downloaded": true,
			"status": updateActionView(u), "message": "更新包已下载并校验完成，可直接调用 update_install",
		}, true, nil
	case "idle":
		return nil, true, errors.New("尚未检查更新：请先调用 update_check")
	case "checking":
		return nil, true, errors.New("正在检查更新，请稍后再下载")
	case "downloading", "verifying":
		return nil, true, errors.New("更新正在下载/校验中，请稍后通过 update_status 查看进度")
	case "installing":
		return nil, true, errors.New("更新正在安装中，不能重复下载")
	case "latest":
		return nil, true, errors.New("当前已是最新版本，没有可下载的更新")
	case "failed":
		return nil, true, fmt.Errorf("当前更新状态为失败（%s），请先重新调用 update_check 并确认可用更新", fmt.Sprint(updateActionView(u)["error"]))
	default:
		return nil, true, fmt.Errorf("当前阶段 %s 不允许下载更新，请先调用 update_check", phase)
	}
	if manifestVersion != "" {
		if cmp, e := compareVersions(manifestVersion, u.currentVer()); e != nil || cmp <= 0 {
			if e != nil {
				return nil, true, errors.New("版本号无法比较，拒绝下载更新")
			}
			return nil, true, errors.New("更新清单版本不高于当前版本，没有可下载的更新")
		}
	}
	started, already, startErr := u.startDownload()
	if startErr != nil {
		return nil, true, fmt.Errorf("启动更新下载失败：%v", startErr)
	}
	if already || !started {
		return map[string]any{
			"ok": true, "action": "update_download", "triggered": false, "already_downloading": true,
			"status": updateActionView(u), "message": "更新正在下载中，已合并到当前下载任务，请通过 update_status 查看进度",
		}, true, nil
	}
	view := updateActionView(u)
	if view["phase"] == "failed" {
		return nil, true, fmt.Errorf("启动更新下载失败：%v", view["error"])
	}
	return map[string]any{"ok": true, "action": "update_download", "triggered": true, "status": view}, true, nil
}

// actionUpdateCancel 取消当前下载（context 取消，保留 .part 供下次续传）。
func (s *ecosystemService) actionUpdateCancel(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	u, e := s.requireUpdater()
	if e != nil {
		return nil, true, e
	}
	if e := u.cancelDownload(); e != nil {
		return nil, true, e
	}
	return map[string]any{
		"ok": true, "action": "update_cancel_download", "cancelled": true,
		"status": updateActionView(u),
	}, true, nil
}

func (s *ecosystemService) actionUpdateInstall(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	u, e := s.requireUpdater()
	if e != nil {
		return nil, true, e
	}
	u.mu.Lock()
	busy := u.busy
	phase := u.phase
	hasManifest := u.manifest != nil
	setupPath := u.setupPath
	u.mu.Unlock()
	if busy {
		return nil, true, fmt.Errorf("更新正在处理中（当前阶段 %s），不能重复触发安装", phase)
	}
	if phase != "pending_restart" {
		return nil, true, fmt.Errorf("没有待安装的更新包：当前阶段为 %s，请先调用 update_check 并 update_download", phase)
	}
	if !hasManifest || strings.TrimSpace(setupPath) == "" {
		return nil, true, errors.New("待安装更新包未就绪，请重新调用 update_download")
	}
	info, e := os.Stat(setupPath)
	if e != nil || info.IsDir() || info.Size() <= 0 {
		return nil, true, errors.New("待安装更新包文件不存在或损坏，请重新调用 update_download")
	}
	if e := u.install(); e != nil {
		return nil, true, e
	}
	view := updateActionView(u)
	resultPath := u.resultPath()
	resp := map[string]any{
		"ok": true, "action": "update_install", "triggered": true,
		"status": view, "result_file": resultPath, "result_persisted": false,
	}
	if res := readUpdateResultRaw(resultPath); res != nil {
		resp["install_result"] = res
		resp["result_persisted"] = true
	}
	return resp, true, nil
}

func probeSensitiveName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return false
	}
	for _, ext := range []string{
		".dpapi", ".key", ".pem", ".p12", ".pfx", ".jks", ".keystore", ".kdbx",
		".ppk", ".asc", ".gpg", ".env", ".cookie", ".token", ".secret",
	} {
		if strings.HasSuffix(low, ext) || low == strings.TrimPrefix(ext, ".") {
			return true
		}
	}
	if strings.HasPrefix(low, ".env.") || low == ".netrc" || low == ".pypirc" || low == ".git-credentials" ||
		low == ".npmrc" || low == ".dockerconfigjson" {
		return true
	}
	if strings.HasPrefix(low, "id_rsa") || strings.HasPrefix(low, "id_ed25519") || strings.HasPrefix(low, "id_ecdsa") {
		return true
	}
	switch low {
	case ".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker":
		return true
	}
	for _, needle := range []string{
		"secret", "credential", "private_key", "private-key", "auth_token", "access_token",
		"refresh_token", "wechat-session", "connector-credentials", "connectors-state",
		"provider-presets", "cookie", "password", "passwd",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func (s *ecosystemService) probeWhitelistRoots() []string {
	var raw []string
	raw = append(raw, s.probeRoots...)
	if env := strings.TrimSpace(os.Getenv("YANBAN_PROBE_ROOTS")); env != "" {
		raw = append(raw, strings.Split(env, string(os.PathListSeparator))...)
	}
	// 默认仅开放研伴本机状态目录；额外目录必须由调用方显式配置 probeRoots 或 YANBAN_PROBE_ROOTS。
	if len(raw) == 0 {
		raw = append(raw, filepath.Dir(s.path))
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		abs, e := filepath.Abs(r)
		if e != nil {
			continue
		}
		clean := filepath.Clean(abs)
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}

func pathWithinRoot(root, p string) bool {
	rel, e := filepath.Rel(root, p)
	if e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return true
	}
	// Windows 盘符大小写差异兜底
	rl := strings.ToLower(filepath.Clean(root))
	pl := strings.ToLower(filepath.Clean(p))
	return pl == rl || strings.HasPrefix(pl, rl+string(filepath.Separator))
}

func (s *ecosystemService) actionProbeFilesystem(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path  string `json:"path"`
		Limit int    `json:"limit"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	p := strings.TrimSpace(in.Path)
	if p == "" || len(p) > 1024 || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 }) >= 0 {
		return nil, true, errors.New("path 必填且必须是合法路径（不含控制字符）")
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return nil, true, errors.New("不允许探测 UNC/设备路径")
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return nil, true, errors.New("路径不允许包含 .. 越界片段")
		}
	}
	if vol := filepath.VolumeName(p); vol != "" && !filepath.IsAbs(p) {
		return nil, true, errors.New("路径必须是绝对路径，或相对白名单根目录的路径")
	}
	roots := s.probeWhitelistRoots()
	if len(roots) == 0 {
		return nil, true, errors.New("未配置允许探测的白名单目录")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(s.path), p)
	}
	clean := filepath.Clean(p)
	matchedRoot := ""
	for _, root := range roots {
		if pathWithinRoot(root, clean) {
			if len(root) > len(matchedRoot) {
				matchedRoot = root
			}
		}
	}
	if matchedRoot == "" {
		return nil, true, errors.New("路径不在允许探测的白名单目录内")
	}
	if probeSensitiveName(filepath.Base(clean)) {
		return nil, true, errors.New("该文件/目录属于密钥或凭据类敏感目标，禁止探测")
	}
	resolved, e := filepath.EvalSymlinks(clean)
	if e != nil {
		return nil, true, errors.New("路径不存在或无法访问")
	}
	resolved = filepath.Clean(resolved)
	// 符号链接解析后必须仍落在同一白名单根目录内（防止链接逃逸）；
	// Windows 下 EvalSymlinks 会把短路径展开成长路径，因此根也按解析后的形态比较。
	canonicalMatched := matchedRoot
	if r, e := filepath.EvalSymlinks(matchedRoot); e == nil {
		canonicalMatched = filepath.Clean(r)
	}
	if !pathWithinRoot(canonicalMatched, resolved) {
		return nil, true, errors.New("路径通过符号链接越出白名单目录，已拒绝")
	}
	resolvedRoot := matchedRoot
	if probeSensitiveName(filepath.Base(resolved)) {
		return nil, true, errors.New("该文件/目录属于密钥或凭据类敏感目标，禁止探测")
	}
	info, e := os.Lstat(resolved)
	if e != nil {
		return nil, true, errors.New("路径不存在或无法访问")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, true, errors.New("不允许探测符号链接目标")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, true, errors.New("仅支持探测普通文件或目录")
		}
		return map[string]any{
			"ok": true, "read_only": true, "path": resolved, "root": resolvedRoot,
			"type": "file", "name": filepath.Base(resolved),
			"size_bytes": info.Size(), "modified_at_ms": info.ModTime().UnixMilli(),
			"entries": []map[string]any{}, "count": 0, "truncated": false,
			"skipped_sensitive": 0, "skipped_symlinks": 0,
		}, true, nil
	}
	entriesRaw, e := os.ReadDir(resolved)
	if e != nil {
		return nil, true, errors.New("目录读取失败（可能无权限）")
	}
	entries := []map[string]any{}
	skippedSensitive, skippedSymlinks := 0, 0
	truncated := false
	for _, ent := range entriesRaw {
		name := ent.Name()
		if probeSensitiveName(name) {
			skippedSensitive++
			continue
		}
		if len(entries) >= limit {
			truncated = true
			break
		}
		ep := filepath.Join(resolved, name)
		fi, e := os.Lstat(ep)
		if e != nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			skippedSymlinks++
			continue
		}
		typ := ""
		switch {
		case fi.IsDir():
			typ = "dir"
		case fi.Mode().IsRegular():
			typ = "file"
		default:
			skippedSensitive++
			continue
		}
		entries = append(entries, map[string]any{
			"name": name, "type": typ, "size_bytes": fi.Size(),
			"modified_at_ms": fi.ModTime().UnixMilli(),
		})
	}
	return map[string]any{
		"ok": true, "read_only": true, "path": resolved, "root": resolvedRoot,
		"type": "dir", "entries": entries, "count": len(entries), "truncated": truncated,
		"skipped_sensitive": skippedSensitive, "skipped_symlinks": skippedSymlinks,
	}, true, nil
}

func (s *ecosystemService) actionDesktopSession(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	scope := s.singleInstanceScope
	if strings.TrimSpace(scope) == "" {
		scope = filepath.Dir(s.path)
	}
	held := singleInstanceMutexHeld(scope)
	wins := yanbanVisibleWindows()
	items := make([]map[string]any, 0, len(wins))
	for _, w := range wins {
		items = append(items, map[string]any{
			"title": w.Title, "pid": w.PID, "hwnd": w.HWND, "visible": w.Visible,
		})
	}
	login := map[string]any{"available": false, "state": "unavailable", "connected": false, "wechat_logged_in": false}
	if s.desktopQR != nil {
		s.desktopQR.mu.Lock()
		v := s.desktopQR.view()
		s.desktopQR.mu.Unlock()
		login = map[string]any{
			"available": true, "state": v.State, "connected": v.Connected,
			"wechat_logged_in": v.WeChatLoggedIn, "qr_required": v.QRRequired,
			"email_masked": v.EmailMasked, "password_set": v.PasswordSet,
			"needs_email_binding": v.NeedsEmailBinding, "message": v.Message,
			"required_apis": v.RequiredAPIs, "endpoints": v.Endpoints,
			"qr_pending": v.State == "pending",
		}
	}
	return map[string]any{
		"ok": true, "read_only": true,
		"note": "只读状态：不提供窗口控制、键鼠输入、截图接管或远程桌面会话操作",
		"process": map[string]any{
			"pid": os.Getpid(), "current_version": currentVersion(),
		},
		"single_instance": map[string]any{
			"supported": true, "mutex_held": held,
		},
		"windows": map[string]any{
			"title": "研伴", "visible_count": len(items), "items": items,
		},
		"login": login,
	}, true, nil
}
