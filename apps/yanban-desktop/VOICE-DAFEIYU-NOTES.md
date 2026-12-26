# 大肥鱼语音真用落地说明（2026-12-26）

主人确认音色 `dafeiyu-voice-model`，说话 + 唱歌两链路。结论先行：
**点击下载可选包（不塞安装包）+ 本地推理接线已落地**；说话链路服务器
CPU 真生成此前已验（见 CONTROL-VOICE-NOTES 第六节），唱歌链路本次
补齐 `sing.py` 并在服务器真跑（记录见文末验证区）。

## 仓库许可与可下载资产（2026-12-26 实查原文）

`HeXiaoShu520/dafeiyu-voice-model`（main，无 Release，仓库约 122MB）：

| 资产 | 大小 | 用途 |
| --- | --- | --- |
| `speaking_indextts/dafeiyu_ref_merged.wav` | 513,678B | 说话主音色母带 10.7s |
| `speaking_indextts/dafeiyu_emo_lively.wav` | 679,724B | 说话情绪母带 14.16s |
| `singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced_50e_2050s.pth` | 55,182,694B | RVC v2 唱歌权重 40kHz |
| `singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced.index` | 69,497,259B | FAISS 索引 |
| `demos/*.mp3` ×5 | 约 2.3MB | 试听，不下载 |

许可三层，必须分开说：

1. 仓库带 **MIT LICENSE**（Copyright 何小书），但 README「授权与声明」
   限定**学习与个人娱乐交流，禁止未经授权商业牟利、冒充真人**，声音
   原作者授权的是开源学习/个人娱乐。MIT 与使用限制不一致。
2. 说话底层 **IndexTTS-2 代码与权重受 bilibili Model Use License**
   约束：月活 1 亿 / 年营收 10 亿门槛需另行授权，再分发须传递许可并
   保留协议文本，不得用于改进其他商业 AI 模型。
3. 唱歌辅助权重 contentvec / rmvpe 来自 Applio 官方 HF 仓库，Applio
   代码 **MIT**（Copyright AI Hispano），架构子集 adapted 并保留许可
   文本（`voice_assets/rvc/APPLIO-LICENSE.txt`）。

因此：**不随公开安装包分发**（随包开关仍被许可门挡住）；用户在语音
设置里点击下载后，才从原仓库/官方源下载到本机
`%APPDATA%\cn.yanban.app\voice-dafeiyu`，界面下载前明说体积与许可
限制。说话权重走 ModelScope 官方镜像 `IndexTeam/IndexTTS-2`（与 HF
同 sha256），辅助模型走 ModelScope/hf-mirror，大肥鱼文件走 GitHub
raw（gh-proxy 镜像优先、raw 兜底），**全部大小 + sha256/git-blob
哈希钉死校验**，校验不过删残片报错。

## 可选包设计（`wails_voice_pack.go`）

- 两包分开下：**说话包约 8.9GB**（IndexTTS-2 权重 5.9GB + 辅助模型
  w2v-bert/semantic codec/CAMPPlus/BigVGAN 约 3.0GB + 母带），
  **唱歌包约 0.7GB**（RVC 权重/索引 + contentvec 378MB + rmvpe
  181MB）。共用运行时首次一并安装：uv 0.14.0（哈希钉死）→ CPython
  3.11 → venv → torch 2.8.0（检测到 NVIDIA 装 cu128 版、否则 CPU 版，
  阿里云轮子源）+ 依赖（含 faiss-cpu 1.12.0）→ IndexTTS 源码钉
  commit `d9e41aac`（服务器真生成验过的版本）只解推理子集。
- 断点续传（小文件 `.part` + Range；大文件 8 路 16MB 分片并行 + 分片位图续传，hf-mirror 单连接实测约 100KB/s 必须分片）、3 文件并行、进度/速度/当前文件轮询、
  取消、删除（只删清单文件与已知目录，不碰用户其他文件）、失败重试
  续传；安装日志落 `pack-install.log`。
- 就绪真相：链路文件齐 + 运行时（venv python）齐才算可用；未下载时
  音色不可选并指引下载，不再标「即将推出」冒充。VoxCPM2 仍未打包，
  明标即将推出（不在本次范围）。

## 两条推理链路

- **说话**（`voice_assets/speak.py`）：IndexTTS-2 参考克隆，情绪母带
  alpha 0.6；有 CUDA 自动 FP16，CPU 线程默认全核。通话里选大肥鱼后
  TTS 真走克隆生成（`engine=dafeiyu_indextts2`）；设置面板可输入文字
  试生成（异步任务 + 轮询，不堵界面）。**速度如实**：服务器 Xeon CPU
  实测 RTF 约 220、一句话约 15 分钟，不适合实时通话节奏；有 NVIDIA
  显卡的机器装 CUDA 版后快得多（主人机器未验）。
- **唱歌**（`voice_assets/sing.py` + `voice_assets/rvc/`）：RVC v2
  音色转换，ContentVec 特征 + FAISS 检索（index_rate 0.6）+ RMVPE
  音高 + protect 0.45 + 响度包络 0.5，参数按仓库 README 推荐；
  长音频 25 秒分块交叉淡化。**输入必须是已有演唱干声 WAV**（设置
  面板选文件 + 升降调，男声翻唱常用 +12），纯歌词/朗读不冒充唱歌，
  接口层强制拒绝无输入。

## 改动文件（只动 voice 相关）

- `wails_voice_pack.go`（新）：清单/下载/运行时安装/异步生成任务。
- `wails_voice.go`：唱歌就绪清单补 aux+sing.py、说话补源码标记、
  `model-status/download/cancel/delete` 真接、`dafeiyu-speak/sing/
  job-status` 任务接口、生成前运行时门。
- `wails_voice_call.go`：大肥鱼音色下载就绪后可选、通话 TTS 真克隆、
  模型盒状态真数据。
- `ui/voice-bridge.js`：下载按钮（说话/唱歌分开）/进度/取消/删除、
  说话试生成、唱歌选干声转换控件（JS 注入，不改 index.html）。
- `voice_assets/speak.py`、`voice_assets/sing.py`、`voice_assets/rvc/`
  （Applio MIT 架构子集 + 许可文本）。
- 测试：`wails_voice_pack_test.go`（新）+ 旧语音测试预期更新。

## 验证记录

- 隔离模块 `go vet` + 语音单测全过（清单完整性/断点续传/哈希拒绝/
  git-blob/删除范围/任务状态机 + 旧 14 个）；全包 `GOOS=windows
  go vet .` 过；`node --check ui/voice-bridge.js` 过。Linux 全包
  test 仍被 gtk4/webkitgtk 系统库挡（既有问题）。
- 说话真生成：2026-12-26 中午服务器 CPU 已验（4.145 秒音频、哈希
  见 CONTROL-VOICE-NOTES），本次 `speak.py` 仅加 CUDA 自动选择，
  CPU 路径不变，未重跑 15 分钟生成。
- 唱歌真跑（2026-12-26 服务器 CPU，Xeon E5-2680 v4）：补齐
  contentvec（378,342,945B，sha256 `d8dd400e…4854e`）+ rmvpe
  （181,184,272B，sha256 `6d62215f…c193`）并校验——注意 HF ETag 是
  xet 哈希不是 sha256，清单哈希已按全量下载实测修正。faiss-cpu
  1.12.0 装入 venv。输入为合成演唱干声样本（元音式谐波+共振峰+
  颤音唱 C4-E4-G4-E4-C4，5.5 秒，`acceptance/sung-input-synth.wav`，
  只验管线不冒充真人演唱）：`sing.py` 真跑成功，模型加载 8.4s、
  转换 22.5s、总 39.2s，输出 `acceptance/sing-acceptance-20261226.wav`
  438,444B、40kHz、5.48s、RMS -12.47dBFS、峰值 0.67、sha256
  `00bcb5f5…c8fd`（本地副本哈希一致）；逐音 YIN 中位音高
  261.7/329.5/392.3/329.9/261.9Hz 与输入音阶一致，音高保持、
  f0 有声比 1.000。

## 未验项（不许冒充已验）

1. 主人机器真下载全程（8.9GB + 运行时安装、CUDA 版 torch、显卡生成
   速度）——服务器是 CPU 且权重已在，下载器逻辑单测覆盖续传/校验，
   真机网络与 VC++ 运行库环境未验。
2. 真人演唱干声的唱歌质量（本次样本为合成元音音阶，只验管线真跑、
   音高保持与输出有效性；主人给一段干声后可再验音质）。
3. 通话中大肥鱼 TTS 的等待体验（CPU 机器一句话十几分钟，界面有
   说话态与打断，但节奏不适合实时对话，已在音色说明明说）。
4. 未发布、未打包；等父级统一验收发布。
