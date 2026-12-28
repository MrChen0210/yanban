# 第五轮：安卓全删 + A 类门控 + pairing 装配 + directive 裁剪（2026-12-28）

主人定「安卓的全部删掉」。未发布、未推 GitHub、未同步服务器。

## 删除
- `apps/yanban-mobile`（安卓壳+UI+gen/android）全删。
- 全部 Rust/Tauri：`crates/yanban-core`、`apps/yanban-cli`、`apps/yanban-setup`、`apps/yanban-desktop/src`+`build.rs`+`Cargo.toml`+`tauri.conf.json`+`capabilities`、根 `Cargo.toml`/`Cargo.lock`、`tools/llama-server-fixture.rs`。仓内 `.rs` 176→0。暂存删除 390 文件 / 约 97,001 行（含移动端非 Rust 文件）。
- 资产迁移不误删：专家包 `experts.json`+LICENSE → `apps/yanban-desktop/data/agency-agents-zh/`；签名清单夹具 → `apps/yanban-desktop/testdata/update-stable-v1.2.0.json`；引用同步（release 测试、night3 测试、`tools/build-catalog.js`）。
- `tools/sync-version.js` 改为只同步 Go `version.txt`；`.gitignore` 清安卓/Tauri 条目。
- 桌面 UI 安卓分支清零（app/compact/visual 的 Android UA 分支、Keystore 文案）；REA 的 JADX/Android APK 逆向功能保留（与安卓端无关）。

## 更新发布链 Windows 单构件
- 清单校验：必须含 windows；新清单只生成 windows；旧签名清单含 android 仍可验签读取（兼容），未知平台拒绝。
- `candidate`/`candidate-production`/`verify` 参数去掉 APK 位；stage/sign、SHA256SUMS、verify 候选哈希改 Windows；测试同步去 apk；`docs/UPDATE.md` 同步。
- 更新客户端 pending_system 完成逻辑去掉 android 条件（通用化）。

## pairing 装配
- 分工：room 控制器是助理接入产品路径，独占 `room-bindings.dpapi` 与其 route/box；`pairingHost` 只恢复旧 Rust 绑定（`pairing-v1/binding.bin（旧 Rust 路径）` 分文件、旧绑定自身 box，不与 room 抢帧），不发新邀请。
- `wails_pairing_assembly.go`：`startLegacyPairingHost` 在 main 装配启动，handler 与 room 同一套分发（status/list_actions/action/collab/windows/tasks/ecosystem）；无旧绑定空转不占信箱。新增装配测试。

## directive 裁剪
- 自动注入从 65,837 字符全文改为蒸馏核心（Ponytail+verification）+ 按意图最多 2 段（bug→debugging+TDD、设计→brainstorming+plans、review、并行等），硬上限 8,000 rune，超限整段丢弃不截中间。
- 全文保留在 `builtin_packs/skills.json`，显式选技能/HTTP directive 仍可取；停用政策、已选去重、ECC 去重、注入顺序不变。测试加预算与意图选段断言。

## 验证
- `GOOS=windows CGO_ENABLED=0 go vet .` exit 0；Windows 测试二进制编译通过；桌面 exe 交叉构建通过（44MB）；改动 JS `node --check` 通过；`node tools/sync-version.js` 通过。
- 未验：Windows 真机 `go test` 实跑（本机 Linux 无 gtk/Windows 运行时，测试只编译未运行）、真机 GUI、真 CloudBase 配对、旧绑定真恢复、差分升级真链。没验的不说验过。

## 残留（如实）
- `tools/` 历史 verify 脚本仍有引用 cargo/yanban-mobile 的旧验收脚本（task 系列），已随 Rust/安卓作废，未逐个删改；`release/secret-scan.txt` 等历史报告含旧路径。
- docs/ASSISTANTS.md、PAIRING.md 仍有 Android Keystore 旧述，未改。
