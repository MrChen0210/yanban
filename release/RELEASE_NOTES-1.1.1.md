# 研伴 1.1.1

## 本版重点

- **单实例修复**：同一 Windows 会话只允许一个研伴进程。再次双击桌面图标、开始菜单或任务栏图标时，只恢复并置顶已有的主窗口；最小化、隐藏到托盘或被遮挡后恢复仍是同一个窗口，会话和任务状态不重建、不丢失。
- **模型/提供商选择器（Claude 式）**：入口显示当前模型名 + 思考等级；弹窗左栏为提供商/模型图标，右栏为模型列表，每行使用自己的品牌图标，当前选择有明确选中标记；支持思考等级选择、搜索过滤、列表滚动和刷新目录。
- **Rust 化核心逻辑**：品牌识别（模型品牌优先于提供商前缀）、LobeHub 品牌图标数据、思考等级中文标签全部由 Rust 核心计算并随二进制打包；前端只负责 DOM 渲染，离线打开选择器不会出现空白图标。
- **模型与等级来源**：Codex 使用官方 `app-server model/list` 可见目录；`agy models` 按官方 `none|low|medium|high|xhigh|max` 后缀解析；Magpie 直接读取 `/v1/models` 返回的 `reasoning_levels` / `supported_reasoning_levels`，不编造、不增删、不改名。
- **偏好持久化**：模型、思考等级、关闭按钮行为均保存到现有偏好，重启后保持。

## 资产说明

- `yanban-1.1.1-desktop.exe`：Windows 桌面版（免安装）。
- `yanban-1.1.1-setup.exe`：Windows 安装/卸载向导。
- `SHA256SUMS.txt`：上述资产的 SHA-256 校验值。
- 本版未附 `update-stable.json`：生产更新清单需要仓库外保存的签名私钥，本轮未使用、未伪造。请手动安装本版；已有 1.1.0 安装不受影响。

## 验证摘要

- `cargo test -p yanban-core --lib`：160 passed / 0 failed
- `cargo test -p yanban-desktop`：11 passed / 0 failed
- `cargo check -p yanban-desktop`：通过（仅既有 `documents.rs` 冗余分号 warning）
- 模型选择器 UI 断言：PASS（内置图标、选中标记、等级、入口同步、搜索、保存）
- 单实例真实 Win32 窗口验证：最小化/隐藏后第二次启动 34–43ms 内退出并恢复同一窗口
- Windows 安装包未签 Authenticode，请核对 `SHA256SUMS.txt`。
