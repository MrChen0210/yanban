package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func batch9ZstdPatch(t *testing.T, oldBytes, newBytes []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc, e := zstd.NewWriter(&buf, zstd.WithEncoderDictRaw(0, oldBytes))
	if e != nil {
		t.Fatal(e)
	}
	if _, e := enc.Write(newBytes); e != nil {
		t.Fatal(e)
	}
	if e := enc.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func batch9WaitUpdatePhase(t *testing.T, u *onlineUpdater, want string, timeout time.Duration) onlineUpdateStatus {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := u.status()
		if st.Phase == want {
			return st
		}
		if st.Phase == "failed" || time.Now().After(deadline) {
			t.Fatalf("update did not reach %s: %+v", want, st)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func batch9SetupUpdater(t *testing.T, srv *httptest.Server, oldExe []byte) (*ecosystemService, *onlineUpdater, string, string) {
	t.Helper()
	eco, _, _, _, _, dir := newTestEcosystem(t)
	up := newOnlineUpdater(dir)
	up.manifestURL = func() string { return srv.URL + "/manifest.json" }
	up.currentVer = func() string { return "1.0.0" }
	up.network = srv.Client()
	oldPath := filepath.Join(t.TempDir(), "installed.exe")
	if e := os.WriteFile(oldPath, oldExe, 0600); e != nil {
		t.Fatal(e)
	}
	up.executable = func() (string, error) { return oldPath, nil }
	eco.updater = up
	return eco, up, oldPath, dir
}

func TestBatch9UpdateDeltaApplyResumeAndFallbackSafety(t *testing.T) {
	oldBytes := []byte(strings.Repeat("YANBAN-OLD-EXE-BLOCK-0123456789-", 1024))
	newBytes := append(append([]byte{}, oldBytes[:12000]...), []byte("NEW-VERSION-PAYLOAD-3.0.0-UNIQUE-TAIL")...)
	newBytes = append(newBytes, oldBytes[12000:]...)
	fullSetup := []byte(strings.Repeat("FULL-SETUP-PAYLOAD-", 4096))
	patch := batch9ZstdPatch(t, oldBytes, newBytes)
	if len(patch) >= len(fullSetup) {
		t.Fatalf("test fixture patch too large: patch=%d full=%d", len(patch), len(fullSetup))
	}
	oldSha := sha256.Sum256(oldBytes)
	newSha := sha256.Sum256(newBytes)
	patchSha := sha256.Sum256(patch)

	makeManifest := func(delta *onlineDelta) onlineUpdateManifest {
		m := batch7UpdateManifest("1.0.1", fullSetup, "", delta)
		m.Windows.URL = "" // filled per server below
		return m
	}
	// 1) 差分成功：预置补丁 .part 前缀 → Range 206 续传；打补丁到新主程序；旧 exe 不变；不下载全量。
	{
		delta := &onlineDelta{
			FromVersion: "1.0.0", BaseSHA256: hex.EncodeToString(oldSha[:]),
			Name: "yanban-1.0.0-to-1.0.1.delta", Size: int64(len(patch)), SHA256: hex.EncodeToString(patchSha[:]),
			TargetSize: int64(len(newBytes)), TargetSHA256: hex.EncodeToString(newSha[:]),
		}
		manifest := makeManifest(delta)
		var srv *httptest.Server
		assets := map[string][]byte{}
		// 先构造占位 server 地址再填 URL：用闭包动态读取请求 Host。
		var rangeHits []string
		var mu sync.Mutex
		hits := map[string]int{}
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/manifest.json":
				mm := manifest
				mm.Windows.URL = "http://" + r.Host + "/" + mm.Windows.Name
				mm.Windows.Delta.URL = "http://" + r.Host + "/" + mm.Windows.Delta.Name
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(mm)
			default:
				data, ok := assets[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				mu.Lock()
				hits[r.URL.Path]++
				if rg := r.Header.Get("Range"); rg != "" {
					rangeHits = append(rangeHits, rg)
				}
				mu.Unlock()
				off := 0
				if rg := r.Header.Get("Range"); strings.HasPrefix(rg, "bytes=") {
					s := strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-")
					if n, e := strconv.Atoi(s); e == nil && n >= 0 && n <= len(data) {
						off = n
					}
				}
				if off > 0 {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(data)-1, len(data)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(data[off:])
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(data)
			}
		}))
		defer srv.Close()
		assets["/"+manifest.Windows.Name] = fullSetup
		assets["/"+delta.Name] = patch
		eco, up, oldPath, dir := batch9SetupUpdater(t, srv, oldBytes)
		// 预置补丁 .part 的前半段：验证下载差分补丁也走 Range 断点续传。
		part := filepath.Join(up.updatesDir(), delta.Name+".part")
		if e := os.MkdirAll(filepath.Dir(part), 0700); e != nil {
			t.Fatal(e)
		}
		prefix := len(patch) / 2
		if prefix < 1 {
			prefix = 1
		}
		if e := os.WriteFile(part, patch[:prefix], 0600); e != nil {
			t.Fatal(e)
		}
		if w := mustEcoAction(t, eco, "update_check", `{}`); w["status"].(map[string]any)["phase"] != "available" {
			t.Fatalf("check: %v", w)
		}
		if dl := mustEcoAction(t, eco, "update_download", `{}`); dl["triggered"] != true {
			t.Fatalf("download trigger: %v", dl)
		}
		st := batch9WaitUpdatePhase(t, up, "pending_restart", 5*time.Second)
		if st.DownloadMode != "delta" || st.DeltaFallback != "" || st.ErrorCode != "" {
			t.Fatalf("delta success status wrong: %+v", st)
		}
		target := filepath.Join(dir, "updates", "yanban-desktop-1.0.1.exe")
		got, e := os.ReadFile(target)
		if e != nil || !bytes.Equal(got, newBytes) {
			t.Fatalf("delta target content wrong: err=%v len=%d want=%d", e, len(got), len(newBytes))
		}
		if oldNow, _ := os.ReadFile(oldPath); !bytes.Equal(oldNow, oldBytes) {
			t.Fatalf("installed exe was modified during sandbox delta test")
		}
		mu.Lock()
		fullHits := hits["/"+manifest.Windows.Name]
		deltaHits := hits["/"+delta.Name]
		rangeCopy := append([]string{}, rangeHits...)
		mu.Unlock()
		if fullHits != 0 || deltaHits != 1 || len(rangeCopy) != 1 || rangeCopy[0] != fmt.Sprintf("bytes=%d-", prefix) {
			t.Fatalf("delta resume/full request wrong: deltaHits=%d fullHits=%d ranges=%v", deltaHits, fullHits, rangeCopy)
		}
	}

	// 2) 基线哈希不符：不请求差分补丁，直接回退全量并标注原因；旧 exe 不变。
	{
		delta := &onlineDelta{
			FromVersion: "1.0.0", BaseSHA256: strings.Repeat("0", 64),
			Name: "yanban-1.0.0-to-1.0.1.delta", Size: int64(len(patch)), SHA256: hex.EncodeToString(patchSha[:]),
			TargetSize: int64(len(newBytes)), TargetSHA256: hex.EncodeToString(newSha[:]),
		}
		manifest := batch7UpdateManifest("1.0.1", fullSetup, "", delta)
		var srv *httptest.Server
		var deltaHits, fullHits int
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/manifest.json":
				mm := manifest
				mm.Windows.URL = "http://" + r.Host + "/" + mm.Windows.Name
				mm.Windows.Delta.URL = "http://" + r.Host + "/" + mm.Windows.Delta.Name
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(mm)
			case "/" + delta.Name:
				deltaHits++
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(patch)
			case "/" + manifest.Windows.Name:
				fullHits++
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(fullSetup)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		eco, up, oldPath, dir := batch9SetupUpdater(t, srv, oldBytes)
		_ = mustEcoAction(t, eco, "update_check", `{}`)
		_ = mustEcoAction(t, eco, "update_download", `{}`)
		st := batch9WaitUpdatePhase(t, up, "pending_restart", 5*time.Second)
		if st.DownloadMode != "full" || !strings.Contains(st.DeltaFallback, "回退全量") || deltaHits != 0 || fullHits != 1 || st.ErrorCode != "" {
			t.Fatalf("baseline mismatch fallback status wrong: %+v deltaHits=%d fullHits=%d", st, deltaHits, fullHits)
		}
		fullPath := filepath.Join(dir, "updates", manifest.Windows.Name)
		if got, e := os.ReadFile(fullPath); e != nil || !bytes.Equal(got, fullSetup) {
			t.Fatalf("full fallback setup missing/wrong: %v len=%d", e, len(got))
		}
		if _, e := os.Stat(filepath.Join(dir, "updates", "yanban-desktop-1.0.1.exe")); !os.IsNotExist(e) {
			t.Fatalf("baseline mismatch should not create delta target: %v", e)
		}
		if oldNow, _ := os.ReadFile(oldPath); !bytes.Equal(oldNow, oldBytes) {
			t.Fatalf("installed exe changed on baseline mismatch")
		}
	}

	// 3) 补丁损坏（哈希自洽但 zstd 解码失败）：明确回退全量、旧 exe 不变、不写坏目标文件。
	{
		corruptPatch := []byte("this-is-not-a-valid-zstd-delta-payload")
		csum := sha256.Sum256(corruptPatch)
		delta := &onlineDelta{
			FromVersion: "1.0.0", BaseSHA256: hex.EncodeToString(oldSha[:]),
			Name: "yanban-1.0.0-to-1.0.1.delta", Size: int64(len(corruptPatch)), SHA256: hex.EncodeToString(csum[:]),
			TargetSize: int64(len(newBytes)), TargetSHA256: hex.EncodeToString(newSha[:]),
		}
		manifest := batch7UpdateManifest("1.0.1", fullSetup, "", delta)
		var srv *httptest.Server
		var deltaHits, fullHits int
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/manifest.json":
				mm := manifest
				mm.Windows.URL = "http://" + r.Host + "/" + mm.Windows.Name
				mm.Windows.Delta.URL = "http://" + r.Host + "/" + mm.Windows.Delta.Name
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(mm)
			case "/" + delta.Name:
				deltaHits++
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(corruptPatch)
			case "/" + manifest.Windows.Name:
				fullHits++
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(fullSetup)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		eco, up, oldPath, dir := batch9SetupUpdater(t, srv, oldBytes)
		_ = mustEcoAction(t, eco, "update_check", `{}`)
		_ = mustEcoAction(t, eco, "update_download", `{}`)
		st := batch9WaitUpdatePhase(t, up, "pending_restart", 5*time.Second)
		if st.DownloadMode != "full" || !strings.Contains(st.DeltaFallback, "回退全量") || deltaHits != 1 || fullHits != 1 {
			t.Fatalf("corrupt patch fallback wrong: status=%+v deltaHits=%d fullHits=%d", st, deltaHits, fullHits)
		}
		if _, e := os.Stat(filepath.Join(dir, "updates", "yanban-desktop-1.0.1.exe")); !os.IsNotExist(e) {
			t.Fatalf("corrupt patch wrote delta target: %v", e)
		}
		if got, e := os.ReadFile(filepath.Join(dir, "updates", manifest.Windows.Name)); e != nil || !bytes.Equal(got, fullSetup) {
			t.Fatalf("full setup not downloaded after corrupt patch: %v", e)
		}
		if oldNow, _ := os.ReadFile(oldPath); !bytes.Equal(oldNow, oldBytes) {
			t.Fatalf("installed exe changed on corrupt patch")
		}
	}

	// 4) 差分补丁下载哈希不符：隔离为 .bad-*，回退全量成功；不安装坏补丁。
	{
		badPatch := bytes.Repeat([]byte("T"), len(patch))
		delta := &onlineDelta{
			FromVersion: "1.0.0", BaseSHA256: hex.EncodeToString(oldSha[:]),
			Name: "yanban-1.0.0-to-1.0.1.delta", Size: int64(len(patch)), SHA256: hex.EncodeToString(patchSha[:]),
			TargetSize: int64(len(newBytes)), TargetSHA256: hex.EncodeToString(newSha[:]),
		}
		manifest := batch7UpdateManifest("1.0.1", fullSetup, "", delta)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/manifest.json":
				mm := manifest
				mm.Windows.URL = "http://" + r.Host + "/" + mm.Windows.Name
				mm.Windows.Delta.URL = "http://" + r.Host + "/" + mm.Windows.Delta.Name
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(mm)
			case "/" + delta.Name:
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(badPatch)
			case "/" + manifest.Windows.Name:
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(fullSetup)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		eco, up, oldPath, dir := batch9SetupUpdater(t, srv, oldBytes)
		_ = mustEcoAction(t, eco, "update_check", `{}`)
		_ = mustEcoAction(t, eco, "update_download", `{}`)
		st := batch9WaitUpdatePhase(t, up, "pending_restart", 5*time.Second)
		if st.DownloadMode != "full" || !strings.Contains(st.DeltaFallback, "回退全量") {
			t.Fatalf("patch checksum fallback wrong: %+v", st)
		}
		badMatches, _ := filepath.Glob(filepath.Join(dir, "updates", delta.Name+".bad-*"))
		if len(badMatches) == 0 {
			t.Fatalf("hash-mismatched delta patch not quarantined as .bad-*")
		}
		if got, e := os.ReadFile(filepath.Join(dir, "updates", manifest.Windows.Name)); e != nil || !bytes.Equal(got, fullSetup) {
			t.Fatalf("full setup not downloaded after patch checksum mismatch: %v", e)
		}
		if oldNow, _ := os.ReadFile(oldPath); !bytes.Equal(oldNow, oldBytes) {
			t.Fatalf("installed exe changed on patch checksum mismatch")
		}
	}
}
