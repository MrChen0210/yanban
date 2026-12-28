# 夜里第三轮：B 类 Rust→Go 重写（任务 B，2026-12-28）

底版 v1.3.27 + 夜里一/二轮未提交改动。未发布、未推 GitHub、未同步服务器、未动 `ui/*.js`、未删任何 Rust（原因见末节）。

## 1. 更新协议接线（先做）

- 新 `wails_update_wire.go`：生产信任根三公钥逐字复制自 Rust `update/client.rs`；`parseOnlineManifestBytes` 对签名形态清单（manifest+proof）用 `wails_update_protocol.go` 全量验签（清单/Muse 证明/SSH 证明/构件签名）后转在线清单，验不过直接拒绝、**不降级**简单解析（对齐 Rust `auto.rs::release_from_bytes`）；简单清单维持原解析。
- `wails_update_online.go` 检查链路改走上述解析（唯一装配改动 9 行）。
- `yanban-patch` 子命令接进 `wails_main.go`（GUI 启动前分发）：参数/退出码（2 参数不足、3 超上限不写文件、0 成功）/stdout JSON 摘要键名与 Rust `yanban-patch.rs` 一致，生成走已有 `makeUpdatePatch`（zstd 字典自检还原）。
- 真验：仓内真签名 fixture `crates/yanban-core/tests/fixtures/update-stable-v1.2.0.json` 验签通过并转出 `yanban-1.2.0-setup.exe`（36741120 字节）过在线校验；改一字节签名被拒。未验：真 GitHub 拉取、真机安装（清单来自未来/过期等时间窗按 Rust 规则）。

## 2. pairing 整组重写（优先项）

新文件（均在 `apps/yanban-desktop/`）：

- `wails_pairing_noise.go`（wire.rs）：Noise_NNpsk0_25519_ChaChaPoly_SHA256 全实现。PSK=`HMAC(secret,"yanban/noise/v1")`、tag=`HMAC(secret,"yanban/routing/v1")[:16]`、u16 大端分帧、JSON 16 MiB/60 KiB 分块首字节结束标志，逐字节对齐 snow。ChaCha20-Poly1305 按 RFC 8439 自实现（标准库无此 AEAD、不新增依赖），RFC 8439 §2.8.2 向量锁定（中途逮到并修了 Poly1305 limb 乘法索引 bug，向量才过）。
- `wails_pairing_relay.go`（relay.rs + yanban-relay）：YBP1 头、READY/MATCHED、512 等待者/1024 槽/4s 头超时/24s 等待/340s 转发。
- `wails_pairing_wss.go`（wss.rs）：WSS URL 解析/规范化、RFC6455 帧流（客户端掩码、ping→pong、16 MiB 帧上限）、Upgrade 握手、TLS 连接（系统根/自签 pin）与服务端 TLS 配置。
- `wails_pairing_cloud.go`（cloud.rs）：CloudBase 信箱 claim/ping/poll/ack/put + mcp_route_register/bind/revoke，帧按 (sid,seq) 排序；信箱字节流（24 KiB 分片、失败重试一次、140ms 轮询）+ Noise connect。
- `wails_pairing_host.go`（mod.rs+vault.rs+mcp.rs）：Host 状态机全量——邀请（8 位码、远程 MCP URL、接入指令文案逐字）、审批 pending→允许→绑定、重试幂等、多助理自动生效、5 次失败锁 10 分钟、撤销/激活/停用、远程帧处理（310s 上限）、250ms 信箱轮询、路由自愈 register/bind；绑定落盘 JSON 与 serde 同形（key 为 32 字节数组、旧单绑定存档迁移）；FileVault Windows 走 DPAPI（同 Rust CryptProtectData）、非 Windows 原样（同 Rust cfg）；MCP 工具定义 12 个与 mcp.rs 一致。
- `wails_pairing_device.go`（device.rs+pairing/device.rs+control.rs）：设备注册表 SQLite 同 schema（devices 表/tag 唯一/key_sealed DPAPI），同一 db 文件两版可互读；设备 Host（6 位短码、本机端口/TCP 中继 Noise 配对、长期密钥、撤销即断）；control 校验层（Dispatch deny_unknown_fields、effort 映射、device_status 组装、command 分发校验），执行经回调注入。

如实标注的差异/未装配：

- **Host 未装配进 main**：现有产品路径是 room 配对控制器（`wails_room_*`），两者共用同一云信箱路由，重复启动会抢帧。装配前须先定分工（或以本 Host 替换 room 控制器的传输层）。设备 Host 同理未装配（设备页后端 device_ipc 仍 B 类）。
- `qr` 字段为 null：Go 无 QR 编码器（与夜里二轮产物分享同一缺口），connect_link/qr_content 可复制。
- control 的 submit/read 执行未接现有 chat/delegation（校验与组装已移植）。

## 3. orchestration worktree（其次项）

新 `wails_orch_worktree.go`，移植隔离层：

- 数据模型 JSON 与 serde 同形（checkpoint.json 可互读；expert_prompt/handle/env 不落盘）。
- 计划校验（上限 16、id/标题/说明、依赖存在/自依赖/环检测）、指派解析（精确→kind/大小写→auto 模型→未指派）。
- 项目探测（git 根、脏工作区拒绝、HEAD 基线）、per-task worktree（分支 `yanban/run<id>-<task>-<pid>`）、非 git 独立子目录复制（跳 .git、2 万文件上限）。
- setup 脚本只检测显形不执行；git 调用统一 `-c core.hooksPath=<空目录>` 禁用仓库 hooks；Windows 经 hiddenCommand 无黑框。
- 改动收集（porcelain+diff --stat+文件大小；非 git 按 mtime）、合并（add/commit/merge --no-ff、冲突列文件并 abort、主工作区脏不合并）。
- checkpoint 原子落盘/恢复（中断任务回 Pending+日志）。

未移植（如实列剩余）：supervisor 调度循环、CLI agent 执行（codex/opencode/claude 参数拼装）、model agent 与 parse_model_writes、专家选择 select_expert、汇总报告、orchestration_ipc 命令面。现有 delegation/project_bots 覆盖派活层，装配时以本文件为隔离层接入。

## 4. 验证（真实结果）

- 新增 `wails_night3_rustgo_test.go` 13 个测试，/tmp 按仓内布局复制包（剔 GUI 三文件、`*_windows.go` 后缀文件改名绕 GOOS 约束）真跑全 PASS：
  - 签名 fixture 验签/篡改拒绝、简单清单兼容、patch CLI 退出码与还原；
  - RFC8439 向量、Noise 回环（含 120 KiB+ 分块、错误 secret 拒绝、确定性临时密钥）；
  - TCP 中继 rendezvous + 设备中继配对/调用/撤销、本机端口配对/撤销后拒绝；
  - WSS URL/帧流握手回环；假 CloudBase 信箱上 Host 邀请→pending→允许→绑定→落盘读回→工具调用→撤销拒绝；地址/code_key/control 校验；
  - 真 git 仓库 worktree 创建/改动收集/合并回主工作区/checkpoint 恢复/脏工作区拒绝；计划环检测/setup 检测/hooks 禁用/非 git 复制。
- 相关旧测试同法回归 PASS：update_online（4）、update_protocol（6）、patch 还原、room relay/controller。
- `GOOS=windows CGO_ENABLED=0 go vet .` exit 0；`GOOS=windows go test -c` 测试二进制编译通过（45 MB）。
- 未真验：真机 GUI、真 CloudBase 信箱、真 WSS 公网、与 Rust snow 的跨实现互通（无 Rust 工具链实跑，靠协议规格+向量锁定）、DPAPI 真机密封、Windows 上 git worktree。

## 5. Rust 删除判定（本轮未删）

- pairing/（10）+ orchestration.rs + update/protocol.rs：均 ⚠安卓牵连（mobile 以 `#[path]` 复用 pairing_ipc、core lib.rs 全量 pub mod），安卓去留定版前不可删。
- device.rs：无安卓牵连，但仍在 lib.rs `pub mod device` 声明中，删须同步摘声明并确认安卓不用（超出本轮「只动 *.go」范围，未动）。
- bin/yanban-patch.rs：无安卓牵连、Go 入口已接线，但 `tools/verify-145-update.js`/`verify-146-update.js` 仍引用 `target/release/yanban-patch.exe`，改脚本后可删。
- bin/yanban-relay.rs：Go 中继已移植但无独立二进制入口，部署形态定版后删。

## 6. B 类剩余（未做）

local_model/onnx_embed、custom_protocol、catalog、browser_store、builtin_packs、agent_shield、diagnostics、platform_settings、extension_bridge、personal/recommendations/prompt/research/analysis/agent_page、productivity、task16/17/21_ipc、plugins/plugins_ipc、device_ipc、voice_engine、usage_upload、wechat_sync、yanban-update/verify/client 余部、agency_convert、yanban-device 测试客户端、yanban-cli、core build.rs、orchestration 调度/执行层（见 §3）、pairing Host 装配分工（见 §2）。

## 改动文件

新 Go：`wails_update_wire.go`、`wails_pairing_noise.go`、`wails_pairing_relay.go`、`wails_pairing_wss.go`、`wails_pairing_cloud.go`、`wails_pairing_host.go`、`wails_pairing_device.go`、`wails_orch_worktree.go`、`wails_night3_rustgo_test.go`。
装配改动：`wails_update_online.go`（检查走验签解析）、`wails_main.go`（yanban-patch 子命令）、`wails_update_protocol.go`/`wails_update_patch_make.go`（过时注释更新）。
文档：`RUST-GO-MAP-20261228.md`（本轮行标注+进展节）、本报告。
