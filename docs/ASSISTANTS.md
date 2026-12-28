# 已连接助理与接口权限

> 历史文档：下文描述的是已删除的 Rust 版实现（`src/pairing_ipc.rs` 等），保留作机制参考。现行 Go/Wails 实现见 `apps/yanban-desktop/wails_room_*.go`、`wails_pairing_*.go` 与前端 `ui/wails-room-bridge.js`，命令面以代码为准。

设置「助理」页展示真实状态，不写死连接。实现位于 `apps/yanban-desktop/src/pairing_ipc.rs`（命令与配对快照）和 `apps/yanban-desktop/src/assistant.rs`（权限与自定义 MCP 助理）。

## 互斥生效

- 可同时连接多个助理（Muse / Dot / 小豆 / 自定义 MCP），同一时间只有一个助理生效接管。
- 新连接的助理自动成为当前生效；原生效助理保持连接，但不再接管。
- 已连接未生效的助理可在列表点「设为生效」，切换前需确认。
- 撤销当前生效助理后不会自动顶替，必须手动指定新的生效助理。
- 未生效助理的接口调用一律拒绝，并明确提示当前生效的助理是谁。
- 设置·助理页与登录后的「连接你的助理」引导页显示：已连接 · 当前生效 / 已连接 · 未生效 / 未连接。
- 接口权限只对当前生效助理开放。

## 内置助理

- `muse`、`dot`、`xiaodou`：通过配对总控生成一次性码，由外部助理完成配对后接入。
- 连接名称按真实绑定匹配：包含 `muse` 归为 Muse，包含 `dot` 归为 Dot，包含 `小豆`/`xiaodou` 归为小豆，其余名称归为自定义助理。

## 自定义助理（MCP）

- 支持标准 MCP `stdio` 或 `HTTP`。
- 添加时真实启动连接并执行 MCP `initialize`、`tools/list`；失败如实返回错误，不标记已连接。
- 已连接状态由内存中的真实 MCP 客户端决定，应用重启后需重新连接。
- `assistant_mcp_call` 只允许调用 `tools/list` 中实际存在的工具，且自定义助理必须处于生效状态。

## Tauri 命令

| 命令 | 说明 |
|---|---|
| `assistant_list` | 助理列表、三态连接状态、生效标记、工具数量、接口权限、绑定信息 |
| `assistant_connect` | 内置助理生成配对邀请；自定义助理保存并建立 MCP 连接并自动生效 |
| `assistant_activate` | 将已连接助理设为当前生效（切换需确认） |
| `assistant_revoke` | 撤销指定助理；撤销生效助理后不自动顶替 |
| `assistant_permissions_get` | 读取六项接口权限与是否有助理连接 |
| `assistant_permissions_set` | 修改单项接口权限 |
| `assistant_mcp_tools` | 读取自定义助理真实工具清单 |
| `assistant_mcp_call` | 调用自定义助理工具 |

## 权限强制

权限校验位于 `pairing_ipc::route`，适用于所有通过配对 MCP 通道进入的方法与 action。关闭「新建派发任务」后：

- `new_window`、`send_instruction` 直接拒绝；
- `action` 中的 `new_task`、`dispatch_subtask`、`start_expert_team`、任务暂停/取消/重命名/归档/删除等拒绝；
- 重新开启后立即恢复。

## 状态存储

- 权限、自定义助理配置与自定义助理生效标记存于应用数据目录 `assistant-v1/state.bin`。
- 多助理绑定与当前生效标记存于 `pairing-v1/binding.bin`，两者均由 `yanban_core::pairing::vault::FileVault` 使用 DPAPI 密封（Android Keystore），不写明文。
- 令牌、配对码和长期凭据不进入日志、不进入 Git。
