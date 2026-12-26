# 电脑操控 + 大肥鱼语音 落地说明（第三阶段子任务4，2026-12-26）

文件：`wails_control.go` / `wails_control_test.go` / `wails_voice.go` /
`wails_voice_test.go` / 本文件。未改 `wails_main.go`，集成行见文末。

## 一、电脑操控

### 状态机（真实现，Linux 可测）
- 授权开关默认关（`off`）。打开只进 `standby` 待命：**零捕获**——待命态
  `Capture` 直接返回 `errControlZeroCapture`、动作返回 `errControlNotActive`，
  驱动层零调用（测试用计数 fake driver 断言）。
- 只有任务明确 `BeginTask(task_id)` 才进 `active`，同时启动 Esc 监听；
  Esc 监听起不来则拒绝进入操控态（不许无急停地操控）。
- Esc / `Stop` / 撤销授权 → 立即回待命（或 off），待确认动作一并清除，
  旧确认 id 不能再批准。
- 危险动作确认门（接口层）：`alt+f4`、`win+r`、`ctrl+alt+delete` 等组合键，
  以及含 `rm -rf`、`shutdown`、`powershell -enc`、`reg delete` 等疑似命令的
  输入文本，先生成 pending（60 秒过期）返回 `needs_confirmation`，确认前
  驱动零调用；拒绝/过期/Esc 后一律不执行。审计日志只记动作摘要与文本长度，
  不回显输入全文。
- 无持续捕获/视频流：截屏是单次动作，`snapshot.capturing` 恒 false，如实标注。

### Windows 驱动（真注入/真截屏，过渡实现）
本子任务限定只写 5 个文件、不能新增 `_windows.go`，所以驱动用跨平台可编译的
PowerShell + user32 P/Invoke 实现（`windowsControlDriver`，EncodedCommand 传脚本、
文本走环境变量防注入）：
- 截屏：`System.Windows.Forms` VirtualScreen + `Graphics.CopyFromScreen` → PNG。
- 鼠标：`SetCursorPos` + `mouse_event`（移动/单击/双击/右键/中键/滚轮）。
- 键盘：`keybd_event` 组合键；文本用 `SendInput` + `KEYEVENTF_UNICODE`
  （中文可输入，不走剪贴板、不污染用户剪贴板）。
- Esc：短命进程轮询 `GetAsyncKeyState(VK_ESCAPE)`，按下即回调停机；
  进程若立即退出视为监听不可用并拒绝开操控。

服务器实测（2026-12-26，测试 exe 送 `D:\yanban\voice-dafeiyu\tmp\` 在 SSH
会话跑）：移动鼠标成功、Esc 监听启动成功；**截屏失败**，错误
`CopyFromScreen: The handle is invalid`——SSH 会话没有交互桌面（会话隔离），
不是代码假状态，错误如实返回。截屏必须在用户已登录的交互桌面会话里验，
这一项**未验**，需主人机器或服务器 RDP 登录会话实测。

### 差在哪 / 后续路径（不许假装已完成）
1. 每次动作起一个 PowerShell 进程，延迟约数百毫秒级；高频连续操控
   （拖拽轨迹、逐帧看屏）不适合。原生驱动应拆 `wails_control_windows.go`
   用 `syscall.NewLazyDLL("user32.dll")` 直调 SendInput / GetAsyncKeyState，
   截屏用 GDI BitBlt 或 DXGI Desktop Duplication；接口 `controlDriver`
   已隔离，替换实现不动状态机。需要父级批准新增该文件。
2. 危险判定是黑名单式（组合键 + 命令文本特征），挡不住"点开设置逐项删"
   这类语义危险；任务层应把删除/发送/支付类语义动作也标危险走确认门
   （当前接口靠分类器，未提供调用方强制标记字段，后续可加 `force_confirm`）。
3. UAC 安全桌面、锁屏、管理员权限窗口：普通权限进程注入会被 UIPI 挡，
   当前只会如实报错，未做提权路径（也不应默认提权）。
4. 多显示器坐标用 VirtualScreen 全局坐标（含负坐标屏时 move 的 x/y 校验
   下限 0 会挡负坐标，集成时如需支持副屏在左/上要放宽校验）。

## 二、大肥鱼语音评估

### 服务器现状（2026-12-26 实查 `D:\yanban\voice-dafeiyu`）
- 已有：独立 Python 3.11.13、uv 0.14.0、主音色母带
  `reference/dafeiyu_ref_merged.wav`（513,678 字节）。
- 主母带校验通过：git blob SHA-1 与仓库 meta 一致
  （`f13254a786c501264c99fe49e44a0ad03335126d`），24kHz/单声道/16bit，
  10.70 秒，RMS -23.4 dBFS，峰值 -5.88 dBFS，无削波。
- 情绪母带 `dafeiyu_emo_lively.wav` 此前只有 .meta.json、本体缺失；
  本次已下载补齐（679,724 字节，与仓库清单一致）。
- `index-tts-src.zip`（7.2MB）是下载超时残片，zip 中央目录缺失、打不开；
  日志证实此前 `huggingface.co` 与 `codeload.github.com` 均超时。
- 说话权重、唱歌权重此前均不在服务器上。

### 连通性实测（决定说话链路能不能跑）
- 服务器 → `huggingface.co`：超时（15s 无响应）；→ `pypi.org`：超时。
- 服务器 → `hf-mirror.com`：通；单连接拉 `gpt.pth` 约 235 KB/s，
  4 路并行分片聚合约 1.7 MB/s。
- 服务器 → `github.com` / raw：通（730ms）。
- IndexTTS-2 权重总计约 5.9 GB（HF `usedStorage` 实查）：单连接约 7 小时，
  并行分片约 1 小时，且还要装 torch CPU 等依赖（PyPI 直连超时，需换镜像源），
  之后 CPU 推理（Xeon E5-2680 v4 / 32GB）速度未验、IndexTTS-2 官方推荐
  NVIDIA 显卡（说话约 5.1GB 显存）。
- **结论：本次未生成说话音频。** 卡点是权重下载带宽 + 依赖源 + CPU 推理未验，
  不是参考音频问题。没有拿任何现成音频冒充生成结果，
  `acceptance/` 未放语音产物。

本次已在服务器启动后台续传（`download-assets.ps1` 经 WMI 脱离 SSH 会话运行，
日志 `download.log`；注意 Start-Process 随 SSH 会话被回收，必须用 WMI/计划任务）：
唱歌 `.pth`（55MB）+ `.index`（69MB）、IndexTTS-2 的
`config.yaml` / `bpe.model` / `LICENSE.txt`。GitHub raw 实测仅约 24 KB/s，
唱歌权重两件套预计约 85 分钟，下完与否看 `download.log` 的 ALL_DONE，
本次汇报时仍在下载中、未完成。大权重（gpt/s2mel/qwen）
未启动——需要父级决定是否接受约 1 小时并行分片下载 + 镜像装 torch 的投入；
路径已摸清：hf-mirror 分片并行 + PyPI 镜像（如清华源）装 CPU 版 torch。

### 唱歌链路（只评估，不冒充）
- 仓库 `singing_rvc_v2_girl/`：RVC v2 权重 52.6MB + FAISS 索引 66.3MB，
  40kHz/HiFi-GAN/RMVPE/ContentVec，配合 Applio 类 RVC 推理。
- 本质是**音色转换**：输入已有演唱干声（最好先 UVR5 分离人声），
  输出大肥鱼音色演唱。接口层 `Sing` 强制要求输入 WAV 文件，
  纯文本直接拒绝并说明原因；不存在"输入歌词唱出来"。
- 本次未跑唱歌转换（权重下载中、RVC 推理环境未装），未验。

### 许可结论（实查原文）
- 仓库 `HeXiaoShu520/dafeiyu-voice-model` 带 MIT LICENSE（Copyright 何小书）。
- 但 README「授权与声明」限定：学习与个人娱乐交流，禁止未经授权商业牟利、
  冒充真人；声音原作者授权的是开源学习/个人娱乐。MIT 与使用限制不一致。
- 说话底层 IndexTTS-2 权重另受 **bilibili Model Use License** 约束
  （HF 仓库 LICENSE.txt 实查）：月活 1 亿 / 年营收 10 亿门槛需另行授权，
  再分发须向下游传递许可并保留协议文本，不得用于改进其他商业 AI 模型。
- **结论：不随公开安装包分发。** `wails_voice.go` 的随包开关默认关，
  且被许可门挡住：`SetBundleWithInstaller(true)` 一律拒绝并返回原因；
  模型资源只能用户自行下载到本机目录后启用。若日后取得原作者 +
  bilibili 明确分发授权，再改 `BundleAllowed` 并保留许可文本。

### 接口层（`wails_voice.go`）
- `Status()`：两条链路分别报就绪/缺失清单；文件存在但明显小于预期
  （下载残片）标 `incomplete download` 不算就绪；情绪母带缺失不阻断说话
  （README 允许不开 Emotion Audio）；附主母带 WAV 实测解析与许可状态。
- `Speak(text, out)` / `Sing(inputWAV, out, pitch)`：未就绪报错并列缺失项、
  不产生文件；就绪后调 `voiceRunner`（默认找模型目录下 `speak.py`/`sing.py`
  + Python 运行时，脚本约定 `--root/--text|--input/--out/--pitch`），
  输出再校验是合法 WAV 才算成功。推理脚本本身尚未落地（等权重与依赖），
  缺失时如实报错。
- HTTP：`POST /migration/voice`，action = status|speak|sing|set-bundle。

## 三、验证记录
- `GOOS=windows go vet .` 全包通过。
- Linux 全包 vet/test 被既有 wails 依赖挡住（缺 gtk4/webkitgtk-6.0 系统库，
  与本子任务无关）；本子任务 4 个文件抽到隔离模块 `go vet` + `go test`
  全过（操控 8 个、语音 7 个用例）。
- Windows 真驱动在服务器 SSH 会话实跑：move/Esc 监听成功，截屏因会话隔离
  如实失败（见上）。

## 四、未验项
1. 交互桌面会话真截屏、真点击/输入落到目标应用、Esc 真按下停机
   （需主人机器或 RDP 会话）。
2. 说话链路 CPU 生成音频（权重未下完、torch 未装、推理脚本未写）。
3. 唱歌链路 RVC 转换（权重下载中、推理环境未装、无测试干声）。
4. 前端页面未接（本子任务只做接口层）。

## 五、集成需加的行（父级在 wails_main.go 统一加）
```go
control := newControlService(nil) // 默认关、待命零捕获
voice := newVoiceService(filepath.Join(dir, "voice-dafeiyu"), nil)
// 中间件链里（顺序任意，建议靠外层）：
// next = control.middleware(voice.middleware(next))
```
模型根目录布局约定（用户自行下载放置，不随包分发）：
`reference/*.wav`、`checkpoints/*`（IndexTTS-2 权重）、
`singing/*.pth|*.index`、`speak.py` / `sing.py`、`python/` 运行时。
服务器现有目录 `D:\yanban\voice-dafeiyu` 已按此布局在补齐
（singing/、checkpoints/ 本次新建）。

## 六、第四阶段实测（2026-12-26 中午，服务器 CPU 真生成）

- 权重全部下完并校验：说话主权重走 ModelScope `IndexTeam/IndexTTS-2`
  （与 HF 同 sha256，实测单连接约 14MB/s、8 路分片约 22MB/s；
  hf-mirror 实际 308 跳回 huggingface.co，单连接约 0.88MB/s）。
  gpt.pth 3,484,663,079B sha256 `baaaeb8b…c602a4`、
  s2mel.pth 1,202,198,223B `aae1bb12…b636`、
  qwen model.safetensors 1,192,135,096B `11293257…6641`，其余小文件同法校验。
- 真生成还必需辅助模型（不在 5.9GB 内，已一并下完校验）：
  w2v-bert-2.0 model.safetensors 2,322,063,736B `eb890c96…043`、
  MaskGCT semantic_codec 177,183,712B `ec947271…ddf2`、
  CAMPPlus 28,036,335B `3388cf5f…ada8`、
  BigVGAN generator 449,228,171B `e95ba259…0ced`（hf-mirror 并行约 6.8MB/s）。
  布局 `checkpoints/hf_cache/…`，`wails_voice.go` 就绪清单已加入这四项 + speak.py。
- 唱歌权重下完校验（gh-proxy 并行；raw.githubusercontent 实测约 25KB/s）：
  `.pth` 55,182,694B git-blob `bb6150e4…e1d`、`.index` 69,497,259B
  git-blob `9917dff4…f1a`。pth 可 torch.load：RVC v2、40kHz、f0=True、
  457 张量约 27.5M 参数；index 为 FAISS `IwFl` 头。
  **唱歌转换未验**：服务器与本地均无已有演唱 WAV 样本，RVC 推理环境未装；
  不拿朗读冒充。需主人给一段演唱干声后另验。
- 依赖：`venv`（Python 3.11.13）+ torch/torchaudio 2.8.0+cpu（阿里云轮子）
  + pyproject 推理依赖（阿里云 PyPI）。干净服务器缺 VC++ 运行时导致
  torchaudio 加载失败，已装 vc_redist.x64 后正常。IndexTTS-2 源码在
  `index-tts/`（commit d9e41aac，排除 facodec 的 bst.t7），推理脚本 `speak.py`
  （CPU、离线、显式 aux_paths、use_qwen_emo=False，情绪走 emo 母带 alpha 0.6）。
  `pythonVoiceRunner` 已改 venv 优先于裸 python。
- CPU 真生成验收（Xeon E5-2680 v4 / 32GB，28 线程）：
  文本「你好，我是大肥鱼，这是研伴语音验收。」→
  `D:\yanban\voice-dafeiyu\acceptance\speak-acceptance-20261226.wav`
  182,828B，22050Hz/单声道/16bit，4.145 秒，RMS -20.6dBFS，峰值 -1.30dBFS，
  sha256 `b2d449dd70992cbe9c7ce1f37415df4a8b9887f3d12b9e205ee9dfb16c915ff9`；
  本地证据副本 `acceptance/speak-acceptance-20261226.wav`（哈希一致）。
  耗时：模型加载 91.6s，推理 913.2s（GPT 574s + s2mel 229s + BigVGAN 28s），
  RTF 约 220——CPU 能跑通但极慢，产品上须明确标注/走 GPU 或云端，
  不能当实时语音卖。日志 `acceptance/speak.log`，下载日志 `dl.log`
  （DL_ALL_DONE ok=True），安装日志 `install.log`。
- 许可门不变：`BundleAllowed=false`，不随包分发；权重只在服务器
  `D:\yanban\voice-dafeiyu`（checkpoints+singing 合计约 9.0GB）。
