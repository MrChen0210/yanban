package main

import (
	"context"
	"embed"
	"github.com/wailsapp/wails/v3/pkg/application"

	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

//go:embed ui
var frontend embed.FS

//go:embed ui/yanban-icon.png
var appIcon []byte

func main() {
	// 助理账号隔离窗口：独立进程 + 独立 WebView2 目录，只打开官方站点，
	// 登录态与主窗口、其他账号互不相通。
	if accountURL := os.Getenv("YANBAN_ACCOUNT_URL"); accountURL != "" {
		profile := os.Getenv("YANBAN_ACCOUNT_PROFILE")
		name := os.Getenv("YANBAN_ACCOUNT_NAME")
		if name == "" {
			name = "助理账号"
		}
		if profile != "" {
			_ = os.MkdirAll(profile, 0700)
		}
		app := application.New(application.Options{
			Name: "Yanban", Icon: appIcon,
			Windows: application.WindowsOptions{WebviewUserDataPath: profile},
		})
		win := app.Window.NewWithOptions(application.WebviewWindowOptions{
			Title: name + " · 研伴隔离窗口", URL: accountURL, Width: 1100, Height: 780,
		})
		applyWindowIcon(win)
		if err := app.Run(); err != nil {
			log.Fatal(err)
		}
		return
	}
	ui, err := fs.Sub(frontend, "ui")
	if err != nil {
		log.Fatal(err)
	}
	dir := os.Getenv("YANBAN_WAILS_STATE")
	if dir == "" {
		dir, err = os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		dir = filepath.Join(dir, "cn.yanban.app")
	}
	store := &preferences{path: filepath.Join(dir, "preferences.json")}
	projectStore := &projects{path: filepath.Join(dir, "projects.json")}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	provider := newProviderSettings(filepath.Join(dir, "model-config.dpapi"))
	chat.provider = provider
	room := &roomMessages{path: filepath.Join(dir, "room-messages.json"), owner: "desktop-owner"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pairing, err := openRoomPairDesktop(newRoomRelay(), room, filepath.Join(dir, "room-bindings.dpapi"))
	if err == nil {
		pairing.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "room-tasks.json")}, room: room}
		pairing.windows = &assistantWindows{chat: chat, path: filepath.Join(dir, "assistant-windows.json")}
		pairing.memory = &sharedMemory{path: filepath.Join(dir, "shared-memory.json")}
		pairing.gate = &roomGate{path: filepath.Join(dir, "assistant-gate.json")}
		go pairing.run(ctx)
	} else {
		log.Print("Room pairing storage unavailable")
	}
	desktopQR := newMiniQRDesktop(filepath.Join(dir, "wechat-session.dpapi"))
	schedule := &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json")}
	artifacts := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json")}
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	control := newControlService(nil)
	updater := newOnlineUpdater(dir)
voice := newVoiceService(filepath.Join(dir, "voice-dafeiyu"), nil)
	accounts := &assistantAccounts{dir: dir}
	localMCPServer := &localMCP{dir: dir, room: room, pairing: pairing}
	localMCPServer.resumeOnBoot()
	app := application.New(application.Options{Name: "Yanban", Icon: appIcon, Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(ui), Middleware: func(next http.Handler) http.Handler {
		next = updateReadyRoute(next, func() bool {
			if _, e := projectStore.read(); e != nil {
				return false
			}
			if _, e := chat.read(); e != nil {
				return false
			}
			if _, e := store.read(); e != nil {
				return false
			}
			return true
		}, reportUpdateReady)
		skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
		next = updater.middleware(redactMiddleware(control.middleware(voice.middleware(knowledge.middleware(usage.middleware(connectors.middleware(experts.middleware(artifacts.middleware(schedule.middleware(desktopQR.taskListMiddleware(desktopQR.middleware(next))))))))))))
		next = skillTask(skillDownload(skillsCatalog(next), skills), skills)
		next = chatDocx(providerIcons(cliDiscovery(next, nil), nil))
		if pairing != nil {
			next = pairing.desktopPair(pairing.tasks.desktop(next))
		}
		return localMCPServer.desktop(accounts.middleware(room.desktop(magpiePreview(store.middleware(projectStore.middleware(provider.middleware(chat.middleware(next))))))))
	}}})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "研伴", URL: "/index.html?runtime=wails", Width: 1000, Height: 700})
	applyWindowIcon(win)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
