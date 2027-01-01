# 研伴 1.3.40

## 新增
- Codex 快速模式（Fast）：模型选择器里的 Codex 模型行（含 Codex CLI 与 Magpie 中的 Codex 模型）新增小闪电按钮，点一下开启/关闭；鼠标悬停显示加速倍率与「用量更多」提示
- 开启 Fast 后，弹层里的「思考强度」滑杆切换为加速态：气泡流动明显加快、颜色由绿蓝渐变到右端深紫，思考档位本身不变
- Fast 开关按「来源 + 模型」分别记忆，切到 Claude、Kimi 等不支持 Fast 的模型自动隐藏，切回已开启的 Codex 模型自动恢复；回复生成过程中切换会提示「快速模式将于下一条消息生效」
- Codex CLI 通道以 `--service-tier fast` 调用；Magpie 等 HTTP 兼容通道按模型返回的 Fast 档位 id（如 `priority`）在请求体写入 `service_tier`；委派与定时任务同样支持携带服务档位
- 模型目录透传 Codex / Magpie 的 `service_tiers`、`additional_speed_tiers` 与 `owned_by` 元数据，前端据此判断是否支持快速模式
- 兼容兜底：若连接的后端尚未升级、不认 `service_tier` 字段，前端会自动去掉该字段按标准模式重发一次并提示，不会让发送失败

## 安装说明
- 安装包文件名：`yanban-1.3.40-setup.exe`
- 支持从 1.3.36 及以上版本在应用内直接在线升级（检查更新 → 下载 → 校验 → 安装并重启），项目和设置保留
