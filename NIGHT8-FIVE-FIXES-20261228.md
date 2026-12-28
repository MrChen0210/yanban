# 验证五处拦路修复（2026-12-28）

工作区 `~/workspace/yanban-night-20261228`，未发布、未同步服务器。

1. **检查更新反馈位置**：设置左栏「关于」下新增独立「检查更新」入口（`ui/index.html` SM_GROUPS + smPageHtml）；点击立即在行内显示「正在检查更新…」+按钮「检查中…」禁用+toast，结果回「已是最新版本/发现新版本/检查更新失败：原因」行内+toast（`ui/update.js` act）。
2. **插件 ZCode 布局裁切黑按钮全站扫**：`ui/polish.css` 末尾统一覆盖——主按钮全站改浅色液态玻璃磨砂胶囊（半透明渐变+backdrop blur+高光边+深色字，含发送/停止/cp-btn/preset-check），`--btn-primary/--primary` 改浅色；插件页浅灰底 #F2F2F3、白卡圆角 24、无边框、工具栏白卡、sticky 头部改 static 不再裁切子项行、描述两行截断、分类行可换行。
3. **助理允许连接闭环**：设置助理页与引导页「允许连接/拒绝」常驻可见，等待回连时禁用并明写等待文案，回连后亮起；提示词正文 textarea 可见可复制；标题改「助理列表」；「重新连接」改「重新生成提示词」；轮询同时拉 pairing_status 刷新审批态；允许后刷新列表+toast+状态文案闭环。
4. **协作空房间拦截**：无成员时发送按钮禁用、输入区上方明写先连接+「去连接助理」按钮直达设置助理页、collabSend 兜底拦截并跳转；无成员/无进行中轮次时「全部停止」隐藏。
5. **数据导入选择器**：数据管理导入改「选择备份文件」文件选择器（.zip）+已选文件名，路径填法降为折叠备选；所选文件字节经新后端 action `validate_user_backup_bytes`/`restore_user_backup_bytes`（`wails_backup.go` 暂存临时 zip 后走同一校验/恢复管线，大小上限、临时文件用后删，权限门 validate 只读、restore 写类）真校验真恢复，桥 `data_import_preview_bytes/data_import_apply` 已接通。

## 复验
- JS：update.js/task6-bridge.js/wails-task-bridge.js/wails-room-bridge.js 与 index.html 内联脚本 `node --check` 全过。
- 静态断言 10 项全 PASS（入口、反馈文案、ZCode CSS、磨砂、无黑主色、允许按钮常驻、提示词可见、空房拦截、停止隐藏、选择器、bytes 后端）。
- 未验：本机无 Go 工具链，Go 编译/vet 与真机 GUI 真点、真更新请求、真助理回连、真 zip 导入恢复须同步服务器后验，不冒充已验。
