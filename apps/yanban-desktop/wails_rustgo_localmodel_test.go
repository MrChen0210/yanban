package main

// Rust→Go 移植组 local_model/onnx 测试：镜像 Rust local_model.rs 内置
// 测试（断点续传/全量响应截断/超长拒绝/取消重启/哈希重试镜像）+ 引擎
// 下载解压 + llama-server 夹具 + predict 真进程 + ONNX 纯 Go 推理
// （测试内构造的微型 BERT 形图）+ 知识库 ONNX 接入口。

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func localModelTestPayload(length int) []byte {
	payload := make([]byte, length)
	for i := range payload {
		payload[i] = byte((i*31 + 7) % 251)
	}
	return payload
}

func localModelTestSHA(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func localModelTestManager(root string, tiers []localModelTierSpec) *localModelManager {
	return &localModelManager{
		root:       root,
		manifest:   localModelManifest{Tiers: tiers},
		engineSpec: defaultLocalEngine(),
		tier:       "test",
		verified:   map[string]string{},
	}
}

func localModelTestTier(url, mirror string, size uint64, sha string) localModelTierSpec {
	return localModelTierSpec{
		ID: "test", Label: "Test", FileName: "test.gguf", Size: size,
		SHA256: sha, URL: url, MirrorURL: mirror, SizeLabel: "test",
	}
}

func waitLocalDownloaded(t *testing.T, manager *localModelManager, timeout time.Duration) localModelStatus {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		status, err := manager.status()
		if err != nil {
			t.Fatal(err)
		}
		if status.Downloaded && status.State == "downloaded" {
			return status
		}
		if status.State == "failed" {
			t.Fatalf("download failed: %s", status.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("download timeout: %+v", status)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// rangeServer 记录 Range 头并用 ServeContent 真支持断点续传。
func localModelRangeServer(payload []byte, ranges *[]string, mu *sync.Mutex) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*ranges = append(*ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "model.gguf", time.Unix(0, 0), bytes.NewReader(payload))
	}))
}

func TestRustGoLocalModelManifestAndStatus(t *testing.T) {
	dir := t.TempDir()
	manager := newLocalModelManager(dir, "2b", nil)
	if path, _ := manager.modelPath("2b"); filepath.Base(path) != "qwen3-1.7b-q8_0.gguf" {
		t.Fatalf("2b path = %s", path)
	}
	if path, _ := manager.modelPath("0.8b"); filepath.Base(path) != "qwen3-0.6b-q8_0.gguf" {
		t.Fatalf("0.8b path = %s", path)
	}
	if manager.tiers()[0].Label != "Qwen3-1.7B" || manager.tiers()[1].Label != "Qwen3-0.6B" {
		t.Fatalf("tier labels = %+v", manager.tiers())
	}
	if len(manager.tiers()[0].SHA256) != 64 || manager.engineSpec.Version != "b13528" {
		t.Fatalf("manifest sha/engine = %+v / %+v", manager.tiers()[0], manager.engineSpec)
	}
	if _, err := manager.spec("unknown"); err == nil {
		t.Fatal("unknown tier should error")
	}
	// 引擎发现会扫 PATH/当前目录，测试环境隔离掉环境变量覆盖。
	t.Setenv("YANBAN_LLAMA_SERVER", "")
	status, err := manager.status()
	if err != nil {
		t.Fatal(err)
	}
	if status.Tier != "2b" || status.Downloaded || status.State != "not_downloaded" || len(status.Tiers) != 2 {
		t.Fatalf("status = %+v", status)
	}
	if status.EngineState != "not_installed" && status.EngineState != "installed" {
		t.Fatalf("engine state = %q", status.EngineState)
	}
	// JSON 形状与 Rust serde 一致（UI 契约字段齐全）。
	raw, _ := json.Marshal(status)
	for _, key := range []string{`"tier"`, `"tier_label"`, `"downloaded_bytes"`, `"engine_available"`, `"engine_detail"`, `"tiers"`, `"size_label"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("status JSON missing %s: %s", key, raw)
		}
	}
}

func TestRustGoLocalModelSHAAndPercent(t *testing.T) {
	if !localModelValidSHA(strings.Repeat("a", 64)) || localModelValidSHA("abc") {
		t.Fatal("validSHA mismatch")
	}
	if localModelPercent(50, 100) != 50 || localModelPercent(100, 100) != 100 || localModelPercent(1, 0) != 0 {
		t.Fatal("percent mismatch")
	}
	if got, err := normalizeLocalModelTier(" 2 "); err != nil || got != "2b" {
		t.Fatalf("normalize 2 = %q %v", got, err)
	}
	if got, err := normalizeLocalModelTier("08B"); err != nil || got != "0.8b" {
		t.Fatalf("normalize 08B = %q %v", got, err)
	}
	if _, err := normalizeLocalModelTier("7b"); err == nil {
		t.Fatal("normalize 7b should error")
	}
}

func TestRustGoLocalModelDeleteRemovesFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "models", "qwen3-1.7b-q8_0.gguf")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	manager := newLocalModelManager(dir, "2b", nil)
	if _, err := manager.delete("2b"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("model file still exists: %v", err)
	}
}

func TestRustGoLocalModelResumeUsesRangeOffset(t *testing.T) {
	payload := localModelTestPayload(1_000_000)
	sha := localModelTestSHA(payload)
	var ranges []string
	var mu sync.Mutex
	server := localModelRangeServer(payload, &ranges, &mu)
	defer server.Close()
	dir := t.TempDir()
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier(server.URL+"/model.gguf", "", uint64(len(payload)), sha),
	})
	part := filepath.Join(dir, "models", "test.gguf.part")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, payload[:250_000], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.startDownload("test"); err != nil {
		t.Fatal(err)
	}
	status := waitLocalDownloaded(t, manager, 20*time.Second)
	if status.DownloadedBytes != uint64(len(payload)) {
		t.Fatalf("downloaded bytes = %d", status.DownloadedBytes)
	}
	digest, err := localModelSHA256File(filepath.Join(dir, "models", "test.gguf"))
	if err != nil || digest != sha {
		t.Fatalf("final sha = %s %v", digest, err)
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, value := range ranges {
		if value == "bytes=250000-" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected Range bytes=250000-, got %v", ranges)
	}
}

func TestRustGoLocalModelFullResponseTruncates(t *testing.T) {
	payload := localModelTestPayload(900_000)
	sha := localModelTestSHA(payload)
	var sawRange bool
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if r.Header.Get("Range") != "" {
			sawRange = true
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	dir := t.TempDir()
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier(server.URL+"/model.gguf", "", uint64(len(payload)), sha),
	})
	part := filepath.Join(dir, "models", "test.gguf.part")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, bytes.Repeat([]byte{0xAA}, 120_000), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.startDownload("test"); err != nil {
		t.Fatal(err)
	}
	waitLocalDownloaded(t, manager, 20*time.Second)
	digest, _ := localModelSHA256File(filepath.Join(dir, "models", "test.gguf"))
	if digest != sha {
		t.Fatalf("final sha = %s want %s", digest, sha)
	}
	mu.Lock()
	defer mu.Unlock()
	if !sawRange {
		t.Fatal("expected retained .part to trigger Range request")
	}
}

func TestRustGoLocalModelOverlongBodyRejected(t *testing.T) {
	payload := localModelTestPayload(300_000)
	sha := localModelTestSHA(payload)
	served := append(append([]byte{}, payload...), bytes.Repeat([]byte{0xAA}, 8192)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush() // chunked，无 Content-Length
		}
		_, _ = w.Write(served)
	}))
	defer server.Close()
	dir := t.TempDir()
	spec := localModelTestTier(server.URL+"/model.gguf", "", uint64(len(payload)), sha)
	manager := localModelTestManager(dir, []localModelTierSpec{spec})
	part := filepath.Join(dir, "models", "test.gguf.part")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	ds := localDownloadSpec{kind: "model", id: "test", size: spec.Size, sha256: sha, url: spec.URL}
	job := &localDownloadJob{done: make(chan struct{})}
	err := manager.downloadOnce(&http.Client{Timeout: 30 * time.Second}, spec.URL, ds, part, job)
	if err == nil || !strings.Contains(err.Error(), "超过声明大小") {
		t.Fatalf("overlong error = %v", err)
	}
	if _, statErr := os.Stat(part); !os.IsNotExist(statErr) {
		t.Fatal("overlong partial file must be removed")
	}
}

func TestRustGoLocalModelCancelThenRestartResumes(t *testing.T) {
	payload := localModelTestPayload(2_000_000)
	sha := localModelTestSHA(payload)
	var ranges []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		start := 0
		if value := r.Header.Get("Range"); strings.HasPrefix(value, "bytes=") {
			start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(value, "bytes="), "-"))
		}
		body := payload[start:]
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
		}
		flusher, _ := w.(http.Flusher)
		for offset := 0; offset < len(body); offset += 32 * 1024 {
			end := offset + 32*1024
			if end > len(body) {
				end = len(body)
			}
			if _, err := w.Write(body[offset:end]); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(8 * time.Millisecond)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier(server.URL+"/model.gguf", "", uint64(len(payload)), sha),
	})
	part := filepath.Join(dir, "models", "test.gguf.part")
	if _, err := manager.startDownload("test"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		status, _ := manager.status()
		if status.DownloadedBytes > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("download did not start: %+v", status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := manager.cancel(); err != nil {
		t.Fatal(err)
	}
	cancelled, _ := manager.status()
	if cancelled.State != "partial" && cancelled.State != "not_downloaded" {
		t.Fatalf("cancelled state = %+v", cancelled)
	}
	retained := localModelFileSize(part)
	if retained == 0 {
		t.Fatal("cancel should retain partial file")
	}
	resumed, err := manager.startDownload("test")
	if err != nil {
		t.Fatal(err)
	}
	if resumed.DownloadedBytes < retained {
		t.Fatalf("resume bytes %d < retained %d", resumed.DownloadedBytes, retained)
	}
	waitLocalDownloaded(t, manager, 30*time.Second)
	digest, _ := localModelSHA256File(filepath.Join(dir, "models", "test.gguf"))
	if digest != sha {
		t.Fatalf("final sha = %s", digest)
	}
	mu.Lock()
	defer mu.Unlock()
	resumedFromRetained := false
	for _, value := range ranges {
		if strings.HasPrefix(value, "bytes=") {
			start, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(value, "bytes="), "-"), 10, 64)
			if start >= retained {
				resumedFromRetained = true
			}
			if start > uint64(len(payload)) {
				t.Fatalf("range start beyond payload: %s", value)
			}
		}
	}
	if !resumedFromRetained {
		t.Fatalf("resume must request from retained offset %d, ranges=%v", retained, ranges)
	}
}

func TestRustGoLocalModelHashMismatchRetriesMirror(t *testing.T) {
	payload := localModelTestPayload(400_000)
	sha := localModelTestSHA(payload)
	bad := append([]byte{}, payload...)
	bad[17] ^= 0xFF
	var paths []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		body := payload
		if r.URL.Path == "/bad" {
			body = bad
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}))
	defer server.Close()
	dir := t.TempDir()
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier(server.URL+"/bad", server.URL+"/good", uint64(len(payload)), sha),
	})
	if _, err := manager.startDownload("test"); err != nil {
		t.Fatal(err)
	}
	waitLocalDownloaded(t, manager, 20*time.Second)
	mu.Lock()
	defer mu.Unlock()
	var sawBad, sawGood bool
	for _, path := range paths {
		sawBad = sawBad || path == "/bad"
		sawGood = sawGood || path == "/good"
	}
	if !sawBad || !sawGood {
		t.Fatalf("expected bad then good source, paths=%v", paths)
	}
}

func TestRustGoLocalModelGuards(t *testing.T) {
	// 无效 SHA 清单拒绝下载。
	dir := t.TempDir()
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier("http://127.0.0.1:1/x", "", 10, "not-a-sha"),
	})
	if _, err := manager.startDownload("test"); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("invalid sha error = %v", err)
	}
	// 磁盘空间不足。
	payload := localModelTestPayload(1000)
	manager = localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier("http://127.0.0.1:1/x", "", uint64(len(payload)), localModelTestSHA(payload)),
	})
	manager.freeSpace = func(string) (int64, error) { return 0, nil }
	job := &localDownloadJob{done: make(chan struct{})}
	spec, _ := manager.spec("test")
	if err := manager.downloadWorker("test", spec, job); err == nil || !strings.Contains(err.Error(), "磁盘空间不足") {
		t.Fatalf("disk guard error = %v", err)
	}
	// 网页型 Content-Type 拒绝写入。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>error</html>")
	}))
	defer server.Close()
	part := filepath.Join(dir, "models", "test.gguf.part")
	_ = os.MkdirAll(filepath.Dir(part), 0o755)
	ds := localDownloadSpec{kind: "model", id: "test", size: uint64(len(payload)), sha256: localModelTestSHA(payload), url: server.URL}
	err := manager.downloadOnce(&http.Client{Timeout: 5 * time.Second}, server.URL, ds, part, job)
	if err == nil || !strings.Contains(err.Error(), "网页") {
		t.Fatalf("content-type guard error = %v", err)
	}
}

func TestRustGoLocalEngineDownloadExtractDelete(t *testing.T) {
	var zipBuffer bytes.Buffer
	zipWriter := zip.NewWriter(&zipBuffer)
	entry, _ := zipWriter.Create("llama-server.exe")
	_, _ = entry.Write([]byte("fake-engine"))
	entry, _ = zipWriter.Create("ggml.dll")
	_, _ = entry.Write([]byte("dll"))
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	zipBytes := zipBuffer.Bytes()
	var ranges []string
	var mu sync.Mutex
	server := localModelRangeServer(zipBytes, &ranges, &mu)
	defer server.Close()
	dir := t.TempDir()
	t.Setenv("YANBAN_LLAMA_SERVER", "")
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier("http://127.0.0.1:1/x", "", 1, strings.Repeat("a", 64)),
	})
	manager.engineSpec = localEngineSpec{
		ID: "test-engine", Label: "test", Version: "btest",
		FileName: "llama-btest-bin-win-cpu-x64.zip", Size: uint64(len(zipBytes)),
		SHA256: localModelTestSHA(zipBytes), URL: server.URL + "/engine.zip", SizeLabel: "约 1 KB",
	}
	if _, err := manager.startEngineDownload(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		status, _ := manager.status()
		if status.EngineAvailable {
			if status.EngineState != "installed" {
				t.Fatalf("engine state = %+v", status)
			}
			break
		}
		if status.EngineState == "failed" {
			t.Fatalf("engine download failed: %s", status.EngineError)
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine download timeout: %+v", status)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !localModelIsFile(manager.engineExePath()) || !localModelIsFile(manager.engineMarkerPath()) {
		t.Fatal("engine exe/marker missing after install")
	}
	if localModelIsFile(manager.engineZipPath()) {
		t.Fatal("engine zip should be removed after install")
	}
	if _, err := manager.deleteEngine(); err != nil {
		t.Fatal(err)
	}
	if localModelIsFile(manager.engineExePath()) {
		t.Fatal("engine exe still exists after deleteEngine")
	}
}

func TestRustGoLocalEngineZipTraversalGuard(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "engine.zip")
	file, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zipWriter := zip.NewWriter(file)
	entry, _ := zipWriter.Create("../evil.txt")
	_, _ = entry.Write([]byte("evil"))
	entry, _ = zipWriter.Create("sub/llama-server.exe")
	_, _ = entry.Write([]byte("ok"))
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	file.Close()
	dest := filepath.Join(dir, "out")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractLocalEngineZip(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatal("zip traversal entry escaped destination")
	}
	if !localModelIsFile(filepath.Join(dest, "sub", "llama-server.exe")) {
		t.Fatal("normal entry not extracted")
	}
}

func TestRustGoLlamaFixture(t *testing.T) {
	server := httptest.NewServer(llamaFixtureHandler())
	defer server.Close()
	response, err := http.Get(server.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || string(body) != `{"status":"ok"}` {
		t.Fatalf("health = %d %s", response.StatusCode, body)
	}
	response, err = http.Post(server.URL+"/completion", "application/json", strings.NewReader(`{"prompt":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != `{"content":"把刚才的结论整理成要点清单"}` {
		t.Fatalf("completion = %s", body)
	}
	response, err = http.Get(server.URL + "/nope")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 404 || string(body) != `{"error":"not found"}` {
		t.Fatalf("404 = %d %s", response.StatusCode, body)
	}
	if parseLlamaFixturePort(nil) != 39377 || parseLlamaFixturePort([]string{"--port", "1234"}) != 1234 ||
		parseLlamaFixturePort([]string{"-m", "x", "--port", "bad"}) != 39377 {
		t.Fatal("fixture port parsing mismatch")
	}
}

// predict 真进程：用 python3 脚本冒充 llama-server.exe（同一 HTTP 缝），
// 验证 ensureEngine 启动/健康检查/预热、predict 返回、delete 停引擎。
func TestRustGoLocalModelPredictWithFixtureEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture engine is POSIX-only")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	dir := t.TempDir()
	t.Setenv("YANBAN_LLAMA_SERVER", "")
	payload := localModelTestPayload(4096)
	sha := localModelTestSHA(payload)
	manager := localModelTestManager(dir, []localModelTierSpec{
		localModelTestTier("http://127.0.0.1:1/x", "", uint64(len(payload)), sha),
	})
	modelPath, _ := manager.modelPath("test")
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	spec, _ := manager.spec("test")
	if err := manager.writeVerified("test", spec); err != nil {
		t.Fatal(err)
	}
	engineDir := filepath.Join(dir, "runtime", "llama-btest")
	if err := os.MkdirAll(engineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"port=0; prev=\"\"\n" +
		"for a in \"$@\"; do if [ \"$prev\" = \"--port\" ]; then port=$a; fi; prev=$a; done\n" +
		"exec " + python + " -c '\n" +
		"import http.server, sys\n" +
		"class H(http.server.BaseHTTPRequestHandler):\n" +
		"    def log_message(self, *a): pass\n" +
		"    def do_GET(self):\n" +
		"        body = b\"{\\\"status\\\":\\\"ok\\\"}\"\n" +
		"        self.send_response(200); self.send_header(\"Content-Type\",\"application/json\")\n" +
		"        self.send_header(\"Content-Length\",str(len(body))); self.end_headers(); self.wfile.write(body)\n" +
		"    def do_POST(self):\n" +
		"        self.rfile.read(int(self.headers.get(\"Content-Length\",0)))\n" +
		"        body = \"{\\\"content\\\":\\\"把刚才的结论整理成要点清单\\\"}\".encode()\n" +
		"        self.send_response(200); self.send_header(\"Content-Type\",\"application/json\")\n" +
		"        self.send_header(\"Content-Length\",str(len(body))); self.end_headers(); self.wfile.write(body)\n" +
		"http.server.HTTPServer((\"127.0.0.1\", int(sys.argv[1])), H).serve_forever()\n" +
		"' \"$port\"\n"
	enginePath := filepath.Join(engineDir, "llama-server.exe")
	if err := os.WriteFile(enginePath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	defer manager.close()
	if err := manager.warmEngine(); err != nil {
		t.Fatalf("warmEngine: %v", err)
	}
	content, err := manager.predict("用户：总结一下\n研伴：")
	if err != nil {
		t.Fatalf("predict: %v", err)
	}
	if content != "把刚才的结论整理成要点清单" {
		t.Fatalf("predict content = %q", content)
	}
	status, _ := manager.status()
	if !status.Ready {
		t.Fatalf("status should be ready: %+v", status)
	}
	if _, err := manager.delete("test"); err != nil {
		t.Fatal(err)
	}
	manager.engineMu.Lock()
	engineStopped := manager.engine.cmd == nil
	manager.engineMu.Unlock()
	if !engineStopped {
		t.Fatal("delete should stop engine holding the model")
	}
	if _, err := manager.predict("x"); err == nil || !strings.Contains(err.Error(), "未下载") {
		t.Fatalf("predict after delete error = %v", err)
	}
}

func TestRustGoLocalModelServiceMiddleware(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YANBAN_LLAMA_SERVER", "")
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	service := newLocalModelService(dir, prefs)
	handler := service.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	call := func(body string) (int, map[string]any) {
		request := httptest.NewRequest(http.MethodPost, "/migration/local-model", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		var out map[string]any
		_ = json.Unmarshal(recorder.Body.Bytes(), &out)
		return recorder.Code, out
	}
	code, status := call(`{"action":"local_model_status"}`)
	if code != 200 || status["tier"] != "2b" || status["state"] != "not_downloaded" {
		t.Fatalf("status = %d %+v", code, status)
	}
	code, status = call(`{"action":"local_model_set_tier","tier":"0.8b"}`)
	if code != 200 || status["tier"] != "0.8b" {
		t.Fatalf("set_tier = %d %+v", code, status)
	}
	saved, err := os.ReadFile(prefs.path)
	if err != nil || !strings.Contains(string(saved), `"pers_local_model_tier":"0.8b"`) {
		t.Fatalf("tier not persisted: %v %s", err, saved)
	}
	code, out := call(`{"action":"local_model_download","tier":"7b"}`)
	if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "档位") {
		t.Fatalf("invalid tier download = %d %+v", code, out)
	}
	code, out = call(`{"action":"local_model_predict","prompt":"你好"}`)
	if code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "未下载") {
		t.Fatalf("predict without model = %d %+v", code, out)
	}
	code, _ = call(`{"action":"nope"}`)
	if code != 400 {
		t.Fatalf("unknown action code = %d", code)
	}
}

/* ---------- ONNX 微型图构造（protobuf 编码） ---------- */

func protoVarintField(num int, value uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(num)<<3)
	return binary.AppendUvarint(out, value)
}

func protoBytesField(num int, data []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(num)<<3|2)
	out = binary.AppendUvarint(out, uint64(len(data)))
	return append(out, data...)
}

func protoStringField(num int, value string) []byte {
	return protoBytesField(num, []byte(value))
}

func protoPackedInt64Field(num int, values []int64) []byte {
	var packed []byte
	for _, value := range values {
		packed = binary.AppendUvarint(packed, uint64(value))
	}
	return protoBytesField(num, packed)
}

func onnxTestTensor(name string, dims []int64, dtype int, f32 []float32, i64 []int64) []byte {
	var out []byte
	out = append(out, protoPackedInt64Field(1, dims)...)
	out = append(out, protoVarintField(2, uint64(dtype))...)
	if f32 != nil {
		raw := make([]byte, 4*len(f32))
		for i, value := range f32 {
			binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(value))
		}
		out = append(out, protoBytesField(9, raw)...)
	}
	if i64 != nil {
		out = append(out, protoPackedInt64Field(7, i64)...)
	}
	out = append(out, protoStringField(8, name)...)
	return out
}

func onnxTestNode(op string, inputs, outputs []string, attrs ...[]byte) []byte {
	var out []byte
	for _, input := range inputs {
		out = append(out, protoStringField(1, input)...)
	}
	for _, output := range outputs {
		out = append(out, protoStringField(2, output)...)
	}
	out = append(out, protoStringField(4, op)...)
	for _, attr := range attrs {
		out = append(out, protoBytesField(5, attr)...)
	}
	return out
}

func onnxTestAttrInt(name string, value int64) []byte {
	var out []byte
	out = append(out, protoStringField(1, name)...)
	out = append(out, protoVarintField(6, uint64(value))...)
	return out
}

func onnxTestAttrFloat(name string, value float32) []byte {
	var out []byte
	out = append(out, protoStringField(1, name)...)
	out = binary.AppendUvarint(out, 5<<3|5)
	var raw [4]byte
	binary.LittleEndian.PutUint32(raw[:], math.Float32bits(value))
	return append(out, raw[:]...)
}

func onnxTestValueInfo(name string) []byte {
	return protoStringField(1, name)
}

// tinyBertModel 构造微型 BERT 形图：
// Gather(embeddings, input_ids) -> Mul(attention_mask 广播) -> MatMul(W)
// -> Add(bias) -> LayerNormalization -> 输出 [1, seq, 4]。
func tinyBertModel() []byte {
	// vocab 10 x hidden 4，每个 token 一个可区分向量。
	embeddings := make([]float32, 10*4)
	for token := 0; token < 10; token++ {
		for dim := 0; dim < 4; dim++ {
			embeddings[token*4+dim] = float32(token+1) * float32(dim+1) / 10
		}
	}
	weights := []float32{
		1, 0.1, 0, 0,
		0, 1, 0.1, 0,
		0, 0, 1, 0.1,
		0.1, 0, 0, 1,
	}
	var graph []byte
	graph = append(graph, protoBytesField(1, onnxTestNode("Gather",
		[]string{"embeddings", "input_ids"}, []string{"emb"}, onnxTestAttrInt("axis", 0)))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("Cast",
		[]string{"attention_mask"}, []string{"mask_f"}, onnxTestAttrInt("to", 1)))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("Constant",
		nil, []string{"axes"}, func() []byte {
			var attr []byte
			attr = append(attr, protoStringField(1, "value")...)
			attr = append(attr, protoBytesField(8, onnxTestTensor("", []int64{1}, 7, nil, []int64{2}))...)
			return attr
		}()))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("Unsqueeze",
		[]string{"mask_f", "axes"}, []string{"mask_3d"}))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("Mul",
		[]string{"emb", "mask_3d"}, []string{"masked"}))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("MatMul",
		[]string{"masked", "weights"}, []string{"projected"}))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("Add",
		[]string{"projected", "bias"}, []string{"biased"}))...)
	graph = append(graph, protoBytesField(1, onnxTestNode("LayerNormalization",
		[]string{"biased", "ln_scale", "ln_bias"}, []string{"output"},
		onnxTestAttrInt("axis", -1), onnxTestAttrFloat("epsilon", 1e-5)))...)
	graph = append(graph, protoBytesField(5, onnxTestTensor("embeddings", []int64{10, 4}, 1, embeddings, nil))...)
	graph = append(graph, protoBytesField(5, onnxTestTensor("weights", []int64{4, 4}, 1, weights, nil))...)
	graph = append(graph, protoBytesField(5, onnxTestTensor("bias", []int64{4}, 1, []float32{0.01, -0.02, 0.03, 0}, nil))...)
	graph = append(graph, protoBytesField(5, onnxTestTensor("ln_scale", []int64{4}, 1, []float32{1, 1, 1, 1}, nil))...)
	graph = append(graph, protoBytesField(5, onnxTestTensor("ln_bias", []int64{4}, 1, []float32{0, 0, 0, 0}, nil))...)
	for _, input := range []string{"input_ids", "attention_mask", "token_type_ids"} {
		graph = append(graph, protoBytesField(11, onnxTestValueInfo(input))...)
	}
	graph = append(graph, protoBytesField(12, onnxTestValueInfo("output"))...)
	var model []byte
	model = append(model, protoBytesField(7, graph)...)
	model = append(model, protoBytesField(8, protoVarintField(2, 13))...)
	return model
}

const tinyVocab = "[PAD]\n[UNK]\n[CLS]\n[SEP]\n研\n伴\n你\n好\nplay\n##ing\n"

func writeTinyOnnxModel(t *testing.T, dir string) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(dir, "model.onnx")
	vocabPath := filepath.Join(dir, "vocab.txt")
	if err := os.WriteFile(modelPath, tinyBertModel(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vocabPath, []byte(tinyVocab), 0o644); err != nil {
		t.Fatal(err)
	}
	return modelPath, vocabPath
}

func TestRustGoOnnxTokenizer(t *testing.T) {
	embedder := &onnxEmbedder{vocab: map[string]int64{}}
	for index, token := range strings.Split(strings.TrimSuffix(tinyVocab, "\n"), "\n") {
		embedder.vocab[token] = int64(index)
	}
	cases := []struct {
		text string
		want []int64
	}{
		{"你好", []int64{6, 7}},
		{"研伴", []int64{4, 5}},
		{"playing", []int64{8, 9}},
		{"PLAY", []int64{8}},
		{"xyz", []int64{1}},              // 整词切分失败 -> 单个 UNK
		{"你好, world!", []int64{6, 7, 1}}, // 标点分隔丢弃，未知词 UNK
		{"", nil},
	}
	for _, tc := range cases {
		got := embedder.tokenize(tc.text)
		if len(got) != len(tc.want) {
			t.Fatalf("tokenize(%q) = %v want %v", tc.text, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("tokenize(%q) = %v want %v", tc.text, got, tc.want)
			}
		}
	}
}

func TestRustGoOnnxEmbedTinyBert(t *testing.T) {
	dir := t.TempDir()
	modelPath, vocabPath := writeTinyOnnxModel(t, dir)
	embedder, err := loadOnnxEmbedder(modelPath, vocabPath)
	if err != nil {
		t.Fatal(err)
	}
	if embedder.dimension() != 4 {
		t.Fatalf("dim = %d", embedder.dimension())
	}
	a, err := embedder.embed("地下水氟含量超标治理")
	if err != nil {
		t.Fatal(err)
	}
	b, err := embedder.embed("研伴你好")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 4 || len(b) != 4 {
		t.Fatalf("embed lens = %d %d", len(a), len(b))
	}
	var norm float64
	for _, value := range a {
		norm += float64(value) * float64(value)
	}
	if math.Abs(math.Sqrt(norm)-1) > 1e-5 {
		t.Fatalf("embed not unit norm: %v", a)
	}
	again, _ := embedder.embed("地下水氟含量超标治理")
	for i := range a {
		if a[i] != again[i] {
			t.Fatal("embed not deterministic")
		}
	}
	same := true
	for i := range a {
		if a[i] != b[i] {
			same = false
		}
	}
	if same {
		t.Fatal("different texts produced identical vectors")
	}
}

func TestRustGoOnnxLoadErrors(t *testing.T) {
	dir := t.TempDir()
	modelPath, vocabPath := writeTinyOnnxModel(t, dir)
	if _, err := loadOnnxEmbedder(modelPath, filepath.Join(dir, "missing.txt")); err == nil ||
		!strings.Contains(err.Error(), "vocab") {
		t.Fatalf("missing vocab error = %v", err)
	}
	emptyVocab := filepath.Join(dir, "empty.txt")
	_ = os.WriteFile(emptyVocab, nil, 0o644)
	if _, err := loadOnnxEmbedder(modelPath, emptyVocab); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Fatalf("empty vocab error = %v", err)
	}
	badModel := filepath.Join(dir, "bad.onnx")
	_ = os.WriteFile(badModel, []byte{0xff, 0xff, 0xff}, 0o644)
	if _, err := loadOnnxEmbedder(badModel, vocabPath); err == nil {
		t.Fatal("bad model should error")
	}
	// 量化算子未实现：如实报错不假装推理。
	var graph []byte
	graph = append(graph, protoBytesField(1, onnxTestNode("DynamicQuantizeLinear",
		[]string{"input_ids"}, []string{"output"}))...)
	graph = append(graph, protoBytesField(11, onnxTestValueInfo("input_ids"))...)
	graph = append(graph, protoBytesField(12, onnxTestValueInfo("output"))...)
	var model []byte
	model = append(model, protoBytesField(7, graph)...)
	quantModel := filepath.Join(dir, "quant.onnx")
	_ = os.WriteFile(quantModel, model, 0o644)
	if _, err := loadOnnxEmbedder(quantModel, vocabPath); err == nil ||
		!strings.Contains(err.Error(), "未实现") {
		t.Fatalf("quantized op error = %v", err)
	}
}

func TestRustGoOnnxOps(t *testing.T) {
	graph := &onnxGraph{opset: 13}
	exec := func(op string, inputs []*onnxTensor, attrs ...*onnxAttribute) []*onnxTensor {
		t.Helper()
		node := &onnxNode{opType: op, attrs: map[string]*onnxAttribute{}}
		for _, attr := range attrs {
			node.attrs[attr.name] = attr
		}
		outs, err := graph.execNode(node, inputs)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return outs
	}
	// MatMul 批维广播 [2,2,3]x[3,2]
	a := onnxFloatTensor([]int64{2, 2, 3}, []float32{1, 2, 3, 4, 5, 6, 1, 0, 0, 0, 1, 0})
	b := onnxFloatTensor([]int64{3, 2}, []float32{1, 0, 0, 1, 1, 1})
	out := exec("MatMul", []*onnxTensor{a, b})[0]
	want := []float32{4, 5, 10, 11, 1, 0, 0, 1}
	for i := range want {
		if out.f32[i] != want[i] {
			t.Fatalf("matmul = %v want %v", out.f32, want)
		}
	}
	// Softmax 行和为 1
	out = exec("Softmax", []*onnxTensor{onnxFloatTensor([]int64{1, 3}, []float32{1, 2, 3})},
		&onnxAttribute{name: "axis", i: -1, hasI: true})[0]
	sum := out.f32[0] + out.f32[1] + out.f32[2]
	if math.Abs(float64(sum-1)) > 1e-6 || !(out.f32[2] > out.f32[1] && out.f32[1] > out.f32[0]) {
		t.Fatalf("softmax = %v", out.f32)
	}
	// ReduceMean axes=[1] keepdims=0
	out = exec("ReduceMean", []*onnxTensor{onnxFloatTensor([]int64{2, 2}, []float32{1, 3, 2, 4})},
		&onnxAttribute{name: "axes", ints: []int64{1}},
		&onnxAttribute{name: "keepdims", i: 0, hasI: true})[0]
	if len(out.shape) != 1 || out.f32[0] != 2 || out.f32[1] != 3 {
		t.Fatalf("reduceMean = %v %v", out.shape, out.f32)
	}
	// Reshape -1 推断 + Shape/Gather 链
	shapeOut := exec("Shape", []*onnxTensor{onnxFloatTensor([]int64{2, 3, 4}, make([]float32, 24))})[0]
	gathered := exec("Gather", []*onnxTensor{shapeOut, onnxInt64Tensor(nil, []int64{1})},
		&onnxAttribute{name: "axis", i: 0, hasI: true})[0]
	if len(gathered.i64) != 1 || gathered.i64[0] != 3 {
		t.Fatalf("shape gather = %v", gathered.i64)
	}
	reshaped := exec("Reshape", []*onnxTensor{
		onnxFloatTensor([]int64{2, 6}, make([]float32, 12)),
		onnxInt64Tensor([]int64{2}, []int64{3, -1}),
	})[0]
	if reshaped.shape[0] != 3 || reshaped.shape[1] != 4 {
		t.Fatalf("reshape = %v", reshaped.shape)
	}
	// Slice + Concat + Transpose
	sliced := exec("Slice", []*onnxTensor{
		onnxFloatTensor([]int64{1, 4}, []float32{1, 2, 3, 4}),
		onnxInt64Tensor([]int64{1}, []int64{1}),
		onnxInt64Tensor([]int64{1}, []int64{3}),
		onnxInt64Tensor([]int64{1}, []int64{1}),
	})[0]
	if len(sliced.f32) != 2 || sliced.f32[0] != 2 || sliced.f32[1] != 3 {
		t.Fatalf("slice = %v", sliced.f32)
	}
	transposed := exec("Transpose", []*onnxTensor{onnxFloatTensor([]int64{2, 2}, []float32{1, 2, 3, 4})})[0]
	if transposed.f32[1] != 3 || transposed.f32[2] != 2 {
		t.Fatalf("transpose = %v", transposed.f32)
	}
	// Erf(0)=0、Gelu(0)=0
	if v := exec("Erf", []*onnxTensor{onnxFloatTensor([]int64{1}, []float32{0})})[0].f32[0]; v != 0 {
		t.Fatalf("erf(0) = %v", v)
	}
	// Where 广播
	where := exec("Where", []*onnxTensor{
		onnxBoolTensor([]int64{2}, []int64{1, 0}),
		onnxFloatTensor([]int64{1}, []float32{5}),
		onnxFloatTensor([]int64{2}, []float32{1, 2}),
	})[0]
	if where.f32[0] != 5 || where.f32[1] != 2 {
		t.Fatalf("where = %v", where.f32)
	}
}

func TestRustGoKnowledgeOnnxHook(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("YANBAN_EMBED_MODEL_DIR", "")
	t.Setenv("YANBAN_EMBEDDING_URL", "")
	t.Setenv("YANBAN_LLAMA_EMBED_URL", "")
	t.Setenv("LLAMA_SERVER_URL", "")
	writeTinyOnnxModel(t, filepath.Join(dir, "models", "bge-small-zh-v1.5"))
	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	endpoint, model, _, dim, ready, reason := store.ensureEmbeddingLocked()
	if !ready || endpoint != onnxEmbeddingEndpoint || model != "bge-small-zh-v1.5" || dim != 4 {
		t.Fatalf("ensure = %q %q dim=%d ready=%v reason=%q", endpoint, model, dim, ready, reason)
	}
	vecs, err := store.embedCallWithClient(context.Background(), nil, endpoint, model, []string{"研伴你好", "地下水氟"})
	if err != nil || len(vecs) != 2 || len(vecs[0]) != 4 {
		t.Fatalf("embedCall = %v %v", vecs, err)
	}
	meta := store.vectorMetaLocked(knowledgeVectorSyncResult{
		Active: true, Model: model, Endpoint: endpoint, Dim: dim, Indexed: 2, TotalChunks: 2,
	})
	if !strings.Contains(fmt.Sprint(meta["semantic_note"]), "ONNX") {
		t.Fatalf("meta note = %v", meta["semantic_note"])
	}
	// 显式配置 HTTP embedding 时不抢 ONNX（尊重用户配置）。
	store2 := &knowledgeStore{path: filepath.Join(dir, "knowledge.json"), embeddingURL: "http://127.0.0.1:1/v1/embeddings"}
	endpoint2, _, _, _, ready2, _ := store2.ensureEmbeddingLocked()
	if ready2 && endpoint2 == onnxEmbeddingEndpoint {
		t.Fatal("explicit HTTP config must not be overridden by ONNX")
	}
}
