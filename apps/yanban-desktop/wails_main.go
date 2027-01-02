package main

import (
	"context"
	"embed"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed ui
var frontend embed.FS

//go:embed ui/yanban-icon.png
var appIcon []byte

func main() {
	// 发布流水线子命令（Rust yanban-patch 的 Go 入口）：不启动 GUI。
	if len(os.Args) > 1 && os.Args[1] == "yanban-patch" {
		os.Exit(runUpdatePatchCLI(os.Args[2:]))
	}
	// llama-server 验收夹具子命令（tools/llama-server-fixture.rs 的 Go 版）。
	if len(os.Args) > 1 && os.Args[1] == "llama-server-fixture" {
		os.Exit(runLlamaServerFixtureCLI(os.Args[2:]))
	}
	// 发布/小工具子命令（Rust yanban-update / agency_convert /
	// yanban-device / yanban-cli / core build.rs 打包的 Go 入口）。
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "yanban-update":
			os.Exit(runReleaseToolCLI(os.Args[2:]))
		case "agency_convert":
			os.Exit(runAgencyConvertCLI(os.Args[2:]))
		case "yanban-device":
			os.Exit(runDeviceToolCLI(os.Args[2:]))
		case "yanban-cli":
			os.Exit(runCLIProto(os.Args[2:]))
		case "yanban-expert-pack":
			os.Exit(runExpertPackCLI(os.Args[2:]))
		}
	}
	// 双击关联文件启动时路径在参数里，界面起来后取走作附件引用。
	platformCaptureStartupFiles(os.Args[1:])
	detachConsole() // GUI 模式不留黑框（CLI 子命令已在上面退出）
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
	// 启动即后台预热 CLI 状态与模型目录：Codex 约 0.1–0.2 秒即可完成并写入内存/磁盘快照，
	// Antigravity 联网取目录较慢但不阻塞界面；打开模型选择器或设置页直接命中快照。
	go func() {
		warmCtx, warmCancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer warmCancel()
		_ = hub.catalog(warmCtx, false)
	}()
	presets.onChange = hub.invalidate
	chat.hub = hub
	chat.contextWindowFor = modelContextWindowCap(hub)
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
	initRedactWords(dir)
	artifacts.shareCreds = func() (string, string, bool) {
		rec, ok := desktopQR.saved()
		if !ok || rec.Access == "" || rec.Expiry <= time.Now().UnixMilli() {
			return wechatAuthEndpoint(), "", false
		}
		return wechatAuthEndpoint(), rec.Access, true
	}
	experts := &expertStore{prefs: store, path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json")}
	usage := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	chat.usage = usage
	// Rust→Go：用量 CloudBase 上行 / 微信加密信封同步 / task21 可靠性层。
	usageUpload := &usageUploadService{dataDir: dir, usage: usage,
		endpoint: wechatAuthEndpoint, clientLabel: "yanban-desktop",
		token: func() string {
			rec, ok := desktopQR.saved()
			if !ok || rec.Expiry <= time.Now().UnixMilli() {
				return ""
			}
			return rec.Access
		}}
	wechatSync := &wechatSyncService{root: dir, accountRaw: func() (string, bool) {
		rec, ok := desktopQR.saved()
		if !ok || rec.User == nil || rec.User.ID == "" || rec.Expiry <= time.Now().UnixMilli() {
			return "", false
		}
		return rec.User.ID, true
	}}
	var task21Svc *task21Service
	if store21, e := openTask21Store(dir); e == nil {
		task21Svc = &task21Service{store: store21,
			complete: func(ctx context.Context, channelID, model, system, prompt string) (string, error) {
				id := channelID + ":" + model
				switch {
				case channelID == "compatible":
					id = "compatible"
				case channelID == "magpie" || strings.HasPrefix(channelID, "magpie:"):
					id = "magpie:" + model
				}
				m, e := hub.resolveModel(ctx, id)
				if e != nil {
					return "", e
				}
				return m.reply(ctx, []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: prompt}})
			},
			listProviders: func() map[string]string {
				out := map[string]string{}
				if st, e := experts.read(); e == nil {
					views, _ := experts.catalog(st, "")
					if raw, e := json.Marshal(views); e == nil {
						out["experts"] = string(raw)
					}
				}
				if list, e := (&skillInstallStore{root: filepath.Join(dir, "installed-skills")}).list(); e == nil {
					if raw, e := json.Marshal(list); e == nil {
						out["skills"] = string(raw)
					}
				}
				if views, e := connectors.snapshot(); e == nil {
					if raw, e := json.Marshal(views); e == nil {
						out["connectors"] = string(raw)
					}
				}
				return out
			}}
		task21Svc.startMemoryMaintenanceScheduler(ctx)
	} else {
		log.Print("task21 store unavailable")
	}
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	if desktopQR.mobileSync != nil {
		desktopQR.mobileSync.stores = &mobileSyncStores{projects: projectStore, chat: chat, artifacts: artifacts, knowledge: knowledge}
		go desktopQR.mobileSync.runAutoSync(ctx)
	}
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	ecosystem := newEcosystemService(dir, experts, connectors, knowledge, skills)
	chat.ecosystem = ecosystem
	room.eco = ecosystem
	projectRoles.store = newProjectRoleStore(dir)
	ecosystem.orchRoles = projectRoles.store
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
	// 旧 Rust 配对绑定恢复（与 room 分文件分 box，不抢帧；新接入走 room）。
	if _, e := startLegacyPairingHost(ctx, dir, pairing); e != nil {
		log.Print("Legacy pairing host unavailable")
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
	// 本地预测模型（llama.cpp 引擎+GGUF 下载/推理生命周期，wails_local_model*.go）。
	localModel := newLocalModelService(dir, store)
	// follow 推荐生成接本地模型真 predict + 聊天存储取轮次
	// （wails_rustgo_follow.go；模型未就绪时如实 available=false）。
	ecosystem.followModel = followManagerAdapter{manager: localModel.manager}
	ecosystem.followChat = chat
	// Rust→Go：浏览器 store/扩展心跳桥/内置包/盾牌/诊断包/平台设置。
	// 平台副作用启动即同步偏好（自启动/防休眠）；保存设置后由
	// platformSettingsMiddleware 拦截 PUT 再同步。
	if e := platformApplyFromPrefs(store); e != nil {
		log.Print("Platform settings unavailable")
	}
	// 技能自动更新：开关开且距上次 ≥24h 时后台真更新（不堵启动）。
	go maybeAutoUpdateSkills(ctx, ecosystem, store, dir)
	var browserStoreSvc *browserStoreService
	if bs, e := openBrowserStore(filepath.Join(dir, "yanban.db")); e == nil {
		browserStoreSvc = &browserStoreService{store: bs, dataDir: dir}
		defer bs.close()
	} else {
		log.Print("Browser store unavailable")
	}
	var extensionSvc *extensionBridgeService
	if bridge, e := startExtensionBridge(filepath.Join(dir, "browser-bridge"), nil); e == nil {
		extensionSvc = &extensionBridgeService{bridge: bridge, dataDir: dir}
		defer bridge.close()
	} else {
		log.Print("Extension bridge unavailable")
	}
	// 退出时的有限收尾：取消后台 ctx、关扩展桥监听、关闭 SQLite 刷盘。
	// 放独立 goroutine 执行，任何一步阻塞都不影响 trayController.quit 的硬退出兜底。
	trayCtl.cleanup = func() {
		cancel()
		if extensionSvc != nil {
			extensionSvc.bridge.close()
		}
		if browserStoreSvc != nil {
			_ = browserStoreSvc.store.close()
		}
	}
	diagnosticsSvc := &diagnosticsService{dataDir: dir, channel: "stable"}
	// 设备页后端（device_ipc.rs）：SQLite 注册表 yanban.db 与 Rust 版
	// 同文件同 schema；Host 本机端口/中继配对，开关同步设置页。
	var deviceSvc *deviceIPCService
	if deviceStore, e := openPairingDeviceStore(filepath.Join(dir, "yanban.db")); e == nil {
		deviceHost := newPairingDeviceHost(deviceStore, deviceHostPort(), devicePairingHandler)
		deviceSvc = newDeviceIPCService(deviceHost, store)
		if _, e := deviceSvc.syncEnabled(); e != nil {
			log.Print("Device pairing settings unavailable")
		}
		go deviceHost.Start(ctx)
		go deviceSvc.watch(ctx)
	} else {
		log.Print("Device pairing storage unavailable")
	}
	localMCPServer := &localMCP{dir: dir, room: room, pairing: pairing, browser: browserSvc}
	localMCPServer.resumeOnBoot()
	// 五协议适配 + 云端目录按需下载（wails_custom_protocol.go / wails_catalog_dl.go）。
	customProtocolSvc := &cpService{presets: presets}
	var catalogSvc *catService
	if catalogStore, e := openCatStore(filepath.Join(dir, "catalog")); e == nil {
		catalogSvc = &catService{store: catalogStore, experts: experts, skills: skills, connectors: connectors}
	} else {
		log.Print("Catalog cache unavailable")
	}
	// 系统通知服务（定时任务产物通知真弹窗，开关在设置·通用·通知）。
	notifySvc := notifications.New()
	platformSetNotifier(func(title, body string) error {
		return notifySvc.SendNotification(notifications.NotificationOptions{
			ID:    "yanban-schedule-" + time.Now().Format("20060102150405.000"),
			Title: title,
			Body:  body,
		})
	})
	app := application.New(application.Options{Name: "Yanban", Icon: appIcon, Services: []application.Service{application.NewService(notifySvc)}, Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(ui), Middleware: func(next http.Handler) http.Handler {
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
		next = usageUpload.middleware(wechatSync.middleware(task21Svc.middleware(next)))
		if deviceSvc != nil {
			next = deviceSvc.middleware(next)
		}
		next = skillTask(skillDownload(skillsCatalog(next), skills), skills)
		next = customProtocolSvc.middleware(next)
		if catalogSvc != nil {
			next = catalogSvc.middleware(next)
		}
		// REA 逆向：内置中文技能安装 + 工具检测 + MCP 真握手（wails_rea.go）。
		next = reaMiddleware(next, skills, connectors)
		next = chatDocx(providerIcons(cliDiscoveryWithManager(next, cliMgr), nil))
		// 后端真能力路由：桌面核心/模型目录/厂商预设/Magpie/共享记忆/生态选择。
		next = localModel.middleware(ecosystem.orchMiddleware(ecosystem.middleware(hub.middleware(memoryMiddleware(shared)(presets.middleware(magpie.middleware(next)))))))
		if pairing != nil {
			next = pairing.desktopPair(pairing.tasks.desktop(next))
		}
		next = projectRoles.middleware(browserSvc.middleware(localMCPServer.desktop(onboarding.middleware(room.desktop(magpiePreview(store.middleware(projectStore.middleware(provider.middleware(chat.middleware(next))))))))))
		next = diagnosticsSvc.middleware(builtinPacksMiddleware(agentShieldMiddleware(next)))
		if browserStoreSvc != nil {
			next = browserStoreSvc.middleware(next)
		}
		if extensionSvc != nil {
			next = extensionSvc.middleware(next)
		}
		next = attachmentAddMiddleware(dir)(next)
		return platformSettingsMiddleware(store)(next)
	}}})
	win := app.Window.NewWithOptions(application.WebviewWindowOptions{Title: "研伴", URL: "/index.html?runtime=wails", Width: 1000, Height: 700})
	applyWindowIcon(win)
	trayCtl.setup(app, win, appIcon)

	if err := app.Run(); err != nil {
		scheduleRunner.stop()
		log.Fatal(err)
	}
}
