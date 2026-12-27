# 研伴

研伴是你的 AI 总控台。接入你已有的智能体和模型——Claude Code、Codex、Antigravity、OpenCode 等，在一个桌面应用里派活、调度、汇总；专家、技能、连接器、产物和本地知识库都在手边。研伴不卖 token、不托管密钥，发送前强制脱敏，数据留在你的电脑上。助理扫码接入后可接管全部功能，替你完成对话与任务。

Yanban is the control plane for your AI agents. Bring your own agents and models — Claude Code, Codex, Antigravity, OpenCode and more — and run, orchestrate and review their work from one desktop app, with experts, skills, connectors, artifacts and a local knowledge base at hand. Yanban does not resell tokens or host your keys; prompts are desensitized locally before they leave your machine, and your data stays on your computer.

## 下载

从 [发布页](https://github.com/MrChen0210/yanban/releases/latest) 下载 Windows 安装程序（setup）。安装前请核对同页的 `SHA256SUMS.txt`。当前只发布电脑版 setup；手机版尚未完成，未随本版发布。Windows 安装包未签 Authenticode。

## 功能

- 多模型通道：Claude Code、Codex、Antigravity、Magpie 聚合与自定义供应商，思考等级与用量窗口
- 多 Agent 编排与模型互调（最多两层）、定时任务、项目分工
- 专家与专家团、技能市场、连接器（GitHub、腾讯文档、QQ邮箱、腾讯云 CloudBase，Firecrawl 可选，需自备凭据）
- 产物：搜索、版本、回收站、分享链接（有效期与提取码）、Word/Excel/PDF/PNG 导出
- 本地知识库、内置浏览器、语音对话与听写；本地小模型与语音模型按需下载，不塞进安装包
- 隐私脱敏默认开启、权限四档、托盘与单实例、GitHub 官方自动更新
- 多助理协作：可同时接入多个助理（如 Muse 与 Dot），协作窗口实时显示交接与复验；同一时刻只一个生效且由系统自动切换，无关联任务可同步进行，同资源冲突自动排队，共享记忆所有助理共用

## 状态说明

- 微信扫码登录：小程序审核中，尚未上线，桌面端流程待审核通过后验证。
- 手机版：开发中，尚未发布。
- 设备连接：即将推出，当前版本暂不支持添加设备。
- 部分连接器 OAuth 需使用者自备凭据后才能启用。

## 仓库结构

共享 Rust 核心位于 `crates/yanban-core`，平台应用位于 `apps`。专家包保留 [MIT 许可及作者声明](crates/yanban-core/data/agency-agents-zh/LICENSE)。本仓库不包含私人导入内容和签名私钥。

## 协议

本项目采用 [PolyForm Noncommercial 1.0.0](LICENSE)（SPDX：`PolyForm-Noncommercial-1.0.0`），仅限非商业用途。仓库内第三方组件保留各自原协议，详见 [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md)。
