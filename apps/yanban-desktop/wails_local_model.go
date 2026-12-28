package main

// 本地预测模型生命周期（Rust crates/yanban-core/src/local_model.rs 的 Go 重写）：
// 按档位 GGUF 清单、Range 断点续传 + SHA-256 校验下载、磁盘空间守卫、
// 按需 llama.cpp（llama-server）运行时（空闲 5 分钟卸载）。模型与官方
// llama.cpp Windows CPU 包都只在用户点击下载后按需下载，不随安装包内置、
// 不自动下载。JSON 形状与 Rust serde 输出逐字段一致，UI（task17-bridge）
// 无需改契约；.verified-*.json / .verified-engine.json 缓存格式与 Rust 互读。

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	localModelEngineIdleSecs   = 5 * 60
	localModelDownloadChunk    = 64 * 1024
	localModelMaxAttempts      = 3
	localModelProgressInterval = 200 * time.Millisecond
)

type localModelTierSpec struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	FileName  string `json:"file_name"`
	Size      uint64 `json:"size"`
	SHA256    string `json:"sha256"`
	URL       string `json:"url"`
	MirrorURL string `json:"mirror_url,omitempty"`
	SizeLabel string `json:"size_label,omitempty"`
}

type localModelManifest struct {
	Tiers []localModelTierSpec `json:"tiers"`
}

type localEngineSpec struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Version   string `json:"version"`
	FileName  string `json:"file_name"`
	Size      uint64 `json:"size"`
	SHA256    string `json:"sha256"`
	URL       string `json:"url"`
	MirrorURL string `json:"mirror_url,omitempty"`
	SizeLabel string `json:"size_label,omitempty"`
}

type localEngineManifest struct {
	Engine localEngineSpec `json:"engine"`
}

type localModelTierView struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	SizeBytes  uint64 `json:"size_bytes"`
	SizeLabel  string `json:"size_label"`
	Downloaded bool   `json:"downloaded"`
}

// localModelStatus 与 Rust LocalModelStatus 字段一一对应。
type localModelStatus struct {
	Tier                  string               `json:"tier"`
	TierLabel             string               `json:"tier_label"`
	State                 string               `json:"state"`
	Downloaded            bool                 `json:"downloaded"`
	Ready                 bool                 `json:"ready"`
	Verified              bool                 `json:"verified"`
	Percent               uint8                `json:"percent"`
	DownloadedBytes       uint64               `json:"downloaded_bytes"`
	TotalBytes            uint64               `json:"total_bytes"`
	SizeLabel             string               `json:"size_label"`
	Path                  string               `json:"path"`
	SHA256                string               `json:"sha256"`
	Error                 string               `json:"error"`
	EngineAvailable       bool                 `json:"engine_available"`
	EngineDetail          string               `json:"engine_detail"`
	EngineState           string               `json:"engine_state"`
	EngineVersion         string               `json:"engine_version"`
	EngineFileName        string               `json:"engine_file_name"`
	EngineSizeBytes       uint64               `json:"engine_size_bytes"`
	EngineSizeLabel       string               `json:"engine_size_label"`
	EnginePercent         uint8                `json:"engine_percent"`
	EngineDownloadedBytes uint64               `json:"engine_downloaded_bytes"`
	EngineTotalBytes      uint64               `json:"engine_total_bytes"`
	EngineError           string               `json:"engine_error"`
	EnginePath            string               `json:"engine_path"`
	Tiers                 []localModelTierView `json:"tiers"`
}

type localModelProgress struct {
	Target        string `json:"target"`
	Tier          string `json:"tier"`
	State         string `json:"state"`
	ReceivedBytes uint64 `json:"received_bytes"`
	TotalBytes    uint64 `json:"total_bytes"`
	Percent       uint8  `json:"percent"`
	Error         string `json:"error"`
}

type localModelPhaseKind int

const (
	localPhaseIdle localModelPhaseKind = iota
	localPhaseDownloading
	localPhaseVerifying
	localPhaseFailed
)

type localModelPhase struct {
	kind     localModelPhaseKind
	tier     string
	received uint64
	total    uint64
	reason   string
}

type localEnginePhaseKind int

const (
	localEngineIdle localEnginePhaseKind = iota
	localEngineDownloading
	localEngineVerifying
	localEngineExtracting
	localEngineFailed
)

type localEnginePhase struct {
	kind     localEnginePhaseKind
	received uint64
	total    uint64
	reason   string
}

type localDownloadJob struct {
	cancel atomic.Bool
	done   chan struct{}
}

func (j *localDownloadJob) finished() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func parseLocalContentRange(value string) (start, end, total uint64, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(value), "bytes ")
	if !found {
		return 0, 0, 0, false
	}
	rangePart, totalPart, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, 0, false
	}
	startPart, endPart, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, 0, false
	}
	var err error
	if start, err = strconv.ParseUint(strings.TrimSpace(startPart), 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if end, err = strconv.ParseUint(strings.TrimSpace(endPart), 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if total, err = strconv.ParseUint(strings.TrimSpace(totalPart), 10, 64); err != nil {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

// buildLocalDownloadClient 对齐 Rust reqwest 配置：连接超时 15s、总超时由
// 调用方给（模型 1h / 引擎 30min）、UA yanban/<版本>、不解压传输编码
// （Go 默认会加 Accept-Encoding: gzip 并自动解压，DisableCompression 关闭）。
func buildLocalDownloadClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = platformProxyFunc // 设置·网络代理真生效
	transport.DisableCompression = true
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	return &http.Client{Transport: transport, Timeout: timeout}
}

// defaultLocalModelManifest：Qwen3.5-2B/0.8B 无 Qwen 官方 GGUF 发布（已对
// Hugging Face API 核实），用最接近的官方 GGUF 档位 Qwen3-1.7B / 0.6B Q8_0；
// 大小与 SHA256 来自 HF API LFS 元数据。部署可用
// YANBAN_LOCAL_MODEL_MANIFEST 指向 JSON 清单（本地验收夹具也用它）。
func defaultLocalModelManifest() localModelManifest {
	return localModelManifest{Tiers: []localModelTierSpec{
		{
			ID: "2b", Label: "Qwen3-1.7B", FileName: "qwen3-1.7b-q8_0.gguf",
			Size: 1_834_426_016, SHA256: "061b54daade076b5d3362dac252678d17da8c68f07560be70818cace6590cb1a",
			URL:       "https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf",
			MirrorURL: "https://hf-mirror.com/Qwen/Qwen3-1.7B-GGUF/resolve/main/Qwen3-1.7B-Q8_0.gguf",
			SizeLabel: "约 1.8 GB",
		},
		{
			ID: "0.8b", Label: "Qwen3-0.6B", FileName: "qwen3-0.6b-q8_0.gguf",
			Size: 639_446_688, SHA256: "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031",
			URL:       "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf",
			MirrorURL: "https://hf-mirror.com/Qwen/Qwen3-0.6B-GGUF/resolve/main/Qwen3-0.6B-Q8_0.gguf",
			SizeLabel: "约 640 MB",
		},
	}}
}

// defaultLocalEngine：ggml-org/llama.cpp 官方 Windows CPU 构建；大小与
// SHA256 来自 GitHub release b13528 资产 digest，发布清单前已对下载包复核。
func defaultLocalEngine() localEngineSpec {
	return localEngineSpec{
		ID: "llama.cpp-b13528-win-cpu-x64", Label: "llama.cpp b13528 Windows CPU",
		Version: "b13528", FileName: "llama-b13528-bin-win-cpu-x64.zip",
		Size: 27_725_820, SHA256: "d8905ace0685b369a556fa16a517b3b4936eaf1bc50df801f40e886eaabe9346",
		URL:       "https://github.com/ggml-org/llama.cpp/releases/download/b13528/llama-b13528-bin-win-cpu-x64.zip",
		MirrorURL: "https://gh-proxy.com/https://github.com/ggml-org/llama.cpp/releases/download/b13528/llama-b13528-bin-win-cpu-x64.zip",
		SizeLabel: "约 28 MB",
	}
}

func loadLocalModelManifest() localModelManifest {
	path := os.Getenv("YANBAN_LOCAL_MODEL_MANIFEST")
	if path == "" {
		return defaultLocalModelManifest()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return defaultLocalModelManifest()
	}
	var manifest localModelManifest
	if json.Unmarshal(data, &manifest) != nil || len(manifest.Tiers) == 0 {
		return defaultLocalModelManifest()
	}
	return manifest
}

func loadLocalEngineManifest() localEngineSpec {
	path := os.Getenv("YANBAN_LLAMA_ENGINE_MANIFEST")
	if path == "" {
		return defaultLocalEngine()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return defaultLocalEngine()
	}
	var manifest localEngineManifest
	if json.Unmarshal(data, &manifest) == nil && manifest.Engine.FileName != "" {
		return manifest.Engine
	}
	var spec localEngineSpec
	if json.Unmarshal(data, &spec) == nil && spec.FileName != "" {
		return spec
	}
	return defaultLocalEngine()
}

func localModelSHA256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法读取模型文件")
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.CopyBuffer(hasher, file, make([]byte, 1024*1024)); err != nil {
		return "", errors.New("读取模型文件失败")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func localModelValidSHA(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func localModelPercent(received, total uint64) uint8 {
	if total == 0 {
		return 0
	}
	if received > total {
		received = total
	}
	p := received * 100 / total
	if p > 100 {
		p = 100
	}
	return uint8(p)
}

func localModelHumanSize(bytes uint64) string {
	switch {
	case bytes >= 1_000_000_000:
		return fmt.Sprintf("%.1f GB", float64(bytes)/1_000_000_000.0)
	case bytes >= 1_000_000:
		return fmt.Sprintf("%.0f MB", float64(bytes)/1_000_000.0)
	default:
		return fmt.Sprintf("%.0f KB", float64(bytes)/1_000.0)
	}
}

func localModelFileSize(path string) uint64 {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0
	}
	return uint64(info.Size())
}

func localModelIsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// findLocalEngineIn 对齐 Rust find_engine_in：环境变量覆盖 → runtime 子目录
// 逐个 llama-server.exe → runtime/llama.cpp → runtime → 可执行文件同目录
// （含其 runtime）→ 当前目录 → PATH。
func findLocalEngineIn(root string) (string, bool) {
	if value := os.Getenv("YANBAN_LLAMA_SERVER"); value != "" && localModelIsFile(value) {
		return value, true
	}
	runtimeDir := filepath.Join(root, "runtime")
	var candidates []string
	if entries, err := os.ReadDir(runtimeDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				candidates = append(candidates, filepath.Join(runtimeDir, entry.Name(), "llama-server.exe"))
			}
		}
	}
	candidates = append(candidates,
		filepath.Join(runtimeDir, "llama.cpp", "llama-server.exe"),
		filepath.Join(runtimeDir, "llama-server.exe"),
	)
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "llama-server.exe"),
			filepath.Join(dir, "runtime", "llama-server.exe"),
		)
	}
	candidates = append(candidates, "llama-server.exe")
	if found, err := exec.LookPath("llama-server.exe"); err == nil {
		candidates = append(candidates, found)
	}
	for _, candidate := range candidates {
		if localModelIsFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func findLocalNamedFile(root, name string) (string, bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Name() == name {
			return filepath.Join(root, entry.Name()), true
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if found, ok := findLocalNamedFile(filepath.Join(root, entry.Name()), name); ok {
				return found, true
			}
		}
	}
	return "", false
}

// extractLocalEngineZip 对齐 Rust extract_zip：只写 enclosed_name（拒绝
// 路径穿越条目），目录与文件逐个落盘。Go archive/zip 无 enclosed_name，
// 这里用 filepath.Rel 复刻同一守卫（另拒符号链接条目，Rust zip crate
// 写普通文件时同样不建链接）。
func extractLocalEngineZip(zipPath, destination string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return errors.New("推理引擎安装包格式无效")
	}
	defer reader.Close()
	destAbs, err := filepath.Abs(destination)
	if err != nil {
		return errors.New("创建推理引擎目录失败")
	}
	for _, entry := range reader.File {
		relative := filepath.Clean(filepath.FromSlash(entry.Name))
		if relative == "." || filepath.IsAbs(relative) ||
			relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		outPath := filepath.Join(destAbs, relative)
		if rel, err := filepath.Rel(destAbs, outPath); err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(outPath, 0o755); err != nil {
				return errors.New("创建推理引擎目录失败")
			}
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return errors.New("创建推理引擎目录失败")
		}
		src, err := entry.Open()
		if err != nil {
			return errors.New("读取推理引擎安装包失败")
		}
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			src.Close()
			return errors.New("写入推理引擎文件失败")
		}
		_, copyErr := io.Copy(out, src)
		closeErr := out.Close()
		src.Close()
		if copyErr != nil || closeErr != nil {
			return errors.New("解压推理引擎文件失败")
		}
	}
	return nil
}

type localEngineRuntime struct {
	cmd       *exec.Cmd
	done      chan struct{}
	port      int
	modelPath string
	lastUsed  time.Time
	startedAt time.Time
}

// exited 报告子进程是否已退出（对齐 Rust Child::try_wait）。
func (r *localEngineRuntime) exited() bool {
	if r.cmd == nil || r.done == nil {
		return true
	}
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *localEngineRuntime) stopLocked() {
	if r.cmd != nil && r.cmd.Process != nil {
		_ = r.cmd.Process.Kill()
		if r.done != nil {
			<-r.done
		}
	}
	r.cmd = nil
	r.done = nil
}

type localModelManager struct {
	root       string
	manifest   localModelManifest
	engineSpec localEngineSpec

	mu          sync.Mutex
	tier        string
	phase       localModelPhase
	modelJob    *localDownloadJob
	enginePhase localEnginePhase
	engineJob   *localDownloadJob
	verified    map[string]string

	engineMu sync.Mutex
	engine   localEngineRuntime

	progress func(localModelProgress)

	// 测试注入：下载客户端与磁盘可用空间（生产为 nil，走真实实现）。
	downloadClient func(timeout time.Duration) *http.Client
	freeSpace      func(dir string) (int64, error)
}

func newLocalModelManager(root, tier string, progress func(localModelProgress)) *localModelManager {
	return &localModelManager{
		root:       root,
		manifest:   loadLocalModelManifest(),
		engineSpec: loadLocalEngineManifest(),
		tier:       tier,
		verified:   map[string]string{},
		progress:   progress,
	}
}

func (m *localModelManager) client(timeout time.Duration) *http.Client {
	if m.downloadClient != nil {
		return m.downloadClient(timeout)
	}
	return buildLocalDownloadClient(timeout)
}

func (m *localModelManager) availableSpace(dir string) (int64, error) {
	if m.freeSpace != nil {
		return m.freeSpace(dir)
	}
	return updatePlatformFreeSpace(dir)
}

func (m *localModelManager) currentTier() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tier == "" {
		return "2b"
	}
	return m.tier
}

func (m *localModelManager) spec(tier string) (localModelTierSpec, error) {
	for _, spec := range m.manifest.Tiers {
		if spec.ID == tier {
			return spec, nil
		}
	}
	return localModelTierSpec{}, errors.New("本地预测模型档位无效")
}

func (m *localModelManager) tiers() []localModelTierSpec { return m.manifest.Tiers }

func (m *localModelManager) modelsDir() string { return filepath.Join(m.root, "models") }

func (m *localModelManager) modelPath(tier string) (string, error) {
	spec, err := m.spec(tier)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.modelsDir(), spec.FileName), nil
}

func (m *localModelManager) partPath(tier string) (string, error) {
	spec, err := m.spec(tier)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.modelsDir(), spec.FileName+".part"), nil
}

func (m *localModelManager) verifiedPath(tier string) (string, error) {
	if _, err := m.spec(tier); err != nil {
		return "", err
	}
	return filepath.Join(m.modelsDir(), ".verified-"+tier+".json"), nil
}

func (m *localModelManager) engineDir() string {
	return filepath.Join(m.root, "runtime", "llama-"+m.engineSpec.Version)
}

func (m *localModelManager) engineExePath() string {
	return filepath.Join(m.engineDir(), "llama-server.exe")
}

func (m *localModelManager) engineZipPath() string {
	return filepath.Join(m.root, "runtime", m.engineSpec.FileName)
}

func (m *localModelManager) enginePartPath() string {
	return filepath.Join(m.root, "runtime", m.engineSpec.FileName+".part")
}

func (m *localModelManager) engineMarkerPath() string {
	return filepath.Join(m.root, "runtime", ".verified-engine.json")
}

func (m *localModelManager) engineInstalled() bool {
	if !localModelIsFile(m.engineExePath()) {
		return false
	}
	data, err := os.ReadFile(m.engineMarkerPath())
	if err != nil {
		return true
	}
	var value struct {
		SHA256  string `json:"sha256"`
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &value) != nil {
		return true
	}
	return strings.EqualFold(value.SHA256, m.engineSpec.SHA256) && value.Version == m.engineSpec.Version
}

func (m *localModelManager) writeEngineMarker() error {
	value := map[string]any{
		"sha256":  strings.ToLower(m.engineSpec.SHA256),
		"version": m.engineSpec.Version,
		"file":    m.engineSpec.FileName,
		"size":    m.engineSpec.Size,
	}
	data, err := json.Marshal(value)
	if err != nil {
		return errors.New("写入推理引擎校验缓存失败")
	}
	if err := os.MkdirAll(filepath.Join(m.root, "runtime"), 0o755); err != nil {
		return errors.New("无法创建推理引擎目录")
	}
	if err := os.WriteFile(m.engineMarkerPath(), data, 0o644); err != nil {
		return errors.New("写入推理引擎校验缓存失败")
	}
	return nil
}

func (m *localModelManager) enginePath() (string, bool) { return findLocalEngineIn(m.root) }

func (m *localModelManager) writeVerified(tier string, spec localModelTierSpec) error {
	path, err := m.verifiedPath(tier)
	if err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{
		"sha256": strings.ToLower(spec.SHA256),
		"len":    spec.Size,
	})
	if err != nil {
		return errors.New("写入模型校验缓存失败")
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return errors.New("写入模型校验缓存失败")
	}
	m.mu.Lock()
	m.verified[tier] = strings.ToLower(spec.SHA256)
	m.mu.Unlock()
	return nil
}

func (m *localModelManager) cacheMatches(tier string, spec localModelTierSpec, path string) bool {
	verifiedPath, err := m.verifiedPath(tier)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(verifiedPath)
	if err != nil {
		return false
	}
	var value struct {
		SHA256 string `json:"sha256"`
		Len    uint64 `json:"len"`
	}
	if json.Unmarshal(data, &value) != nil {
		return false
	}
	actualLen := localModelFileSize(path)
	return strings.ToLower(value.SHA256) == strings.ToLower(spec.SHA256) &&
		value.Len == actualLen && actualLen == spec.Size
}

func (m *localModelManager) ensureVerified(tier string, spec localModelTierSpec, path string) (bool, error) {
	if !localModelIsFile(path) {
		return false, nil
	}
	if m.cacheMatches(tier, spec, path) {
		m.mu.Lock()
		m.verified[tier] = strings.ToLower(spec.SHA256)
		m.mu.Unlock()
		return true, nil
	}
	if !localModelValidSHA(spec.SHA256) {
		return false, nil
	}
	digest, err := localModelSHA256File(path)
	if err != nil {
		return false, err
	}
	if strings.EqualFold(digest, spec.SHA256) {
		if err := m.writeVerified(tier, spec); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func localModelSizeLabel(spec localModelTierSpec) string {
	if spec.SizeLabel != "" {
		return spec.SizeLabel
	}
	return fmt.Sprintf("%.0f MB", float64(spec.Size)/1_000_000.0)
}

func (m *localModelManager) status() (localModelStatus, error) {
	tier := m.currentTier()
	spec, err := m.spec(tier)
	if err != nil {
		return localModelStatus{}, err
	}
	path, _ := m.modelPath(tier)
	part, _ := m.partPath(tier)
	downloaded := localModelIsFile(path)
	partial := localModelIsFile(part)
	verified := false
	if downloaded {
		verified, _ = m.ensureVerified(tier, spec, path)
	}
	m.mu.Lock()
	phase := m.phase
	enginePhase := m.enginePhase
	m.mu.Unlock()

	state := "not_downloaded"
	if downloaded && verified {
		state = "downloaded"
	}
	received := localModelFileSize(path)
	total := spec.Size
	errText := ""
	percentValue := localModelPercent(received, total)
	switch {
	case phase.kind == localPhaseDownloading && phase.tier == tier:
		state = "downloading"
		received, total = phase.received, phase.total
		percentValue = localModelPercent(received, total)
	case phase.kind == localPhaseVerifying && phase.tier == tier:
		state = "verifying"
		received, total, percentValue = spec.Size, spec.Size, 100
	case phase.kind == localPhaseFailed && phase.tier == tier:
		state = "failed"
		errText = phase.reason
	}
	if state == "not_downloaded" && partial {
		state = "partial"
		received = localModelFileSize(part)
		total = spec.Size
		percentValue = localModelPercent(received, total)
	} else if state == "downloading" && partial {
		if partLen := localModelFileSize(part); partLen > received {
			received, total = partLen, spec.Size
			percentValue = localModelPercent(received, total)
		}
	}

	engine, engineFound := findLocalEngineIn(m.root)
	engineState := "not_installed"
	if engineFound {
		engineState = "installed"
	}
	var engineReceived uint64
	if m.engineInstalled() {
		engineReceived = m.engineSpec.Size
	}
	engineTotal := m.engineSpec.Size
	enginePercent := localModelPercent(engineReceived, engineTotal)
	engineError := ""
	switch enginePhase.kind {
	case localEngineDownloading:
		engineState = "downloading"
		engineReceived, engineTotal = enginePhase.received, enginePhase.total
		enginePercent = localModelPercent(engineReceived, engineTotal)
	case localEngineVerifying:
		engineState, enginePercent = "verifying", 100
	case localEngineExtracting:
		engineState, enginePercent = "extracting", 100
	case localEngineFailed:
		if !engineFound {
			engineState = "failed"
		}
		engineError = enginePhase.reason
	}
	if !engineFound && engineState == "not_installed" && localModelIsFile(m.enginePartPath()) {
		engineState = "partial"
		engineReceived = localModelFileSize(m.enginePartPath())
		engineTotal = m.engineSpec.Size
		enginePercent = localModelPercent(engineReceived, engineTotal)
	} else if engineState == "downloading" {
		if partLen := localModelFileSize(m.enginePartPath()); partLen > engineReceived {
			engineReceived, engineTotal = partLen, m.engineSpec.Size
			enginePercent = localModelPercent(engineReceived, engineTotal)
		}
	}
	var engineDetail string
	if engineFound {
		engineDetail = fmt.Sprintf("llama.cpp %s · %s", m.engineSpec.Version, engine)
	} else {
		switch engineState {
		case "downloading":
			engineDetail = fmt.Sprintf("正在下载 llama.cpp %s（%s）… %d%%", m.engineSpec.Version, m.engineSpec.SizeLabel, enginePercent)
		case "verifying":
			engineDetail = fmt.Sprintf("正在校验 llama.cpp %s 安装包…", m.engineSpec.Version)
		case "extracting":
			engineDetail = fmt.Sprintf("正在解压 llama.cpp %s…", m.engineSpec.Version)
		case "partial":
			engineDetail = fmt.Sprintf("已有 %d%% 的 llama.cpp 下载，点击继续断点续传", enginePercent)
		case "failed":
			engineDetail = "llama.cpp 推理引擎下载失败：" + engineError
		default:
			engineDetail = fmt.Sprintf("未安装 llama.cpp 推理引擎（%s），下载模型时自动安装", m.engineSpec.SizeLabel)
		}
	}
	tiers := make([]localModelTierView, 0, len(m.manifest.Tiers))
	for _, item := range m.manifest.Tiers {
		itemPath := filepath.Join(m.modelsDir(), item.FileName)
		itemVerified := false
		if localModelIsFile(itemPath) {
			itemVerified, _ = m.ensureVerified(item.ID, item, itemPath)
		}
		tiers = append(tiers, localModelTierView{
			ID: item.ID, Label: item.Label, SizeBytes: item.Size,
			SizeLabel: localModelSizeLabel(item), Downloaded: itemVerified,
		})
	}
	return localModelStatus{
		Tier: tier, TierLabel: spec.Label, State: state,
		Downloaded: downloaded && verified,
		Ready:      downloaded && verified && engineFound,
		Verified:   verified, Percent: percentValue,
		DownloadedBytes: received, TotalBytes: total,
		SizeLabel: localModelSizeLabel(spec), Path: path,
		SHA256: spec.SHA256, Error: errText,
		EngineAvailable: engineFound, EngineDetail: engineDetail,
		EngineState: engineState, EngineVersion: m.engineSpec.Version,
		EngineFileName: m.engineSpec.FileName, EngineSizeBytes: m.engineSpec.Size,
		EngineSizeLabel: m.engineSpec.SizeLabel, EnginePercent: enginePercent,
		EngineDownloadedBytes: engineReceived, EngineTotalBytes: engineTotal,
		EngineError: engineError, EnginePath: engine,
		Tiers: tiers,
	}, nil
}

func (m *localModelManager) setTier(tier string) (localModelStatus, error) {
	if _, err := m.spec(tier); err != nil {
		return localModelStatus{}, err
	}
	m.mu.Lock()
	if m.phase.kind == localPhaseDownloading || m.phase.kind == localPhaseVerifying {
		m.mu.Unlock()
		return localModelStatus{}, errors.New("模型正在下载或校验，请先取消或等待完成后再切换档位")
	}
	m.tier = tier
	m.mu.Unlock()
	return m.status()
}

func (m *localModelManager) emit(target, tier, state string, received, total uint64, errText string) {
	if m.progress != nil {
		m.progress(localModelProgress{
			Target: target, Tier: tier, State: state,
			ReceivedBytes: received, TotalBytes: total,
			Percent: localModelPercent(received, total), Error: errText,
		})
	}
}

func waitLocalJobExit(job *localDownloadJob, timeout time.Duration) bool {
	if job == nil {
		return true
	}
	select {
	case <-job.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// reapModelJob 对齐 Rust reap_model_job：已有任务未结束且未取消 → 报错；
// 已请求取消 → 等其退出（10s）后回收，保证单写者。
func (m *localModelManager) reapModelJob() error {
	m.mu.Lock()
	job := m.modelJob
	m.mu.Unlock()
	if job != nil && !job.finished() {
		if !job.cancel.Load() {
			return errors.New("本地预测模型正在下载")
		}
		if !waitLocalJobExit(job, 10*time.Second) {
			return errors.New("正在取消上一次下载，请稍后重试")
		}
	}
	m.mu.Lock()
	if m.modelJob == job {
		m.modelJob = nil
	}
	m.mu.Unlock()
	return nil
}

func (m *localModelManager) reapEngineJob() error {
	m.mu.Lock()
	job := m.engineJob
	m.mu.Unlock()
	if job != nil && !job.finished() {
		if !job.cancel.Load() {
			return errors.New("推理引擎正在下载")
		}
		if !waitLocalJobExit(job, 10*time.Second) {
			return errors.New("正在取消上一次推理引擎下载，请稍后重试")
		}
	}
	m.mu.Lock()
	if m.engineJob == job {
		m.engineJob = nil
	}
	m.mu.Unlock()
	return nil
}

func (m *localModelManager) startDownload(tier string) (localModelStatus, error) {
	spec, err := m.spec(tier)
	if err != nil {
		return localModelStatus{}, err
	}
	if !localModelValidSHA(spec.SHA256) {
		return localModelStatus{}, errors.New("本地模型清单缺少有效 SHA256，已拒绝下载（安全要求）")
	}
	existing, _ := m.modelPath(tier)
	if localModelIsFile(existing) {
		verified, err := m.ensureVerified(tier, spec, existing)
		if err != nil {
			return localModelStatus{}, err
		}
		if verified {
			return m.status()
		}
	}
	if err := m.reapModelJob(); err != nil {
		return localModelStatus{}, err
	}
	part, _ := m.partPath(tier)
	resumeBytes := localModelFileSize(part)
	if resumeBytes > spec.Size {
		resumeBytes = spec.Size
	}
	m.mu.Lock()
	if m.phase.kind == localPhaseDownloading || m.phase.kind == localPhaseVerifying {
		m.mu.Unlock()
		return localModelStatus{}, errors.New("本地预测模型正在下载或校验")
	}
	m.phase = localModelPhase{kind: localPhaseDownloading, tier: tier, received: resumeBytes, total: spec.Size}
	job := &localDownloadJob{done: make(chan struct{})}
	m.modelJob = job
	m.mu.Unlock()
	go func() {
		defer close(job.done)
		err := m.downloadWorker(tier, spec, job)
		if err == nil {
			m.mu.Lock()
			m.phase = localModelPhase{kind: localPhaseIdle}
			m.mu.Unlock()
			m.emit("model", tier, "downloaded", spec.Size, spec.Size, "")
			_ = m.warmEngine()
			return
		}
		cancelled := job.cancel.Load() || err.Error() == "已取消下载"
		m.mu.Lock()
		if cancelled {
			m.phase = localModelPhase{kind: localPhaseIdle}
		} else {
			m.phase = localModelPhase{kind: localPhaseFailed, tier: tier, reason: err.Error()}
		}
		m.mu.Unlock()
		partLen := localModelFileSize(part)
		if partLen > spec.Size {
			partLen = spec.Size
		}
		if cancelled {
			m.emit("model", tier, "cancelled", partLen, spec.Size, "")
		} else {
			m.emit("model", tier, "failed", partLen, spec.Size, err.Error())
		}
	}()
	return m.status()
}

// downloadSpec 是模型/引擎共用的传输规格（Rust 里两份几乎逐字相同的
// download_once/download_engine_once 在 Go 合并为一份，文案按 kind 区分）。
type localDownloadSpec struct {
	kind      string // "model" | "engine"
	id        string // tier id 或 "engine"
	size      uint64
	sha256    string
	url       string
	mirrorURL string
}

func (m *localModelManager) downloadWorker(tier string, spec localModelTierSpec, job *localDownloadJob) error {
	dir := m.modelsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("无法创建模型目录")
	}
	if available, err := m.availableSpace(m.root); err == nil {
		needed := spec.Size + 64*1024*1024
		if available < 0 || uint64(available) < needed {
			return fmt.Errorf("磁盘空间不足：需要 %s，可用 %s",
				localModelHumanSize(needed), localModelHumanSize(uint64(max(available, 0))))
		}
	}
	part, _ := m.partPath(tier)
	finalPath, _ := m.modelPath(tier)
	ds := localDownloadSpec{kind: "model", id: tier, size: spec.Size, sha256: spec.SHA256, url: spec.URL, mirrorURL: spec.MirrorURL}
	return m.downloadWithRetries(ds, part, job, func() error {
		if err := os.Rename(part, finalPath); err != nil {
			return errors.New("提交模型文件失败")
		}
		return m.writeVerified(tier, spec)
	})
}

// downloadWithRetries：最多 3 轮 ×（主源+镜像），每轮传输后校验大小与
// SHA-256，哈希不符删残包自动重试下一源；commit 在校验通过后提交。
// 引擎的解压安装也走 commit（其失败文案与 Rust 一致，见 engine worker）。
func (m *localModelManager) downloadWithRetries(ds localDownloadSpec, part string, job *localDownloadJob, commit func() error) error {
	client := m.client(60 * time.Minute)
	if ds.kind == "engine" {
		client = m.client(30 * time.Minute)
	}
	urls := []string{ds.url}
	if ds.mirrorURL != "" && ds.mirrorURL != ds.url {
		urls = append(urls, ds.mirrorURL)
	}
	lastError := errors.New("下载未开始")
	for attempt := 0; attempt < localModelMaxAttempts; attempt++ {
		if job.cancel.Load() {
			return errors.New("已取消下载")
		}
		for _, url := range urls {
			if job.cancel.Load() {
				return errors.New("已取消下载")
			}
			if err := m.downloadOnce(client, url, ds, part, job); err != nil {
				lastError = err
				if job.cancel.Load() {
					return errors.New("已取消下载")
				}
				if localModelFileSize(part) > ds.size {
					_ = os.Remove(part)
				}
				continue
			}
			if length := localModelFileSize(part); length != ds.size {
				_ = os.Remove(part)
				if ds.kind == "engine" {
					lastError = fmt.Errorf("推理引擎下载大小不符：期望 %d 实际 %d", ds.size, length)
				} else {
					lastError = fmt.Errorf("下载大小不符：期望 %d 实际 %d", ds.size, length)
				}
				continue
			}
			m.setVerifyingPhase(ds)
			m.emit(ds.kind, ds.id, "verifying", ds.size, ds.size, "")
			if job.cancel.Load() {
				return errors.New("已取消下载")
			}
			digest, err := localModelSHA256File(part)
			if err != nil {
				lastError = err
				continue
			}
			if !strings.EqualFold(digest, ds.sha256) {
				_ = os.Remove(part)
				if ds.kind == "engine" {
					lastError = errors.New("推理引擎 SHA256 校验失败，已删除残包并自动重试")
				} else {
					lastError = errors.New("SHA256 校验失败，已删除残包并自动重试")
				}
				continue
			}
			if job.cancel.Load() {
				return errors.New("已取消下载")
			}
			if err := commit(); err != nil {
				return err
			}
			return nil
		}
		if attempt+1 < localModelMaxAttempts {
			time.Sleep(time.Duration(400*(attempt+1)) * time.Millisecond)
		}
	}
	return lastError
}

func (m *localModelManager) setVerifyingPhase(ds localDownloadSpec) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ds.kind == "engine" {
		m.enginePhase = localEnginePhase{kind: localEngineVerifying}
	} else {
		m.phase = localModelPhase{kind: localPhaseVerifying, tier: ds.id}
	}
}

func (m *localModelManager) setDownloadingPhase(ds localDownloadSpec, written uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ds.kind == "engine" {
		m.enginePhase = localEnginePhase{kind: localEngineDownloading, received: written, total: ds.size}
	} else {
		m.phase = localModelPhase{kind: localPhaseDownloading, tier: ds.id, received: written, total: ds.size}
	}
}

// downloadOnce 单源单次传输：Range 续传严格校验 Content-Range/总大小/
// Content-Length，拒绝网页型 Content-Type，超声明大小立即删残包。
func (m *localModelManager) downloadOnce(client *http.Client, url string, ds localDownloadSpec, part string, job *localDownloadJob) error {
	prefix := ""
	if ds.kind == "engine" {
		prefix = "推理引擎"
	}
	existing := localModelFileSize(part)
	if existing > ds.size {
		_ = os.Remove(part)
		existing = 0
	}
	if existing == ds.size {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 取消信号传播到在途请求（Rust 靠读循环检查；Go 另加 context 取消，
	// 否则慢速源上取消要等下一块数据）。
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case <-ticker.C:
				if job.cancel.Load() {
					cancel()
					return
				}
			}
		}
	}()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("%s下载失败：%v", prefix, err)
	}
	request.Header.Set("User-Agent", "yanban/"+currentVersion())
	if existing > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}
	response, err := client.Do(request)
	if err != nil {
		if job.cancel.Load() {
			return errors.New("已取消下载")
		}
		return fmt.Errorf("%s下载失败：%v", prefix, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = os.Remove(part)
		return fmt.Errorf("服务器拒绝%s断点续传，已清除残包并将从头重试", prefix)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("%s下载失败：HTTP %d", prefix, response.StatusCode)
	}
	if contentType := strings.ToLower(response.Header.Get("Content-Type")); contentType != "" {
		if strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "html") || strings.Contains(contentType, "json") {
			if ds.kind == "engine" {
				return errors.New("推理引擎下载源返回了网页/错误内容，已拒绝写入")
			}
			return errors.New("模型下载源返回了网页/错误内容，已拒绝写入")
		}
	}
	appendMode := false
	switch response.StatusCode {
	case http.StatusPartialContent:
		contentRange := response.Header.Get("Content-Range")
		if contentRange == "" {
			return fmt.Errorf("%s断点续传响应缺少 Content-Range，已中止本次下载", prefix)
		}
		start, end, total, ok := parseLocalContentRange(contentRange)
		if !ok {
			return fmt.Errorf("%s断点续传响应 Content-Range 无效：%s", prefix, contentRange)
		}
		if start != existing {
			return fmt.Errorf("%s断点续传偏移不符：期望从 %d 开始，服务器返回 %d", prefix, existing, start)
		}
		if total != ds.size {
			if ds.kind == "engine" {
				return fmt.Errorf("推理引擎源文件大小已变化：期望 %d 实际 %d", ds.size, total)
			}
			return fmt.Errorf("下载源文件大小已变化：期望 %d 实际 %d", ds.size, total)
		}
		if end < start || end >= ds.size {
			return fmt.Errorf("%s断点续传范围异常：%d-%d/%d", prefix, start, end, total)
		}
		appendMode = existing > 0
	case http.StatusOK:
		appendMode = false
	default:
		return fmt.Errorf("%s下载失败：HTTP %d", prefix, response.StatusCode)
	}
	if response.ContentLength >= 0 {
		var expected uint64
		if appendMode {
			expected = ds.size - existing
		} else {
			expected = ds.size
		}
		if uint64(response.ContentLength) != expected {
			if ds.kind == "engine" {
				return fmt.Errorf("推理引擎下载内容大小不符：期望 %d 实际 %d", expected, response.ContentLength)
			}
			return fmt.Errorf("下载内容大小不符：期望 %d 实际 %d", expected, response.ContentLength)
		}
	}
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		if ds.kind == "engine" {
			return errors.New("无法写入推理引擎临时文件")
		}
		return errors.New("无法写入模型临时文件")
	}
	var written uint64
	if appendMode {
		written = existing
	}
	buffer := make([]byte, localModelDownloadChunk)
	lastEmit := time.Now()
	for {
		if job.cancel.Load() {
			file.Close()
			return errors.New("已取消下载")
		}
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			next := written + uint64(read)
			if next > ds.size {
				file.Close()
				_ = os.Remove(part)
				if ds.kind == "engine" {
					return fmt.Errorf("推理引擎下载内容超过声明大小（上限 %d 字节），已删除残包", ds.size)
				}
				return fmt.Errorf("下载内容超过声明大小（上限 %d 字节），已删除残包", ds.size)
			}
			if _, err := file.Write(buffer[:read]); err != nil {
				file.Close()
				if ds.kind == "engine" {
					return errors.New("写入推理引擎文件失败")
				}
				return errors.New("写入模型文件失败")
			}
			written = next
			if time.Since(lastEmit) >= localModelProgressInterval {
				m.setDownloadingPhase(ds, written)
				m.emit(ds.kind, ds.id, "downloading", written, ds.size, "")
				lastEmit = time.Now()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			file.Close()
			if job.cancel.Load() {
				return errors.New("已取消下载")
			}
			if ds.kind == "engine" {
				return fmt.Errorf("读取推理引擎下载数据中断：%v", readErr)
			}
			return fmt.Errorf("读取下载数据中断：%v", readErr)
		}
	}
	if err := file.Close(); err != nil {
		if ds.kind == "engine" {
			return errors.New("写入推理引擎文件失败")
		}
		return errors.New("写入模型文件失败")
	}
	if written != ds.size {
		if ds.kind == "engine" {
			return fmt.Errorf("推理引擎下载未完成：%d/%d 字节", written, ds.size)
		}
		return fmt.Errorf("下载未完成：%d/%d 字节", written, ds.size)
	}
	return nil
}

func (m *localModelManager) startEngineDownload() (localModelStatus, error) {
	if _, found := findLocalEngineIn(m.root); found {
		return m.status()
	}
	spec := m.engineSpec
	if !localModelValidSHA(spec.SHA256) {
		return localModelStatus{}, errors.New("推理引擎清单缺少有效 SHA256，已拒绝下载（安全要求）")
	}
	if err := m.reapEngineJob(); err != nil {
		return localModelStatus{}, err
	}
	resumeBytes := localModelFileSize(m.enginePartPath())
	if resumeBytes > spec.Size {
		resumeBytes = spec.Size
	}
	m.mu.Lock()
	if m.enginePhase.kind == localEngineDownloading || m.enginePhase.kind == localEngineVerifying || m.enginePhase.kind == localEngineExtracting {
		m.mu.Unlock()
		return m.status()
	}
	m.enginePhase = localEnginePhase{kind: localEngineDownloading, received: resumeBytes, total: spec.Size}
	job := &localDownloadJob{done: make(chan struct{})}
	m.engineJob = job
	m.mu.Unlock()
	go func() {
		defer close(job.done)
		err := m.engineDownloadWorker(spec, job)
		if err == nil {
			m.mu.Lock()
			m.enginePhase = localEnginePhase{kind: localEngineIdle}
			m.mu.Unlock()
			m.emit("engine", "engine", "downloaded", spec.Size, spec.Size, "")
			_ = m.warmEngine()
			return
		}
		cancelled := job.cancel.Load() || err.Error() == "已取消下载"
		m.mu.Lock()
		if cancelled {
			m.enginePhase = localEnginePhase{kind: localEngineIdle}
		} else {
			m.enginePhase = localEnginePhase{kind: localEngineFailed, reason: err.Error()}
		}
		m.mu.Unlock()
		partLen := localModelFileSize(m.enginePartPath())
		if partLen > spec.Size {
			partLen = spec.Size
		}
		if cancelled {
			m.emit("engine", "engine", "cancelled", partLen, spec.Size, "")
		} else {
			m.emit("engine", "engine", "failed", partLen, spec.Size, err.Error())
		}
	}()
	return m.status()
}

func (m *localModelManager) engineDownloadWorker(spec localEngineSpec, job *localDownloadJob) error {
	runtimeDir := filepath.Join(m.root, "runtime")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		return errors.New("无法创建推理引擎目录")
	}
	if available, err := m.availableSpace(m.root); err == nil {
		needed := spec.Size*3 + 64*1024*1024
		if available < 0 || uint64(available) < needed {
			return fmt.Errorf("磁盘空间不足：需要 %s，可用 %s",
				localModelHumanSize(needed), localModelHumanSize(uint64(max(available, 0))))
		}
	}
	part := m.enginePartPath()
	zipPath := m.engineZipPath()
	ds := localDownloadSpec{kind: "engine", id: "engine", size: spec.Size, sha256: spec.SHA256, url: spec.URL, mirrorURL: spec.MirrorURL}
	return m.downloadWithRetries(ds, part, job, func() error {
		if localModelIsFile(zipPath) {
			_ = os.Remove(zipPath)
		}
		if err := os.Rename(part, zipPath); err != nil {
			return errors.New("提交推理引擎安装包失败")
		}
		m.mu.Lock()
		m.enginePhase = localEnginePhase{kind: localEngineExtracting}
		m.mu.Unlock()
		m.emit("engine", "engine", "extracting", spec.Size, spec.Size, "")
		tempDir := filepath.Join(runtimeDir, ".llama-"+spec.Version+"-extracting")
		if _, err := os.Stat(tempDir); err == nil {
			if err := os.RemoveAll(tempDir); err != nil {
				return errors.New("清理推理引擎临时目录失败")
			}
		}
		if err := os.MkdirAll(tempDir, 0o755); err != nil {
			return errors.New("创建推理引擎临时目录失败")
		}
		if err := extractLocalEngineZip(zipPath, tempDir); err != nil {
			return err
		}
		if _, found := findLocalNamedFile(tempDir, "llama-server.exe"); !found {
			_ = os.RemoveAll(tempDir)
			_ = os.Remove(zipPath)
			return errors.New("推理引擎安装包结构异常（缺少 llama-server.exe）")
		}
		finalDir := m.engineDir()
		if _, err := os.Stat(finalDir); err == nil {
			if err := os.RemoveAll(finalDir); err != nil {
				return errors.New("清理旧推理引擎目录失败")
			}
		}
		if err := os.Rename(tempDir, finalDir); err != nil {
			return errors.New("安装推理引擎失败")
		}
		if err := m.writeEngineMarker(); err != nil {
			return err
		}
		_ = os.Remove(zipPath)
		return nil
	})
}

func (m *localModelManager) requestModelCancel() {
	m.mu.Lock()
	job := m.modelJob
	m.mu.Unlock()
	if job != nil {
		job.cancel.Store(true)
	}
}

func (m *localModelManager) requestEngineCancel() {
	m.mu.Lock()
	job := m.engineJob
	m.mu.Unlock()
	if job != nil {
		job.cancel.Store(true)
	}
}

func (m *localModelManager) cancel() (localModelStatus, error) {
	m.requestModelCancel()
	m.mu.Lock()
	modelJob := m.modelJob
	m.mu.Unlock()
	waitLocalJobExit(modelJob, 5*time.Second)
	m.requestEngineCancel()
	m.mu.Lock()
	engineJob := m.engineJob
	m.mu.Unlock()
	waitLocalJobExit(engineJob, 5*time.Second)
	return m.status()
}

func (m *localModelManager) cancelEngine() (localModelStatus, error) {
	m.requestEngineCancel()
	m.mu.Lock()
	engineJob := m.engineJob
	m.mu.Unlock()
	waitLocalJobExit(engineJob, 5*time.Second)
	return m.status()
}

func (m *localModelManager) delete(tier string) (localModelStatus, error) {
	if _, err := m.spec(tier); err != nil {
		return localModelStatus{}, err
	}
	m.requestModelCancel()
	m.mu.Lock()
	job := m.modelJob
	m.mu.Unlock()
	if !waitLocalJobExit(job, 30*time.Second) {
		return localModelStatus{}, errors.New("正在取消上一次下载，请稍后重试")
	}
	m.mu.Lock()
	if m.modelJob == job {
		m.modelJob = nil
	}
	m.mu.Unlock()
	modelPath, _ := m.modelPath(tier)
	// 引擎正持有该模型文件时先停引擎（Windows 下文件被占用删不掉）。
	m.engineMu.Lock()
	if m.engine.modelPath == modelPath {
		m.engine.stopLocked()
	}
	m.engineMu.Unlock()
	part, _ := m.partPath(tier)
	verified, _ := m.verifiedPath(tier)
	for _, path := range []string{modelPath, part, verified} {
		if _, err := os.Stat(path); err == nil {
			if err := os.Remove(path); err != nil {
				return localModelStatus{}, errors.New("删除模型文件失败")
			}
		}
	}
	m.mu.Lock()
	delete(m.verified, tier)
	m.phase = localModelPhase{kind: localPhaseIdle}
	m.mu.Unlock()
	return m.status()
}

func (m *localModelManager) deleteEngine() (localModelStatus, error) {
	m.requestEngineCancel()
	m.mu.Lock()
	job := m.engineJob
	m.mu.Unlock()
	if !waitLocalJobExit(job, 30*time.Second) {
		return localModelStatus{}, errors.New("正在取消上一次推理引擎下载，请稍后重试")
	}
	m.mu.Lock()
	if m.engineJob == job {
		m.engineJob = nil
	}
	m.mu.Unlock()
	m.engineMu.Lock()
	m.engine.stopLocked()
	m.engine.modelPath = ""
	m.engineMu.Unlock()
	for _, path := range []string{m.engineDir(), m.engineZipPath(), m.enginePartPath()} {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if err := os.RemoveAll(path); err != nil {
				return localModelStatus{}, errors.New("删除推理引擎目录失败")
			}
		} else if err := os.Remove(path); err != nil {
			return localModelStatus{}, errors.New("删除推理引擎文件失败")
		}
	}
	_ = os.Remove(m.engineMarkerPath())
	m.mu.Lock()
	m.enginePhase = localEnginePhase{kind: localEngineIdle}
	m.mu.Unlock()
	return m.status()
}

// spawnIdleMonitor：每 10 秒检查，引擎空闲满 5 分钟卸载（对齐 Rust）。
// 返回停止函数（Rust 线程随进程存活；Go 装配处可选择不调用）。
func (m *localModelManager) spawnIdleMonitor() func() {
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			m.engineMu.Lock()
			if m.engine.cmd != nil {
				if m.engine.exited() {
					m.engine.cmd = nil
					m.engine.done = nil
				} else if time.Since(m.engine.lastUsed) >= localModelEngineIdleSecs*time.Second {
					m.engine.stopLocked()
				}
			}
			m.engineMu.Unlock()
		}
	}()
	return func() { close(stop) }
}

func (m *localModelManager) warmEngine() error {
	tier := m.currentTier()
	spec, err := m.spec(tier)
	if err != nil {
		return err
	}
	path, _ := m.modelPath(tier)
	if !localModelIsFile(path) {
		return errors.New("本地预测模型未下载")
	}
	verified, err := m.ensureVerified(tier, spec, path)
	if err != nil {
		return err
	}
	if !verified {
		return errors.New("本地预测模型未通过校验，已拒绝启用")
	}
	_, err = m.ensureEngine(path)
	return err
}

// ensureEngine 启动（或复用）llama-server：随机本机端口、健康检查最长
// 约 12 秒（120×100ms）、预热一次 4 token 补全。Windows 经 hiddenCommand
// 加 CREATE_NO_WINDOW，不弹黑框（对齐 Rust creation_flags 0x08000000）。
func (m *localModelManager) ensureEngine(modelPath string) (int, error) {
	enginePath, found := findLocalEngineIn(m.root)
	if !found {
		return 0, errors.New("本地推理引擎 llama.cpp（llama-server.exe）未安装，无法生成推荐")
	}
	m.engineMu.Lock()
	defer m.engineMu.Unlock()
	if m.engine.cmd != nil && !m.engine.exited() && m.engine.modelPath == modelPath {
		m.engine.lastUsed = time.Now()
		return m.engine.port, nil
	}
	m.engine.stopLocked()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, errors.New("无法为本地推理服务分配端口")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cmd := hiddenCommand(context.Background(), enginePath,
		"-m", modelPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"-c", "2048",
		"-t", "8",
		"-fa", "on",
		"--jinja",
	)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("启动本地推理引擎失败：%v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	m.engine.cmd = cmd
	m.engine.done = done
	m.engine.port = port
	m.engine.modelPath = modelPath
	m.engine.startedAt = time.Now()
	m.engine.lastUsed = time.Now()
	healthClient := &http.Client{Timeout: 500 * time.Millisecond}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	healthy := false
	for i := 0; i < 120; i++ {
		if m.engine.exited() {
			break
		}
		if response, err := healthClient.Get(healthURL); err == nil {
			io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
			response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				healthy = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		m.engine.stopLocked()
		return 0, errors.New("本地推理引擎启动超时（llama-server 健康检查未通过）")
	}
	warmClient := &http.Client{Timeout: 15 * time.Second}
	warmBody, _ := json.Marshal(map[string]any{
		"prompt": "你好", "n_predict": 4, "temperature": 0.2, "stop": []string{"\n"},
	})
	if response, err := warmClient.Post(
		fmt.Sprintf("http://127.0.0.1:%d/completion", port),
		"application/json", bytes.NewReader(warmBody),
	); err == nil {
		io.Copy(io.Discard, io.LimitReader(response.Body, 1024*1024))
		response.Body.Close()
	}
	return port, nil
}

// predict 经本机 llama-server 跑一次预测。调用方应执行 1.5s 产品超时；
// 本方法自身也给请求设界（环境变量可放宽验收/冒烟，仍是真实生成）。
func (m *localModelManager) predict(prompt string) (string, error) {
	tier := m.currentTier()
	spec, err := m.spec(tier)
	if err != nil {
		return "", err
	}
	path, _ := m.modelPath(tier)
	if !localModelIsFile(path) {
		return "", errors.New("本地预测模型未下载")
	}
	verified, err := m.ensureVerified(tier, spec, path)
	if err != nil {
		return "", err
	}
	if !verified {
		return "", errors.New("本地预测模型未通过校验，已拒绝启用")
	}
	port, err := m.ensureEngine(path)
	if err != nil {
		return "", err
	}
	timeoutMS := int64(1500)
	if value, err := strconv.ParseInt(os.Getenv("YANBAN_LOCAL_MODEL_PREDICT_TIMEOUT_MS"), 10, 64); err == nil {
		timeoutMS = value
	}
	if timeoutMS < 200 {
		timeoutMS = 200
	}
	nPredict := int64(12)
	if value, err := strconv.ParseInt(os.Getenv("YANBAN_LOCAL_MODEL_N_PREDICT"), 10, 64); err == nil {
		nPredict = value
	}
	if nPredict < 1 {
		nPredict = 1
	}
	if nPredict > 256 {
		nPredict = 256
	}
	client := &http.Client{Timeout: time.Duration(timeoutMS) * time.Millisecond}
	body, _ := json.Marshal(map[string]any{
		"prompt": prompt, "n_predict": nPredict, "temperature": 0.2, "top_p": 0.9,
		"stop": []string{"\n", "用户：", "研伴："},
	})
	response, err := client.Post(
		fmt.Sprintf("http://127.0.0.1:%d/completion", port),
		"application/json", bytes.NewReader(body),
	)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "", errors.New("本地预测超时")
		}
		return "", fmt.Errorf("本地预测失败：%v", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
		return "", fmt.Errorf("本地预测失败：HTTP %d", response.StatusCode)
	}
	var value struct {
		Content *string `json:"content"`
		Choices []struct {
			Text *string `json:"text"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4*1024*1024)).Decode(&value); err != nil {
		return "", errors.New("本地预测返回内容无效")
	}
	var content string
	switch {
	case value.Content != nil:
		content = *value.Content
	case len(value.Choices) > 0 && value.Choices[0].Text != nil:
		content = *value.Choices[0].Text
	default:
		return "", errors.New("本地预测没有返回文本")
	}
	m.engineMu.Lock()
	m.engine.lastUsed = time.Now()
	m.engineMu.Unlock()
	return content, nil
}

// close 停掉引擎子进程（对齐 Rust Drop）。
func (m *localModelManager) close() {
	m.engineMu.Lock()
	m.engine.stopLocked()
	m.engineMu.Unlock()
}

// normalizeLocalModelTier 对齐 task17_ipc::normalize_tier。
func normalizeLocalModelTier(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "2b", "2":
		return "2b", nil
	case "0.8b", "08b":
		return "0.8b", nil
	default:
		return "", fmt.Errorf("不支持的本地预测模型档位：%s", value)
	}
}
