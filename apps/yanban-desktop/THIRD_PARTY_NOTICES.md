# Third-Party Notices / 第三方出处与许可

研伴为非商业项目（主人 2026-12-26 定）。以下第三方机制/设计被借用，
按各自许可标注出处并保留许可；如研伴将来转商业，须先逐项重新取得
授权或移除借用部分。

## ClawChat（协作窗口 P0 机制）

- 来源：Lenka0605/ClawChat — https://github.com/Lenka0605/ClawChat
- 许可：PolyForm Noncommercial License 1.0.0 —
  https://polyformproject.org/licenses/noncommercial/1.0.0
  （可免费使用/修改/分享，仅限非商业目的；分发时须附本许可条款或其 URL）
- 借用范围：协作窗口交互机制——@ 整体标签、点名与「不 @ 默认接着
  上一位」、接力轮数上限自动停、无关成员 [PASS] 不显示、回复引用默认
  只叫原作者、单停/全部停止、干活中途插话合并进当前轮、过程展开、
  卡住提示与被打断续做。研伴侧为 Go/前端重实现（`wails_collab_p0.go`、
  `ui/index.html` 协作区、`ui/wails-room-bridge.js`），未打包上游的
  像素伙伴图片等素材；源码注释中亦标注了本出处。
- 评估记录：`acceptance/CLAWCHAT-COLLAB-20261226.md`

## cbd/clawchat（后端可靠性机制）

- 来源：cbd/clawchat（agent 协调聊天服务器）
- 借用范围：单调 seq + 已处理游标（ack）防漏消息的机制思路，
  研伴侧独立实现于 `wails_collab_p0.go`；未引入其代码。
