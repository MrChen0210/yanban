package main

// 合并说明（1.3.25）：本地 1.3.24 大肥鱼可选包真下载/运行时安装实现，
// 与服务器批次的清单状态机（wails_voice_pack.go）并存：前端 model-* /
// dafeiyu-* / job-status 走本文件，pack_* 走服务器状态机。类型已改名
// voiceLocalPack* 避免同名冲突，锁独立（localPackMu）避免互相阻塞。

// 大肥鱼可选包：点击下载，不塞安装包。
//
// 许可边界（2026-12-26 实查原文）：
//   - HeXiaoShu520/dafeiyu-voice-model 仓库 MIT，但 README 限定学习/个人
//     娱乐、禁止未授权商业牟利与冒充真人；说话母带与唱歌权重只在用户点击
//     后从原仓库下载到本机，不随研伴安装包分发。
//   - IndexTTS-2 代码与权重受 bilibili Model Use License 约束（月活 1 亿 /
//     年营收 10 亿门槛另行授权、再分发须传递许可并保留协议文本）；本文件只
//     在用户点击后从官方源（ModelScope IndexTeam / GitHub index-tts）下载，
//     LICENSE.txt 一并落盘保留。
//   - 唱歌辅助权重 contentvec / rmvpe 来自 Applio 官方 HF 仓库（Applio
//     代码 MIT），同样点击后下载、哈希钉死校验。
//
// 两包分开下：说话包约 8.9GB 权重 + 运行时；唱歌包约 0.7GB + 运行时。
// 运行时（uv + CPython 3.11 + venv + torch）两包共用，装一次。
// 有 NVIDIA 显卡装 CUDA 版 torch，没有装 CPU 版（说话 CPU 约 RTF 220，
// 一句话十几分钟，界面明说，不冒充实时）。

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"embed"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed voice_assets/speak.py
var voiceSpeakPy []byte

//go:embed voice_assets/sing.py
var voiceSingPy []byte

// RVC v2 推理架构子集（adapted from Applio, MIT，见 APPLIO-LICENSE.txt）。
//
//go:embed voice_assets/rvc
var voiceRVCAssets embed.FS

const (
	voicePackSpeaking = "speaking"
	voicePackSinging  = "singing"
	voicePackAll      = "all"
)

// voiceLocalPackFile 是可选包里的一个可下载文件。Size/SHA256/GitBlob 钉死，
// 下载完校验不过就报错删残片，绝不把坏文件当就绪。
type voiceLocalPackFile struct {
	Rel     string   `json:"rel"`
	Pack    string   `json:"pack"`
	URLs    []string `json:"-"`
	Size    int64    `json:"size"`
	SHA256  string   `json:"sha256,omitempty"`
	GitBlob string   `json:"git_blob,omitempty"`
}

const (
	msIndexTTS = "https://modelscope.cn/models/IndexTeam/IndexTTS-2/resolve/master/"
	msBase     = "https://modelscope.cn/models/"
	hfMirror   = "https://hf-mirror.com/"
	hfDirect   = "https://huggingface.co/"
	ghRaw      = "https://raw.githubusercontent.com/HeXiaoShu520/dafeiyu-voice-model/main/"
	ghProxy    = "https://gh-proxy.com/https://raw.githubusercontent.com/HeXiaoShu520/dafeiyu-voice-model/main/"
)

// voiceLocalPackManifest 全部可下载资产（2026-12-26 逐个实查大小与哈希，
// 服务器副本 D:\yanban\voice-dafeiyu 就是按这份清单下完校验的）。
var voiceLocalPackManifest = []voiceLocalPackFile{
	// 说话：大肥鱼母带（原仓库）
	{"reference/dafeiyu_ref_merged.wav", voicePackSpeaking, []string{ghProxy + "speaking_indextts/dafeiyu_ref_merged.wav", ghRaw + "speaking_indextts/dafeiyu_ref_merged.wav"}, 513678, "", "f13254a786c501264c99fe49e44a0ad03335126d"},
	{"reference/dafeiyu_emo_lively.wav", voicePackSpeaking, []string{ghProxy + "speaking_indextts/dafeiyu_emo_lively.wav", ghRaw + "speaking_indextts/dafeiyu_emo_lively.wav"}, 679724, "", "ce824c44cebb731223609872bb54b6f66cde8c48"},
	// 说话：IndexTTS-2 官方权重（ModelScope 官方镜像，与 HF 同哈希）
	{"checkpoints/config.yaml", voicePackSpeaking, []string{msIndexTTS + "config.yaml"}, 2882, "", ""},
	{"checkpoints/bpe.model", voicePackSpeaking, []string{msIndexTTS + "bpe.model"}, 475997, "b2a5ce8090d32da3642cc4f81fdc996376bc6dd3f4cd5e3d165f71120d9f2bc8", ""},
	{"checkpoints/LICENSE.txt", voicePackSpeaking, []string{msIndexTTS + "LICENSE.txt"}, 10554, "", ""},
	{"checkpoints/LICENSE_ZH.txt", voicePackSpeaking, []string{msIndexTTS + "LICENSE_ZH.txt"}, 7336, "", ""},
	{"checkpoints/feat1.pt", voicePackSpeaking, []string{msIndexTTS + "feat1.pt"}, 57170, "f219cb447d80216ba615666da2ff8d63ac544eee26657f3a7b278692bf7a67c4", ""},
	{"checkpoints/feat2.pt", voicePackSpeaking, []string{msIndexTTS + "feat2.pt"}, 374866, "9c4292e96dee535aea9a6206e9a0c856dd578dde9212acdb16dd3ada4d12bf80", ""},
	{"checkpoints/wav2vec2bert_stats.pt", voicePackSpeaking, []string{msIndexTTS + "wav2vec2bert_stats.pt"}, 9343, "c9c176c2b8850ab2e3ba828bbfa969deaf4566ce55db5f2687b8430b87526ad2", ""},
	{"checkpoints/gpt.pth", voicePackSpeaking, []string{msIndexTTS + "gpt.pth"}, 3484663079, "baaaeb8b56328da81731dc540a85a7dee32eca9da28f174b05757cb651c602a4", ""},
	{"checkpoints/s2mel.pth", voicePackSpeaking, []string{msIndexTTS + "s2mel.pth"}, 1202198223, "aae1bb12017cbb47e7a5ce537fc82f40b6b1deb71acdb9b8f25686f32714b636", ""},
	{"checkpoints/qwen0.6bemo4-merge/model.safetensors", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/model.safetensors"}, 1192135096, "11293257a8df593c154a8ecd5fc039f3076de35411e35f06d41b471e136f6641", ""},
	{"checkpoints/qwen0.6bemo4-merge/tokenizer.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/tokenizer.json"}, 11422654, "aeb13307a71acd8fe81861d94ad54ab689df773318809eed3cbe794b4492dae4", ""},
	{"checkpoints/qwen0.6bemo4-merge/vocab.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/vocab.json"}, 2776833, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/merges.txt", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/merges.txt"}, 1671853, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/config.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/config.json"}, 727, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/generation_config.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/generation_config.json"}, 117, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/tokenizer_config.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/tokenizer_config.json"}, 5433, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/special_tokens_map.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/special_tokens_map.json"}, 616, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/added_tokens.json", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/added_tokens.json"}, 707, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/chat_template.jinja", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/chat_template.jinja"}, 550, "", ""},
	{"checkpoints/qwen0.6bemo4-merge/Modelfile", voicePackSpeaking, []string{msIndexTTS + "qwen0.6bemo4-merge/Modelfile"}, 360, "", ""},
	// 说话：辅助模型（w2v-bert / MaskGCT / CAMPPlus / BigVGAN）
	{"checkpoints/hf_cache/w2v-bert-2.0/config.json", voicePackSpeaking, []string{msBase + "AI-ModelScope/w2v-bert-2.0/resolve/master/config.json"}, 1874, "", ""},
	{"checkpoints/hf_cache/w2v-bert-2.0/preprocessor_config.json", voicePackSpeaking, []string{msBase + "AI-ModelScope/w2v-bert-2.0/resolve/master/preprocessor_config.json"}, 275, "", ""},
	{"checkpoints/hf_cache/w2v-bert-2.0/model.safetensors", voicePackSpeaking, []string{msBase + "AI-ModelScope/w2v-bert-2.0/resolve/master/model.safetensors"}, 2322063736, "eb890c9660ed6e3414b6812e27257b8ce5454365d5490d3ad581ea60b93be043", ""},
	{"checkpoints/hf_cache/semantic_codec_model.safetensors", voicePackSpeaking, []string{msBase + "amphion/MaskGCT/resolve/master/semantic_codec/model.safetensors"}, 177183712, "ec947271175d8cad75ec37e83aa487e27c97a0f72a303393772da5ffa84bddf2", ""},
	{"checkpoints/hf_cache/campplus_cn_common.bin", voicePackSpeaking, []string{msBase + "iic/speech_campplus_sv_zh-cn_16k-common/resolve/master/campplus_cn_common.bin"}, 28036335, "3388cf5fd3493c9ac9c69851d8e7a8badcfb4f3dc631020c4961371646d5ada8", ""},
	{"checkpoints/hf_cache/bigvgan/config.json", voicePackSpeaking, []string{hfMirror + "nvidia/bigvgan_v2_22khz_80band_256x/resolve/main/config.json", hfDirect + "nvidia/bigvgan_v2_22khz_80band_256x/resolve/main/config.json"}, 1405, "", ""},
	{"checkpoints/hf_cache/bigvgan/bigvgan_generator.pt", voicePackSpeaking, []string{hfMirror + "nvidia/bigvgan_v2_22khz_80band_256x/resolve/main/bigvgan_generator.pt", hfDirect + "nvidia/bigvgan_v2_22khz_80band_256x/resolve/main/bigvgan_generator.pt"}, 449228171, "e95ba25972d3de0628d99cd156e9315a9c018899bf739988959ebe3544080ced", ""},
	// 唱歌：RVC v2 权重（原仓库）+ contentvec / rmvpe（Applio 官方 HF）
	{"singing/my_dafeiyu_v8_pure_balanced_50e_2050s.pth", voicePackSinging, []string{ghProxy + "singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced_50e_2050s.pth", ghRaw + "singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced_50e_2050s.pth"}, 55182694, "", "bb6150e44ca0fd5da868550423c154d61a697e1d"},
	{"singing/my_dafeiyu_v8_pure_balanced.index", voicePackSinging, []string{ghProxy + "singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced.index", ghRaw + "singing_rvc_v2_girl/my_dafeiyu_v8_pure_balanced.index"}, 69497259, "", "9917dff4a5e6a16337b87f5c7e0970f8b6e20f1a"},
	{"rvc-aux/contentvec/pytorch_model.bin", voicePackSinging, []string{hfMirror + "IAHispano/Applio/resolve/main/Resources/embedders/contentvec/pytorch_model.bin", hfDirect + "IAHispano/Applio/resolve/main/Resources/embedders/contentvec/pytorch_model.bin"}, 378342945, "d8dd400e054ddf4e6be75dab5a2549db748cc99e756a097c496c099f65a4854e", ""},
	{"rvc-aux/contentvec/config.json", voicePackSinging, []string{hfMirror + "IAHispano/Applio/resolve/main/Resources/embedders/contentvec/config.json", hfDirect + "IAHispano/Applio/resolve/main/Resources/embedders/contentvec/config.json"}, 1388, "", "5186a71b15933aca2d9942db95e1aff02642d1f0"},
	{"rvc-aux/predictors/rmvpe.pt", voicePackSinging, []string{hfMirror + "IAHispano/Applio/resolve/main/Resources/predictors/rmvpe.pt", hfDirect + "IAHispano/Applio/resolve/main/Resources/predictors/rmvpe.pt"}, 181184272, "6d62215f4306e3ca278246188607209f09af3dc77ed4232efdd069798c4ec193", ""},
}

func voiceLocalPackFiles(pack string) []voiceLocalPackFile {
	var out []voiceLocalPackFile
	for _, f := range voiceLocalPackManifest {
		if pack == voicePackAll || f.Pack == pack {
			out = append(out, f)
		}
	}
	return out
}

func voicePackTotalBytes(pack string) int64 {
	var n int64
	for _, f := range voiceLocalPackFiles(pack) {
		n += f.Size
	}
	return n
}

// voiceLocalPackState 是下载/安装进度，前端轮询 model-status 取。
type voiceLocalPackState struct {
	State      string  `json:"state"` // idle|downloading|installing|ready|error|cancelled
	Pack       string  `json:"pack,omitempty"`
	Phase      string  `json:"phase,omitempty"`
	File       string  `json:"file,omitempty"`
	DoneBytes  int64   `json:"done_bytes"`
	TotalBytes int64   `json:"total_bytes"`
	Percent    float64 `json:"percent"`
	SpeedBps   int64   `json:"speed_bps"`
	Error      string  `json:"error,omitempty"`
	// 两包与运行时的就绪真相（文件齐 + 运行时齐才算能用）。
	SpeakingReady bool   `json:"speaking_ready"`
	SingingReady  bool   `json:"singing_ready"`
	RuntimeReady  bool   `json:"runtime_ready"`
	RuntimeNote   string `json:"runtime_note,omitempty"`
	SpeakingBytes int64  `json:"speaking_bytes"`
	SingingBytes  int64  `json:"singing_bytes"`
	LicenseNote   string `json:"license_note"`
}

const voicePackLicenseNote = "点击下载即从原仓库/官方源下载到本机，不随安装包分发；大肥鱼模型限学习与个人娱乐、禁止未授权商业牟利与冒充真人，IndexTTS-2 权重受 bilibili Model Use License 约束"

func (s *voiceService) runtimeReady() (bool, string) {
	py := filepath.Join(s.root, "venv", "Scripts", "python.exe")
	if runtime.GOOS != "windows" {
		py = filepath.Join(s.root, "venv", "bin", "python")
	}
	if _, err := os.Stat(py); err != nil {
		return false, "运行时未安装（下载可选包时一并安装 uv + Python + torch）"
	}
	return true, ""
}

func (s *voiceService) packStatus() voiceLocalPackState {
	s.localPackMu.Lock()
	st := s.localPack
	s.localPackMu.Unlock()
	chain := s.Status()
	rt, note := s.runtimeReady()
	st.SpeakingReady = chain.Speaking.Ready && rt
	st.SingingReady = chain.Singing.Ready && rt
	st.RuntimeReady = rt
	st.RuntimeNote = note
	st.SpeakingBytes = voicePackTotalBytes(voicePackSpeaking)
	st.SingingBytes = voicePackTotalBytes(voicePackSinging)
	st.LicenseNote = voicePackLicenseNote
	if st.State == "" {
		st.State = "idle"
	}
	if st.TotalBytes > 0 {
		st.Percent = float64(st.DoneBytes) * 100 / float64(st.TotalBytes)
		if st.Percent > 100 {
			st.Percent = 100
		}
	}
	return st
}

func (s *voiceService) setPack(fn func(*voiceLocalPackState)) {
	s.localPackMu.Lock()
	fn(&s.localPack)
	s.localPackMu.Unlock()
}

// startPackDownload 启动异步下载+安装。已在跑时直接返回当前状态，不重复开。
func (s *voiceService) startPackDownload(pack string) (voiceLocalPackState, error) {
	if pack == "" {
		pack = voicePackAll
	}
	if pack != voicePackSpeaking && pack != voicePackSinging && pack != voicePackAll {
		return s.packStatus(), errors.New("可选包只能是 speaking / singing / all")
	}
	if runtime.GOOS != "windows" {
		return s.packStatus(), errors.New("大肥鱼可选包当前只支持 Windows（运行时为 Windows 版 Python/torch），当前平台暂不能下载")
	}
	s.localPackMu.Lock()
	if s.localPack.State == "downloading" || s.localPack.State == "installing" {
		s.localPackMu.Unlock()
		return s.packStatus(), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.localPackCancel = cancel
	s.localPack = voiceLocalPackState{State: "downloading", Pack: pack, Phase: "准备下载",
		TotalBytes: voicePackTotalBytes(pack)}
	s.localPackMu.Unlock()
	go func() {
		err := s.runLocalPackDownload(ctx, pack)
		s.setPack(func(st *voiceLocalPackState) {
			switch {
			case err == nil:
				st.State = "ready"
				st.Phase = "已就绪"
				st.DoneBytes = st.TotalBytes
				st.SpeedBps = 0
				st.Error = ""
			case errors.Is(err, context.Canceled):
				st.State = "cancelled"
				st.Phase = "已取消，可继续下载（断点续传）"
				st.SpeedBps = 0
			default:
				st.State = "error"
				st.Phase = "下载/安装失败，可重试（断点续传）"
				st.Error = err.Error()
				st.SpeedBps = 0
			}
		})
	}()
	return s.packStatus(), nil
}

func (s *voiceService) cancelPackDownload() voiceLocalPackState {
	s.localPackMu.Lock()
	cancel := s.localPackCancel
	s.localPackMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return s.packStatus()
}

// deletePack 只删清单内的文件与已知目录，绝不整目录乱删。
func (s *voiceService) deletePack(pack string) (voiceLocalPackState, error) {
	if pack == "" {
		pack = voicePackAll
	}
	s.localPackMu.Lock()
	busy := s.localPack.State == "downloading" || s.localPack.State == "installing"
	s.localPackMu.Unlock()
	if busy {
		return s.packStatus(), errors.New("正在下载/安装，先取消再删除")
	}
	for _, f := range voiceLocalPackFiles(pack) {
		p := filepath.Join(s.root, filepath.FromSlash(f.Rel))
		_ = os.Remove(p)
		_ = os.Remove(p + ".part")
	}
	if pack == voicePackAll || pack == voicePackSpeaking {
		_ = os.RemoveAll(filepath.Join(s.root, "index-tts"))
		_ = os.Remove(filepath.Join(s.root, "speak.py"))
	}
	if pack == voicePackAll || pack == voicePackSinging {
		_ = os.Remove(filepath.Join(s.root, "sing.py"))
	}
	if pack == voicePackAll {
		for _, d := range []string{"venv", "python", "tools", "uvcache"} {
			_ = os.RemoveAll(filepath.Join(s.root, d))
		}
	}
	s.setPack(func(st *voiceLocalPackState) {
		*st = voiceLocalPackState{State: "idle", Phase: "已删除"}
	})
	return s.packStatus(), nil
}

func (s *voiceService) runLocalPackDownload(ctx context.Context, pack string) error {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return err
	}
	files := voiceLocalPackFiles(pack)
	// 并行下 3 个文件；大文件单连接在 ModelScope 已有十几 MB/s。
	var done atomic.Int64
	start := time.Now()
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	errCh := make(chan error, len(files))
	for _, f := range files {
		f := f
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
			err := s.downloadPackFile(ctx, f, func(n int64) {
				total := done.Add(n)
				elapsed := time.Since(start).Seconds()
				s.setPack(func(st *voiceLocalPackState) {
					st.DoneBytes = total
					st.File = f.Rel
					if elapsed > 1 {
						st.SpeedBps = int64(float64(total) / elapsed)
					}
				})
			})
			if err != nil {
				errCh <- fmt.Errorf("%s: %w", f.Rel, err)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	// 推理脚本随可选包落地（我们自己的脚本，版本跟研伴走，每次下载刷新）。
	if pack == voicePackAll || pack == voicePackSpeaking {
		if err := os.WriteFile(filepath.Join(s.root, "speak.py"), voiceSpeakPy, 0o644); err != nil {
			return err
		}
	}
	if pack == voicePackAll || pack == voicePackSinging {
		if err := os.WriteFile(filepath.Join(s.root, "sing.py"), voiceSingPy, 0o644); err != nil {
			return err
		}
		if err := writeVoiceRVCAssets(s.root); err != nil {
			return err
		}
	}
	s.setPack(func(st *voiceLocalPackState) {
		st.State = "installing"
		st.Phase = "安装运行时（Python + torch，首次约几分钟）"
		st.File = ""
	})
	return s.installVoiceRuntime(ctx, pack)
}

// downloadPackFile 断点续传 + 哈希校验。已有且校验过的文件直接计入进度跳过。
func (s *voiceService) downloadPackFile(ctx context.Context, f voiceLocalPackFile, progress func(int64)) error {
	dest := filepath.Join(s.root, filepath.FromSlash(f.Rel))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(dest); err == nil && fi.Size() == f.Size {
		if ok, err := verifyPackFile(dest, f); err == nil && ok {
			progress(f.Size)
			return nil
		}
		_ = os.Remove(dest) // 大小对但哈希不对：坏文件，删了重下
	}
	if f.Size > 32*1024*1024 {
		return s.downloadPackFileChunked(ctx, f, dest, progress)
	}
	part := dest + ".part"
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
		if have > f.Size {
			_ = os.Remove(part)
			have = 0
		}
	}
	if have > 0 {
		progress(have)
	}
	var lastErr error
	for _, url := range f.URLs {
		err := s.fetchPackRange(ctx, url, part, have, f.Size, progress)
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fi, err := os.Stat(part); err == nil {
			have = fi.Size()
		}
	}
	if lastErr != nil {
		return lastErr
	}
	if ok, err := verifyPackFile(part, f); err != nil || !ok {
		_ = os.Remove(part)
		if err != nil {
			return fmt.Errorf("校验失败: %w", err)
		}
		return errors.New("校验失败：下载内容与清单哈希不一致，已删除残片，请重试")
	}
	return os.Rename(part, dest)
}

func (s *voiceService) fetchPackRange(ctx context.Context, url, part string, have, size int64, progress func(int64)) error {
	if have == size {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Yanban voice pack downloader")
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	client := &http.Client{Timeout: 0} // 大文件靠 ctx 取消，不设总超时
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("下载源返回 HTTP %d", resp.StatusCode)
	}
	appendMode := have > 0 && resp.StatusCode == http.StatusPartialContent
	if have > 0 && !appendMode {
		progress(-have) // 源不支持续传，从头下，进度回退
		have = 0
	}
	flag := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flag |= os.O_APPEND
	} else {
		flag |= os.O_TRUNC
	}
	out, err := os.OpenFile(part, flag, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 256*1024)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				return werr
			}
			written += int64(n)
			progress(int64(n))
			if have+written > size {
				_ = out.Close()
				return errors.New("下载内容超过清单大小，源文件可能已变更")
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if have+written != size {
		return fmt.Errorf("下载不完整：%d/%d 字节", have+written, size)
	}
	return nil
}

func verifyPackFile(path string, f voiceLocalPackFile) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if fi.Size() != f.Size {
		return false, nil
	}
	if f.SHA256 == "" && f.GitBlob == "" {
		return true, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	if f.SHA256 != "" {
		h := sha256.New()
		if _, err := io.Copy(h, file); err != nil {
			return false, err
		}
		return hex.EncodeToString(h.Sum(nil)) == f.SHA256, nil
	}
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", f.Size)
	if _, err := io.Copy(h, file); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == f.GitBlob, nil
}

// ---- 运行时安装（Windows）：uv -> CPython 3.11 -> venv -> torch + 依赖 ----

const (
	voiceUVZipURL    = "https://github.com/astral-sh/uv/releases/download/0.14.0/uv-x86_64-pc-windows-msvc.zip"
	voiceUVZipSize   = 15809813
	voiceUVZipSHA256 = "4599e5fcab7f4eb1c1524c2ead0a95f825971b5d32015cdc22477193b4b7e27f"
	// IndexTTS 源码钉在服务器真生成验过的 commit；codeload 生成的 zip
	// 哈希不稳定，只验顶层目录名与关键文件，不钉哈希。
	voiceIndexTTSZipURL = "https://codeload.github.com/index-tts/index-tts/zip/d9e41aac89fd00b3d71497fddb287b7f24613712"
	voiceIndexTTSDir    = "index-tts-d9e41aac89fd00b3d71497fddb287b7f24613712"
)

var voiceRuntimeDeps = []string{
	"numpy==2.2.6", "accelerate==1.8.1", "cn2an==0.5.22", "einops>=0.8.1",
	"fugashi>=1.2.0", "unidic-lite>=1.0.0", "g2p-en==2.1.0", "jieba==0.42.1",
	"json5==0.10.0", "librosa==0.10.2.post1", "modelscope==1.27.0", "munch==4.0.0",
	"numba==0.63.0", "omegaconf>=2.3.0", "safetensors==0.5.2", "sentencepiece>=0.2.1",
	"tokenizers==0.21.0", "transformers==4.52.1", "wetext>=0.0.9",
	"descript-audiotools==0.7.2", "openai-whisper>=20231117", "pandas==2.3.2",
	"matplotlib==3.10.0", "opencv-python==4.9.0.80", "textstat>=0.7.10",
	"ffmpeg-python==0.2.0", "soundfile", "scipy", "pyyaml", "huggingface_hub",
	"tqdm>=4.67.1", "requests>=2.28", "cython==3.0.7", "faiss-cpu==1.12.0",
}

func (s *voiceService) installVoiceRuntime(ctx context.Context, pack string) error {
	if runtime.GOOS != "windows" {
		return errors.New("可选包运行时当前只支持 Windows")
	}
	venvPy := filepath.Join(s.root, "venv", "Scripts", "python.exe")
	// 已装好且关键包能 import：跳过重装（说话/唱歌第二包下载时）。
	if _, err := os.Stat(venvPy); err == nil {
		if err := s.runPackCmd(ctx, "校验运行时", venvPy, "-c",
			"import torch, torchaudio, faiss, librosa, soundfile, transformers; print(torch.__version__)"); err == nil {
			if pack == voicePackAll || pack == voicePackSpeaking {
				return s.ensureIndexTTSSource(ctx)
			}
			return nil
		}
	}
	uvExe, err := s.ensureUV(ctx)
	if err != nil {
		return err
	}
	env := []string{
		"UV_CACHE_DIR=" + filepath.Join(s.root, "uvcache"),
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(s.root, "python"),
	}
	pyExe := findManagedPython(s.root)
	if pyExe == "" {
		s.setPack(func(st *voiceLocalPackState) { st.Phase = "安装 Python 3.11 运行时" })
		if err := s.runPackCmdEnv(ctx, "安装 Python 3.11", env, uvExe, "python", "install", "3.11"); err != nil {
			return err
		}
		pyExe = findManagedPython(s.root)
		if pyExe == "" {
			return errors.New("Python 3.11 安装后找不到 python.exe")
		}
	}
	if _, err := os.Stat(venvPy); err != nil {
		s.setPack(func(st *voiceLocalPackState) { st.Phase = "创建语音运行环境" })
		if err := s.runPackCmdEnv(ctx, "创建 venv", env, uvExe, "venv",
			filepath.Join(s.root, "venv"), "--python", pyExe); err != nil {
			return err
		}
	}
	flavor := "cpu"
	if hasNVIDIAGPU(ctx) {
		flavor = "cu128"
	}
	s.setPack(func(st *voiceLocalPackState) {
		st.Phase = "安装 torch（" + flavor + " 版，体积较大请耐心等）"
	})
	wheel := func(name string) string {
		return "https://mirrors.aliyun.com/pytorch-wheels/" + flavor + "/" + name +
			"-2.8.0%2B" + flavor + "-cp311-cp311-win_amd64.whl"
	}
	if err := s.runPackCmdEnv(ctx, "安装 torch", env, uvExe, "pip", "install",
		"--python", venvPy, "--index-url", "https://mirrors.aliyun.com/pypi/simple/",
		wheel("torch"), wheel("torchaudio")); err != nil {
		return err
	}
	s.setPack(func(st *voiceLocalPackState) { st.Phase = "安装语音推理依赖" })
	args := []string{"pip", "install", "--python", venvPy,
		"--index-url", "https://mirrors.aliyun.com/pypi/simple/"}
	args = append(args, voiceRuntimeDeps...)
	if err := s.runPackCmdEnv(ctx, "安装依赖", env, uvExe, args...); err != nil {
		return err
	}
	if err := s.runPackCmd(ctx, "校验运行时", venvPy, "-c",
		"import torch, torchaudio, faiss, librosa, soundfile, transformers; print(torch.__version__, torch.cuda.is_available())"); err != nil {
		return fmt.Errorf("运行时装完但校验不过（常见原因：缺 VC++ 运行库，请装 Microsoft Visual C++ Redistributable x64 后重试）: %w", err)
	}
	if pack == voicePackAll || pack == voicePackSpeaking {
		return s.ensureIndexTTSSource(ctx)
	}
	return nil
}

func findManagedPython(root string) string {
	matches, _ := filepath.Glob(filepath.Join(root, "python", "cpython-3.11*-windows-x86_64-none", "python.exe"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

func hasNVIDIAGPU(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi", "-L")
	hideConsole(cmd)
	out, err := cmd.Output()
	return err == nil && strings.Contains(string(out), "GPU")
}

func (s *voiceService) ensureUV(ctx context.Context) (string, error) {
	uvExe := filepath.Join(s.root, "tools", "uv.exe")
	if _, err := os.Stat(uvExe); err == nil {
		return uvExe, nil
	}
	s.setPack(func(st *voiceLocalPackState) { st.Phase = "下载安装工具 uv" })
	zipPath := filepath.Join(s.root, "tools", "uv.zip")
	f := voiceLocalPackFile{Rel: "tools/uv.zip", URLs: []string{voiceUVZipURL},
		Size: voiceUVZipSize, SHA256: voiceUVZipSHA256}
	if err := s.downloadPackFile(ctx, f, func(int64) {}); err != nil {
		return "", fmt.Errorf("下载 uv 失败: %w", err)
	}
	if err := unzipInto(zipPath, filepath.Join(s.root, "tools"), ""); err != nil {
		return "", err
	}
	_ = os.Remove(zipPath)
	if _, err := os.Stat(uvExe); err != nil {
		return "", errors.New("uv 解压后找不到 uv.exe")
	}
	return uvExe, nil
}

func (s *voiceService) ensureIndexTTSSource(ctx context.Context) error {
	marker := filepath.Join(s.root, "index-tts", "indextts", "infer_v2.py")
	if _, err := os.Stat(marker); err == nil {
		return s.copyPinyinVocab()
	}
	s.setPack(func(st *voiceLocalPackState) { st.Phase = "下载 IndexTTS-2 推理源码（官方仓库）" })
	zipPath := filepath.Join(s.root, "index-tts-src.zip")
	part := zipPath + ".part"
	_ = os.Remove(part)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, voiceIndexTTSZipURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Yanban voice pack downloader")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return fmt.Errorf("下载 IndexTTS 源码失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 IndexTTS 源码失败: HTTP %d", resp.StatusCode)
	}
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(part, zipPath); err != nil {
		return err
	}
	defer os.Remove(zipPath)
	// 只解推理需要的部分：indextts/ + checkpoints/pinyin.vocab + LICENSE。
	keep := func(name string) bool {
		rel := strings.TrimPrefix(name, voiceIndexTTSDir+"/")
		return strings.HasPrefix(rel, "indextts/") ||
			rel == "checkpoints/pinyin.vocab" || rel == "LICENSE" || rel == "pyproject.toml"
	}
	if err := unzipInto(zipPath, filepath.Join(s.root, "index-tts"), voiceIndexTTSDir+"/", keep); err != nil {
		return err
	}
	if _, err := os.Stat(marker); err != nil {
		return errors.New("IndexTTS 源码解压后缺少 indextts/infer_v2.py，官方仓库结构可能已变更")
	}
	return s.copyPinyinVocab()
}

func (s *voiceService) copyPinyinVocab() error {
	src := filepath.Join(s.root, "index-tts", "checkpoints", "pinyin.vocab")
	dst := filepath.Join(s.root, "checkpoints", "pinyin.vocab")
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil // 旧版源码没有该文件时推理不依赖它，不阻断
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	return os.WriteFile(dst, data, 0o644)
}

// unzipInto 解压 zip 到 destDir，可剥掉顶层前缀并按 keep 过滤；防路径穿越。
func unzipInto(zipPath, destDir, stripPrefix string, keep ...func(string) bool) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, entry := range r.File {
		name := entry.Name
		if len(keep) > 0 && keep[0] != nil && !keep[0](name) {
			continue
		}
		rel := strings.TrimPrefix(name, stripPrefix)
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("压缩包含非法路径 %s", name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := entry.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func (s *voiceService) runPackCmd(ctx context.Context, phase, name string, args ...string) error {
	return s.runPackCmdEnv(ctx, phase, nil, name, args...)
}

func (s *voiceService) runPackCmdEnv(ctx context.Context, phase string, extraEnv []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	cmd.Dir = s.root
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	// 安装日志落盘，失败时用户/客服能看全过程；界面只给尾巴。
	logPath := filepath.Join(s.root, "pack-install.log")
	if f, ferr := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); ferr == nil {
		fmt.Fprintf(f, "\n=== %s %s ===\n%s\n", phase, name, string(out))
		_ = f.Close()
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tail := strings.TrimSpace(string(out))
		if len(tail) > 600 {
			tail = tail[len(tail)-600:]
		}
		return fmt.Errorf("%s失败: %w: %s（完整日志 %s）", phase, err, tail, logPath)
	}
	return nil
}

// ---- 说话/唱歌异步任务（CPU 说话一句话十几分钟，不能堵 HTTP 请求）----

type voiceJob struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`  // speak | sing
	State     string `json:"state"` // running | done | error
	Error     string `json:"error,omitempty"`
	Base64    string `json:"base64,omitempty"`
	Size      int    `json:"size,omitempty"`
	ElapsedS  int64  `json:"elapsed_s"`
	startedAt time.Time
}

func (s *voiceService) voiceJobStatus() *voiceJob {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.job == nil {
		return &voiceJob{State: "idle"}
	}
	job := *s.job
	job.ElapsedS = int64(time.Since(job.startedAt).Seconds())
	return &job
}

// startVoiceJob 启动一次生成。已有任务在跑时拒绝并发（推理吃满 CPU/显存）。
func (s *voiceService) startVoiceJob(kind, text, inputB64 string, pitchShift int) (*voiceJob, error) {
	s.jobMu.Lock()
	if s.job != nil && s.job.State == "running" {
		s.jobMu.Unlock()
		return nil, errors.New("已有大肥鱼生成任务在跑，等它完成再试")
	}
	job := &voiceJob{
		ID: fmt.Sprintf("%d", time.Now().UnixNano()), Kind: kind,
		State: "running", startedAt: time.Now(),
	}
	s.job = job
	s.jobMu.Unlock()

	go func() {
		outDir := filepath.Join(s.root, "output")
		_ = os.MkdirAll(outDir, 0o755)
		outPath := filepath.Join(outDir, kind+"-"+job.ID+".wav")
		var err error
		ctx := context.Background()
		switch kind {
		case "speak":
			err = s.Speak(ctx, text, outPath)
		case "sing":
			var raw []byte
			raw, err = decodeVoiceInput(inputB64)
			if err == nil {
				inPath := filepath.Join(outDir, "sing-input-"+job.ID+".wav")
				if err = os.WriteFile(inPath, raw, 0o644); err == nil {
					err = s.Sing(ctx, inPath, outPath, pitchShift)
				}
			}
		default:
			err = errors.New("未知生成类型")
		}
		s.jobMu.Lock()
		defer s.jobMu.Unlock()
		if err != nil {
			job.State = "error"
			job.Error = err.Error()
			return
		}
		data, rerr := os.ReadFile(outPath)
		if rerr != nil {
			job.State = "error"
			job.Error = "生成完成但读不到输出文件: " + rerr.Error()
			return
		}
		job.State = "done"
		job.Size = len(data)
		job.Base64 = base64.StdEncoding.EncodeToString(data)
	}()
	return s.voiceJobStatus(), nil
}

func decodeVoiceInput(inputB64 string) ([]byte, error) {
	if strings.TrimSpace(inputB64) == "" {
		return nil, errors.New("唱歌是音色转换：请先选择一段已有演唱干声 WAV，纯歌词不能唱")
	}
	raw, err := base64.StdEncoding.DecodeString(inputB64)
	if err != nil {
		return nil, errors.New("演唱音频数据无法解析，请重新选择 WAV 文件")
	}
	if len(raw) > 64*1024*1024 {
		return nil, errors.New("演唱音频超过 64MB，请截取片段再转换")
	}
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("演唱音频必须是 WAV 文件（先把人声干声导出为 WAV）")
	}
	return raw, nil
}

// writeVoiceRVCAssets 把嵌入的 RVC 架构代码写到模型根目录 rvc/。
func writeVoiceRVCAssets(root string) error {
	return fs.WalkDir(voiceRVCAssets, "voice_assets/rvc", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(path, "voice_assets/")
		target := filepath.Join(root, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := voiceRVCAssets.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// downloadPackFileChunked 大文件并行分片下载：hf-mirror 单连接实测约
// 100KB/s，8 路 16MB 分片聚合才可用；分片完成位图落盘，取消/失败后
// 续传只补缺失分片。全部完成再整文件哈希校验。
func (s *voiceService) downloadPackFileChunked(ctx context.Context, f voiceLocalPackFile, dest string, progress func(int64)) error {
	const chunkSize = 16 * 1024 * 1024
	part := dest + ".part"
	statePath := dest + ".chunks.json"
	nChunks := int((f.Size + chunkSize - 1) / chunkSize)
	done := map[int]bool{}
	if data, err := os.ReadFile(statePath); err == nil {
		var list []int
		if json.Unmarshal(data, &list) == nil {
			if fi, err := os.Stat(part); err == nil && fi.Size() == f.Size {
				for _, i := range list {
					if i >= 0 && i < nChunks {
						done[i] = true
					}
				}
			}
		}
	}
	if len(done) == 0 {
		out, err := os.Create(part)
		if err != nil {
			return err
		}
		if err := out.Truncate(f.Size); err != nil {
			_ = out.Close()
			return err
		}
		_ = out.Close()
	}
	var resumed int64
	for i := range done {
		resumed += chunkLen(f.Size, chunkSize, i)
	}
	if resumed > 0 {
		progress(resumed)
	}
	fh, err := os.OpenFile(part, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	var mu sync.Mutex
	saveState := func() {
		list := make([]int, 0, len(done))
		for i := range done {
			list = append(list, i)
		}
		sort.Ints(list)
		data, _ := json.Marshal(list)
		tmp := statePath + ".tmp"
		if os.WriteFile(tmp, data, 0o644) == nil {
			_ = os.Rename(tmp, statePath)
		}
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	errCh := make(chan error, nChunks)
	for i := 0; i < nChunks; i++ {
		if done[i] {
			continue
		}
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
			start := int64(i) * chunkSize
			end := start + chunkLen(f.Size, chunkSize, i) - 1
			data, err := fetchPackChunk(ctx, f.URLs, start, end)
			if err != nil {
				errCh <- err
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if _, err := fh.WriteAt(data, start); err != nil {
				errCh <- err
				return
			}
			done[i] = true
			saveState()
			progress(int64(len(data)))
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return err
		}
	}
	if err := fh.Close(); err != nil {
		return err
	}
	if ok, err := verifyPackFile(part, f); err != nil || !ok {
		_ = os.Remove(part)
		_ = os.Remove(statePath)
		if err != nil {
			return fmt.Errorf("校验失败: %w", err)
		}
		return errors.New("校验失败：下载内容与清单哈希不一致，已删除残片，请重试")
	}
	_ = os.Remove(statePath)
	return os.Rename(part, dest)
}

func chunkLen(size, chunkSize int64, i int) int64 {
	start := int64(i) * chunkSize
	if start+chunkSize > size {
		return size - start
	}
	return chunkSize
}

func fetchPackChunk(ctx context.Context, urls []string, start, end int64) ([]byte, error) {
	var lastErr error
	for _, url := range urls {
		for attempt := 0; attempt < 4; attempt++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("User-Agent", "Yanban voice pack downloader")
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
			resp, err := (&http.Client{}).Do(req)
			if err != nil {
				lastErr = err
				continue
			}
			data, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
				lastErr = fmt.Errorf("下载源返回 HTTP %d", resp.StatusCode)
				continue
			}
			if resp.StatusCode == http.StatusOK && start != 0 {
				if int64(len(data)) >= end+1 {
					data = data[start : end+1]
				} else {
					lastErr = errors.New("下载源不支持分片续传")
					continue
				}
			}
			if err != nil {
				lastErr = err
				continue
			}
			if int64(len(data)) != end-start+1 {
				lastErr = fmt.Errorf("分片下载不完整：%d/%d 字节", len(data), end-start+1)
				continue
			}
			return data, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}
