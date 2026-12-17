# 研伴 1.2.0

## 本版重点

- **GitHub 官方更新通道**：桌面与 Android 共用同一套 Rust 更新逻辑，删除 gh-proxy/镜像回退与多路重试；检查与下载只走 `github.com` 官方 Release 地址，失败只显示一句话并把详细日志写入 `updates-v1/update.log`。
- **Android 布局重做**：参考 WorkBuddy 手机版与 t3code 手机版的导航/输入区/列表层级，新增顶部 AppBar、底部 Tab（首页/会话/专家/设置）、横向快捷标签、独立会话页与安全区适配；与桌面统一黛蓝视觉。
- **输入框单层边框**：桌面与 Android 首页输入框改为单层圆角边框 + 柔和阴影，聚焦仅轻微变化，去除内外两圈线。
- **Orca 式 Rust 多 Agent 编排器**：新增 `crates/yanban-core/src/orchestration`，支持 Run/Task/Dispatch、稳定句柄、worker_done、inbox、decision gate、依赖 DAG、并发 3 与每 worker 独立 git worktree；桌面提供编排面板与 worker 只读窗口，worker 由本机 `codex exec --json` 真实执行。
- **发布资产固定**：Windows 只发布 `yanban-1.2.0-setup.exe`（不再发布 desktop.exe）；Android 同步 `yanban-1.2.0.apk`；每次 Release 固定包含 `setup.exe`、`APK`、`SHA256SUMS.txt`、`update-stable.json`。

## 资产说明

- `yanban-1.2.0-setup.exe`：Windows 安装/升级向导（内含桌面程序 payload）。
- `yanban-1.2.0.apk`：Android 安装包。
- `SHA256SUMS.txt`：上述资产与 `update-stable.json` 的 SHA-256。
- `update-stable.json`：客户端实际读取的更新清单（Windows 指向 setup.exe，Android 指向 APK）。

## 验证摘要

- `cargo test -p yanban-core --lib`：175 passed / 0 failed
- `cargo test -p yanban-desktop`：11 passed / 0 failed
- `cargo test -p yanban-setup`：4 passed / 0 failed
- Orca E2E（真实 codex）：成功任务创建 `hello.txt` 并收到 `worker_done`；失败任务显式失败
- Android 首页/会话/设置/更新页截图与桌面输入框计算样式检查见发布验证报告
- Windows 安装包未签 Authenticode；更新清单使用生产 Ed25519/Muse/SSH 证明签名，私钥不随包分发
