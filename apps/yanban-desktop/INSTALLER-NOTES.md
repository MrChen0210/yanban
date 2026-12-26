# 研伴 Go 安装器说明（第三阶段子任务3）

代码：`installer/`（独立 Go module，零第三方依赖；未改 `wails_main.go` 与任何 `wails_*.go`）
真测证据：`acceptance/installer-acceptance-20261226.log`（服务器隔离目录 45 项全过）、
`acceptance/installer-windows-gotest-20261226.log`（Windows 上 go vet + go test 全过）

## 覆盖升级修复点（1.3.14 遗留 bug）

旧向导 `validate()` 只认调用方传入的 `options.upgrade` 标志：用户手动选到已有
研伴的目录时 upgrade=false，非空目录被一律拦截（"安装目录必须为空"），
覆盖升级走不通。

新实现按目标目录实际内容自动判定（`ClassifyTarget`），不依赖调用方标志：

| 目录状态 | 判定 | 行为 |
|---|---|---|
| 不存在 / 空 | 全新安装 | 直接装 |
| 有 `install.json`（新旧版均可）或 `yanban-desktop.exe`+`Uninstall.exe` | 已有研伴 | 覆盖升级，不拦截 |
| 只剩 `data/projects/settings/models/voice-engine`（卸载保留数据后重装） | 全新安装 | 装并保留这些数据 |
| 其他非空（陌生目录） | 拦截 | 说清里面有什么、什么都不写、退出码 2 |

与旧版落盘约定一致，保证能认出并升级 1.3.14：主程序 `yanban-desktop.exe`、
卸载 `Uninstall.exe`、记录 `install.json`（新清单是旧 `Record{scope,desktop,start}`
的超集，`scope` 仍写 `Machine/User`）、数据 `%APPDATA%\cn.yanban.app` +
`%LOCALAPPDATA%\cn.yanban.app`、卸载注册表
`Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app`、
更新任务名 `YanbanUpdateService`。

升级机制：新文件先落安装目录内暂存区并校验 SHA-256，旧程序文件改名备份，
新文件就位、清单最后写；任一步失败回滚旧版。只删旧清单记录的过时程序文件；
数据目录与未知文件一律保留并在结果里明示。

## 安装范围与空间

- 顺序固定：**为所有用户安装（默认，在上）** → `%ProgramFiles%\Yanban`；
  仅为我安装 → `%LOCALAPPDATA%\Programs\Yanban`。
- 可用空间真实读取（Windows `GetDiskFreeSpaceExW`），所需 = 载荷 + 卸载程序
  + 8 MiB 余量；不足在写入前拦截并报两个数字。
- 所有用户档无管理员权限：明确报"需要管理员确认"（退出码 3），旧版原样
  保留，不绕 UAC、不静默失败；提示改选仅为我或以管理员身份重试。

## 卸载

删：清单记录的程序文件 + 主程序/卸载程序/清单、桌面与开始菜单快捷方式、
更新计划任务、卸载注册表项。数据默认保留并明示路径（外部数据目录 +
安装目录内数据子目录），显式 `--delete-data` 才删；陌生文件不强删、列出保留。
运行中的 `Uninstall.exe` 排队在退出后自删（同旧版做法）。

## 受限更新服务（设计 + 核心逻辑）

首次所有用户档安装（管理员授权那一次）注册计划任务 `YanbanUpdateService`：
SYSTEM 运行、触发器在 2099 年（平时不常驻、永不自启）、只许按需激活
（应用点击更新时 `schtasks /run`）、动作写死
`"<安装目录>\Uninstall.exe" --update-service`，XML 注册避开 schtasks 日期
区域格式问题（1.3.14 教训）。今后更新不反复弹管理员确认。

服务只接受官方签名包，处理顺序（全部在触碰旧版之前校验）：

1. 更新包必须在 `%ProgramData%\Yanban\updates\` 白名单目录内；
2. SHA-256 与请求一致；
3. 签名校验二选一（构建时 `-ldflags -X` 注入，未注入一律拒绝）：
   - Ed25519 签名发布清单（`main.updatePublicKeyHex`，真实现、已测）；
   - Authenticode 代码签名指纹（`main.authenticodeThumbprint`，
     走 `Get-AuthenticodeSignature` 真调用，现无证书未验）；
4. 只许升级不许降级；目标必须是已有研伴目录；
5. 复用安装器覆盖升级（备份/回滚/数据保留）；无权限转
   `pending_confirmation`、校验不过 `rejected`、中途失败 `rolled_back`，
   结果写 `update-result.json` 明示，绝不静默。

## 用法

```
yanban-installer scopes
yanban-installer plan    --payload <workbench.exe> --version 0.0.16 [--scope all-users|current-user] [--target <目录>] [--json]
yanban-installer install --payload <workbench.exe> --version 0.0.16 [--scope ...] [--target <目录>] [--register-update-task]
yanban-installer uninstall --target <目录> [--delete-data]
yanban-installer update-apply --pending <json> [--pubkey <hex>]
yanban-installer task-xml --target <目录>     # 只打印 XML，不注册
# 兼容旧版调用：Uninstall.exe --uninstall [--silent --keep-data]
# 计划任务调用：Uninstall.exe --update-service
```

退出码：0 成功；2 陌生目录拦截；3 需要管理员确认/待确认；1 其他失败。

## 真测记录（2026-12-26，服务器 180.97.221.37 隔离目录 D:\yanban\installer-test）

载荷为真实 workbench exe：0.0.15（SHA256 73C0DE4A…）→ 覆盖升级 0.0.16
（376F4E18…）。45 项检查全过，要点：

- 范围顺序/默认目录正确；plan 真实可用空间 146.7 GB、所需 38.0 MB；
- 真装 0.0.15：清单版本、exe 哈希、.lnk 快捷方式、HKCU 卸载注册表
  （隔离后缀 `cn.yanban.app.installer-test`）全部对上；
- 放标记文件（data/projects/外部数据/未知文件）后覆盖升级 0.0.16：
  版本号真变、exe 哈希真换、标记全保留、注册表版本同步；
- 陌生非空目录退出码 2 拦截且零写入；
- 无签名密钥时 update-apply 退出码 3 `pending_confirmation`、旧版保留
  （真测中还逮到 PowerShell 写 pending 带 UTF-8 BOM 解析失败，已修并加测试）；
- 卸载默认：程序/快捷方式/注册表删净、数据保留明示；重装保留数据目录
  成功；`--delete-data` 后安装目录与数据全清。
- 本地 Linux 与服务器 Windows 均 `go vet ./... && go test ./...` 全过
  （16 个测试；Windows 上含 UAC 判定测试）。

## 未验项（如实标注，不硬闯）

- **所有用户档真装**：未写 `C:\Program Files\Yanban`、未触发 UAC 弹窗、
  未验 HKLM 注册表与公共桌面/开始菜单快捷方式（隔离验收只用仅为我档 +
  自定义目录 + HKCU 隔离注册表后缀）。无管理员权限的判定逻辑有单元测试，
  真 UAC 交互未验。
- **更新服务真注册**：计划任务只生成并核对了 XML，未在服务器真注册
  `YanbanUpdateService`、未以 SYSTEM 身份真跑一次更新。
- **签名**：无正式代码签名证书，Authenticode 路径未验；Ed25519 路径用
  测试密钥全链路验过（签名包应用、坏哈希/坏签名/降级/白名单外拒绝、
  失败回滚），正式公钥未注入前服务一律拒绝并明示。
- 运行中主程序被覆盖升级的改名替换、旧 Rust 1.3.14 真安装目录升级
  （只用旧版形态目录做了单元测试，未拿真 1.3.14 安装包装一遍再升）。
- 图形向导界面未做：本子任务交付安装器核心 + 命令行入口，界面层后续接
  `ScopeOptions()`（顺序已定）与 `Plan()` 即可。

## 在线升级最小真链路（P0-2，1.3.19 后）

- 版本号单一来源：仓库根 `version.txt`。应用经 `//go:embed` 读入，
  前端一律经后端 `POST /migration/update` 的 `current_version` 显示；
  安装器构建注入 `-ldflags "-X main.setupVersion=$(cat ../version.txt)"`，
  未注入拒绝安装（不再有写死的旧版号默认值）。
- 检查：应用拉官方仓库 latest release 的 `update-stable.json`
  （发版须随 setup 一起上传，含 setup 文件名/大小/SHA-256），
  只接受官方 github.com/MrChen0210/yanban 地址，启动约 3 秒自动查一次，
  设置→关于可手动查。测试钩子 `YANBAN_UPDATE_MANIFEST_URL` 只许回环地址。
- 下载：点左下角图标下载 setup 到状态目录 `updates/`，断点续传，
  验 SHA-256 通过才进入待重启；校验失败删包拒绝安装并人话报错。
- 安装：再点图标静默启动 setup `--silent-update --target <原目录>
  --scope <原范围> --restart --result-file <...>`：自动关闭旧版、
  覆盖安装、自动重启新版；所有用户档未提权时先弹一次系统管理员确认，
  取消则旧版继续运行。安装失败写 `update-result.json` 人话原因并
  重新打开旧版，应用下次启动提示一次。更新成功后首次打开弹更新日志，
  关闭后同版不再弹。
- 自删 bug 修复：更新服务以 Uninstall.exe 身份运行（SelfExe 为空）时，
  卸载程序不再被当作过时文件改名删除，且保留记录进新清单。
- 未做：差分/组件增量包（仍全量 setup，约 7MB）、Ed25519 签名清单
  （现靠官方仓库 HTTPS + SHA-256 一致性）、更新服务 SYSTEM 真注册真跑。
