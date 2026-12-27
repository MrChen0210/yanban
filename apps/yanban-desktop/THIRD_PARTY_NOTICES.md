# Third-Party Notices / 第三方出处与许可

研伴为非商业项目（主人 2026-12-26 定），自身代码统一采用 PolyForm Noncommercial License 1.0.0（`PolyForm-Noncommercial-1.0.0`，见仓库根目录 `LICENSE`）。以下第三方机制/设计被借用，按各自许可标注出处并保留许可；如研伴将来转商业，须先逐项重新取得授权或移除借用部分。

## ClawChat（协作窗口 P0 机制）

- 来源：Lenka0605/ClawChat — https://github.com/Lenka0605/ClawChat
- 上游版本：tag `win-v1.1.1`（commit `ef55a4c83c4fbd71cb3c6477f923a3abcb5e7855`）
- Required Notice 原文：

```
Required Notice: Copyright (c) 2026 Lenka0605 (https://github.com/Lenka0605/ClawChat)
```

- 许可：PolyForm Noncommercial License 1.0.0 —
  https://polyformproject.org/licenses/noncommercial/1.0.0
  （可免费使用/修改/分享，仅限非商业目的；分发时须附本许可条款或其 URL）
  研伴仓库根目录 `LICENSE` 已附该许可全文（Licensor: Chen Yang）。
- 借用范围：协作窗口交互机制——@ 整体标签、默认发给所有助理（@ 单个只发给它）、接力轮数上限自动停、无关成员 [PASS] 不显示、回复引用不改收件人（只引用展示）、单停/全部停止、干活中途插话合并进当前轮、过程展开、
  卡住提示与被打断续做。研伴侧为 Go/前端重实现（`wails_collab_p0.go`、
  `ui/index.html` 协作区、`ui/wails-room-bridge.js`），未打包上游的
  像素伙伴图片等素材；源码注释中亦标注了本出处。

## cbd/clawchat（后端可靠性机制）

- 来源：cbd/clawchat（agent 协调聊天服务器）— https://github.com/cbd/clawchat （上游已标注 Deprecated，后续开发转至 cowboyinc/cowchat）
- 版本依据：仓库未记录具体版本；上游最后提交 `ff4c4a3a759711943b3c3dad5947b3231e64f33a`（2026-07-31，与许可核查研究文档记录的上游 pushed 日期一致）
- 许可证：Apache-2.0（https://github.com/cbd/clawchat/blob/main/LICENSE-APACHE ，https://www.apache.org/licenses/LICENSE-2.0 ）
- 借用范围：单调 seq + 已处理游标（ack）防漏消息的机制思路，
  研伴侧独立实现于 `wails_collab_p0.go`；未引入其代码。
