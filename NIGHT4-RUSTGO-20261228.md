# 第四轮：B 类剩余 Rust→Go 重写接线（2026-12-28 上午，主人定继续移植）

底版 v1.3.27 + 夜里一至三轮未提交改动。未发布、未推 GitHub、未同步服务器、未删 Rust（安卓牵连/删除顺序未定版，见 RUST-GO-MAP）。

## 八组重写（B 类剩余全覆盖）

1. **local_model/onnx/fixture**：`wails_local_model.go`+`wails_local_model_http.go`（llama-server 下载断点续传/SHA/生命周期/predict，`/migration/local-model`）、`wails_onnx_embed.go`（纯 Go ONNX 运行时约 40 算子 + WordPiece/CJK tokenizer，知识库优先神经嵌入失败回退标注）、`wails_llama_fixture.go`。19 测试 PASS。缺口：量化/融合算子与 external data 未实现（按名报错回退 TF-IDF）；真 BGE 模型/真 GGUF 未验。
2. **custom_protocol/catalog**：`wails_custom_protocol.go`（五协议目录/chat 流式非流式/工具/图片/思考/探测/余额）、`wails_catalog_dl.go`（清单校验/许可过滤/断点下载/SHA/注入专家技能连接器）。12 测试 PASS。收尾已接聊天主路径（见下）。
3. **平台六件**：browser_store（同 schema SQLite+真下载）、extension_bridge（回环 WS 心跳/DPAPI 配置/无黑框安装）、builtin_packs（27 包）、agent_shield（安装前扫描已接技能/连接器保存）、diagnostics（脱敏 zip）、platform_settings（自启动/防休眠/锁屏，Windows 分文件）。7 测试 PASS。缺口：扩展桥/浏览器 store 前端 UI 未接（后端动作齐）；防休眠调用点待编排统一接。
4. **个性化七件**：personal/prompt/recommendations/agent_page（`wails_personal_ctx.go`）、research/analysis（`wails_personal_research.go`，SSRF 防护+Crossref/Bing+PDF 页定位+CSV SVG）、productivity 全量（`wails_personal_productivity.go`）。34 action 接 ecosystem 权限门。16 测试 PASS。
5. **plugins/device_ipc/voice_engine**：插件注册表+ZIP 校验+真装卸技能、设备页后端接 pairing_device、VoxCPM2 引擎+WSOLA 变速+通话真走。18 测试 PASS。缺口：VoxCPM2 模型下载生命周期未移植（状态只读子集）；device_command 执行回调未接桌面任务系统（如实报错）。
6. **usage_upload/wechat_sync/task21**：用量上行离线队列、微信加密信封同步（账号原文不落盘）、task21 全量（断点/备用通道/快照回滚/看门狗/记忆三层/token 明细，同库同表）。8 测试 PASS。缺口：微信云端 Rust 本身只有 mock，生产 sync 如实报错；orchestration 断点恢复未接 task21 表。
7. **发布流水线余部**：update/client 全量、update/verify、yanban-update 全命令+gate、agency_convert、yanban-device、yanban-cli、build.rs 专家打包等价（子命令 `yanban-expert-pack`，未 embed 4.9MiB 避免双份漂移）。10 测试 PASS。
8. **orchestration 调度/执行/IPC**：supervisor DAG 调度、CLI 参数拼装（codex/opencode/claude/antigravity）、model agent parse_model_writes、专家选择、IPC action 同名接通。12 测试 PASS。缺口：agency 全量专家包未打包（候选池为内置+缓存）；task21 断点表登记未接。

## 收尾两条接线

- **五协议聊天主路径**：protocol 落盘（旧配置默认 OpenAI、未知 fail-closed），compatibleModel 按协议分发 cpChat，chatRich 富入口图片/工具不丢，思考等级按协议真档位。5 测试 PASS。缺口：主聊天 UI 无图片/工具输入面；provider 保存 https-only。
- **follow/personal/directive 注入**：follow_recommend_generate 接本地模型真生成（未就绪如实 unavailable）、personal context 注入聊天主链（共享记忆去重只注一次）、coding directive 仅代码轮条件注入（剔 ecc-* 防后门）。12 测试 PASS。缺口：directive 代码轮 65,837 字符体量待主人定裁剪；模型 context_window 来源未接，personal 暂不截断。

## 验证汇总

- 各组 `GOOS=windows CGO_ENABLED=0 go vet .` exit 0；多数 `GOOS=windows go test -c` 编译通过。
- 新测试真跑（/tmp 剔 GUI 副本法）：19+12+7+16+18+8+10+12+5+12 = 119 项 PASS，相关旧测试回归 PASS。
- 未验：真机 GUI 逐页真点、真模型/真 Key/真 CloudBase/真微信、Windows 注册表/防休眠/锁屏/黑框、真 BGE/GGUF/VoxCPM2 推理、差分升级真链。没验的不说验过。

## Rust 删除状态

仍 176 个 .rs 未删：B 类代码已 Go 重写，但删除须先定安卓去留（⚠牵连）与 A 类门控/拆 crate 顺序（RUST-GO-MAP 删除顺序建议）。pairing Host 装配分工（与 room 控制器共用云信箱）仍待主人定。
