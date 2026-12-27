package main

// 系统托盘：原版图标、点击恢复、右键菜单（显示研伴/退出）、
// 关闭按钮行为（每次询问/最小化到托盘/直接关闭，选择可记忆）。
// 关闭确认弹窗由前端 tray.js 经 /migration/window 轮询驱动。

import (
	"encoding/json"
	"net/http"
	"os"
	"sync"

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
	t.win.Show()
	t.win.Restore()
	t.win.Focus()
}

func (t *trayController) quit() {
	t.mu.Lock()
	t.quitting = true
	t.mu.Unlock()
	t.app.Quit()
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
	menu.Add("显示研伴").OnClick(func(*application.Context) { t.showWindow() })
	menu.AddSeparator()
	menu.Add("退出研伴").OnClick(func(*application.Context) { t.quit() })
	tray.SetMenu(menu)
	tray.OnClick(func() { t.showWindow() })
	tray.OnDoubleClick(func() { t.showWindow() })
	tray.Show()

	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		t.mu.Lock()
		quitting := t.quitting
		t.mu.Unlock()
		if quitting {
			return
		}
		switch t.closeBehavior() {
		case "quit":
			t.quit()
		case "tray":
			event.Cancel()
			win.Hide()
		default: // ask：拦下关闭，前端弹窗让用户选
			event.Cancel()
			t.mu.Lock()
			t.closeRequested = true
			t.mu.Unlock()
			t.showWindow()
		}
	})
}

// middleware 处理 /migration/window：前端轮询关闭请求、回传选择。
func (t *trayController) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
