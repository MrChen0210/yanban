# Rust/Tauri 残留盘点对照表（1.3.27，2026-12-28）

范围：全仓 188 个 `.rs`，逐文件对照 `apps/yanban-desktop/*.go`（318 个：156 非测试 + 162 测试；另 installer/ 8 个、framestream/ 1 个）。只盘点，未删任何代码，未运行/构建 Rust。

## 分类口径

- **A 已有等价可删**：桌面 Go 侧已有等价实现（部分等价已在备注标「部分」），Tauri 桌面壳退役后可删。
- **B 未转换需Go重写**：Go 侧缺失或仅部分覆盖，删前须先用 Go 重写（或明确退役该功能）。
- **C 移动端保留不动**：安卓壳本体、被安卓以 `#[path]` 直接复用的桌面 IPC、随 core 的回归测试。主人只做 Windows+安卓；仓内无 Mac/iOS 目录（mobile gen/ 只有 android，桌面 tauri.conf 仅 windows），Mac/iOS 无残留可动。
- **⚠安卓牵连**：`crates/yanban-core/src/lib.rs` 对桌面+安卓共用且 `pub mod` 全量声明，mobile lib.rs 与 16 个共享 IPC 直接引用了其中 47 个顶层模块 + pairing/ + update/。这些文件即使桌面 Go 已等价，**直接删会打断安卓构建**；删除前须先把桌面专用模块 `#[cfg(not(target_os="android"))]` 门控或拆 crate。A 类中带 ⚠ 的只能在完成门控后删。

## 统计

| 分类 | 文件数 | Rust 行数 | 占比 |
|---|---:|---:|---:|
| A 已有等价可删 | 93 | 44640 | 49.5% |
| B 未转换需Go重写 | 51 | 19959 | 27.1% |
| C 移动端保留不动 | 44 | 11933 | 23.4% |
| 合计 | 188 | 76532 | 100% |

A 类中 ⚠安卓牵连 44 个（26014 行），门控前不可直接删；A 类可立即随 Tauri 桌面壳删除 49 个。B 类中 ⚠安卓牵连 22 个，重写时须同时决定安卓去留。

| 区域 | .rs 数 | A | B | C |
|---|---:|---:|---:|---:|
| 1. crates/yanban-core/src（顶层模块） | 74 | 51 | 23 | 0 |
| 2. crates/yanban-core/src 子目录（bin/pairing/update/local_experts） | 25 | 7 | 18 | 0 |
| 3. crates/yanban-core build/examples/tests | 37 | 13 | 1 | 23 |
| 4. apps/yanban-desktop Tauri IPC（src/*.rs + build.rs） | 41 | 18 | 7 | 16 |
| 5. apps/yanban-mobile（安卓） | 5 | 0 | 0 | 5 |
| 6. setup / cli / tools | 6 | 4 | 2 | 0 |

## 1. crates/yanban-core/src（顶层模块）（74 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `crates/yanban-core/src/agent.rs` | 542 | A 已有等价可删 | — | wails_delegation/project_bots（调度语义部分） |
| `crates/yanban-core/src/agent_page.rs` | 87 | B 未转换需Go重写 | ⚠安卓牵连 | 复杂度检测缺（voice 预设在 wails_voice） |
| `crates/yanban-core/src/agent_shield.rs` | 250 | B 未转换需Go重写 | — | 仅 wails_ecc_rules 提及 AgentShield，安装前扫描未成型 |
| `crates/yanban-core/src/analysis.rs` | 24 | B 未转换需Go重写 | ⚠安卓牵连 | 统计/SVG 图表缺 |
| `crates/yanban-core/src/artifacts.rs` | 974 | A 已有等价可删 | ⚠安卓牵连 | wails_artifacts/artifacts_pinyin |
| `crates/yanban-core/src/auth.rs` | 731 | A 已有等价可删 | — | wails_wechat_email/mini_qr/onboarding |
| `crates/yanban-core/src/browser.rs` | 387 | A 已有等价可删 | ⚠安卓牵连 | wails_browser/browser_ego |
| `crates/yanban-core/src/browser_store.rs` | 379 | B 未转换需Go重写 | — | 书签/历史/下载持久化缺（wails_browser 无 store） |
| `crates/yanban-core/src/builtin_packs.rs` | 195 | B 未转换需Go重写 | — | 内置技能包（Superpowers/Ponytail/ECC）缺 |
| `crates/yanban-core/src/catalog.rs` | 688 | B 未转换需Go重写 | ⚠安卓牵连 | 云端目录按需下载仅 skills_catalog/expert_remote 部分 |
| `crates/yanban-core/src/collaboration.rs` | 417 | A 已有等价可删 | ⚠安卓牵连 | wails_collab/collab_p0/room_* |
| `crates/yanban-core/src/connector_store.rs` | 882 | A 已有等价可删 | ⚠安卓牵连 | wails_connector_store |
| `crates/yanban-core/src/connectors.rs` | 440 | A 已有等价可删 | ⚠安卓牵连 | wails_connectors/connector_runtime |
| `crates/yanban-core/src/control.rs` | 186 | A 已有等价可删 | ⚠安卓牵连 | wails_control/desktop_control |
| `crates/yanban-core/src/control_stream.rs` | 838 | A 已有等价可删 | — | framestream/main.go + wails_control（独立模块） |
| `crates/yanban-core/src/crypto.rs` | 183 | A 已有等价可删 | ⚠安卓牵连 | Go crypto/sha256/hmac（多文件） |
| `crates/yanban-core/src/custom_protocol.rs` | 997 | B 未转换需Go重写 | — | 五协议适配缺，provider_fetch 仅部分 |
| `crates/yanban-core/src/device.rs` | 233 | B 已重写待删（夜里三轮） | — | wails_pairing_device.go 同 schema SQLite 注册表；lib.rs pub mod 仍声明，删前须摘声明并确认安卓不用 |
| `crates/yanban-core/src/diagnostics.rs` | 224 | B 未转换需Go重写 | ⚠安卓牵连 | 诊断包缺 |
| `crates/yanban-core/src/documents.rs` | 86 | A 已有等价可删 | — | wails_documents/pdf_cjk/chat_docx |
| `crates/yanban-core/src/ecosystem.rs` | 854 | A 已有等价可删 | ⚠安卓牵连 | re-export，wails_ecosystem |
| `crates/yanban-core/src/ecosystem_store.rs` | 232 | A 已有等价可删 | ⚠安卓牵连 | wails_ecosystem/store |
| `crates/yanban-core/src/expert_catalog.rs` | 96 | A 已有等价可删 | ⚠安卓牵连 | wails_experts/skills_catalog |
| `crates/yanban-core/src/expert_remote.rs` | 85 | A 已有等价可删 | ⚠安卓牵连 | wails_expert_remote |
| `crates/yanban-core/src/experts.rs` | 212 | A 已有等价可删 | ⚠安卓牵连 | wails_experts |
| `crates/yanban-core/src/extension_bridge.rs` | 386 | B 未转换需Go重写 | — | 浏览器扩展心跳桥缺 |
| `crates/yanban-core/src/generation.rs` | 161 | A 已有等价可删 | ⚠安卓牵连 | wails_chat_stream/model_stream |
| `crates/yanban-core/src/knowledge.rs` | 419 | A 已有等价可删 | ⚠安卓牵连 | wails_knowledge* |
| `crates/yanban-core/src/knowledge_store.rs` | 2049 | A 已有等价可删 | ⚠安卓牵连 | wails_knowledge/local/import/office |
| `crates/yanban-core/src/lib.rs` | 173 | A 已有等价可删 | ⚠安卓牵连 | wails_version/main |
| `crates/yanban-core/src/local_agent.rs` | 1772 | A 已有等价可删 | ⚠安卓牵连 | wails_cli_probe/provider（部分） |
| `crates/yanban-core/src/local_experts.rs` | 1113 | A 已有等价可删 | ⚠安卓牵连 | wails_experts/ecosystem_custom（部分） |
| `crates/yanban-core/src/local_model.rs` | 1649 | B 未转换需Go重写 | — | llama-server 下载/推理生命周期缺 |
| `crates/yanban-core/src/magpie.rs` | 672 | A 已有等价可删 | ⚠安卓牵连 | wails_magpie_* |
| `crates/yanban-core/src/mcp.rs` | 825 | A 已有等价可删 | ⚠安卓牵连 | wails_local_mcp/connector_tools |
| `crates/yanban-core/src/memory_sync.rs` | 276 | A 已有等价可删 | — | wails_room_memory/memory_http（部分） |
| `crates/yanban-core/src/mobile_sync.rs` | 462 | A 已有等价可删 | — | wails_mobile_sync |
| `crates/yanban-core/src/model_registry.rs` | 637 | A 已有等价可删 | ⚠安卓牵连 | wails_model_hub/model_list/model |
| `crates/yanban-core/src/muse.rs` | 227 | A 已有等价可删 | ⚠安卓牵连 | wails_room_*（部分，loopback协议未全等） |
| `crates/yanban-core/src/onnx_embed.rs` | 167 | B 未转换需Go重写 | — | ONNX 神经嵌入缺（knowledge_vectors 为字符向量/语义层） |
| `crates/yanban-core/src/orchestration.rs` | 2421 | B 部分重写（夜里三轮） | ⚠安卓牵连 | wails_orch_worktree.go：worktree 隔离/合并/收集/checkpoint/计划校验已移植；supervisor 调度、CLI/model 执行、专家选择、汇总未移植 |
| `crates/yanban-core/src/permission.rs` | 1168 | A 已有等价可删 | ⚠安卓牵连 | wails_permission |
| `crates/yanban-core/src/personal.rs` | 351 | B 未转换需Go重写 | — | 个性化上下文组装缺 |
| `crates/yanban-core/src/platform_settings.rs` | 143 | B 未转换需Go重写 | ⚠安卓牵连 | 自启动/防休眠/锁屏检测缺 |
| `crates/yanban-core/src/plugins.rs` | 202 | B 未转换需Go重写 | — | 插件注册表缺 |
| `crates/yanban-core/src/productivity.rs` | 963 | B 未转换需Go重写 | ⚠安卓牵连 | P1 生产力状态仅 schedule 部分 |
| `crates/yanban-core/src/prompt.rs` | 117 | B 未转换需Go重写 | — | 系统提示分层仅 ecosystem_custom 部分 |
| `crates/yanban-core/src/provider_icon.rs` | 895 | A 已有等价可删 | — | wails_provider_icon（109行 vs 895，部分） |
| `crates/yanban-core/src/provider_presets.rs` | 14 | A 已有等价可删 | ⚠安卓牵连 | wails_presets |
| `crates/yanban-core/src/recent.rs` | 168 | A 已有等价可删 | ⚠安卓牵连 | wails_ecosystem 内 recent（部分） |
| `crates/yanban-core/src/recommendations.rs` | 204 | B 未转换需Go重写 | — | 首页卡片/追问预测缺 |
| `crates/yanban-core/src/redaction.rs` | 1424 | A 已有等价可删 | ⚠安卓牵连 | wails_redact/privacy_guard |
| `crates/yanban-core/src/research.rs` | 24 | B 未转换需Go重写 | — | 来源记录/定位仅 knowledge 引用部分 |
| `crates/yanban-core/src/rules.rs` | 12 | A 已有等价可删 | ⚠安卓牵连 | wails_ecc_rules（部分） |
| `crates/yanban-core/src/session.rs` | 351 | A 已有等价可删 | ⚠安卓牵连 | re-export，wails_store |
| `crates/yanban-core/src/session_store.rs` | 2349 | A 已有等价可删 | ⚠安卓牵连 | wails_store/chat_stream_log |
| `crates/yanban-core/src/settings.rs` | 596 | A 已有等价可删 | ⚠安卓牵连 | wails_store/onboarding（部分） |
| `crates/yanban-core/src/skill_market.rs` | 337 | A 已有等价可删 | ⚠安卓牵连 | wails_skill_market |
| `crates/yanban-core/src/skill_store.rs` | 264 | A 已有等价可删 | ⚠安卓牵连 | wails_skill_store/skill_import |
| `crates/yanban-core/src/skills.rs` | 138 | A 已有等价可删 | ⚠安卓牵连 | wails_skills_catalog/skill_fs |
| `crates/yanban-core/src/task20.rs` | 607 | A 已有等价可删 | ⚠安卓牵连 | wails_schedule/project_roles/knowledge_vectors/delegation |
| `crates/yanban-core/src/task21.rs` | 1061 | B 未转换需Go重写 | ⚠安卓牵连 | 断点/备用通道/看门狗/快照回滚仅 durable/backup 部分 |
| `crates/yanban-core/src/task6.rs` | 870 | A 已有等价可删 | ⚠安卓牵连 | wails_projects/store/backup/memory_http |
| `crates/yanban-core/src/teams.rs` | 79 | A 已有等价可删 | ⚠安卓牵连 | wails_team_start/project_roles |
| `crates/yanban-core/src/tool_loop.rs` | 92 | A 已有等价可删 | ⚠安卓牵连 | wails_connector_tools（部分） |
| `crates/yanban-core/src/transfer.rs` | 526 | A 已有等价可删 | — | wails_backup |
| `crates/yanban-core/src/usage.rs` | 1451 | A 已有等价可删 | ⚠安卓牵连 | wails_usage/magpie_quota |
| `crates/yanban-core/src/usage_store.rs` | 481 | A 已有等价可删 | ⚠安卓牵连 | wails_usage/call_ledger |
| `crates/yanban-core/src/usage_tests.rs` | 361 | A 已有等价可删 | — | wails_usage_test 等 Go 测试 |
| `crates/yanban-core/src/usage_upload.rs` | 210 | B 未转换需Go重写 | — | 用量 CloudBase 上行缺 |
| `crates/yanban-core/src/vision.rs` | 13 | A 已有等价可删 | ⚠安卓牵连 | wails_chat_attachment（部分） |
| `crates/yanban-core/src/voice_model.rs` | 493 | A 已有等价可删 | — | wails_voice_pack/voice_pack_local（部分） |
| `crates/yanban-core/src/wechat_sync.rs` | 597 | B 未转换需Go重写 | — | 微信云同步仅 mobile_sync/mini 部分 |
| `crates/yanban-core/src/ws.rs` | 375 | A 已有等价可删 | — | wails_browser_ego 内 WebSocket（部分） |

## 2. crates/yanban-core/src 子目录（bin/pairing/update/local_experts）（25 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `crates/yanban-core/src/bin/agency_convert.rs` | 19 | B 未转换需Go重写 | — | 专家包转换工具缺 |
| `crates/yanban-core/src/bin/p0_probe.rs` | 9 | A 已有等价可删 | — | 验收探针，可删 |
| `crates/yanban-core/src/bin/yanban-device.rs` | 64 | B 未转换需Go重写 | — | Noise 配对测试客户端缺 |
| `crates/yanban-core/src/bin/yanban-mcp.rs` | 3 | A 已有等价可删 | — | wails_local_mcp |
| `crates/yanban-core/src/bin/yanban-patch.rs` | 52 | B 已重写待删（夜里三轮） | — | wails_update_patch_make.go + 桌面 `yanban-patch` 子命令已接线；tools/verify-145/146 仍引用 target/release/yanban-patch.exe，改脚本后可删 |
| `crates/yanban-core/src/bin/yanban-relay.rs` | 15 | B 已重写待删（夜里三轮） | — | wails_pairing_relay.go servePairingRelay；无独立 Go 中继二进制入口，部署形态定版后删 |
| `crates/yanban-core/src/bin/yanban-update.rs` | 467 | B 未转换需Go重写 | — | 发布签名/serve-local 缺（update_online 为客户端） |
| `crates/yanban-core/src/local_experts/tests.rs` | 175 | A 已有等价可删 | — | 随 local_experts，Go 测试替代 |
| `crates/yanban-core/src/pairing/cloud.rs` | 369 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_cloud.go 信箱客户端+Noise connect 已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/control.rs` | 200 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_device.go 校验/组装层已移植，执行经回调待装配；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/device.rs` | 435 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_device.go 设备 Host+本机/中继配对已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/mcp.rs` | 26 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_host.go pairingMCPTools 已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/mod.rs` | 920 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_host.go Host 状态机已移植，未装配进 main（与 room 控制器分工待定）；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/relay.rs` | 113 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_relay.go 已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/tests.rs` | 677 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_night3_rustgo_test.go 覆盖配对全链路；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/vault.rs` | 102 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_host.go FileVault/DPAPI 已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/wire.rs` | 114 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_noise.go Noise NNpsk0+ChaChaPoly 已移植（RFC8439 向量锁定）；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/pairing/wss.rs` | 487 | B 已重写待删（夜里三轮） | ⚠安卓牵连 | wails_pairing_wss.go 已移植；安卓仍引用 pairing_ipc，删前须安卓去留定版 |
| `crates/yanban-core/src/update/auto.rs` | 2153 | A 已有等价可删 | ⚠安卓牵连 | wails_update_online |
| `crates/yanban-core/src/update/client.rs` | 628 | B 未转换需Go重写 | ⚠安卓牵连 | 旧签名通道客户端仅部分 |
| `crates/yanban-core/src/update/gate.rs` | 56 | A 已有等价可删 | ⚠安卓牵连 | wails_update_activation/manifest |
| `crates/yanban-core/src/update/install.rs` | 377 | A 已有等价可删 | ⚠安卓牵连 | wails_update_install |
| `crates/yanban-core/src/update/mod.rs` | 18 | A 已有等价可删 | ⚠安卓牵连 | wails_update_manifest |
| `crates/yanban-core/src/update/protocol.rs` | 458 | B 已重写并接线（夜里三轮） | ⚠安卓牵连 | wails_update_protocol.go + wails_update_wire.go 已接进在线更新检查（生产信任根验签、篡改不降级）；安卓 update/ 去留定版后删 |
| `crates/yanban-core/src/update/verify.rs` | 370 | B 未转换需Go重写 | ⚠安卓牵连 | 发布验证 runner 缺 |

## 3. crates/yanban-core build/examples/tests（37 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `crates/yanban-core/build.rs` | 30 | B 未转换需Go重写 | ⚠安卓牵连 | 专家数据打包，Go 侧 embed/下载路径未等价 |
| `crates/yanban-core/examples/connector_probe.rs` | 68 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/download_probe.rs` | 28 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/local_agent_probe.rs` | 18 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/local_model_probe.rs` | 51 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/onnx_embed_probe.rs` | 38 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/perf_probe.rs` | 133 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/relay_probe.rs` | 137 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/task12_seed_conflict.rs` | 34 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/task20_probe.rs` | 80 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/task21_meta_seed.rs` | 11 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/task21_probe.rs` | 123 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/update_probe.rs` | 53 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/examples/usage_probe.rs` | 20 | A 已有等价可删 | — | 探针/验收辅助，非产品；Go 测试替代，可删 |
| `crates/yanban-core/tests/agency.rs` | 34 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/auto_real.rs` | 22 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/catalog.rs` | 450 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/connectors.rs` | 419 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/connectors_http.rs` | 9 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/contract.rs` | 162 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/experts_query.rs` | 64 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/experts_teams.rs` | 98 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/generation.rs` | 50 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/item5_drill.rs` | 262 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/item5_rollback_binding.rs` | 120 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/live_gateway.rs` | 208 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/magpie_live.rs` | 36 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/magpie_registry_live.rs` | 81 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/online_local.rs` | 141 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/orchestration.rs` | 414 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/p0.rs` | 19 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/p1.rs` | 502 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/skills.rs` | 55 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/update.rs` | 460 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/update_http.rs` | 362 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/usage_live.rs` | 78 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |
| `crates/yanban-core/tests/wechat_sync.rs` | 280 | C 移动端保留不动 | 安卓本体/共享 | core 回归测试，随安卓 core 保留 |

## 4. apps/yanban-desktop Tauri IPC（src/*.rs + build.rs）（41 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `apps/yanban-desktop/build.rs` | 8 | A 已有等价可删 | — | Go syso 资源（tools_make_syso.py/resource_windows_amd64.syso） |
| `apps/yanban-desktop/src/agents.rs` | 1210 | C 移动端保留不动 | 安卓本体/共享 | Go: delegation/project_bots |
| `apps/yanban-desktop/src/artifacts_ipc.rs` | 822 | A 已有等价可删 | — | wails_artifacts |
| `apps/yanban-desktop/src/assistant.rs` | 311 | C 移动端保留不动 | 安卓本体/共享 | Go: collab/room_* 部分 |
| `apps/yanban-desktop/src/auth_ipc.rs` | 1079 | A 已有等价可删 | — | wails_mini_qr/wechat_email/onboarding/mini_profile（部分） |
| `apps/yanban-desktop/src/browser_ipc.rs` | 1317 | A 已有等价可删 | — | wails_browser/browser_ego |
| `apps/yanban-desktop/src/catalog_ipc.rs` | 299 | C 移动端保留不动 | 安卓本体/共享 | Go 仅部分 |
| `apps/yanban-desktop/src/connectors_ipc.rs` | 270 | C 移动端保留不动 | 安卓本体/共享 | Go: connectors* |
| `apps/yanban-desktop/src/control_native.rs` | 589 | A 已有等价可删 | — | wails_control/desktop_control |
| `apps/yanban-desktop/src/control_stream.rs` | 973 | A 已有等价可删 | — | framestream/main.go + wails_control（独立模块） |
| `apps/yanban-desktop/src/credentials.rs` | 189 | A 已有等价可删 | — | wails_provider_windows/connector_store |
| `apps/yanban-desktop/src/custom_provider_ipc.rs` | 388 | A 已有等价可删 | — | wails_provider_fetch/presets/connector_custom |
| `apps/yanban-desktop/src/device_ipc.rs` | 166 | B 未转换需Go重写 | — | 设备页后端缺 |
| `apps/yanban-desktop/src/ecosystem.rs` | 3 | A 已有等价可删 | — | re-export，wails_ecosystem |
| `apps/yanban-desktop/src/experts_ipc.rs` | 215 | C 移动端保留不动 | 安卓本体/共享 | Go: experts |
| `apps/yanban-desktop/src/generation_ipc.rs` | 15 | C 移动端保留不动 | 安卓本体/共享 | Go: chat_stream/model_stream |
| `apps/yanban-desktop/src/knowledge_ipc.rs` | 624 | A 已有等价可删 | — | wails_knowledge* |
| `apps/yanban-desktop/src/magpie.rs` | 294 | C 移动端保留不动 | 安卓本体/共享 | wails_magpie_* |
| `apps/yanban-desktop/src/main.rs` | 1477 | A 已有等价可删 | — | wails_main |
| `apps/yanban-desktop/src/mobile_bridge.rs` | 841 | A 已有等价可删 | — | wails_mobile_sync |
| `apps/yanban-desktop/src/models_ipc.rs` | 437 | C 移动端保留不动 | 安卓本体/共享 | Go: model_hub/list |
| `apps/yanban-desktop/src/muse.rs` | 751 | C 移动端保留不动 | 安卓本体/共享 | wails_room_*（部分，loopback协议未全等） |
| `apps/yanban-desktop/src/orchestration_ipc.rs` | 494 | B 未转换需Go重写 | — | worktree 编排 IPC 缺 |
| `apps/yanban-desktop/src/pairing_ipc.rs` | 579 | C 移动端保留不动 | 安卓本体/共享 | Go 无 Noise 配对 |
| `apps/yanban-desktop/src/permission_ipc.rs` | 86 | A 已有等价可删 | — | wails_permission |
| `apps/yanban-desktop/src/plugins_ipc.rs` | 81 | B 未转换需Go重写 | — | 插件 IPC 缺 |
| `apps/yanban-desktop/src/productivity_ipc.rs` | 628 | C 移动端保留不动 | 安卓本体/共享 | Go 仅 schedule 部分 |
| `apps/yanban-desktop/src/providers_ipc.rs` | 465 | C 移动端保留不动 | 安卓本体/共享 | Go: provider_fetch/presets |
| `apps/yanban-desktop/src/redaction_ipc.rs` | 68 | A 已有等价可删 | — | wails_redact |
| `apps/yanban-desktop/src/session.rs` | 3 | A 已有等价可删 | — | re-export，wails_store |
| `apps/yanban-desktop/src/skills_ipc.rs` | 117 | C 移动端保留不动 | 安卓本体/共享 | Go: skill_* |
| `apps/yanban-desktop/src/task16_ipc.rs` | 1065 | B 未转换需Go重写 | — | 通用/个人/数据选项散落 store/backup，未成型 |
| `apps/yanban-desktop/src/task17_ipc.rs` | 296 | B 未转换需Go重写 | — | 个性化/推荐 IPC 缺 |
| `apps/yanban-desktop/src/task18_ipc.rs` | 1515 | A 已有等价可删 | — | wails_control/voice/desktop_actions（部分） |
| `apps/yanban-desktop/src/task20_ipc.rs` | 157 | A 已有等价可删 | — | wails_schedule/project_roles/delegation |
| `apps/yanban-desktop/src/task21_ipc.rs` | 259 | B 未转换需Go重写 | — | 可靠性/记忆三层/token 明细仅部分 |
| `apps/yanban-desktop/src/task6_ipc.rs` | 321 | A 已有等价可删 | — | wails_projects/store/backup |
| `apps/yanban-desktop/src/updates.rs` | 985 | C 移动端保留不动 | 安卓本体/共享 | Go: update_online/install |
| `apps/yanban-desktop/src/usage_ipc.rs` | 87 | C 移动端保留不动 | 安卓本体/共享 | Go: usage |
| `apps/yanban-desktop/src/voice_engine.rs` | 344 | B 未转换需Go重写 | — | VoxCPM2 voxcpm2-cli 引擎缺，voice_pack_local 部分 |
| `apps/yanban-desktop/src/workbench_ipc.rs` | 39 | C 移动端保留不动 | 安卓本体/共享 | Go 仅 documents/knowledge 部分 |

## 5. apps/yanban-mobile（安卓）（5 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `apps/yanban-mobile/src-tauri/build.rs` | 11 | C 移动端保留不动 | 安卓本体/共享 | 安卓壳本体，不动 |
| `apps/yanban-mobile/src-tauri/src/credentials.rs` | 142 | C 移动端保留不动 | 安卓本体/共享 | 安卓壳本体，不动 |
| `apps/yanban-mobile/src-tauri/src/lib.rs` | 719 | C 移动端保留不动 | 安卓本体/共享 | 安卓壳本体，不动 |
| `apps/yanban-mobile/src-tauri/src/main.rs` | 5 | C 移动端保留不动 | 安卓本体/共享 | 安卓壳本体，不动 |
| `apps/yanban-mobile/src-tauri/src/update_android.rs` | 28 | C 移动端保留不动 | 安卓本体/共享 | 安卓壳本体，不动 |

## 6. setup / cli / tools（6 个）

| Rust 文件 | 行数 | 分类 | 安卓牵连 | Go 等价 / 缺口 |
|---|---:|---|---|---|
| `apps/yanban-cli/src/main.rs` | 60 | B 未转换需Go重写 | — | CLI 原型（status/experts/skills/demo），Go 无 CLI；可退役或重写 |
| `apps/yanban-setup/build.rs` | 130 | A 已有等价可删 | — | apps/yanban-desktop/installer/*.go（Go 安装器） |
| `apps/yanban-setup/src/install.rs` | 860 | A 已有等价可删 | — | apps/yanban-desktop/installer/*.go（Go 安装器） |
| `apps/yanban-setup/src/main.rs` | 17 | A 已有等价可删 | — | apps/yanban-desktop/installer/*.go（Go 安装器） |
| `apps/yanban-setup/src/wizard.rs` | 593 | A 已有等价可删 | — | apps/yanban-desktop/installer/*.go（Go 安装器） |
| `tools/llama-server-fixture.rs` | 76 | B 未转换需Go重写 | — | local_model 验收夹具，随 local_model 重写 |

## B 类重写优先级建议

1. **配对/中继整组**（pairing/ 10 + pairing_ipc 在 C + yanban-device/yanban-relay）：Noise+WSS+CloudBase 邮箱，Go 完全缺失，且安卓共用——先定安卓是否保留 Rust 配对，再决定 Go 重写范围。
2. **本地模型/嵌入**（local_model、onnx_embed、tools fixture）：llama-server 生命周期 + ONNX 推理，Go 知识库语义层不等价。
3. **编排**（orchestration + orchestration_ipc）：git worktree 多 agent 编排，Go project_bots 只有岗位/分工层。
4. **发布流水线**（yanban-patch、yanban-update、update/client|protocol|verify、core build.rs）：Go 只有更新客户端，补丁生成/签名发布/验证缺失。
5. **个性化与生产力**（personal、recommendations、task16/17_ipc、productivity、agent_page、analysis、research、prompt、builtin_packs、plugins、agent_shield、diagnostics、platform_settings、browser_store、extension_bridge、device/device_ipc、custom_protocol、catalog、usage_upload、wechat_sync、task21/task21_ipc、voice_engine）：单点功能，逐个确认保留或退役后重写。
6. **yanban-cli**：原型 CLI，Go 无对应；建议直接退役而非重写。

## 删除顺序建议（未执行）

1. 先删 A 类无安卓牵连部分（桌面 Tauri IPC 非共享件、setup、examples 探针、桌面专用 core 模块）。
2. 给 yanban-core 做安卓门控/拆分后，再删 A 类 ⚠ 部分。
3. B 类逐组 Go 重写并验收后删对应 Rust；C 类（安卓壳+16 共享 IPC+core 测试）保留不动，直到安卓端另行决策。


## 夜里第三轮进展（2026-12-28，报告 NIGHT3-RUSTGO-20261228.md）

- pairing 整组（10 文件）+ device.rs + yanban-relay 已 Go 重写并带测试；Host 未装配进 main（与现有 room 配对控制器共用云信箱路由，分工待定），qr 为 null（Go 无 QR 编码器）。
- orchestration worktree 隔离层已移植；supervisor/CLI/model 执行/专家选择/汇总未移植。
- update/protocol 已接线在线更新检查；yanban-patch 已接桌面子命令。
- 本轮未删任何 Rust：pairing/orchestration/update 均 ⚠安卓牵连；yanban-patch 被 tools/verify 脚本引用；device.rs 仍在 lib.rs pub mod 声明中。

## 第四轮进展（2026-12-28 上午，报告 NIGHT4-RUSTGO-20261228.md）

- B 类剩余全组 Go 重写并接线：local_model/onnx、custom_protocol/catalog（含五协议聊天主路径）、browser_store/extension_bridge/builtin_packs/agent_shield/diagnostics/platform_settings、personal/recommendations/prompt/research/analysis/agent_page/productivity、plugins/device_ipc/voice_engine、usage_upload/wechat_sync/task21、update client/verify/yanban-update/agency_convert/yanban-device/yanban-cli/build.rs、orchestration 调度执行 IPC。
- follow 推荐真生成、personal 注入聊天、coding directive 条件注入已接。
- 新测试 119 项真跑 PASS，各组 Windows vet exit 0。Rust 仍 176 个未删，待安卓去留与删除顺序定版。
