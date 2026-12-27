# Third-party licenses

研伴（Yanban）自身代码统一采用 **PolyForm Noncommercial License 1.0.0**（SPDX：`PolyForm-Noncommercial-1.0.0`，全文见根目录 `LICENSE`，Licensor: Chen Yang）。以下第三方组件、模型、数据包或外部服务保留其各自的许可证；其中出现的 MIT / Apache-2.0 等均为第三方许可，不是研伴自身许可。

版本依据说明：优先采用仓库内记录（包元数据、`experts.json` 内嵌 `revision`、git 提交历史）或 2026-12-27 两份许可/Fork 核查研究文档记录的上游快照，并注明适用边界，避免把查询当日的上游最新 HEAD 误写为研伴实际引入版本。

## ClawChat（协作窗口机制改编）

- Project: ClawChat — https://github.com/Lenka0605/ClawChat
- Version: tag `win-v1.1.1`（commit `ef55a4c83c4fbd71cb3c6477f923a3abcb5e7855`；依据：许可核查研究文档记录的 tag，并经 GitHub API 核实该 tag 指向此 commit）
- License: PolyForm Noncommercial License 1.0.0（与研伴自身许可一致）
- License URL: https://polyformproject.org/licenses/noncommercial/1.0.0

Required Notice（原文，按上游要求保留）：

```
Required Notice: Copyright (c) 2026 Lenka0605 (https://github.com/Lenka0605/ClawChat)
```

研伴对协作窗口交互机制（@ 整体标签、默认发给所有助理且 @ 单个只发给它、接力轮数上限自动停、无关成员 `[PASS]` 隐藏、回复引用不改收件人、单停/全部停止、插话合并、过程展开、卡住提示与被打断续做）在 `apps/yanban-desktop/wails_collab_p0.go`、`apps/yanban-desktop/ui/wails-room-bridge.js`、`apps/yanban-desktop/ui/index.html` 等处以 Go/JS 重实现，未打包上游像素伙伴素材。完整 PolyForm 1.0.0 条款见根目录 `LICENSE`。

## cbd/clawchat（仅机制思路参考）

- Project: cbd/clawchat（agent 协调聊天服务器，上游已标 Deprecated，后续开发转至 cowboyinc/cowchat）— https://github.com/cbd/clawchat
- Version / commit：仓库未记录引入时的精确版本；可核实的上游最后提交为 `ff4c4a3a759711943b3c3dad5947b3231e64f33a`（2026-07-31，依据：许可核查研究文档记录 pushed 2026-07-31，GitHub API 核实最新提交哈希与日期）。
- License: Apache-2.0（上游同时提供 Apache-2.0 与 MIT 双许可文件 `LICENSE-APACHE` / `LICENSE-MIT`，此处按 Apache-2.0 署名）
- License URL: https://www.apache.org/licenses/LICENSE-2.0 ；上游文件：https://github.com/cbd/clawchat/blob/main/LICENSE-APACHE
- 使用方式：仅参考“单调 seq + 已处理游标（ack）防漏消息”的机制思路，独立实现于 `apps/yanban-desktop/wails_collab_p0.go`，未引入其代码。因无代码复制，不触发其 Apache-2.0 再分发条款。

## cc-haha（仅交互思路参考，未复制代码/样式/素材）

- Project: cc-haha — https://github.com/NanmiCoder/cc-haha （依据：许可核查研究文档；仓库内安装器注释未写作者与 URL，该 URL 为研究核实的候选上游）
- Version: v0.9.6（研究核实时 HEAD `849dd38`，2026-12-23；依据：许可核查研究文档与 fork 审计文档；仓库内未记录具体版本，研伴仅在 `apps/yanban-desktop/installer/yanban.nsi:3,55` 注释中提及多用户选择页交互参考）
- License: `cc-haha Community Source License 1.1`（非 OSI 开源许可）
- License URL: https://github.com/NanmiCoder/cc-haha/blob/main/LICENSE
- 说明：源码可用但限制对外商业分发、二次开发收费与 SaaS 托管（含 No Claude 条款）。研伴**未复制**其代码、样式、图片、字体或图标，也未将其作为依赖引入；如未来需要复制，须事先取得上游书面商业授权。

## Firecrawl（外部 API / MCP 服务，AGPL 代码不打包）

- Project: Firecrawl — https://github.com/firecrawl/firecrawl
- Version: v2.11.987（研究核实时上游 HEAD `f9f78be`，2026-12-25；依据：许可核查研究文档与 fork 审计文档。研伴仅通过 API/MCP 调用外部服务，仓库未固定其服务端版本）
- License: AGPL-3.0（GNU Affero General Public License v3.0）
- License URL: https://github.com/firecrawl/firecrawl/blob/main/LICENSE ；https://www.gnu.org/licenses/agpl-3.0.html
- 说明：研伴仅提供可选 Firecrawl 连接器（默认 `https://api.firecrawl.dev`，支持用户自备 Key 与自托管 MCP 地址），`crates/yanban-core/src/connectors.rs:61` 明确“AGPL 代码不内置打包”“代码不随研伴打包”。研伴未打包 Firecrawl 服务端代码或专用 SDK；界面火焰图标为前端内联 SVG（`ui/task11-bridge.js`），非上游代码文件。

## Magpie

- Project: Magpie — https://github.com/yetone/magpie
- License: MIT
- Notice: MIT License, Copyright (c) 2025 yetone
- Detail notice: `docs/MAGPIE-NOTICE.md`
- Version 依据：研伴于 1.3.10（提交 `c617f27`，2026-12-24）引入机制独立重写，原文件未记录上游版本。fork 审计记录研究 fork 同步基线为 commit `28f4e93`（`28f4e93ea0c834df8bf2d8098056af8fc064112a`，2026-12-18），且按该日期之前的上游历史，2026-12-15 的提交为 `9b60b248d018134006746fd7ccf19f54b2a8b19e`；两者均作为参考快照列出，不宣称研伴逐行复制了某一精确 commit。fork 审计文档另记 2026-12-27 上游快照为 `v0.1.7844` / `cf286e4`。

Yanban 1.3.10 independently reimplements the following Magpie mechanisms in Rust
(no Go source copied):

- `crates/yanban-core/src/custom_protocol.rs` — five-protocol adaptation (OpenAI Chat / OpenAI Responses / Anthropic / Gemini / System One), model catalogue pull, per-model probe and balance probe (from TASK140's custom provider work).
- `crates/yanban-core/src/provider_icon.rs` — provider icon discovery in the spirit of `internal/provider/favicon.go` (`FaviconFor`): progressive parent-domain probing, homepage `<link rel="icon"/apple-touch-icon>` selection (SVG first, smallest size ≥ 64), `/favicon.ico`, new-api/one-api `/api/status` logo (stock panel logo ignored), and coloured initial-tile fallback.
- Custom provider model checklist UI (`apps/yanban-desktop/ui/custom-provider-ui.js`) — chosen-picks checklist with brand icon, search, only-selected filter, new-model badge and save-selected-only behaviour.

MIT License

Copyright (c) 2025 yetone

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## Freefall

- Project: Freefall — https://github.com/walidboulanouar/freefall
- License: MIT
- Notice: Freefall, Copyright (c) Walid Boulanouar, MIT
- Upstream LICENSE file copyright line: Copyright (c) 2026 Freefall contributors
- Version 依据：研伴于 1.3.8（提交 `bb9ef43`，2026-12-23T02:31:07Z）移植/适配；原文件未记录上游版本。按该移植时点之前的上游提交核实为 commit `ac5e2a1583e22b1880f7be0a0b0fdbf754558fe0`（2026-12-23T01:18:19Z）。

Yanban 1.3.8 ports/adapts the following Freefall mechanisms into Rust
(`crates/yanban-core/src/control_stream.rs`, `apps/yanban-desktop/src/control_stream.rs`):

- `src/freefall/capture/gate.py` — change-gated frames (downscale, 96x60 gray thumbnail, mean absolute difference, threshold + heartbeat).
- `src/freefall/capture/ring.py` — latest frame ring / fresh changed frame waiting semantics (adapted as latest-frame buffer with sequence and timestamp).
- `src/freefall/commands.py` — one-command-per-line grammar, lenient line cleaning, streaming `LineParser` (feed/flush), prose ignored, rejected lines.
- `src/freefall/brain/stream_guard.py` — duplicate/reordered/restarted stream guard (`StreamGuard`).
- `src/freefall/audio/utterance.py` — transcript noise cleaning, whole-utterance stop words.
- `src/freefall/audio/voice.py` — partial transcript completeness/`intent_complete` and addressed-to-agent judgement (local rules in Rust; optional local Qwen3 refinement).
- `src/freefall/decide/local.py` — risky action keyword rules (multilingual), back-out detection, risk score, fast rule decision.
- `clients/windows/src/win/capture.rs` / `frame.rs` — Windows Graphics Capture / downscale concepts used as reference for Yanban's xcap-based capture loop (Yanban implementation reuses its existing xcap dependency).

The original Freefall files were not copied into the product as Python; the algorithms above were reimplemented in Rust for Windows/Tauri. The MIT license text below applies to that adapted work.

```
MIT License

Copyright (c) 2026 Freefall contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## BGE Small 中文 v1.5（语义搜索模型，1.3.11 起随安装包内置）

- 模型：BAAI/bge-small-zh-v1.5，ONNX 量化版来自 Xenova/bge-small-zh-v1.5（onnx/model_quantized.onnx + vocab.txt）
- 许可证：MIT License（BAAI 官方仓库声明）
- 用途：知识库本地语义搜索嵌入推理，模型文件随安装包分发到 models/bge-small-zh-v1.5/
- 版本 / 修订依据：仓库于 1.3.11（提交 `4fc9f02`，2026-12-24）起内置，仓库内未记录 Hugging Face revision；Hugging Face 模型 API 当前可核实的 revision 分别为 `BAAI/bge-small-zh-v1.5`：`7999e1d3359715c523056ef9478215996d62a620`（2023-10-12，model card 声明 `license:mit`）与 `Xenova/bge-small-zh-v1.5`：`75c43b069aac4d136ba6bc1122f995fedcfd2781`（2025-07-22）。

## agency-orchestrator（机制参考，未复制代码）

- Project: agency-orchestrator — https://github.com/jnMetaCode/agency-orchestrator
- Version 依据：上游 `v0.22.0`（研究核查时 HEAD `575ffdc`，2026-12-25）；依据：fork 审计研究文档与 `docs/ORCHESTRATION-NOTICE.md`（研伴未引入其代码或依赖）。
- License: Apache License 2.0
- License URL: https://www.apache.org/licenses/LICENSE-2.0
- 说明：研伴的多 Agent 编排器在机制层面参考 YAML DAG、`depends_on` 并行、验收标准等设计，均为独立重实现，未复制其源代码；Apache-2.0 仅适用于上游项目。

## agency-agents-zh（专家库数据包，已随仓库分发）

- Project: agency-agents-zh（上游原仓库：`jnMetaCode/agency-agents-zh` — https://github.com/jnMetaCode/agency-agents-zh ）
- 上游与所用 fork 的关系：研伴内置与在线拉取实际使用的是 `MrChen0210/agency-agents-zh`（https://github.com/MrChen0210/agency-agents-zh ）这一 GitHub fork（`docs/ORCHESTRATION-NOTICE.md:11`、`experts.json` 的 `source.url`、`crates/yanban-core/src/expert_catalog.rs:7` 的 `AGENCY_URL` 均指向该 fork；经 GitHub API 核实 `fork=true`，其父仓库 parent 即上游原仓库 `jnMetaCode/agency-agents-zh`）。二者许可以及版权归属相同，上游原仓库用于标明中文本地化项目源头，fork 是研伴取数与同步的具体来源。
- Version 依据：仓库内 `crates/yanban-core/data/agency-agents-zh/experts.json` 的 `revision` 字段精确记录为 `2994192a4a95bfafcd3239c72b8d170bf1ceb762`（2026-12-02 提交，含 328 个角色；该 commit 与 fork 审计记录的 2026-12-02 fork 同步点 `2994192` 一致）。fork 审计另记录上游原仓库 `jnMetaCode/agency-agents-zh` 在 2026-12-25 已更新至 `v1.5.0`（HEAD `d95ccb8`），但研伴当前内置的是所用 fork 的 `2994192` 数据快照，并非上游最新 `v1.5.0`。
- License: MIT License（原始英文版作者 Michael Sitarzewski，中文本地化 jnMetaCode）
- Copyright:
  - Copyright (c) 2025 Michael Sitarzewski (original English version)
  - Copyright (c) 2026 jnMetaCode (Chinese translation and localization)
- 随包许可文件：`crates/yanban-core/data/agency-agents-zh/LICENSE`（`experts.json` 内嵌 `license_notice` 亦含完整 MIT 文本与上述版权行）
- 声明文档：`docs/ORCHESTRATION-NOTICE.md`

## lobe-icons（品牌 SVG 图标资源，已随仓库内置）

- Project: lobe-icons（npm 包 `@lobehub/icons-static-svg`）— https://github.com/lobehub/lobe-icons
- Version 依据：仓库内 `apps/yanban-desktop/ui/vendor/lobe-icons-package.json` 精确记录 `"version": "1.107.0"`（`@lobehub/icons-static-svg` 包版本）。fork 审计另记录 lobe-icons 仓库整体上游快照为 `v6.21.0`（HEAD `c71762f`，2026-12-11），两者口径不同：1.107.0 为本仓库实际内置的图标 npm 包版本。
- License: MIT License
- Notice: MIT License, Copyright (c) LobeHub（包元数据 `author`: `LobeHub <i@lobehub.com>`）
- 随包许可文件：`apps/yanban-desktop/ui/vendor/lobe-icons-LICENSE`

## modernc.org/sqlite（Go 模块依赖，项目分工本地数据库）

- Project: modernc.org/sqlite — https://pkg.go.dev/modernc.org/sqlite
- Version: v1.44.3（见 `apps/yanban-desktop/go.mod`，及其传递依赖 modernc.org/libc / mathutil / memory、github.com/google/uuid、github.com/ncruces/go-strftime、github.com/remyoudompheng/bigfft、github.com/dustin/go-humanize、golang.org/x/exp）
- License: BSD-3-Clause（SQLite 内核为 Public Domain）
- 用途：Go 版桌面端项目分工角色（project_role_*）本地持久化，复用旧 Rust 实现同名的 task20.db 表结构；仅作为模块依赖链接，未修改其源码。
