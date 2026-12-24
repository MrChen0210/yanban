# 研伴配对协议（Yanban Pairing）

本文档描述研伴桌面端与外部助理（Muse、Dot、小豆及自定义 MCP 助理）之间实际使用的配对流程。协议以 `crates/yanban-core/src/pairing` 的实现为准。

## 1. 配对码

- 每次生成使用 8 位系统 CSPRNG 数字配对码（旧版 24 位码已失效），错码 5 次锁定 10 分钟。
- 配对码为一次性码，有效期 **2 分钟（120000 毫秒）**。过期、被重新生成或被取消后立即失效。
- 配对码只保存在研伴进程内存中，不写磁盘、不进日志。设置页的 `pairing_status` 不返回配对码本身。

## 2. 初始密钥

配对码去除连字符并转为大写后：

```
invite_key = SHA-256("yanban/invite/v1/" + 去连字符大写配对码)
```

`invite_key` 仅用于该次一次性配对。配对成功后研伴通过安全通道下发新的 32 字节长期密钥，该长期密钥不再与配对码相关。

## 3. 传输与加密

- 加密协议：`Noise_NNpsk0_25519_ChaChaPoly_SHA256`。
- Noise PSK：`HMAC-SHA256(invite_key, "yanban/noise/v1")`（使用 32 字节摘要作为 PSK）。
- 每次操作使用一条新的 Noise 通道，应用数据不会在握手完成前发送。
- 中继路由标签：`HMAC-SHA256(key, "yanban/routing/v1")` 的前 16 字节。中继只看到 128 位不透明标签与密文。
- 中继不保存离线消息，不保存对话内容，不持有任何明文密钥。
- 单条消息上限 16 MiB，超限分段传输；连接数与并发由研伴限制。

## 4. 二维码

- 二维码载荷：`YANBAN:<显示用配对码>`（含连字符，与界面显示一致）。
- 二维码使用 Q 级纠错，中心叠加研伴图标，不影响扫码。
- 跨设备使用中继时，助理端还需填写相同的中继地址（`主机名:端口` 或 `wss://主机[:端口][/路径]`）。

## 5. 本机与中继

- 本机直连默认端口：`127.0.0.1:3472`，可通过 `YANBAN_PAIR_PORT` 覆盖（>=1024）。
- 中继服务默认端口：`3473`。
- 本机直连不经过云端；跨设备中继只转发端到端加密数据。

## 6. MCP 接口

本地助理通过 `yanban-assistant.exe` 或 `yanban-desktop.exe --mcp-assistant` 以标准 MCP stdio 服务接入。云端助理（Dot / ChatGPT 连接器）使用 HTTP 云函数入口的远程 MCP URL：中继地址形如 `https://<域名>/yanbanAuth` 时，桌面推导为 `https://<域名>/yanbanMcp/mcp/<token>`（Streamable HTTP；`yanbanMcp` 为纯 Node HTTP Web 函数，监听 9000，从 `req.url` 提取 token 后以 `{action:'mcp_http', token, rpc, http_method}` 转发到 `yanbanAuth` 事件入口，再把返回的 `{status, body}` 原样回给客户端，转发等待上限 55 秒，上游错误返回 JSON-RPC `-32603`）；自定义中继非 `/yanbanAuth` 形态时回退为 `<中继地址>/mcp/<token>` 并在接入指令中提示。CloudBase 事件入口会剥离 path/query/headers，因此不再依赖事件入口的路径式/查询式触发；`?mcp=1&t=<token>` 与路径提取代码仅保留给本地测试/其他入口兼容。桌面在邀请时生成高熵 token，仅将 `sha256(token)` 与独立远程信箱注册到云端，消息经现有信箱帧转发到桌面，复用同一套 handle / 审批 / 六开关。可用工具：

| 工具 | 作用 |
|---|---|
| `pair` | 使用一次性码或完整扫码内容完成配对，需要助理名称和明确确认 |
| `status` | 验证当前配对并读取协议版本与能力 |
| `list_windows` | 列出项目、任务窗口、状态与并发 |
| `new_window` | 新建窗口并派发首条指令 |
| `send_instruction` | 向指定窗口发送后续指令 |
| `read_result` | 读取指定窗口的消息与结果 |
| `wait_complete` | 等待窗口结束或暂停 |
| `list_actions` | 列出业务操作、权限分类及参数元数据 |
| `action` | 调用 `list_actions` 中的业务操作 |

`list_actions` 返回的每个参数包含：

```json
{"name":"limit","type":"integer","required":false}
```

`required:false` 的 Option 参数可以省略键，无需显式传 `null`。

## 7. 长期凭据与撤销

- 配对成功后颁发随机 32 字节长期密钥。
- 长期凭据使用 Windows DPAPI 加密后保存在应用数据目录的 `pairing-v1/binding.bin`（Android 使用 Keystore）。
- 撤销后绑定立即从内存删除并广播变更，正在执行中的调用也会被中断；后续请求统一返回「配对码已过期或无效，或授权已撤销」。
- 重新配对会替换旧绑定，旧凭据立即失效。

## 8. 报错分原因

配对与调用会区分以下情况，不向调用方泄露配对码是否存在等敏感信息：

| 场景 | 文案 |
|---|---|
| 中继 TCP 连不上 | `无法连接中继：中继不可达：无法建立连接` |
| 中继可达但研伴未在线/未注册 | `中继已连接，但对端不在线` |
| 本机研伴未启动 | `研伴未运行或本机配对端口不可用（对端不在线）` |
| 配对码过期、无效或被撤销 | `配对码已过期或无效，或授权已撤销` |
| 配对码格式不完整 | `配对码已过期或无效：请核对完整的 24 位配对码或扫码内容` |

## 9. 接口权限

已连接助理的接口权限默认六项全开：

| key | 名称 |
|---|---|
| `view` | 查看状态和任务 |
| `dispatch` | 新建派发任务 |
| `model` | 选择智能体和模型 |
| `tools` | 调用专家、技能与连接器 |
| `library` | 读写资料库 |
| `schedule` | 设定时任务 |

权限在 MCP action 分发层强制执行：关闭后对应方法或 action 返回明确拒绝，错误中包含权限名称与开启路径；重新开启后立即恢复。`status`、`list_windows`、`read_result`、`wait_complete`、`list_actions` 属于 `view`；`new_window`、`send_instruction` 及任务派发/变更类 action 属于 `dispatch`。

## 10. 自定义 MCP 助理

自定义助理通过标准 MCP 客户端接入，支持：

- `stdio`：配置启动命令与参数，研伴启动子进程并完成 `initialize` / `tools/list`。
- `HTTP`：配置 MCP 地址，可选 Bearer 令牌。

连接状态仅在真实握手成功后显示为已连接，并展示真实工具数量。撤销会关闭子进程/连接并删除配置。自定义助理配置连同可能存在的令牌使用 DPAPI 密封存储，不落明文。

## 11. 设备连接页短码

设备连接页的「添加设备」卡使用后端 `device_pairing_begin` 生成 6 字符真实随机短码，并同步生成 `YANBAN:<短码>` 二维码；重新生成时短码与二维码同时变化。该短码通过 `DeviceHost` 接入与助理配对相同的 Noise 通道与中继协议：设备使用一次性码完成握手后，研伴为其颁发独立的 32 字节长期密钥，设备元数据写入 SQLite `devices` 表（名称、类型、平台、配对时间、最近活动时间），密钥经 DPAPI 加密保存。设置「允许移动设备远程连接」关闭时不再生成新码且新配对请求会被拒绝；断开设备会立即撤销该设备凭据，后续调用返回「设备凭据已撤销或无效」。测试客户端 `yanban-device pair/call` 走完整握手，可复现配对、调用与撤销。
