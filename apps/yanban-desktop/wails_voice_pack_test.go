package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 清单完整性：每项有源、大小为正、哈希格式对；两包体积量级如实。
func TestVoicePackManifestSane(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range voiceLocalPackManifest {
		if seen[f.Rel] {
			t.Fatalf("duplicate manifest entry %s", f.Rel)
		}
		seen[f.Rel] = true
		if len(f.URLs) == 0 || f.Size <= 0 {
			t.Fatalf("manifest entry incomplete: %+v", f)
		}
		for _, u := range f.URLs {
			if !strings.HasPrefix(u, "https://") {
				t.Fatalf("manifest URL must be https: %s", u)
			}
		}
		if f.SHA256 != "" && len(f.SHA256) != 64 {
			t.Fatalf("bad sha256 %s", f.Rel)
		}
		if f.GitBlob != "" && len(f.GitBlob) != 40 {
			t.Fatalf("bad git blob %s", f.Rel)
		}
	}
	speaking := voicePackTotalBytes(voicePackSpeaking)
	singing := voicePackTotalBytes(voicePackSinging)
	if speaking < 8_000_000_000 || speaking > 10_000_000_000 {
		t.Fatalf("speaking pack size off: %d", speaking)
	}
	if singing < 600_000_000 || singing > 900_000_000 {
		t.Fatalf("singing pack size off: %d", singing)
	}
	// 就绪清单里的每个文件都必须在下载清单或脚本/源码落地路径里有来源，
	// 不许出现"永远下不到所以永远未就绪"的文件。
	covered := map[string]bool{"speak.py": true, "sing.py": true,
		"index-tts/indextts/infer_v2.py": true}
	for _, f := range voiceLocalPackManifest {
		covered[f.Rel] = true
	}
	for _, spec := range append(append([]voiceFileSpec{}, voiceSpeakingFiles...), voiceSingingFiles...) {
		if !covered[spec.Rel] {
			t.Fatalf("readiness file %s has no download source", spec.Rel)
		}
	}
}

// 断点续传 + 哈希校验：.part 已有一半，服务端只应收到 Range 续传。
func TestVoicePackDownloadResumeAndVerify(t *testing.T) {
	payload := []byte(strings.Repeat("dafeiyu-voice-", 4096))
	sum := sha256.Sum256(payload)
	var sawRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawRange = r.Header.Get("Range")
		start := 0
		if sawRange != "" {
			fmt.Sscanf(sawRange, "bytes=%d-", &start)
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(payload[start:])
	}))
	defer srv.Close()

	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	f := voiceLocalPackFile{Rel: "singing/test.bin", Pack: voicePackSinging,
		URLs: []string{srv.URL}, Size: int64(len(payload)),
		SHA256: hex.EncodeToString(sum[:])}
	dest := filepath.Join(root, "singing", "test.bin")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	half := len(payload) / 2
	if err := os.WriteFile(dest+".part", payload[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	var progress int64
	if err := s.downloadPackFile(context.Background(), f, func(n int64) { progress += n }); err != nil {
		t.Fatal(err)
	}
	if sawRange != "bytes="+strconv.Itoa(half)+"-" {
		t.Fatalf("resume Range header: %q", sawRange)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded content mismatch: %v", err)
	}
	if progress != int64(len(payload)) {
		t.Fatalf("progress accounting: %d", progress)
	}
	// 已有且校验过：再下直接跳过，不打服务端。
	sawRange = "sentinel"
	if err := s.downloadPackFile(context.Background(), f, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if sawRange != "sentinel" {
		t.Fatal("verified existing file must be skipped")
	}
}

// 哈希不对：删残片报错，不许把坏文件留成"就绪"。
func TestVoicePackDownloadHashMismatchRejected(t *testing.T) {
	payload := []byte("not the real weights")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	f := voiceLocalPackFile{Rel: "x.bin", URLs: []string{srv.URL},
		Size: int64(len(payload)), SHA256: strings.Repeat("0", 64)}
	err := s.downloadPackFile(context.Background(), f, func(int64) {})
	if err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("hash mismatch must fail: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "x.bin")); !os.IsNotExist(err) {
		t.Fatal("bad file must not be installed")
	}
	if _, err := os.Stat(filepath.Join(root, "x.bin.part")); !os.IsNotExist(err) {
		t.Fatal("bad partial must be removed")
	}
}

// git blob 校验（大肥鱼原仓库文件走这条）。
func TestVoicePackGitBlobVerify(t *testing.T) {
	payload := []byte("reference wav bytes")
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(payload))
	h.Write(payload)
	root := t.TempDir()
	p := filepath.Join(root, "ref.wav")
	if err := os.WriteFile(p, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	ok, err := verifyPackFile(p, voiceLocalPackFile{Size: int64(len(payload)),
		GitBlob: hex.EncodeToString(h.Sum(nil))})
	if err != nil || !ok {
		t.Fatalf("git blob verify: ok=%v err=%v", ok, err)
	}
}

// 删除只删清单文件；状态如实报未就绪与许可说明。
func TestVoicePackDeleteAndStatus(t *testing.T) {
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	keep := filepath.Join(root, "keep-me.txt")
	_ = os.WriteFile(keep, []byte("user file"), 0o644)
	for _, f := range voiceLocalPackFiles(voicePackSinging) {
		writeSizedFile(t, filepath.Join(root, filepath.FromSlash(f.Rel)), 10)
	}
	st, err := s.deletePack(voicePackSinging)
	if err != nil {
		t.Fatal(err)
	}
	if st.SingingReady || st.SpeakingReady {
		t.Fatalf("after delete must not be ready: %+v", st)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("delete must not touch non-manifest files")
	}
	for _, f := range voiceLocalPackFiles(voicePackSinging) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f.Rel))); !os.IsNotExist(err) {
			t.Fatalf("manifest file not deleted: %s", f.Rel)
		}
	}
	if !strings.Contains(st.LicenseNote, "个人娱乐") {
		t.Fatalf("license note missing: %+v", st)
	}
	if _, err := s.startPackDownload("bogus"); err == nil {
		t.Fatal("bogus pack accepted")
	}
}

// 说话/唱歌异步任务：假 runner 只验任务状态机，不冒充真模型。
func TestVoiceJobSpeakSingFlow(t *testing.T) {
	root := t.TempDir()
	for _, spec := range append(append([]voiceFileSpec{}, voiceSpeakingFiles...), voiceSingingFiles...) {
		p := filepath.Join(root, filepath.FromSlash(spec.Rel))
		if strings.HasSuffix(spec.Rel, ".wav") {
			writeTestWAV(t, p, 24000, 11)
		} else {
			writeSizedFile(t, p, spec.MinBytes+1)
		}
	}
	pyRel := filepath.Join("venv", "bin", "python")
	if _, err := os.Stat(filepath.Join(root, "venv", "Scripts", "python.exe")); err != nil {
		writeSizedFile(t, filepath.Join(root, pyRel), 4096)
		writeSizedFile(t, filepath.Join(root, "venv", "Scripts", "python.exe"), 4096)
	}
	s := newVoiceService(root, &fakeVoiceRunner{})
	job, err := s.startVoiceJob("speak", "你好主人", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job = s.voiceJobStatus()
		if job.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "done" || job.Base64 == "" || job.Size == 0 {
		t.Fatalf("speak job: %+v", job)
	}
	// 唱歌没给干声：任务报错且说明原因，不生成假唱歌。
	if _, err := s.startVoiceJob("sing", "", "", 0); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job = s.voiceJobStatus()
		if job.State != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "error" || !strings.Contains(job.Error, "演唱干声") {
		t.Fatalf("sing without vocal must error honestly: %+v", job)
	}
}

// 大文件分片并行下载 + 分片续传位图。
func TestVoicePackChunkedDownload(t *testing.T) {
	payload := make([]byte, 40*1024*1024+12345)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	sum := sha256.Sum256(payload)
	var ranges atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var start, end int64
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ranges.Add(1)
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	f := voiceLocalPackFile{Rel: "big.bin", URLs: []string{srv.URL},
		Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	var progress int64
	if err := s.downloadPackFile(context.Background(), f, func(n int64) { progress += n }); err != nil {
		t.Fatal(err)
	}
	if ranges.Load() != 3 {
		t.Fatalf("expected 3 chunk range requests, got %d", ranges.Load())
	}
	got, err := os.ReadFile(filepath.Join(root, "big.bin"))
	if err != nil || len(got) != len(payload) || got[len(got)-1] != payload[len(payload)-1] {
		t.Fatalf("chunked content mismatch: %v", err)
	}
	if progress != int64(len(payload)) {
		t.Fatalf("chunked progress: %d", progress)
	}
	if _, err := os.Stat(filepath.Join(root, "big.bin.chunks.json")); !os.IsNotExist(err) {
		t.Fatal("chunk state must be cleaned after success")
	}
}
