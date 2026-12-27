# 研伴电脑版后端 第三批验收记录（BACKEND-ACCEPTANCE-BATCH3）

日期：2026-12-27（Asia/Shanghai）
源码树：`D:\yanban\verify1321\source`
基线：`BACKEND-ACCEPTANCE-1.3.23.md`、`BACKEND-ACCEPTANCE-BATCH2.md`（未回退前两批成果）
边界：只改后端 Go / HTTP 路由 / 持久化 / 测试 / 验收文档；**未改任何前端 HTML/CSS/JS，未打包、未发布、未推 GitHub、未改版本号**。前端的 10 项任务不作为本批范围。

---

## 1. 本批改动文件清单

### 1.1 生产代码（本批修改 / 新增）

| 文件 | 类型 | 改动摘要 |
|---|---|---|
| `wails_cli_install.go` | 修改 | Antigravity 并行校验安装器：manifest → 分块 Range 下载（16 路、2MB 分块、失败重试 8 次、**每块 60s 请求超时**、单流回退）→ SHA-512 校验 → 写入 `%LOCALAPPDATA%\agy\bin\agy.exe` → 隐藏窗口执行 `agy install`（90s 超时） |
| `wails_cli_probe.go` | 修改（本批前段） | `cliInstall` 的 Antigravity 分支走 `cliInstallAntigravity(ctx)`；既有 `cliLookPath` 可识别 `%LOCALAPPDATA%\agy\bin`，隔离授权目录、隐藏子进程、登录 URL 解析与 key 回填逻辑保持 |
| `wails_mini_session.go` | 修改 | `miniSavedSession` 增加 `User *miniAuthUser`（publicUser 摘要）；仍不持久化 `refresh_token` |
| `wails_mini_qr.go` | 修改 | 新增 `miniCloudError` / `callJSON`；新增 `emailCodeRequest`、`emailCodeVerify`、`bindPassword`、`loginPassword`、`probeAccountExists`、`sessionProfile` |
| `wails_mini_qr_desktop.go` | 修改 | 微信视图新增 `email_masked` / `password_set` / `needs_email_binding`；`POST /migration/wechat/qr` 接入 `email_code_request`、`email_bind`、`password_login`（别名 `login_password/email_login/login`）；`/migration/auth/session` 等 GET 别名同步返回新字段；旧会话尽力调用 CloudBase `session` 刷新用户摘要 |
| `wails_wechat_email.go` | 新增 | 微信登录后绑邮箱 + 邮箱密码登录实现：邮箱/密码强度/6 位码校验、60 秒重发冷却、15 分钟 5 次/24 小时 20 次限流（仅哈希计数落盘 `wechat-email-guard.json`）、本地 5 分钟 pending 码过期、占用预检查、错误码映射为中文人话与非 2xx、会话保持不重登、已绑不重绑 |
| `wails_connectors.go` | 修改 | 连接器目录新增可选字段（GitHub `client_secret/redirect_uri`；腾讯文档 `token_url/client_secret/access_token`）；视图新增 `tools`；`authorized/authorization_status` 改为按真实凭据判断；配置/删除/授权改走 DPAPI 凭据存储并记录 OAuth state；新增 `oauth_device_start/oauth_device_poll/oauth_callback/call_tool` 入口（网络动作在锁外执行） |
| `wails_connector_store.go` | 新增 | `connector-credentials.dpapi`（DPAPI 加密）读写；旧版“只存掩码无真密钥”的状态自动清除（不再假报已设置）；`readAll` 一致性；`executeTool` 统一 pending/真实执行/失败；`storeOAuthSecret`；OAuth state 记录/消费（10 分钟过期） |
| `wails_connector_tools.go` | 新增 | 真实调用通道：GitHub API（get_user/list_repos/get_repo/list_issues，真实 HTTPS，Token 脱敏）、QQ 邮箱 SMTP 发信 + IMAP 登录检查（TLS 真实协议）、CloudBase TC3-HMAC-SHA256 签名 `DescribeEnvironments`、GitHub Device Flow、GitHub/腾讯文档 OAuth 回调换令牌（缺配置 409 人话报错）、直接 `call_tool` |
| `wails_experts.go` | 修改 | `expertState` 持久化 `custom_experts` / `custom_teams`；`expertView` 增加 `builtin/custom`；`expertTeam` 增加 `builtin/custom`；目录查询、pin/touch/run 使用内置+自定义解析，重启保持 |
| `wails_ecosystem.go` | 修改 | 生态 action 目录与分发补齐新 action；自定义专家/专家团接入 `query_experts`/`expert_detail`/`select_expert`/`summon_expert`/`validateSelection`/`prepareExecutionScoped`；`connect_connector` 有凭据时启用并返回 `authorized/connected`；`call_connector_tool` 不再恒 pending，改走真实 `executeTool`（策略停用仍先拦截）；`list_actions` 增加 implemented 与 not_available 条目 |
| `wails_ecosystem_custom.go` | 新增 | 未迁移 action 实现：自定义专家导入/保存/删除/导出/本地扫描预览、专家团保存/删除；技能本地路径/上传/文件夹/压缩包/Git 导入 action；文档生成/读取/编辑 action；不可用 action 与原因清单 |
| `wails_skill_store.go` | 修改 | `installedSkill`/`installedSkillInfo` 增加来源类型/来源位置/文件清单/脚本清单/`scripts_enabled`；receipt 大小上限提升到 64KB；加载/列表/卸载兼容新字段 |
| `wails_skill_import.go` | 新增 | SKILL.md 校验（frontmatter name 合法、正文非空）、zip/本地文件夹/上传文件读取、路径穿越/符号链接/大小/文件数限制、脚本扩展名识别并隔离（保存但不执行，`scripts_enabled=false`）、来源标注、隐藏窗口 `git clone --depth 1`（60s 超时）+ 真实 commit revision |
| `wails_documents.go` | 新增 | 标准库 OOXML 生成/读取：Word `.docx`、Excel `.xlsx`；基础 PDF 生成/读取（读取复用 `pdfExtractText`，生成编辑仅 ASCII 并明确报错）；纯文本查找替换编辑后重新生成同格式文件；真实字节、sha256、解析回显 |
| `wails_provider.go` | 修改 | 自定义模型配置支持 `reasoning_effort` / `thinking_level`（合法值 `auto/none/minimal/low/medium/high`）；支持 `base_url`/`model_name`/`api_key` 别名字段；Base URL/模型名/密钥/思考等级中文人话校验；DPAPI 保存并在实际请求中携带思考等级 |
| `wails_model.go` | 修改 | `compatibleModel` 增加 `reasoningEffort` 并在非流式请求 JSON 中发送 |
| `wails_model_stream.go` | 修改 | 流式请求 JSON 同样发送 `reasoning_effort` |
| `wails_presets.go` | 修改 | 增加测试用 `endpointBase` 注入点，使完整链路可用本地 TLS mock 上游验证；生产默认仍走各厂商真实官方端点 |

### 1.2 测试与证据（本批新增 / 修改）

- 新增：`wails_cli_install_test.go`、`wails_wechat_email_test.go`、`wails_connector_runtime_test.go`、`wails_ecosystem_custom_test.go`、`wails_provider_chain_test.go`
- 修改：`wails_real_install_test.go`、`wails_connectors_test.go`、`wails_ecosystem_test.go`、`wails_real_e2e_test.go`
- 证据副本：`D:\yanban\verify1321\shots\batch3-*`（含 `batch3-evidence-extra.txt`、最终 build/vet/test/E2E 日志、Antigravity 安装/验证日志、各专项测试日志）
- 本文件：`BACKEND-ACCEPTANCE-BATCH3.md`

---

## 2. 任务 1：未迁移 action 补齐清单与契约

实现入口：`POST /migration/ecosystem`，JSON 平铺参数 `{ "action": "...", ... }`（room controller 的 `action` 工具走 `{action, params}`，最终同样落到 `ecosystemService.action`）。`list_actions` 会合并返回以下 action 元数据。

### 2.1 逐 action 清单

| action | 状态 | 参数 | 说明 / 执行路径 |
|---|---|---|---|
| `expert_sample` | 已真实现 | 无 | 返回示例专家 Markdown（可再 `import_expert`） |
| `scan_local_experts` | 已真实现 | `root` | 真实扫描本地目录（深度 2、最多 200 个），逐个校验 Markdown frontmatter，返回 `valid/id/name/department/description/error` |
| `preview_local_expert` | 已真实现 | `directory?` 或 `path?`、`persona?` | 读取本地 Markdown 专家包并校验，可覆盖 persona 预览；返回 sha256 |
| `import_local_expert` | 已真实现 | `directory?` 或 `path?`、`persona?` | 真实读取并写入 `experts-state.json` 的 `custom_experts`，重启保持 |
| `import_expert` | 已真实现 | `filename?`、`bytes`(base64) 或 `content`/`text` | 解析专家 Markdown、拒绝内置 id 冲突、自定义 id 冲突自动加后缀，落盘 |
| `import_expert_path` | 已真实现 | `path` | 从本地 `.md` 文件真实导入并落盘（普通文件、≤64KB、不允许符号链接） |
| `save_expert` | 已真实现 | `expert:{id?,name,department?,description?,avatar_text?,avatar_color?,deliverables?,persona}` 或平铺同名字段 | 字段校验；id 缺失自动生成 `custom-*`；禁止覆盖内置专家；落盘并可被目录/选择/召唤使用 |
| `delete_expert` | 已真实现 | `expert_id` 或 `id` | 内置专家拒绝删除；自定义专家真删除并清理置顶/最近使用；若正被选中则选择回退 `general` |
| `export_expert` | 已真实现 | `expert_id` 或 `id` | 返回 Markdown 内容；内置专家导出为 `custom-<id>` 副本，自定义原样导出 |
| `export_expert_file` | 已真实现 | `expert_id`/`id`、`path` | 真实写文件，`O_EXCL` 不覆盖已有文件 |
| `save_expert_team` | 已真实现 | `team:{id?,name,description?,avatar_text?,avatar_color?,members:[{expert_id,role}],deliverables?}` 或平铺字段 | 校验成员必须存在（内置或自定义）、不能重复、成员 1–16 人；禁止覆盖内置团 id；落盘 |
| `delete_expert_team` | 已真实现 | `team_id` 或 `id` | 内置团拒绝删除；自定义团真删除 |
| `query_experts` / `expert_detail` / `select_expert` / `summon_expert` | 已真实现（扩展） | 原参数不变 | 均能解析自定义专家/专家团；`expertView` 增加 `builtin/custom`，`expertTeam` 增加 `builtin/custom`；所选自定义专家人设会进入真实模型 system 上下文 |
| `install_skill_path` | 已真实现 | `path` | 本地技能文件夹 / `.zip` / `SKILL.md` 文件；真实读取，校验并安装 |
| `install_skill_file` | 已真实现 | `filename`、`bytes`(base64) 或 `content` | 上传 `.zip` 或 `.md`；真实解析、校验并安装 |
| `install_skill_folder` | 已真实现 | `directory` 或 `files:[{path,bytes?,content?}]` | 本地文件夹或前端上传文件列表；真实解析、校验并安装 |
| `install_skill_git` | 已真实现 | `url`、`subdirectory?` | 隐藏窗口真实执行 `git clone --depth 1 --no-tags --single-branch`（60s 超时，禁止交互提示），读取真实 commit revision，校验后安装 |
| `read_document` | 已真实现 | `name`+`base64`，或 `path` | 读取 `.docx/.xlsx/.pdf/.txt/.md`；PDF 走真实文本层提取 |
| `generate_document` | 已真实现 | `format:"docx"|"xlsx"|"pdf"`、`name?`、`draft:{title?,content?,paragraphs?,sections?,sheets?}`（也支持平铺 `title/content/text/paragraphs/sections/sheets`） | 生成真实 OOXML/PDF 字节，返回 base64、sha256、解析后的 `document` |
| `edit_document` | 已真实现 | `name`+`base64` 或 `path`、`from`、`to` | 按纯文本查找替换后重新生成同格式文件；找不到 `from` 报错；不保留复杂样式/公式 |
| `generate/read/edit` 的 PDF 限制 | 已真实现 + 明确限制 | — | PDF 仅支持 ASCII/Latin 文本（标准库无中文字体嵌入），中文 PDF 生成/编辑返回明确人话错误；中文请用 DOCX/XLSX；读取 PDF 支持文本层（扫描件/加密件如实报错） |
| `save_connector` / `call_connector_tool` / `connect_connector` 等连接器 action | 已真实现（真实调用见第 4 节） | 见第 4 节 | 不再恒返回 pending：有真实凭据真调用；无凭据/未授权返回 `pending_authorization` 与下一步 |
| `probe_filesystem` | **仍未开放** | — | `list_actions` 标 `availability:"not_available"`，调用报错：远程助理探测本机任意路径需单独安全边界确认 |
| `update_status` / `update_check` / `update_download` / `update_install` | **仍未开放** | — | 更新/安装属高危操作，不开放给远程助理；桌面端更新接口保留在 `/migration/update` |
| `update_all_skills` / `skill_market_install` | **仍未开放** | — | 批量 Git 更新/技能市场下载器未开放，`list_actions` 标 not_available 并说明 |
| `download_expert` / `delete_expert_cache` | **仍未开放** | — | 无远程专家下载源/缓存机制；自定义专家通过 import/save 导入 |
| `start_expert_team` | **仍未开放** | — | 多专家并行编排未实现；专家团可保存/查询/召唤并走单窗口真实任务 |
| 桌面会话/任务管理类（`session_state`、`new_task`、`select_task`、`current_task`、`session_snapshot`、`rename_task`、`pin_task`、`archive_task`、`delete_task`、`rollback_task` 等） | **仍未开放** | — | 属桌面会话/任务系统（`/migration/chat`），不是 room controller action 范围，调用返回 unsupported action |
| 旧清单中 `save_connector_secret`、`request_connector_call`、`approve_connector_call`、`github_oauth_start`、`github_oauth_poll` | 已被新契约替代 | — | 凭据统一走 `save_connector`（DPAPI 落盘）；OAuth 走 `/migration/connectors` 的 `oauth_device_start`/`oauth_device_poll`/`oauth_callback`；工具调用走 `call_connector_tool` |

### 2.2 自定义专家/专家团 / 技能 / 文档接口契约

#### 自定义专家与专家团（`/migration/ecosystem`）

成功响应均为 HTTP 200 JSON；失败由生态中间件返回 HTTP 400 文本错误（中文人话），未知 action 返回 400 `unknown ecosystem action`。

示例 `save_expert` 请求：
```json
{"action":"save_expert","expert":{"id":"custom-my-expert","name":"我的专家","department":"测试","description":"说明","avatar_text":"我","avatar_color":"#2563eb","deliverables":["结论"],"persona":"你是……"}}
```
成功：`{"ok":true,"expert":{...expertView..., "builtin":false,"custom":true},"message":"自定义专家已保存并落盘"}`
- `expertView` 字段：`id,name,department,description,avatar_text,avatar_color,deliverables,persona,pinned,last_used_at_ms,use_count,builtin,custom`
- 错误（HTTP 400）：`专家名称 name 不能为空`、`专家人设 Persona（系统提示）不能为空`、`专家 id 与内置专家冲突，不能覆盖内置专家：<id>`、`专家 id 不合法…`、`内置专家不能删除`、`自定义专家数量已达上限 200` 等。

示例 `save_expert_team`：
```json
{"action":"save_expert_team","team":{"name":"我的专家团","members":[{"expert_id":"data-analysis","role":"数据"},{"expert_id":"custom-my-expert","role":"复核"}]}}
```
成功：`{"ok":true,"team":{...expertTeam...,"builtin":false,"custom":true},"message":"自定义专家团已保存并落盘"}`；错误：成员不存在/重复、内置团 id 冲突、成员为空/超过 16、名称缺失等。

`export_expert` 成功：`{"ok":true,"filename":"<id>.md","content":"---\n...","expert_id":"..."}`；`export_expert_file` 成功：`{"ok":true,"path":"...","bytes":123,"expert_id":"..."}`（文件已存在会报错）。

`scan_local_experts` 成功：`{"root":"...","entries":[{"path":"...","valid":true,"id":"...","name":"...","department":"...","description":"..."}],"count":1,"truncated":false}`（无效条目带 `valid:false,error:"..."`）。

#### 技能导入（`/migration/ecosystem`）

请求示例：
```json
{"action":"install_skill_folder","files":[{"path":"SKILL.md","content":"---\nname: my-skill\ndescription: ...\n---\n说明"},{"path":"scripts/run.py","content":"..."}]}
```
```json
{"action":"install_skill_path","path":"D:\\skills\\my-folder"}
{"action":"install_skill_file","filename":"my-skill.zip","bytes":"<base64>"}
{"action":"install_skill_git","url":"https://github.com/user/repo.git","subdirectory":"skills/my-skill"}
```
成功统一返回 InstallReport：
```json
{
  "ok": true, "installed": 1, "rejected": 0,
  "skill_id": "my-skill",
  "skill": {
    "id": "my-skill", "name": "my-skill", "description": "...",
    "source": "local/folder", "owner": "local", "repo": "folder",
    "revision": "<40位hex>", "key": "<sha256>",
    "source_kind": "folder|zip|file|git", "source_location": "D:\\skills\\my-folder|my-skill.zip|<git url>::sub",
    "files": ["SKILL.md","scripts/run.py"], "scripts": ["scripts/run.py"],
    "scripts_enabled": false
  },
  "files": 2, "scripts": ["scripts/run.py"], "scripts_quarantined": 1,
  "scripts_enabled": false, "source_kind": "folder", "source_location": "...",
  "message": "安装成功；脚本已隔离且默认不启用（未执行任何脚本）"
}
```
约束与错误（HTTP 400 中文错误）：缺少/非法 `SKILL.md` frontmatter（name 必须字母数字开头、允许 `. _ -`、最长 80，正文非空）、路径穿越/绝对路径/大小写冲突/重复路径/符号链接、单文件 >1MB、总包 >8MB、文件数 >200、Git URL 非法或 clone 失败、同名来源已安装（需先卸载）。技能只有在被选择/启用后其 `SKILL.md` 文本注入模型上下文，脚本文件仅保存在安装目录 `files/` 下，**从不执行**。`skill_library` 的 `installed` 条目与 `uninstall_skill` 同步包含/处理这些字段。

#### 文档（`/migration/ecosystem`）

`read_document` 请求：`{"name":"report.docx","base64":"..."}` 或 `{"path":"D:\\docs\\report.docx"}`。成功：
```json
{"ok":true,"document":{"name":"report.docx","format":"docx","text":"...","pages":["..."],"sheets":[{"name":"Sheet1","rows":[["a"]]}],"size":1234,"warnings":["..."]}}
```
- `pages` 仅 PDF（文本层按页）；`sheets` 仅 XLSX；`warnings` 可选（PDF 解析提示/文本截断）。

`generate_document` 示例：
```json
{"action":"generate_document","format":"docx","name":"实验报告","draft":{"title":"标题","sections":[{"heading":"方法","content":"内容"}],"paragraphs":["段落"]}}
{"action":"generate_document","format":"xlsx","draft":{"sheets":[{"name":"数据","rows":[["点位","浓度"],["S1","1.2"]]}]}}
{"action":"generate_document","format":"pdf","draft":{"title":"Report","content":"ASCII text only"}}
```
成功：
```json
{"ok":true,"artifact":{"name":"实验报告.docx","format":"docx","base64":"...","sha256":"64位hex","size":1234,"document":{...}},
 "name":"实验报告.docx","format":"docx","base64":"...","sha256":"...","document":{...}}
```
错误：格式不支持、草稿为空、xlsx 超出 20 表/5000 行/100 列/50000 单元格、PDF 含非 ASCII 文本等（HTTP 400 中文）。
`edit_document` 请求：`{"action":"edit_document","name":"report.docx","base64":"...","from":"旧文字","to":"新文字"}`（也可 `path`）；成功结构同 generate 的 `artifact`；错误：`from 不能为空`、未找到连续文字、PDF 非 ASCII 等。编辑语义为“去样式纯文本查找替换后重新生成同格式文件”。

---

## 3. 任务 2：Antigravity 真机安装重试与验证

### 3.1 网络与安装结果
- Clash Verge 进程运行中，TUN 虚拟网卡 `Meta`（ifIndex 11）Up，默认路由 `0.0.0.0/0 via 198.18.0.2 metric 0 ifIndex 11 Meta`，系统代理 `ProxyEnable=0`；官方下载域名 HEAD 200，`Content-Length=335365632`。
- 初始发现官方/原安装器使用单连接下载在 TUN 下很慢且可能卡住：已把 `wails_cli_install.go` 的分块下载每块请求加上 60 秒超时（8 次重试），避免单块挂住拖满总超时；分块 16 路、2MB、Range，SHA-512 校验，先写临时 `.part` 再 rename，`agy install` 隐藏窗口 90 秒超时。
- 经产品同一 `cliInstall` 路径（`YANBAN_REAL_INSTALL=1 go test -run TestRealAntigravityInstall`）真机安装**成功**：
  - 实际下载+校验+安装耗时 **4m41s**，输出：`Antigravity CLI 1.6.4 已下载并校验（335365632 字节，SHA-512 通过），安装到 C:\Users\Administrator\AppData\Local\agy\bin\agy.exe`，`agy install 环境设置完成`（提示当前终端 PATH 未包含 agy\bin，但用户 PATH 已包含）。
  - 复验二进制：`agy.exe --version` => `1.6.4`；大小 `335365632`；SHA-512 = `23a63ac81eac53b55b62f41638b684a38c80a961a875999e71a14279e6e338582264a270c1fa09871006522839c3af8dd1e22a980f14e6e6728c90fced14bb2c`，与官方 manifest 完全一致。
  - 清理状态：`%LOCALAPPDATA%\antigravity\staging` 不存在；`%LOCALAPPDATA%\agy\bin` 无 `.part` 残留；无残留 `agy` 进程；用户 PATH 含 `agy\bin`；测试下载临时脚本已删除。
- 第一次真机安装测试失败原因不是安装失败，而是测试 helper 用了 `exec.LookPath` 而不是产品 `cliLookPath`，导致没在 `%LOCALAPPDATA%\agy\bin` 找到刚装的 `agy.exe`；把测试 helper 改为 `newCLIManager(authRoot, nil)`（产品默认 `cliLookPath`）后复验通过。
- 真机复验（`TestRealAntigravityInstall`，使用已安装二进制，12.64s PASS）：
  - 探测：`detected=true installed=true version="1.6.4" login="not_logged_in" models=[] has_key=false usable=false`（没装不显示不启用；未登录不假报可用，不显示假模型）。
  - 登录：走隔离授权目录 `agy login --no-browser`，真实生成了 Google OAuth 授权 URL（`https://accounts.google.com/o/oauth2/auth?...redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback...`）；随后取消登录。
  - **未做真人 OAuth**：取消后 `HasKey=false/KeyBackfilled=false`（未写假 key）；key 回填逻辑由既有 fixture 测试 `TestCLIProbeLoginKeyBackfillAndChatWithFixtures` 覆盖，真实 OAuth 后回填未验（如实标未验）。
  - CLI 全程隐藏窗口（`runHiddenOutput`/`runInstallCommand`），隔离授权目录不挤本地登录；无黑窗验证沿用既有实现与测试。

---

## 4. 任务 3：微信登录后绑邮箱后端

### 4.1 实现与契约

视图（GET `/migration/wechat/qr`、`/migration/mini/status`、`/migration/wechat/status`、`/migration/mobile/sync-status`、`/migration/auth/session`）新增并保留：
- `email_masked` (string，未绑为空)
- `password_set` (bool)
- `needs_email_binding` (bool；已微信登录且未满足“邮箱已验证+有掩码+已设密码”时为 true；未登录/未绑非登录态为 false)
- 其他既有字段（`state, connected, wechat_logged_in, qr_required, required_apis, endpoints, message`）保持。

POST `/migration/wechat/qr`（JSON，字段大小写兼容 `Action`）：
1. `{"Action":"email_code_request","email":"user@example.com"}`
   - 前置：必须已微信登录且 access token 未过期；已绑邮箱返回 409 `already_bound`。
   - 校验邮箱格式并小写化；本地 60 秒冷却、15 分钟 5 次、24 小时 20 次限流（限流状态只存哈希，文件 `wechat-email-guard.json`，不存明文邮箱/token）。
   - 调用 CloudBase `email_code_request`（真实 6 位码、5 分钟有效、真实发信通道）；**未接通/发信失败返回非 2xx，不假发送**。
   - 成功 200：在视图基础上追加 `email_code_sent:true`、`expires_in_seconds:300`、`resend_after_seconds:60`、`email_masked`、`message`。
2. `{"Action":"email_bind","email":"user@example.com","code":"123456","password":"StrongPass1"}`
   - 校验：6 位数字码；密码至少 8 位且同时包含字母和数字（拒绝控制字符，≤128）；本地 pending 码必须匹配且未超过 5 分钟；先通过 CloudBase `login_password`（随机错密码探测）检查邮箱占用，占用直接 409 `email_taken`，不静默合并；再调 `email_code_verify` 校验验证码（云端校验失败/过期/锁定如实映射）；再调 `account_bind_password` 哈希设置密码（云端 Argon2）。
   - 成功 200：完整视图 `state:"confirmed", connected:true, wechat_logged_in:true, qr_required:false, needs_email_binding:false, password_set:true, email_masked:"t***@example.com"`，会话 access token 保持不变（不重登），用户摘要 DPAPI 持久化；`message:"邮箱绑定成功，已可使用邮箱和密码登录"`。
3. `{"Action":"password_login","email":"user@example.com","password":"StrongPass1"}`（别名 `login_password`/`email_login`/`login`）
   - 无需微信登录；调用 CloudBase `login_password`，成功 200 返回完整 confirmed 视图（`wechat_logged_in:true, connected:true, needs_email_binding:false, password_set:true, email_masked`）并 DPAPI 保存会话；错误密码/不存在邮箱均 401 `invalid_credentials` 人话。
   - 不落盘 refresh token、不落盘明文密码。
4. 已绑邮箱再次微信登录：poll/session 返回的 `user` 摘要随会话持久化，视图直接 `needs_email_binding:false`，不重复绑；再调 `email_code_request`/`email_bind` 返回 409 `already_bound`。旧版无 user 摘要的已保存会话会尽力调用 CloudBase `session` 刷新。

错误响应 JSON：`{"ok":false,"code":"...","error":"中文人话","retry_after_seconds":60?}`，HTTP 状态码：
- 400：`invalid_email`、`weak_password`、`code_invalid`、`code_expired`、`code_not_requested`、`invalid_password`
- 401：`wechat_login_required`、`session_expired`、`invalid_credentials`
- 409：`already_bound`、`email_taken`、`password_already_set`
- 429：`resend_too_soon`、`rate_limited`、`code_locked`
- 500：`session_save_failed`
- 502：`network_error`、`login_service_error`
- 503：`email_service_unconfigured`、`email_send_failed`、`login_service_unconfigured`、`email_binding_unavailable`

### 4.2 验证结果
- 单测/集成（mock TLS CloudBase，`go test -run 'TestWechat|TestMini' -v`）全部 PASS：
  - 未绑视图 → 发码（规范化邮箱、guard 不落明文邮箱）→ 60s 重发 429 → 邮箱不匹配 400 → 弱密码（`abc123`/`abcdefgh`/`12345678`/`short1A`）400 → 错码 400 → 超 5 分钟过期 400 且不改账号 → 占用邮箱 409 且不合并 → 发码+绑定成功（视图 `needs_email_binding:false, password_set:true, email_masked:"t***@example.com"`，会话 token 不变，DPAPI 落盘不含明文密码/refresh token）→ 同会话/重启后/重新微信登录再绑均 409 already_bound → 邮箱+密码登录成功→错密码/不存在邮箱 401→重启视图保持。
  - 邮件通道未配置返回 503 `email_service_unconfigured` 且不记冷却；开启后立即可发；连续 5 次后窗口限流 429 `rate_limited` 且给 `retry_after_seconds`；未登录发码 401；非法邮箱 400。
- 生产 CloudBase 端点只读探测（无 token）：`email_code_request`、`email_code_verify`、`account_bind_password` 均返回 `INVALID_TOKEN`；`login_password` 对不存在账号返回 `ACCOUNT_NOT_FOUND`，确认 action 已部署（证据 `batch3-evidence-extra.txt`）。
- **未验（如实标注）**：真实微信扫码登录拿到 token 后向生产 CloudBase 真发验证码邮件、真绑定/真密码登录未执行（无真人微信授权；无法确认邮件 worker/通道是否已配置）；真实邮件若未配置会按契约返回 503 不会假发送。CloudBase 生产 `account_bind_password` 只检查 `account` 字段唯一性，本后端在验证码校验前用 `login_password` 预探测占用；极端历史遗留“只设了 email、account 不是该 email”的账号仍可能未被预探测到，需真实环境进一步核验（不静默合并）。

---

## 5. 任务 4：连接器真实调用通道与凭据存储

### 5.1 凭据存储
- 密钥字段（GitHub token/client_secret、QQ 邮箱 auth_code、CloudBase secret_key、腾讯文档 client_secret/access_token）在**独立文件 `connector-credentials.dpapi` 用 Windows DPAPI 加密落盘**，状态文件 `connectors-state.json` 只保存 `{set, mask}` 供展示；响应/日志不回传明文。
- 旧版只有掩码、没有真实 DPAPI 密钥的状态在读取时被清除（不再假报已设置）。删除连接器同时清除其 DPAPI 凭据。配置校验失败/凭据写入失败回滚，不会出现“状态说已设置但调用无密钥”。

### 5.2 真实调用与 OAuth
- 新增 `/migration/connectors` action：`call_tool`、`oauth_device_start`、`oauth_device_poll`、`oauth_callback`；既有 `list/toggle/configure/delete/authorize` 保持兼容。视图新增 `tools`（工具名/说明/参数），`authorization_status` 取 `not_configured|pending_authorization|authorized`。
- 工具与真实执行路径：
  - **GitHub**（需真实 token 或 OAuth 令牌）：`get_user`(GET /user)、`list_repos`(GET /user/repos)、`get_repo`(GET /repos/{owner}/{repo})、`list_issues`(GET /repos/{owner}/{repo}/issues)；真实 HTTPS，带 `Authorization: Bearer`，错误脱敏 token。GitHub Device Flow：`oauth_device_start`（缺 `client_id` 409 `missing_client_id` 并说明配置步骤）→ 用户浏览器授权 → `oauth_device_poll`（`authorization_pending`/`slow_down` 保持 pending；成功把 access_token 以 `token` 存入 DPAPI，返回 authorized/connected）。GitHub OAuth 回调：`oauth_callback` 支持 `code+state` 或 `redirect_url`，校验一次性 state；缺 `client_secret` 返回 409 `missing_client_secret` 明确提示配置字段/环境变量 `YANBAN_GITHUB_OAUTH_CLIENT_SECRET`，补齐后真实 POST 换令牌并加密保存。
  - **QQ 邮箱**：`send_email(to,subject,body)` 走真实 SMTP over TLS（默认 `smtp.qq.com:465`，AUTH PLAIN，支持自定义 smtp_host），`check_connection(mailbox?)` 走真实 IMAP over TLS（默认 `imap.qq.com:993`，LOGIN+SELECT 解析 EXISTS）；别名 `send/send_mail/check`。
  - **腾讯云 CloudBase**：`describe_env(env_id?)` 真实 POST TC3-HMAC-SHA256 签名调用 `DescribeEnvironments`（默认 `https://tcb.tencentcloudapi.com`，region 取配置），上游业务错误如实 `failed`，密钥脱敏。
  - **腾讯文档**：OAuth 构造授权 URL（`authorize`）、`oauth_callback` 支持授权码换令牌（需配置 `app_id/auth_url/token_url/client_secret/redirect_uri`，缺哪项 409 报哪项），令牌加密保存为 `access_token`；**尚未登记腾讯文档业务 API 工具**，有令牌时调用工具如实返回 `status:"failed", reason:"unsupported_tool", executed:false`，不伪造结果。
- `call_connector_tool` 返回结构：
  - 已授权执行：`{"status":"executed","executed":true,"authorized":true,"connector_id","tool","result":{...},"connector":view}`
  - 未配置/未授权：`{"status":"pending_authorization","executed":false,"authorized":false,"connector_id","tool","reason","message","next_step","authorize_url","state","connector":view}`
  - 工具参数错/网络/上游错误：`{"status":"failed","executed":false,"reason":"invalid_args|network_error|github_api_error|smtp_auth_failed|...","message","next_step","connector":view}`
  - 策略停用仍优先返回 `blocked_by_policy`。
- 生态 `connect_connector`：有真实凭据（authorized）时启用并返回 `{"status":"authorized","connected":true,"authorized":true,"enabled":true,"connector":view,"next_step":...}`；否则仍返回 `pending_authorization/connected:false/authorized:false` 与下一步（无假连接）。

### 5.3 验证结果
- 单元/集成（mock TLS 上游 / 本地 TLS SMTP、IMAP 协议模拟，全部 PASS）：
  - DPAPI 保存/读取/清除、旧掩码假状态清除、删除连接器清凭据。
  - GitHub mock API 走真实 HTTP 请求（`get_user` 与生态 `call_connector_tool list_issues`）返回真实结果，Token 不出现在响应；401 上游失败如实 failed；参数缺失 invalid_args。
  - GitHub Device Flow（缺 client_id 报错 → start → pending → authorized）与 OAuth 回调（缺 client_secret 报错、invalid_state、redirect_url 换令牌）；腾讯文档缺 token_url/client_secret 报错、补齐后回调换令牌；令牌 DPAPI 落盘无明文。
  - QQ 邮箱真实 SMTP 协议（TLS 本地假服务器校验 AUTH PLAIN 解出 DPAPI 真实授权码、MAIL/RCPT/DATA 邮件内容）与真实 IMAP 协议（LOGIN 使用真实授权码、SELECT INBOX 返回 3 EXISTS）均 executed。
  - CloudBase TC3 签名请求头/动作/地域/请求体校验通过并解析响应；上游业务错误如实 failed。
- **未验（如实标注）**：真实 GitHub PAT/QQ 邮箱授权码/腾讯云 SecretId+SecretKey/腾讯文档 app_id+client_secret+token_url 均无凭据，未对真实外部服务执行调用；真实 GitHub Device Flow/回调与腾讯文档 OAuth 需要真人浏览器授权，未执行；仅验证了协议实现与缺配置报错。真实凭据调用前会返回 pending_authorization 或明确错误，不会假成功。

---

## 6. 任务 5：厂商预设全链路与自定义模型字段校验

### 6.1 厂商预设完整链路
沿用 `/migration/provider-presets` 契约（`save/delete/test/models`；密钥 DPAPI 安全存储，不回显；`preset:<vendor>:<model>` 作为模型中心 ID）。本批用**本地 TLS mock 上游**完整验证：
`save key`（DPAPI 落盘无明文）→ `models`（真实 GET `{base}/models`，mock 返回 `mock-chat/mock-reasoner`）→ `save model` 选择 `mock-chat` → `modelHub.catalog` 输出 `preset:deepseek:mock-chat`/`mock-reasoner` → `chatStore` `POST /migration/chat {action:"stream", model:"preset:deepseek:mock-chat"}` 走真实流式 SSE → 返回 NDJSON `start`、`delta:"预设"`、`delta:"流式"`、`end state=complete`，会话落盘回复“预设流式”；上游校验 Bearer key 与模型名正确，响应无 key。测试 `TestPresetFullChainSaveKeyListModelsSelectChatStream` PASS（`wails_provider_chain_test.go`）。
真实无 key 行为延续 E2E 验证：DeepSeek `models` 返回真实 HTTP 401 `authentication failed`（无假目录）。**真实厂商 API Key 的全链路未验**（本机无真实 key，仅有 mock 上游 + 无 key 真 401）。

### 6.2 自定义模型后端字段校验
`POST/GET /migration/provider` 契约补充：
- 请求字段兼容：`endpoint`（别名 `base_url`）、`model`（别名 `model_name`）、`key`（别名 `api_key`）、`reasoning_effort`（别名 `thinking_level`）。
- 合法 `reasoning_effort`：`auto`、`none`、`minimal`、`low`、`medium`、`high`、空串。保存时 DPAPI 落盘；同一 endpoint 且未传新 key 时沿用旧 key；未传思考等级且同一 endpoint 时保留旧值；测试/请求模型时会真实携带 `reasoning_effort` 字段（非空时）。
- 响应视图（GET/POST）：`{endpoint, model, has_key, reasoning_effort}`（key 永不回显）。
- 中文人话校验（HTTP 400）：
  - `Base URL 不能为空，请填写完整的 https:// 接口地址（例如 https://api.example.com/v1/chat/completions）`
  - `Base URL 必须是合法的 https:// 地址，且不能包含账号信息、查询参数或片段（例如 https://api.example.com/v1/chat/completions）`
  - `模型名称不能为空，请填写接口支持的模型 ID` / 格式错误
  - `API 密钥不能为空（保存后只加密存储在本机凭据库，不会回显）` / 格式错误
  - `思考等级不合法：仅支持 auto / none / minimal / low / medium / high`
  - 严格未知字段仍返回 400 `invalid request`。
- 测试 `TestCustomModelFieldValidationAndReasoningEffortEffect` PASS（别名保存→DPAPI 落盘→GET 视图→连接测试上游真实收到 `reasoning_effort:"high"`→`low` 生效；各类非法字段均 400 中文）。

---

## 7. 任务 6：回归自验记录

环境：`PATH` 前置 `D:\yanban\toolchain\go\bin`；`GOCACHE=D:\yanban\gocache`；`GOPATH=D:\yanban\gopath`；`GOMODCACHE=D:\yanban\gomod`；工作目录 `D:\yanban\verify1321\source`。命令均带超时真实跑完：

| 命令 | 超时/方式 | 耗时 | 退出码 | 结果 |
|---|---|---|---|---|
| `gofmt -l`（本批全部改动/新增 Go 文件） | 直接 | <1s | 0 | 输出空，全部已格式化 |
| `go build ./...` | `Start-Process` + `WaitForExit(120000)` | 1774 ms | 0 | 通过 |
| `go vet ./...` | `Start-Process` + `WaitForExit(120000)` | 3629 ms | 0 | 通过（本批未挂死） |
| `go test ./... -count=1 -timeout 240s` | 直接超时 240s | 24495 ms（包内ok 15.372s） | 0 | 通过（含全部新增/既有测试） |
| `YANBAN_REAL_E2E=1 go test -run TestRealEnvironmentE2E -v -count=1 -timeout 180s .` | 直接超时 180s | 21514 ms（PASS 17.65s） | 0 | 通过 |
| `YANBAN_REAL_INSTALL=1 go test -run TestRealAntigravityInstall -v -count=1 -timeout 4m .` | 直接超时 4m | 12640 ms（PASS 12.64s；复用已装二进制复验） | 0 | 通过（首次完整下载安装耗时 4m41s） |
| `go test -run 'TestWechat\|TestMini' -v -count=1` | 120s | 0.298s | 0 | PASS |
| `go test -run 'TestConnector' -v -count=1` | 90s | 0.696s | 0 | PASS |
| `go test -run 'TestCustomExperts\|TestSkillLocal\|TestDocuments' -v -count=1` | 120s | 2.528s | 0 | PASS |
| `go test -run 'TestPresetFullChain\|TestCustomModelFieldValidation\|TestProvider' -v -count=1` | 90s | 0.323s | 0 | PASS |

最终 E2E 关键输出（`batch3-real-e2e-output.txt`）：
- `MAGPIE_STATUS available=true base=http://127.0.0.1:3425/v1 models=9 accounts=[OpenCode Zen Free · Signed in]`
- `CATALOG_MODELS=9`；`CHAT_MODEL=opencode-zen-free/big-pickle`；`CHAT_REPLY="连接正常" state=complete`
- `ECOSYSTEM_CHAT duration=4.5751659s reply="青松七号"`（真实 Magpie 模型 + 生态注入）
- CLI_PROBE：`codex 0.180.0` detected/not_logged_in/12 模型/usable=false；`claude 2.1.358` detected/not_logged_in/3 模型/usable=false；`antigravity 1.6.4` detected/not_logged_in/models=[]/has_key=false/usable=false（新增 `antigravity installed verified` 日志）
- `PRESET_DEEPSEEK_MODELS_HTTP=401 body="authentication failed"`（无 key 真 401）

### 7.1 全仓后端假功能扫描
- 扫描非测试 `.go` 文件中的 `TODO/FIXME/placeholder/fake/dummy/mock/假数据/假成功/示例回复/hardcoded/待接入/尚未实现/coming soon`、`time.NewTicker/time.Sleep/go func`、`defaultModels/builtinModels/staticModels/available: true/enabled: true` 等。
- 结论：未发现写死模型列表、写死示例聊天回复、定时器假进度或恒 `ok:true` 的假成功；命中项均为：
  - 隐私脱敏占位符实现（真实功能）；
  - 连接器/腾讯文档 `unsupported_tool` 的诚实说明；
  - 知识库 `semantic_note`：“语义检索尚未接入”（如实提示）;
  - CLI 登录轮询的等待 sleep（真实进程轮询）、桌面房间轮询 ticker（真实状态读取）；
  - 本批新增 unavailable actions 均返回明确错误而非假成功。
- 修正项：连接器旧版“只存掩码即显示已设置”的假状态已清除；`call_connector_tool` 不再恒 `pending_authorization`；自定义模型思考等级真实发送；文档生成/技能导入返回真实字节/落盘文件。

---

## 8. 剩余未验事项 / 已知限制（如实）

1. **真人微信扫码登录 + 生产 CloudBase 真发信**：无法在无人环境扫码，故 `email_code_request` 真实邮件发送、`email_bind`/`password_login` 对生产账号的真实写入未验；已验证生产 action 已部署（只读探测）、本地全流程 mock TLS 测试通过；若真实 CloudBase 邮件 worker 未配置，会返回 503 人话报错而非假发送。历史“仅 email 字段占用但 account 不同”的账号占用存在残余边界未真验。
2. **真实 OAuth / 真实登录态**：Antigravity 已真机安装并生成真实 Google OAuth URL，但未做真人授权，真实 OAuth 后 key 回填未验（fixture 覆盖回填逻辑，未写假 key）；GitHub Device Flow/回调、腾讯文档 OAuth 均已实现并经本地 TLS mock 上游验证协议与缺配置报错，真实 provider 账号授权未验；codex/claude 已装但未登录，登录态 CLI 聊天未验。
3. **真实连接器外部账号**：GitHub PAT、QQ 邮箱授权码 SMTP/IMAP、腾讯云 SecretId/SecretKey、腾讯文档 OAuth 令牌均无真实凭据，未向真实外部服务发起调用（协议与错误路径已用本地 TLS/HTTP mock 覆盖）；真实调用需相应凭据，未授权时按契约返回 pending_authorization。
4. **真实厂商 API Key**：预设完整链路（保存 key→拉目录→选模型→聊天流式）仅用本地 TLS mock 上游验证；真实 key 未验，无 key 的真 401 已在 E2E 验证。自定义模型 `/migration/provider` 的真实外部 Key 亦未验（mock 上游验证字段校验/思考等级携带/连接测试）。
5. **腾讯文档业务 API 工具**：仅完成 OAuth 配置校验/回调换令牌/DPAPI 保存；具体文档业务 API 工具尚未登记，调用返回 `unsupported_tool`，不伪造。
6. **PDF 中文**：PDF 基础生成/编辑仅 ASCII/Latin（无中文字体嵌入）；中文生成/编辑返回明确错误，中文请用 DOCX/XLSX；PDF 读取复用文本层解析（扫描件/加密件不支持）。
7. **仍不开放的后端 action**：`probe_filesystem`、`update_status/update_check/update_download/update_install`、桌面会话/任务管理类、`update_all_skills`、`skill_market_install`、`download_expert`、`delete_expert_cache`、`start_expert_team`（原因见 2.1 与 `list_actions` 的 `availability:"not_available"`/note）。
8. **前端与交付边界**：前端页面/样式/脚本未改动，仍由小白接入本文件第 2–6 节契约；未打包、未发布、未推 GitHub、版本号未改。第二批单实例双开验收不在本批改动范围（相关文件未改，第二批已通过）。