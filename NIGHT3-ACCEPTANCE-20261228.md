# NIGHT3 验收修复轮报告（2026-12-28 08:33–08:46 CST）

底版 v1.3.27 + 夜里一/二/三轮未提交改动。**未发布、未推 GitHub。**
服务器 D:\yanban-1.3.27 已同步到与本地逐文件 SHA256 一致（1225/1225）。
**真机 GUI 未验**（无桌面会话逐页真点，明说，见文末未验清单）。

## 1. 服务器原 4 FAIL 逐个根因与修复

### 1.1 Batch8 隐藏启动审计（artifacts_ui explorer 未登记）— 真修
- 根因：夜里二轮新增 `revealArtifactFile` 三处 exec（explorer.exe /select、open -R、xdg-open）未进审计白名单，也没做防黑框处理。
- 修法：新增 `noConsoleWindow`（Windows 只加 CREATE_NO_WINDOW、不设 HideWindow；非 Windows 空操作）。GUI 文件管理器若用 hideConsole 的 HideWindow 会把本应弹出的文件夹窗口一起藏掉，故不用 hideConsole。`revealArtifactFile` 启动前调用它。
- 审计测试按其自身设计登记：`wails_artifacts_ui.go` 入 allowedFiles（附理由注释）、标记识别加 `noConsoleWindow`，并新增断言锁死其标志（CREATE_NO_WINDOW 置位且 HideWindow 不置位）。审计强度不降：启动点仍逐个枚举、未登记者仍 FAIL。
- 本地脚本复刻静态审计全仓：bad=0。服务器 Windows 全量 test 中该测试真跑 PASS。

### 1.2 TestModelListUsesReadOnlyEndpoint — 测试本身过期，改测试 + 生产加固
- 根因：夜里一轮 DeepSeek 修复定版了「手动跟随有限次重定向」（同主机带 Key、跨主机摘 Key、目标须 https、限 3 跳），`wails_provider_fetch_repair_test.go` 已锁定同主机 301 跟随；旧测试仍期望重定向直接报错，两测试互相矛盾，旧测试过期。
- 改测试：同主机重定向改为断言跟随成功且每跳带鉴权头；新增重定向循环用例（超 3 跳 → errModelList，保留通用错误映射覆盖）；请求总数按新行为重算为 10（非标准路径现补 /models 真发请求）；新增 `TestModelListCrossHostRedirectDropsKey` 锁死跨主机摘 Key（此前无测试覆盖）。
- 生产加固：`fetchModelListDetailed` 克隆调用方 client 并强制 `CheckRedirect=ErrUseLastResponse`，手动跟随是唯一重定向策略，调用方 client 默认自动跟随绕不过（也不改调用方原 client）。

### 1.3 Night3 ChaChaPoly 向量不一致 — 快照竞态，非现行代码缺陷
- 根因：服务器 08:22 快照时 `wails_pairing_noise.go` 正在并行改动中（Poly1305 limb 索引 bug 修复 08:22:33 CST 才落盘），快照拿到的是修复前版本。
- 现行代码本地真跑 RFC8439 §2.8.2 向量 PASS，连跑 5 次稳定；同步最终版到服务器后全量 test PASS。未改代码。

### 1.4 Night3 Relay panic — 同上快照竞态
- 服务器快照含在途版本，panic 使整包 FAIL。现行代码本地真跑 PASS（中继 rendezvous + 设备配对/调用/撤销），连跑 5 次稳定；同步后服务器全量 PASS。未改代码（仅 §2 的 CRLF 断言归一化与此无关）。

## 2. 全量重跑新露出的 2 FAIL（原 panic 掩盖后续，未放过）

第一轮服务器全量（vet/build 过、test exit=1）原 4 FAIL 已消失，新露 2 个，一并修：

### 2.1 TestRoundTripAndReject（设置 font_scale=0 被静默接受）— 真修生产代码
- 根因：夜里二轮设置重写后 `valid()` 放行 font_scale=0（旧存档缺字段需放行、normalize 补默认 3），PUT 显式带 0 也被 normalize 静默改成 3 冒充保存成功，应 400。
- 修法：`settingsPatch.apply` 对显式提交的 font_scale 校验 1–6 档，越界返回错误（400）；read 路径旧存档缺字段仍补默认，不伤兼容。前端六档取值 1–6 已核对。

### 2.2 TestNight3OrchWorktreePrepareCollectMerge（Windows 合并后内容断言）— 测试可移植性
- 现象：合并成功、文件存在（err=nil），内容与 "new\n" 不等。根因是 Windows git 默认 core.autocrlf=true，合并检出把 LF 转 CRLF。生产代码尊重用户仓库 autocrlf 配置，不是缺陷。
- 修法：断言归一化 CRLF 后比对，失败信息带实际内容。

## 3. 同步与服务器全量结果（真跑）

- 同步前全量哈希对比：本地/服务器各 1225 文件，差异 13 个（快照后并行改动 6 + 本轮修复相关 7）。被覆盖原文件先备份到服务器 `D:\yanban-backup-20261228-acceptance\`（第二轮 2 文件备份在其 `round2\` 子目录），tar 同步后逐文件 SHA256 复核 1225/1225 一致；第二轮 2 文件单独 SHA 核对一致。
- 服务器（D:\yanban-1.3.27\apps\yanban-desktop，工具链 D:\Tools\go 等）：
  - 第一轮：vet exit=0（4.5s）、build exit=0（14.0s，exe 42,604,544 字节）、test exit=1（原 4 FAIL 消失、新露 §2 两项）。日志 D:\Tools\yanban-acceptance-20261228.log。
  - 第二轮（修完 §2 后）：**vet exit=0（4.0s）、build exit=0（12.0s，exe 42,605,568 字节，SHA256 117978E3…FF7239）、test -count=1 ./... exit=0**（包耗时 100.307s，总 119.5s）。日志 D:\Tools\yanban-acceptance2-20261228.log。
- 本地：相关测试在 /tmp 剔 GUI 副本真跑 PASS（ModelList 两项、ProviderFetch 三项、Night3 ChaCha/Noise/Relay/Device/Orch、Store 两项；Relay+ChaCha 连跑 5 次稳定）；`GOOS=windows CGO_ENABLED=0 go vet ./...` exit=0；JS 桥 node --check + wails-task-bridge / wails-provider-bridge 契约测试 PASS。
- Magpie：只确认链路、未发对话烧额度。服务器本机 `GET http://127.0.0.1:3425/v1/models` = 200，9 个免费模型全在（big-pickle、deepseek-v4.1-flash-free 等）。对话上游免费额度已耗尽、429 到明日 08:00 CST（NIGHT3-SERVER 报告已实测），明日 08:00 后复测一条对话闭环。

## 4. 逐功能验收清单

### 已验（自动化测试真跑 / 服务器实测，注明层级）
- [x] Windows 构建：服务器 go vet/build/test 全量 exit=0（§3）。
- [x] 隐藏启动审计：全部 exec 启动点登记且防黑框，explorer GUI 定位只禁控制台不藏窗口（Batch8，服务器真跑）。
- [x] 模型目录拉取：同主机重定向跟随带鉴权、跨主机摘 Key、循环重定向报错、Anthropic x-api-key 头、MiniMax 错误信封、Key 粘贴清理与结构化报错（本地真跑 + 服务器全量）。
- [x] 更新协议：真签名 fixture 验签通过、篡改拒绝不降级、简单清单兼容、yanban-patch CLI 退出码与补丁还原（Night3 测试；fixture 在仓内布局，服务器真跑）。
- [x] pairing 整组：ChaChaPoly RFC8439 向量、Noise 回环/大消息分块/错误 secret 拒绝、TCP 中继 rendezvous + 设备中继配对/调用/撤销、本机端口配对/撤销后拒绝、WSS URL/帧流回环、假 CloudBase 信箱上 Host 邀请→审批→绑定→落盘→工具调用→撤销（Night3 测试，本地 + 服务器）。
- [x] orchestration 隔离层：真 git worktree 创建/改动收集/合并回主工作区/checkpoint 恢复/脏工作区拒绝、计划环检测/setup 检测/hooks 禁用/非 git 复制（Night3 测试；Windows autocrlf 场景已覆盖）。
- [x] 产物主页面接线：新建模板/版本恢复/重命名/收藏/复制/清空回收站/多格式导出落盘/产物位置/分享假 relay 全流程（夜里二轮测试，服务器全量含）。
- [x] 设置落盘：全字段落盘+部分合并+旧存档补默认+非法枚举拒绝+font_scale 越界拒绝（§2.1）。
- [x] 数据管理：自定义脱敏词真替换/还原/落盘、记录不含原文、clear_user_data 计数/日志/设置保留、bot_delete（夜里二轮测试）。
- [x] task16/17/21 桥：JS 契约测试全断言 PASS（推荐只推真实命中、记忆整理只删精确重复、token 明细聚合、未接通项明确抛错等，见 NIGHT3-TASKBRIDGE）。
- [x] Magpie 本体链路：Bun/插件路径/自启路径修复后重启，/v1/models 200、9 模型（服务器实测，NIGHT3-SERVER + 本轮复核）。

### 未验（明说，不冒充）
- [ ] **真机 GUI 逐页真点未验**：构建出的 yanban.exe 未在桌面会话启动点验；复刻页前端等主人确认。
- [ ] 真模型成功回复：Magpie 免费额度耗尽到明日 08:00 CST；DeepSeek 真 Key 未验。
- [ ] 真微信扫码登录/绑邮箱/SES 真发信（模板审核中）；真 CloudBase 分享与信箱；WSS 公网；与 Rust snow 跨实现互通；DPAPI 真机密封。
- [ ] explorer 在文件夹中定位的真机窗口表现（只验了启动标志）；系统浏览器 window.open 落点；内置浏览器 Space 导航；电脑操控驱动真捕获/执行。
- [ ] UAC/SmartScreen/签名/差分真升级/覆盖安装/卸载全程；CLI 逐家真登录不挤本地登录；语音复刻与唱歌；Windows 上 PDF/PPTX 打开效果。
- [ ] pairing Host 未装配进 main（与 room 控制器分工未定）；orchestration 调度/CLI 执行层未移植；control submit/read 未接 chat/delegation；分享/配对二维码 qr 为 null（Go 无 QR 编码器）。
- [ ] Rust 未删任何文件；B 类剩余（local_model/onnx、voice_engine、device_ipc 等）未重写，见 RUST-GO-MAP。
- [ ] 本地预测模型、文件关联注册、系统通知跳转、知识库自动入库等未接通项仍如实标注未接通（见 NIGHT3-TASKBRIDGE 未验清单）。
- [ ] 小程序 1.0.20 真机与提审、account_delete、云函数改动部署现网、RustDesk 主人真连（既有待办，本轮未动）。

## 5. 本轮改动文件
- 生产：`wails_artifacts_ui.go`（noConsoleWindow 调用）、`wails_cli_windows.go` / `wails_cli_other.go`（noConsoleWindow）、`wails_provider_fetch.go`（强制手动重定向策略）、`wails_store.go`（font_scale 显式校验）。
- 测试：`wails_batch8_cli_sandbox_test.go`（审计登记+标志断言）、`wails_model_list_test.go`（重定向规格更新+跨主机摘 Key 新测试）、`wails_night3_rustgo_test.go`（CRLF 归一化断言）。
- 同步到服务器的另 6 个快照后并行文件：`RUST-GO-MAP-20261228.md`、`ui/index.html`、`ui/task16-bridge.js`、`ui/task6-bridge.js`、`ui/wails-task-bridge.js`、`wails_pairing_noise.go`（含 ChaCha 修复最终版）。
- 本报告同步服务器同名位置。未发布、未推 GitHub、未动 Clash/Magpie 配置。
