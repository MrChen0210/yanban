package main

// 大肥鱼语音（dafeiyu-voice-model）状态/接口层。
//
// 两条链路严格分开，不许互相冒充：
//   - 说话：IndexTTS-2 参考音频克隆（speaking_indextts/ 两条母带 + 官方权重）。
//   - 唱歌：RVC v2 音色转换（singing_rvc_v2_girl/ 权重），输入必须是已有演唱
//     音频，接口层不接受纯文本，文字朗读不能当唱歌验收。
//
// 许可结论（2026-12-26 实查，详见 CONTROL-VOICE-NOTES.md）：仓库本身 MIT，
// 但 README 限定学习/个人娱乐、禁止未授权商业使用，且 IndexTTS-2 权重另受
// bilibili Model Use License 约束。因此 bundleWithInstaller 默认关且被许可门
// 挡住：未取得明确分发许可前，SetBundleWithInstaller(true) 一律拒绝，模型
// 资源只能由用户自行下载到本机目录后启用，不随公开安装包分发。
//
// 模型未就绪时所有生成接口如实报错并列出缺失文件，绝不返回假音频/假成功。

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// voiceFileSpec 是链路就绪所需的一个文件（相对模型根目录）。
type voiceFileSpec struct {
	Rel      string `json:"rel"`
	MinBytes int64  `json:"min_bytes"` // 小于此值视为下载不完整
	Note     string `json:"note,omitempty"`
}

var voiceSpeakingFiles = []voiceFileSpec{
	{"reference/dafeiyu_ref_merged.wav", 100_000, "说话主音色母带 10.7s"},
	{"reference/dafeiyu_emo_lively.wav", 100_000, "说话情绪母带 14.16s（可选但推荐）"},
	{"checkpoints/config.yaml", 100, "IndexTTS-2 配置"},
	{"checkpoints/bpe.model", 10_000, "IndexTTS-2 分词"},
	{"checkpoints/gpt.pth", 100_000_000, "IndexTTS-2 GPT 权重"},
	{"checkpoints/s2mel.pth", 100_000_000, "IndexTTS-2 s2mel 权重"},
	{"checkpoints/qwen0.6bemo4-merge/model.safetensors", 100_000_000, "情绪模型权重"},
	// feat1/feat2 实测只有 57,170B / 374,866B（2026-12-26 服务器真生成
	// 用的就是这两件），门槛写 1MB 会让权重齐了也永远报未就绪。
	{"checkpoints/feat1.pt", 10_000, ""},
	{"checkpoints/feat2.pt", 100_000, ""},
	{"checkpoints/wav2vec2bert_stats.pt", 1_000, ""},
	// 辅助模型（2026-12-26 服务器真生成实测必需，不在 5.9GB 主权重内）：
	{"checkpoints/hf_cache/w2v-bert-2.0/model.safetensors", 100_000_000, "w2v-bert-2.0 语义特征 2.32GB"},
	{"checkpoints/hf_cache/semantic_codec_model.safetensors", 10_000_000, "MaskGCT semantic codec"},
	{"checkpoints/hf_cache/campplus_cn_common.bin", 1_000_000, "CAMPPlus 说话人嵌入"},
	{"checkpoints/hf_cache/bigvgan/bigvgan_generator.pt", 10_000_000, "BigVGAN 声码器"},
	{"speak.py", 100, "说话推理脚本"},
	{"index-tts/indextts/infer_v2.py", 100, "IndexTTS-2 推理源码（官方仓库）"},
}

var voiceSingingFiles = []voiceFileSpec{
	{"singing/my_dafeiyu_v8_pure_balanced_50e_2050s.pth", 10_000_000, "RVC v2 唱歌权重 52.6MB"},
	{"singing/my_dafeiyu_v8_pure_balanced.index", 10_000_000, "RVC FAISS 索引 66.3MB"},
	{"rvc-aux/contentvec/pytorch_model.bin", 100_000_000, "ContentVec 特征提取 378MB"},
	{"rvc-aux/contentvec/config.json", 100, "ContentVec 配置"},
	{"rvc-aux/predictors/rmvpe.pt", 100_000_000, "RMVPE 音高提取 181MB"},
	{"sing.py", 100, "唱歌推理脚本"},
}

// 情绪母带缺失不阻断说话（README：可不开启 Emotion Audio），单独标注。
const voiceOptionalSpeakingFile = "reference/dafeiyu_emo_lively.wav"

type voiceFileState struct {
	Rel     string `json:"rel"`
	Present bool   `json:"present"`
	Bytes   int64  `json:"bytes,omitempty"`
	Problem string `json:"problem,omitempty"`
}

type voiceChainState struct {
	Pack       string           `json:"pack,omitempty"`
	Ready      bool             `json:"ready"`
	State      string           `json:"state,omitempty"`
	ErrorCode  string           `json:"error_code,omitempty"`
	NextAction string           `json:"next_action,omitempty"`
	NextStep   string           `json:"next_step,omitempty"`
	Files      []voiceFileState `json:"files"`
	Missing    []string         `json:"missing,omitempty"`
}

type voiceLicenseState struct {
	RepoLicense        string `json:"repo_license"`
	UseRestriction     string `json:"use_restriction"`
	WeightsLicense     string `json:"weights_license"`
	BundleAllowed      bool   `json:"bundle_allowed"`
	BundleWithInstall  bool   `json:"bundle_with_installer"`
	BundleRefusal      string `json:"bundle_refusal,omitempty"`
	DistributionPolicy string `json:"distribution_policy"`
}

type voiceASRState struct {
	Supported  bool   `json:"supported"`
	Ready      bool   `json:"ready"`
	Runtime    string `json:"runtime,omitempty"`
	ErrorCode  string `json:"error_code,omitempty"`
	NextAction string `json:"next_action,omitempty"`
	NextStep   string `json:"next_step,omitempty"`
}

type voiceStatus struct {
	Root     string                    `json:"root"`
	Speaking voiceChainState           `json:"speaking"`
	Singing  voiceChainState           `json:"singing"`
	Packs    map[string]voicePackState `json:"packs"`
	License  voiceLicenseState         `json:"license"`
	// BATCH15: ASR 真实能力/运行时状态（不把未安装 transcribe.py 说成可用）。
	ASR voiceASRState `json:"asr"`
	// ReferenceWAV 是主音色母带的实测解析结果（文件在时才有）。
	ReferenceWAV *wavInfo `json:"reference_wav,omitempty"`
}

func (s *voiceService) asrState() voiceASRState {
	if _, ok := s.runner.(voiceTranscriber); !ok {
		return voiceASRState{
			Supported: false, Ready: false, ErrorCode: "asr_not_supported", NextAction: "install_asr_runtime",
			NextStep: "当前语音运行时不支持 ASR，请安装包含 transcribe.py 的语音运行时",
		}
	}
	if pr, ok := s.runner.(*pythonVoiceRunner); ok {
		if _, err := os.Stat(filepath.Join(s.root, "transcribe.py")); err != nil {
			return voiceASRState{
				Supported: true, Ready: false, Runtime: "python", ErrorCode: "asr_runtime_missing", NextAction: "install_asr_runtime",
				NextStep: "未找到语音运行时脚本 transcribe.py，请安装包含 ASR 能力的语音运行时/模型包后重试",
			}
		}
		if _, err := pr.pythonExe(s.root); err != nil {
			return voiceASRState{
				Supported: true, Ready: false, Runtime: "python", ErrorCode: "asr_python_missing", NextAction: "install_asr_runtime",
				NextStep: "未找到可用的 Python 运行时，请安装语音运行时依赖后重试",
			}
		}
		return voiceASRState{Supported: true, Ready: true, Runtime: "python:transcribe.py"}
	}
	return voiceASRState{Supported: true, Ready: true, Runtime: "injected"}
}

type wavInfo struct {
	SampleRate int     `json:"sample_rate"`
	Channels   int     `json:"channels"`
	Bits       int     `json:"bits"`
	DurationS  float64 `json:"duration_s"`
}

// parseWAVHeader 解析 RIFF/WAVE 头（fmt + data 块），不依赖外部库。
func parseWAVHeader(path string) (*wavInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 12)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, err
	}
	if string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	var info wavInfo
	var dataBytes int64
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(f, hdr[:]); err != nil {
			break
		}
		size := int64(binary.LittleEndian.Uint32(hdr[4:8]))
		switch string(hdr[0:4]) {
		case "fmt ":
			buf := make([]byte, size)
			if _, err := io.ReadFull(f, buf); err != nil {
				return nil, err
			}
			if size >= 16 {
				info.Channels = int(binary.LittleEndian.Uint16(buf[2:4]))
				info.SampleRate = int(binary.LittleEndian.Uint32(buf[4:8]))
				info.Bits = int(binary.LittleEndian.Uint16(buf[14:16]))
			}
		case "data":
			dataBytes = size
			if _, err := f.Seek(size, io.SeekCurrent); err != nil {
				return nil, err
			}
		default:
			if _, err := f.Seek(size, io.SeekCurrent); err != nil {
				return nil, err
			}
		}
		if size%2 == 1 {
			_, _ = f.Seek(1, io.SeekCurrent)
		}
	}
	if info.SampleRate == 0 || info.Channels == 0 || info.Bits == 0 {
		return nil, errors.New("WAV fmt chunk missing or invalid")
	}
	bytesPerSec := float64(info.SampleRate * info.Channels * info.Bits / 8)
	if bytesPerSec > 0 {
		info.DurationS = float64(dataBytes) / bytesPerSec
	}
	return &info, nil
}

// voiceRunner 执行真正的推理。默认实现调模型目录下的 Python 脚本；
// 脚本/运行时不存在时如实报错。测试可注入假 runner 验证接口层逻辑，
// 但假 runner 的成功不等于真模型验收（见 NOTES 未验项）。
type voiceRunner interface {
	Speak(ctx context.Context, root, text, outPath string) error
	Sing(ctx context.Context, root, inputWAV, outPath string, pitchShift int) error
}

// voiceTranscriber 是可选 ASR 能力接口。默认 pythonVoiceRunner 实现它并调用
// 模型根目录下的 transcribe.py；脚本不存在时如实报错，绝不伪造转写文本。
type voiceTranscriber interface {
	Transcribe(ctx context.Context, root, inputWAV, outTextPath string) error
}

type voiceService struct {
	mu      sync.Mutex
	root    string // 模型根目录（用户自行下载放置，不随包分发）
	runner  voiceRunner
	bundle  bool // 随包分发开关，默认关且被许可门挡住
	license voiceLicenseState

	// BATCH9: 语音可选包状态机与调用超时/取消字段（测试可覆盖 specs/callTimeout）。
	speakingSpecs   []voiceFileSpec
	singingSpecs    []voiceFileSpec
	callTimeout     time.Duration
	packMu          sync.Mutex
	packLoaded      bool
	packManifests   map[string]voicePackManifest
	packManifestErr map[string]string
	packActive      map[string]*voicePackActive
	packFailed      map[string]voicePackState
	httpClient      *http.Client
	packPhaseHook   func(pack, phase string)
	// BATCH10: 磁盘空间预检与断点续传测试钩子（默认走真实系统剩余空间/真实 HTTP）。
	freeSpace func(dir string) (int64, error)
	// BATCH15: 腾讯云 TTS 配置/账本/GPU 检测状态（密钥 DPAPI 加密落盘，仅内存解密）。
	// 本地 1.3.24：语音输入/通话状态 + 大肥鱼可选包真下载/任务
	// （wails_voice_call.go / wails_voice_pack_local.go）。
	call            *voiceCallState
	localPackMu     sync.Mutex
	localPack       voiceLocalPackState
	localPackCancel context.CancelFunc
	jobMu           sync.Mutex
	job             *voiceJob
	ttsMu           sync.Mutex
	ttsEndpoint     string
	ttsHTTPClient   *http.Client
	ttsNow          func() time.Time
	gpuOnce         sync.Once
	gpuCache        voiceGPUInfo
}

func newVoiceService(root string, runner voiceRunner) *voiceService {
	if runner == nil {
		runner = &pythonVoiceRunner{}
	}
	return &voiceService{
		root: root, runner: runner,
		call: newVoiceCallState(filepath.Join(filepath.Dir(root), "voice-call.json"), nil),
		license: voiceLicenseState{
			RepoLicense:    "MIT (HeXiaoShu520/dafeiyu-voice-model, LICENSE 实查)",
			UseRestriction: "README 限定学习与个人娱乐交流，禁止未经授权商业牟利/冒充真人",
			WeightsLicense: "IndexTTS-2 权重受 bilibili Model Use License 约束（大用户量/营收门槛、再分发须传递许可）",
			BundleAllowed:  false,
			BundleRefusal: "分发许可未确认：仓库 MIT 与 README 使用限制不一致，" +
				"且说话权重另有 bilibili 许可；未取得明确授权前不随公开安装包分发",
			DistributionPolicy: "用户自行下载模型到本机目录后启用；安装包不含第三方模型资源",
		},
	}
}

// SetBundleWithInstaller 是随包分发开关。许可门未开时开启一律拒绝并保持关闭。
func (s *voiceService) SetBundleWithInstaller(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on && !s.license.BundleAllowed {
		s.bundle = false
		return errors.New(s.license.BundleRefusal)
	}
	s.bundle = on
	return nil
}

func (s *voiceService) chainState(specs []voiceFileSpec, optionalRel string) voiceChainState {
	st := voiceChainState{Ready: true}
	for _, spec := range specs {
		fs := voiceFileState{Rel: spec.Rel}
		fi, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(spec.Rel)))
		switch {
		case err != nil:
			fs.Problem = "missing"
		case fi.IsDir():
			fs.Problem = "is a directory"
		case fi.Size() < spec.MinBytes:
			fs.Present = true
			fs.Bytes = fi.Size()
			fs.Problem = fmt.Sprintf("incomplete download: %d bytes, expect at least %d", fi.Size(), spec.MinBytes)
		default:
			fs.Present = true
			fs.Bytes = fi.Size()
		}
		if fs.Problem != "" && spec.Rel != optionalRel {
			st.Ready = false
			st.Missing = append(st.Missing, spec.Rel+" ("+fs.Problem+")")
		}
		st.Files = append(st.Files, fs)
	}
	sort.Strings(st.Missing)
	return st
}

func (s *voiceService) Status() voiceStatus {
	s.mu.Lock()
	bundle := s.bundle
	s.mu.Unlock()
	lic := s.license
	lic.BundleWithInstall = bundle
	speakingPack := s.packState("speaking")
	singingPack := s.packState("singing")
	speaking := s.chainState(s.specsFor("speaking"), voiceOptionalFileFor("speaking"))
	applyVoicePackChain(&speaking, speakingPack)
	singing := s.chainState(s.specsFor("singing"), "")
	applyVoicePackChain(&singing, singingPack)
	st := voiceStatus{
		Root:     s.root,
		Speaking: speaking,
		Singing:  singing,
		Packs: map[string]voicePackState{
			"speaking": speakingPack,
			"singing":  singingPack,
		},
		License: lic,
		ASR:     s.asrState(),
	}
	if info, err := parseWAVHeader(filepath.Join(s.root, "reference", "dafeiyu_ref_merged.wav")); err == nil {
		st.ReferenceWAV = info
	}
	return st
}

func applyVoicePackChain(chain *voiceChainState, pack voicePackState) {
	chain.Pack = pack.Pack
	chain.State = pack.State
	chain.ErrorCode = pack.ErrorCode
	chain.NextAction = pack.NextAction
	chain.NextStep = pack.NextStep
	if pack.State != "" && pack.State != "available" {
		// Ready 仍以真实文件校验为准，但状态机非 available 时不得冒充就绪。
		chain.Ready = false
	}
}

var errVoiceNotReady = errors.New("voice model not ready")

// Speak 生成说话音频。模型未就绪直接报错并列缺失项，不产生任何文件。
func (s *voiceService) Speak(ctx context.Context, text, outPath string) error {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 500 {
		return errors.New("text required, max 500 chars")
	}
	if outPath == "" {
		return errors.New("output path required")
	}
	st := s.Status()
	if !st.Speaking.Ready {
		base := fmt.Errorf("%w (speaking): missing %s", errVoiceNotReady, strings.Join(st.Speaking.Missing, "; "))
		return voiceErrorFromPack("speaking", st.Packs["speaking"], base)
	}
	err := s.runVoiceCall(ctx, "tts", func(callCtx context.Context) error {
		return s.runner.Speak(callCtx, s.root, text, outPath)
	})
	if err != nil {
		return err
	}
	if err := verifyOutputWAV(outPath); err != nil {
		return &voiceStateError{Code: "tts_output_invalid", NextAction: "retry", NextStep: "语音推理未产出有效 WAV，请检查模型运行日志后重试", Err: err}
	}
	return nil
}

// Sing 把已有演唱音频做音色转换。没有输入演唱音频一律拒绝——
// 唱歌链路不存在"输入歌词生成演唱"这回事，朗读不能冒充唱歌。
func (s *voiceService) Sing(ctx context.Context, inputWAV, outPath string, pitchShift int) error {
	if strings.TrimSpace(inputWAV) == "" {
		return errors.New("singing is voice conversion: an existing singing audio file is required, text alone cannot be sung")
	}
	if _, err := parseWAVHeader(inputWAV); err != nil {
		return fmt.Errorf("input singing audio invalid: %w", err)
	}
	if outPath == "" {
		return errors.New("output path required")
	}
	if pitchShift < -24 || pitchShift > 24 {
		return errors.New("pitch shift out of range (-24..24 semitones)")
	}
	st := s.Status()
	if !st.Singing.Ready {
		base := fmt.Errorf("%w (singing): missing %s", errVoiceNotReady, strings.Join(st.Singing.Missing, "; "))
		return voiceErrorFromPack("singing", st.Packs["singing"], base)
	}
	err := s.runVoiceCall(ctx, "sing", func(callCtx context.Context) error {
		return s.runner.Sing(callCtx, s.root, inputWAV, outPath, pitchShift)
	})
	if err != nil {
		return err
	}
	if err := verifyOutputWAV(outPath); err != nil {
		return &voiceStateError{Code: "sing_output_invalid", NextAction: "retry", NextStep: "唱歌音色转换未产出有效 WAV，请检查模型运行日志后重试", Err: err}
	}
	return nil
}

// Transcribe 是可选 ASR 契约：必须有合法输入 WAV、已安装支持 ASR 的运行时，
// 超时/取消真正传到 runner；输出必须是有效 UTF-8 非空文本，不伪造转写结果。
func (s *voiceService) Transcribe(ctx context.Context, inputWAV, outPath string) error {
	inputWAV = strings.TrimSpace(inputWAV)
	outPath = strings.TrimSpace(outPath)
	if inputWAV == "" {
		return &voiceStateError{Code: "invalid_args", NextAction: "provide_input_wav", NextStep: "请提供待转写的 WAV 音频路径", Err: errors.New("input wav required")}
	}
	if _, err := parseWAVHeader(inputWAV); err != nil {
		return &voiceStateError{Code: "asr_input_invalid", NextAction: "provide_input_wav", NextStep: "输入不是有效 WAV 文件，请重新选择音频", Err: fmt.Errorf("input audio invalid: %w", err)}
	}
	if outPath == "" {
		return &voiceStateError{Code: "invalid_args", NextAction: "provide_out_path", NextStep: "请提供转写文本输出路径", Err: errors.New("output path required")}
	}
	tr, ok := s.runner.(voiceTranscriber)
	if !ok {
		return &voiceStateError{Code: "asr_not_supported", NextAction: "install_asr_runtime", NextStep: "当前语音运行时不支持 ASR，请安装包含 transcribe.py 的语音运行时", Err: errors.New("voice runtime does not support ASR (transcribe.py not available)")}
	}
	if err := s.runVoiceCall(ctx, "asr", func(callCtx context.Context) error {
		return tr.Transcribe(callCtx, s.root, inputWAV, outPath)
	}); err != nil {
		return err
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		return &voiceStateError{Code: "asr_output_invalid", NextAction: "retry", NextStep: "ASR 未产出转写文本，请检查运行时日志后重试", Err: fmt.Errorf("asr output missing: %w", err)}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || !utf8.Valid(trimmed) {
		return &voiceStateError{Code: "asr_output_invalid", NextAction: "retry", NextStep: "ASR 输出为空或不是有效 UTF-8 文本，请检查运行时后重试", Err: errors.New("asr output empty or invalid UTF-8")}
	}
	return nil
}

func verifyOutputWAV(path string) error {
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 {
		return fmt.Errorf("voice runner produced no output file")
	}
	if _, err := parseWAVHeader(path); err != nil {
		return fmt.Errorf("voice runner output is not valid WAV: %w", err)
	}
	return nil
}

// pythonVoiceRunner 调模型根目录下的 speak.py / sing.py（由模型安装步骤放置，
// 约定参数见 NOTES）。脚本或 Python 不存在时如实报错，不伪造结果。
type pythonVoiceRunner struct {
	python string // 可注入，默认 root/python/.../python.exe 或 PATH 上的 python
}

func (r *pythonVoiceRunner) pythonExe(root string) (string, error) {
	if r.python != "" {
		return r.python, nil
	}
	// venv 优先：裸 python 运行时没有 torch 等推理依赖，
	// 2026-12-26 服务器实测依赖装在 root/venv，先选裸 python 会直接 ImportError。
	candidates := []string{
		filepath.Join(root, "venv", "Scripts", "python.exe"),
		filepath.Join(root, "venv", "bin", "python"),
		filepath.Join(root, "python", "cpython-3.11.13-windows-x86_64-none", "python.exe"),
		filepath.Join(root, "python", "python.exe"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	if p, err := exec.LookPath("python3"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("python"); err == nil {
		return p, nil
	}
	return "", errors.New("python runtime not found for voice model")
}

func (r *pythonVoiceRunner) run(ctx context.Context, root, script string, args ...string) error {
	scriptPath := filepath.Join(root, script)
	if _, err := os.Stat(scriptPath); err != nil {
		return fmt.Errorf("voice inference script %s not installed (model runtime not set up)", script)
	}
	py, err := r.pythonExe(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := r.newCommand(ctx, py, scriptPath, args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		tail := strings.TrimSpace(string(out))
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		return fmt.Errorf("voice inference failed: %w: %s", err, tail)
	}
	return nil
}

func (r *pythonVoiceRunner) newCommand(ctx context.Context, py, scriptPath string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, py, append([]string{scriptPath}, args...)...)
	hideConsole(cmd) // 语音推理为后台子进程，Windows 下不弹黑框
	return cmd
}

func (r *pythonVoiceRunner) Speak(ctx context.Context, root, text, outPath string) error {
	return r.run(ctx, root, "speak.py", "--root", root, "--text", text, "--out", outPath)
}

func (r *pythonVoiceRunner) Sing(ctx context.Context, root, inputWAV, outPath string, pitchShift int) error {
	return r.run(ctx, root, "sing.py", "--root", root, "--input", inputWAV,
		"--out", outPath, "--pitch", fmt.Sprint(pitchShift))
}

// Transcribe 走模型目录内可选的 transcribe.py；脚本不存在时 run 会如实报错，
// 不存在“假装识别成功”的路径。
func (r *pythonVoiceRunner) Transcribe(ctx context.Context, root, inputWAV, outTextPath string) error {
	if _, err := os.Stat(filepath.Join(root, "transcribe.py")); err != nil {
		return &voiceStateError{
			Code: "asr_runtime_missing", NextAction: "install_asr_runtime",
			NextStep: "未找到语音运行时脚本 transcribe.py，请安装包含 ASR 能力的语音运行时/模型包后重试",
			Err:      errors.New("ASR runtime not installed: missing transcribe.py"),
		}
	}
	return r.run(ctx, root, "transcribe.py", "--root", root, "--input", inputWAV, "--out", outTextPath)
}

// ---- HTTP 接口 ----

type voiceRequest struct {
	Action         string `json:"action"` // status|speak|sing|transcribe|set-bundle|pack_status|pack_download|pack_verify|pack_cancel|tts_status|tts_config|tts_synthesize|tts_stream
	Text           string `json:"text,omitempty"`
	InputWAV       string `json:"input_wav,omitempty"`
	OutPath        string `json:"out_path,omitempty"`
	PitchShift     int    `json:"pitch_shift,omitempty"`
	Enabled        *bool  `json:"enabled,omitempty"`
	Pack           string `json:"pack,omitempty"`
	ManifestURL    string `json:"manifest_url,omitempty"`
	ManifestPath   string `json:"manifest_path,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	// BATCH15: 腾讯云 TTS 配置与统一流式接口。
	Provider         string `json:"provider,omitempty"` // tencent（默认）| dafeiyu
	SecretID         string `json:"secret_id,omitempty"`
	SecretKey        string `json:"secret_key,omitempty"`
	Region           string `json:"region,omitempty"`
	VoiceType        int    `json:"voice_type,omitempty"`
	Codec            string `json:"codec,omitempty"`
	SampleRate       int    `json:"sample_rate,omitempty"`
	MonthlyCharLimit int    `json:"monthly_char_limit,omitempty"`
	Clear            bool   `json:"clear,omitempty"`
	// 本地 1.3.24 语音输入/通话与大肥鱼任务字段。
	Mode     string   `json:"mode,omitempty"`
	InputB64 string   `json:"input_base64,omitempty"`
	Rate     *float64 `json:"rate,omitempty"`
	VoiceID  *string  `json:"voice_id,omitempty"`
	// VoxCPM2 引擎（wails_voice_engine.go）：preset 音色档、path WAV 路径。
	Preset string `json:"preset,omitempty"`
	Path   string `json:"path,omitempty"`
}

func (s *voiceService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/voice" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return
		}
		var q voiceRequest
		// 唱歌输入音频走 base64（上限约 64MB 音频），其余请求都很小。
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 96*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch q.Action {
		case "status":
			emit(map[string]any{"ok": true, "status": s.Status()})
		case "speak":
			if err := s.Speak(r.Context(), q.Text, q.OutPath); err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "out_path": q.OutPath})
		case "sing":
			if err := s.Sing(r.Context(), q.InputWAV, q.OutPath, q.PitchShift); err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "out_path": q.OutPath})
		case "transcribe":
			if q.OutPath == "" {
				// 本地通话转写：不带 out_path 时走系统语音识别回文本。
				out, err := s.callTranscribe(r.Context(), q.InputWAV)
				if err != nil {
					emit(map[string]any{"ok": false, "error": err.Error()})
					return
				}
				emit(out)
				return
			}
			if err := s.Transcribe(r.Context(), q.InputWAV, q.OutPath); err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "out_path": q.OutPath})
		case "set-bundle":
			if q.Enabled == nil {
				http.Error(w, "enabled required", http.StatusBadRequest)
				return
			}
			if err := s.SetBundleWithInstaller(*q.Enabled); err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "status": s.Status()})
		case "pack_status":
			if q.Pack == "" {
				emit(map[string]any{"ok": true, "packs": s.Status().Packs})
				return
			}
			ps, err := s.PackStatus(q.Pack)
			if err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "pack": ps})
		case "pack_download":
			ps, err := s.StartPackDownload(q.Pack, q.ManifestURL, q.ManifestPath, time.Duration(q.TimeoutSeconds)*time.Second)
			if err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "pack": ps})
		case "pack_verify":
			ps, err := s.VerifyPack(q.Pack)
			if err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "pack": ps})
		case "pack_cancel":
			ps, err := s.CancelPackDownload(q.Pack)
			if err != nil {
				emit(voiceErrorEnvelope(err, s.Status()))
				return
			}
			emit(map[string]any{"ok": true, "pack": ps})
		case "tts_status":
			emit(map[string]any{"ok": true, "tts": s.TTSStatus()})
		case "tts_config":
			isGet := !q.Clear && q.SecretID == "" && q.SecretKey == "" && q.Region == "" && q.VoiceType == 0 && q.Codec == "" && q.SampleRate == 0 && q.MonthlyCharLimit == 0
			if isGet {
				emit(map[string]any{"ok": true, "tts": s.TTSStatus()})
				return
			}
			st, err := s.ConfigureTencentTTS(q.SecretID, q.SecretKey, q.Region, q.VoiceType, q.SampleRate, q.MonthlyCharLimit, q.Codec, q.Clear)
			if err != nil {
				emit(ttsErrorEnvelope(err))
				return
			}
			msg := "腾讯云 TTS 配置已保存（密钥 DPAPI 加密，不回显）"
			if q.Clear {
				msg = "已清除腾讯云 TTS 配置"
			}
			emit(map[string]any{"ok": true, "tts": st, "message": msg})
		case "tts_synthesize":
			chunks := []ttsChunk{}
			summary, err := s.StreamSpeech(r.Context(), q.Provider, q.Text, func(c ttsChunk) error {
				chunks = append(chunks, c)
				return nil
			})
			if err != nil {
				m := ttsErrorEnvelope(err)
				m["partial_chunks"] = len(chunks)
				m["provider"] = summary.Provider
				emit(m)
				return
			}
			out := map[string]any{
				"ok": true, "provider": summary.Provider, "chunks": chunks,
				"chunk_count": summary.Chunks, "chars": summary.Chars, "codec": summary.Codec,
				"audio_base64": summary.AudioBase64, "elapsed_ms": summary.ElapsedMS,
				"usage": summary.Usage, "note": summary.Note,
			}
			if summary.AudioMS > 0 {
				out["audio_ms"] = summary.AudioMS
			}
			if summary.RealtimeFactor > 0 {
				out["realtime_factor"] = summary.RealtimeFactor
			}
			if summary.Realtime != nil {
				out["realtime"] = *summary.Realtime
			}
			if summary.GPU != nil {
				out["gpu"] = summary.GPU
			}
			emit(out)
		case "tts_stream":
			// 通话与朗读共用的分句流式接口：NDJSON 每行一个事件（chunk/done/error），边合成边 flush。
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			enc := json.NewEncoder(w)
			writeLine := func(v map[string]any) error {
				if err := enc.Encode(v); err != nil {
					return err
				}
				if flusher != nil {
					flusher.Flush()
				}
				return nil
			}
			summary, err := s.StreamSpeech(r.Context(), q.Provider, q.Text, func(c ttsChunk) error {
				ev := map[string]any{
					"type": "chunk", "index": c.Index, "text": c.Text, "audio_base64": c.AudioBase64,
					"codec": c.Codec, "bytes": c.Bytes, "elapsed_ms": c.ElapsedMS, "request_id": c.RequestID,
				}
				if c.AudioMS > 0 {
					ev["audio_ms"] = c.AudioMS
				}
				if c.RealtimeFactor > 0 {
					ev["realtime_factor"] = c.RealtimeFactor
				}
				if c.Realtime != nil {
					ev["realtime"] = *c.Realtime
				}
				return writeLine(ev)
			})
			if err != nil {
				m := ttsErrorEnvelope(err)
				m["type"] = "error"
				m["partial_chunks"] = summary.Chunks
				m["provider"] = summary.Provider
				_ = writeLine(m)
				return
			}
			done := map[string]any{
				"type": "done", "provider": summary.Provider, "chunks": summary.Chunks, "chars": summary.Chars,
				"codec": summary.Codec, "elapsed_ms": summary.ElapsedMS, "usage": summary.Usage, "note": summary.Note,
			}
			if summary.AudioMS > 0 {
				done["audio_ms"] = summary.AudioMS
			}
			if summary.RealtimeFactor > 0 {
				done["realtime_factor"] = summary.RealtimeFactor
			}
			if summary.Realtime != nil {
				done["realtime"] = *summary.Realtime
			}
			if summary.GPU != nil {
				done["gpu"] = summary.GPU
			}
			_ = writeLine(done)
		case "call-status":
			emit(map[string]any{"ok": true, "call": s.callStatus(r.Context())})
		case "tts":
			out, err := s.callTTS(r.Context(), q.Text)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(out)
		case "preview":
			out, err := s.callTTS(r.Context(), "你好，我是研伴，这是当前音色的试听。")
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(out)
		case "set":
			if err := s.callSet(r.Context(), q.Mode, q.Rate, q.VoiceID); err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true, "call": s.callStatus(r.Context())})
		case "stt-start":
			if err := s.callSTTStart(r.Context()); err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true, "listening": true})
		case "stt-stop":
			s.callSTTStop()
			emit(map[string]any{"ok": true, "listening": false})
		case "stt-poll":
			events, listening := s.callSTTPoll()
			if events == nil {
				events = []voiceSTTEvent{}
			}
			emit(map[string]any{"ok": true, "events": events, "listening": listening})
		case "open-mic-settings":
			if err := s.call.driver.openMicSettings(r.Context()); err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true})
		case "model-status":
			emit(map[string]any{"ok": true, "model": s.packStatus()})
		case "model-download":
			st, err := s.startPackDownload(q.Pack)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error(), "model": st})
				return
			}
			emit(map[string]any{"ok": true, "model": st})
		case "model-cancel":
			emit(map[string]any{"ok": true, "model": s.cancelPackDownload()})
		case "model-delete":
			st, err := s.deletePack(q.Pack)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error(), "model": st})
				return
			}
			emit(map[string]any{"ok": true, "model": st})
		case "dafeiyu-speak":
			job, err := s.startVoiceJob("speak", q.Text, "", 0)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true, "job": job})
		case "dafeiyu-sing":
			job, err := s.startVoiceJob("sing", "", q.InputB64, q.PitchShift)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true, "job": job})
		case "job-status":
			emit(map[string]any{"ok": true, "job": s.voiceJobStatus()})
		case "voxcpm2-status":
			emit(s.voxCPM2EngineInfo())
		case "voxcpm2-tts":
			rate := 1.0
			if q.Rate != nil {
				rate = *q.Rate
			}
			out, err := s.synthesizeVoxCPM2(r.Context(), q.Text, q.Preset, rate)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(out)
		case "transcribe-wav":
			path := q.Path
			if path == "" {
				path = q.InputWAV
			}
			text, err := voiceTranscribeWAV(r.Context(), path, 180*time.Second)
			if err != nil {
				emit(map[string]any{"ok": false, "error": err.Error()})
				return
			}
			emit(map[string]any{"ok": true, "text": text, "engine": "windows_system",
				"recognition": "Windows 系统语音识别（离线）", "source": path})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
