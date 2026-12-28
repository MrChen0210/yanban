# 研伴夜里后端清单（2026-12-28，主人睡后）

底版：v1.3.27 commit 5d8d1be，本地工作区 ~/workspace/yanban-night-20261228（服务器 D:\yanban-1.3.27 同版，未同步回服务器、未发布、未推 GitHub）。

## 一项一项状态
1. 前端浅灰白卡磨砂定版 — 复刻页已做，等主人确认（本轮未动风格）。
2. 项目选文件夹建、群窗口多 bot — 复刻页已做；后端真接通未验。
3. Orca bot 按钮用量 — 复刻页已做；后端未验。
4. 插件 ZCode、删专家技能连接器 — 复刻页已做。
5. 角色库内置 bot、agency-orchestrator 推荐 — 机制查清，待施工。
6. 后端 Go+Wails 重写清冗余 — 盘点完成见 RUST-GO-MAP-20261228.md：188 个 .rs，A 已有等价可删 93（其中 44 带安卓牵连不能直删）、B 未转换需 Go 重写 51（pairing 整组、orchestration、local_model/onnx、更新签名、voice_engine 等）、C 移动端保留 44。一夜全重写不现实，未删任何 Rust，未冒充完成；删除顺序与优先级在对照表。
7. Magpie 模型测 — 本机无 Magpie（在云服务器 127.0.0.1:3425），未真测；代码路径 wails_magpie_models.go 已在。DeepSeek API 修 — 已修：前端桥改走结构化拉取接口（旧桥返回裸数组导致 undefined/[object Object] 类显示）、API Key 粘贴包装清理（Bearer/引号）、格式校验结构化报错、模型列表嵌套形状兼容。改动 13 文件 +572/-136，新增 Go 测试与 JS 契约测试。
8. 假功能页面错误全查 — 已查并小修（orchestration/task23/wails-projects/wails-room-bridge/index 等）；大项待逐项施工，未全清。
9. 逐功能验收发布 — 未发布。Windows 交叉 vet 通过（GOOS=windows go vet . exit 0），JS 契约测试 pass 1/1。真机 GUI、真模型、真微信、UAC 均未验。

## 未验/待主人
- Magpie 真模型、DeepSeek 真 key、服务器同步、前端确认、Rust B 类重写排期。
