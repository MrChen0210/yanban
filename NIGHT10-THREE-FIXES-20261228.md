# 三处修复同步服务器构建真机复验（2026-12-28 13:46–14:06 CST）

未发布、未推 GitHub。服务器 180.97.221.37，SSH `-i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes`（代理瞬断多次，重试/计划任务绕行）。

## 同步与构建
- 本地全量打包（除 .git/accept-20261228，828 条目，7.0MB）scp 到 `D:\Tools\yanban-sync-three.tgz`；服务器旧代码备份 `D:\yanban-backup-20261228-1352-three`，robocopy /MIR 镜像到 `D:\yanban-1.3.27`（robocopy exit=1=有复制无失败）。
- 四个关键文件 SHA256 服务器与本地一致：ui/task6-bridge.js `4AF1350D…E1842`、ui/polish.css `7300E470…E5D9`、ui/index.html `E7EAA104…1870`、ui/wails-room-bridge.js `6C959BE1…07EB`。本地 grep ui/ 无「当前生效/同时生效/系统自动切换」。
- 服务器 go1.26.0 `go vet ./...` exit=0，`go build` exit=0，exe 44,802,560 字节 SHA256 `8DBB1092…4A9D`（`D:\Tools\yanban-build\yanban.exe`，旧版留 yanban-prev-three.exe）。日志 `D:\Tools\accept-20261228\three-build.log`。
- 真机：重启 watcher（会话1 UIA 真点+截图，13:52 起 50 分钟）后启动新版；驱动脚本经计划任务 Interactive 会话1 执行（SSH 长连接被代理掐、分离进程被回收，故用此法，验完已删四个 YanbanDriveThree* 任务）。截图 94–118 号在服务器 `D:\Tools\accept-20261228`，本地副本 accept-20261228/。验完已关 yanban 进程（taskkill 确认无进程）。Magpie/Clash 未动。

## 三处判定
1. **插件 tab 白底白字：PASS**。专家（95）、专家团（96，左侧「专家」未选灰字+选中「专家团」深色字均可见）、技能（97）、连接器（98）选中 tab 文字全深色可见，再切回专家（99）正常。无黑按钮、无裁切回归。
2. **当前生效残留：基本 PASS，1 处语义残留**。助理协作窗口（100）无「当前生效」，空房间拦截文案在；设置·助理（101）Muse/Dot/小豆/自定义助理全「未连接」+连接按钮，无「当前生效/同时生效/系统自动切换」，UIA 全文无此三词，协作卡「共享记忆 0 条…」在。**残留：助理页下方「协作窗口」说明仍写「多个助理可同时接入；同一时刻只一个生效，切换由系统自动完成。…」（ui/index.html:6250，UIA dump 实测）**，与删当前生效定版语义冲突，需再清这一句。
3. **数据导入真 bug：PASS**。设置·数据管理选 bad-backup.zip（服务器现成，134 字节）显示「已选择：bad-backup.zip」（113），点「校验并导入」直接出「导入失败：backup_unexpected_entry: 备份包包含未知条目：bad-backup.txt」（114），窗口清单无文件选择器重开。再选自制真备份 good-backup.zip（manifest+data/preferences.json，放 D:\Tools\accept-20261228）点校验，出「校验结果：ok: true / valid: true / verified_count: 1」+「导入并恢复？」确认弹窗（117），点取消后「已取消导入。」（118），未真恢复、未覆盖数据。
   - 过程注：第一轮驱动用「对话框打字全路径+回车」没选上文件（只导航到文件夹，103–110 号），双击条目也只高亮；改单击条目+点「打开」后选上（111–118 号）。这是验收驱动手法问题，非产品 bug；无文件时点校验只 toast「请先点选择备份文件」不重开选择器，也顺带验到。

## 不回归（顺带所见）
- 首页未登录通用头像（94）；插件专家卡/连接器 5 卡未配置诚实；协作空房间「还没有助理成员」+去连接助理真跳设置助理页；设置数据管理其余入口在。未做全页逐项回归。

## 未验
深色主题下插件 tab 文字（只验浅色）、真助理回连后已连接亮起、真恢复覆盖数据（按要求取消）、路径填法导入、差分升级、UAC/SmartScreen、主人机器视觉。

## 追加：最后一句语义残留同步复验（2026-12-28 14:07–14:15 CST）

未发布、未推 GitHub。只同步 `ui/index.html` 一处文件。

- 同步：服务器旧文件备份 `D:\Tools\accept-20261228\index.html.bak-20261228-last`（旧 SHA `E7EAA104…1870`）；新版覆盖 `D:\yanban-1.3.27\apps\yanban-desktop\ui\index.html`，服务器 SHA256 `EF0940B630CB2AE5344ECFDE6134A6BED85F1F680795C433A4FB1738A15E8E0F`，与本地一致。
- 构建：go1.26.0 `go build` exit=0，exe 44,802,560 字节 SHA256 `A759A21A…F48D`（`D:\Tools\yanban-build\yanban.exe`，旧版留 yanban-prev-last.exe）。日志 `last-build.log`（本地副本 accept-20261228/）。
- 真机：watcher（会话1，13:52 起仍 Running）启动新版，助理协作（120）→去连接助理→设置·助理（121）；PGDN/点滚动条未滚（122–126），改 UIA ScrollIntoView 把协作窗口卡滚进视口（127/128），悬停其「?」拍到说明全文（129/130）。截图 119–130 号服务器 `D:\Tools\accept-20261228`，本地副本 accept-20261228/。
- **判定 PASS**：协作窗口说明悬停实拍为「多个助理可同时接入，都可以直接布置任务。无关联任务可同步进行，同文件/同接口/同资源冲突时排队等待；交接复验双方确认后才交付。接入的助理自动进入小房间，可互发消息。」UIA 全文「只一个生效/切换由系统/当前生效/同时生效/系统自动切换」命中均为 0，新文案命中 1。助理列表 Muse/Dot/小豆/自定义助理仍全「未连接」+连接按钮（121/127），共享记忆 0 条在。
- 撤销确认新文案「撤销后它将不能再接收任务」只在源码/SHA 层确认（本地 grep index.html:8064，服务器文件与本地同 SHA），未真机点撤销（无已连接助理可撤）。验完已关 yanban（taskkill 确认无进程），本轮四个 YanbanDriveLast*/Scroll/Hover 计划任务已删；Magpie/Clash 未动。
