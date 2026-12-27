package main

// BATCH9: 语音可选包后端契约（真实状态机 + 大小/SHA256 校验 + 损坏隔离 + 调用超时/取消）。
//
// 状态机：not_downloaded → downloading → verifying → available
// 任意下载/校验失败或复核不通过 → corrupt（失败文件移入 .voice-quarantine，不启用）。
// 下载仅支持显式清单（manifest_url 或 manifest_path 或模型目录已有 voice-pack-<pack>.json），
// 清单必须提供每个文件的 rel/size/sha256/URL；不内置任何下载源，不伪造下载成功或音频。
// 本批测试只使用小体积 fixture 与本地 mock 上游，不下载约 9GB 真实权重、不验证唱歌。

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	voicePackStateNotDownloaded = "not_downloaded"
	voicePackStateDownloading   = "downloading"
	voicePackStateVerifying     = "verifying"
	voicePackStateAvailable     = "available"
	voicePackStateCorrupt       = "corrupt"

	voicePackMaxManifestBytes   = 2 << 20  // 2MB
	voicePackMaxTotalBytes      = 32 << 30 // 32GB 总大小上限
	voicePackMaxSingleFileBytes = 16 << 30 // 16GB 单文件上限
	voicePackDefaultDownloadSec = 6 * 3600 // 6 小时
	voicePackDefaultCallTimeout = 10 * time.Minute
)

type voicePackFile struct {
	Rel    string `json:"rel"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url,omitempty"`
	Note   string `json:"note,omitempty"`
}

type voicePackManifest struct {
	Schema  int             `json:"schema,omitempty"`
	Pack    string          `json:"pack"`
	Version string          `json:"version,omitempty"`
	Files   []voicePackFile `json:"files"`
}

type voicePackState struct {
	Pack            string           `json:"pack"`
	State           string           `json:"state"`
	Ready           bool             `json:"ready"`
	ErrorCode       string           `json:"error_code,omitempty"`
	Error           string           `json:"error,omitempty"`
	NextAction      string           `json:"next_action,omitempty"`
	NextStep        string           `json:"next_step,omitempty"`
	DownloadedBytes int64            `json:"downloaded_bytes"`
	TotalBytes      int64            `json:"total_bytes"`
	VerifiedFiles   int              `json:"verified_files"`
	Files           []voiceFileState `json:"files,omitempty"`
	Missing         []string         `json:"missing,omitempty"`
	CorruptFiles    []string         `json:"corrupt_files,omitempty"`
	Quarantined     []string         `json:"quarantined,omitempty"`
	ManifestVersion string           `json:"manifest_version,omitempty"`
	ManifestSource  string           `json:"manifest_source,omitempty"`
	UpdatedAtMS     int64            `json:"updated_at_ms"`
	// BATCH10: 断点续传与并发契约字段。
	Resumable    bool   `json:"resumable"`
	PartialBytes int64  `json:"partial_bytes"`
	ResumeMode   string `json:"resume_mode,omitempty"` // fresh|range_206|full_200_no_range
	ResumedBytes int64  `json:"resumed_bytes"`
}

type voicePackActive struct {
	Pack            string
	State           string
	Manifest        voicePackManifest
	ManifestURL     string
	ManifestSource  string
	DownloadedBytes int64
	TotalBytes      int64
	ErrorCode       string
	Error           string
	NextAction      string
	NextStep        string
	Quarantined     []string
	StartedAtMS     int64
	Cancel          context.CancelFunc
	Done            chan struct{}
	// BATCH10: 断点续传字段（在 packMu 保护下更新）。
	Resumable    bool
	PartialBytes int64
	ResumeMode   string
	ResumedBytes int64
}

func (a *voicePackActive) snapshot() voicePackState {
	st := voicePackState{
		Pack:            a.Pack,
		State:           a.State,
		Ready:           a.State == voicePackStateAvailable,
		ErrorCode:       a.ErrorCode,
		Error:           a.Error,
		NextAction:      a.NextAction,
		NextStep:        a.NextStep,
		DownloadedBytes: a.DownloadedBytes,
		TotalBytes:      a.TotalBytes,
		Quarantined:     append([]string(nil), a.Quarantined...),
		ManifestVersion: a.Manifest.Version,
		ManifestSource:  a.ManifestSource,
		UpdatedAtMS:     time.Now().UnixMilli(),
		Resumable:       a.Resumable,
		PartialBytes:    a.PartialBytes,
		ResumeMode:      a.ResumeMode,
		ResumedBytes:    a.ResumedBytes,
	}
	return st
}

// voiceStateError 是语音接口的结构化错误：error_code + next_action + next_step，
// Unwrap 保留既有 errVoiceNotReady 等哨兵错误兼容。
type voiceStateError struct {
	Code       string
	NextAction string
	NextStep   string
	Err        error
}

func (e *voiceStateError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}

func (e *voiceStateError) Unwrap() error { return e.Err }

func voiceErrorFromPack(pack string, ps voicePackState, base error) error {
	code := ps.ErrorCode
	if code == "" {
		if ps.State == voicePackStateCorrupt {
			code = "pack_corrupt"
		} else {
			code = "pack_not_ready"
		}
	}
	action := ps.NextAction
	if action == "" {
		action = "download_pack"
	}
	step := ps.NextStep
	if step == "" {
		step = "请先下载或修复 " + pack + " 语音包后再重试"
	}
	return &voiceStateError{Code: code, NextAction: action, NextStep: step, Err: base}
}

func voiceErrorEnvelope(err error, st voiceStatus) map[string]any {
	m := map[string]any{"ok": false, "error": err.Error(), "status": st}
	var ve *voiceStateError
	if errors.As(err, &ve) {
		m["error_code"] = ve.Code
		m["next_action"] = ve.NextAction
		m["next_step"] = ve.NextStep
	} else {
		m["error_code"] = "voice_error"
		m["next_action"] = "retry"
		m["next_step"] = "请检查语音包与语音运行时日志后重试"
	}
	return m
}

// runVoiceCall 统一 TTS/唱歌/ASR 的硬超时与取消传播：调用返回的 ctx 真实传给 runner。
func (s *voiceService) runVoiceCall(ctx context.Context, op string, fn func(context.Context) error) error {
	timeout := s.callTimeout
	if timeout <= 0 {
		timeout = voicePackDefaultCallTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := fn(callCtx)
	if err == nil {
		return nil
	}
	var existing *voiceStateError
	if errors.As(err, &existing) {
		return err
	}
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &voiceStateError{
			Code: op + "_timeout", NextAction: "retry",
			NextStep: "语音调用超时，已中止本次推理；请缩短输入或检查运行环境后重试",
			Err:      fmt.Errorf("%s timeout: %w", op, err),
		}
	}
	if errors.Is(callCtx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return &voiceStateError{
			Code: op + "_canceled", NextAction: "retry",
			NextStep: "语音调用已取消，未产出结果；可重新发起",
			Err:      fmt.Errorf("%s canceled: %w", op, err),
		}
	}
	return &voiceStateError{
		Code: op + "_failed", NextAction: "retry",
		NextStep: "语音调用失败，请检查语音运行时与模型文件日志后重试",
		Err:      err,
	}
}

func (s *voiceService) specsFor(pack string) []voiceFileSpec {
	switch pack {
	case "speaking":
		if len(s.speakingSpecs) > 0 {
			return s.speakingSpecs
		}
		return voiceSpeakingFiles
	case "singing":
		if len(s.singingSpecs) > 0 {
			return s.singingSpecs
		}
		return voiceSingingFiles
	}
	return nil
}

func voiceOptionalFileFor(pack string) string {
	if pack == "speaking" {
		return voiceOptionalSpeakingFile
	}
	return ""
}

func (s *voiceService) packManifestPath(pack string) string {
	return filepath.Join(s.root, "voice-pack-"+pack+".json")
}

func (s *voiceService) packFailureMarkerPath(pack string) string {
	return filepath.Join(s.root, ".voice-pack-state-"+pack+".json")
}

func (s *voiceService) packHTTPClient() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

func (s *voiceService) ensurePacksLocked() {
	if s.packLoaded {
		return
	}
	s.packLoaded = true
	if s.packManifests == nil {
		s.packManifests = map[string]voicePackManifest{}
	}
	if s.packManifestErr == nil {
		s.packManifestErr = map[string]string{}
	}
	if s.packActive == nil {
		s.packActive = map[string]*voicePackActive{}
	}
	if s.packFailed == nil {
		s.packFailed = map[string]voicePackState{}
	}
	for _, pack := range []string{"speaking", "singing"} {
		mp := s.packManifestPath(pack)
		if data, err := os.ReadFile(mp); err == nil {
			var m voicePackManifest
			if err := json.Unmarshal(data, &m); err != nil {
				s.packManifestErr[pack] = "manifest JSON 损坏: " + err.Error()
			} else {
				s.packManifests[pack] = m
			}
		}
		fp := s.packFailureMarkerPath(pack)
		if data, err := os.ReadFile(fp); err == nil {
			var st voicePackState
			if json.Unmarshal(data, &st) == nil && st.Pack == pack && st.State != "" {
				s.packFailed[pack] = st
			}
		}
	}
}

func (s *voiceService) manifestLocked(pack string) (voicePackManifest, bool, string) {
	m, ok := s.packManifests[pack]
	return m, ok, s.packManifestErr[pack]
}

func (s *voiceService) packHook(pack, phase string) {
	s.packMu.Lock()
	hook := s.packPhaseHook
	s.packMu.Unlock()
	if hook != nil {
		hook(pack, phase)
	}
}

func voicePackSafeRel(rel string) (string, error) {
	clean, err := sandboxSafeRel(rel)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(clean, ".voice") || strings.HasPrefix(clean, "voice-pack-") {
		return "", errors.New("rel 不能占用内部保留文件名")
	}
	return clean, nil
}

func voicePackSecureTarget(root, rel string) (string, error) {
	clean, err := voicePackSafeRel(rel)
	if err != nil {
		return "", err
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	cur := rootAbs
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if sandboxIsReparse(info) {
			return "", errSandboxLinkEscape
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", errSandboxLinkEscape
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", errSandboxLinkEscape
		}
	}
	return filepath.Join(rootAbs, filepath.FromSlash(clean)), nil
}

func validateVoicePackManifest(pack string, m voicePackManifest, specs []voiceFileSpec) error {
	if m.Pack != pack {
		return fmt.Errorf("manifest pack=%q 与请求 pack=%q 不一致", m.Pack, pack)
	}
	if len(m.Files) == 0 {
		return errors.New("manifest files 为空")
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range m.Files {
		rel, err := voicePackSafeRel(f.Rel)
		if err != nil {
			return fmt.Errorf("文件路径不安全 %q: %w", f.Rel, err)
		}
		if seen[rel] {
			return fmt.Errorf("manifest 文件重复: %s", rel)
		}
		seen[rel] = true
		if f.Size <= 0 || f.Size > voicePackMaxSingleFileBytes {
			return fmt.Errorf("文件 %s 大小非法: %d", rel, f.Size)
		}
		total += f.Size
		if total > voicePackMaxTotalBytes {
			return fmt.Errorf("manifest 总大小超过上限 %d 字节", voicePackMaxTotalBytes)
		}
		sum := strings.ToLower(strings.TrimSpace(f.SHA256))
		if len(sum) != 64 {
			return fmt.Errorf("文件 %s sha256 必须为 64 位十六进制", rel)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return fmt.Errorf("文件 %s sha256 非法: %w", rel, err)
		}
		if f.URL != "" {
			u, err := url.Parse(f.URL)
			if err != nil {
				return fmt.Errorf("文件 %s URL 非法: %w", rel, err)
			}
			if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
				return fmt.Errorf("文件 %s URL 协议不支持: %s", rel, u.Scheme)
			}
		}
	}
	optional := voiceOptionalFileFor(pack)
	for _, spec := range specs {
		if spec.Rel == optional {
			continue
		}
		if !seen[spec.Rel] {
			return fmt.Errorf("manifest 缺少必需文件: %s", spec.Rel)
		}
		for _, f := range m.Files {
			if f.Rel == spec.Rel && f.Size < spec.MinBytes {
				return fmt.Errorf("manifest 文件 %s 声明大小 %d 小于最小要求 %d", spec.Rel, f.Size, spec.MinBytes)
			}
		}
	}
	return nil
}

func (s *voiceService) computePackDiskState(pack string, manifest voicePackManifest, hasManifest bool, manifestErr string) voicePackState {
	st := voicePackState{Pack: pack, UpdatedAtMS: time.Now().UnixMilli()}
	fail := func(state, code, msg, nextAction, nextStep string) voicePackState {
		st.State = state
		st.Ready = false
		st.ErrorCode = code
		st.Error = msg
		st.NextAction = nextAction
		st.NextStep = nextStep
		return st
	}
	if pack != "speaking" && pack != "singing" {
		return fail(voicePackStateCorrupt, "unknown_pack", "未知语音包: "+pack, "choose_pack", "可选语音包为 speaking 或 singing")
	}
	if manifestErr != "" {
		return fail(voicePackStateCorrupt, "manifest_invalid", manifestErr, "fix_manifest", "模型目录 voice-pack-"+pack+".json 损坏或无效，请重新下载/修复清单")
	}
	specs := s.specsFor(pack)
	if hasManifest {
		if err := validateVoicePackManifest(pack, manifest, specs); err != nil {
			return fail(voicePackStateCorrupt, "manifest_invalid", err.Error(), "fix_manifest", "语音包清单无效："+err.Error())
		}
		st.ManifestVersion = manifest.Version
		st.ManifestSource = s.packManifestPath(pack)
		var total, presentBytes int64
		var missing []string
		var corrupt []string
		verified := 0
		firstCode := ""
		for _, mf := range manifest.Files {
			total += mf.Size
			fs := voiceFileState{Rel: mf.Rel}
			target, terr := voicePackSecureTarget(s.root, mf.Rel)
			var fi os.FileInfo
			var err error
			if terr != nil {
				err = terr
			} else {
				fi, err = os.Stat(target)
			}
			switch {
			case err != nil || fi.IsDir():
				if terr != nil {
					fs.Problem = "unsafe path: " + terr.Error()
					corrupt = append(corrupt, mf.Rel)
					if firstCode == "" {
						firstCode = "unsafe_path"
					}
					missing = append(missing, mf.Rel+" (unsafe path)")
				} else {
					fs.Problem = "missing"
					missing = append(missing, mf.Rel+" (missing)")
				}
			case fi.Size() != mf.Size:
				fs.Present = true
				fs.Bytes = fi.Size()
				fs.Problem = fmt.Sprintf("size mismatch: got %d bytes, expect %d", fi.Size(), mf.Size)
				corrupt = append(corrupt, mf.Rel)
				if firstCode == "" {
					firstCode = "size_mismatch"
				}
				missing = append(missing, mf.Rel+" (size mismatch)")
				presentBytes += fi.Size()
			default:
				fs.Present = true
				fs.Bytes = fi.Size()
				sum, herr := fileSHA256(target)
				if herr != nil || !strings.EqualFold(sum, mf.SHA256) {
					fs.Problem = fmt.Sprintf("checksum mismatch: got %s, expect %s", sum, strings.ToLower(mf.SHA256))
					corrupt = append(corrupt, mf.Rel)
					if firstCode == "" || firstCode == "size_mismatch" {
						firstCode = "checksum_mismatch"
					}
					missing = append(missing, mf.Rel+" (checksum mismatch)")
				} else {
					verified++
				}
				presentBytes += fi.Size()
			}
			st.Files = append(st.Files, fs)
		}
		st.TotalBytes = total
		st.DownloadedBytes = presentBytes
		st.VerifiedFiles = verified
		st.Missing = missing
		if len(corrupt) > 0 {
			st.CorruptFiles = corrupt
			return fail(voicePackStateCorrupt, firstCode, fmt.Sprintf("%d 个文件大小或 SHA256 校验失败", len(corrupt)), "verify_pack", "运行 pack_verify 隔离损坏文件后重新下载语音包")
		}
		if len(missing) == len(manifest.Files) {
			return fail(voicePackStateNotDownloaded, "pack_not_downloaded", "语音包尚未下载", "download_pack", "请通过 pack_download 提供清单 URL 下载语音包，或手动放置完整文件与清单")
		}
		if len(missing) > 0 {
			return fail(voicePackStateCorrupt, "incomplete_pack", fmt.Sprintf("语音包缺少 %d 个文件", len(missing)), "download_pack", "语音包文件不完整，请重新下载语音包")
		}
		st.State = voicePackStateAvailable
		st.Ready = true
		st.DownloadedBytes = total
		return st
	}
	// 无 manifest：按预设规格的最小大小检查（不做哈希，无法声称已哈希校验）。
	optional := voiceOptionalFileFor(pack)
	var total, presentBytes int64
	verified := 0
	required := 0
	missingRequired := 0
	var missing []string
	var corrupt []string
	firstCode := ""
	anyPresent := false
	for _, spec := range specs {
		if spec.Rel == optional {
			continue
		}
		required++
		total += spec.MinBytes
		fs := voiceFileState{Rel: spec.Rel}
		target, terr := voicePackSecureTarget(s.root, spec.Rel)
		var fi os.FileInfo
		var err error
		if terr != nil {
			err = terr
		} else {
			fi, err = os.Stat(target)
		}
		switch {
		case err != nil || fi.IsDir():
			if terr != nil {
				fs.Problem = "unsafe path: " + terr.Error()
				corrupt = append(corrupt, spec.Rel)
				missing = append(missing, spec.Rel+" (unsafe path)")
				if firstCode == "" {
					firstCode = "unsafe_path"
				}
			} else {
				fs.Problem = "missing"
				missing = append(missing, spec.Rel+" (missing)")
				missingRequired++
			}
		case fi.Size() < spec.MinBytes:
			anyPresent = true
			fs.Present = true
			fs.Bytes = fi.Size()
			fs.Problem = fmt.Sprintf("incomplete download: %d bytes, expect at least %d", fi.Size(), spec.MinBytes)
			corrupt = append(corrupt, spec.Rel)
			missing = append(missing, spec.Rel+" (incomplete download)")
			presentBytes += fi.Size()
			if firstCode == "" {
				firstCode = "incomplete_download"
			}
		default:
			anyPresent = true
			fs.Present = true
			fs.Bytes = fi.Size()
			verified++
			presentBytes += fi.Size()
		}
		st.Files = append(st.Files, fs)
	}
	st.TotalBytes = total
	st.DownloadedBytes = presentBytes
	st.VerifiedFiles = verified
	st.Missing = missing
	if len(corrupt) > 0 {
		st.CorruptFiles = corrupt
		return fail(voicePackStateCorrupt, firstCode, "语音包存在不完整/损坏文件", "download_pack", "文件大小不足视为下载残片，不启用；请重新下载语音包")
	}
	if !anyPresent || verified == 0 {
		return fail(voicePackStateNotDownloaded, "pack_not_downloaded", "语音包尚未下载", "download_pack", "请通过 pack_download 下载语音包，或手动放置完整模型文件")
	}
	if missingRequired > 0 {
		return fail(voicePackStateCorrupt, "incomplete_pack", fmt.Sprintf("语音包缺少 %d 个必需文件", missingRequired), "download_pack", "语音包文件不完整，请重新下载语音包")
	}
	st.State = voicePackStateAvailable
	st.Ready = true
	return st
}

func (s *voiceService) persistPackFailureMarker(pack string, st voicePackState) {
	if data, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = durableAtomicWrite(s.packFailureMarkerPath(pack), data, 0o644)
	}
}

func (s *voiceService) packState(pack string) voicePackState {
	s.packMu.Lock()
	s.ensurePacksLocked()
	if active := s.packActive[pack]; active != nil {
		st := active.snapshot()
		s.packMu.Unlock()
		return st
	}
	failed, hasFailed := s.packFailed[pack]
	manifest, hasManifest, manifestErr := s.manifestLocked(pack)
	s.packMu.Unlock()

	disk := s.computePackDiskState(pack, manifest, hasManifest, manifestErr)
	if disk.State == voicePackStateAvailable {
		if hasFailed {
			s.packMu.Lock()
			delete(s.packFailed, pack)
			s.packMu.Unlock()
			_ = os.Remove(s.packFailureMarkerPath(pack))
		}
		return disk
	}
	if hasFailed {
		st := failed
		st.Files = disk.Files
		st.Missing = disk.Missing
		st.DownloadedBytes = disk.DownloadedBytes
		st.TotalBytes = disk.TotalBytes
		st.VerifiedFiles = disk.VerifiedFiles
		st.CorruptFiles = append([]string(nil), failed.CorruptFiles...)
		st.Quarantined = append([]string(nil), failed.Quarantined...)
		st.Ready = false
		if st.State == "" {
			st.State = voicePackStateCorrupt
		}
		st.UpdatedAtMS = time.Now().UnixMilli()
		return st
	}
	if hasManifest && disk.State != voicePackStateAvailable {
		_, partial := s.inspectVoicePackPartials(pack, manifest)
		if partial > 0 {
			disk.Resumable = true
			disk.PartialBytes = partial
		}
	}
	return disk
}

// PackStatus 返回指定语音包的真实状态（未知包明确报错）。
func (s *voiceService) PackStatus(pack string) (voicePackState, error) {
	if pack != "speaking" && pack != "singing" {
		return voicePackState{Pack: pack, State: voicePackStateCorrupt, ErrorCode: "unknown_pack", Error: "未知语音包: " + pack,
				NextAction: "choose_pack", NextStep: "可选语音包为 speaking 或 singing", UpdatedAtMS: time.Now().UnixMilli()},
			&voiceStateError{Code: "unknown_pack", NextAction: "choose_pack", NextStep: "可选语音包为 speaking 或 singing", Err: errors.New("unknown voice pack: " + pack)}
	}
	return s.packState(pack), nil
}

func (s *voiceService) readManifestPath(path string) (voicePackManifest, error) {
	var m voicePackManifest
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if len(data) > voicePackMaxManifestBytes {
		return m, fmt.Errorf("manifest 超过大小上限 %d 字节", voicePackMaxManifestBytes)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("manifest JSON 无效: %w", err)
	}
	return m, nil
}

func (s *voiceService) fetchManifestURL(manifestURL string) (voicePackManifest, error) {
	var m voicePackManifest
	u, err := url.Parse(manifestURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return m, fmt.Errorf("manifest_url 必须是 http/https URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return m, err
	}
	resp, err := s.packHTTPClient().Do(req)
	if err != nil {
		return m, fmt.Errorf("获取 manifest 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m, fmt.Errorf("获取 manifest HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, voicePackMaxManifestBytes+1))
	if err != nil {
		return m, err
	}
	if len(data) > voicePackMaxManifestBytes {
		return m, fmt.Errorf("manifest 超过大小上限 %d 字节", voicePackMaxManifestBytes)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("manifest JSON 无效: %w", err)
	}
	return m, nil
}

const (
	voicePackResumeMetaName = "resume.json"
	voicePackDiskMargin     = 64 << 20 // 预留 64MB 安全余量，避免写满磁盘
)

type voicePackResumeMeta struct {
	Pack            string          `json:"pack"`
	ManifestVersion string          `json:"manifest_version"`
	Files           []voicePackFile `json:"files"`
	UpdatedAtMS     int64           `json:"updated_at_ms"`
}

func voicePackTempRoot(root, pack string) string {
	return filepath.Join(root, ".voice-download", pack)
}

func voicePackResumeMetaPath(tempRoot string) string {
	return filepath.Join(tempRoot, voicePackResumeMetaName)
}

func voicePackPartialPath(tempRoot, rel string) string {
	return filepath.Join(tempRoot, filepath.FromSlash(rel)+".part")
}

func readVoicePackResumeMeta(tempRoot string) (voicePackResumeMeta, bool) {
	var m voicePackResumeMeta
	raw, err := os.ReadFile(voicePackResumeMetaPath(tempRoot))
	if err != nil || len(raw) > voicePackMaxManifestBytes || json.Unmarshal(raw, &m) != nil || m.Pack == "" {
		return m, false
	}
	return m, true
}

func voicePackResumeMetaMatches(m voicePackResumeMeta, pack string, manifest voicePackManifest) bool {
	if m.Pack != pack || m.ManifestVersion != manifest.Version || len(m.Files) != len(manifest.Files) {
		return false
	}
	for i := range manifest.Files {
		a, b := m.Files[i], manifest.Files[i]
		if a.Rel != b.Rel || a.Size != b.Size || !strings.EqualFold(a.SHA256, b.SHA256) {
			return false
		}
	}
	return true
}

func writeVoicePackResumeMeta(tempRoot, pack string, manifest voicePackManifest) error {
	if err := os.MkdirAll(tempRoot, 0o755); err != nil {
		return err
	}
	meta := voicePackResumeMeta{Pack: pack, ManifestVersion: manifest.Version, Files: manifest.Files, UpdatedAtMS: time.Now().UnixMilli()}
	return durableWriteJSON(voicePackResumeMetaPath(tempRoot), meta, 0o600)
}

// inspectVoicePackPartials 只统计与当前 manifest 匹配的已有 .part 残片字节数；
// manifest 变更或 meta 不匹配时旧残片视为无效（启动下载时会清理）。
func (s *voiceService) inspectVoicePackPartials(pack string, manifest voicePackManifest) (map[string]int64, int64) {
	tempRoot := voicePackTempRoot(s.root, pack)
	out := map[string]int64{}
	var total int64
	meta, ok := readVoicePackResumeMeta(tempRoot)
	if !ok || !voicePackResumeMetaMatches(meta, pack, manifest) {
		return out, 0
	}
	for _, mf := range manifest.Files {
		p := voicePackPartialPath(tempRoot, mf.Rel)
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= mf.Size {
			out[mf.Rel] = fi.Size()
			total += fi.Size()
		}
	}
	return out, total
}

func (s *voiceService) packFreeSpace(dir string) (int64, error) {
	if s.freeSpace != nil {
		return s.freeSpace(dir)
	}
	return updatePlatformFreeSpace(dir)
}

// StartPackDownload 启动异步下载（真实状态 downloading → verifying → available/corrupt）。
// BATCH10: 支持 .part 断点续传（Range 206）、服务器忽略 Range 返回 200 时全量重下并标注
// resume_mode=full_200_no_range、并发同包 pack_busy、取消隔离残片、磁盘空间预检 disk_full。
func (s *voiceService) StartPackDownload(pack, manifestURL, manifestPath string, timeout time.Duration) (voicePackState, error) {
	pack = strings.TrimSpace(pack)
	manifestURL = strings.TrimSpace(manifestURL)
	manifestPath = strings.TrimSpace(manifestPath)
	if pack != "speaking" && pack != "singing" {
		return voicePackState{}, &voiceStateError{Code: "unknown_pack", NextAction: "choose_pack", NextStep: "可选语音包为 speaking 或 singing", Err: errors.New("unknown voice pack: " + pack)}
	}
	s.packMu.Lock()
	s.ensurePacksLocked()
	if active := s.packActive[pack]; active != nil {
		st := active.snapshot()
		s.packMu.Unlock()
		return st, &voiceStateError{Code: "pack_busy", NextAction: "pack_status", NextStep: "该语音包正在下载/校验中，请等待完成或先 pack_cancel", Err: errors.New("voice pack download already running")}
	}
	s.packMu.Unlock()

	var manifest voicePackManifest
	var err error
	source := ""
	switch {
	case manifestPath != "":
		manifest, err = s.readManifestPath(manifestPath)
		source = manifestPath
	case manifestURL != "":
		manifest, err = s.fetchManifestURL(manifestURL)
		source = manifestURL
	default:
		existing := s.packManifestPath(pack)
		if _, statErr := os.Stat(existing); statErr == nil {
			manifest, err = s.readManifestPath(existing)
			source = existing
		} else {
			return s.packState(pack), &voiceStateError{Code: "manifest_required", NextAction: "configure_voice_pack", NextStep: "未找到语音包清单：请通过 manifest_url 或 manifest_path 提供含 rel/size/sha256/url 的清单 JSON", Err: errors.New("voice pack manifest required")}
		}
	}
	if err != nil {
		return s.packState(pack), &voiceStateError{Code: "manifest_invalid", NextAction: "fix_manifest", NextStep: "语音包清单读取/解析失败：" + err.Error(), Err: err}
	}
	if err := validateVoicePackManifest(pack, manifest, s.specsFor(pack)); err != nil {
		return s.packState(pack), &voiceStateError{Code: "manifest_invalid", NextAction: "fix_manifest", NextStep: "语音包清单校验失败：" + err.Error(), Err: err}
	}
	var total int64
	for _, f := range manifest.Files {
		total += f.Size
	}
	_, existingPartial := s.inspectVoicePackPartials(pack, manifest)
	if existingPartial > total {
		existingPartial = total
	}
	remaining := total - existingPartial
	if remaining < 0 {
		remaining = 0
	}
	free, ferr := s.packFreeSpace(s.root)
	if ferr != nil || free < remaining+voicePackDiskMargin {
		msg := "磁盘剩余空间不足，无法下载语音包"
		detail := ""
		if ferr != nil {
			msg = "无法读取磁盘剩余空间，已拒绝下载"
			detail = "：" + ferr.Error()
		}
		code := "disk_full"
		action := "free_disk_space"
		if ferr != nil {
			code = "disk_check_failed"
			action = "retry"
		}
		nextStep := fmt.Sprintf("需要至少 %d 字节可用空间（含 %d 字节余量），当前可用 %d 字节%s；请清理磁盘后重试", remaining+voicePackDiskMargin, voicePackDiskMargin, free, detail)
		st := s.packState(pack)
		st.State = voicePackStateNotDownloaded
		st.Ready = false
		st.ErrorCode = code
		st.Error = msg
		st.NextAction = action
		st.NextStep = nextStep
		st.Resumable = existingPartial > 0
		st.PartialBytes = existingPartial
		st.UpdatedAtMS = time.Now().UnixMilli()
		s.packMu.Lock()
		s.packFailed[pack] = st
		s.packMu.Unlock()
		s.persistPackFailureMarker(pack, st)
		return st, &voiceStateError{Code: code, NextAction: action, NextStep: nextStep, Err: errors.New(msg)}
	}
	if timeout <= 0 {
		timeout = time.Duration(voicePackDefaultDownloadSec) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	active := &voicePackActive{
		Pack: pack, State: voicePackStateDownloading, Manifest: manifest,
		ManifestURL: manifestURL, ManifestSource: source,
		TotalBytes: total, StartedAtMS: time.Now().UnixMilli(),
		DownloadedBytes: existingPartial, PartialBytes: existingPartial,
		Resumable: existingPartial > 0,
		Cancel:    cancel, Done: make(chan struct{}),
	}
	s.packMu.Lock()
	s.ensurePacksLocked()
	if existing := s.packActive[pack]; existing != nil {
		s.packMu.Unlock()
		cancel()
		return existing.snapshot(), &voiceStateError{Code: "pack_busy", NextAction: "pack_status", NextStep: "该语音包正在下载/校验中，请等待完成或先 pack_cancel", Err: errors.New("voice pack download already running")}
	}
	delete(s.packFailed, pack)
	s.packActive[pack] = active
	st := active.snapshot()
	s.packMu.Unlock()
	s.packHook(pack, voicePackStateDownloading)
	go s.runPackDownload(pack, ctx, cancel, active)
	return st, nil
}

func resolveVoicePackFileURL(manifestURL, fileURL string) (string, error) {
	fileURL = strings.TrimSpace(fileURL)
	if fileURL == "" {
		return "", errors.New("manifest 文件缺少 url")
	}
	ref, err := url.Parse(fileURL)
	if err != nil {
		return "", fmt.Errorf("文件 URL 无效: %w", err)
	}
	if ref.IsAbs() {
		if ref.Scheme != "http" && ref.Scheme != "https" {
			return "", fmt.Errorf("不支持的下载协议: %s", ref.Scheme)
		}
		return ref.String(), nil
	}
	if manifestURL == "" {
		return "", errors.New("相对文件 URL 必须配合 manifest_url 使用")
	}
	base, err := url.Parse(manifestURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return "", errors.New("manifest_url 必须是 http/https URL")
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", fmt.Errorf("不支持的下载协议: %s", resolved.Scheme)
	}
	return resolved.String(), nil
}

func (s *voiceService) addPackProgress(pack string, n int64) {
	if n <= 0 {
		return
	}
	s.packMu.Lock()
	if a := s.packActive[pack]; a != nil {
		a.DownloadedBytes += n
		if a.DownloadedBytes > a.TotalBytes && a.TotalBytes > 0 {
			a.DownloadedBytes = a.TotalBytes
		}
		a.PartialBytes += n
		if a.PartialBytes > a.TotalBytes && a.TotalBytes > 0 {
			a.PartialBytes = a.TotalBytes
		}
		if a.PartialBytes > 0 {
			a.Resumable = true
		}
	}
	s.packMu.Unlock()
}

func (s *voiceService) setPackActivePhase(pack, phase string) {
	s.packMu.Lock()
	if a := s.packActive[pack]; a != nil {
		a.State = phase
	}
	s.packMu.Unlock()
	s.packHook(pack, phase)
}

func (s *voiceService) quarantinePackFile(pack, rel, src string) string {
	now := time.Now()
	name := strings.ReplaceAll(rel, "/", "__") + ".bad-" + now.Format("20060102-150405") + fmt.Sprintf("-%d", now.UnixNano()%1_000_000)
	qRel := filepath.ToSlash(filepath.Join(".voice-quarantine", pack, name))
	dst := filepath.Join(s.root, filepath.FromSlash(qRel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return ""
	}
	if err := os.Rename(src, dst); err != nil {
		// 跨卷/占用时退化为复制后删除，仍不把损坏文件留在启用路径。
		if data, rerr := os.ReadFile(src); rerr == nil {
			if werr := os.WriteFile(dst, data, 0o644); werr == nil {
				_ = os.Remove(src)
				return qRel
			}
		}
		return ""
	}
	return qRel
}

func (s *voiceService) finishPackActive(pack string, failState *voicePackState, successManifest *voicePackManifest) (chan struct{}, bool) {
	s.packMu.Lock()
	a := s.packActive[pack]
	delete(s.packActive, pack)
	var done chan struct{}
	if a != nil {
		done = a.Done
	}
	if failState != nil {
		s.packFailed[pack] = *failState
	}
	if successManifest != nil {
		delete(s.packFailed, pack)
		delete(s.packManifestErr, pack)
		s.packManifests[pack] = *successManifest
	}
	s.packMu.Unlock()
	if failState != nil {
		s.persistPackFailureMarker(pack, *failState)
	}
	return done, a != nil
}

func (s *voiceService) runPackDownload(pack string, ctx context.Context, cancel context.CancelFunc, active *voicePackActive) {
	defer cancel()
	tempRoot := voicePackTempRoot(s.root, pack)
	manifest := active.Manifest
	keepTemp := true
	doneClosed := false
	closeDone := func(done chan struct{}) {
		if done != nil && !doneClosed {
			doneClosed = true
			close(done)
		}
	}
	defer func() {
		if !keepTemp {
			_ = os.RemoveAll(tempRoot)
		}
	}()
	clearResumeFields := func() {
		s.packMu.Lock()
		if a := s.packActive[pack]; a != nil {
			a.Resumable = false
			a.PartialBytes = 0
			a.ResumeMode = ""
			a.ResumedBytes = 0
		}
		s.packMu.Unlock()
	}
	failWith := func(state, code, msg, nextAction, nextStep string, corrupt, quarantined []string) {
		s.packMu.Lock()
		resumable, partial, mode, resumed := false, int64(0), "", int64(0)
		if a := s.packActive[pack]; a != nil {
			resumable, partial, mode, resumed = a.Resumable, a.PartialBytes, a.ResumeMode, a.ResumedBytes
		}
		s.packMu.Unlock()
		st := voicePackState{
			Pack: pack, State: state, Ready: false, ErrorCode: code, Error: msg,
			NextAction: nextAction, NextStep: nextStep,
			ManifestVersion: manifest.Version, ManifestSource: active.ManifestSource,
			CorruptFiles: corrupt, Quarantined: quarantined, UpdatedAtMS: time.Now().UnixMilli(),
			Resumable: resumable, PartialBytes: partial, ResumeMode: mode, ResumedBytes: resumed,
		}
		done, ok := s.finishPackActive(pack, &st, nil)
		if ok {
			closeDone(done)
		}
		s.packHook(pack, state)
	}
	// 取消：残片移入隔离区并清理下载目录，状态回到未下载，不保留可续传残片。
	quarantineAndCleanPartial := func() []string {
		var quarantined []string
		_ = filepath.Walk(tempRoot, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil || info == nil || !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(tempRoot, path)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if rel == voicePackResumeMetaName {
				return nil
			}
			rel = strings.TrimSuffix(rel, ".part")
			if q := s.quarantinePackFile(pack, "partial-"+strings.ReplaceAll(rel, "/", "__"), path); q != "" {
				quarantined = append(quarantined, q)
			}
			return nil
		})
		clearResumeFields()
		_ = os.RemoveAll(tempRoot)
		keepTemp = false
		return quarantined
	}
	failCtx := func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			s.packMu.Lock()
			partial := int64(0)
			if a := s.packActive[pack]; a != nil {
				partial = a.PartialBytes
			}
			s.packMu.Unlock()
			if partial > 0 {
				_ = writeVoicePackResumeMeta(tempRoot, pack, manifest)
			}
			failWith(voicePackStateNotDownloaded, "download_timeout", "语音包下载超时", "download_pack", "下载超时已中止，已保留残片可断点续传；请检查网络后重新发起 pack_download", nil, nil)
			return
		}
		quarantined := quarantineAndCleanPartial()
		failWith(voicePackStateNotDownloaded, "download_canceled", "语音包下载已取消", "download_pack", "下载已取消，残片已隔离清理，未启用；可重新下载语音包", nil, quarantined)
	}

	// 续传元数据校验：manifest 或文件清单变化时旧残片不再适用，清理重来。
	if meta, ok := readVoicePackResumeMeta(tempRoot); !ok || !voicePackResumeMetaMatches(meta, pack, manifest) {
		_ = os.RemoveAll(tempRoot)
	}
	if err := writeVoicePackResumeMeta(tempRoot, pack, manifest); err != nil {
		keepTemp = false
		failWith(voicePackStateNotDownloaded, "download_failed", "初始化下载临时目录失败: "+err.Error(), "download_pack", "无法写入语音包临时目录，请检查磁盘空间/权限后重试", nil, nil)
		return
	}
	partials := map[string]int64{}
	var initialPartial int64
	for _, mf := range manifest.Files {
		p := voicePackPartialPath(tempRoot, mf.Rel)
		if fi, err := os.Lstat(p); err == nil {
			if fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= mf.Size {
				partials[mf.Rel] = fi.Size()
				initialPartial += fi.Size()
			} else {
				_ = os.Remove(p)
			}
		}
	}
	s.packMu.Lock()
	if a := s.packActive[pack]; a != nil {
		a.DownloadedBytes = initialPartial
		if a.DownloadedBytes > a.TotalBytes && a.TotalBytes > 0 {
			a.DownloadedBytes = a.TotalBytes
		}
		a.PartialBytes = initialPartial
		a.Resumable = initialPartial > 0
		if initialPartial == 0 {
			a.ResumeMode = "fresh"
		}
	}
	s.packMu.Unlock()

	for _, mf := range manifest.Files {
		if ctx.Err() != nil {
			failCtx()
			return
		}
		fileURL, err := resolveVoicePackFileURL(active.ManifestURL, mf.URL)
		if err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "manifest_invalid", "文件 "+mf.Rel+" 下载地址无效: "+err.Error(), "fix_manifest", "修正语音包清单中的下载 URL 后重试", nil, nil)
			return
		}
		tmpPath := voicePackPartialPath(tempRoot, mf.Rel)
		offset := int64(0)
		if fi, statErr := os.Lstat(tmpPath); statErr == nil {
			if fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= mf.Size {
				offset = fi.Size()
			} else {
				_ = os.Remove(tmpPath)
			}
		}
		if offset == mf.Size && offset > 0 {
			if sum, herr := fileSHA256(tmpPath); herr == nil && strings.EqualFold(sum, mf.SHA256) {
				s.packMu.Lock()
				if a := s.packActive[pack]; a != nil {
					a.ResumeMode = "range_206"
					a.ResumedBytes += offset
					a.Resumable = true
				}
				s.packMu.Unlock()
				continue
			}
			// 残片哈希不符：丢弃并用全量重下该文件。
			_ = os.Remove(tmpPath)
			s.packMu.Lock()
			if a := s.packActive[pack]; a != nil {
				a.DownloadedBytes -= offset
				if a.DownloadedBytes < 0 {
					a.DownloadedBytes = 0
				}
				a.PartialBytes -= offset
				if a.PartialBytes < 0 {
					a.PartialBytes = 0
				}
			}
			s.packMu.Unlock()
			offset = 0
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
		if err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "manifest_invalid", err.Error(), "fix_manifest", "修正语音包清单中的下载 URL 后重试", nil, nil)
			return
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := s.packHTTPClient().Do(req)
		if err != nil {
			if ctx.Err() != nil {
				failCtx()
				return
			}
			_ = writeVoicePackResumeMeta(tempRoot, pack, manifest)
			failWith(voicePackStateNotDownloaded, "download_failed", "下载 "+mf.Rel+" 请求失败: "+err.Error(), "download_pack", "下载请求失败，已保留残片可断点续传；请检查网络或清单 URL 后重试", nil, nil)
			return
		}
		if offset > 0 {
			switch resp.StatusCode {
			case http.StatusPartialContent:
				wantCR := fmt.Sprintf("bytes %d-%d/%d", offset, mf.Size-1, mf.Size)
				if strings.TrimSpace(resp.Header.Get("Content-Range")) != wantCR {
					_ = resp.Body.Close()
					failWith(voicePackStateNotDownloaded, "download_range_invalid", "下载 "+mf.Rel+" 的 Range 响应不匹配", "download_pack", "上游返回的 Content-Range 与请求范围不一致，残片保留；请重试或更换下载源", nil, nil)
					return
				}
				s.packMu.Lock()
				if a := s.packActive[pack]; a != nil {
					a.ResumeMode = "range_206"
					a.ResumedBytes += offset
					a.Resumable = true
				}
				s.packMu.Unlock()
			case http.StatusOK:
				// 上游忽略 Range：如实全量重下并标注 resume_mode=full_200_no_range。
				s.packMu.Lock()
				if a := s.packActive[pack]; a != nil {
					a.DownloadedBytes -= offset
					if a.DownloadedBytes < 0 {
						a.DownloadedBytes = 0
					}
					a.PartialBytes -= offset
					if a.PartialBytes < 0 {
						a.PartialBytes = 0
					}
					a.ResumeMode = "full_200_no_range"
					if a.PartialBytes == 0 {
						a.Resumable = false
					}
				}
				s.packMu.Unlock()
				offset = 0
			default:
				_ = resp.Body.Close()
				_ = writeVoicePackResumeMeta(tempRoot, pack, manifest)
				failWith(voicePackStateNotDownloaded, "download_http_error", fmt.Sprintf("下载 %s 返回 HTTP %d", mf.Rel, resp.StatusCode), "download_pack", "上游返回非 200/206，已保留残片；请检查清单 URL/访问权限后重试", nil, nil)
				return
			}
		} else if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			_ = writeVoicePackResumeMeta(tempRoot, pack, manifest)
			failWith(voicePackStateNotDownloaded, "download_http_error", fmt.Sprintf("下载 %s 返回 HTTP %d", mf.Rel, resp.StatusCode), "download_pack", "上游返回非 200，请检查清单 URL/访问权限后重试", nil, nil)
			return
		}

		if err := os.MkdirAll(filepath.Dir(tmpPath), 0o755); err != nil {
			_ = resp.Body.Close()
			keepTemp = false
			failWith(voicePackStateCorrupt, "download_failed", err.Error(), "download_pack", "写入临时目录失败，请检查磁盘空间/权限", nil, nil)
			return
		}
		flags := os.O_CREATE | os.O_WRONLY
		if offset > 0 {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
		}
		f, err := os.OpenFile(tmpPath, flags, 0o600)
		if err != nil {
			_ = resp.Body.Close()
			keepTemp = false
			failWith(voicePackStateCorrupt, "download_failed", err.Error(), "download_pack", "写入临时目录失败，请检查磁盘空间/权限", nil, nil)
			return
		}
		buf := make([]byte, 64<<10)
		var written int64
		badSize := false
		var readErr error
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if offset+written+int64(n) > mf.Size {
					if allow := mf.Size - offset - written; allow > 0 {
						if _, werr := f.Write(buf[:allow]); werr != nil {
							readErr = werr
						} else {
							written += allow
							s.addPackProgress(pack, allow)
						}
					}
					badSize = true
					break
				}
				if _, werr := f.Write(buf[:n]); werr != nil {
					readErr = werr
					break
				}
				written += int64(n)
				s.addPackProgress(pack, int64(n))
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				readErr = rerr
				break
			}
		}
		_ = resp.Body.Close()
		if cerr := f.Close(); cerr != nil && readErr == nil {
			readErr = cerr
		}
		if badSize {
			q := s.quarantinePackFile(pack, mf.Rel, tmpPath)
			var quarantined []string
			if q != "" {
				quarantined = append(quarantined, q)
			}
			clearResumeFields()
			keepTemp = false
			failWith(voicePackStateCorrupt, "size_mismatch", fmt.Sprintf("文件 %s 大小校验失败：期望 %d 字节，实际收到超过/不足", mf.Rel, mf.Size), "download_pack", "损坏文件已隔离，未启用；请重新下载语音包", []string{mf.Rel}, quarantined)
			return
		}
		if ctx.Err() != nil {
			failCtx()
			return
		}
		if readErr != nil || offset+written != mf.Size {
			_ = writeVoicePackResumeMeta(tempRoot, pack, manifest)
			failWith(voicePackStateNotDownloaded, "download_interrupted", fmt.Sprintf("下载 %s 中断：已收到 %d/%d 字节", mf.Rel, offset+written, mf.Size), "download_pack", "下载中断，已保留残片；重新发起 pack_download 将按 Range 断点续传", nil, nil)
			return
		}
	}

	// 下载完成后进入 verifying：对临时文件重新做大小 + SHA256 复核，全部通过才落正式路径。
	s.packMu.Lock()
	if a := s.packActive[pack]; a != nil {
		a.State = voicePackStateVerifying
		a.DownloadedBytes = a.TotalBytes
		a.PartialBytes = a.TotalBytes
		a.Resumable = true
	}
	s.packMu.Unlock()
	s.packHook(pack, voicePackStateVerifying)
	for _, mf := range manifest.Files {
		tmpPath := voicePackPartialPath(tempRoot, mf.Rel)
		fi, err := os.Stat(tmpPath)
		if err != nil || fi.IsDir() || fi.Size() != mf.Size {
			q := s.quarantinePackFile(pack, mf.Rel, tmpPath)
			var quarantined []string
			if q != "" {
				quarantined = append(quarantined, q)
			}
			clearResumeFields()
			keepTemp = false
			failWith(voicePackStateCorrupt, "size_mismatch", fmt.Sprintf("校验阶段文件 %s 大小不符", mf.Rel), "download_pack", "损坏文件已隔离，未启用；请重新下载语音包", []string{mf.Rel}, quarantined)
			return
		}
		sum, err := fileSHA256(tmpPath)
		if err != nil || !strings.EqualFold(sum, mf.SHA256) {
			q := s.quarantinePackFile(pack, mf.Rel, tmpPath)
			var quarantined []string
			if q != "" {
				quarantined = append(quarantined, q)
			}
			clearResumeFields()
			keepTemp = false
			failWith(voicePackStateCorrupt, "checksum_mismatch", fmt.Sprintf("校验阶段文件 %s SHA256 不符", mf.Rel), "download_pack", "损坏文件已隔离，未启用；请重新下载语音包", []string{mf.Rel}, quarantined)
			return
		}
	}
	// 全部校验通过后原子替换到模型目录。
	for _, mf := range manifest.Files {
		tmpPath := voicePackPartialPath(tempRoot, mf.Rel)
		target, err := voicePackSecureTarget(s.root, mf.Rel)
		if err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "manifest_invalid", "目标路径不安全 "+mf.Rel+": "+err.Error(), "fix_manifest", "清单包含不安全路径，拒绝写入", []string{mf.Rel}, nil)
			return
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "install_failed", err.Error(), "download_pack", "写入模型目录失败，请检查磁盘空间/权限", []string{mf.Rel}, nil)
			return
		}
		if _, err := os.Stat(target); err == nil {
			_ = os.Remove(target)
		}
		if err := os.Rename(tmpPath, target); err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "install_failed", "写入 "+mf.Rel+" 失败: "+err.Error(), "download_pack", "写入模型目录失败，请检查文件占用/权限", []string{mf.Rel}, nil)
			return
		}
	}
	if data, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		if err := durableAtomicWrite(s.packManifestPath(pack), data, 0o644); err != nil {
			keepTemp = false
			failWith(voicePackStateCorrupt, "manifest_save_failed", "保存 manifest 失败: "+err.Error(), "download_pack", "语音包清单保存失败，请检查磁盘空间/权限后重试", nil, nil)
			return
		}
	}
	done, ok := s.finishPackActive(pack, nil, &manifest)
	if ok {
		closeDone(done)
	}
	_ = os.Remove(s.packFailureMarkerPath(pack))
	keepTemp = false
	_ = os.RemoveAll(tempRoot)
	s.packHook(pack, voicePackStateAvailable)
}

// VerifyPack 手动复核当前落盘语音包：损坏/大小不符文件被移入 .voice-quarantine
// 并落 corrupt 状态，不启用；未下载则如实返回 not_downloaded。
func (s *voiceService) VerifyPack(pack string) (voicePackState, error) {
	if pack != "speaking" && pack != "singing" {
		return voicePackState{}, &voiceStateError{Code: "unknown_pack", NextAction: "choose_pack", NextStep: "可选语音包为 speaking 或 singing", Err: errors.New("unknown voice pack: " + pack)}
	}
	s.packMu.Lock()
	s.ensurePacksLocked()
	if active := s.packActive[pack]; active != nil {
		st := active.snapshot()
		s.packMu.Unlock()
		return st, &voiceStateError{Code: "pack_busy", NextAction: "pack_status", NextStep: "该语音包正在下载/校验中，请等待完成或先 pack_cancel", Err: errors.New("voice pack download already running")}
	}
	manifest, hasManifest, manifestErr := s.manifestLocked(pack)
	s.packMu.Unlock()

	if manifestErr != "" {
		st := s.computePackDiskState(pack, manifest, hasManifest, manifestErr)
		s.packMu.Lock()
		s.packFailed[pack] = st
		s.packMu.Unlock()
		s.persistPackFailureMarker(pack, st)
		return st, nil
	}
	if !hasManifest {
		st := s.computePackDiskState(pack, manifest, false, "")
		if st.State == voicePackStateAvailable {
			s.packMu.Lock()
			delete(s.packFailed, pack)
			s.packMu.Unlock()
			_ = os.Remove(s.packFailureMarkerPath(pack))
		}
		return st, nil
	}
	if err := validateVoicePackManifest(pack, manifest, s.specsFor(pack)); err != nil {
		st := voicePackState{Pack: pack, State: voicePackStateCorrupt, ErrorCode: "manifest_invalid", Error: err.Error(),
			NextAction: "fix_manifest", NextStep: "语音包清单无效：" + err.Error(), UpdatedAtMS: time.Now().UnixMilli()}
		s.packMu.Lock()
		s.packFailed[pack] = st
		s.packMu.Unlock()
		s.persistPackFailureMarker(pack, st)
		return st, nil
	}
	var corrupt []string
	var quarantined []string
	firstCode := ""
	for _, mf := range manifest.Files {
		target, err := voicePackSecureTarget(s.root, mf.Rel)
		if err != nil {
			corrupt = append(corrupt, mf.Rel)
			if firstCode == "" {
				firstCode = "unsafe_path"
			}
			continue
		}
		fi, err := os.Stat(target)
		if err != nil || fi.IsDir() {
			continue // 缺失不算损坏，后续按 incomplete/not_downloaded 处理
		}
		bad := false
		if fi.Size() != mf.Size {
			bad = true
			if firstCode == "" {
				firstCode = "size_mismatch"
			}
		} else if sum, herr := fileSHA256(target); herr != nil || !strings.EqualFold(sum, mf.SHA256) {
			bad = true
			if firstCode == "" || firstCode == "size_mismatch" {
				firstCode = "checksum_mismatch"
			}
		}
		if bad {
			corrupt = append(corrupt, mf.Rel)
			if q := s.quarantinePackFile(pack, mf.Rel, target); q != "" {
				quarantined = append(quarantined, q)
			}
		}
	}
	disk := s.computePackDiskState(pack, manifest, true, "")
	var st voicePackState
	if len(corrupt) > 0 {
		st = disk
		st.Pack = pack
		st.State = voicePackStateCorrupt
		st.Ready = false
		st.ErrorCode = firstCode
		st.Error = fmt.Sprintf("%d 个文件校验失败并已隔离", len(corrupt))
		st.NextAction = "download_pack"
		st.NextStep = "损坏文件已隔离到 .voice-quarantine，未启用；请重新下载语音包"
		st.CorruptFiles = corrupt
		st.Quarantined = quarantined
		st.UpdatedAtMS = time.Now().UnixMilli()
		s.packMu.Lock()
		s.packFailed[pack] = st
		s.packMu.Unlock()
		s.persistPackFailureMarker(pack, st)
		return st, nil
	}
	st = disk
	if st.State == voicePackStateAvailable {
		s.packMu.Lock()
		delete(s.packFailed, pack)
		s.packMu.Unlock()
		_ = os.Remove(s.packFailureMarkerPath(pack))
		return st, nil
	}
	if st.State == voicePackStateCorrupt {
		st.NextAction = "download_pack"
		st.NextStep = "语音包文件不完整，请重新下载语音包"
		s.packMu.Lock()
		s.packFailed[pack] = st
		s.packMu.Unlock()
		s.persistPackFailureMarker(pack, st)
	}
	return st, nil
}

// CancelPackDownload 取消进行中的下载并等待后台 goroutine 收尾，返回最新状态。
func (s *voiceService) CancelPackDownload(pack string) (voicePackState, error) {
	if pack != "speaking" && pack != "singing" {
		return voicePackState{}, &voiceStateError{Code: "unknown_pack", NextAction: "choose_pack", NextStep: "可选语音包为 speaking 或 singing", Err: errors.New("unknown voice pack: " + pack)}
	}
	s.packMu.Lock()
	s.ensurePacksLocked()
	a := s.packActive[pack]
	if a == nil {
		s.packMu.Unlock()
		st := s.packState(pack)
		return st, &voiceStateError{Code: "pack_not_running", NextAction: "pack_status", NextStep: "当前没有正在进行的语音包下载任务", Err: errors.New("no active voice pack download")}
	}
	cancel := a.Cancel
	done := a.Done
	s.packMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			return s.packState(pack), &voiceStateError{Code: "cancel_timeout", NextAction: "pack_status", NextStep: "取消信号已发出但下载尚未完全收尾，请稍后查询 pack_status", Err: errors.New("voice pack cancel timeout")}
		}
	}
	return s.packState(pack), nil
}
