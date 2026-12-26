# 语音输入 / 语音通话修复说明（2026-12-26）

主人反馈「语音和语音通话一个都用不了」。查实不是引擎坏了，是 Go/Wails 版
两条链路根本没接上；本次接回真实现，未发布。

## 根因（逐条实查）

1. **语音通话按钮点了没反应**：空输入时发送钮是语音对话钮，`index.html`
   调 `window.__t18.openVoiceMode()`；而 `task18-bridge.js` 开头
   `if (!tauri || !tauri.core) return;`——Wails 没有 `__TAURI__` 运行时，
   整桥直接退出，`__t18` 永不注册，点击被静默吞掉。
2. **语音输入（麦克风）是占位**：主输入框麦克风 `onclick` 写死
   `toast('语音功能（占位）')`；`productivity.js` 里那套 Web Speech
   听写根本没被 `index.html` 加载。
3. **协作听写写死不可用**：`wails-room-bridge.js` 的 `voice_status`
   返回 `{recognition_available:false}`、`voice_stt_start` 直接抛
   「尚未迁移到 Go 版」；`index.html` 协作听写还等永远不会来的
   `yanban://voice/stt` Tauri 事件。
4. **后端没有通话链路**：`wails_voice.go` 只有大肥鱼离线生成
   （status/speak/sing），没有 STT、没有通话 TTS、没有
   voice_status/voice_tts/voice_stt_* 对应接口，前端调什么都落空。

## 修法（真可用：Windows 系统语音 SAPI，离线）

- 后端 `wails_voice_call.go` 接进现有 `POST /migration/voice`：
  `call-status / tts / preview / set / stt-start / stt-stop / stt-poll /
  transcribe / open-mic-settings / model-*`。
  - 识别：`System.Speech` zh-CN 识别器 + DictationGrammar，默认麦克风，
    partial/result/error 事件行经 Go 队列、前端 250ms 轮询。
    启动等引擎 ready/error，失败当场如实报错，不假装在听。
  - 合成：`SpeechSynthesizer` 选本机音色（优先中文 Huihui）生成 WAV
    base64 返回前端播放；语速四档映射 SAPI Rate。
  - 状态以本机实测枚举为准：没中文识别器/没音色就如实报不可用+原因，
    前端显示原因并给打字兜底，不写死可用。
  - 设置（免提/按住说话、语速、音色）落盘 `voice-call.json`，重启保持。
- 前端新桥 `ui/voice-bridge.js`（`index.html` 已加载）：
  - 通话钮开浮层：问候 TTS → 听写 → 识别整句自动发
    `/migration/chat`（compatible 模型优先，没配模型走 fixture 且回复
    自带「离线模拟」标注）→ 回复 TTS 朗读 → 继续听；点按打断、静音、
    按住说话、打字兜底、系统麦克风设置入口齐全。说话前先停识别防回声
    自听；识别置信度 <0.25 不发送、提示再说一遍。
  - 主输入框麦克风：真听写进当前输入框，partial 预览、整句落字，
    再点停止，可改可发。
  - 协作输入框麦克风：同一引擎听写进协作框（替换旧 Tauri 事件版）。
  - `wails-room-bridge.js` 的 voice_* 命令改走真后端，不再写死不可用。

## 大肥鱼权重（服务器实查 2026-12-26）

`D:\yanban\voice-dafeiyu`：说话权重齐（gpt.pth 3,484,663,079B、
s2mel.pth 1,202,198,223B、母带 513,678B、speak.py、venv）。
顺带逮到就绪清单的真 bug：`feat1.pt`/`feat2.pt` 实测只有
57,170B / 374,866B，清单门槛写了 1MB，权重齐了也永远报未就绪
（服务器真生成用的就是这两件）；门槛已改到实测值下限，
`call-status` 在服务器上 `dafeiyu.speaking_ready=true`；
唱歌权重在（.pth 55,182,694B / .index 69,497,259B）但 `sing.py`
缺失，唱歌转换仍未验。权重约 9GB、许可不许随包分发、CPU 生成
4 秒音频约 15 分钟（RTF≈220），**不适合实时通话**：音色列表里
大肥鱼与 VoxCPM2「生活静姐」明标「即将推出」、不可选、下载按钮
禁用并写明原因；选它们后端直接拒绝。通话/听写走系统语音，不冒充克隆音色。

## 验证记录

- 服务器 SAPI 闭环实测：枚举到 `MS-2052-80-DESK zh-CN` 识别器 +
  `Microsoft Huihui Desktop` 音色；TTS「你好主人，我是研伴，语音通话
  测试。」生成 WAV 214,070B；STT 转写该 WAV 得「你好主人我是严办语音
  通话特许」conf=0.42（系统听写质量一般，专名易错——听写可编辑、
  通话有低置信门控，如实标注不吹）。
- STT 事件脚本（与产品同一脚本，文件输入版）服务器实跑：
  ready → 多条 partial → result(conf=0.423) 事件行齐全。
- 出货 Go 代码编译 Windows 测试 exe 送服务器实跑：probe 枚举、
  synthesize（Huihui，214,070B）、transcribe（conf=0.423）全通；
  无麦克风会话 `stt-start` 如实报错「请确认麦克风已连接且研伴有
  麦克风权限」，不假装在听。
- 隔离模块 `go vet` + 14 个语音用例全过（新 7：状态诚实性/不可用
  原因/TTS 与设置落盘/STT 启停轮询/启动失败上抛/中间件/UI 接线
  防占位回归；旧 7 大肥鱼链路不回归）。Linux 全包 test 仍被
  gtk4/webkitgtk 系统库挡（既有问题）；`GOOS=windows go vet .` 全包过。
- `node --check`：voice-bridge.js、wails-room-bridge.js、index 内联
  脚本均过。

## 未验项（不许冒充已验）

1. 主人机器真麦克风听写 + 通话全程（服务器 SSH 会话无麦克风/无交互
   桌面，麦克风权限弹窗、回声、识别质量须主人机器实测；若主人机器
   没装中文语音包，界面会如实提示并引导系统设置）。
2. 通话回复走 `/migration/chat` compatible 模型需主人已配模型通道；
   未配时 fixture 回复自带模拟标注。
3. 大肥鱼唱歌转换（sing.py 缺失、无演唱干声样本）。
4. 未发布、未打包；等父级统一验收发布。
