# 五处修复同步服务器构建真机复验（2026-12-28 13:28–13:44 CST）

未发布、未推 GitHub。服务器 180.97.221.37，SSH 须 `-i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes`（默认会 Permission denied）。

## 同步与构建
- 本地全量打包（除 .git/accept-20261228，827 条目）scp 到 `D:\Tools\yanban-sync-five.tgz`；服务器旧代码备份 `D:\yanban-backup-20261228-1330-five`，robocopy /MIR 镜像到 `D:\yanban-1.3.27`（765 文件）。
- 五处关键文件 SHA256 服务器与本地一致：ui/update.js、ui/polish.css、ui/task6-bridge.js、wails_backup.go。
- 服务器 `go vet ./...` exit=0，`go build` exit=0，exe 44,802,048 字节 SHA256 699BD0D7…E6D（`D:\Tools\yanban-build\yanban.exe`，旧版留 yanban-prev-1227.exe）。日志 `D:\Tools\accept-20261228\five-build.log`。
- 真机：watcher（会话1 UIA 真点+截图）启动新版逐页点：首页/项目/知识库/产物/插件（专家·技能·连接器）/助理协作/设置（助理·通用·模型·检查更新·数据管理·关于）。CDP 9222 未开（app 未透传 WEBVIEW2 环境变量），走 UIA。截图 70–93 号在服务器 `D:\Tools\accept-20261228`，本地副本 accept-20261228/（77 号含连接令牌已删副本，只留服务器原图，勿外发）。

## 五处判定
1. **检查更新反馈：PASS**。设置左栏「关于」下独立「检查更新」入口在；点页面按钮立即「检查中…」+「正在检查更新…」，约 7 秒后回「已是最新版本（1.3.27）」行内+toast。真发请求已证（状态机走完）。
2. **插件 ZCode 布局/裁切/黑按钮：基本 PASS，1 个视觉 bug**。浅灰底白卡大圆角、分类行换行不裁切、添加/全部/置顶全浅色磨砂无黑按钮。**bug：选中 tab「专家」文字白底白字不可见**（74-plugins.png 左上胶囊空白），「专家团」切换左侧同样空白。技能/连接器 tab 切换真生效，连接器 5 卡全「未配置」诚实。
3. **助理允许连接闭环：PASS（回连未验）**。「允许连接/拒绝」常驻可见、等待回连时禁用+等待文案；点「连接」生成提示词正文 textarea 可见可复制、按钮变「重新生成提示词」、标题「助理列表」、状态文案闭环。真助理回连后亮起未验（无真助理）。残留：协作窗口卡仍有「当前生效：无（系统自动切换）」文案，与删当前生效定版冲突。
4. **协作空房间拦截：PASS**。无成员时发送按钮 disabled（UIA enabled=False）、明写「还没有助理成员，先连接助理再发消息」+「去连接助理」按钮真跳设置助理页、「全部停止」已隐藏（UIA 无此项）。
5. **数据导入选择器：FAIL（真 bug）**。「选择备份文件」真开原生文件对话框（*.zip 过滤），选 bad-backup.zip 后显示「已选择：bad-backup.zip」；但点「校验并导入」（UIA Invoke 与坐标点击各一次）都**重新弹出文件选择器**、无校验结果，疑 importFile 闭包在页面重初始化后被重置而文件名显示未同步。后端 validate_user_backup_bytes 真校验因此未验到。路径填法备选未测。

## 逐页附带
- 首页未登录通用头像、模型 DeepSeek V4.1 Flash、完全访问，无 undefined/黑按钮。
- 项目有验收项目卡；知识库 1 份文档可检索；产物空状态诚实、筛选齐；设置模型 Magpie 真连 2 模型（DeepSeek/Kimi WorkBuddy）；通用页多项「尚未接通 Go 后端，仅保存」如实标注。
- 验完已关 yanban 进程；watcher 任务仍 Running（13:35 重启，50 分钟期限）。

## 未验
真助理回连、真 zip 校验/恢复（被第 5 处 bug 挡）、差分下载升级、UAC/SmartScreen、主人机器视觉。
