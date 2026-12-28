# 研伴在线升级操作手册（UPDATE）

> 面向维护者与本地演练。核心逻辑在 `apps/yanban-desktop/wails_update_*.go` / `wails_release_*.go`，CLI 为桌面程序子命令 `yanban-update`。安卓端已删除，新清单只含 Windows 构件（旧签名清单含 android 仍可验签读取）。
> 安全边界：正式通道只接受经 Ed25519 清单签名 + Muse 四项证明 + 独立 SSH 隧道证明 + SHA-256 的候选；`gate::publish` 是唯一写入口，无 `--force/--skip`。

## 1. 术语与文件
- `candidate.json`：`Signed<Manifest>`（清单+release 签名），environment 为 `local-test` 或 `production`。
- `ssh-challenge.json`：本次候选的新鲜 SSH 挑战（绑定候选 windows sha256）。
- `ssh-attestation.json`：外部 SSH 验证器对挑战的签名证明（`SshAttestation`）。
- `proof.json` / `release.json`：Muse 四项证明 / 完整 `Release`（manifest+proof）。
- `update-stable.json`：正式发布的 `Release` JSON（通常即 `release.json`，上传到 GitHub Release）。
- `SHA256SUMS.txt`：发布二进制 + 清单的校验和清单。

## 2. 密钥与信任根（只记位置、不读出不提交私钥）
`init-local <ROOT>` 生成 `release.key`（清单/构件签名）、`muse.key`（Muse 证明）、`ssh.key`（独立 SSH 验证）、`trust.json`（三个公钥）、`client.json`（本地测试用 Config）。真实生产应使用仓库外的生产密钥目录，私钥仅备份位置、不入库。

## 3. 本地演练（local-test，回环 HTTP）
```bash
DRILL=target/acceptance/item5; PORT=39481
BIN=target/debug/yanban-update
$BIN init-local "$DRILL/keys"
# 当前 debug 可执行文件作 windows 候选
$BIN candidate "$DRILL/keys" 1.0.3-t1 target/debug/yanban-desktop.exe "$DRILL/previous.exe"
$BIN serve-local "$DRILL/keys" 900 $PORT &        # 打印实际端口、写 publish.token/listen.port
$BIN ssh-challenge "$DRILL/keys"
$BIN ssh-attestation "$DRILL/keys" 203.0.113.7 42..(32字节hex) a4..(16字节hex)
# verify 需要运行中的候选 app 的 Muse 端点 + token 文件：
$BIN verify "$DRILL/keys" "http://127.0.0.1:3491" "$DATA/muse-v1/token" \
     target/debug/yanban-desktop.exe "$DRILL/previous.exe" "$DATA"
$BIN publish-local "$DRILL/keys" "$DRILL/keys/release.json"
# 客户端：YANBAN_UPDATE_CONFIG="$DRILL/keys/client.json" YANBAN_DATA_DIR="$DATA" 启动 yanban-desktop.exe
```
说明：`candidate` 的 artifact URL 固定为 `http://127.0.0.1:3481/artifacts/{sha}`；如需自定义端口，演练时让 `serve-local` 也用 3481，或自行调整清单 URL。

## 4. 生产发布（production）
```bash
# 输入：版本、windows 安装包/可执行、上一版回滚文件、更新说明、GitHub release 下载前缀、[min_compatible]
$BIN candidate-production "$PROD_KEYS" 1.0.3 \
  dist/yanban-1.0.3-setup.exe dist/previous.exe \
  "修复…；新增…" "https://github.com/MrChen0210/yanban/releases/download/v1.0.3" 1.0.0
# → candidate.json(environment=production，URL 指向 release 下载地址) + SHA256SUMS.txt
$BIN ssh-challenge "$PROD_KEYS"
# 由独立外部 SSH 验证器对 ssh-challenge.json 出具并签名 ssh-attestation.json（生产必须外部出具，勿用本机 ssh.key 冒充）
$BIN verify "$PROD_KEYS" "http://127.0.0.1:3471" "$PROD_DATA/muse-v1/token" \
  dist/yanban-1.0.3-setup.exe dist/previous.exe "$PROD_DATA"
# 校验四项通过后，release.json 即正式 update-stable.json
cp "$PROD_KEYS/release.json" update-stable.json
```
随后把 `yanban-1.0.3-setup.exe`、`update-stable.json`、`SHA256SUMS.txt` 上传到对应 GitHub Release（tag `v1.0.3`）。客户端默认端点 `https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json` 即指向最新。

## 5. `ssh-attestation` 命令的诚实边界
`ssh-attestation` 用 `<ROOT>/ssh.key` 为 `ssh-challenge.json` 生成 `SshAttestation`（字段与实际远端验证一致：peer_host 为非回环 IP、host_key_sha256、tunnel_id、challenge=nonce、window_readable/dispatch_verified）。**它只适用于本地演练或确有该 SSH 私钥的外部验证器**。生产中该证明必须由独立的 SSH 验证链出具，本命令不得用于冒充外部验证。

## 6. 客户端流程与回滚
- 自动检查（启动 + 每小时）→ 发现新版本自动下载（断点续传）→ 校验（SHA-256 + Ed25519）→ `pending_restart`：界面提示「已下载校验完成，悬停可重启安装」（无安装向导）。
- `install_update`：Windows 复制 helper 隐藏子进程自替换。
- 重启后 `runtime_check` 复核版本/散列/窗口/签名 200 无签名 401/真实派发；40 秒内无 `restart-ok.json` 则 `restore()` 回滚上一版并写 `rolled-back.json`，失败版本被持久拉黑。
- 数据回滚覆盖 `settings-v1/ecosystem-v1/channels-v1/session-v1/p1-v1/connectors-v1/skill-library-v1/references-v1.json`；`muse-v1`（配对）与 `updates-v1`（缓存）不在回滚集内，配对令牌/绑定在回滚时保留。

## 7. 本地校验与门控测试
- Windows 上 `go test -run 'TestRustGoRelease|TestUpdateProtocol|TestNight3SignedManifest' .`（apps/yanban-desktop）：签名分离、门控拒绝、回滚恢复、生产 preset 兼容、CLI 全链路演练。
