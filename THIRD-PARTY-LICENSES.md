# Third-party licenses

## Magpie

- Project: Magpie — https://github.com/yetone/magpie
- License: MIT
- Notice: MIT License, Copyright (c) 2025 yetone
- Detail notice: `docs/MAGPIE-NOTICE.md`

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
