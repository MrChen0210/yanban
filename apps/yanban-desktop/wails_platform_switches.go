package main

// 设置开关真生效层（B 组假开关修复）：
//   - 网络代理：platformProxyFunc 挂到 http.DefaultTransport 与显式
//     Transport 的客户端（custom protocol / 本地模型下载），保存设置
//     与启动时由 platformApplySettings 同步；回环地址永不走代理。
//     更新通道（wails_update_client/release_verify）按原设计保持直连，
//     引用抓取（personal_research）为防 SSRF 钉 IP，保持直连。
//   - 锁屏运行：lock_run=off 且会话锁定时，新任务在发送入口等待解锁
//     （platformWaitForUnlock，ctx 取消即退出）；已开始的任务继续完成。
//     电脑操控 capture/perform 在锁屏且 lock_run=off 时直接拒绝。
//   - 定时任务产物通知：经 Wails notifications 服务发系统通知，
//     timed_task_notify 关时不发；通知服务未装配（单测）时静默跳过。
//   - 技能自动更新：启动后延迟检查，skill_auto_update 开且距上次
//     自动更新 ≥24h 才跑 update_all_skills（Git/市场来源），时间戳
//     落盘防每次启动重复拉取。
//   - 文件默认打开方式：Windows 写 HKCU\Software\Classes 关联
//     （one_type=.md，all=.md/.txt/.json/.csv/.log，none=移除研伴
//     关联）；双击文件以路径参数启动，启动后由界面取走作附件引用。
//   - 禁止研伴操作的应用：电脑操控 capture/perform 前核前台进程名，
//     命中 agent_blocked_apps 直接拒绝（Windows 真查，其余平台无此面）。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// ---------- 通用设置读取 ----------

func readSettings(prefs *preferences) (settings, error) {
	if prefs == nil {
		return settings{}, errors.New("preferences unavailable")
	}
	prefs.mu.Lock()
	v, err := prefs.read()
	prefs.mu.Unlock()
	if err != nil {
		return settings{}, err
	}
	normalizeSettings(&v)
	return v, nil
}

// ---------- 网络代理 ----------

type proxyState struct {
	mode string
	url  *url.URL
}

var platformProxy atomic.Pointer[proxyState]

// platformApplyProxy 把代理偏好同步到全局状态与 DefaultTransport。
// 手动模式地址不合法时回退直连并返回错误，界面保存校验已先拦一道。
func platformApplyProxy(v settings) error {
	mode := v.ProxyMode
	if mode == "" {
		mode = "direct"
	}
	state := &proxyState{mode: mode}
	if mode == "manual" && strings.TrimSpace(v.ProxyURL) != "" {
		u, err := url.Parse(strings.TrimSpace(v.ProxyURL))
		if err != nil || u.Host == "" ||
			(u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
			platformProxy.Store(&proxyState{mode: "direct"})
			applyDefaultTransportProxy()
			return errors.New("代理地址不合法，已保持直接连接")
		}
		state.url = u
	}
	platformProxy.Store(state)
	applyDefaultTransportProxy()
	return nil
}

func applyDefaultTransportProxy() {
	if tr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr.Proxy = platformProxyFunc
	}
}

func proxyBypassHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return false
}

// platformProxyFunc 是全部出站 HTTP 的统一代理决策：direct 不走、
// manual 走填写地址、system 走系统代理（Windows 读注册表，其余读环境）。
func platformProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil || proxyBypassHost(req.URL.Hostname()) {
		return nil, nil
	}
	state := platformProxy.Load()
	if state == nil {
		return nil, nil
	}
	switch state.mode {
	case "manual":
		if state.url != nil {
			return state.url, nil
		}
		return nil, nil
	case "system":
		return platformSystemProxy(req)
	default:
		return nil, nil
	}
}

// ---------- 锁屏运行门控 ----------

// platformWaitForUnlock 在 lock_run=off 且会话锁定时阻塞到解锁或 ctx
// 取消。设置读不到时不阻塞（不让设置损坏拖垮聊天）；lock_run=allow
// 或未锁屏直接放行。轮询间隔 1s，与防休眠守卫同节奏。
func platformWaitForUnlock(ctx context.Context, prefs *preferences) error {
	v, err := readSettings(prefs)
	if err != nil || v.LockRun != "off" {
		return nil
	}
	for platformSessionLocked() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		// 等待期间用户可能改成「允许」，每轮重读。
		if v, err = readSettings(prefs); err == nil && v.LockRun != "off" {
			return nil
		}
	}
	return nil
}

// platformLockBlocksControl 电脑操控在锁屏且 lock_run=off 时拒绝。
func platformLockBlocksControl(prefs *preferences) bool {
	v, err := readSettings(prefs)
	return err == nil && platformToolsShouldPause(v.LockRun)
}

// ---------- 禁止研伴操作的应用 ----------

// platformBlockedAppHit 前台进程名命中禁止列表时返回命中的名字。
// 列表项与进程名做大小写不敏感的包含匹配（去 .exe 后缀），
// 用户填「微信」或「WeChat.exe」都能拦住对应进程。
func platformBlockedAppHit(prefs *preferences) string {
	v, err := readSettings(prefs)
	if err != nil || len(v.AgentBlockedApps) == 0 {
		return ""
	}
	return blockedAppMatch(platformForegroundApp(), v.AgentBlockedApps)
}

// blockedAppMatch 纯匹配逻辑（前台进程名 × 禁止列表），便于单测。
func blockedAppMatch(foreground string, blocked []string) string {
	fg := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(foreground)), ".exe")
	if fg == "" {
		return ""
	}
	for _, name := range blocked {
		n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe")
		if n != "" && (fg == n || strings.Contains(fg, n) || strings.Contains(n, fg)) {
			return name
		}
	}
	return ""
}

// ---------- 系统通知（定时任务产物） ----------

// platformNotifier 由 main 装配 Wails notifications 服务；nil 时不发。
var platformNotifier atomic.Pointer[func(title, body string) error]

func platformSetNotifier(fn func(title, body string) error) {
	if fn == nil {
		platformNotifier.Store(nil)
		return
	}
	platformNotifier.Store(&fn)
}

// notifyScheduleFinished 定时任务跑完后按 timed_task_notify 发系统
// 通知。开关关、通知服务未装配、设置读不到时都不发（fail-quiet，
// 不让通知失败影响任务结果落盘）。
func notifyScheduleFinished(prefs *preferences, taskName string, success bool, detail string) {
	fn := platformNotifier.Load()
	if fn == nil {
		return
	}
	v, err := readSettings(prefs)
	if err != nil || v.TimedTaskNotify == nil || !*v.TimedTaskNotify {
		return
	}
	title := "定时任务已完成"
	if !success {
		title = "定时任务未完成"
	}
	body := strings.TrimSpace(taskName)
	if d := strings.TrimSpace(detail); d != "" {
		if body != "" {
			body += "："
		}
		body += limitRunes(d, 120)
	}
	if body == "" {
		body = "研伴定时任务"
	}
	_ = (*fn)(title, body)
}

// ---------- 技能自动更新 ----------

const skillAutoUpdateInterval = 24 * time.Hour

func skillAutoUpdateStampPath(dir string) string {
	return filepath.Join(dir, "skill-auto-update.stamp")
}

// skillAutoUpdateDue 距上次自动更新是否已满间隔（无戳记视为到期）。
func skillAutoUpdateDue(dir string, now time.Time) bool {
	raw, err := os.ReadFile(skillAutoUpdateStampPath(dir))
	if err != nil {
		return true
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return true
	}
	return now.Sub(last) >= skillAutoUpdateInterval
}

// maybeAutoUpdateSkills 启动后调用：开关开且到期才真跑
// update_all_skills；跑完（无论逐项成败）写戳记，避免每次启动重拉。
// 返回是否真的执行了更新。
func maybeAutoUpdateSkills(ctx context.Context, eco *ecosystemService, prefs *preferences, dir string) bool {
	if eco == nil || dir == "" {
		return false
	}
	v, err := readSettings(prefs)
	if err != nil || v.SkillAutoUpdate == nil || !*v.SkillAutoUpdate {
		return false
	}
	if !skillAutoUpdateDue(dir, time.Now()) {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(20 * time.Second): // 等界面与目录先起来，不抢启动
	}
	// 延迟期间用户可能关掉开关，执行前再核一次。
	if v, err = readSettings(prefs); err != nil || v.SkillAutoUpdate == nil || !*v.SkillAutoUpdate {
		return false
	}
	_, _, _ = eco.actionUpdateAllSkills(nil)
	_ = os.WriteFile(skillAutoUpdateStampPath(dir),
		[]byte(time.Now().Format(time.RFC3339)), 0o600)
	return true
}

// ---------- 文件默认打开方式 / 启动文件 ----------

var platformStartupFiles atomic.Pointer[[]string]
var platformFileAssocApplied atomic.Pointer[string]

// platformCaptureStartupFiles 记录以文件路径参数启动的文件（双击
// 关联文件打开研伴时），只收存在的普通文件，跳过已知子命令。
func platformCaptureStartupFiles(args []string) {
	files := []string{}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if info, err := os.Stat(arg); err == nil && !info.IsDir() {
			abs, err := filepath.Abs(arg)
			if err == nil {
				files = append(files, abs)
			}
		}
	}
	platformStartupFiles.Store(&files)
}

func platformTakeStartupFiles() []string {
	files := platformStartupFiles.Swap(nil)
	if files == nil {
		return []string{}
	}
	return *files
}

// platformApplyFileAssociation 按 file_open 偏好写/删系统关联。
// 只在用户保存设置且值变化时写注册表：启动时（applied 为空）只记
// 当前值不写入，避免没经用户选择就改掉系统默认打开方式；与上次
// 已应用值相同也跳过，避免每次保存设置都重写注册表。
func platformApplyFileAssociation(v settings) error {
	mode := v.FileOpen
	if mode == "" {
		mode = "one_type"
	}
	applied := platformFileAssocApplied.Load()
	if applied == nil {
		platformFileAssocApplied.Store(&mode)
		return nil
	}
	if *applied == mode {
		return nil
	}
	if err := platformSetFileAssociation(mode); err != nil {
		return err
	}
	platformFileAssocApplied.Store(&mode)
	return nil
}

var fileAssocExtensions = map[string][]string{
	"one_type": {".md"},
	"all":      {".md", ".txt", ".json", ".csv", ".log"},
	"none":     {},
}

// readFileAttachment 读启动文件作附件引用，形状与界面附件一致
// （{name, text}，单文件 6000 字节上限、类型白名单与 wails-attachments 一致）。
func readFileAttachment(path string) (map[string]any, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".txt", ".md", ".csv", ".json", ".log":
	default:
		return nil, errors.New("不支持的附件类型（支持 txt/md/csv/json/log）")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("无法读取文件：" + filepath.Base(path))
	}
	if len(raw) > 6000 {
		return nil, errors.New("附件超过 6000 字节上限，请拆分或节选后再添加")
	}
	text := string(raw)
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("附件内容为空")
	}
	return map[string]any{"name": filepath.Base(path), "text": text}, nil
}
