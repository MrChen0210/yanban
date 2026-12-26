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
	if !acquireSingleInstance() {
		return // 已有研伴在运行，唤起旧窗口即可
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
	cliStateDir = dir
	store := &preferences{path: filepath.Join(dir, "preferences.json")}
	onboarding := &onboardingStore{path: filepath.Join(dir, "onboarding.json")}
	projectStore := &projects{path: filepath.Join(dir, "projects.json")}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	provider := newProviderSettings(filepath.Join(dir, "model-config.dpapi"))
	chat.provider = provider
	chat.prefs = store
	room := &roomMessages{path: filepath.Join(dir, "room-messages.json"), owner: "desktop-owner"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pairing, err := openRoomPairDesktop(newRoomRelay(), room, filepath.Join(dir, "room-bindings.dpapi"))
	if err == nil {
		pairing.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "room-tasks.json")}, room: room}
		pairing.windows = &assistantWindows{chat: chat, path: filepath.Join(dir, "assistant-windows.json")}
		pairing.memory = &sharedMemory{path: filepath.Join(dir, "shared-memory.json")}
		pairing.gate = &roomGate{path: filepath.Join(dir, "assistant-gate.json")}
		room.gate = pairing.gate // collaboration single/all stop drives the same gate
		go pairing.run(ctx)
	} else {
		log.Print("Room pairing storage unavailable")
	}
	desktopQR := newMiniQRDesktop(filepath.Join(dir, "wechat-session.dpapi"))
	schedule := &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json")}
	artifacts := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	experts := &expertStore{prefs: store, path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json")}
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	control := newControlService(nil)
	updater := newOnlineUpdater(dir)
	trayCtl := newTrayController(store)
	voice := newVoiceService(filepath.Join(dir, "voice-dafeiyu"), nil)
	browserSvc := newBrowserService(dir)
	localMCPServer := &localMCP{dir: dir, room: room, pairing: pairing, browser: browserSvc}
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
		next = trayCtl.middleware(updater.middleware(redactMiddleware(control.middleware(voice.middleware(knowledge.middleware(usage.middleware(connectors.middleware(experts.middleware(artifacts.middleware(schedule.middleware(desktopQR.taskListMiddleware(desktopQR.middleware(next)))))))))))))
		next = skillTask(skillDownload(skillsCatalog(next), skills), skills)
		// REA 逆向：内置中文技能安装 + 工具检测 + MCP 真握手（wails_rea.go）。
		next = reaMiddleware(next, skills, connectors)
		next = chatDocx(providerIcons(cliDiscovery(next, nil), nil))
		if pairing != nil {
			next = pairing.desktopPair(pairing.tasks.desktop(next))
		}
		return browserSvc.middleware(localMCPServer.desktop(onboarding.middleware(room.desktop(magpiePreview(store.middleware(projectStore.middleware(provider.middleware(chat.middleware(next)))))))))
	}}})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "研伴", URL: "/index.html?runtime=wails", Width: 1000, Height: 700})
	applyWindowIcon(win)
	trayCtl.setup(app, win, appIcon)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
