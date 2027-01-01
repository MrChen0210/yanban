package main

// 系统托盘：原版图标、点击恢复、右键菜单（显示研伴/退出）、
// 关闭按钮行为（每次询问/最小化到托盘/直接关闭，选择可记忆）。
// 关闭确认弹窗由前端 tray.js 经 /migration/window 轮询驱动。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type trayController struct {
	app   *application.App
	win   *application.WebviewWindow
	store *preferences

	mu             sync.Mutex
	quitting       bool
	closeRequested bool
	closeSeq       int
	// cleanup 由 main 装配：退出前取消后台 ctx、刷盘 SQLite、关扩展桥监听。
	cleanup func()
}

// trace 往状态目录追加一行退出流程痕迹，出问题时据此确认卡在哪一步。
func (t *trayController) trace(line string) {
	if t == nil || t.store == nil || t.store.path == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(t.store.path), "quit-trace.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(time.Now().Format("15:04:05.000") + " " + line + "\n")
	_ = f.Close()
}

func (t *trayController) closeBehavior() string {
	raw, err := os.ReadFile(t.store.path)
	if err != nil {
		return "ask"
	}
	var prefs struct {
		CloseBehavior string `json:"close_behavior"`
	}
	if json.Unmarshal(raw, &prefs) != nil {
		return "ask"
	}
	switch prefs.CloseBehavior {
	case "tray", "quit":
		return prefs.CloseBehavior
	}
	return "ask"
}

func (t *trayController) remember(behavior string) {
	raw, _ := os.ReadFile(t.store.path)
	prefs := map[string]any{}
	_ = json.Unmarshal(raw, &prefs)
	prefs["close_behavior"] = behavior
	out, err := json.MarshalIndent(prefs, "", "  ")
	if err == nil {
		_ = durableAtomicWrite(t.store.path, out, 0600)
	}
}

func (t *trayController) showWindow() {
	if t.win == nil {
		return
	}
	// 只在必要时恢复显示：窗口已可见时不调 Show()/多余的 Restore()，
	// 避免 WebView2 的同步 COM 调用（chromium.Show/Focus）在页面繁忙时
	// 把主线程卡住，表现为窗口「未响应」。
	if t.win.IsMinimised() {
		t.win.Restore()
	}
	if !t.win.IsVisible() {
		t.win.Show()
	}
	t.win.Focus()
}

// hardExitProcessFn 可测试替换：单测用它断言 quit 走到硬退出而不真结束测试进程。
var hardExitProcessFn = hardExitProcess

func (t *trayController) quit() {
	t.mu.Lock()
	already := t.quitting
	t.quitting = true
	t.mu.Unlock()
	if already {
		return
	}
	t.trace("quit called")
	// 绝不调用 Wails 的 app.Quit()：它把窗口销毁 / WebView2 关闭排到 UI 主线程
	// 同步执行，真机上会把窗口卡成「未响应」（实测 quit called 之后再无下文）。
	// 这里在当前 goroutine 里同步做有限收尾（最多 800ms），然后 TerminateProcess
	// 直接结束进程——不依赖任何定时器/主线程回调，保证点「直接关闭」必退。
	done := make(chan struct{})
	go func() {
		if t.cleanup != nil {
			t.cleanup()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(800 * time.Millisecond):
	}
	t.trace("hard exit")
	hardExitProcessFn()
}

func newTrayController(store *preferences) *trayController {
	return &trayController{store: store}
}

func (t *trayController) setup(app *application.App, win *application.WebviewWindow, icon []byte) {
	t.app = app
	t.win = win

	tray := app.SystemTray.New()
	tray.SetIcon(icon)
	tray.SetTooltip("研伴")
	menu := application.NewMenu()
	menu.Add("显示研伴").OnClick(func(*application.Context) { go t.showWindow() })
	menu.AddSeparator()
	menu.Add("退出研伴").OnClick(func(*application.Context) { go t.quit() })
	tray.SetMenu(menu)
	tray.OnClick(func() { go t.showWindow() })
	tray.OnDoubleClick(func() { go t.showWindow() })
	tray.Show()

	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		t.mu.Lock()
		quitting := t.quitting
		t.mu.Unlock()
		if quitting {
			return
		}
		behavior := t.closeBehavior()
		t.trace("window closing: behavior=" + behavior)
		switch behavior {
		case "quit":
			// 取消本次派发，改由 quit() 统一走 app.Quit() 清理，避免
			// Listener 与 cleanup 两条关闭路径并发抢窗口。
			event.Cancel()
			go t.quit()
		case "tray":
			event.Cancel()
			go func() { win.Hide() }()
		default: // ask：恢复原样——前端 tray.js 轮询 /migration/window 弹「关闭研伴？」卡片
			event.Cancel()
			t.mu.Lock()
			t.closeRequested = true
			t.closeSeq++
			seq := t.closeSeq
			t.mu.Unlock()
			t.trace("ask: close confirmation requested")
			// 兜底先挂上：纯内存 + 定时器，不碰 UI 主线程。前端若 2.5 秒内没来取
			// 关闭请求（页面脚本未就绪/主线程卡住），直接走硬退出，不留无反馈窗口。
			time.AfterFunc(2500*time.Millisecond, func() {
				t.mu.Lock()
				pending := t.closeRequested && t.closeSeq == seq && !t.quitting
				t.mu.Unlock()
				if pending {
					t.trace("ask: no frontend poll, auto quit")
					t.quit()
				}
			})
			// 窗口被隐藏/最小化时才恢复；放独立 goroutine，IsMinimised/IsVisible
			// 也是投递主线程的同步调用，不能卡住关闭钩子本身。
			go func() {
				if win.IsMinimised() || !win.IsVisible() {
					t.showWindow()
				}
			}()
		}
	})
}

// middleware 处理 /migration/window：前端轮询关闭请求、回传选择。
func (t *trayController) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/open-url" {
			// 用系统默认浏览器打开 http/https 链接：WebView 里 window.open 打不开
			// 系统浏览器，连接器授权页/网页授权统一走这里由后端拉起。
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			if r.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var body struct {
				URL string `json:"url"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			u, err := safeLoginBrowserURL(body.URL)
			if err == nil {
				err = cliOpenBrowserFunc(u)
			}
			if err != nil {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "opened": true, "url": u})
			return
		}
		if r.URL.Path != "/migration/window" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			t.mu.Lock()
			req := t.closeRequested
			t.closeRequested = false
			t.mu.Unlock()
			if req {
				t.trace("frontend polled close request")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"close_requested": req})
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Action   string `json:"action"`
			Remember bool   `json:"remember"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		t.trace("window action=" + body.Action + " remember=" + strconv.FormatBool(body.Remember))
		switch body.Action {
		case "tray":
			if body.Remember {
				t.remember("tray")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			go t.win.Hide()
		case "quit":
			if body.Remember {
				t.remember("quit")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			go t.quit()
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
