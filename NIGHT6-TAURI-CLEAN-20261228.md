# NIGHT6 Tauri 残留清理（2026-12-28）

结论：前端运行时已全是 Wails。`grep -ri tauri apps/yanban-desktop/ui`（js/html/css）零命中；
`grep -ri tauri apps/yanban-desktop/*.go` 非测试文件零命中。全仓 565 处 → 31 处（不含本报告自身提及），
剩下全是历史文档、专家数据话题、1 处测试 banned 断言（见「保留」）。
未发布、未推 GitHub、未同步服务器。未回滚前几轮任何改动。

## 删了什么

### 1. 已加载但整文件死的旧桥（10 个 JS + index.html 对应 script 标签）

逐个核过替代件后删除，界面入口都有 Wails 真实现接住：

| 删除 | 原功能 | 现行替代（已核引用） |
|---|---|---|
| chat-bridge.js | 对话发送/最近列表 | index 内联发送链（/migration/chat 流式）+ loadRecentConversations/openRecent；其开头清 recents 的副作用 index 内联已有（recents=[] + renderRecents） |
| knowledge-bridge.js | 知识库页 | knowledge-go.js（YanbanKnowledgeGo，/migration/knowledge） |
| task7-bridge.js | 浏览器/设备页 | browser-panel.js + index smBrowserHtml/smDevicesHtml（设备页读 /migration/wechat/qr 真登录态，小程序入口标即将推出） |
| task8-bridge.js | 编排面板 | index smOrchestrateHtml/initOrchestrateUI（delegate_task + list_delegation_runs） |
| task11-bridge.js | 专家/技能/连接器/插件页 | index openPlugins + experts-repo.js/skills-repo.js/connectors.js（主人已定删单独页、插件页 ZCode 布局） |
| task12-bridge.js | 账号/登录/记忆页 | wails-guide.js（__t12）+ task6 smAccountHtml/smMemoryHtml |
| task15-bridge.js | 托盘/更新/帮助/关于 | tray.js + update.js（__yanbanAboutHtml）+ index smHelpHtml |
| task18-bridge.js | 智能体页/上下文环/语音 | task6 smAgentHtml/initAgentUI + ctx-ring.js + voice-bridge.js |
| task20-bridge.js | 全部对话/附件/@唤起 | wails-attachments.js（附件）+ 新增 wails-all-chats.js（全部对话，见下） |
| pairing.js | 助理配对页 mountPairing | index 助理页 + wails-room-bridge.js；mountPairing 唯一调用方是孤儿 preferences.js。pairing.css 保留（.pair-path/.pair-paths 被 index 助理页用） |

index.html 同步删除上述 script 标签，并收拢死分支：invokeAsst 去旧 invoke 分支
（只走 /migration/ecosystem）；smBrowserHtml/initBrowserUI/smDevicesHtml/
initDevicesUI 去 `window.__task7` 分支；编排去 smOrchestrateHtml 条件、兜底函数
改名转正（smOrchestrateHtml/initOrchestrateUI）；关于/帮助去 __task15PageHtml 分支。

### 2. 孤儿 JS/CSS（无任何 html 加载、无 Go/测试引用，逐个核过）

JS 14 个：app.js、catalog.js、compact.js、expert-directory.js、experts.js、
preferences.js、productivity.js、recent.js、richtext.js、skills.js、startup.js、
usage.js、visual.js、workbench.js。
CSS 11 个：catalog/compact/experts/preferences/productivity/recent/skills/style/
usage/visual/workbench.css（均无 link 引用）。
注：ui/vendor/（mermaid/katex/marked 等 7.3MB）原只被孤儿 richtext/workbench 用，
非 Tauri 残留，本轮保留未删，是否瘦身等主人/父代理定。

### 3. tools/ 历史验收脚本（109 个）

verify-*/final*/probe-*/compare-*/measure-*/accept-*/mock-*/ui_screenshots/
build-task15-update-fixture.ps1 全部删除：都是旧 Rust 版
（target/release/yanban-desktop.exe + CDP）的一次性 GUI 验收脚本，引用的
Rust/安卓/旧桥文件已删，无 CI/文档引用。
保留 5 个：build-catalog.js、build-update-manifest.js（release workflow 用）、
sync-version.js、verify-140-mcp-local.js、verify-140d-mcp-http.js
（cloudbase MCP 本地冒烟，cloudbase 仍在用，无 Tauri/Rust 引用）。

## 改接了什么（死按钮/死链路真接后端）

1. **「查看全部」此前是死按钮**（点击绑定在已删的 task20 里，Wails 下点了没反应）。
   新增 `ui/wails-all-chats.js`：整页全部对话，数据唯一来源
   POST /migration/chat action=list；搜索过滤；点击按 id 精确打开
   （__yanbanOpenConvId + index openRecent）；删除走 action=delete 真落盘并刷新
   侧栏最近列表；新建对话走侧栏导航；Esc/点侧栏关闭；读失败如实报错带重试。
   后端对话记录无置顶/归档/时间戳字段，页面不编造这些状态。
2. **产物卡片贴回对话**：artifacts.js 原靠旧事件推送刷新（Wails 下永不触发）。
   改走 index 已派发的 DOM 事件 yanban:task-done（延迟 450ms）+
   yanban:chat-opened：刷新产物账本并 attachTaskCards 到当前对话；
   artInvoke 只走 __yanbanInvoke。
3. **排队消息发出**：task6 队列原靠旧事件通道 flush（Wails 下排队永不发出）。
   改监听 yanban:task-done 逐条 sendMessage。
4. **附件全局名去旧任务编号**：__t20* → __yanbanAttach*（index/wails-attachments
   同步），__t20ProjectRoles → __yanbanProjectRoles。

## 活文件简化（去死门控/死分支，行为不变）

- 门控删除：assistant-hub/connectors/skills-repo/tray/update/wails-attachments
  去 `if(window.__TAURI__) return;`；wails-guide/wails-projects/
  wails-provider-bridge/wails-room-bridge/wails-task-bridge 只留 runtime=wails 判断。
- invoke 直连：custom-provider-ui/models-ui 只用 window.__yanbanInvoke。
- task6：只走 __yanbanWails；文件关联/字号/项目页的双分支收拢为 Go 版唯一路径
  （文件关联仍如实提示未接通注册表、选择落盘）；项目会话列表旧分支删除。
- task16/17/21：只走 __yanbanTaskBridge 的 invoke/listen；task16 文件关联收拢为
  如实提示、数据页旧覆盖块删除（用 task6 版）；task21 通道切换监听删除
  （Go 后端无此事件源，原本就永不触发）。
- task23：invoke 直连 __yanbanInvoke；定时完成 Toast/记忆维护/召回面板三个旧
  事件监听删除（Go 后端无事件源，原本就死；定时运行记录仍可在定时页读
  schedule_runs_list，记忆维护状态仍在设置页读 memory_maintenance_status）。
- usage-panel：删旧渲染半段（usage_snapshot/usage_history/usage_upload_* 等
  无后端命令的路径，约 245 行），只留 Wails 账本版（/migration/usage +
  Magpie 额度）；内部命名去 wails 前缀（CSS 类 .wails-usage 保留，polish.css 在用）。
- Go 注释口径：10 个非测试 .go 文件的 Tauri 提及改写为现行说法；
  cpDataURIParts 改名 cpDataURLParts（原名含 "tauri" 子串 da-tauri，grep 误报）。
- installer/yanban.nsi 注释去 Tauri 举例；voice-engine/README.md 打包说明改
  Go 安装核心 ExtraFiles；docs/ASSISTANTS.md 加历史文档标注（内容保留作参考）。

## 保留什么及理由

- `wails_connectors_ui_test.go` banned 断言含 `"__TAURI__.core.invoke"`：
  防回归断言，故意保留。
- 历史文档：NIGHT2/NIGHT3-TASKBRIDGE/NIGHT5/RUST-GO-MAP 报告、
  release/RELEASE_NOTES_1.3.26/1.3.27、THIRD-PARTY-LICENSES（Freefall 适配说明）、
  apps/yanban-desktop/VOICE-CALL-NOTES.md、docs/ASSISTANTS.md（已加历史标注）。
- 专家数据 data/agency-agents-zh/experts.json 里「Electron 与 Tauri 桌面应用专家」
  是角色话题本身，不改。
- 内部契约名 __t12/__task6/__task16 等、task6/16/17/21/23 文件名：非 Tauri
  残留，是现行模块名，改名收益低、风险高，保留。
- ui/vendor/ 与 pairing.css：见上。

## 验证结果

- grep：ui（js/html/css）tauri 零命中；*.go 非测试零命中；全仓剩 31 处
  （不含本报告，均为上述保留范围）。
- `node --check`：ui 全部 46 个 JS 过；index.html 3 个内联 script 块抽出检查过。
- JS 契约测试：`node ui/wails-provider-bridge.test.mjs`、
  `node ui/wails-task-bridge.test.mjs` 均过。注：两测试此前已失败（桥演进后
  mock 过期：custom_provider_test_models 改单次后端调用返回数组、
  follow_recommend_generate 改走 ecosystem），与本轮改动无关；已按现行真实
  契约更新 mock，未改桥逻辑。
- `GOOS=windows CGO_ENABLED=0 go vet .` 过（工具链 ~/workspace/go/bin）。
- Go 测试：本机 Linux 缺 gtk4/webkitgtk，`go test` 无法构建运行；
  `GOOS=windows CGO_ENABLED=0 go test -c` 交叉编译测试包过。
  本轮改的三个 UI 契约测试（ECC 文案改断言 index 智能体页、Dot 助理文案
  去 pairing.js、字号/插件注释）已用脚本按断言逻辑模拟核过文件内容。
- index.html 全部 script/link 引用与各 wails-*.html 子页引用逐个核存在，无悬空。

## 未验项

- 真机 GUI 未验：全部对话页打开/删除、产物卡片贴回、排队消息发出、删桥后
  各设置页（浏览器/设备/编排/帮助/关于/智能体/账号/记忆/数据）逐页真点，
  须父代理同步服务器后真机验收。
- Go 测试未真跑（见上），只交叉编译 + 内容模拟。
- 定时任务完成 Toast、通道自动切换提示：Go 后端无事件源，本轮删的是死监听，
  功能本身仍未接通（不假装有）；要做需后端加事件/轮询源，另行排期。
- vendor/ 7.3MB 死重是否删，等定。

## 本轮 git 变更清单（相对开工前 status）

删除（已暂存 D）：ui 孤儿 14 JS + 11 CSS、死桥 10 JS（清单见上）；
tools/ 109 个历史脚本（未暂存 D）。
新增：ui/wails-all-chats.js、NIGHT6-TAURI-CLEAN-20261228.md（本报告）。
修改：ui/index.html、artifacts.js、assistant-hub.js、connectors.js、
custom-provider-ui.js、models-ui.js、skills-repo.js、task6/16/17/21/23-bridge.js、
tray.js、update.js、usage-panel.js、voice-bridge.js、wails-attachments.js、
wails-guide.js、wails-projects.js、wails-provider-bridge.js、wails-room-bridge.js、
wails-task-bridge.js、两个 .test.mjs；Go 非测试 10 文件注释 +
wails_catalog_dl.go 注释、wails_dot_mcp_ui_test.go、wails_ecc_rules_test.go、
wails_font_scale_test.go、wails_rustgo_plugins_test.go；
installer/yanban.nsi、voice-engine/README.md、docs/ASSISTANTS.md。
（仓内其余 500+ 项未提交变更为前几轮，本轮未动。）
