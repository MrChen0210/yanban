# Magpie mechanism reference notice

研伴的自定义供应商功能在机制层面参考了 yetone/magpie（MIT License）：
provider account / model catalogue pull / balance probe / rate card，以及
OpenAI Chat、OpenAI Responses、Anthropic、Gemini、System One 的协议互转思路。
研伴没有复制其 Go 源码，而是用 Rust 独立重写（`crates/yanban-core/src/custom_protocol.rs`）。

1.3.10 追加：
- 供应商图标获取参考 `internal/provider/favicon.go` 的 `FaviconFor` 机制（逐级剥子域名、
  主页 icon/apple-touch-icon 按 SVG 优先与尺寸选择、favicon.ico、new-api/one-api 面板
  `/api/status` logo、默认面板 logo 忽略、名称首字母彩色字砖兜底），独立重写于
  `crates/yanban-core/src/provider_icon.rs`。
- 自定义供应商模型选取参考 Magpie 的模型勾选列表（每行品牌图标 + 模型名 + 勾选、
  搜索过滤、只看已选、新模型标记、保存只存已选），独立实现于
  `apps/yanban-desktop/ui/custom-provider-ui.js` 与 `model-badges.js`。

## yetone/magpie MIT License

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
