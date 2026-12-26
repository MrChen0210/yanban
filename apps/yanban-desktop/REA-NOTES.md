# REA 逆向接入说明（2026-12-26）

主人想学逆向，把 REA 技能和 MCP 加入研伴。只做合法学习 / 自有软件分析，未发布。

## 来源核实

- REA = Reverse Engineer Anything，公开仓库 `github.com/morluto/rea`（MIT，
  非 fork，核实当日 HEAD `a4d0ef1d207adedfcfa1bafe2a6a08a5c7ddabc5`）。
- 分发：npm 包 `rea-agents`（实测 7.2.0）；技能名 `reverse-engineer-anything`
  （skills.sh/morluto/rea/reverse-engineer-anything）；本地 MCP 为 stdio：
  `npx -y rea-agents@<版本> mcp`。官方只认仓库 / rea.tools / npm 包，
  没有官方 .exe 下载。
- 依赖：Node.js 22.x（≥22.23.4）/ 24.x（≥24.22.1）/ 26.12.1+。
  深挖引擎按目标选装：Ghidra 12.x（≥12.2）+ 64 位 JDK 25+
  （`GHIDRA_INSTALL_DIR`）、IDA（`REA_IDA_MCP_CONFIG`，须自备授权）、
  JADX（`REA_JADX_MCP_JAR`）、Kuna（`REA_KUNA_COMMAND`）、Hopper（macOS 为主）。
  REA 不代装 Ghidra/Java/Python，不提供任何商业工具密钥。

## 研伴里怎么用

1. 插件 → 技能 →「内置技能」点「安装内置技能」：中文版
   `reverse-engineer-anything` 装进已安装技能库，对话里可选用。
   正文为研伴中文改写（非上游逐字复制），标注来源与 MIT，
   写明合法边界与分诊/证据链/交付工作流，2713 字节（对话上限内）。
2. 连接器 →「REA 逆向分析（MCP）」：先在配置里确认用途
   （必填，没确认不能启用），可选填版本与各引擎路径，保存后启用。
3. 点「检测工具」：逐项报 Node/npx/REA/Java/Ghidra/IDA/Hopper/JADX/Kuna
   是否检测到、版本、是否必需，缺的给中文安装引导与官方来源。
4. 点「验证 MCP 连接」：真启动 `npx -y rea-agents@7.2.0 mcp`，
   走 initialize + tools/list，报 server/版本/工具数。
   首次运行要下载包，可能要一两分钟。

## 实现

- `wails_rea.go`：内置技能文本、工具检测、MCP 握手、`/migration/rea`
  接口（detect / mcp-probe / skill / skill-install）。固定命令形态，
  版本只接受 `x.y.z`（配置注入被拒、回落固定版 7.2.0），
  不接收任意命令或目标文件路径；检测不回传完整路径；跨站请求拒绝。
- `wails_connectors.go`：新增 `rea-reverse` 连接器，`availability=available`
  （已真接通）；其余四个仍 `coming_soon` 如实标注。
- 界面：`ui/wails-plugins.html` + `ui/wails-plugins-data.js`（技能卡、
  连接器检测/验证）、`ui/connectors.js`（主界面弹窗检测/验证/启用，
  REA 图标为研伴自绘）。必填 select 不再默认替用户选好。
- `wails_main.go`：挂载 `reaMiddleware`。

## 验证（真跑，非模拟）

- 本机（Linux，Node v24.22.1）：`npx -y rea-agents@latest --version` → 7.2.0；
  手工 MCP 握手 initialize 返回 `rea/7.2.0`、tools/list 共 288 个工具；
  `rea doctor --json` 如实报 Ghidra/IDA/JADX/Kuna 未配置。
- 研伴代码路径真跑（隔离模块调用 `detect` + `probeMCP`）：
  node/npx 检测到，其余引擎未检测到（与本机一致）；
  probe `ok=true server=rea version=7.2.0 protocol=2024-11-05 tools=288`。
- 单测：`wails_rea_test.go` 6 项 + 连接器既有测试，隔离模块 Linux 全过；
  `GOOS=windows go vet .` 与 `go test -c` 全包编译过；JS `node --check` 过。
  Linux 全包 `go test` 仍被 gtk4/webkitgtk 系统库挡（既有问题）。

## 未验 / 边界

- 未在主人 Windows 真机验：npx.cmd 启动 MCP、Ghidra 引擎深挖、
  主界面视觉。发布前需真机走一遍检测+验证+装技能+对话选用。
- MCP 工具调用本身（分析某个自有样本）未在研伴内接成对话工具链：
  当前是技能文本 + 连接器检测/握手；助理侧可按技能指引在终端用
  REA CLI/MCP。把 288 个工具接进研伴对话工具调用是下一步，未做不装。
- 合法边界：只分析自有/已授权/开源/合法学习样本；不绕授权/DRM/付费墙，
  商业工具须自备合法授权。
