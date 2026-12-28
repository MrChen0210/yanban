# NIGHT3 task bridge 迁移报告（2026-12-28）

任务 C：迁移 Wails 下仍死的 task16/17/18/21。逐个判定，能接真后端就接，
接不了如实标注或下线入口，绝不假功能。只动 `ui/*.js` 与 `ui/index.html`，
未改 Go（因此未跑 `GOOS=windows go vet`；新桥只调现有 `/migration/*` 真端点，
因为新 Go 文件无法自注册路由，改 `wails_main.go` 超出本任务范围）。
未发布、未推 GitHub、未同步服务器。**未验真机**（见文末清单）。

## 总体做法

- 新增 `ui/wails-task-bridge.js`：Wails-only 命令桥，包装已有
  `window.__yanbanInvoke`（未知命令回退旧桥），把 task16/17/21 调用的
  Tauri 命令逐个映射到现有 Go 真端点或本机真实数据计算；后端没有的
  能力明确抛错/标未接通。事件只转发有真实来源的（系统主题
  matchMedia、index 派发的 `yanban:task-done`、task6 派发的
  `yanban:prefs-changed`），其余空订阅，不伪造事件。
- `task16/17/21-bridge.js` 头部改 Tauri/Wails 双通道，复用原 UI 与
  中英字典，不复制。
- `task18` **不整包启用**：它会覆盖 task6 智能体页（丢 ECC 内置规则卡）、
  宣称 Go 后端不存在的操控模式/流式状态/禁止列表强制拦截、与
  `voice-bridge.js` 重复绑语音、与 `ctx-ring.js` 重复上下文环。
  其 Wails 等价件分别落到已有真后端（见 task18 节）。

## task16（B01–B11、B33、B34）

已接真后端：

- B01 英文界面：复用 task16 中英字典双通道启用；本轮新诚实文案已补
  英文条目。
- B02/B03 字体/主题/强调色：task6 已真落盘应用，task16 视觉应用与之
  同表（六档 zoom、强调色变量），系统主题变化经 matchMedia 转发。
- B04 链接打开：`smart`/`in_app` 走内置浏览器面板（`browser-panel.js`
  补 `navigate(url)`，无 Space 先建 Space 再真导航）；`ask` 复用弹窗；
  非 http/https 拒绝。
- B11 专家/技能推荐：本机目录（`__YANBAN_EXPERTS__`/`__YANBAN_SKILLS__`）
  关键词打分，只推真实命中、停用技能不推、无命中不显示；点击真加
  composer chip（index 暴露 `ta._toggleSelect/_selectedChips`），发送时
  带 `expert_id/skill_ids`。机制是本地关键词匹配，不是模型推荐。
- 技能更新：接 ecosystem `update_all_skills`，它实际执行更新（不只是
  检查），文案已改「技能更新完成：处理 N 个」。
- B33 清除对话历史：task6 数据页补入口，先 `export_user_data` 真备份，
  再逐条 `/migration/chat delete`；部分失败汇总报错并给出备份路径。
- B34 导入：ecosystem `validate_user_backup`/`restore_user_backup`
  要求本机文件路径，做路径输入→校验预览→确认→恢复，界面明说
  「文件选择器导入尚未接通」。导出走已有真导出。
- Wails 下跳过 task16 数据页覆盖，保留 task6 数据页（脱敏试一试/
  自定义词/记录不被覆盖掉）。

未接通（如实标注/抛错）：

- B05 文件关联：Go 无注册表端点。选择真落盘，界面与 toast 明说
  「尚未接通、未写入系统」；状态刷新跳过，不刷假状态。
- 通知系统设置跳转：无端点，点击明确提示并给手动路径。
- 系统浏览器打开：Go 无端点，暂用 `window.open(_blank)`，被拦截
  （返回 null）明确报错。**Wails WebView 中实际落点未真机验证**；
  若验收发现会导航走主 WebView，应改为明确未接通并引导应用内打开。
- 启动文件：`startup_open_files_command` 返回空（Wails 无启动文件来源），
  不是已接文件关联。
- 仅保存选择的设置（Go 只落盘、无执行后端，逐项已在界面描述标注
  「尚未接通，仅保存选择」）：锁屏运行、防休眠、开机自启、网络代理、
  自动安装技能、技能/套件自动更新、桌面通知、定时任务通知、
  文件默认打开方式。关闭按钮行为已有 tray 真逻辑，不在此列。

## task17（B19–B22）

已接真后端：

- B19 记忆整理：`/migration/memory` list/delete，只合并归一化后完全
  相同的精确重复（保留第一条），不做语义合并猜测；报告摘要明说
  语义相近未自动合并。报告存 localStorage（最多 20 条），不是后端落盘；
  删除是真后端删除。
- B20 首页推荐：场景标签/prompt 是内置 UI 内容，点击只填输入框；
  个性化项从真实对话标题生成「继续推进「标题」」。推荐开启时隐藏
  静态 `quickChips`，关闭时恢复，避免两套推荐并存。

未接通（如实标注）：

- B22 本地预测模型：Go 无下载/引擎/推理（并行 B 类重写中，不重复造）。
  界面显示「尚未接通」+ 禁用「即将推出」按钮，下载/切换/删除明确抛错。
- B21 对话后续推荐：`follow_recommend_generate` 返回
  `available:false` + 原因，不生成；不用云模型每轮生成（额外 token 成本）。
  事件与反馈存储已接好，本地模型落地后可启用。个性化页文案已改诚实。

## task18（不整包启用，等价件逐项）

- 语音 B40/B41：已有 `voice-bridge.js` 接 Go `/migration/voice`
  （听写/语音对话/设置/音色包），不重复绑。
- 上下文环：`ctx-ring.js` 重写，删写死弧长与静态 0%。基于当前对话
  消息 + 注入记忆 token 粗估并标「估算」；窗口只在 Magpie 真报告
  `context_window` 时显示百分比，未知时只显示估算用量 +「模型未报告
  窗口」。系统提示词/工具/技能标「后端未报告」。面板有「查看本轮
  注入的记忆」入口接 task21。
- 智能体页：保留 task6 页（ECC 三卡真落盘注入、经济模式真选模型）。
  电脑操控开关接 `/migration/computer-control` 真 `state/authorize`：
  开启前确认弹窗、失败回滚、状态行显示授权/阶段/驱动可用性/捕获状态。
- 修正虚假描述：团队管理、Agent 全应用搜索开关明说仅保存选择
  （统一搜索本身存在但不受开关控制）；禁止应用列表明说已保存、
  执行层尚未强制拦截（原「执行层会强制拒绝」是假的，已改）。
- 未接通：操控模式、流式状态、从运行窗口选择、选择 exe、
  接管暂停/恢复、禁止列表强制拦截——命令层明确抛错/标 unavailable，
  界面不展示假状态（`agent_control_status` 未知字段为 null）。

## task21（可靠性/召回/token 明细/预热）

已接真后端：

- 列表预热：真拉 experts/skill_library/connectors，回填全局目录并
  刷新加号菜单。
- 可靠性：逐条 `chat get` 扫描 `partial=interrupted`（list 不带标记；
  对话上限 80 条、每批 10 并行），用户主动 `stopped` 不报中断。
- 断点续跑：按对话 ID 打开（index `openRecent` 优先
  `__yanbanOpenConvId`，同名对话不靠标题猜），等会话就绪后真发送
  「继续上次中断回复」消息（会消耗模型用量）；失败明确报错、按钮
  busy 防重复点。
- 看门狗：index 发送开始/结束派发 `yanban:task-start/task-done`，
  运行超 120 秒只提醒一次。
- 记忆召回可见：Go 每轮注入前 80 条共享记忆、无相关性筛选，界面
  如实标「本轮注入的共享记忆」，按 query 关键词重合排序；删除走真后端。
- token 明细：从 `/migration/usage` 最近 1000 条事件聚合每模型/
  每任务/每智能体；用量面板补按任务/按智能体段。cache read/write、
  reasoning、首字延迟账本未记录，一律 `null`/「未报告」，不显示 0 冒充。

未接通：通道自动切换无真实事件来源，空订阅，不伪造提示。

## 改动文件

- 新增：`ui/wails-task-bridge.js`、`ui/wails-task-bridge.test.mjs`
- 修改：`ui/index.html`（引入新桥、chip 接口、task 事件、按 ID 打开、
  ctx 静态假值、诚实文案）、`ui/task16-bridge.js`、`ui/task17-bridge.js`、
  `ui/task21-bridge.js`、`ui/task6-bridge.js`（prefs 事件、电脑操控授权、
  诚实文案、数据页清除/导入）、`ui/ctx-ring.js`（重写）、
  `ui/browser-panel.js`（navigate）、`ui/usage-panel.js`（按任务/智能体）
- 未改 Go，未回滚他人改动（工作区并行改动保持原样）。

## 验证（真实结果）

- `node --check` 逐个通过：wails-task-bridge、task16/17/21/6、
  ctx-ring、browser-panel、usage-panel。
- `node ui/wails-task-bridge.test.mjs`：全部断言通过（推荐只推真实
  命中/停用不推、记忆整理只删精确重复、首页推荐只来自真实标题、
  token 明细聚合与 cache/reasoning 为 null、记忆整理真删命令、
  本地模型/文件关联明确抛错、链接 smart 应用内/非法协议拒绝、
  可靠性只报 interrupted、记忆召回形状、未知命令回退旧桥）。
- `node ui/wails-provider-bridge.test.mjs`：通过（未破坏旧桥）。
- index 内联脚本 3 块抽出 `node --check` 全部通过。
- 未改 Go，未跑 go vet。

## 未验清单（没验真机，明说）

- 真机 GUI 逐页真点、真实模型回复、Magpie 真模型与 context_window、
  系统浏览器 `window.open` 落点、内置浏览器 Space 导航、电脑操控
  驱动真捕获/执行、文件关联、系统通知、本地预测模型、真实断点续跑
  发送、可靠性扫描在真实数据量下的性能、记忆整理真删除、数据导入
  恢复真文件、UAC/SmartScreen/签名/差分升级、真微信扫码绑邮箱。
- 以上均未验证，不冒充已验；发布前须按逐功能真点验收走一遍。
