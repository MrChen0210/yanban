# 研伴新版（v1.3.26）第三阶段后端交付验收报告

- 分支：`MrChen0210/yanban-backend-v1326`
- 基线：`v1.3.25`（`82d80d8c6099aac1fbd140eb346a461e03f45179`），接续提交 `7c2ef015`、`074f1e10`
- 范围：仅 Go 后端（`apps/yanban-desktop/*.go`）与必要 CloudBase `yanbanAuth` 同步支持，未改动 `ui/`，未 push/发布/部署/上传真实数据

## 一、改动文件清单

| 文件 | 类型 | 改动说明 |
| --- | --- | --- |
| `apps/yanban-desktop/wails_main.go` | 修改 | 装配 `projectStore.bots = newProjectBots(dir, ecosystem, desktopQR.accountKey)` 与 `desktopQR.mobileSync = newMobileSyncService(dir, desktopQR)` |
| `apps/yanban-desktop/wails_projects.go` | 修改 | `/migration/projects` 嵌入 `botRequest`，分派 `bot_*` 动作；携带 `id` 时校验项目存在（否则 `404 project_not_found`），省略 `id` 进入独立助理区；非 2xx 错误统一返回 `{ok:false,error_code,error}` |
| `apps/yanban-desktop/wails_project_bots.go` | 新增 | 实现 `bot_plan`、`bot_save`、`bot_dispatch`、`bot_list`、`bot_confirm`、`bot_ack_usage`，按 `project-bots-<账号键>.json` 落盘，真调模型与用量记录、按账号去重、额度未知锁与账号切换中断 |
| `apps/yanban-desktop/wails_project_bots_test.go` | 新增 | 覆盖 `TestProjectBotHTTP`、`TestProjectBotExplicitModelPriority`、`TestProjectBotAccountSwitchInterruptsRunning` |
| `apps/yanban-desktop/wails_mini_qr_desktop.go` | 修改 | 保留原有 `/migration/wechat/qr`、`GET /migration/auth/session`、`GET /migration/mobile/sync-status` 语义，在 `d.mu` 之外路由 `POST /migration/mobile/sync-status` 到 `mobileSync`，避免阻塞账号切换 |
| `apps/yanban-desktop/wails_mobile_sync.go` | 新增 | 实现 `POST /migration/mobile/sync-status`（`action=status\|sync-push`）、三方合并、冲突 `revision` 校验、`409 stale_resolution` 拒绝且不改双方数据、删除墓碑不复活、账号目录 `accounts/<账号键>/` 与 `sync-state.json`、账号切换即时中断且不串写、知识库仅同步元数据边界 |
| `apps/yanban-desktop/wails_mobile_sync_test.go` | 新增 | 覆盖 `TestMobileSyncStatusAndPushBasic`、`TestMobileSyncConflictStaleRevisionAndReselect`、`TestMobileSyncTombstoneNeverResurrects`、`TestMobileSyncAccountSwitchAbortsWithoutCrossWrite`、`TestMobileSyncKnowledgeMetadataBoundary` |
| `cloudbase/functions/yanbanAuth/lib/service.js` | 修改 | `MSYNC_KINDS` 增加 `knowledge`；`msyncPull` 支持可选 `include_deleted: true` 返回墓碑记录（默认省略仍保持原有只返回未删除记录的小程序语义） |
| `cloudbase/functions/yanbanAuth/lib/cloud_store.js` | 修改 | `msyncPull` 按 `includeDeleted` 决定是否过滤 `deleted: _.neq(true)` 并在返回项中携带 `deleted` 字段 |
| `cloudbase/functions/yanbanAuth/test/helpers.js` | 修改 | 内存测试夹具 `msyncPull` 同步支持 `includeDeleted` 参数 |

## 二、核心契约与根因/修法说明

### 1. 项目助理 Bot（`/migration/projects`）
- **账号键与隔离落盘**：`miniQRDesktop.accountKey()` 对已登录且未过期会话的 `user.id` 取 SHA256 十六进制作为 `<账号键>`，未登录返回 `"local"`；客户端不传账号。状态落盘于 `<状态根>/project-bots-<账号键>.json`，写入前在锁内再次校验 `b.account() == user`，防止账号切换瞬间串写。
- **`bot_plan` 自动保存**：调用 `action=bot_plan` 传 `goal`（可选 `model`/`manager`/`permission`/`max_tokens`/`max_dispatches`，`template_id` 默认 `default`，支持 `dev-team`）生成可编辑草案并**自动持久化**入 `bot_list`，每条草案 `source="auto"`；未配置角色映射且未传 `model` 时 `needs_model=true`。
- **编辑保留 `source` 与映射优先级**：
  - `action=bot_save` 新建时 `source="manual"`；携带 `bot_id` 整项编辑时保留原 `source`（`auto` 仍为 `auto`，`manual` 仍为 `manual`），并保留已消耗的 `dispatched`、`provider_tokens`、`request_ids`、`usage_unknown`、`acknowledged_unknown`。
  - 优先级：**单 Bot 显式 `model` 优先于模板 `role_models[role]`**。`bot_save` 显式传 `model` 时标记 `explicit_model=true`，后续调用 `bot_confirm` 更新模板映射时仅更新 `explicit_model=false` 的 Bot，不覆盖单 Bot 显式模型。
  - `bot_confirm` 校验所有映射模型均已接通（否则 `409 model_not_connected`），按账号+模板持久化，重启复用；`bot_list` 返回排序后的失效角色列表 `reselect_roles`。
- **`request_id` 去重范围 / 重启重放 / 同 ID 异参数**：
  - 去重范围：**按账号全局去重**（跨项目扫描当前账号全部 `f.Bots` 的 `request_ids`）。
  - 同 Bot 同 `request_id` 重试或重启后重放：直接返回该 Bot 当前状态 + `deduplicated=true`，**不新增上游模型请求**、不重复扣减次数。
  - 同 `request_id` 用于另一 Bot（含跨项目另一 Bot）：返回 `409 request_id_conflict`。
  - `bot_dispatch` 携带 `goal`/`model`/`role`/`name`/`permission`/`max_tokens`/`max_dispatches`/`manager`/`role_models` 任一覆盖字段：在去重前即返回 `400 invalid_request`，严格只读已保存配置。
- **额度未知限制与 `usage_unknown` 解除条件（`bot_ack_usage`）**：
  - 派发模型调用完成后若上游未返回 `provider` 级用量（或运行中进程重启中断），`usage_unknown=true`。
  - `usage_unknown=true` 时再次 `bot_dispatch`（使用新 `request_id`）返回 `409 usage_limit`，防止失控续费。
  - 解除条件：调用 `action=bot_ack_usage`，携带 `bot_id` 及该 Bot **最后一笔** `request_id`（不匹配或非未知状态返回 `409 invalid_ack`）。确认后将该 `request_id` 记入 `acknowledged_unknown` 并置 `usage_unknown=false`，**仅解除下次派发锁，不把未知用量改记为零，也不重置 `dispatched` 计数**。
- **`interrupted` 恢复策略**：
  - 进程重启后，`load()` 发现落盘状态为 `running` 且当前进程内存 `active` 表中无该 Bot 时，自动转为 `status="interrupted"`、`error="上次运行中断，用量待核实"`、`usage_unknown=true`；运行中切换账号也会立即取消上游请求并将旧账号该 Bot 标为 `status="interrupted"`、`error="account_changed"`（同时因未拿到上游用量，`usage_unknown=true`）。
  - **同 `request_id` 重放**：返回 `200 {ok:true, bot:{status:"interrupted",...}, deduplicated:true}`，**不会发起新上游请求**。
  - **直接用新 `request_id` 再派发（未 ack）**：因 `usage_unknown=true`，返回 `409 usage_limit`，**不会发起新上游请求**。
  - **恢复并重试步骤**：先调用 `action=bot_ack_usage` 核对并确认最后一笔 `request_id` 解除 `usage_unknown` 锁，再用**新的唯一 `request_id`** 调用 `action=bot_dispatch`；此时发起**新的上游模型请求**，立即返回 `200 {ok:true, bot:{status:"running",...}, deduplicated:false}`，随后轮询 `bot_list`。

### 2. 微信登录与云同步（`POST /migration/mobile/sync-status`）
- **路由与兼容**：完整保留 `/migration/wechat/qr`（`start`/`poll`/`forget` 等）、`GET /migration/auth/session`、`GET /migration/mobile/sync-status` 以及 `wails_room_messages.go` 协作 `sync-push` 独立语义；新增 `POST /migration/mobile/sync-status`。
- **账号存储与索引**：沿用 `wechat-session.dpapi` 登录态（未登录或过期返回 `401 login_required`）；账号同步数据根为 `accounts/<账号键>/`，同步索引与上次快照持久化于 `accounts/<账号键>/sync-state.json`。
- **`action=status` 只读快照**：仅校验登录与账号一致后读取本地 `accounts/<账号键>/sync-state.json`，**绝不拉取云端、绝不重新计算或更新 `revision`**；首次未同步返回 `state="idle"`、`conflicts=[]`。
- **冲突与过期 `revision` 拒绝（`409 stale_resolution`）**：
  - 本地与远端相对上次基线同时发生不同变更时记入 `conflicts: [{kind, sync_id, revision}]`，`state="conflict"`，**不覆盖本地也不覆盖远端**。
  - `revision` 由双方当前规范化哈希与时间戳共同计算；提交 `resolutions` 时必须携带非空 `revision`（缺失返回 `400 invalid_request`）。
  - 执行任何本地或远端写入前先校验全部 `resolutions`：任一 `revision` 与当前冲突版本不匹配或冲突已变化，立即返回 `409 stale_resolution`，**本地与远端数据均保持不变**。客户端随后重新发起不带 `resolutions` 的 `action=sync-push` 获取最新 `conflicts` 与新 `revision`，再由用户重选提交。
- **删除走墓碑不复活**：本地删除或远端 `deleted=true` 均在 `sync-state.json` 写入 `deleted=true` 墓碑基线并同步墓碑，后续再次 `sync-push` 保持删除态、不复活。
- **账号切换中断且不串写**：`POST /migration/mobile/sync-status` 不占用 `miniQRDesktop.mu`，拉云/推云期间每 20ms 监测 `accountKey()` 变化并立即 `cancel()` 上下文，拉云后、推云前、落盘前三次校验账号一致，变化即返回 `409 account_changed`，不向旧账号或新账号串写任何文件。
- **知识库元数据边界**：`knowledge` 同步使用严格白名单 `syncKnowledgeMeta`（`id`/`title`/`category_id`/`updated_at_ms`/`sha256`/`size_bytes`/`status`/`source_kind`），标题经 `filepath.Base` 剥离本地路径，**绝不同步原文 `content`、分块 `chunks`、摘要 `summary`、向量/嵌入、本地绝对路径或密钥**。

## 三、测试证据与异常恢复测试入口

### 全量验证命令与结果（目录：`apps/yanban-desktop`）
- `go build ./...`：通过（exit 0）
- `go vet ./...`：通过（exit 0）
- `go test ./... -v`：**PASS**（0 FAIL，耗时 `77.584s`，所有默认测试通过；仅 opt-in 真实网络/真浏览器/真机用例按环境变量默认 SKIP）

### 异常恢复与核心契约测试入口（`go test -run`）
在 `apps/yanban-desktop` 目录执行：
```powershell
go test -v -run "TestProjectBotHTTP|TestProjectBotExplicitModelPriority|TestProjectBotAccountSwitchInterruptsRunning|TestMobileSyncStatusAndPushBasic|TestMobileSyncConflictStaleRevisionAndReselect|TestMobileSyncTombstoneNeverResurrects|TestMobileSyncAccountSwitchAbortsWithoutCrossWrite|TestMobileSyncKnowledgeMetadataBoundary" ./...
```
对应覆盖项：
- `TestProjectBotHTTP`：模板角色映射持久化与重启复用、`bot_plan` 自动保存（`source=auto`）、`bot_save` 编辑保留 `source`、同 `request_id` 重试与重启重放不增请求、跨 Bot `409 request_id_conflict`、派发覆盖参数 `400 invalid_request`、未知用量 `409 usage_limit`、重启 `running→interrupted` 恢复与 `bot_ack_usage` 解除锁、跨账号隔离、失效模型 `reselect_roles` 与拒派。
- `TestProjectBotExplicitModelPriority`：单 Bot 显式 `model` 优先于 `role_models[role]` 且不受后续 `bot_confirm` 覆盖、编辑保留原 `source`。
- `TestProjectBotAccountSwitchInterruptsRunning`：Bot 运行中切换账号立即取消上游模型请求、旧账号标 `interrupted/account_changed`、不泄漏到新账号。
- `TestMobileSyncStatusAndPushBasic`：未登录 `401 login_required`、`GET /migration/mobile/sync-status` 兼容、`action=status` 首次 `idle` 不拉云、`sync-push` 落盘 `accounts/<账号键>/sync-state.json`、损坏索引返回 `500 sync_storage_error`。
- `TestMobileSyncConflictStaleRevisionAndReselect`：双端并发修改冲突不覆盖、缺 `revision` 返回 `400 invalid_request`、`action=status` 不拉云不改 `revision`、旧 `revision` 返回 `409 stale_resolution` 且双端数据不变、重新 `sync-push` 拿新 `revision` 后重选解决成功。
- `TestMobileSyncTombstoneNeverResurrects`：本地删与远端删均走墓碑，二次同步不复活。
- `TestMobileSyncAccountSwitchAbortsWithoutCrossWrite`：`sync-push` 拉云中切换账号立即中断并返回 `409 account_changed`，不向旧/新账号串写，新账号独立同步正常。
- `TestMobileSyncKnowledgeMetadataBoundary`：知识库同步仅传元数据，原文/分块/摘要/本地绝对路径/向量/密钥均不出现在云端载荷中。

## 四、未验项（如实列出）
1. **CloudBase 现网部署与真云端联调**：按本轮约束未部署 `cloudbase/functions/yanbanAuth`，未连真实微信扫码与真实 CloudBase 数据库验 `msync_push`/`msync_pull`。
2. **CloudBase Node 单测**：`cloudbase/functions/yanbanAuth` 工作树未安装 `node_modules`（缺少 `hash-wasm`），本轮未运行 `node --test`（仅静态核对 JS 语法与逻辑）。
3. **前端 UI 与真机联调**：按本轮约束未改 `ui/`，未运行桌面 GUI 与前端联调测试。
4. **真实上游模型计费与长耗时超时**：本轮自动化测试使用本地 `httptest.Server` 模拟 Magpie 上游，未消耗真实付费模型额度。

## 五、Fork 机制复用声明
- 本轮**无新增**第三方开源或 fork 仓库代码引入；全部新增逻辑为本仓库原创 Go 与 CloudBase 增量改动。
