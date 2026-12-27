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
	// 单实例：同一状态目录只允许一个研伴进程/窗口；第二次启动聚焦已有窗口后直接退出。
	releaseInstance, firstInstance := acquireSingleInstance(dir)
	if !firstInstance {
		focusExistingWindow()
		return
	}
	defer releaseInstance()
	store := &preferences{path: filepath.Join(dir, "preferences.json")}
	onboarding := &onboardingStore{path: filepath.Join(dir, "onboarding.json")}
	projectStore := &projects{path: filepath.Join(dir, "projects.json")}
	projectRoles := &projectRoleService{}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	provider := newProviderSettings(filepath.Join(dir, "model-config.dpapi"))
	chat.provider = provider
	chat.prefs = store // ECC 常驻规则开关
	presets := newPresetStore(filepath.Join(dir, "provider-presets.dpapi"))
	magpie := newMagpieGateway()
	cliMgr := newCLIManager(filepath.Join(dir, "cli-auth"), nil)
	hub := newModelHub(provider, presets, magpie, cliMgr)
	presets.onChange = hub.invalidate
	chat.hub = hub
	shared := &sharedMemory{path: filepath.Join(dir, "shared-memory.json")}
	chat.memory = shared
	room := &roomMessages{path: filepath.Join(dir, "room-messages.json"), owner: "desktop-owner"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pairing, err := openRoomPairDesktop(newRoomRelay(), room, filepath.Join(dir, "room-bindings.dpapi"))
	if err == nil {
		pairing.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "room-tasks.json")}, room: room}
		pairing.windows = &assistantWindows{chat: chat, path: filepath.Join(dir, "assistant-windows.json")}
		pairing.memory = shared
		pairing.gate = &roomGate{path: filepath.Join(dir, "assistant-gate.json")}
		room.gate = pairing.gate // collaboration single/all stop drives the same gate
		go pairing.run(ctx)
	} else {
		log.Print("Room pairing storage unavailable")
	}
	desktopQR := newMiniQRDesktop(filepath.Join(dir, "wechat-session.dpapi"))
	desktopQR.mobileSync = newMobileSyncService(dir, desktopQR)
	schedule := &scheduleStore{path: filepath.Join(dir, "scheduled-tasks.json")}
	artifacts := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	experts := &expertStore{prefs: store, path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json")}
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	chat.usage = usage
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	ecosystem := newEcosystemService(dir, experts, connectors, knowledge, skills)
	chat.ecosystem = ecosystem
	projectRoles.store = newProjectRoleStore(dir)
	projectRoles.hub = hub
	projectRoles.chat = chat
	projectRoles.eco = ecosystem
	projectRoles.usage = usage
	// BATCH16: 全局权限偏好与审批/控制装配（任务级权限优先于全局）。
	ecosystem.prefs = store
	connectors.prefs = store
	connectors.approvals = ecosystem.approvals
	connectors.permissionForTask = ecosystem.resolvePermission
	ecosystem.artifacts = artifacts
	ecosystem.delegation.hub = hub
	ecosystem.delegation.usage = usage
	projectStore.bots = newProjectBots(dir, ecosystem, desktopQR.accountKey)
	if pairing != nil {
		pairing.ecosystem = ecosystem
		if pairing.windows != nil {
			pairing.windows.ecosystem = ecosystem
			ecosystem.teamRunner = pairing.windows
		}
	}
	control := newControlService(nil)
	control.prefs = store
	control.approvals = ecosystem.approvals
	ecosystem.control = control
	updater := newOnlineUpdater(dir)
	ecosystem.updater = updater
	ecosystem.desktopQR = desktopQR
	ecosystem.singleInstanceScope = dir
	trayCtl := newTrayController(store)
	voice := newVoiceService(filepath.Join(dir, "voice-dafeiyu"), nil)
	// BATCH14: 小程序任务桌面端执行器（复用聊天/生态/定时/语音与任务回写通道）。
	desktopQR.executor = &miniTaskExecutor{
		workspaceRoot: filepath.Join(dir, "mini-task-workspace"),
		chat:          chat,
		eco:           ecosystem,
		schedule:      schedule,
		voice:         voice,
	}
	desktopQR.ensureApprovalHook()
	// BATCH18: 定时任务自动调度器（主进程生命周期内自动触发，随应用退出干净停止）。
	scheduleRunner := newScheduleRunner(schedule, chat, store, ecosystem.approvals)
	ecosystem.scheduleRunner = scheduleRunner
	schedule.runner = scheduleRunner
	scheduleRunner.start(ctx)
	defer scheduleRunner.stop()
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
		next = trayCtl.middleware(updater.middleware(redactMiddleware(control.middleware(voice.middleware(knowledge.middleware(usage.middleware(connectors.middleware(experts.middleware(artifacts.middleware(schedule.middleware(desktopQR.taskListMiddleware(desktopQR.middleware(next)))))))))))))
		next = skillTask(skillDownload(skillsCatalog(next), skills), skills)
		// REA 逆向：内置中文技能安装 + 工具检测 + MCP 真握手（wails_rea.go）。
		next = reaMiddleware(next, skills, connectors)
		next = chatDocx(providerIcons(cliDiscoveryWithManager(next, cliMgr), nil))
		// 后端真能力路由：桌面核心/模型目录/厂商预设/Magpie/共享记忆/生态选择。
		next = ecosystem.middleware(hub.middleware(memoryMiddleware(shared)(presets.middleware(magpie.middleware(next)))))
		if pairing != nil {
			next = pairing.desktopPair(pairing.tasks.desktop(next))
		}
		return projectRoles.middleware(browserSvc.middleware(localMCPServer.desktop(onboarding.middleware(room.desktop(magpiePreview(store.middleware(projectStore.middleware(provider.middleware(chat.middleware(next))))))))))
	}}})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "研伴", URL: "/index.html?runtime=wails", Width: 1000, Height: 700})
	applyWindowIcon(win)
	trayCtl.setup(app, win, appIcon)

	if err := app.Run(); err != nil {
		scheduleRunner.stop()
		log.Fatal(err)
	}
}
