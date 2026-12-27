package main

import (
	"context"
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
	"sync/atomic"
	"testing"
	"time"
)

func batch7UpdateManifest(version string, data []byte, baseURL string, delta *onlineDelta) onlineUpdateManifest {
	sum := sha256.Sum256(data)
	name := "yanban-" + version + "-setup.exe"
	m := onlineUpdateManifest{SchemaVersion: 1, Version: version, PublishedAt: "2026-12-27T00:00:00Z"}
	m.Windows.Name = name
	m.Windows.URL = baseURL + "/" + name
	m.Windows.Size = int64(len(data))
	m.Windows.SHA256 = hex.EncodeToString(sum[:])
	m.Windows.Delta = delta
	return m
}

func TestBatch7UpdateResumeRange206AndServerIgnoringRange200(t *testing.T) {
	fixture := []byte(strings.Repeat("yanban-update-fixture-0123456789ABCDEF", 128)) // 4KB+
	sum := sha256.Sum256(fixture)
	sha := hex.EncodeToString(sum[:])
	name := "yanban-1.0.1-setup.exe"

	// 1) Range/206：只补剩余字节并校验 Content-Range。
	var mu sync.Mutex
	var ranges []string
	srv206 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		off := 0
		if rg := r.Header.Get("Range"); rg != "" {
			if strings.HasPrefix(rg, "bytes=") {
				s := strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-")
				if n, e := strconv.Atoi(s); e == nil && n >= 0 && n <= len(fixture) {
					off = n
				}
			}
		}
		if off > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(fixture)-1, len(fixture)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(fixture[off:])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fixture)
	}))
	defer srv206.Close()
	u := newOnlineUpdater(t.TempDir())
	part := filepath.Join(u.updatesDir(), name+".part")
	if e := os.MkdirAll(filepath.Dir(part), 0700); e != nil {
		t.Fatal(e)
	}
	const prefix = 1500
	if e := os.WriteFile(part, fixture[:prefix], 0600); e != nil {
		t.Fatal(e)
	}
	final, e := u.downloadBlob(context.Background(), name, srv206.URL+"/"+name, int64(len(fixture)), sha)
	if e != nil {
		t.Fatal(e)
	}
	if got, _ := os.ReadFile(final); string(got) != string(fixture) {
		t.Fatalf("206 resume content mismatch: got %d bytes", len(got))
	}
	mu.Lock()
	if len(ranges) != 1 || ranges[0] != fmt.Sprintf("bytes=%d-", prefix) {
		t.Fatalf("range header wrong: %v", ranges)
	}
	mu.Unlock()

	// 2) 服务端忽略 Range 返回 200：客户端必须截断旧 .part 并从 0 重下，不拼坏数据。
	var mu2 sync.Mutex
	var sentRange string
	srv200 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu2.Lock()
		sentRange = r.Header.Get("Range")
		mu2.Unlock()
		w.WriteHeader(http.StatusOK) // 忽略 Range
		_, _ = w.Write(fixture)
	}))
	defer srv200.Close()
	u2 := newOnlineUpdater(t.TempDir())
	part2 := filepath.Join(u2.updatesDir(), name+".part")
	if e := os.MkdirAll(filepath.Dir(part2), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(part2, []byte("stale-part-data-that-must-be-discarded"), 0600); e != nil {
		t.Fatal(e)
	}
	final2, e := u2.downloadBlob(context.Background(), name, srv200.URL+"/"+name, int64(len(fixture)), sha)
	if e != nil {
		t.Fatal(e)
	}
	if got, _ := os.ReadFile(final2); string(got) != string(fixture) {
		t.Fatalf("200 fallback content mismatch: len=%d", len(got))
	}
	mu2.Lock()
	if !strings.HasPrefix(sentRange, "bytes=") {
		t.Fatalf("expected client Range header before 200 fallback, got %q", sentRange)
	}
	mu2.Unlock()
	if _, e := os.Stat(part2); !os.IsNotExist(e) {
		t.Fatalf("stale .part should be consumed after 200 fallback: %v", e)
	}
}

func TestBatch7UpdateCancelKeepsPartAndResume206(t *testing.T) {
	fixture := []byte(strings.Repeat("cancellable-update-stream-0123456789abcdef", 1024)) // 40KB
	const chunk = 8192
	manifest := batch7UpdateManifest("1.0.1", fixture, "", nil)
	var mu sync.Mutex
	var ranges []string
	hits := 0
	slowDone := make(chan struct{})
	var slowOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := manifest
			m.Windows.URL = "http://" + r.Host + "/" + m.Windows.Name
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(m)
		case "/" + manifest.Windows.Name:
			rg := r.Header.Get("Range")
			mu.Lock()
			ranges = append(ranges, rg)
			hits++
			n := hits
			mu.Unlock()
			if n == 1 && rg == "" {
				w.Header().Set("Content-Type", "application/octet-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(fixture[:chunk])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				slowOnce.Do(func() { close(slowDone) })
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
				return
			}
			if rg != "" {
				off := 0
				s := strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-")
				if v, e := strconv.Atoi(s); e == nil {
					off = v
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, len(fixture)-1, len(fixture)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(fixture[off:])
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(fixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eco, _, _, _, _, dir := newTestEcosystem(t)
	updater := newOnlineUpdater(dir)
	updater.manifestURL = func() string { return srv.URL + "/manifest.json" }
	updater.currentVer = func() string { return "1.0.0" }
	updater.network = srv.Client()
	updater.executable = func() (string, error) { return filepath.Join(t.TempDir(), "no-delta.exe"), nil }
	eco.updater = updater
	// check → available
	chk := mustEcoAction(t, eco, "update_check", `{}`)
	st := chk["status"].(map[string]any)
	if st["phase"] != "available" {
		t.Fatalf("check status: %v", chk)
	}
	dl := mustEcoAction(t, eco, "update_download", `{}`)
	if dl["triggered"] != true {
		t.Fatalf("download trigger: %v", dl)
	}
	<-slowDone
	part := filepath.Join(dir, "updates", manifest.Windows.Name+".part")
	deadline := time.Now().Add(4 * time.Second)
	var partSize int64
	for {
		if info, e := os.Stat(part); e == nil && info.Size() >= chunk {
			partSize = info.Size()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slow download never wrote initial chunk to .part")
		}
		time.Sleep(15 * time.Millisecond)
	}
	// 下载中状态字段：downloaded/total/speed/resumable。
	view := updateActionView(updater)
	for _, k := range []string{"downloaded", "total", "speed", "resumable", "download_mode", "delta_fallback_reason", "error_code"} {
		if _, ok := view[k]; !ok {
			t.Fatalf("status view missing %q: %v", k, view)
		}
	}
	if view["resumable"] != true {
		t.Fatalf("resumable should be true while partial exists: %v", view)
	}
	cancelResp := mustEcoAction(t, eco, "update_cancel_download", `{}`)
	if cancelResp["cancelled"] != true {
		t.Fatalf("cancel response: %v", cancelResp)
	}
	deadline = time.Now().Add(4 * time.Second)
	for {
		s := updater.status()
		updater.mu.Lock()
		busy := updater.busy
		updater.mu.Unlock()
		if !busy && s.Phase == "available" {
			if s.ErrorCode != "download_cancelled" || !s.Resumable {
				t.Fatalf("cancel status wrong: %+v", s)
			}
			break
		}
		if s.Phase == "failed" || time.Now().After(deadline) {
			t.Fatalf("cancel did not settle to available: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	info, e := os.Stat(part)
	if e != nil || info.Size() < chunk || info.Size() >= int64(len(fixture)) {
		t.Fatalf("partial not preserved after cancel: %v size=%v", e, info)
	}
	if _, e := os.Stat(filepath.Join(dir, "updates", manifest.Windows.Name)); !os.IsNotExist(e) {
		t.Fatalf("cancelled download must not produce final package: %v", e)
	}
	partSizeAfter := info.Size()
	// 二次触发续传：应带 Range 且服务端返回 206，最终通过 SHA-256 校验。
	dl2 := mustEcoAction(t, eco, "update_download", `{}`)
	if dl2["triggered"] != true {
		t.Fatalf("resume download trigger: %v", dl2)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		s := updater.status()
		if s.Phase == "pending_restart" {
			break
		}
		if s.Phase == "failed" || time.Now().After(deadline) {
			t.Fatalf("resume did not reach pending_restart: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	final := filepath.Join(dir, "updates", manifest.Windows.Name)
	got, e := os.ReadFile(final)
	if e != nil || string(got) != string(fixture) {
		t.Fatalf("resumed file mismatch: %v len=%d", e, len(got))
	}
	s := updater.status()
	if s.Resumable || s.Speed != 0 || s.Downloaded != int64(len(fixture)) {
		t.Fatalf("final status fields wrong: %+v", s)
	}
	if _, e := os.Stat(part); !os.IsNotExist(e) {
		t.Fatalf(".part should be renamed away after success: %v", e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ranges) < 2 {
		t.Fatalf("expected two upstream requests, got %v", ranges)
	}
	wantRange := fmt.Sprintf("bytes=%d-", partSizeAfter)
	if ranges[1] != wantRange {
		t.Fatalf("resume did not send expected Range %q, got %q (partSize=%d)", wantRange, ranges[1], partSize)
	}
	t.Logf("cancel_resume part_size=%d range=%s hits=%d", partSizeAfter, ranges[1], len(ranges))
}

func TestBatch7UpdateHashMismatchQuarantinesBadAndNotPending(t *testing.T) {
	expected := []byte(strings.Repeat("expected-good-package-", 8))
	bad := []byte(strings.Repeat("tampered-bad-package-X", 8)) // same length
	manifest := batch7UpdateManifest("1.0.1", expected, "", nil)
	var setupHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := manifest
			m.Windows.URL = "http://" + r.Host + "/" + m.Windows.Name
			_ = json.NewEncoder(w).Encode(m)
		default:
			atomic.AddInt32(&setupHits, 1)
			_, _ = w.Write(bad)
		}
	}))
	defer srv.Close()
	eco, _, _, _, _, dir := newTestEcosystem(t)
	u := newOnlineUpdater(dir)
	u.manifestURL = func() string { return srv.URL + "/manifest.json" }
	u.currentVer = func() string { return "1.0.0" }
	u.network = srv.Client()
	u.executable = func() (string, error) { return filepath.Join(dir, "no.exe"), nil }
	eco.updater = u
	mustEcoAction(t, eco, "update_check", `{}`)
	dl := mustEcoAction(t, eco, "update_download", `{}`)
	if dl["triggered"] != true {
		t.Fatalf("trigger: %v", dl)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := u.status()
		if s.Phase == "failed" {
			if s.ErrorCode != "checksum_mismatch" || s.ErrorKind != "checksum_mismatch" {
				t.Fatalf("hash mismatch error code wrong: %+v", s)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("hash mismatch did not fail: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if atomic.LoadInt32(&setupHits) != 1 {
		t.Fatalf("expected one download hit, got %d", setupHits)
	}
	updates := filepath.Join(dir, "updates")
	entries, _ := os.ReadDir(updates)
	var badFiles []string
	for _, ent := range entries {
		if strings.Contains(ent.Name(), ".bad-") {
			badFiles = append(badFiles, ent.Name())
		}
		if ent.Name() == manifest.Windows.Name || strings.HasSuffix(ent.Name(), ".part") {
			t.Fatalf("hash mismatch left package/part in updates dir: %s", ent.Name())
		}
	}
	if len(badFiles) != 1 || !strings.Contains(badFiles[0], manifest.Windows.Name+".bad-") {
		t.Fatalf("expected one .bad-<timestamp> quarantine file, got %v", badFiles)
	}
	if data, _ := os.ReadFile(filepath.Join(updates, badFiles[0])); string(data) != string(bad) {
		t.Fatalf("quarantined bad file content mismatch")
	}
	u.mu.Lock()
	phase, setup := u.phase, u.setupPath
	u.mu.Unlock()
	if phase == "pending_restart" || setup != "" {
		t.Fatalf("hash mismatch entered pending state: phase=%s setup=%q", phase, setup)
	}
}

func TestBatch7UpdateDiskPreflightAndConcurrentTriggerMutex(t *testing.T) {
	fixture := []byte(strings.Repeat("concurrent-download-", 2048))
	manifest := batch7UpdateManifest("1.0.1", fixture, "", nil)
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := manifest
			m.Windows.URL = "http://" + r.Host + "/" + m.Windows.Name
			_ = json.NewEncoder(w).Encode(m)
		default:
			atomic.AddInt32(&hits, 1)
			time.Sleep(120 * time.Millisecond)
			_, _ = w.Write(fixture)
		}
	}))
	defer srv.Close()

	// 磁盘空间不足预检：明确报错，不发下载请求，不产生 .part。
	eco0, _, _, _, _, dir0 := newTestEcosystem(t)
	u0 := newOnlineUpdater(dir0)
	u0.manifestURL = func() string { return srv.URL + "/manifest.json" }
	u0.currentVer = func() string { return "1.0.0" }
	u0.network = srv.Client()
	u0.freeSpace = func(string) (int64, error) { return 1024, nil }
	u0.executable = func() (string, error) { return filepath.Join(dir0, "no.exe"), nil }
	eco0.updater = u0
	mustEcoAction(t, eco0, "update_check", `{}`)
	_, e := ecoAction(t, eco0, "update_download", `{}`)
	// 启动是异步的：错误体现在状态里；等待 failed 或直接检查错误文本。
	deadline := time.Now().Add(2 * time.Second)
	for {
		s := u0.status()
		if s.Phase == "failed" {
			if s.ErrorCode != "disk_space_insufficient" || !strings.Contains(s.Error, "空间不足") {
				t.Fatalf("disk preflight error wrong: %+v", s)
			}
			break
		}
		if time.Now().After(deadline) {
			if e != nil && strings.Contains(e.Error(), "空间") {
				break
			}
			t.Fatalf("disk preflight did not fail truthfully: %+v err=%v", s, e)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("disk preflight should stop before HTTP request, hits=%d", hits)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir0, "updates")); len(entries) > 0 {
		for _, ent := range entries {
			if strings.HasSuffix(ent.Name(), ".part") || ent.Name() == manifest.Windows.Name {
				t.Fatalf("disk preflight left download files: %s", ent.Name())
			}
		}
	}

	// 并发重复触发：两个 action 同时调用，只发起一次上游下载，最终一次成功落盘。
	eco, _, _, _, _, dir := newTestEcosystem(t)
	u := newOnlineUpdater(dir)
	u.manifestURL = func() string { return srv.URL + "/manifest.json" }
	u.currentVer = func() string { return "1.0.0" }
	u.network = srv.Client()
	u.executable = func() (string, error) { return filepath.Join(dir, "no.exe"), nil }
	eco.updater = u
	mustEcoAction(t, eco, "update_check", `{}`)
	var wg sync.WaitGroup
	type res struct {
		v   any
		err error
	}
	ch := make(chan res, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			v, er := ecoAction(t, eco, "update_download", `{}`)
			ch <- res{v, er}
		}()
	}
	close(start)
	wg.Wait()
	close(ch)
	var triggeredTrue, merged int
	for r := range ch {
		if r.err != nil {
			continue
		}
		m, _ := r.v.(map[string]any)
		if m == nil {
			continue
		}
		if m["triggered"] == true {
			triggeredTrue++
		}
		if m["already_downloading"] == true || m["already_downloaded"] == true {
			merged++
		}
	}
	if triggeredTrue != 1 {
		t.Fatalf("expected exactly one triggered download, got %d (merged=%d)", triggeredTrue, merged)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		s := u.status()
		if s.Phase == "pending_restart" {
			break
		}
		if s.Phase == "failed" || time.Now().After(deadline) {
			t.Fatalf("concurrent download did not complete once: %+v", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("concurrent triggers downloaded %d times, expected 1", got)
	}
}

func TestBatch7UpdateDeltaPlanFallbackDecisionNoNetwork(t *testing.T) {
	exeBytes := []byte("installed-exe-version-1.0.0")
	exeSum := sha256.Sum256(exeBytes)
	exePath := filepath.Join(t.TempDir(), "yanban-desktop.exe")
	if e := os.WriteFile(exePath, exeBytes, 0600); e != nil {
		t.Fatal(e)
	}
	full := []byte(strings.Repeat("full-package-do-not-download-", 8))
	m := batch7UpdateManifest("1.0.1", full, "http://127.0.0.1:1", nil)
	// 1) 无 delta → full
	u := newOnlineUpdater(t.TempDir())
	u.currentVer = func() string { return "1.0.0" }
	u.executable = func() (string, error) { return exePath, nil }
	if mode, reason := u.planUpdateDownload(m); mode != "full" || !strings.Contains(reason, "未提供差分") {
		t.Fatalf("no delta plan wrong: %s %s", mode, reason)
	}
	// 2) 基线版本不匹配 → full
	m.Windows.Delta = &onlineDelta{FromVersion: "0.9.0", Name: "yanban-0.9.0-to-1.0.1.delta", URL: "http://127.0.0.1:1/d", Size: 10, SHA256: strings.Repeat("a", 64), BaseSHA256: strings.Repeat("b", 64), TargetSize: 10, TargetSHA256: strings.Repeat("c", 64)}
	if mode, reason := u.planUpdateDownload(m); mode != "full" || !strings.Contains(reason, "版本不匹配") {
		t.Fatalf("from-version fallback wrong: %s %s", mode, reason)
	}
	// 3) 基线哈希不匹配 → full；仍无任何网络调用
	m.Windows.Delta.FromVersion = "1.0.0"
	if mode, reason := u.planUpdateDownload(m); mode != "full" || !strings.Contains(reason, "哈希") {
		t.Fatalf("hash fallback wrong: %s %s", mode, reason)
	}
	// 4) 基线哈希匹配 → delta 判定
	m.Windows.Delta.BaseSHA256 = hex.EncodeToString(exeSum[:])
	if mode, reason := u.planUpdateDownload(m); mode != "delta" || reason != "" {
		t.Fatalf("delta plan wrong: %s %s", mode, reason)
	}
	// plan 只判定，不读网络：URL 是不可达端口，验证不会返回网络错误（plan 本身无 error）。
	if _, e := os.Stat(exePath); e != nil {
		t.Fatal(e)
	}
}
