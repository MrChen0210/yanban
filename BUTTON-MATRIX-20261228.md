# 研伴发布前全按钮清单（BUTTON-MATRIX-20261228）

> 只读盘点，未改代码。范围：`apps/yanban-desktop/ui/` 全部 html/js（避开 vendor minified）。主入口为 Go 窗口打开的 `/index.html?runtime=wails`（wails_main.go:321），index.html 引用的 31 个 script 为主界面；`wails-*.html` 独立旧页主入口无链接、仅彼此互链，单列一节。

## 口径与总数

- `<button>` 元素（静态 HTML + JS 模板字符串动态生成）：**552** 个，下表逐个列。
- `createElement('button')` 动态创建点：**35** 处（导航/设置项/问号等，文案多为数据驱动，单列一节）。
- 点击绑定点（`addEventListener('click')` + `.onclick=`）：**450** 处（附录按文件列）。
- 加号菜单（div menuitem，index.html:3986 PLUS_GROUPS）：添加文件（从电脑上传/从资料库选择/添加文件夹）、专家（动态目录）、技能（动态目录）、连接器（写死 5 项：GitHub/腾讯文档/QQ邮箱/腾讯云 CloudBase/REA 逆向分析（MCP），状态由 connectors.js 真状态刷新）；权限四档/模型/思考等级在「模型/思考/权限」节。
- 非 button 可点入口另计：侧栏导航 6 项（新建/项目/知识库/产物/插件/助理协作，index.html:2577 NAV）、设置导航 14 项 + 定时任务注入项（index.html:5717 SM_GROUPS、task23-bridge.js:119）、插件三 tab（专家/技能/连接器）、开关 wb-switch/sm-switch 与下拉 wb-select（数据驱动，见设置各组行）、最近使用行/查看全部（div 点击）、产物卡片、专家/技能/连接器行（委托点击）。
- **疑似问题标记行：79**（含不可达旧页 48 个按钮）；另有后端未接通/无映射清单见文末「疑似死按钮/假功能汇总」，那部分按功能计、不与上数简单相加。

标记说明：⚠写死 disabled＝模板里写死禁用（可能由状态逻辑启用，需真机核）；后端 action 列为按钮所在函数体内 invoke/action/fetch 字面量推断，`—` 表示纯 UI/本地状态。


## 引导登录（9）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 关闭登录 | index.html:2390 | #loginClose → closeLoginAndGuide | —（纯 UI/本地） |  |
| 显示密码 | index.html:2401 | #loginEye（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 显示密码 | index.html:2410 | #regEye（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 发送验证码 | index.html:2427 | #bindCodeBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 绑定邮箱并继续 | index.html:2436 | #bindSubmit（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 登录 | index.html:2440 | #loginSubmit → function(){ | —（纯 UI/本地） |  |
| 立即注册 | index.html:2446 | #loginSwitchBtn → function(){setLoginMode(loginMode==='reg'?'pwd':'reg')} | —（纯 UI/本地） |  |
| 保存并继续 | wails-guide.js:299 | #loginProfileSave → onSaveProfile) | —（纯 UI/本地） |  |
| 先跳过 | wails-guide.js:300 | #loginProfileSkip → () => { | —（纯 UI/本地） |  |

## 引导 · 连接助理（11）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 跳过助理连接 | index.html:2464 | #asstGuideClose → asstGuideToSetup | —（纯 UI/本地） |  |
| 连接 | index.html:2474 | #asstGuideCustomSave → async function(){ | —（纯 UI/本地） |  |
| 返回 | index.html:2474 | #asstGuideCustomBack → function(){$('#asstGuideCustomForm').hidden=true | —（纯 UI/本地） |  |
| 复制提示词 | index.html:2487 | #asstGuideCopyBtn → function(){ | —（纯 UI/本地） |  |
| 允许连接 | index.html:2491 | #asstGuideAllowBtn → async function(){ | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 拒绝 | index.html:2492 | #asstGuideRejectBtn → async function(){ | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 跳过 | index.html:2496 | #asstGuideSkip → function(){dismissOnboardingOverlays(true)} | —（纯 UI/本地） |  |
| 下一步：设置模型 | index.html:2497 | #asstGuideNext → asstGuideToSetup | —（纯 UI/本地） |  |
| 撤销 | index.html:8005 | 委托 [data-asst-guide-revoke] | —（纯 UI/本地） |  |
| 连接中…（正在连接 {…}） | index.html:8006 | 父容器委托（renderAsstGuide 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 连接 | index.html:8007 | 委托 [data-asst-guide-connect] | —（纯 UI/本地） |  |

## 引导 · 设置模型（11）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 跳过模型设置 | index.html:2506 | #setupClose → skipSetupWizard | —（纯 UI/本地） |  |
| 跳过，稍后设置 | index.html:2520 | #setupSkip → skipSetupWizard | —（纯 UI/本地） |  |
| 完成设置 | index.html:2521 | #setupFinish → finishSetupWizard | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 提交代码 | index.html:7769 | #setupAuthCodeBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 取消，返回列表 | index.html:7772 | #setupAuthBack → function(){ | —（纯 UI/本地） |  |
| 安装中…（正在安装 {…}） | index.html:7794 | 父容器委托（renderSetup 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 重新检测 | index.html:7796 | 委托 [data-setup-redetect] | —（纯 UI/本地） |  |
| 登录 | index.html:7798 | 委托 [data-setup-login] | —（纯 UI/本地） |  |
| {…}安装 | index.html:7800 | 委托 [data-setup-install] | —（纯 UI/本地） |  |
| + 自定义供应商 | index.html:7811 | 委托 [data-setup-custom] | —（纯 UI/本地） |  |
| 自选提供方 | index.html:7816 | 委托 [data-setup-select] | —（纯 UI/本地） |  |

## 侧栏/账户菜单（7）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 清除搜索 | index.html:1870 | #sideSearchClear（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 筛选 | index.html:1878 | #recentFilter → function(e){e.stopPropagation() | —（纯 UI/本地） |  |
| 登录 | index.html:1887 | #setLoginItem（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 设置 Ctrl+Shift+, | index.html:1891 | 批量绑定 .set-item | —（纯 UI/本地） |  |
| 未登录（未登录，打开菜单） | index.html:1898 | #settingsBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 模型用量 | index.html:1902 | #usageBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 发现新版本，点击升级 | index.html:1906 | #updateBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 侧栏导航/项目（5）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（更多选项） | index.html:2662 | 委托 [data-proj-more] | —（纯 UI/本地） |  |
| 项目分工 | index.html:2664 | 委托 [data-proj-roles] | —（纯 UI/本地） |  |
| 重命名 | index.html:2665 | 委托 [data-proj-rename] | —（纯 UI/本地） |  |
| 删除 | index.html:2666 | 委托 [data-proj-delete] | —（纯 UI/本地） |  |
| 新建项目 | index.html:2678 | 委托 [data-proj-new] | —（纯 UI/本地） |  |

## 顶栏/首页（8）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 显示侧边栏 | index.html:1920 | #showSide → function(){$('#sidebar').classList.remove('hidden')} | —（纯 UI/本地） |  |
| 最小化 | index.html:1925 | 委托 [data-win] | —（纯 UI/本地） |  |
| 最大化/还原 | index.html:1926 | 委托 [data-win] | —（纯 UI/本地） |  |
| 关闭 | index.html:1927 | 委托 [data-win] | —（纯 UI/本地） |  |
| 周报总结 | index.html:1941 | 委托 .quick-chip | —（纯 UI/本地） |  |
| 报错修复 | index.html:1942 | 委托 .quick-chip | —（纯 UI/本地） |  |
| PPT 制作 | index.html:1943 | 委托 .quick-chip | —（纯 UI/本地） |  |
| 闲时任务 | index.html:1944 | 委托 .quick-chip | —（纯 UI/本地） |  |

## 首页/对话 · 输入区/加号菜单（4）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（添加） | index.html:4039 | 父容器委托（buildComposer 渲染） | —（纯 UI/本地） |  |
| {…}（语音输入） | index.html:4042 | 父容器委托（buildComposer 渲染） | —（纯 UI/本地） |  |
| {…}（语音对话） | index.html:4043 | 父容器委托（buildComposer 渲染） | —（纯 UI/本地） |  |
| {…}（移除） | index.html:4092 | 父容器委托（addChip 渲染） | —（纯 UI/本地） |  |

## 首页/对话 · 模型/思考/权限（6）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 权限模式 | index.html:4569 | 委托 .ctrl | —（纯 UI/本地） |  |
| '+ ' | index.html:4573 | 委托 .ctrl | —（纯 UI/本地） |  |
| Standard | index.html:4594 | 父容器委托（buildControls 渲染） | —（纯 UI/本地） |  |
| Fast | index.html:4594 | 父容器委托（buildControls 渲染） | —（纯 UI/本地） |  |
| {…}（{…}） | index.html:4795 | 父容器委托（renderModelList 渲染） | action:save, /migration/provider |  |
| {…} {…} {…} | index.html:4897 | 批量绑定 .perm-item | /migration/permission |  |

## 首页/对话 · 上下文用量环（2）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…} ' + '（上下文用量（估算）） | ctx-ring.js:24 | 委托 .ctx-ring | —（纯 UI/本地） |  |
| 查看本轮注入的记忆 | ctx-ring.js:100 | #ctxRecallBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 全部对话/最近使用（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（更多选项） | index.html:3674 | 父容器委托（renderRecents 渲染） | —（纯 UI/本地） |  |
| {…} {…} | index.html:3723 | 委托 [data-rm] | —（纯 UI/本地） |  |
| {…} | index.html:3727 | 委托 [data-rm] | —（纯 UI/本地） |  |

## 项目页（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 搜索项目 | index.html:1997 | #projSearchBtn → function(){ | —（纯 UI/本地） |  |
| 排序 | index.html:2000 | #projSortBtn → function(){ | —（纯 UI/本地） |  |
| 新建项目 | index.html:2003 | #projNewBtn → function(){openProjModal()} | —（纯 UI/本地） |  |

## 项目 · 子编排（群 bot）（5）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| ‹ 项目 | orchestration.js:42 | #orchBack → close | —（纯 UI/本地） |  |
| 按分工生成角色 | orchestration.js:44 | #orchAuto → autoSplit | —（纯 UI/本地） |  |
| ＋ 新建子窗口 | orchestration.js:44 | #orchAdd → function(){ | —（纯 UI/本地） |  |
| {…} {…} · {…} 管：{…} · {…} {…} | orchestration.js:49 | 委托 [data-bot] | —（纯 UI/本地） |  |
| 发送 | orchestration.js:53 | #orchSend（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 设置 · 定时任务/项目分工（9）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 取消 | task23-bridge.js:32 | #projectRolesClose → close | invoke:project_role_delete, invoke:project_role_set, invoke:project_role_list |  |
| 保存分工 | task23-bridge.js:34 | #projectRolesSave → async () => { | invoke:project_role_delete, invoke:project_role_set, invoke:project_role_list |  |
| 按分工派发 | task23-bridge.js:35 | #projectRolesDispatch → async () => { | invoke:project_role_delete, invoke:project_role_set, invoke:project_role_list |  |
| 创建定时任务 | task23-bridge.js:111 | #t23ScheduleCreate → async () => { | invoke:schedule_create_v2, invoke:list_scheduled_tasks, invoke:set_scheduled_task_enabled |  |
| 立即运行一次 | task23-bridge.js:224 | #t23MemoryRunNow（委托/动态绑定，见绑定点清单） | invoke:memory_maintenance_status, invoke:memory_maintenance_run |  |
| 定时任务 | task23-bridge.js:119 | el() 创建后绑 onclick：const button = el('button', 'sm-item', '定时任务'); | invoke:schedule_create_v2, invoke:list_scheduled_tasks, invoke:set_scheduled_task_enabled |  |
| 运行记录 | task23-bridge.js:188 | el() 创建后绑 onclick：const records = el('button', 'sm-btn btn btn-secondary', '运行记录'); records.type = | invoke:set_scheduled_task_enabled, invoke:delete_scheduled_task, invoke:schedule_runs_list |  |
| (动态文案) | task23-bridge.js:191 | el() 创建后绑 onclick：const toggle = el('button', 'sm-btn btn btn-secondary', job.enabled ? '暂停' : '启用 | invoke:set_scheduled_task_enabled, invoke:delete_scheduled_task, invoke:schedule_runs_list |  |
| 删除 | task23-bridge.js:193 | el() 创建后绑 onclick：const remove = el('button', 'sm-btn danger btn btn-danger', '删除'); remove.type = | invoke:delete_scheduled_task, invoke:schedule_runs_list, invoke:memory_maintenance_status |  |

## 知识库（26）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 上传文档 | knowledge-go.js:176 | btn() 创建时绑回调：btn('上传文档', 'primary', () => fileInput.click()), | —（纯 UI/本地） |  |
| 添加条目 | knowledge-go.js:177 | btn() 创建时绑回调：btn('添加条目', '', () => openMemoryModal()), | —（纯 UI/本地） |  |
| 新建分类 | knowledge-go.js:178 | btn() 创建时绑回调：btn('新建分类', '', () => openCategoryModal()), | —（纯 UI/本地） |  |
| 搜索 | knowledge-go.js:197 | btn() 创建时绑回调：const searchBtn = btn('搜索', 'primary'); | —（纯 UI/本地） |  |
| 提问（检索引用） | knowledge-go.js:198 | btn() 创建时绑回调：const askBtn = btn('提问（检索引用）', ''); | —（纯 UI/本地） |  |
| 按路径导入 | knowledge-go.js:214 | btn() 创建时绑回调：const pathBtn = btn('按路径导入', ''); | —（纯 UI/本地） |  |
| 立即整理 | knowledge-go.js:236 | btn() 创建时绑回调：const organizeBtn = btn('立即整理', ''); | action:memory_add, action:category_create |  |
| 取消 | knowledge-go.js:289 | btn() 创建时绑回调：actions.append(btn('取消', '', closeModal), | action:memory_add, action:category_create, action:category_delete |  |
| 上一块 | knowledge-go.js:412 | btn() 创建时绑回调：if (r.prev_chunk_id) acts.append(btn('上一块', '', () => openChunk(r.prev_chunk_id, | action:memory_add, action:search |  |
| 下一块 | knowledge-go.js:413 | btn() 创建时绑回调：if (r.next_chunk_id) acts.append(btn('下一块', '', () => openChunk(r.next_chunk_id, | action:memory_add, action:search |  |
| 复制引用 | knowledge-go.js:414 | btn() 创建时绑回调：acts.append(btn('复制引用', '', async () => { | action:memory_add, action:search |  |
| 收藏为记忆 | knowledge-go.js:420 | btn() 创建时绑回调：acts.append(btn('收藏为记忆', '', async () => { | action:memory_add, action:search |  |
| 关闭 | knowledge-go.js:427 | btn() 创建时绑回调：acts.append(btn('关闭', '', () => { citeBox.hidden = true; })); | action:search, action:ask |  |
| 打开原文 | knowledge-go.js:469 | btn() 创建时绑回调：acts.append(btn('打开原文', '', () => openChunk(h.chunk_id, li))); | action:search, action:ask, action:update_doc |  |
| 查看原文块 | knowledge-go.js:546 | btn() 创建时绑回调：acts.append(btn('查看原文块', '', () => showDocument(d))); | action:update_doc, action:delete, action:document |  |
| 标签 | knowledge-go.js:563 | btn() 创建时绑回调：acts.append(btn('标签', '', () => openModal('编辑标签', [ | action:update_doc, action:delete, action:document |  |
| 删除 | knowledge-go.js:570 | btn() 创建时绑回调：acts.append(btn('删除', 'danger', async () => { | action:delete, action:document, action:overview |  |
| 上传文档 | knowledge-go.js:630 | btn() 创建时绑回调：acts.append(btn('上传文档', 'primary', () => fileInput.click()), | action:memory_list, action:memory_delete, action:entities |  |
| 添加条目 | knowledge-go.js:631 | btn() 创建时绑回调：btn('添加条目', '', () => openMemoryModal())); | action:memory_list, action:memory_delete, action:entities |  |
| 打开出处 | knowledge-go.js:676 | btn() 创建时绑回调：if (m.chunk_id) acts.append(btn('打开出处', '', () => openChunk(m.chunk_id, li))); | action:memory_delete, action:entities, action:graph |  |
| 删除 | knowledge-go.js:677 | btn() 创建时绑回调：acts.append(btn('删除', 'danger', async () => { | action:memory_delete, action:entities, action:graph |  |
| (动态文案) | knowledge-go.js:134 | el() 创建后绑 onclick：const b = el('button', 'kgo-btn' + (cls ? ' ' + cls : ''), label); | —（纯 UI/本地） |  |
| × | knowledge-go.js:254 | el() 创建后绑 onclick：const modalX = el('button', 'kgo-modal-x', '×'); | action:memory_add, action:category_create |  |
| (动态文案) | knowledge-go.js:351 | el() 创建后绑 onclick：const b = el('button', 'kgo-chip' + (state.category === value ? ' on' : '')); | action:category_delete, action:category_rename, action:chunk |  |
| (动态文案) | knowledge-go.js:378 | el() 创建后绑 onclick：const b = el('button', 'kgo-chip' + (state.tag === t.name ? ' on' : '')); | action:chunk, action:memory_add |  |
| (动态文案) | knowledge-go.js:443 | el() 创建后绑 onclick：const b = el('button', null, name); | action:search, action:ask |  |

## 产物页（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 最近修改（切换排序方式） | index.html:2022 | #artSortBtn → function(){ | —（纯 UI/本地） |  |
| 列表（切换列表 / 网格视图） | index.html:2026 | #artViewBtn → function(){ | —（纯 UI/本地） |  |
| 更改位置 | index.html:2031 | 委托 [data-art-root-change] | —（纯 UI/本地） |  |

## 产物与回收站（40）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（上一页） | artifacts.js:250 | 委托 [data-slide-prev] | —（纯 UI/本地） |  |
| {…}（下一页） | artifacts.js:252 | 委托 [data-slide-next] | —（纯 UI/本地） |  |
| {…}恢复 | artifacts.js:348 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}彻底删除 | artifacts.js:350 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}打开 | artifacts.js:352 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}重命名 | artifacts.js:353 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}复制内容 | artifacts.js:354 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}复制一份 | artifacts.js:355 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}分享 | artifacts.js:356 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}下载 | artifacts.js:357 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| '+icon(' ',15)+(a.inKb?'已存入知识库':'存入知识库')+' | artifacts.js:358 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}保存到本地 | artifacts.js:359 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}在文件夹中显示 | artifacts.js:360 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}移到回收站 | artifacts.js:362 | 委托 [data-art-act] | —（纯 UI/本地） |  |
| {…}（{…}） | artifacts.js:369 | 委托 [data-art-star] | —（纯 UI/本地） |  |
| {…}（更多操作） | artifacts.js:376 | 委托 [data-art-more] | —（纯 UI/本地） |  |
| {…}（{…}） | artifacts.js:388 | 委托 [data-art-star] | —（纯 UI/本地） |  |
| {…}（更多操作） | artifacts.js:389 | 委托 [data-art-more] | —（纯 UI/本地） |  |
| '+f[1]+(n?' {…} | artifacts.js:398 | 委托 [data-art-filter] | —（纯 UI/本地） |  |
| 清空回收站 | artifacts.js:414 | 委托 [data-art-empty-trash] | —（纯 UI/本地） |  |
| 取消 | artifacts.js:560 | 父容器委托（guardArtDirty 渲染） | —（纯 UI/本地） |  |
| 取消 | artifacts.js:564 | 父容器委托（guardArtDirty 渲染） | —（纯 UI/本地） |  |
| 放弃修改 | artifacts.js:565 | 父容器委托（guardArtDirty 渲染） | —（纯 UI/本地） |  |
| 保存为新版本 | artifacts.js:566 | 父容器委托（guardArtDirty 渲染） | —（纯 UI/本地） |  |
| 版本 '+v.version+ (idx===latest?' 最新 ':'')+(idx===artPanel | artifacts.js:608 | 委托 [data-art-ver] | —（纯 UI/本地） |  |
| 恢复此版本 | artifacts.js:615 | 委托 [data-art-restore] | —（纯 UI/本地） |  |
| 回到最新 | artifacts.js:615 | 委托 [data-art-latest] | —（纯 UI/本地） |  |
| '+icon(' ',15)+f.label+' | artifacts.js:633 | 委托 [data-art-dl] | —（纯 UI/本地） |  |
| {…}重命名 | artifacts.js:636 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…}复制内容 | artifacts.js:637 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…}复制一份 | artifacts.js:638 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| '+icon(' ',15)+(a.inKb?'已存入知识库':'存入知识库')+' | artifacts.js:639 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…}保存到本地 | artifacts.js:640 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…}在文件夹中显示 | artifacts.js:641 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…}移到回收站 | artifacts.js:643 | 委托 [data-art-pact] | —（纯 UI/本地） |  |
| {…} 来自对话：{…}（回到来源对话） | artifacts.js:645 | 委托 [data-art-goto-source] | —（纯 UI/本地） |  |
| 点我试试 | artifacts.js:1005 | onclick=this.textContent=\'点过了\' | —（纯 UI/本地） | ⚠演示按钮（产物模板内） |
| 取消 | artifacts.js:1090 | 父容器委托（editArtifactRoot 渲染） | —（纯 UI/本地） |  |
| 取消 | artifacts.js:1094 | 父容器委托（editArtifactRoot 渲染） | —（纯 UI/本地） |  |
| 保存位置 | artifacts.js:1094 | 父容器委托（editArtifactRoot 渲染） | —（纯 UI/本地） |  |

## 产物预览/分享/重命名（22）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 收藏 | index.html:2149 | #artPanelStar → async function(){ | —（纯 UI/本地） |  |
| 固定面板（切到其他页也不关闭） | index.html:2150 | #artPanelPin → function(){ | —（纯 UI/本地） |  |
| 分享 | index.html:2153 | #artPanelShare → function(){var a=artPanelArt() | —（纯 UI/本地） |  |
| 下载 | index.html:2157 | #artPanelDownload → function(e){e.stopPropagation() | —（纯 UI/本地） |  |
| 更多 | index.html:2160 | #artPanelMore → function(e){e.stopPropagation() | —（纯 UI/本地） |  |
| 关闭 | index.html:2163 | #artPanelClose → function(){guardArtDirty(closeArtifactPanel)} | —（纯 UI/本地） |  |
| 预览 | index.html:2172 | 委托 [data-mode] | —（纯 UI/本地） |  |
| 源码 | index.html:2173 | #artSegSource（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 保存为新版本 | index.html:2175 | #artSaveBtn → async function(){ | —（纯 UI/本地） |  |
| 切换版本 | index.html:2176 | #artVerBtn → function(e){e.stopPropagation() | —（纯 UI/本地） |  |
| 取消 | index.html:2190 | #artShareX → closeArtShare | —（纯 UI/本地） |  |
| 公开链接 | index.html:2198 | #artShareSwitch → async function(){ | —（纯 UI/本地） |  |
| 复制 | index.html:2202 | #artCopyLink → function(){ | —（纯 UI/本地） |  |
| 7 天 | index.html:2212 | 委托 [data-days] | —（纯 UI/本地） |  |
| 30 天 | index.html:2212 | 委托 [data-days] | —（纯 UI/本地） |  |
| 长期有效 | index.html:2212 | 委托 [data-days] | —（纯 UI/本地） |  |
| 提取码 | index.html:2217 | #artCodeSwitch → async function(){ | —（纯 UI/本地） |  |
| 换一个 | index.html:2219 | #artCodeRefresh → async function(){ | —（纯 UI/本地） |  |
| 完成 | index.html:2224 | #artShareClose → closeArtShare | —（纯 UI/本地） |  |
| 取消 | index.html:2232 | #artRenameX → closeArtRename | —（纯 UI/本地） |  |
| 取消 | index.html:2236 | #artRenameCancel → closeArtRename | —（纯 UI/本地） |  |
| 保存 | index.html:2237 | form submit 处理 | —（纯 UI/本地） |  |

## 上下文用量面板（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 关闭 | index.html:2244 | #ctxPanelClose（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 插件页（三 tab）（4）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 添加 | index.html:2043 | #plugAdd（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 专家 | index.html:2052 | 委托 [data-tab] | —（纯 UI/本地） |  |
| 技能 | index.html:2053 | 委托 [data-tab] | —（纯 UI/本地） |  |
| 连接器 | index.html:2054 | 委托 [data-tab] | —（纯 UI/本地） |  |

## 插件（三 tab）（28）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…} | index.html:2903 | 委托 [data-expert-view] | —（纯 UI/本地） |  |
| {…} | index.html:2906 | 委托 [data-expert-cat] | —（纯 UI/本地） |  |
| 卸载（卸载「{…}」） | index.html:2955 | 委托 [data-skill-uninstall] | —（纯 UI/本地） |  |
| {…}已安装（「{…}」已安装） | index.html:2957 | 委托 [data-skill-installed] | —（纯 UI/本地） |  |
| {…}安装（安装「{…}」） | index.html:2959 | 委托 [data-skill-install] | —（纯 UI/本地） |  |
| {…}已安装 | index.html:2971 | 委托 [data-suite-installed] | —（纯 UI/本地） |  |
| {…}安装（安装「{…}」） | index.html:2972 | 委托 [data-suite-install] | —（纯 UI/本地） |  |
| {…}创建技能 | index.html:2986 | 委托 [data-skill-create] | —（纯 UI/本地） |  |
| {…}换一批 | index.html:2999 | 委托 [data-feat-next] | —（纯 UI/本地） |  |
| {…} | index.html:3005 | 委托 [data-skill-view] | —（纯 UI/本地） |  |
| {…} | index.html:3018 | 委托 [data-skill-sort] | —（纯 UI/本地） |  |
| {…} | index.html:3022 | 委托 [data-skill-cat] | —（纯 UI/本地） |  |
| {…}（连接「{…}」） | index.html:3062 | 委托 [data-conn-connect] | —（纯 UI/本地） |  |
| {…}（{…}） | index.html:3066 | 委托 [data-conn-toggle] | —（纯 UI/本地） |  |
| {…}（关闭） | index.html:3087 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 取消 | index.html:3106 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 开始对话 | index.html:3107 | 委托 [data-expert-start] | —（纯 UI/本地） |  |
| 取消 | index.html:3126 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 开始对话 | index.html:3127 | 委托 [data-team-start] | —（纯 UI/本地） |  |
| 取消 | index.html:3136 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 连接 | index.html:3137 | 委托 [data-conn-do-connect] | —（纯 UI/本地） |  |
| 断开连接 | index.html:3139 | 委托 [data-conn-disconnect] | —（纯 UI/本地） |  |
| 完成 | index.html:3140 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 取消 | index.html:3329 | #skCancel → closePlugModal | —（纯 UI/本地） |  |
| 创建技能 | index.html:3330 | #skSave → async function(){ | —（纯 UI/本地） |  |
| 取消 | index.html:3391 | #pfCancel → closePlugModal | —（纯 UI/本地） |  |
| {…} | index.html:3392 | #pfSave → async function(){ | —（纯 UI/本地） |  |
| {…} {…} | index.html:3488 | 委托 [data-add] | —（纯 UI/本地） |  |

## 插件 · 专家（11）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（{…}） | experts-repo.js:64 | 委托 [data-xr-pin] | —（纯 UI/本地） |  |
| 详情 | experts-repo.js:76 | 父容器委托（cardTeam 渲染） | —（纯 UI/本地） |  |
| {…} | experts-repo.js:89 | 委托 [data-expert-view] | —（纯 UI/本地） |  |
| {…} | experts-repo.js:103 | 委托 [data-xr-dept] | action:touch |  |
| ＋ 新建专家团 | experts-repo.js:107 | #xrNewTeamBtn（委托/动态绑定，见绑定点清单） | action:touch |  |
| 填入输入框继续对话 | experts-repo.js:144 | #xrFillChat → async () => { | action:touch |  |
| 立即派发执行 | experts-repo.js:145 | #xrRunNow → () => runSingleExpert(e) | action:touch |  |
| 让专家团在对话中回答 | experts-repo.js:215 | #xrTeamChat → () => { | —（纯 UI/本地） |  |
| 开始派发执行 | experts-repo.js:216 | #xrTeamGo → async () => { | —（纯 UI/本地） |  |
| 取消 | experts-repo.js:262 | 委托 [data-plug-close] | —（纯 UI/本地） |  |
| 创建 | experts-repo.js:262 | #ntSave → async () => { | —（纯 UI/本地） |  |

## 插件 · 技能（10）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| ' + '（{…}） | skills-repo.js:67 | 委托 [data-sk-act] | /migration/skills/search | ⚠写死 disabled（需核启用逻辑） |
| {…} | skills-repo.js:85 | 委托 [data-sk-act] | /migration/skills/search, /migration/skills/inspect |  |
| 调用 | skills-repo.js:86 | 委托 [data-sk-act] | /migration/skills/search, /migration/skills/inspect |  |
| 卸载（卸载「{…}」） | skills-repo.js:88 | 委托 [data-sk-act] | /migration/skills/search, /migration/skills/inspect |  |
| 已安装 | skills-repo.js:97 | 父容器委托（marketItem 渲染） | /migration/skills/search, /migration/skills/inspect, /migration/skills/install | ⚠写死 disabled（需核启用逻辑） |
| 预览与安装 | skills-repo.js:98 | 委托 [data-repo-install] | /migration/skills/search, /migration/skills/inspect, /migration/skills/install |  |
| 重新读取 | skills-repo.js:131 | 委托 [data-sk-act] | /migration/skills/inspect, /migration/skills/install |  |
| {…}创建技能 | skills-repo.js:138 | 委托 [data-skill-create] | /migration/skills/inspect, /migration/skills/install |  |
| 取消 | skills-repo.js:180 | 委托 [data-plug-close] | /migration/skills/install |  |
| 确认安装 | skills-repo.js:181 | #repoInstallGo → async (e) => { | /migration/skills/install |  |

## 插件 · 连接器（10）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 配置 | connectors.js:101 | 委托 [data-conn-config] | —（纯 UI/本地） |  |
| 检测工具 | connectors.js:171 | #cnReaDetect（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| 验证 MCP 连接 | connectors.js:172 | #cnReaProbe（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| 执行工具 | connectors.js:181 | #cnToolRun → async (ev) => { | action:configure, action:authorize, action:toggle |  |
| 取消 | connectors.js:184 | 委托 [data-plug-close] | action:configure, action:authorize, action:toggle |  |
| 断开并清除凭据 | connectors.js:186 | #cnDisconnect（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| 删除自定义 | connectors.js:187 | #cnDeleteCustom（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| 去授权 | connectors.js:189 | #cnAuthorize（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| {…} | connectors.js:192 | #cnToggle（委托/动态绑定，见绑定点清单） | action:configure, action:authorize, action:toggle |  |
| 保存配置 | connectors.js:195 | form submit 处理 | action:configure, action:authorize, action:toggle |  |

## 插件/确认/项目/供应商弹窗（10）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 取消 | index.html:2313 | #confirmClose → closeConfirm | —（纯 UI/本地） |  |
| 取消 | index.html:2318 | #confirmCancel → closeConfirm | —（纯 UI/本地） |  |
| 删除 | index.html:2319 | #confirmOk → function(){var cb=confirmCallback | —（纯 UI/本地） |  |
| 取消 | index.html:2325 | #projCloseX → closeProjModal | —（纯 UI/本地） |  |
| 取消 | index.html:2334 | #projCancel → closeProjModal | —（纯 UI/本地） |  |
| 创建 | index.html:2335 | form submit 处理 | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 取消 | index.html:2341 | #provCloseX → closeProvModal | —（纯 UI/本地） |  |
| 取消 | index.html:2347 | #provCancel → closeProvModal | —（纯 UI/本地） |  |
| 上一步 | index.html:2349 | #provBack → function(){ | —（纯 UI/本地） |  |
| 下一步 | index.html:2350 | #provNext → function(){ | —（纯 UI/本地） |  |

## 助理协作页（18）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| ×（取消引用/编辑） | index.html:1962 | #collabQuoteCancel（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 添加 | index.html:1970 | #collabPlus（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 上传文件 | index.html:1972 | #collabUploadFile（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 上传文件夹 | index.html:1973 | #collabUploadFolder（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 全部停止（停止全部助理当前轮并冻结其工具调用） | index.html:1978 | #collabStopAll（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 语音输入 | index.html:1980 | #collabMic（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 发送 | index.html:1981 | #collabSend（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| {…} @{…}（点名 {…}） | index.html:6372 | 委托 [data-collab-mention] | —（纯 UI/本地） |  |
| 停止 | index.html:6396 | 委托 [data-collab-turn] | —（纯 UI/本地） |  |
| 让它接着做 | index.html:6398 | 委托 [data-collab-turn] | —（纯 UI/本地） |  |
| 换新会话重来 | index.html:6399 | 委托 [data-collab-turn] | —（纯 UI/本地） |  |
| 恢复 | index.html:6401 | 委托 [data-collab-turn] | —（纯 UI/本地） |  |
| 去连接助理 | index.html:6415 | 委托 [data-collab-connect] | —（纯 UI/本地） |  |
| 引用 {…}：{…}（跳回原消息） | index.html:6445 | 委托 [data-collab-jump] | —（纯 UI/本地） |  |
| 回复 | index.html:6451 | 委托 [data-collab-reply] | —（纯 UI/本地） |  |
| 修改 | index.html:6451 | 委托 [data-collab-edit] | —（纯 UI/本地） |  |
| {…}（移除） | index.html:6496 | 委托 [data-collab-chip-x] | —（纯 UI/本地） |  |
| {…} '+escHtml(name)+(name==='所有人'?' 同时开工、彼此能看到 ':'')+' | index.html:6589 | 委托 [data-collab-at] | —（纯 UI/本地） |  |

## 助理协作（Bot 编排弹窗）（15）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| ×（关闭） | assistant-hub.js:95 | #ahClose → closeHub | action:bot_list |  |
| Bot 列表与派活 | assistant-hub.js:97 | 委托 [data-ah-tab] | action:bot_list |  |
| 微信小程序与数据同步 | assistant-hub.js:98 | 委托 [data-ah-tab] | action:bot_list |  |
| 我已知晓，确认解锁下次派发 | assistant-hub.js:206 | 委托 [data-bot-ack] | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 保存修改 | assistant-hub.js:211 | 委托 [data-bot-save] | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 派发此 Bot | assistant-hub.js:212 | 委托 [data-bot-run] | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 删除 Bot | assistant-hub.js:213 | 委托 [data-bot-delete] | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| {…} | assistant-hub.js:223 | #ahReloadBots（委托/动态绑定，见绑定点清单） | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 确认角色模型映射 | assistant-hub.js:227 | #ahSaveMap（委托/动态绑定，见绑定点清单） | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 规划生成 | assistant-hub.js:232 | #ahPlanBtn（委托/动态绑定，见绑定点清单） | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 手动新建 | assistant-hub.js:236 | #ahNewBtn（委托/动态绑定，见绑定点清单） | action:bot_dispatch, action:bot_confirm, action:bot_plan |  |
| 微信扫码登录 | assistant-hub.js:401 | #ahWechatLogin（委托/动态绑定，见绑定点清单） | action:sync-push, action:delegate_task |  |
| 刷新状态 | assistant-hub.js:402 | #ahReloadSync（委托/动态绑定，见绑定点清单） | action:sync-push, action:delegate_task |  |
| 按所选方案解决冲突 | assistant-hub.js:414 | #ahResolveBtn（委托/动态绑定，见绑定点清单） | action:sync-push, action:delegate_task |  |
| ' + (syncState.busy ? esc(syncState.busy) : '立即双向同步（sync | assistant-hub.js:415 | #ahSyncPushBtn（委托/动态绑定，见绑定点清单） | action:sync-push, action:delegate_task |  |

## 设置弹窗壳（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 关闭 | index.html:2259 | #settingsClose → closeSettingsModal | —（纯 UI/本地） |  |

## 设置导航/弹窗壳（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…} | index.html:7464 | 委托 [data-toast] | —（纯 UI/本地） | ⚠点了只 toast「即将推出」 |

## 设置 · 账户/通用（9）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…}（{…}） | index.html:5747 | 委托 .sm-switch | —（纯 UI/本地） |  |
| 更换（账号资料即将推出） | index.html:5754 | 父容器委托（smAccountHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 更改（账号资料即将推出） | index.html:5756 | 父容器委托（smAccountHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 更换（账号绑定即将推出） | index.html:5760 | 父容器委托（smAccountHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 解绑（账号绑定即将推出） | index.html:5762 | 父容器委托（smAccountHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 更换（账号绑定即将推出） | index.html:5763 | 父容器委托（smAccountHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| {…} {…} | index.html:5781 | 委托 .wb-opt | —（纯 UI/本地） |  |
| {…} {…} | index.html:5783 | 父容器委托（wbSelectHtml 渲染） | —（纯 UI/本地） |  |
| {…}（{…}） | index.html:5788 | 委托 .wb-switch | —（纯 UI/本地） |  |

## 设置 · 通用（5）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 保存代理地址 | index.html:5842 | #proxyUrlSave（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 重新运行引导 | index.html:5854 | #onboardingRestartBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 前往系统设置 {…} | index.html:5858 | #notificationSettingsBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 试听 | index.html:5862 | 父容器委托（smGeneralHtml 渲染） | —（纯 UI/本地） |  |
| 编辑 | index.html:5872 | 委托 [data-pers-edit] | —（纯 UI/本地） |  |

## 设置 · 通用（绑定）（2）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 恢复（恢复「{…}」） | index.html:7361 | 委托 [data-arch-restore] | —（纯 UI/本地） |  |
| 删除（删除「{…}」） | index.html:7362 | 委托 [data-arch-delete] | —（纯 UI/本地） |  |

## 设置绑定（通用/记忆/数据）/项目（27）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 更换照片 | task6-bridge.js:361 | #accountAvatarBtn（委托/动态绑定，见绑定点清单） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 更换 | task6-bridge.js:369 | 委托 [data-toast] | invoke:memory_list, invoke:memory_delete, invoke:memory_update | ⚠点了只 toast「即将推出」 |
| 退出登录 | task6-bridge.js:374 | #accountLogoutBtn（委托/动态绑定，见绑定点清单） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 账号登录 | task6-bridge.js:375 | #accountLoginBtn（委托/动态绑定，见绑定点清单） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 对话自动入库 | task6-bridge.js:386 | #task6KnAuto（委托/动态绑定，见绑定点清单） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 管理记忆 | task6-bridge.js:389 | #task6MemOpen（委托/动态绑定，见绑定点清单） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 保存 | task6-bridge.js:400 | 委托 [data-mem-save] | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 取消 | task6-bridge.js:401 | 委托 [data-mem-cancel] | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 保留此版本 | task6-bridge.js:405 | 父容器委托（memoryListHtml 渲染） | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 编辑 | task6-bridge.js:406 | 委托 [data-mem-edit] | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| 删除 | task6-bridge.js:407 | 委托 [data-mem-del] | invoke:memory_list, invoke:memory_delete, invoke:memory_update |  |
| {…}（{…}） | task6-bridge.js:516 | 委托 .wb-switch | —（纯 UI/本地） |  |
| 添加应用 | task6-bridge.js:535 | 父容器委托（eccSwitchHtml 渲染） | /migration/preferences |  |
| 添加 | task6-bridge.js:536 | #agentBlockedConfirm（委托/动态绑定，见绑定点清单） | /migration/preferences |  |
| 知道了 | task6-bridge.js:601 | 父容器委托（refreshAgentControlStatus 渲染） | invoke:redaction_log_list, /migration/preferences |  |
| 导出数据 | task6-bridge.js:653 | #task6DataExport（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 清除 | task6-bridge.js:654 | #task6HistoryClear（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 选择备份文件 | task6-bridge.js:657 | #task6ImportPick（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 校验并导入 | task6-bridge.js:662 | #task6ImportBtn（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 清空数据 | task6-bridge.js:664 | #task6DataClear（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 预览脱敏结果 | task6-bridge.js:670 | #redactTryBtn（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 保存自定义词 | task6-bridge.js:674 | #redactWordsSave（委托/动态绑定，见绑定点清单） | invoke:redaction_log_list, invoke:redaction_preview, invoke:redaction_words_get |  |
| 新建项目 | task6-bridge.js:835 | 委托 [data-proj-new] | —（纯 UI/本地） |  |
| {…}（更多选项） | task6-bridge.js:848 | 委托 [data-proj-more] | —（纯 UI/本地） |  |
| 项目编排 | task6-bridge.js:850 | 委托 [data-proj-orch] | invoke:project_delete |  |
| 重命名 | task6-bridge.js:851 | 委托 [data-proj-rename] | invoke:project_delete |  |
| 删除 | task6-bridge.js:852 | 委托 [data-proj-delete] | invoke:project_delete |  |

## 设置 · 外观（2）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…} | index.html:7079 | 委托 [data-theme-val] | —（纯 UI/本地） |  |
| '+ '（{…}） | index.html:7083 | 委托 [data-accent] | —（纯 UI/本地） |  |

## 设置 · 记忆与进化（5）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 导入 | index.html:5948 | 父容器委托（smMemoryHtml 渲染） | —（纯 UI/本地） |  |
| 保存 | index.html:5959 | 委托 [data-mem-save] | —（纯 UI/本地） |  |
| 取消 | index.html:5960 | 委托 [data-mem-cancel] | —（纯 UI/本地） |  |
| 编辑 | index.html:5963 | 委托 [data-mem-edit] | —（纯 UI/本地） |  |
| 删除 | index.html:5964 | 委托 [data-mem-del] | —（纯 UI/本地） |  |

## 记忆管理弹窗（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 关闭 | index.html:2282 | #memClose → closeMemModal | —（纯 UI/本地） |  |
| 导入 | index.html:2291 | #memImportBtn → function(){ | —（纯 UI/本地） |  |
| 完成 | index.html:2292 | #memDoneBtn → closeMemModal | —（纯 UI/本地） |  |

## 记忆召回/用量详情/检查点（4）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 断点续跑 | task21-bridge.js:29 | #t21ResumeBtn → async (event) => { | invoke:checkpoint_resume, invoke:watchdog_check, invoke:memory_recall |  |
| 稍后 | task21-bridge.js:30 | #t21ResumeDismiss → () => bar.remove() | invoke:checkpoint_resume, invoke:watchdog_check, invoke:memory_recall |  |
| 删除这条 | task21-bridge.js:77 | 委托 [data-del] | invoke:memory_layered_delete, invoke:usage_detail |  |
| 关闭 | task21-bridge.js:79 | #t21RecallClose → () => box.remove() | invoke:memory_layered_delete, invoke:usage_detail |  |

## 设置 · 智能体（6）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 移除 | index.html:6047 | 委托 [data-agent-remove] | —（纯 UI/本地） |  |
| ECC 安全审查 | index.html:6058 | 委托 .wb-switch | —（纯 UI/本地） |  |
| ECC 持续学习 | index.html:6060 | 委托 .wb-switch | —（纯 UI/本地） |  |
| ECC 研究优先 | index.html:6062 | 委托 .wb-switch | —（纯 UI/本地） |  |
| 添加应用 | index.html:6084 | 父容器委托（smAgentHtml 渲染） | —（纯 UI/本地） |  |
| 知道了 | index.html:6114 | 父容器委托（renderBlocked 渲染） | /migration/ecosystem |  |

## 设置 · 智能体/本地模型/首页推荐（20）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 取消 | task17-bridge.js:31 | 父容器委托（task17Confirm 渲染） | —（纯 UI/本地） |  |
| (图标按钮) | task17-bridge.js:32 | 父容器委托（task17Confirm 渲染） | —（纯 UI/本地） |  |
| 即将推出 | task17-bridge.js:80 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status |  |
| {…} | task17-bridge.js:85 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download |  |
| ' + (verifying ? '正在校验' : '正在下载 {…}%') + ' | task17-bridge.js:93 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 取消 | task17-bridge.js:94 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除模型 | task17-bridge.js:98 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 取消引擎下载 | task17-bridge.js:104 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除模型 | task17-bridge.js:104 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 重试引擎 | task17-bridge.js:108 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除模型 | task17-bridge.js:108 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 下载引擎 | task17-bridge.js:112 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除模型 | task17-bridge.js:112 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 重新下载 | task17-bridge.js:117 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除 | task17-bridge.js:117 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 继续下载 | task17-bridge.js:122 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 删除 | task17-bridge.js:122 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 下载模型 | task17-bridge.js:128 | 父容器委托（localModelRowInner 渲染） | invoke:local_model_status, invoke:local_model_download, invoke:local_model_cancel |  |
| 立即整理 | task17-bridge.js:567 | 父容器委托（paintMemoryTidy 渲染） | invoke:memory_tidy_run, invoke:memory_tidy_reports |  |
| 查看报告 | task17-bridge.js:568 | 父容器委托（paintMemoryTidy 渲染） | invoke:memory_tidy_run, invoke:memory_tidy_reports |  |

## 设置 · 模型（47）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| {…} 刚刚检查（重新检查状态） | index.html:5232 | 父容器委托（provPageHtml 渲染） | —（纯 UI/本地） |  |
| 厂商预设 | index.html:5235 | 委托 [data-prov-select] | —（纯 UI/本地） |  |
| {…} 自定义连接 | index.html:5235 | 委托 [data-prov-custom] | —（纯 UI/本地） |  |
| 启用 {…}（启用 {…}） | index.html:5248 | 委托 [data-prov-switch] | —（纯 UI/本地） |  |
| 启用 {…}（启用 {…}） | index.html:5290 | 委托 [data-prov-switch] | —（纯 UI/本地） |  |
| 安装 {…} | index.html:5293 | 委托 [data-prov-install] | —（纯 UI/本地） |  |
| 登录 {…} | index.html:5296 | 父容器委托（renderProvEditor 渲染） | —（纯 UI/本地） |  |
| '+ '（{…}） | index.html:5309 | 委托 [data-model-star] | —（纯 UI/本地） |  |
| 设为默认 | index.html:5313 | 委托 [data-model-default] | —（纯 UI/本地） |  |
| {…}（删除） | index.html:5330 | 委托 [data-env-del] | —（纯 UI/本地） |  |
| {…} 添加环境变量 | index.html:5335 | 委托 [data-env-add] | —（纯 UI/本地） |  |
| 本机 Magpie | index.html:5461 | 委托 [data-mag-mode] | —（纯 UI/本地） |  |
| 远程地址 | index.html:5462 | 委托 [data-mag-mode] | —（纯 UI/本地） |  |
| 重新检测 | index.html:5467 | 父容器委托（magpieConfigHtml 渲染） | —（纯 UI/本地） |  |
| 正在测试连接… | index.html:5476 | 父容器委托（magpieConfigHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 连接成功 | index.html:5477 | 父容器委托（magpieConfigHtml 渲染） | —（纯 UI/本地） |  |
| 测试连接 | index.html:5478 | 父容器委托（magpieConfigHtml 渲染） | —（纯 UI/本地） |  |
| 导入 {…}（导入 {…}） | index.html:5489 | 委托 [data-mag-model] | —（纯 UI/本地） |  |
| {…} {…} '+ ' | index.html:5547 | 委托 [data-prov-opt] | —（纯 UI/本地） |  |
| 厂 厂商预设 | index.html:5556 | 委托 [data-prov-open-custom] | —（纯 UI/本地） |  |
| + 自定义连接 | index.html:5557 | 委托 [data-prov-open-custom] | —（纯 UI/本地） |  |
| 显示更多 | index.html:5559 | 父容器委托（renderProvModal 渲染） | —（纯 UI/本地） |  |
| 未找到，安装后可启用 | models-ui.js:48 | 委托 [data-provider-switch] | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 检测中 | models-ui.js:82 | 父容器委托（renderProviderList 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 设为默认 | models-ui.js:122 | 委托 [data-provider-default] | invoke:preferences, invoke:save_preferences |  |
| ' + '（' + (model.channel_id ? (star ? '取消星标' : '星标') : '该 CLI ） | models-ui.js:124 | 委托 [data-provider-star] | invoke:preferences, invoke:save_preferences | ⚠写死 disabled（需核启用逻辑） |
| 安装 {…} | models-ui.js:146 | 委托 [data-cli-install] | invoke:preferences, invoke:save_preferences |  |
| 安装 {…} | models-ui.js:150 | 委托 [data-cli-install] | invoke:preferences, invoke:save_preferences |  |
| 重新检测 | models-ui.js:153 | 委托 [data-cli-redetect] | invoke:preferences, invoke:save_preferences |  |
| 登录 {…} | models-ui.js:157 | 委托 [data-cli-login] | invoke:preferences, invoke:save_preferences, invoke:provider_definitions |  |
| 重新检测 | models-ui.js:157 | 委托 [data-cli-redetect] | invoke:preferences, invoke:save_preferences, invoke:provider_definitions |  |
| {…}（删除） | models-ui.js:213 | 委托 [data-env-del] | invoke:provider_definitions, invoke:preferences, invoke:provider_update |  |
| {…}) + ' 添加环境变量 | models-ui.js:237 | 委托 [data-env-add] | invoke:provider_definitions, invoke:preferences, invoke:provider_update |  |
| 取消登录 | models-ui.js:291 | 父容器委托（askLoginCode 渲染） | invoke:cli_install, invoke:cli_login, invoke:cli_login_status |  |
| 提交 | models-ui.js:291 | 父容器委托（askLoginCode 渲染） | invoke:cli_install, invoke:cli_login, invoke:cli_login_status |  |
| 导入 {…}（导入 {…}） | models-ui.js:538 | 委托 [data-mag-model] | invoke:magpie_detect, invoke:magpie_connect |  |
| 本机 Magpie | models-ui.js:547 | 委托 [data-mag-mode] | invoke:magpie_detect, invoke:magpie_connect |  |
| 远程地址 | models-ui.js:548 | 委托 [data-mag-mode] | invoke:magpie_detect, invoke:magpie_connect |  |
| 重新检测 | models-ui.js:556 | 父容器委托（magpieConfigHtml 渲染） | invoke:magpie_detect, invoke:magpie_connect |  |
| 正在测试连接… | models-ui.js:564 | 父容器委托（magpieConfigHtml 渲染） | invoke:magpie_detect, invoke:magpie_connect | ⚠写死 disabled（需核启用逻辑） |
| 连接成功，导入 ' + (currentMagpieResult(st) ? currentMagpieResu | models-ui.js:565 | 父容器委托（magpieConfigHtml 渲染） | invoke:magpie_detect, invoke:magpie_connect |  |
| 重新测试连接 | models-ui.js:566 | 父容器委托（magpieConfigHtml 渲染） | invoke:magpie_detect, invoke:magpie_connect |  |
| 测试连接 | models-ui.js:567 | 父容器委托（magpieConfigHtml 渲染） | invoke:magpie_detect, invoke:magpie_connect |  |
| {…} {…} ' + (existing ? ' {…} ' : '') + (definition.earl | models-ui.js:664 | 委托 [data-prov-opt] | —（纯 UI/本地） |  |
| 厂 厂商预设 | models-ui.js:676 | 委托 [data-prov-open-custom] | —（纯 UI/本地） |  |
| + 自定义连接 | models-ui.js:677 | 委托 [data-prov-open-custom] | —（纯 UI/本地） |  |
| 显示更多 | models-ui.js:680 | 父容器委托（renderProvModal 渲染） | —（纯 UI/本地） |  |

## 设置 · 模型（自定义供应商）（22）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| ×（关闭） | custom-provider-ui.js:248 | #cpClose → close | invoke:custom_provider_detect |  |
| 显示（显示密钥） | custom-provider-ui.js:259 | #cpKeyEye → () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 获取模型 | custom-provider-ui.js:261 | #cpFetchModels → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 全选 | custom-provider-ui.js:261 | #cpSelectAll → () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 反选 | custom-provider-ui.js:261 | #cpInvertSelected → () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 加入并勾选 | custom-provider-ui.js:262 | #cpAddModel → () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| {…} | custom-provider-ui.js:267 | 委托 [data-cp-protocol] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 检测协议 | custom-provider-ui.js:268 | #cpDetect → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 选择图片 | custom-provider-ui.js:274 | #cpIconFile → () => $('#cpIconFileInput').click() | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 获取图标 | custom-provider-ui.js:274 | #cpIconFetch → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 逐个检测已选模型 | custom-provider-ui.js:276 | #cpTestModels → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 清空勾选 | custom-provider-ui.js:276 | #cpClearSelected → () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models |  |
| 自动 | custom-provider-ui.js:280 | 委托 [data-cp-billing] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| 套餐 | custom-provider-ui.js:280 | 委托 [data-cp-billing] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| 按量付费 | custom-provider-ui.js:280 | 委托 [data-cp-billing] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| {…} | custom-provider-ui.js:283 | 委托 [data-cp-context] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| {…} | custom-provider-ui.js:284 | 委托 [data-cp-max] | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| 查询余额 | custom-provider-ui.js:290 | #cpBalanceTest → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| 取消 | custom-provider-ui.js:294 | #cpCancel → close | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| 保存自定义供应商 | custom-provider-ui.js:294 | #cpSave → async () => { | invoke:custom_provider_detect, invoke:custom_provider_fetch_models, invoke:custom_provider_test_models |  |
| ' + ' {…} ' + ' {…} {…} {…}（{…} · {…}） | custom-provider-ui.js:732 | 委托 [data-cp-preset-id] | invoke:provider_presets, invoke:custom_provider_get |  |
| ×（删除） | custom-provider-ui.js:842 | 委托 [data-custom-provider-remove] | invoke:custom_provider_remove |  |

## 设置 · 助理（13）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 撤销 | index.html:6203 | 委托 [data-asst-agent] | —（纯 UI/本地） |  |
| 连接 | index.html:6203 | 委托 [data-asst-agent] | —（纯 UI/本地） |  |
| 连接 | index.html:6225 | #asstGenBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 允许连接 | index.html:6228 | #asstAllowBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 拒绝 | index.html:6229 | #asstRejectBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 复制提示词 | index.html:6234 | #asstCopyBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 取消 | index.html:6235 | #asstCancelBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 连接 | index.html:6246 | #asstCustomSave（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 取消 | index.html:6246 | #asstCustomCancel（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 急停全部助理 | index.html:6254 | #asstGateBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| {…} | index.html:6857 | 委托 [data-asst-pause] | —（纯 UI/本地） |  |
| 撤销 | index.html:6857 | 委托 [data-asst-agent] | —（纯 UI/本地） |  |
| 连接 | index.html:6857 | 委托 [data-asst-agent] | —（纯 UI/本地） |  |

## 设置 · 浏览器（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 打开浏览器 | index.html:7168 | 父容器委托（smBrowserHtml 渲染） | action:list_delegation_runs, /migration/wechat/qr, /migration/ecosystem |  |

## 浏览器面板（15）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 后退 | browser-panel.js:43 | #bpBack → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 前进 | browser-panel.js:44 | #bpFwd → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 刷新 | browser-panel.js:46 | #bpReload → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 关闭浏览器面板，返回研伴 | browser-panel.js:47 | #bpClose → () => setOpen(false) | call:select_tab, call:close_tab, call:new_tab |  |
| 接管 | browser-panel.js:52 | #bpTakeover → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 交还智能体 | browser-panel.js:52 | #bpResume → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 停止 Space | browser-panel.js:52 | #bpStopSpace → async () => { const c = current() | call:select_tab, call:close_tab, call:new_tab |  |
| 刷新 Snapshot | browser-panel.js:56 | #bpSnapBtn → snapshot | call:select_tab, call:close_tab, call:new_tab |  |
| 填入 | browser-panel.js:59 | #bpFillBtn → () => fill(false) | call:select_tab, call:close_tab, call:new_tab |  |
| 填入并回车 | browser-panel.js:59 | #bpFillSubmitBtn → () => fill(true) | call:select_tab, call:close_tab, call:new_tab |  |
| ' + esc(s.name) + (s.isolated ? ' · 隔离' : '') + (s.state（{…}） | browser-panel.js:75 | 委托 [data-space] | call:select_tab, call:close_tab, call:new_tab |  |
| ＋ 新建 Space | browser-panel.js:79 | #bpNewSpace → () => createSpace(false) | call:select_tab, call:close_tab, call:new_tab |  |
| ＋ 隔离 Space（独立 cookie 罐，创建时播种共享登录 cookie，之后互不回流） | browser-panel.js:80 | #bpNewIsolated → () => createSpace(true) | call:select_tab, call:close_tab, call:new_tab |  |
| ×（关闭标签页） | browser-panel.js:89 | 委托 [data-close-tab] | call:select_tab, call:close_tab, call:new_tab |  |
| ＋（新建标签页） | browser-panel.js:90 | #bpNewTab（委托/动态绑定，见绑定点清单） | call:select_tab, call:close_tab, call:new_tab |  |

## 设置 · 数据管理（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 清除（清除对话历史即将推出） | index.html:7367 | 父容器委托（smDataHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |

## 设置 · 数据管理（迁移）（2）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 导出数据 | index.html:7121 | #dataExportBtn（委托/动态绑定，见绑定点清单） | /migration/wechat/qr |  |
| 导入数据 | index.html:7123 | #dataImportBtn（委托/动态绑定，见绑定点清单） | /migration/wechat/qr |  |

## 设置 · 编排（无导航入口）（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 开始编排 | index.html:7217 | #orchStart（委托/动态绑定，见绑定点清单） | action:list_delegation_runs, /migration/ecosystem |  |

## 设置 · 获取帮助（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 打开帮助中心 | index.html:7411 | #smHelpOpenBtn（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 生成诊断包（联系支持即将推出） | index.html:7413 | 父容器委托（smHelpHtml 渲染） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 关闭 | index.html:7430 | #smHelpClose → close | —（纯 UI/本地） |  |

## 设置 · 检查更新/关于（1）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 检查更新 | update.js:212 | #yanbanAboutUpdateBtn（委托/动态绑定，见绑定点清单） | act:check |  |

## 重启/更新日志弹窗（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 关闭更新日志 | index.html:2364 | #clClose（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 查看完整更新日志 › | index.html:2381 | #clFull（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 知道了 | index.html:2382 | #clOk（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 用量面板（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 重新读取账本与额度 | usage-panel.js:142 | #usageRefresh（委托/动态绑定，见绑定点清单） | action:summary |  |
| {…} | usage-panel.js:144 | 委托 [data-usage-range] | action:summary |  |
| 重试额度查询 | usage-panel.js:166 | #wqRetry（委托/动态绑定，见绑定点清单） | action:summary |  |

## 语音（2）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 生成说话 | voice-bridge.js:243 | #vsDafeiyuSpeak（委托/动态绑定，见绑定点清单） | action:job-status, action:dafeiyu-speak, action:dafeiyu-sing | ⚠写死 disabled（需核启用逻辑） |
| 转换唱歌 | voice-bridge.js:249 | #vsDafeiyuSing（委托/动态绑定，见绑定点清单） | action:job-status, action:dafeiyu-speak, action:dafeiyu-sing | ⚠写死 disabled（需核启用逻辑） |

## 语音 overlay（17）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 语音设置 | index.html:2080 | #voiceGear（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 免提 | index.html:2087 | 父容器委托 | —（纯 UI/本地） |  |
| 按住说话 | index.html:2087 | 父容器委托 | —（纯 UI/本地） |  |
| 慢 | index.html:2091 | 父容器委托 | —（纯 UI/本地） |  |
| 正常 | index.html:2091 | 父容器委托 | —（纯 UI/本地） |  |
| 快 | index.html:2091 | 父容器委托 | —（纯 UI/本地） |  |
| 更快 | index.html:2091 | 父容器委托 | —（纯 UI/本地） |  |
| 即将推出 | index.html:2102 | #vsModelDownload（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 取消 | index.html:2103 | #vsModelCancel（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 删除 | index.html:2104 | #vsModelDelete（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑） |
| 试听 | index.html:2105 | #vsPreview（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 系统设置（打开系统麦克风权限设置） | index.html:2118 | #voiceMicSettings（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 发送 | index.html:2119 | form submit 处理 | —（纯 UI/本地） |  |
| 静音 | index.html:2122 | #voiceMic（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 添加文件或图片 | index.html:2127 | #voicePlus（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 当前模型 | index.html:2130 | #voiceModelPill（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |
| 结束语音对话 | index.html:2131 | #voiceExit（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） |  |

## 窗口关闭/托盘（3）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 取消 | tray.js:21 | #trayCloseCancel → hide | /migration/window |  |
| 直接关闭 | tray.js:22 | #trayCloseQuit → () => choose('quit') | /migration/window |  |
| 最小化到托盘 | tray.js:23 | #trayCloseTray → () => choose('tray') | /migration/window |  |

## 独立旧页 wails-*.html（主入口不可达）（48）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 搜索 | wails-artifacts.html:19 | form submit 处理 | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 新建会话 | wails-chat.html:14 | #newChat → ()=>{notify('正在新建会话…') | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 删除会话 | wails-chat.html:16 | #delete → ()=>{ | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 查看已安装技能 | wails-chat.html:19 | #chatSkillsRefresh → async()=>{   try {const reply=await fetch('/migration/skill | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 用于本次任务 | wails-chat.html:19 | #chatSkillAttach → async()=>{   if(!current\|\|paused\|\|!skillPicker.value){notify | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 发送 | wails-chat.html:19 | #send（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 停止 | wails-chat.html:19 | #stopReply（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 保存 | wails-cloud.html:6 | 父容器委托 | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 生成登录二维码 | wails-cloud.html:18 | #miniQRStart（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 退出此电脑的微信登录 | wails-cloud.html:18 | #miniQRForget（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 取消 | wails-cloud.html:18 | #miniQRCancel（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 保存头像昵称 | wails-cloud.html:18 | #miniProfileSave（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 刷新任务 | wails-cloud.html:18 | #miniTaskLoad（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 读取额度 | wails-magpie.html:12 | #read（委托/动态绑定，见绑定点清单） | /migration/magpie-quota | ⚠独立旧页，主入口不可达 |
| 重新读取 | wails-magpie.html:12 | #refresh（委托/动态绑定，见绑定点清单） | /migration/magpie-quota | ⚠独立旧页，主入口不可达 |
| 专家 | wails-plugins.html:15 | #plug-experts（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 技能 | wails-plugins.html:16 | #plug-skills（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 连接器 | wails-plugins.html:17 | #plug-links（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 专家 | wails-plugins.html:21 | #expert-one（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 专家团 | wails-plugins.html:22 | #expert-team（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 搜索 | wails-plugins.html:25 | form submit 处理 | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 安装内置技能 | wails-plugins.html:34 | #reaSkillInstall（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 搜索 | wails-plugins.html:34 | form submit 处理 | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 关闭 | wails-plugins.html:41 | #skillInstallClose（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 确认安装 | wails-plugins.html:41 | #skillInstallConfirm（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 重新检测 | wails-provider.html:10 | #probeCli（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 获取图标 | wails-provider.html:10 | #getProviderIcon（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 更多设置 | wails-provider.html:15 | #providerAdvanced（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 保存 | wails-provider.html:18 | #save（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 获取模型 | wails-provider.html:18 | #list（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 检测连接 | wails-provider.html:18 | #test（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠写死 disabled（需核启用逻辑）；⚠独立旧页，主入口不可达 |
| 删除已保存的连接 | wails-provider.html:19 | #deleteProvider（委托/动态绑定，见绑定点清单） | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 生成专属链接 | wails-room.html:8 | #roomPairAdd（委托/动态绑定，见绑定点清单） | action:list, action:send, /migration/collaboration | ⚠独立旧页，主入口不可达 |
| 复制专属链接 | wails-room.html:8 | #roomPairCopy（委托/动态绑定，见绑定点清单） | action:list, action:send, /migration/collaboration | ⚠独立旧页，主入口不可达 |
| 派发任务 | wails-room.html:9 | #taskSubmit（委托/动态绑定，见绑定点清单） | action:list, action:send, /migration/collaboration | ⚠独立旧页，主入口不可达 |
| 发送 | wails-room.html:10 | #roomSend（委托/动态绑定，见绑定点清单） | action:list, action:send, /migration/collaboration | ⚠独立旧页，主入口不可达 |
| 新建定时任务 | wails-schedule.html:31 | form submit 处理 | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 取消编辑 | wails-schedule.html:32 | #schedCancelEdit → () => { | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| 脱敏预览 | wails-usage.html:31 | #redactRun → async () => { | —（纯 UI/本地） | ⚠独立旧页，主入口不可达 |
| (动态文案) | wails-plugins-data.js:26 | el() 创建后绑 onclick：const pin = el('button', e.pinned ? '取消置顶' : '置顶'); pin.type = 'button'; | action:run, action:list | ⚠独立旧页，主入口不可达 |
| 派任务 | wails-plugins-data.js:30 | el() 创建后绑 onclick：const use = el('button', '派任务'); use.type = 'button'; | action:run, action:list | ⚠独立旧页，主入口不可达 |
| 派任务 | wails-plugins-data.js:50 | el() 创建后绑 onclick：const use = el('button', '派任务'); use.type = 'button'; | action:run, action:list, action:configure | ⚠独立旧页，主入口不可达 |
| 配置 | wails-plugins-data.js:91 | el() 创建后绑 onclick：const config = el('button', '配置'); config.type = 'button'; | action:configure, action:toggle, action:authorize | ⚠独立旧页，主入口不可达 |
| 保存配置 | wails-plugins-data.js:113 | el() 创建后绑 onclick：const save = el('button', '保存配置'); save.type = 'submit'; | action:configure, action:toggle, action:authorize | ⚠独立旧页，主入口不可达 |
| (动态文案) | wails-plugins-data.js:143 | el() 创建后绑 onclick：const toggle = el('button', c.enabled ? '停用' : '启用'); toggle.type = 'button'; | action:toggle, action:authorize, action:detect | ⚠独立旧页，主入口不可达 |
| 去授权 | wails-plugins-data.js:151 | el() 创建后绑 onclick：const auth = el('button', '去授权'); auth.type = 'button'; | action:authorize, action:detect, action:mcp-probe | ⚠独立旧页，主入口不可达 |
| 检测工具 | wails-plugins-data.js:166 | el() 创建后绑 onclick：const detect = el('button', '检测工具'); detect.type = 'button'; | action:detect, action:mcp-probe, action:skill-install | ⚠独立旧页，主入口不可达 |
| 验证 MCP 连接 | wails-plugins-data.js:178 | el() 创建后绑 onclick：const probe = el('button', '验证 MCP 连接'); probe.type = 'button'; | action:mcp-probe, action:skill-install, /migration/skills/installed | ⚠独立旧页，主入口不可达 |

## 全部对话（4）

| 文案 | 来源 | 点击处理 | 后端 action（推断） | 标记 |
|---|---|---|---|---|
| 新建对话 | wails-all-chats.js:66 | #ybAllNew → () => { | chat:delete, chat:list |  |
| 关闭 | wails-all-chats.js:67 | #ybAllClose → closeAll | chat:delete, chat:list |  |
| 重试 | wails-all-chats.js:70 | #ybAllRetry（委托/动态绑定，见绑定点清单） | chat:delete, chat:list |  |
| 删除（删除对话「{…}」） | wails-all-chats.js:77 | 委托 [data-del] | chat:delete, chat:list |  |

## 动态 createElement('button') 创建点（35）

| 页面 | 创建上下文（后续 4 行） | 来源 |
|---|---|---|
| 产物与回收站 | var card=document.createElement('button'); card.className='art-chat-card'; card.setAttribute('aria-label','打开产物「'+a.title+'」'); card.innerHTML=artTile | artifacts.js:1020 |
| 助理协作（Bot 编排弹窗） | const b = document.createElement('button'); b.type = 'button'; b.id = 'ahOpenCollabBtn'; b.className = 'btn btn-secondary btn-sm ah-entry-btn'; b.text | assistant-hub.js:82 |
| 浏览器面板 | const toggle = document.createElement('button'); toggle.className = 'bp-toggle'; toggle.id = 'bpToggle'; toggle.setAttribute('aria-label', '打开浏览器面板'); | browser-panel.js:26 |
| 设置 · 选项问号 | var b = document.createElement('button'); b.type = 'button'; b.className = 'yb-help'; b.textContent = '?'; b.setAttribute('data-tip', text); | help-tips.js:9 |
| 侧栏导航/项目 | var main=document.createElement('button'); main.className='nav-main';main.setAttribute('aria-label','项目'); main.innerHTML=ICONS[n.icon]+'<span>'+n.lab | index.html:2590 |
| 侧栏导航/项目 | var plus=document.createElement('button'); plus.className='nav-plus';plus.title='新建项目';plus.setAttribute('aria-label','新建项目'); plus.innerHTML=ICONS.pl | index.html:2594 |
| 侧栏导航/项目 | var b=document.createElement('button'); b.className='nav-item'+(n.id==='new'?' active':'');b.dataset.id=n.id; b.innerHTML=ICONS[n.icon]+'<span>'+n.lab | index.html:2602 |
| 首页/对话 · 输入区/加号菜单 | var s=document.createElement('button'); s.className='plus-sub-item'+(g.id==='connector'?' conn-item':'');s.setAttribute('role','menuitemcheckbox');s.s | index.html:4161 |
| 首页/对话 · 输入区/加号菜单 | var manage=document.createElement('button'); manage.className='conn-manage'; manage.innerHTML='<svg width="16" height="16" viewBox="0 0 24 24" fill="n | index.html:4201 |
| 首页/对话 · 模型/思考/权限 | var fav=document.createElement('button'); fav.className='rail-btn';fav.dataset.browse='fav';fav.dataset.tip='收藏'; fav.setAttribute('aria-label','收藏的模型 | index.html:4653 |
| 首页/对话 · 模型/思考/权限 | var b=document.createElement('button'); var warn=p.status==='Needs attention',bad=p.status==='Not found'; b.className='rail-btn'+(warn?' warn':bad?' b | index.html:4661 |
| 首页/对话 · 模型/思考/权限 | var add=document.createElement('button'); add.className='rail-btn rail-add';add.dataset.tip='模型设置'; add.setAttribute('aria-label','打开设置 · 模型');add.inn | index.html:4670 |
| 首页/对话 · 模型/思考/权限 | var goSet=document.createElement('button'); goSet.className='prov-btn btn btn-primary';goSet.textContent='去设置 · 模型完成连接'; goSet.style.cssText='display: | index.html:4762 |
| 首页/对话 · 模型/思考/权限 | var go=document.createElement('button'); go.className='prov-btn btn btn-primary';go.textContent='去设置 · 模型添加'; go.style.cssText='display:block;margin:4 | index.html:4775 |
| 设置导航/弹窗壳 | var b=document.createElement('button'); b.className='sm-item'+(item.id===smCurrent?' active':''); b.dataset.id=item.id;b.dataset.label=item.label; b.i | index.html:7475 |
| 设置注入（通用/外观/链接等） | const button = document.createElement('button'); button.type = 'button'; button.className = 'task16-rec'; button.setAttribute('role', 'listitem'); but | task16-bridge.js:452 |
| 设置 · 智能体/本地模型/首页推荐 | const tab = document.createElement('button'); tab.type = 'button'; tab.className = 'task17-rec-tab' + (homeScene === name ? ' active' : ''); tab.textC | task17-bridge.js:464 |
| 设置 · 智能体/本地模型/首页推荐 | const button = document.createElement('button'); button.type = 'button'; button.className = 'task17-home-rec-card'; const label = document.createEleme | task17-bridge.js:484 |
| 语音 | const dlSing = document.createElement('button'); dlSing.id = 'vsModelDownloadSing'; dlSing.textContent = '下载唱歌包'; actions.insertBefore(dlSing, actions | voice-bridge.js:228 |
| 独立旧页 wails-*.html（主入口不可达） | const open = document.createElement('button'); open.type = 'button'; open.textContent = '查看'; open.addEventListener('click', () => preview(a)); li.app | wails-artifacts.js:44 |
| 独立旧页 wails-*.html（主入口不可达） | const fav = document.createElement('button'); fav.type = 'button'; fav.textContent = a.favorite ? '取消收藏' : '收藏'; fav.addEventListener('click', async ( | wails-artifacts.js:48 |
| 独立旧页 wails-*.html（主入口不可达） | const del = document.createElement('button'); del.type = 'button'; del.textContent = '删除'; del.addEventListener('click', async () => { if (!confirm(`删 | wails-artifacts.js:52 |
| 独立旧页 wails-*.html（主入口不可达） | const restore = document.createElement('button'); restore.type = 'button'; restore.textContent = '恢复'; restore.addEventListener('click', async () => { | wails-artifacts.js:59 |
| 独立旧页 wails-*.html（主入口不可达） | const purge = document.createElement('button'); purge.type = 'button'; purge.textContent = '彻底删除'; purge.addEventListener('click', async () => { if (! | wails-artifacts.js:62 |
| 首页/对话 · 附件 | const x = document.createElement('button'); x.className = 'chip-x'; x.title = '移除'; x.setAttribute('aria-label', '移除「' + ref.name + '」'); x.textConten | wails-attachments.js:24 |
| 独立旧页 wails-*.html（主入口不可达） | const row=document.createElement('li'), name=document.createElement('span'), clear=document.createElement('button'); name.textContent=f.name+(f.state= | wails-chat.js:13 |
| 独立旧页 wails-*.html（主入口不可达） | const btn = document.createElement('button'); btn.type = 'button'; btn.textContent = actionLabel; btn.dataset.cliAction = action; btn.dataset.cliId =  | wails-cli.js:11 |
| 独立旧页 wails-*.html（主入口不可达） | const submit = document.createElement('button'); submit.type = 'button'; submit.textContent = '提交验证码'; const cancel = document.createElement('button') | wails-cli.js:81 |
| 独立旧页 wails-*.html（主入口不可达） | const cancel = document.createElement('button'); cancel.type = 'button'; cancel.textContent = '取消登录'; notice.append(document.createElement('br'), inpu | wails-cli.js:83 |
| 独立旧页 wails-*.html（主入口不可达） | const b=document.createElement('button');b.type='button';b.textContent=text; b.onclick=()=>mutate({action,id:item.id});li.append(' ',b); }; if(item.st | wails-room-pair.js:21 |
| 独立旧页 wails-*.html（主入口不可达） | const btn=document.createElement('button');btn.type='button';btn.textContent='\u53d6\u6d88\u4efb\u52a1'; btn.onclick=()=>mutate('cancel',{task_id:t.ID | wails-room-tasks.js:36 |
| 独立旧页 wails-*.html（主入口不可达） | const toggle = document.createElement('button'); toggle.type = 'button'; toggle.textContent = t.enabled ? '停用' : '启用'; toggle.addEventListener('click' | wails-schedule.js:33 |
| 独立旧页 wails-*.html（主入口不可达） | const edit = document.createElement('button'); edit.type = 'button'; edit.textContent = '编辑'; edit.addEventListener('click', () => { editingId = t.id; | wails-schedule.js:40 |
| 独立旧页 wails-*.html（主入口不可达） | const del = document.createElement('button'); del.type = 'button'; del.textContent = '删除'; del.addEventListener('click', async () => { if (!confirm(`删 | wails-schedule.js:49 |
| 独立旧页 wails-*.html（主入口不可达） | const button=document.createElement('button');button.type='button';button.textContent='预览与安装';button.dataset.skillId=item.skillId;button.dataset.skill | wails-skills-search.js:17 |

## 疑似死按钮/假功能汇总（按功能核）

### A. 后端无映射，点了必报错（invoke 找不到处理）
- `cancel_task`（task6-bridge.js:1012）：发送队列「立即发送」时取消当前任务，三套 invoke 映射（wails-provider-bridge / wails-task-bridge / wails-projects __yanbanWails）均无此命令 → toast 报错且不发送。
- `model_favorite_toggle`（models-ui.js:426）：设置·模型里模型星标收藏，无映射 → toast「尚未迁移到 Go 版」，收藏不生效。

### B. 映射存在但明确抛「尚未接通」（点了如实报错，功能未做）
- 提供方编辑保存 `provider_update`、删除提供方 `provider_delete`（wails-provider-bridge.js:376-379）；非 Magpie 的 `provider_add`（:434）。
- 对话自动入库开关 `knowledge_set_auto_ingest`（wails-projects.js:87）；知识库状态恒报 auto_ingest=false（:83）。
- 文件默认打开方式 `file_assoc_status/set/open_chat`、系统通知设置跳转、备份自选保存位置 `data_export_full_dialog`、电脑操控模式/流式/选窗口/选程序/接管恢复（wails-task-bridge.js:232-236,282,465-488）。
- 协作附件（wails-room-bridge.js:257）；图片附件粘贴添加（wails-attachments.js:113）。
- 自定义供应商图标获取 `custom_provider_fetch_icon` 恒回首字母字砖（wails-provider-bridge.js:553）。

### C. 界面明示未做（禁用/即将推出，非假装）
- 设置·个人主页：index 内置版昵称禁用、更改/更换/解绑写死 disabled（index.html:5752 smAccountHtml），但 task6-bridge.js:349 在 runtime=wails 时以 window.smAccountHtml 覆盖为真版（更换照片/昵称/邮箱/退出登录，手机号更换仍 data-toast 即将推出 :369）；非 wails 预览看到的是禁用版。
- 本地预测模型「即将推出」禁用按钮（task17-bridge.js:80）；连接器 availability 非 available 时标「即将推出」、密钥输入禁用（connectors.js:53,145）。
- SM_PAGES 回退行 button 型点了 toast「X即将推出」（index.html:7463）——现 SM_PAGES 只剩 about/help 两页且 about/update/help 均被专用页接管，此回退实际难触发。
- 项目子编排 diff 面板：worktree「待后端创建」、diff「后端接通后显示」（orchestration.js render）；派活本身走 delegate_task 真模型。
- 语音设置本地模型三钮写死 disabled：「即将推出/取消/删除」（index.html:2102-2104）。
- 助理 Bot 页说明文案过期：注文称「后端暂未提供删除单个 Bot 的 action」（assistant-hub.js:237），但同页已有「删除 Bot」按钮且走 action bot_delete（:213,339，Go 有此 case）——文案与实现矛盾，需改文案或核后端。

### D. 写死 disabled、靠状态启用（需真机核启用条件）
- 静态写死 disabled 且靠 JS 启用：协作发送 collabSend（index.html:1981）、项目创建 projCreate（:2335）、引导允许/拒绝连接（:2491-2492）、完成设置 setupFinish（:2521）。启用条件错位即死按钮，发布前逐个真点。
- 条件 disabled（正常状态逻辑，非问题）：assistant-hub Bot 页一组（busy 时禁用，assistant-hub.js:206-415）、产物幻灯上一页/下一页（artifacts.js:250-252）、Magpie 重新检测（index.html:5467）。

### E. 仅保存选择、不生效（设置开关类，界面有小字说明）
- task16-bridge 翻译表自述：锁屏运行方式、防休眠、开机启动、代理、技能自动安装/自动更新、系统通知、弹窗提醒、本地预测灰字、自动多智能体编排等开关「尚未接通 Go 后端，仅保存选择」（task16-bridge.js:86-105）。对应设置行在通用/智能体/对话流组。
- 项目列表本体存 localStorage（index.html:2641 saveProjects），与后端 project_list 并存，两处数据源需核一致性。

### F. 不可达/无入口
- 独立旧页 wails-chat/room/plugins/artifacts/schedule/knowledge/usage/provider/magpie/cloud.html 及配套 JS：主入口 index.html 无任何链接，仅旧页间 workbench 导航互链（wails-workbench.js:5-14）。其中按钮全部计入上表末节。
- 设置·编排页 smOrchestrateHtml / 配对页 pairing：smPageHtml 有分支但 SM_GROUPS 导航无此二项，全仓无 selectSettings('orchestrate'/'pairing') 调用（index.html:7207,7443-7460）。
- 终端：全 UI 无终端入口（仅引导文案提及，index.html:7767）；diff 仅编排占位面板 + 对话流 flowFileDiff 开关。
- placeholder 占位页：NAV 六项均有真页面，此页仅兜底（index.html:2635-2638），正常不可达。

### G. 演示/模板内按钮
- artifacts.js:1005「点我试试」为网页产物模板示例内容，点了改字「点过了」；若随模板发给用户属演示残留。


## 附录：点击绑定点清单（450）


### artifacts.js

- artifacts.js:423 `$('#artChips').addEventListener('click',function(e){`
- artifacts.js:443 `$('#artBody').addEventListener('click',async function(e){`
- artifacts.js:499 `document.addEventListener('click',function(e){`
- artifacts.js:669 `$('#artSeg').addEventListener('click',function(e){`
- artifacts.js:687 `$('#artVerMenu').addEventListener('click',function(e){`
- artifacts.js:700 `$('#artOldBanner').addEventListener('click',function(e){`
- artifacts.js:724 `$('#artPreview').addEventListener('click',function(e){`
- artifacts.js:728 `$('#artDownloadMenu').addEventListener('click',function(e){`
- artifacts.js:735 `$('#artMoreMenu').addEventListener('click',function(e){`
- artifacts.js:743 `$('#artPanelFoot').addEventListener('click',function(e){`
- artifacts.js:831 `$('#artRenameOverlay').addEventListener('click',function(e){if(e.target===this)closeArtRename()});`
- artifacts.js:915 `$('#artShareOverlay').addEventListener('click',function(e){if(e.target===this)closeArtShare()});`
- artifacts.js:932 `$('#artShareDays').addEventListener('click',async function(e){`
- artifacts.js:1133 `document.addEventListener('click',function(event){`
- artifacts.js:430 `artSortBtn') => function(){`
- artifacts.js:438 `artViewBtn') => function(){`
- artifacts.js:571 `overlay.querySelector('[data-dirty-cancel]') => close`
- artifacts.js:572 `overlay.querySelector('[data-dirty-x]') => close`
- artifacts.js:573 `overlay.querySelector('[data-dirty-discard]') => function(){close()`
- artifacts.js:574 `overlay.querySelector('[data-dirty-save]') => async function(){if(await saveArtVersion()){close()`
- artifacts.js:575 `overlay => function(event){if(event.target===overlay)close()}`
- artifacts.js:650 `artPanelClose') => function(){guardArtDirty(closeArtifactPanel)}`
- artifacts.js:651 `artPanelPin') => function(){`
- artifacts.js:656 `artPanelStar') => async function(){`
- artifacts.js:660 `artPanelShare') => function(){var a=artPanelArt()`
- artifacts.js:666 `artPanelDownload') => function(e){e.stopPropagation()`
- artifacts.js:667 `artPanelMore') => function(e){e.stopPropagation()`
- artifacts.js:668 `artVerBtn') => function(e){e.stopPropagation()`
- artifacts.js:682 `artSaveBtn') => async function(){`
- artifacts.js:829 `artRenameCancel') => closeArtRename`
- artifacts.js:830 `artRenameX') => closeArtRename`
- artifacts.js:913 `artShareClose') => closeArtShare`
- artifacts.js:914 `artShareX') => closeArtShare`
- artifacts.js:916 `artShareSwitch') => async function(){`
- artifacts.js:940 `artCodeSwitch') => async function(){`
- artifacts.js:947 `artCodeRefresh') => async function(){`
- artifacts.js:952 `artCopyLink') => function(){`
- artifacts.js:1027 `card => function(){openArtifact(a.id)}`
- artifacts.js:1097 `overlay.querySelector('[data-root-cancel]') => close`
- artifacts.js:1098 `overlay.querySelector('[data-root-x]') => close`
- artifacts.js:1100 `overlay => function(event){if(event.target===overlay)close()}`
- artifacts.js:1101 `overlay.querySelector('[data-root-save]') => async function(){`

### assistant-hub.js

- assistant-hub.js:101 `overlay.addEventListener('click', (e) => {`
- assistant-hub.js:85 `b => () => window.__assistantHubOpen('bots')`
- assistant-hub.js:106 `ahClose') => closeHub`
- assistant-hub.js:271 `el => fn`
- assistant-hub.js:315 `btn => async () => {`
- assistant-hub.js:331 `btn => () => runBotById(btn.dataset.botRun)`
- assistant-hub.js:333 `btn => async () => {`
- assistant-hub.js:347 `btn => async () => {`
- assistant-hub.js:457 `el => fn`

### browser-panel.js

- browser-panel.js:81 `b => () => { currentId = b.dataset.space`
- browser-panel.js:82 `bpNewSpace') => () => createSpace(false)`
- browser-panel.js:83 `bpNewIsolated') => () => createSpace(true)`
- browser-panel.js:92 `el => (e) => { if (e.target.closest('[data-close-tab]')) return`
- browser-panel.js:95 `b => (e) => { e.stopPropagation()`
- browser-panel.js:98 `nt => () => call('new_tab', { space_id: cur.id, url: $('#bpAddr').value.trim`
- browser-panel.js:155 `el => async () => {`
- browser-panel.js:173 `bpBack') => async () => { const c = current()`
- browser-panel.js:174 `bpFwd') => async () => { const c = current()`
- browser-panel.js:175 `bpReload') => async () => { const c = current()`
- browser-panel.js:176 `bpSnapBtn') => snapshot`
- browser-panel.js:177 `bpTakeover') => async () => { const c = current()`
- browser-panel.js:178 `bpResume') => async () => { const c = current()`
- browser-panel.js:179 `bpStopSpace') => async () => { const c = current()`
- browser-panel.js:187 `bpFillBtn') => () => fill(false)`
- browser-panel.js:188 `bpFillSubmitBtn') => () => fill(true)`
- browser-panel.js:199 `toggle => () => setOpen(!open)`
- browser-panel.js:200 `bpClose') => () => setOpen(false)`

### connectors.js

- connectors.js:231 `if (authBtn) authBtn.addEventListener('click', async () => {`
- connectors.js:250 `if (toggleBtn) toggleBtn.addEventListener('click', async () => {`
- connectors.js:264 `if (discBtn) discBtn.addEventListener('click', async () => {`
- connectors.js:276 `if (delCustomBtn) delCustomBtn.addEventListener('click', async () => {`
- connectors.js:305 `document.getElementById('cnToolRun').addEventListener('click', async (ev) => {`
- connectors.js:337 `if (detectBtn) detectBtn.addEventListener('click', async () => {`
- connectors.js:352 `if (probeBtn) probeBtn.addEventListener('click', async () => {`
- connectors.js:369 `document.addEventListener('click', (e) => {`

### ctx-ring.js

- ctx-ring.js:135 `document.addEventListener('click', function (e) {`
- ctx-ring.js:30 `w.querySelector('.ctx-ring') => function (e) {`
- ctx-ring.js:102 `btn => function () {`

### custom-provider-ui.js

- custom-provider-ui.js:447 `$('#cpModelList').addEventListener('click', (event) => {`
- custom-provider-ui.js:532 `$('#cpPresetGrid').addEventListener('click', (event) => {`
- custom-provider-ui.js:876 `document.addEventListener('click', (event) => {`
- custom-provider-ui.js:299 `button => () => setProtocol(button.dataset.cpProtocol)`
- custom-provider-ui.js:302 `button => () => setBilling(button.dataset.cpBilling)`
- custom-provider-ui.js:304 `cpClose') => close`
- custom-provider-ui.js:305 `cpCancel') => close`
- custom-provider-ui.js:306 `overlay => (event) => { if (event.target === overlay) close()`
- custom-provider-ui.js:308 `cpKeyEye') => () => {`
- custom-provider-ui.js:315 `cpDetect') => async () => {`
- custom-provider-ui.js:337 `cpFetchModels') => async () => {`
- custom-provider-ui.js:354 `cpTestModels') => async () => {`
- custom-provider-ui.js:396 `cpSelectAll') => () => {`
- custom-provider-ui.js:402 `cpInvertSelected') => () => {`
- custom-provider-ui.js:408 `cpClearSelected') => () => {`
- custom-provider-ui.js:424 `cpAddModel') => () => {`
- custom-provider-ui.js:457 `cpIconFile') => () => $('#cpIconFileInput').click()`
- custom-provider-ui.js:466 `cpIconFetch') => async () => {`
- custom-provider-ui.js:497 `cpBalanceTest') => async () => {`
- custom-provider-ui.js:506 `button => () => { $('#cpContextWindow').value = button.dataset.cpContext`
- custom-provider-ui.js:507 `button => () => { $('#cpMaxOutput').value = button.dataset.cpMax`
- custom-provider-ui.js:565 `cpSave') => async () => {`
- custom-provider-ui.js:844 `row => (event) => {`
- custom-provider-ui.js:850 `button => async (event) => {`

### experts-repo.js

- experts-repo.js:279 `document.addEventListener('click', async (e) => {`
- experts-repo.js:147 `document.getElementById('xrFillChat') => async () => {`
- experts-repo.js:164 `document.getElementById('xrRunNow') => () => runSingleExpert(e)`
- experts-repo.js:218 `document.getElementById('xrTeamChat') => () => {`
- experts-repo.js:227 `document.getElementById('xrTeamGo') => async () => {`
- experts-repo.js:264 `document.getElementById('ntSave') => async () => {`

### help-tips.js

- help-tips.js:16 `b.addEventListener('click', function (e) { e.preventDefault(); e.stopPropagation(); b.focus(); });`

### index.html

- index.html:2693 `$('#projBody').addEventListener('click',function(e){`
- index.html:2743 `document.addEventListener('click',function(){`
- index.html:2777 `$('#projOverlay').addEventListener('click',function(e){if(e.target===this)closeProjModal()});`
- index.html:3151 `$('#plugOverlay').addEventListener('click',function(e){`
- index.html:3234 `$('#plugSeg').addEventListener('click',function(e){`
- index.html:3242 `$('#plugSections').addEventListener('click',function(e){`
- index.html:3493 `menu.addEventListener('click',function(e){`
- index.html:3501 `document.addEventListener('click',closePlugAddMenus);`
- index.html:3695 `clearBtn.addEventListener('click',function(e){e.preventDefault();e.stopPropagation();clear()});`
- index.html:3755 `el.addEventListener('click',function(e){`
- index.html:3799 `input.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:3830 `$('#recentMenu').addEventListener('click',function(e){`
- index.html:3835 `document.addEventListener('click',function(e){`
- index.html:3870 `$('#confirmOverlay').addEventListener('click',function(e){if(e.target===this)closeConfirm()});`
- index.html:4219 `searchInput.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:4228 `item.addEventListener('click',function(e){`
- index.html:4247 `plusMenu.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:4611 `mpop.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:4799 `b.addEventListener('click',function(){selectModel(row,it)});`
- index.html:4800 `b.querySelector('.mrow-star').addEventListener('click',function(e){`
- index.html:4858 `wrap.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:4906 `document.addEventListener('click',function(e){`
- index.html:4994 `document.addEventListener('click',closeMenus);`
- index.html:4999 `document.addEventListener('click',function(e){`
- index.html:5187 `$('#searchOverlay').addEventListener('click',function(e){if(e.target===this)closeSearch()});`
- index.html:5202 `if(backdrop)backdrop.addEventListener('click',hideSide);`
- index.html:5203 `$('.main').addEventListener('click',function(e){`
- index.html:5361 `root.addEventListener('click',function(e){`
- index.html:5618 `$('#provOverlay').addEventListener('click',function(e){if(e.target===this)closeProvModal()});`
- index.html:5677 `settingsMenu.addEventListener('click',function(e){e.stopPropagation()});`
- index.html:5694 `document.addEventListener('click',closeSettings);`
- index.html:6018 `ov.addEventListener('click',function(e){if(e.target===this)closeMemModal()});`
- index.html:6649 `document.addEventListener('click',function(e){`
- index.html:7026 `root.addEventListener('click',function(event){`
- index.html:7352 `document.addEventListener('click',function(e){`
- index.html:7380 `list.addEventListener('click',function(e){`
- index.html:7436 `overlay.addEventListener('click',function(e){if(e.target===overlay)close();});`
- index.html:7503 `smMain.addEventListener('click',function(e){`
- index.html:7591 `$('#settingsOverlay').addEventListener('click',function(e){if(e.target===this)closeSettingsModal()});`
- index.html:7621 `loginOverlay.addEventListener('click',function(e){if(e.target===loginOverlay)closeLoginAndGuide()});`
- index.html:7671 `agreeEl.addEventListener('click',toggleAgree);`
- index.html:7949 `setupOverlay.addEventListener('click',function(e){if(e.target===setupOverlay)skipSetupWizard()});`
- index.html:8207 `asstGuideOverlay.addEventListener('click',function(e){if(e.target===asstGuideOverlay)dismissOnboardingOverlays(true)});`
- index.html:8224 `<script>document.addEventListener('click',e=>{const t=e.target.closest('button,a,[role="button"]');if(t&&t.textContent.trim()==='知`
- index.html:8254 `if(qc)qc.addEventListener('click',function(e){`
- index.html:8264 `if(wc)wc.addEventListener('click',function(e){`
- index.html:2593 `main => function(){onNav(n)}`
- index.html:2597 `plus => function(e){e.stopPropagation()`
- index.html:2598 `row => function(){onNav(n)}`
- index.html:2605 `b => function(){onNav(n)}`
- index.html:2746 `projNewBtn') => function(){openProjModal()}`
- index.html:2747 `projSortBtn') => function(){`
- index.html:2752 `projSearchBtn') => function(){`
- index.html:2775 `projCancel') => closeProjModal`
- index.html:2776 `projCloseX') => closeProjModal`
- index.html:3332 `skCancel') => closePlugModal`
- index.html:3333 `skSave') => async function(){`
- index.html:3393 `pfCancel') => closePlugModal`
- index.html:3394 `pfSave') => async function(){`
- index.html:3481 `btn => function(e){`
- index.html:3677 `d => function(){if(!d.querySelector('.rename-input'))openRecent(title)}`
- index.html:3678 `d.querySelector('.more-btn') => function(e){e.stopPropagation()`
- index.html:3707 `recentFilter') => function(e){e.stopPropagation()`
- index.html:3716 `recentHead') => function(){`
- index.html:3850 `confirmCancel') => closeConfirm`
- index.html:3851 `confirmClose') => closeConfirm`
- index.html:3852 `confirmOk') => function(){var cb=confirmCallback`
- index.html:4094 `chip.querySelector('.chip-x') => function(){removeChip(label)}`
- index.html:4174 `s => function(e){`
- index.html:4204 `manage => function(e){`
- index.html:4278 `plusBtn => function(e){`
- index.html:4393 `send => function(){if(!ta.value.trim()&&!(window.__yanbanAttachRefs&&window.__`
- index.html:4402 `b => function(){if(window.__yanbanVoice)window.__yanbanVoice.toggleComposer`
- index.html:4610 `row.modelBtn => function(e){e.stopPropagation()`
- index.html:4618 `b => function(){state.speed=b.dataset.speed`
- index.html:4657 `fav => function(){setBrowse(row,'fav')}`
- index.html:4667 `b => function(){setBrowse(row,p.key)}`
- index.html:4673 `add => function(){`
- index.html:4765 `goSet => function(){closeMenus()`
- index.html:4778 `go => function(){closeMenus()`
- index.html:4844 `t => function(){apply(i,true)`
- index.html:4898 `it => function(e){e.stopPropagation()`
- index.html:5182 `d => function(){closeSearch()`
- index.html:5190 `showSide') => function(){$('#sidebar').classList.remove('hidden')}`
- index.html:5351 `refresh => function(){`
- index.html:5497 `el => function(){`
- index.html:5503 `if(re)re => function(){`
- index.html:5511 `if(test)test => function(){`
- index.html:5515 `el => function(){`
- index.html:5587 `el => function(){st.defKey=el.dataset.provOpt`
- index.html:5591 `if(more)more => function(){st.showMore=true`
- index.html:5593 `el => function(){`
- index.html:5616 `provCancel') => closeProvModal`
- index.html:5617 `provCloseX') => closeProvModal`
- index.html:5622 `provBack') => function(){`
- index.html:5626 `provNext') => function(){`
- index.html:5667 `settingsBtn => function(e){`
- index.html:5679 `item => function(){`
- index.html:5912 `btn => function(){`
- index.html:5972 `btn => function(){`
- index.html:5979 `btn => function(){`
- index.html:5986 `btn => function(){`
- index.html:5995 `btn => function(){memEditing=-1`
- index.html:6012 `if(openBtn)openBtn => function(){memReturnFocus=openBtn`
- index.html:6016 `memClose') => closeMemModal`
- index.html:6017 `memDoneBtn') => closeMemModal`
- index.html:6019 `memImportBtn') => function(){`
- index.html:6093 `btn => function(){`
- index.html:6101 `if(addBtn)addBtn => function(){`
- index.html:6115 `d.querySelector('button') => function(){d.close()`
- index.html:6117 `learn => showLearn`
- index.html:6956 `if(genBtn)genBtn => async function(){`
- index.html:6965 `if(copyBtn)copyBtn => function(){`
- index.html:6969 `if(cancelBtn)cancelBtn => async function(){`
- index.html:6976 `if(allowBtn)allowBtn => async function(){`
- index.html:6986 `if(rejectBtn)rejectBtn => async function(){`
- index.html:7034 `if(save)save => async function(){`
- index.html:7058 `if(cancel)cancel => function(){root.querySelector('#asstCustomForm').hidden=true`
- index.html:7095 `btn => function(){`
- index.html:7106 `btn => function(){`
- index.html:7130 `if(exp)exp => function(){`
- index.html:7141 `imp => function(){file.click()}`
- index.html:7176 `if(openBtn)openBtn => function(){`
- index.html:7240 `start => async function(){`
- index.html:7272 `sw => function(){`
- index.html:7281 `btn => function(e){`
- index.html:7288 `opt => function(e){`
- index.html:7308 `if(restartGuide)restartGuide => async function(){`
- index.html:7319 `if(preview)preview => function(){`
- index.html:7419 `btn => function(){`
- index.html:7435 `smHelpClose') => close`
- index.html:7479 `b => function(){selectSettings(item.id)}`
- index.html:7590 `settingsClose') => closeSettingsModal`
- index.html:7620 `loginClose') => closeLoginAndGuide`
- index.html:7633 `loginSwitchBtn') => function(){setLoginMode(loginMode==='reg'?'pwd':'reg')}`
- index.html:7640 `btn => function(){`
- index.html:7675 `loginSubmit') => function(){`
- index.html:7773 `setupAuthBack') => function(){`
- index.html:7778 `if(codeBtn)codeBtn => async function(){`
- index.html:7819 `b => function(){setupInstall(b.dataset.setupInstall)}`
- index.html:7822 `b => function(){setupLogin(b.dataset.setupLogin)}`
- index.html:7825 `b => async function(){b.disabled=true`
- index.html:7828 `b => function(){setupOpenCustomProvider('custom')}`
- index.html:7831 `b => function(){setupOpenCustomProvider('select')}`
- index.html:7946 `setupClose') => skipSetupWizard`
- index.html:7947 `setupSkip') => skipSetupWizard`
- index.html:7948 `setupFinish') => finishSetupWizard`
- index.html:8013 `b => function(){asstGuideConnect(b.dataset.asstGuideConnect)}`
- index.html:8016 `b => function(){asstGuideActivate(b.dataset.asstGuideActivate)}`
- index.html:8019 `b => function(){asstGuideRevoke(b.dataset.asstGuideRevoke)}`
- index.html:8145 `asstGuideCustomBack') => function(){$('#asstGuideCustomForm').hidden=true`
- index.html:8146 `asstGuideAllowBtn') => async function(){`
- index.html:8155 `asstGuideRejectBtn') => async function(){`
- index.html:8164 `asstGuideCustomSave') => async function(){`
- index.html:8195 `asstGuideCopyBtn') => function(){`
- index.html:8199 `if(_gic)_gic => function(){`
- index.html:8203 `asstGuideClose') => asstGuideToSetup`
- index.html:8204 `asstGuideClose') => function(){dismissOnboardingOverlays(true)}`
- index.html:8205 `asstGuideSkip') => function(){dismissOnboardingOverlays(true)}`
- index.html:8206 `asstGuideNext') => asstGuideToSetup`

### knowledge-go.js

- knowledge-go.js:136 `if (fn) b.addEventListener('click', fn);`
- knowledge-go.js:262 `modalX.addEventListener('click', closeModal);`
- knowledge-go.js:263 `overlay.addEventListener('click', e => { if (e.target === overlay) closeModal(); });`
- knowledge-go.js:354 `b.addEventListener('click', () => { state.category = value; loadDocs(); renderFilters(); });`
- knowledge-go.js:381 `b.addEventListener('click', () => {`
- knowledge-go.js:445 `b.addEventListener('click', () => { query.value = name; doSearch(); showGraph(name); });`
- knowledge-go.js:508 `searchBtn.addEventListener('click', doSearch);`
- knowledge-go.js:510 `askBtn.addEventListener('click', async () => {`
- knowledge-go.js:726 `organizeBtn.addEventListener('click', async () => {`
- knowledge-go.js:779 `pathBtn.addEventListener('click', async () => {`

### models-ui.js

- models-ui.js:773 `if (overlay) overlay.addEventListener('click', (event) => { if (event.target === overlay) window.closeProvModal(); });`
- models-ui.js:296 `overlay.querySelector('[data-ok]') => () => done(input.value.trim())`
- models-ui.js:297 `overlay.querySelector('[data-cancel]') => () => done(null)`
- models-ui.js:314 `button => () => { if (typeof window.openProvModal === 'function') window.openPro`
- models-ui.js:318 `refresh => async () => {`
- models-ui.js:334 `root => async (event) => {`
- models-ui.js:597 `button => () => {`
- models-ui.js:607 `redetect => () => runMagpieDetect(st)`
- models-ui.js:613 `test => async () => {`
- models-ui.js:633 `button => () => {`
- models-ui.js:709 `element => () => {`
- models-ui.js:719 `more => () => { st.showMore = true`
- models-ui.js:721 `element => () => {`
- models-ui.js:770 `clone => () => window.closeProvModal()`
- models-ui.js:781 `clone => () => {`
- models-ui.js:790 `clone => async () => {`

### orchestration.js

- orchestration.js:57 `document.getElementById('orchBack') => close`
- orchestration.js:58 `document.getElementById('orchAuto') => autoSplit`
- orchestration.js:59 `document.getElementById('orchAdd') => function(){`
- orchestration.js:67 `n => function(){orch.botId=+n.dataset.bot`
- orchestration.js:69 `if(send)send => async function(){`

### skills-repo.js

- skills-repo.js:183 `document.getElementById('repoInstallGo').addEventListener('click', async (e) => {`
- skills-repo.js:244 `document.addEventListener('click', async (e) => {`

### task16-bridge.js

- task16-bridge.js:381 `document.addEventListener('click', (event) => {`
- task16-bridge.js:512 `if (navNew) navNew.addEventListener('click', () => { recommendationShown = false; lastRecommendationKey = ''; hideRecommendations(`
- task16-bridge.js:553 `document.addEventListener('click', (event) => {`
- task16-bridge.js:461 `button => async () => {`

### task17-bridge.js

- task17-bridge.js:40 `overlay.addEventListener('click', (event) => { if (event.target === overlay) close(false); });`
- task17-bridge.js:38 `overlay.querySelector('[data-task17-cancel]') => () => close(false)`
- task17-bridge.js:39 `overlay.querySelector('[data-task17-ok]') => () => close(true)`
- task17-bridge.js:140 `download => () => startLocalDownload()`
- task17-bridge.js:142 `cancel => cancelLocalDownload`
- task17-bridge.js:144 `remove => deleteLocalModel`
- task17-bridge.js:146 `engineDownload => startEngineDownload`
- task17-bridge.js:148 `engineCancel => cancelEngineDownload`
- task17-bridge.js:150 `button => () => changeLocalTier(button.dataset.lmTier)`
- task17-bridge.js:468 `tab => () => { homeScene = homeScene === name ? '' : name`
- task17-bridge.js:494 `button => () => {`
- task17-bridge.js:571 `run => async () => {`
- task17-bridge.js:583 `view => async () => {`

### task21-bridge.js

- task21-bridge.js:32 `t21ResumeBtn') => async (event) => {`
- task21-bridge.js:43 `t21ResumeDismiss') => () => bar.remove()`
- task21-bridge.js:81 `t21RecallClose') => () => box.remove()`
- task21-bridge.js:83 `btn => async () => { await invoke('memory_layered_delete', { id: Number(btn.d`

### task23-bridge.js

- task23-bridge.js:41 `overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });`
- task23-bridge.js:40 `projectRolesClose') => close`
- task23-bridge.js:68 `projectRolesSave') => async () => {`
- task23-bridge.js:84 `projectRolesDispatch') => async () => {`
- task23-bridge.js:124 `button => () => showSchedulePage()`
- task23-bridge.js:144 `document.getElementById('t23ScheduleCreate') => async () => {`
- task23-bridge.js:190 `records => () => showScheduleRuns(job.schedule_id)`
- task23-bridge.js:192 `toggle => async () => { try { await invoke('set_scheduled_task_enabled', { sched`
- task23-bridge.js:194 `remove => async () => { try { await invoke('delete_scheduled_task', { scheduleId`
- task23-bridge.js:235 `run => async () => { try { const report = await invoke('memory_maintenance_ru`

### task6-bridge.js

- task6-bridge.js:261 `document.addEventListener('click', (event) => {`
- task6-bridge.js:495 `overlay.addEventListener('click', (event) => { if (event.target === overlay) closeMemoryModal(); });`
- task6-bridge.js:881 `if (projectBody) projectBody.addEventListener('click', async (event) => {`
- task6-bridge.js:1087 `document.addEventListener('click', (event) => {`
- task6-bridge.js:429 `button => () => { memoryEditing = +button.dataset.memEdit`
- task6-bridge.js:431 `button => () => { memoryEditing = -1`
- task6-bridge.js:433 `button => async () => {`
- task6-bridge.js:440 `button => async () => {`
- task6-bridge.js:450 `button => async () => {`
- task6-bridge.js:477 `open => openMemoryModal`
- task6-bridge.js:482 `auto => async () => {`
- task6-bridge.js:493 `memClose') => closeMemoryModal`
- task6-bridge.js:494 `memDoneBtn') => closeMemoryModal`
- task6-bridge.js:496 `memImportBtn') => async () => {`
- task6-bridge.js:565 `button => async () => {`
- task6-bridge.js:578 `add => () => { form.hidden = !form.hidden`
- task6-bridge.js:580 `confirm => async () => {`
- task6-bridge.js:603 `dialog.querySelector('button') => () => { dialog.close()`
- task6-bridge.js:607 `learn => showLearn`
- task6-bridge.js:629 `sw => async () => {`
- task6-bridge.js:699 `tryBtn => async () => {`
- task6-bridge.js:709 `wordsSave => async () => {`
- task6-bridge.js:717 `exportButton => async () => {`
- task6-bridge.js:737 `historyClear => async () => {`
- task6-bridge.js:758 `pickBtn => () => fileInput.click()`
- task6-bridge.js:772 `importBtn => async () => {`
- task6-bridge.js:800 `clearButton => () => {`

### tray.js

- tray.js:28 `overlay.addEventListener('click', (e) => { if (e.target === overlay) hide(); });`
- tray.js:27 `trayCloseCancel') => hide`
- tray.js:39 `trayCloseTray') => () => choose('tray')`
- tray.js:40 `trayCloseQuit') => () => choose('quit')`

### update.js

- update.js:197 `document.addEventListener('click', (e) => { if (!button.contains(e.target)) button.classList.remove('tip-open'); });`
- update.js:199 `button.addEventListener('click', activate);`
- update.js:215 `document.addEventListener('click', (e) => {`
- update.js:263 `cl.addEventListener('click', (e) => { if (e.target === cl) close(); }, { once: true });`
- update.js:250 `full => () => { if (payload.full_changelog_url) window.open(payload.full_chang`
- update.js:261 `ok => close`
- update.js:262 `x => close`

### usage-panel.js

- usage-panel.js:260 `button.addEventListener('click', toggle);`
- usage-panel.js:262 `document.addEventListener('click', (event) => {`
- usage-panel.js:180 `refresh => (event) => { event.stopPropagation()`
- usage-panel.js:182 `retry => (event) => { event.stopPropagation()`
- usage-panel.js:184 `btn => (event) => { event.stopPropagation()`

### voice-bridge.js

- voice-bridge.js:260 `panel.addEventListener('click', async (event) => {`
- voice-bridge.js:481 `overlay.addEventListener('click', (event) => {`
- voice-bridge.js:564 `settings.addEventListener('click', async (event) => {`
- voice-bridge.js:612 `document.addEventListener('click', (event) => {`
- voice-bridge.js:490 `exitBtn => (e) => { e.stopPropagation()`
- voice-bridge.js:493 `micBtn => (e) => {`
- voice-bridge.js:546 `plusBtn => (e) => {`
- voice-bridge.js:553 `pill => (e) => { e.stopPropagation()`
- voice-bridge.js:555 `gear => (e) => {`
- voice-bridge.js:597 `micSettings => () => {`

### wails-all-chats.js

- wails-all-chats.js:147 `document.addEventListener('click', (e) => {`
- wails-all-chats.js:88 `ybAllClose') => closeAll`
- wails-all-chats.js:89 `ybAllNew') => () => {`
- wails-all-chats.js:96 `retry => () => openAll()`
- wails-all-chats.js:105 `row => (e) => { if (!e.target.closest('[data-del]')) open()`
- wails-all-chats.js:109 `btn => async (e) => {`
- wails-all-chats.js:154 `viewAll => openAll`

### wails-artifacts.js

- wails-artifacts.js:45 `open.addEventListener('click', () => preview(a));`
- wails-artifacts.js:50 `fav.addEventListener('click', async () => { try { await api({action:'favorite', id:a.id}); await load(); }`
- wails-artifacts.js:53 `del.addEventListener('click', async () => {`
- wails-artifacts.js:60 `restore.addEventListener('click', async () => { try { await api({action:'restore', id:a.id}); await load(); }`
- wails-artifacts.js:63 `purge.addEventListener('click', async () => {`

### wails-attachments.js

- wails-attachments.js:29 `x => () => { refs.splice(i, 1)`

### wails-chat.js

- wails-chat.js:16 `clear => ()=>{attachments=attachments.filter(x=>x!==f)`
- wails-chat.js:20 `el('chatSkillsRefresh') => async()=>{   try {const reply=await fetch('/migration/skills/installed`
- wails-chat.js:20 `el('chatSkillAttach') => async()=>{   if(!current\|\|paused\|\|!skillPicker.value){notify('请先打开对话并选`
- wails-chat.js:79 `el('newChat') => ()=>{notify('正在新建会话…')`
- wails-chat.js:82 `el('delete') => ()=>{`
- wails-chat.js:87 `stop => async()=>{`

### wails-cli.js

- wails-cli.js:103 `document.addEventListener('click', e => {`
- wails-cli.js:87 `submit => () => resolve(input.value.trim())`
- wails-cli.js:88 `cancel => () => resolve(null)`
- wails-cli.js:107 `button => async () => {`

### wails-guide.js

- wails-guide.js:304 `$('#loginProfileSave').addEventListener('click', onSaveProfile);`
- wails-guide.js:305 `$('#loginProfileSkip').addEventListener('click', () => {`
- wails-guide.js:414 `document.addEventListener('click', (event) => {`

### wails-magpie.html

- wails-magpie.html:62 `refresh => ()=>action(true)`

### wails-mini-qr.js

- wails-mini-qr.js:12 `load => async () => {`
- wails-mini-qr.js:121 `profileSave => async () => {`
- wails-mini-qr.js:140 `start => () => run('start')`
- wails-mini-qr.js:141 `cancel => () => run('cancel')`
- wails-mini-qr.js:142 `forget => () => run('forget')`

### wails-plugins-data.js

- wails-plugins-data.js:27 `pin.addEventListener('click', async () => {`
- wails-plugins-data.js:31 `use.addEventListener('click', async () => {`
- wails-plugins-data.js:51 `use.addEventListener('click', async () => {`
- wails-plugins-data.js:134 `li.addEventListener('click', ev => {`
- wails-plugins-data.js:140 `config.addEventListener('click', () => { form.hidden = !form.hidden; });`
- wails-plugins-data.js:145 `toggle.addEventListener('click', async () => {`
- wails-plugins-data.js:152 `auth.addEventListener('click', async () => {`
- wails-plugins-data.js:167 `detect.addEventListener('click', async () => {`
- wails-plugins-data.js:179 `probe.addEventListener('click', async () => {`
- wails-plugins-data.js:221 `if (reaSkillBtn) reaSkillBtn.addEventListener('click', async () => {`

### wails-plugins.js

- wails-plugins.js:12 `group.addEventListener('click', event => {`

### wails-provider-icon.js

- wails-provider-icon.js:18 `button => async()=>{`

### wails-provider.js

- wails-provider.js:36 `advancedButton => ()=>{advanced=!advanced`
- wails-provider.js:121 `deleteButton => async()=>{`
- wails-provider.js:132 `list => ()=>action('models')`
- wails-provider.js:133 `test => ()=>action('test')`

### wails-room-bridge.js

- wails-room-bridge.js:313 `document.addEventListener('click', async (event) => {`

### wails-room-pair.js

- wails-room-pair.js:22 `b => ()=>mutate({action,id:item.id})`
- wails-room-pair.js:41 `if(copy)copy => async()=>{try{await navigator.clipboard.writeText(url.value)`
- wails-room-pair.js:42 `add => ()=>{const name=label.value.trim()`

### wails-room-tasks.js

- wails-room-tasks.js:37 `btn => ()=>mutate('cancel',{task_id:t.ID,operation_id:id()})`
- wails-room-tasks.js:51 `send => async()=>{`

### wails-schedule.js

- wails-schedule.js:35 `toggle.addEventListener('click', async () => {`
- wails-schedule.js:41 `edit.addEventListener('click', () => {`
- wails-schedule.js:50 `del.addEventListener('click', async () => {`
- wails-schedule.js:60 `$('schedCancelEdit').addEventListener('click', () => {`

### wails-skills-install.js

- wails-skills-install.js:8 `document.getElementById('skillResults').addEventListener('click',async e=>{`
- wails-skills-install.js:26 `close.addEventListener('click',()=>dlg.close());`
- wails-skills-install.js:27 `submit.addEventListener('click',async ()=>{`

### wails-usage.js

- wails-usage.js:55 `$('redactRun').addEventListener('click', async () => {`
