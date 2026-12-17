# 品牌图标来源

本目录图标来自 [LobeHub Icons](https://lobehub.com/zh/icons)（仓库：https://github.com/lobehub/lobe-icons ，MIT License，Copyright (c) 2023 LobeHub）。

- 源文件为 `packages/static-png/light` 下的品牌色/品牌单色 PNG，按品牌 slug 命名。
- 图标在构建时生成 `crates/yanban-core/src/branding_data.rs`，编译进 Rust 二进制，运行时由 `brand_icons` IPC 下发给前端；断网打开模型选择器不会空白。
- `default.png` 为 LobeHub 标记，仅在模型/提供商无法匹配任何品牌时使用；匹配规则在 Rust `crates/yanban-core/src/branding.rs`，前端不再维护第二套映射。
- 当前覆盖：OpenAI、Claude、Claude Code、Codex、Gemini、Gemini CLI、DeepSeek、Qwen、Kimi、智谱、ChatGLM、豆包、混元、百度、Grok/xAI、Mistral、Meta、MiniMax、阶跃星辰、商汤、百川、零一万物、InternLM、Cohere、Nova、Ollama、OpenRouter、Magpie、WorkBuddy、CodeBuddy、Antigravity、华为/CodeArts、OpenCode、腾讯、火山引擎、阿里巴巴、百炼、NVIDIA、Perplexity、Groq、Gemma、LobeHub。
