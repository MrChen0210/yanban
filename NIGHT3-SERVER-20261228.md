# NIGHT3 服务器全修报告（2026-12-28 08:17–08:33 CST）

云服务器 Windows（180.97.221.37），SSH 密钥登录。Clash TUN 全程未动、未断网（clash-verge / verge-mihomo 进程始终在跑，出站经 TUN 正常）。

## 1. Magpie 修复与真测

### 根因复核（与派活描述有出入，以实查为准）
- 派活说「Bun 1.5.0 下载卡 0 字节」。实查 app.log：下载 07:57:28 开始，**08:06:26 已下载完成（耗时 8m58s）**，落 `C:\Users\Administrator\.cache\magpie\bun\1.5.0\magpie-bun.exe`，`--version` = 1.5.0，SHA256 与现成 `D:\Magpie\bunx\bun-windows-x64\bun.exe` 完全一致（19C7F6A9…D0734E）。07:57–07:59 的 502 即下载未完成期间的真实报错，下载完成后 502 根因已消失，无需再种缓存/配代理。
- 另查出两个真隐患并已修：
  1. **插件 spec 死路径**：`~/.config/magpie/plugins.json` 里 zenfree 插件 spec 仍指已删的 `D:\yanban\magpie\zenfree\package`，plugin-loaded.json 记录 `no such plugin` 错误。改前靠缓存的 plugin-providers.json 撑着模型列表；重启后插件大概率加载失败。已备份原文件到 `D:\Magpie\backup-20261228\`（plugins.json.bak / plugin-providers.json.bak / plugin-loaded.json.bak），spec 改为 `D:\Magpie\zenfree\package`（无 BOM 写入；首轮用 PowerShell Set-Content -Encoding UTF8 写出 BOM 导致 Magpie 报 `plugins.json can't be read`、模型数变 0，已当场用无 BOM 重写修复）。
  2. **自启 Run 键死路径**：HKCU Run\magpie 原为 `"D:\yanban\magpie\magpie-full.exe" tray`（路径已不存在），改为 `"D:\Magpie\magpie-full.exe" tray`。计划任务 YanbanMagpie 本来就正确指向 `D:\Magpie\magpie-full.exe`，未动。
- **Bun 种子备份到 D 盘**：`D:\Magpie\bun-seed\1.5.0\magpie-bun.exe`（哈希同上，`--version` 1.5.0 已验）。以后 C 盘缓存被清，把它拷回 `~\.cache\magpie\bun\1.5.0\magpie-bun.exe` 即可免 9 分钟下载。

### 重启验证（真验）
- 杀旧进程（PID 28408）→ Start-ScheduledTask YanbanMagpie → 2 秒内 127.0.0.1:3425 重新监听（新 PID 38412，`D:\Magpie\magpie-full.exe`）。
- `GET /v1/models` = 200，9 个免费模型全在：big-pickle、mimo-v2.6-flash-free、deepseek-v4.1-flash-free、iceman-free、nemotron-3.5-super-vl-free、nemotron-3.5-lightning-free、hy4-flash-free、muse-ember-1.1-free、flint-v1.1-free。
- plugin-loaded.json 重启后无 error，spec=`D:\Magpie\zenfree\package`，provides=[opencode-zen-free]，6 个插件文件全加载。

### 真实对话真测：链路通，上游免费额度耗尽（未拿到成功回复，明说）
- 对 9 个免费模型逐个发 `POST /v1/chat/completions`（零费用）：首发 deepseek-v4.1-flash-free 1.14s 返回上游真实 **429 FreeUsageLimitError**（证明 Bun 插件宿主已真跑、请求真到 OpenCode Zen），其余 8 个被 Magpie 本地 quota 缓存秒拒（retry-after 至 09:18 CST）。
- 重启后再发 deepseek，0.7s 再次拿到上游原文：OpenCode Zen 免费层给「非 OpenCode 本体」的请求每日小额 allowance，用完 429 到 **00:00 UTC（= 次日 08:00 CST）**。即今日额度已耗尽，09:18 只是 Magpie 本地缓存的重试时间，过了也不会通，要等明日 08:00 CST 后再测。
- 历史证据链路本就是通的：usage.jsonl 共 86 条，66 条 status=200，最近成功 2026-12-27 15:26（big-pickle）。502 共 15 条（Bun 下载期），429 共 5 条。
- 结论：Magpie 本体已修好（Bun 就绪+插件路径+自启路径+重启验证全过）；**今日拿不到免费模型成功回复，原因是上游额度，不是本机故障**。未用任何付费 Key、未产生费用。明日 08:00 CST 后复测一条 deepseek 即可闭环。

## 2. 本地未提交改动同步到服务器 D:\yanban-1.3.27

- 服务器 `D:\yanban-1.3.27` 是无 .git 的导出副本；同步前已核对，未覆盖 D:\Magpie / D:\ClashVerge。
- 第一轮快照 08:20 CST：拷贝 46 文件（28 修改 + 18 新增）、删除 12 个已暂存删除的 Rust probe 文件；被覆盖/删除的 40 个原文件先备份到 `D:\yanban-backup-20261228-0820\`（保留相对路径）；同步后逐文件 SHA256 校验 46/46 一致，12 个删除文件确认不存在。
- 并行子任务在持续改本地，第二轮快照 08:22 CST 全量重同步：拷贝 58、删除 12，备份 `D:\yanban-backup-20261228-0822\`，SHA256 58/58 一致。
- 08:32 又增 2 个并行报告（NIGHT3-RUSTGO-20261228.md、NIGHT3-TASKBRIDGE-20261228.md），已单独 scp 同步。本报告写完后亦同步到服务器同名位置。
- 注意：08:22 快照之后并行任务若再改代码文件，服务器副本不含那些改动；构建结果对应 08:22 快照。

## 3. 服务器构建工具链（全装 D 盘）

- 原用户环境变量全是死路径（GOROOT/GOPATH/GOCACHE/GOMODCACHE/GOBIN 均指已删的 `D:\yanban\...`），已逐个改到 D:\Tools 下并写入用户环境：GOROOT=`D:\Tools\go`、GOPATH=`D:\Tools\gopath`、GOCACHE=`D:\Tools\gocache`、GOMODCACHE=`D:\Tools\gopath\pkg\mod`、GOBIN=`D:\Tools\gopath\bin`，PATH 追加 `D:\Tools\go\bin;D:\Tools\node;D:\Tools\gopath\bin`（原有 git 路径保留）。
- **Go 1.26.0**（按 go.mod `go 1.26.0`）：官方 zip 下到 `D:\Tools\go1.26.0.windows-amd64.zip` 解压至 `D:\Tools\go`，`go version` = go1.26.0 windows/amd64 已验。
- **Node v22.14.0 LTS**（桌面端无 package.json；cloudbase 两函数 engines 要求 node>=18）：zip 解压至 `D:\Tools\node`，node/npm 版本已验（v22.14.0 / 10.9.2）。
- **Wails CLI v3.0.0**（按 go.mod `wails/v3 v3.0.0`）：`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0` 成功；首装因 GOBIN 死路径落到 `D:\yanban\toolchain\bin\wails3.exe`，已修正 GOBIN 并移至 `D:\Tools\gopath\bin\wails3.exe`，`wails3 version` = v3.0.0 已验。桌面端本身是 go:embed ui 的纯 Go 构建，不依赖 wails CLI 打包。

## 4. Windows 构建 + vet + test（08:22 快照，日志 D:\Tools\yanban-build-20261228.log）

在 `D:\yanban-1.3.27\apps\yanban-desktop` 以计划任务 YanbanBuild20261228 脱离 SSH 执行：

| 步骤 | 结果 | 耗时 |
|---|---|---|
| go mod download | exit=0 | 205.4s |
| go vet ./... | **exit=0 通过** | 45s |
| go build -o D:\Tools\yanban-build\yanban.exe . | **exit=0 通过**，exe 42,592,768 字节，SHA256 2AED49C1…C699FE | 13.2s |
| go test -count=1 -timeout 20m ./... | **exit=1，4 项 FAIL**（包耗时 98.785s） | 122.7s |
| wails3 install + version | exit=0，v3.0.0 | 146.5s |

test 失败明细（未改代码，并行子任务在改，留给对应任务修）：
1. `TestBatch8CLIHiddenFlagAuditAndIsolationStates` — wails_artifacts_ui.go:152 新增 `exec.Command("explorer.exe", "/select,"+path)` 未登记进隐藏启动审计白名单。
2. `TestModelListUsesReadOnlyEndpoint` — wails_model_list_test.go:53 `/redirect/chat/completions <nil>`。
3. `TestNight3ChaChaPolyRFC8439Vector` — wails_night3_rustgo_test.go:121 RFC8439 向量不一致（并行 Rust→Go 任务在途代码）。
4. `TestNight3RelayRendezvousAndDevicePair` — wails_night3_rustgo_test.go:261 panic：interface conversion map 不是 pairingDeviceRecord（同上在途代码，panic 使整包 FAIL）。

## 5. 未验 / 待办（明说）
- Magpie 免费对话成功回复：今日上游额度耗尽未验到，明日 08:00 CST 后复测。
- 构建出的 yanban.exe 未做 GUI 真机启动点验（无桌面会话验证条件未做，不冒充）。
- test 4 项失败未修（按分工不动并行任务代码）。
- 08:22 快照后本地新增改动（除已补同步的 2 份报告外）未再同步/未重构建。
- 服务器 D 盘余 146.4GB、C 盘余 24.1GB；构建日志与同步包留在 D:\Tools（yanban-build-20261228.log、yanban-sync*.tgz、apply-sync.ps1、build-yanban.ps1），备份在 D:\yanban-backup-20261228-0820 / -0822 与 D:\Magpie\backup-20261228。
