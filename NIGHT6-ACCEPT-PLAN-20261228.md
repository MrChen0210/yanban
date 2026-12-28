# NIGHT6 服务器真机验收方案实查（2026-12-28 11:00 CST，只读实查，未改代码/未同步/未发布）

实查方式：SSH 只读命令（`administrator@180.97.221.37`，会话 0）+ 本地仓读源码。未动 Clash/Magpie 配置，未杀任何进程，未发模型对话（Magpie 只 GET /v1/models）。唯一非纯只读动作：Edge headless 探针一次（`--dump-dom about:blank`，临时 profile 用后已删），为验证会话 0 能跑浏览器验收。

## 0. 结论速览

| 项 | 实查结果 |
|---|---|
| Edge | 有，`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`，版本 159.0.4402.78；Chrome 无 |
| WebView2 Runtime | 有，注册表 pv=159.0.4402.78（Wails 窗口能起的前提满足） |
| 交互式桌面会话 | 有且已登录未锁屏：console 会话 1 = Administrator 活动，explorer.exe+dwm 在会话 1，无 LogonUI（未锁屏）；SSH 在会话 0（services），看不到也点不到会话 1 的 GUI |
| 屏幕 | Microsoft Basic Display Adapter，1024×768；研伴窗口 1000×700（`wails_main.go:320`，标题「研伴」，URL `/index.html?runtime=wails`），基本铺满，截图可用但余量小 |
| 现有 exe | `D:\Tools\yanban-build\yanban.exe`，42,605,568 字节，今早 08:43:18 构建，SHA256 `117978E3D7CF3905CB416CAB8CD01A6BD3E989366277AD37BA20549EDAFF7239`（与 `D:\Tools\yanban-acceptance2-20261228.log` 记录一致）；当前无 yanban 进程在跑 |
| exe 版本资源 | FileVersion/ProductVersion 都是 **1.3.24**，与 version.json 的 1.3.27 不一致（resource_windows_amd64.syso 未跟版）——验收时「关于」页显示什么要重点看，这本身是个待修项 |
| 服务器代码 | `D:\yanban-1.3.27`，今早 NIGHT3 轮已同步到与当时本地 1225/1225 哈希一致并全量 vet/build/test exit=0（08:46，见 NIGHT3-ACCEPTANCE）；此后本地多轮改动未同步，08:43 的 exe 不含今早后续改动 |
| 构建工具 | Go 1.26.0（`D:\Tools\go`）、Node v22.14.0（`D:\Tools\node`）、`D:\Tools\gopath\bin\wails3.exe` 存在（`wails3.exe version` 无输出，构建不依赖它，现有构建是纯 `go build`，见 `D:\Tools\build-yanban.ps1`） |
| Magpie | 127.0.0.1:3425 监听中（PID 38412），/v1/models 返回 2 个 WorkBuddy 模型，均为非免费（见 §4） |
| 数据目录 | `%APPDATA%\cn.yanban.app`（`wails_main.go:55-59`），现存 12-26 的旧数据（conversations.json 85B、onboarding.json、whatsnew-seen.json、updates\yanban-1.3.22-setup.exe 等）；AppData\Roaming 下还有一堆 1 字节的 yanban-*.exe 残留文件（12-25/26，非真产物，验收别认错） |
| 磁盘 | C 盘剩 24GB，D 盘剩 146.3GB，够用 |
| Python | 只有 WindowsApps 商店桩（python.exe/python3.exe），不可靠，自动化别指望它 |
| UIA/截图组件 | UIAutomationClient/Types、System.Windows.Forms、System.Drawing 程序集都在（.NET Framework64 v4.0.30319），PowerShell 截图+UIA 点击路线成立 |

**验收前必须先拍板一件事**：验 08:43 现有 exe（不含今早后续本地改动），还是先同步最新本地→服务器重建再验。建议后者：同步机制现成（`D:\Tools\yanban-sync-stage` + apply-sync.ps1，NIGHT3 用过），重建只要约 12 秒（build）+ vet 约 4 秒；不然验的不是主人现在这版，结论作废一半。本报告不执行同步，等父代理定。

## 1. YANBAN_TEST_EDGE 浏览器验收测试

共 4 个文件用这个环境变量（不设就 Skip，所以今早全量 test exit=0 里它们大概率是跳过的——**这批浏览器验收今早没真跑过**，是本轮要补的）：

| 文件 | 测试 | 覆盖 |
|---|---|---|
| `wails_browser_windows_test.go` | TestWailsProjectBrowser | 最大的一条：httptest 起真后端中间件（preferences/projects/provider/chat/room/skills/微信QR fixture/Magpie 配额 fixture/CLI 发现 fixture）+ 静态 ui，Edge headless 打开 `/smoke` 驱动 iframe 真点：外观/字号落盘生效、项目新建→改名→重载恢复→删除、对话新建→发消息（离线 fixture 回复）→重载恢复→删除、provider 页 CLI 检测/厂商预设/图标抓取/拉模型列表/搜索过滤/保存后 Key 不回显、保存模型进对话可选且默认不选付费模型、Magpie 配额 72% 显示、流式增量+停止+部分回复恢复、附件（坏 PDF 拦发送、txt/docx 抽取落盘）、技能附加发送、协作房间发消息落盘、workbench 导航 7 页（projects/chat/room/plugins/provider/magpie/cloud）逐个跳转+选中态、微信 QR 开/取消/确认、手机任务列表渲染、动效 CSS 规则、510px 紧凑布局无横向溢出、全程无 lastError |
| `wails_plugins_windows_test.go` | TestPluginNavigationInEdge | 插件页三 tab、键盘方向键切 tab、侧栏选中态等 |
| `wails_room_pair_browser_windows_test.go` | TestWailsRoomPairBrowser | 协作配对页浏览器冒烟（假 relay） |
| `wails_workbench_motion_windows_test.go` | TestWailsWorkbenchMotion… | workbench 真导航/动效 |

跑法（服务器上，SSH 会话 0 直接跑，不需要交互桌面——已实测 Edge `--headless=new` 在会话 0 能出 DOM）：

```powershell
$env:GOROOT='D:\Tools\go'; $env:GOPATH='D:\Tools\gopath'; $env:GOCACHE='D:\Tools\gocache'; $env:GOMODCACHE='D:\Tools\gopath\pkg\mod'
$env:YANBAN_TEST_EDGE='C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe'
Set-Location D:\yanban-1.3.27\apps\yanban-desktop
D:\Tools\go\bin\go.exe test -count=1 -run 'TestWailsProjectBrowser|TestPluginNavigationInEdge|TestWailsRoomPairBrowser|TestWailsWorkbenchMotion' -v -timeout 10m .
```

注意：① 全部 fixture，不碰真 Magpie、不烧额度；② 主测试内部 35 秒超时，Edge 冷启动慢可能误报，失败先重跑一次再定性；③ 它验的是「后端中间件+前端页面」在真 Edge 里的真点真落盘（临时目录），**不等于** Wails 窗口真机——窗口壳、托盘、单实例、WebView2 宿主、原生文件对话框这些它都覆盖不到，必须靠 §2 的 GUI 真点补。

## 2. 交互会话 GUI 真点 + 截图方案

### 现状与限制

- SSH 登录落在会话 0（services），与会话 1 桌面隔离：在 SSH 里直接启动 yanban.exe，窗口会开在会话 0 的不可见桌面上，截不到、点不到，还会占住单实例锁（`acquireSingleInstance`）挡住后面真启动。**不要**在 SSH 里直接跑 exe。
- 会话 1 已登录、未锁屏、explorer 在跑，条件齐备。
- 现成先例：计划任务 `YanbanMagpie`、`YanbanClashVerge` 都是 `LogonType=Interactive`、用户 Administrator，正在会话 1 里跑 GUI——这条路在本机已验证通。`YanbanBuild20261228`（Interactive/Highest，今早 08:22 跑过 result=0）也是同款。

### 推荐执行方式（验收轮次照此做，本报告不执行）

1. 写验收脚本 `D:\Tools\yanban-accept-gui.ps1`（PowerShell 5.1），内容：设环境变量→启动 `D:\Tools\yanban-build\yanban.exe`→等窗口出现（轮询进程 MainWindowHandle/标题「研伴」）→逐步操作+截图到 `D:\Tools\accept-shots\NN-页面.png`→写日志文件供 SSH 回读。
2. 注册一次性计划任务触发它：`New-ScheduledTaskPrincipal -UserId Administrator -LogonType Interactive -RunLevel Highest`，`Start-ScheduledTask` 立即跑；跑完 `Unregister-ScheduledTask` 清掉。任务只碰 yanban.exe，不碰 Clash/Magpie。
3. 截图（会话 1 内执行才有效）：
   ```powershell
   Add-Type -AssemblyName System.Windows.Forms,System.Drawing
   $b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds
   $bmp=New-Object System.Drawing.Bitmap $b.Width,$b.Height
   $g=[System.Drawing.Graphics]::FromImage($bmp)
   $g.CopyFromScreen($b.Location,[System.Drawing.Point]::Empty,$b.Size)
   $bmp.Save('D:\Tools\accept-shots\01-home.png')
   ```
4. 点击/输入两条路，优先 A，B 兜底：
   - **A. WebView2 远程调试（CDP）**：启动 exe 前设 `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=9222`（WebView2 标准机制），然后从 SSH 会话 0 用 HTTP/WebSocket 连 127.0.0.1:9222 驱动 DOM（点按钮、填输入、读状态、截图走 Page.captureScreenshot）。精度最高、能断言 DOM 与落盘，不靠坐标猜。风险：app 是否透传该环境变量需在验收第 0 步实测（连不上就降级 B）；端口只绑本机，验完关 exe 即消失。
   - **B. UIAutomation + 坐标点击**：PowerShell 加载 UIAutomationClient，按 Name（aria-label 多数齐全，见 §5）找元素 Invoke；找不到的用截图坐标 + `mouse_event`/`SendKeys`。WebView2 的 UIA 树能透出 DOM 可访问性节点，但完整度不如 CDP，坐标法在 1024×768 下窗口近全屏、布局固定，可行但脆。
5. 退出：默认 `close_behavior=ask`，点关闭会弹确认框——这本身是验收项；验完选「退出」或脚本 `Stop-Process` 只杀 yanban.exe（验收轮次执行，本报告未杀任何进程）。注意托盘常驻（trayCtl），关窗≠退出进程，收尾要确认进程真没了、单实例锁释放。
6. 数据隔离：现有 `%APPDATA%\cn.yanban.app` 是 12-26 旧数据，onboarding 已完成、可能带旧登录态。要验「全新安装默认状态（未登录、通用头像、无写死个人信息）+ 引导页」，须先把该目录改名备份（如 `cn.yanban.app.bak-20261228`）再启动，验完恢复。**这一步动数据，需父代理/主人点头**；不点头就只验现有数据状态，默认状态项记未验。

### 这条路验不了的（明说）

UAC/SmartScreen（散装 exe 不走安装器，本来就不触发）、安装/覆盖升级/卸载全程、真微信扫码、CLI 逐家真登录、麦克风语音（服务器无音频设备）、主人机器的真实视觉与分辨率。差分在线升级只能验「检查更新」按钮真发请求真回结果，不真下载安装。

## 3. 现有构建产物清单

- 主产物：`D:\Tools\yanban-build\yanban.exe`（见 §0）。今早两轮：第一轮 test FAIL（设置 font_scale 等 2 项，已修），第二轮 vet/build/test 全 exit=0，即现存这份。
- 旧安装包：`%APPDATA%\cn.yanban.app\updates\yanban-1.3.22-setup.exe`（8.2MB，1.3.22），是更新缓存，不是本轮目标。
- 残留假文件：`%APPDATA%\` 下 11 个 1 字节 yanban-*.exe（12-25/26），忽略，顺手清理需另行批准。
- 备份：`D:\yanban-backup-20261228-0820`、`-0822`、`-acceptance`，同步覆盖前的安全网，已有。
- 日志：`D:\Tools\yanban-build-20261228.log`、`yanban-acceptance-20261228.log`、`yanban-acceptance2-20261228.log`。

## 4. Magpie 现状（只 GET，未发对话）

`GET http://127.0.0.1:3425/v1/models` 正常返回 2 个模型（主人今早配的 WorkBuddy，非免费）：

| id | 显示名 | 上下文 | 推理等级 | 价格（prompt/completion，每 token） | free |
|---|---|---|---|---|---|
| `workbuddy/deepseek-v4.1-flash` | DeepSeek V4.1 Flash | 1,000,000 | none/low/high/max | 0.00000015 / 0.0000006（≈$0.15/$0.60 每百万） | false |
| `workbuddy/kimi-k3.2-flash` | Kimi K3.2 Flash | 1,000,000 | low/medium/high/xhigh/max | 0.0000003 / 0.0000012（≈$0.30/$1.20 每百万） | false |

两者都支持 text+image 输入、tools、reasoning。研伴侧默认网关就是 `http://127.0.0.1:3425`（`wails_magpie_models.go:29`），模型页应能直读出这 2 个、不写死假模型——这是验收项。
真对话只发一条短消息（主人已定）：选 deepseek（便宜一半），如「只回复：验收通过」，预期用量几十 tokens 量级、费用可忽略但非零；证据=界面流式回复 + `usage-events.json` 新增一条 + 模型用量面板数字变化。发之前先确认界面选中的就是该模型，别误发到别的渠道。

## 5. 页面与入口清单（本地 ui/index.html，8287 行，入口 `/index.html?runtime=wails`）

主壳结构：左侧栏 + 主区多页切换（JS 内联 NAV 定义）+ 一批 overlay 弹窗。另有 wails-*.html 独立页（chat/provider/magpie/room/plugins/artifacts/knowledge/schedule/usage/cloud）由 workbench 导航互链，属旧壳/辅助页，浏览器验收测试覆盖其中多页；真机主验 index 主壳，独立页抽查能打开即可（是否仍有入口可达，验收时确认，无入口的记「不可达」不算假功能）。

- **侧栏**：新建 / 项目 / 知识库 / 产物 / 插件 / 助理协作；最近使用+查看全部；搜索对话；底部：登录、设置（Ctrl+Shift+,）、未登录菜单、模型用量、发现新版本点击升级（#updateBtn）
- **首页对话**（问候「今天，想一起完成什么？」）：输入框、快捷芯片（周报总结/报错修复/PPT 制作/闲时任务）、模型选择、思考等级、权限档、加号菜单（添加文件等）、发送/停止、附件、上下文用量环
- **项目页** #projectsPage：新建项目（#projNewBtn）、搜索、排序、项目卡（更多菜单：重命名/删除等）、项目弹窗 #projOverlay；编排视图 #orchView
- **知识库**（NAV library）：导入/搜索/条目管理（knowledge-bridge/knowledge-go 接后端）
- **产物页** #artifactsPage：搜索、排序（#artSortBtn）、列表/网格（#artViewBtn）、产物面板 #artPanel（预览/源码切换、保存为新版本、版本菜单、收藏、固定、分享、下载、更多）、分享弹窗（链接/提取码/有效期 7天·30天·长期/二维码）、重命名弹窗、回收站
- **插件页** #pluginsPage：专家/技能/连接器三 tab、添加（#plugAdd）、插件弹窗 #plugOverlay
- **助理协作页** #collabPage：消息流、输入框（@ 点名）、加号菜单（上传文件/文件夹）、全部停止、麦克风；连接助理引导 #asstGuideOverlay（复制提示词/允许连接/拒绝/跳过→设置模型）
- **设置** #settingsOverlay：通用 / 个人主页 / 外观 / 个性化 / 记忆与进化 / 智能体 / 模型（providers，含添加提供方 #provOverlay、Magpie）/ 助理 / 浏览器 Beta / 设备连接 / 对话流 / 数据管理 / 定时任务（task23 桥注入）/ 关于（版本+检查更新按钮）/ 获取帮助；设置内搜索
- **模型用量** #usagePanel（侧栏 #usageBtn）
- **登录** #loginOverlay：微信扫码 / 邮箱密码 / 注册 / 绑邮箱验证码（#bindCodeBtn 发送验证码）
- **语音** #voiceOverlay：免提/按住说话、语速档、本地模型下载（按钮文案「即将推出」——真机确认是否如实标注）、试听
- **其他弹窗**：搜索 #searchOverlay、确认删除 #confirmOverlay、云端记忆 #memOverlay、更新日志 #changelogOverlay、重启提示 #restartOverlay、首次引导 #setupOverlay（连接助理→设置模型）、上下文用量 #ctxPanel
- **窗口**：最小化/最大化/关闭（data-win），关闭默认弹确认（close_behavior=ask），托盘常驻

后端落盘文件（`%APPDATA%\cn.yanban.app` 下，验收核对 mtime/内容增量）：conversations.json、projects.json、preferences.json、knowledge.json、artifacts.json、room.json、shared-memory.json、usage-events.json、scheduled-tasks.json、connectors-state.json、experts-state.json、ecosystem-state.json、model-config.dpapi / provider-presets.dpapi / connector-credentials.dpapi / wechat-session.dpapi（DPAPI 密封，只看存在与 mtime，不读明文）。后端路由面很大（/migration/* 引用 294 处），矩阵只验用户路径，不逐路由。

## 6. 逐页真点验收矩阵草案

证据分三层：**界面**（截图/DOM 状态）、**落盘**（数据文件增量）、**后端**（/migration 响应或日志）。「已自动化」= 今早全量 test 或 §1 浏览器测试覆盖，真机只抽查不重复深挖；「必须真机」= 只有 GUI 真点能证。

| # | 页面/入口 | 操作 | 预期真生效证据 | 落盘/后端证据 | 层级 |
|---|---|---|---|---|---|
| 1 | 启动 | 双击等价启动 exe | 窗口 1000×700 出现、无黑框、启动页收起、首页问候+输入框可打字 | 进程在会话 1；数据目录文件被读 | 必须真机 |
| 2 | 默认状态（需数据隔离批准） | 备份改名数据目录后启动 | 未登录+通用头像、无主人姓名头像写死、引导页出现且每步有下一步 | 新建 cn.yanban.app 及初始文件 | 必须真机 |
| 3 | 首页·模型选择 | 点模型 pill | 列表真读 Magpie 2 个 WorkBuddy 模型（名称/上下文对得上 §4），无假模型 | /migration/magpie-models 真请求 | 必须真机 |
| 4 | 首页·真对话（只发一条） | 选 deepseek，发「只回复：验收通过」 | 流式回复渲染、停止按钮出现又消失、回复完整 | conversations.json 新增；usage-events.json 新增一条 | 必须真机（烧少量额度） |
| 5 | 首页·思考等级/权限档 | 切换思考等级、权限四档 | 选中态即时变化、重开界面保持 | preferences.json 字段变化 | 真机抽查（落盘已自动化） |
| 6 | 首页·加号菜单/附件 | 加号→添加文件，选一个 txt | 文件芯片出现、可移除；坏文件拦发送有提示 | 发送后附件随对话落盘（可与 #4 合并省额度：附件+短消息一条发完） | 真机抽查（已自动化） |
| 7 | 最近使用/查看全部/搜索 | 点查看全部、搜刚发的对话关键词 | 列表含新对话、搜索命中、点开恢复全文 | conversations.json 读取 | 必须真机 |
| 8 | 项目页 | 新建项目（填名/描述/指令）→改名→删除 | 卡片出现/更新/消失，重启后状态一致 | projects.json 增删 | 真机抽查（浏览器测试已全覆盖，验窗口壳内一致） |
| 9 | 项目·群/bot 入口 | 进项目看 bot/编排入口（#orchView） | 入口可达、状态如实（未接通就明说，不装做好） | — | 必须真机（定版功能，重点看假功能） |
| 10 | 知识库 | 打开、导入一个小文件、搜索 | 条目出现、搜索命中 | knowledge.json 增量 | 必须真机 |
| 11 | 产物页 | 打开列表、点开一个产物、预览/源码切换、导出一种格式 | 面板渲染真内容、导出文件真落盘能打开 | artifacts.json；导出文件存在 | 必须真机 |
| 12 | 产物·分享/回收站 | 点分享看弹窗（链接/提取码/有效期/二维码位）、删一个产物进回收站再恢复 | 弹窗字段齐全如实（二维码未接通须如实标注，NIGHT3 已知 qr 为 null）、回收站可恢复 | artifacts.json 状态变化 | 必须真机 |
| 13 | 插件页 | 三 tab 逐个点、搜索、点添加 | 列表真数据（专家/技能/连接器）、添加流程有下一步 | experts-state/connectors-state.json | 必须真机 |
| 14 | 助理协作 | 打开、发一条本地消息（不 @ 模型）、看加号菜单/全部停止状态 | 消息渲染、重开恢复 | room.json 增量 | 真机抽查（已自动化） |
| 15 | 连接助理引导 | 设置→助理→连接 | 默认未连接、点连接才生成提示词、可复制、不展示 MCP 细节 | 绑定状态文件 | 必须真机 |
| 16 | 设置·外观/通用 | 切深浅色、字号档、关设置重开 | 全局生效且保持 | preferences.json | 真机抽查（已自动化） |
| 17 | 设置·模型 | 打开 providers、看 Magpie 项、点获取模型 | 真拉 /v1/models 显示 2 个、错误结构化不显 undefined；不保存假 Key | model-config.dpapi mtime（不读明文） | 必须真机 |
| 18 | 设置·数据管理 | 看脱敏/清理入口（只看不真清） | 入口如实、危险操作有确认 | — | 必须真机（只读点验） |
| 19 | 设置·定时任务 | 新建一个远期单次任务→删除 | 列表出现/消失、下次运行时间正确 | scheduled-tasks.json 增删 | 必须真机（不真等触发） |
| 20 | 设置·关于/检查更新 | 看版本号、点检查 | 版本号与实际一致（现 exe 资源 1.3.24 vs 1.3.27，先确认显示哪个）；检查真发请求、结果如实（有/无新版/失败原因），不真下载安装 | /migration 更新路由响应 | 必须真机 |
| 21 | 模型用量 | 点侧栏模型用量 | 面板打开、数字含 #4 那条真用量、非写死 | usage-events.json 聚合 | 必须真机 |
| 22 | 登录弹窗 | 点登录，看微信二维码区与邮箱表单，关掉 | 二维码真渲染或如实报错、表单可填、取消不生效 | 不产生登录态 | 必须真机（不真扫码） |
| 23 | 语音 overlay | 打开看一圈关掉 | 入口如实（本地模型「即将推出」标注在）、不崩 | — | 真机抽查 |
| 24 | 窗口/托盘 | 最小化、最大化还原、点关闭 | 关闭弹确认（ask）、选托盘后进程在、托盘能唤回、选退出进程真没 | 单实例锁释放（再启动能开） | 必须真机 |
| 25 | 独立页抽查 | wails-provider/magpie/usage 等若有入口逐个开 | 能打开不白屏；无入口记不可达 | — | 真机抽查 |
| 26 | 浏览器验收补跑 | §1 命令跑 4 个 Edge 测试 | 全 PASS（失败重跑一次定性） | fixture 临时目录 | 自动化（会话 0） |

执行顺序建议：先拍板同步+重建（§0）→ #26 浏览器测试（会话 0，先行，不占桌面）→ 数据隔离批准后 #2，否则跳过记未验 → GUI 脚本按 #1→#25 顺序真点截图，每步截图+落盘核对 → #4 真消息放在模型确认（#3/#17）之后、只发一条 → 收尾杀 yanban.exe、删计划任务、恢复数据目录、汇总未验项。

## 7. 风险与边界

- 1024×768 下窗口 1000×700，弹窗可能贴边/裁切，截图判读时区分「真裁切 bug」与「分辨率太小」；主人机器分辨率不同，此项结论只对服务器成立。
- CDP 路线（§2A）未实测，先做第 0 步连通性验证，连不上立即降级 UIA/坐标，不硬耗。
- 真消息只发一条、选 deepseek；发前截图确认选中模型与渠道，防误发。
- 不动 Clash/Magpie 配置与进程；计划任务与脚本只碰 yanban.exe 和 D:\Tools 下自有文件；数据目录改名备份须批准且可逆。
- 本方案验的是服务器真机，不等于主人电脑真机；UAC/SmartScreen/安装升级/真微信/CLI 真登录仍属未验，报告结论须分开写。
