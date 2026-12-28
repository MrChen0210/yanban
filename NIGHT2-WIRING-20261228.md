# 夜里第二轮：假功能大项接线（子任务 A，2026-12-28 凌晨）

底版 v1.3.27（5d8d1be）+ 夜里第一轮未提交改动。未发布、未推 GitHub、未同步服务器、未动 Rust 删除。
注：工作区里 `crates/**` 的删除与 `wails_update_protocol*.go`、`wails_update_patch_make.go` 是并行子任务的改动，不属本轮。

## 逐项结果

### 1. 产物主页面整页死（只认 Tauri）→ 已接线
- `ui/artifacts.js`：artInvoke 改 Tauri 优先、否则 `window.__yanbanInvoke`。
- `ui/wails-provider-bridge.js`：新增全部 18 个 `artifact_*` 命令映射 + Go↔UI 形状互转（kind→type、favorite→star、deleted_at_ms→trashed、版本补 at/note/size_bytes）。存入知识库真走 knowledge import 后 mark-kb。
- `wails_artifacts.go`：kind 扩 UI 六类；新增 rename/duplicate/empty-trash/restore-version/mark-kb/root/root-set/reveal/export-format/share-get/share-enable/share-disable；create 空正文填空白模板；favorite 显式布尔；list all 含回收站；share_token 不回前端。
- 新 `wails_artifacts_ui.go`：产物位置配置落盘 artifacts-root.json（换位置复制已有导出、不覆盖）、导出写 Artifacts 目录重名加序号、reveal 真调 explorer /select（mac open -R、linux xdg-open）、分享走 CloudBase share_create/share_revoke（与 Rust 同协议，脱敏命中拦下、提取码 4 位、days 0/7/30）。
- 新 `wails_artifacts_export.go`：md/txt/py/html/csv/json 直写；docx/pdf/xlsx 复用 GenerateDocument；chart png 标准库柱状图；pptx 最小合法 OOXML（逐页 slide）。
- `wails_main.go`：装配 shareCreds（微信登录 session 的 access token + auth endpoint，过期/未登录如实报错）。
- 未做/未验：分享二维码 qr_data 为 null（Go 无 QR 编码器，链接可复制，二维码格如实不生成）；真 CloudBase 分享、真机 reveal、PowerPoint/WPS 打开 pptx、Windows 字体下 PDF 均未真验。本机 Linux 无中文字体时 PDF 导出如实报字体错误（测试覆盖此分支）。

### 2. 设置大面积不落盘 → 已接线
- 根因：Go settings 只有 6 字段 + preferences_set 未映射。
- `wails_store.go` 重写：settings 扩 task6 全部约 40 字段（布尔指针区分未设置/关闭、枚举与长度校验、旧六字段存档自动补默认）；PUT 改部分合并（旧前端只传 appearance/font_scale 不冲掉其余）；GET/PUT 返回全量 + permission_mode 别名。
- `ui/wails-projects.js`：preferences_set 真 PUT；economy_apply 真选已接通低价模型写默认模型偏好（无可用模型报错不假切）；knowledge_status 附 auto_ingest:false 如实标注；knowledge_set_auto_ingest 直接报错「尚未接通、开关未生效」（缺对话抽取入库引擎，未做）。
- `ui/task6-bridge.js`：loadPreferences 整包 apply，删 Wails 只认两字段的旧分支。

### 3. 数据管理多按钮无 Go 后端 → 已接线
- 新 `wails_redact_words.go`：自定义脱敏词落盘 redaction-words.json 并真进 Redact 管线（长词优先、Restore 可还原、自检残留拦下）；脱敏记录 redaction-log.json 只记类型/数量/时间不记原文，上限 200。
- `wails_redact.go`：/migration/redact 新增 words_get/words_set/log_list。
- `wails_backup.go` + `wails_ecosystem.go` + `wails_permission.go`：新增 clear_user_data（须 confirm，清 conversations/projects/shared-memory 并计数、写 data-clear-log.json、设置保留；只进 UI 分发不进模型工具通道）。
- `ui/wails-projects.js`：data_export/data_export_dialog→export_user_data 真导出、data_clear、redaction_* 三命令、memory_conflict_resolve→memory update 真写回。
- 差异：导出无系统保存对话框，落默认备份目录并 toast 真路径（原 dialog 成功路径同为 toast 路径）。

### 4. 加号菜单专家/技能写死 8+8 → 已接线
- `ui/index.html`：PLUS_GROUPS 专家/技能 subs 清空写死名单；子菜单改动态渲染，专家读 `__YANBAN_EXPERTS__`（置顶优先）、技能读 `__YANBAN_SKILLS__` 已启用项；未加载显示「正在读取…」、为空显示空状态，不回退假名单；打开加号菜单时刷新。
- `ui/experts-repo.js`、`ui/skills-repo.js`：目录加载完成回调 `__refreshPlusMenus()`。
- 连接器子菜单仍为原有清单（不在本项范围，未动）。

### 5. 项目编排页不可达 → 已接线
- 根因：task6 接管项目卡点击挡住 index 原 handler，Wails 下菜单还隐藏入口。
- `ui/task6-bridge.js`：项目菜单新增「项目编排」，真打开 orchestration.js 的 __orchOpen（角色 bots 本地保存并已在界面标注，派活走 delegate_task 真后端）。
- `ui/index.html`：设置编排页去掉 disabled/「即将推出」，改真 goal 输入 → __yanbanDelegateReal 三角色派活 → 显示 run 状态/汇总；运行记录读 list_delegation_runs 真账本。
- 未做：独立 worktree/diff 仍未接通（orchestration.js 已如实标注）；编排角色 bots 仍本地保存非后端落盘。

### 6. 死 bridge 一批 → 逐个判定（未删文件，Tauri 版仍用）
- task6 设置/数据/项目：Wails 双通道，本轮补齐后端后真通。
- task7 浏览器/设备、task11 专家/技能/连接器、task12 账号/同步、task15 帮助/关于、task23 定时/项目分工：Wails 下已有替代实现（index fallback / experts-repo / skills-repo / connectors.js / wails-guide / help.html 等）；task15 诊断包仍未迁移（界面已如实标注）。
- task8 编排：本轮设置页真接 delegate 替代。
- task20 附件：此前真死（只加 chip 不发送）。新 `ui/wails-attachments.js` 真读 txt/md/csv/json/log、docx 走 /migration/chat-docx，限额与后端一致（4 个/单 6000B/总 16000B），失败 chip 可见可移除，粘贴文件真添加；`ui/chat-bridge.js` 发送拼入 __t20Attachments()；`ui/index.html` 引入脚本。图片附件后端通道不支持，粘贴时如实提示未添加。
- task16（B01–B11/B33/B34）、task17（记忆整理/首页推荐/续写建议/本地预测模型）、task18（智能体页/上下文环/语音对话）、task21（可靠性状态/记忆召回可见/token 明细）：Wails 下仍无替代、仍死，本轮未迁（工作量大，留后续逐个迁或确认下线）。

### 7. 助理 Bot 无删除 action → 已接线
- `wails_project_bots.go`：新增 bot_delete（不存在 404、running/active 409 拒绝、真删落盘、模型目录不可用时也能删、汇总用量按剩余 bots 重算）。
- `ui/assistant-hub.js`：bot 卡新增「删除 Bot」按钮（busy 禁用、confirm 后真调用、成功刷新、失败显示后端错误）。

## 验证（真实结果）
- `GOOS=windows CGO_ENABLED=0 go vet .` exit 0；`GOOS=windows go test -c` 测试二进制编译通过。
- 新增 `wails_night2_wiring_test.go` 5 个测试：设置全字段落盘+部分合并+旧存档补默认+非法枚举拒绝；自定义脱敏词真替换/还原/落盘/记录不含原文；产物新建模板/版本恢复/重命名/收藏/复制/清空回收站/多格式导出落盘（pptx 校验 slide1/2、png/xlsx 文件头、pdf 无字体如实报错分支）/产物位置设置；分享中继假 relay 全流程（create 落盘、token 不回前端、revoke、未登录拒绝）；bot_delete + clear_user_data 计数/日志/设置保留/未确认拒绝。
  - 本机 Linux 缺 gtk4/webkit 无法直接 go test 全包；把包复制到 /tmp 剔除 Wails GUI 三文件（main/tray/icon）与无关测试后真跑：5/5 PASS。相关旧测试（Artifacts/Redact/Settings/ProjectBot 等）同法回归 PASS。
- JS：改动文件逐个 `node --check` 通过；`node ui/wails-provider-bridge.test.mjs` 通过（新增产物 list/create/share 映射断言）。
- 未真验：真机 GUI 逐页真点、真模型派活、真微信登录、真 CloudBase 分享、真文件管理器 reveal、Windows PDF/PPTX 打开、附件真发送到模型。均未验，不冒充。

## 本轮改动文件
Go：wails_store.go（重写）、wails_redact.go、新 wails_redact_words.go、wails_artifacts.go、新 wails_artifacts_ui.go、新 wails_artifacts_export.go、wails_project_bots.go、wails_backup.go、wails_ecosystem.go、wails_permission.go、wails_main.go、新 wails_night2_wiring_test.go。
JS：ui/artifacts.js、ui/wails-provider-bridge.js、ui/wails-provider-bridge.test.mjs、ui/wails-projects.js、ui/task6-bridge.js、ui/index.html、ui/experts-repo.js、ui/skills-repo.js、ui/assistant-hub.js、新 ui/wails-attachments.js、ui/chat-bridge.js。
