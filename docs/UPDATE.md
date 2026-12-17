# 研伴在线升级操作手册（UPDATE · 1.2.0）

> 面向维护者与本地演练。核心逻辑在 `crates/yanban-core/src/update/`，CLI 在 `yanban-update`（`cargo build -p yanban-core --bin yanban-update`）。
> 安全边界：正式通道只接受经 Ed25519 清单签名 + Muse 四项证明 + 独立 SSH 隧道证明 + SHA-256 的候选；`gate::publish` 是唯一写入口，无 `--force/--skip`。

## 0. 1.2.0 关键变更（对照 1.1.x）
- **单源官方通道**：客户端只请求唯一官方 endpoint `PRODUCTION_UPDATE_ENDPOINT`，**删除镜像（gh-proxy）/GitHub API 回退/300·800ms 多路重试**；一次请求、一次下载尝试（保留 Range 断点续传）；失败即返回，下一小时/自动周期再生。
- **失败提示「一句话 + 日志」**：`Status.error` 只给用户一句可读消息（见 §11.3 映射），详细原因（时间戳 + URL + HTTP 码 + 底层错误）写入 `updates-v1/update.log`。
- **发布资产 = setup.exe 为 Windows 构件**：`manifest.artifacts.windows.url` 指向 `yanban-<ver>-setup.exe`（sha/签名绑定 setup.exe）；`yanban-desktop.exe` 仅作 setup 内嵌 payload + verify 探针，**不再作为发布资产**。
- **客户端安装**：Windows `install_update` 对下载并校验过的 **setup.exe 执行静默安装**（`--silent --no-launch`，安装到当前 exe 所在目录），不再用 desktop.exe 自替换；重启后确认新版本。
- **Release 固定 4 类资产**：`yanban-<ver>-setup.exe`、`yanban-<ver>.apk`、`SHA256SUMS.txt`、`update-stable.json`。

## 1. 术语与文件
- `candidate.json`：`Signed<Manifest>`（清单+release 签名），environment 为 `local-test` 或 `production`。
- `ssh-challenge.json`：本次候选的新鲜 SSH 挑战（绑定候选 windows sha256 = setup.exe）。
- `ssh-attestation.json`：外部 SSH 验证器对挑战的签名证明（`SshAttestation`）。
- `proof.json` / `release.json`：Muse 四项证明 / 完整 `Release`（manifest+proof）。
- `update-stable.json`：正式发布的 `Release` JSON（通常即 `release.json`，上传到 GitHub Release）。
- `SHA256SUMS.txt`：发布二进制（setup + apk）+ 清单的校验和清单。

## 2. 密钥与信任根（只记位置、不读出不提交私钥）
`init-local <ROOT>` 生成 `release.key`（清单/构件签名）、`muse.key`（Muse 证明）、`ssh.key`（独立 SSH 验证）、`trust.json`（三个公钥）、`client.json`（本地测试用 Config）。真实生产应使用仓库外的生产密钥目录（`$PROD_KEYS`），私钥仅备份位置、不入库、不打印。

## 3. 本地演练（local-test，回环 HTTP）
```bash
DRILL=target/acceptance/item5; PORT=3481
BIN=target/debug/yanban-update
$BIN init-local "$DRILL/keys"
# windows 候选用 setup（local-test 只校验哈希）；Android 用任意小占位文件
$BIN candidate "$DRILL/keys" 1.0.3-t1 dist/yanban-1.0.3-setup.exe "$DRILL/placeholder.bin" "$DRILL/previous.exe"
$BIN serve-local "$DRILL/keys" 900 $PORT &        # 打印实际端口、写 publish.token/listen.port
```
说明：`candidate` 的 artifact URL 固定为 `http://127.0.0.1:3481/artifacts/{sha}`；如需自定义端口，自行调整清单 URL 或让 `serve-local` 用 3481。

## 4. 生产发布（production）
```bash
# 输入：版本、setup 安装器、内嵌 payload（desktop.exe，仅探针）、android APK、上一版回滚文件、说明、下载前缀、[min_compatible]
$BIN candidate-production "$PROD_KEYS" 1.2.0 \
  release-assets/yanban-1.2.0-setup.exe \
  release-assets/yanban-1.2.0.apk \
  release/dist/yanban-1.1.x-setup.exe \
  "修复…；新增…" "https://github.com/MrChen0210/yanban/releases/download/v1.2.0" 1.0.0
# → candidate.json（environment=production；windows.url = {prefix}/yanban-1.2.0-setup.exe，android.url = {prefix}/yanban-1.2.0.apk）+ SHA256SUMS.txt
$BIN ssh-challenge "$PROD_KEYS"
# 由独立外部 SSH 验证器对 ssh-challenge.json 出具并签名 ssh-attestation.json（生产必须外部出具，勿用本机 ssh.key 冒充）
$BIN verify "$PROD_KEYS" "http://127.0.0.1:3471" "$PROD_DATA/muse-v1/token" \
  release-assets/yanban-1.2.0-setup.exe \
  target/release/yanban-desktop.exe \
  release-assets/yanban-1.2.0.apk \
  release/dist/yanban-1.1.x-setup.exe "$PROD_DATA"
# verify 参数：<setup> <payload> <apk> <rollback> <data>
#   setup   = 发布的安装器（hash 绑定 manifest.windows）
#   payload = setup 内嵌的 yanban-desktop.exe（仅用于启动 Muse 探针，不发布）
# 证据 connectivity 同时记录 installer_sha256 与 payload_sha256。
# 校验四项通过后，release.json 即正式 update-stable.json
cp "$PROD_KEYS/release.json" release-assets/update-stable.json
```
随后把 4 类资产上传到对应 GitHub Release（tag `v1.2.0`）。客户端默认端点 `https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json` 即指向最新。

> `verify` 需要一个**正在运行的 headless 候选 app**（用 setup 内嵌的 payload 运行，`YANBAN_HEADLESS_VERIFY=1` 启动，Muse HTTP 在回环端口可用）+ 本机 token 与 data 目录；这是真实 Muse 四项探针的前提。

## 5. 发布脚本（`tools/release/`，设计 §8.4/§13.2）
- `build-windows.ps1 -Version <ver>`：`cargo build -p yanban-desktop --release`（payload）→ 以 `YANBAN_DESKTOP_PAYLOAD`/`YANBAN_SETUP_VERSION` 构建 setup → 仅拷贝 `release-assets/yanban-<ver>-setup.exe`。输出 `$Setup` 与 `$Payload`（payload 只给 verify，不上传）。
- `build-android.ps1 -Version <ver>`：优先 `npx --yes @tauri-apps/cli@2.13.1 android build --apk -t aarch64 armv7`（无 `cargo tauri` 子命令，仅无 npx 时回退；便携 SDK=`<repo 父目录>/tools/android`）→ `release-assets/yanban-<ver>.apk`（universal，arm64-v8a + armeabi-v7a）。
- `make-manifest.ps1`：`candidate-production`（windows=setup.exe）→ `ssh-challenge` →（外部）`ssh-attestation` → `verify`（setup + payload + apk）→ `release.json` 复制为 `update-stable.json` → 生成 `SHA256SUMS.txt`。缺少外部 SSH 证明 / Muse token / data 时只完成候选+挑战并打印本机 verify 命令（CI 诚实边界）。
- `publish.ps1 -Version <ver>`：`gh release create v<ver>` 上传 4 类资产，并拒绝任何 `*-desktop.exe` 资产。

## 6. `ssh-attestation` 命令的诚实边界
`ssh-attestation` 用 `<ROOT>/ssh.key` 为 `ssh-challenge.json` 生成 `SshAttestation`（字段与实际远端验证一致）。**它只适用于本地演练或确有该 SSH 私钥的外部验证器**。生产中该证明必须由独立的 SSH 验证链出具，本命令不得用于冒充外部验证。

## 7. 客户端流程与回滚
- 自动检查（启动 + 每小时）→ 发现新版本自动下载（单源、单次尝试、Range 续传）→ 校验（SHA-256 + Ed25519）→ `pending_restart`：界面提示「已下载校验完成，悬停可重启安装」。
- `install_update`：**运行/排队任务未完成不得重启**；Windows 将校验过的 setup.exe 以 `--update`（就地覆盖）静默安装到当前 exe 所在目录（`--silent --no-launch --update`，临时文件原子替换、失败保留旧版、不重建已有快捷方式、复用原卸载注册表项）；位于 Program Files 时用 `--all-users`（setup 自行 UAC），用户目录用 `--current-user`；随后退出以便替换可执行文件，下次启动确认新版本并 `Complete`。Android 调系统安装器（用户点确认）。
- 失败提示：UI 只显示 `Status.error`（一句话，如「无法连接更新服务器，请检查网络」「检查更新超时，请稍后重试」「下载文件校验失败，已删除重下」）；完整原因见 `updates-v1/update.log`。
- setup↔payload 绑定为**已知诚实边界**：客户端能密码学校验 setup.exe 的 sha/签名（=manifest.windows），但无法在密码学上证明「setup 内嵌的就是该 payload」；靠发布流程纪律 + 证据同时记录两 sha。

## 8. 本地校验与门控测试
- `cargo test -p yanban-core --lib update::`：签名分离、门控拒绝、回滚恢复、生产 preset 兼容（含 windows=setup.exe 清单通过 `validate_manifest`）、错误一句话映射与 `update.log` 落盘。
- `cargo test -p yanban-core --test update_http`：单源下载 + Range 续传（跨多次尝试）+ 篡改拒绝 + 错误一句话且日志含 detail。
- `cargo test -p yanban-core --test item5_drill`：CLI 生成（local-test/production）→ 发布 → `client.json` 驱动 `Updater::check/download`。
