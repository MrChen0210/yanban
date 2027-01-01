package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func batch10VoicePayload() []byte {
	return []byte(strings.Repeat("yanban-voice-resume-fixture-0123456789ABCDEF", 800))
}

func batch10WaitPackTerminal(t *testing.T, s *voiceService, pack string, timeout time.Duration) voicePackState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last voicePackState
	for time.Now().Before(deadline) {
		last = s.packState(pack)
		if last.State == voicePackStateAvailable || last.State == voicePackStateCorrupt ||
			(last.State == voicePackStateNotDownloaded && last.ErrorCode != "" && last.ErrorCode != "pack_not_downloaded") {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("voice pack did not reach terminal state, last=%+v", last)
	return last
}

func batch10WaitPackActive(t *testing.T, s *voiceService, pack string, timeout time.Duration, cond func(voicePackState) bool) voicePackState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last voicePackState
	for time.Now().Before(deadline) {
		last = s.packState(pack)
		if cond(last) {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("voice pack active condition not met, last=%+v", last)
	return last
}

func batch10VoiceSpecs(s *voiceService) {
	s.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	s.freeSpace = func(string) (int64, error) { return 1 << 30, nil }
}

func TestBatch10VoicePackResumeRange206AndServerIgnoringRange(t *testing.T) {
	payload := batch10VoicePayload()
	half := len(payload) / 2

	// 1) Range 206 断点续传：第一次无 Range 写一半断开 -> 残片保留；第二次带 Range 只补缺失段。
	allowFinish := make(chan struct{})
	resumedSignal := make(chan struct{}, 1)
	var resumedMu sync.Mutex
	var serverGotRange string
	var hits, rangeHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "resume-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			n := atomic.AddInt32(&hits, 1)
			rng := strings.TrimSpace(r.Header.Get("Range"))
			if rng != "" {
				atomic.AddInt32(&rangeHits, 1)
				resumedMu.Lock()
				serverGotRange = rng
				resumedMu.Unlock()
			}
			if n == 1 && rng == "" {
				hj, ok := w.(http.Hijacker)
				if !ok {
					http.Error(w, "no hijack", 500)
					return
				}
				conn, buf, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(payload))
				_, _ = buf.Write(payload[:half])
				_ = buf.Flush()
				_ = conn.Close()
				return
			}
			wantRange := fmt.Sprintf("bytes=%d-", half)
			if rng != wantRange {
				http.Error(w, "unexpected range "+rng, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(payload)-1, len(payload)))
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)-half))
			w.WriteHeader(http.StatusPartialContent)
			fl, _ := w.(http.Flusher)
			if fl != nil {
				fl.Flush()
			}
			select {
			case resumedSignal <- struct{}{}:
			default:
			}
			<-allowFinish
			_, _ = w.Write(payload[half:])
		default:
			http.NotFound(w, r)
		}
	}))
	_ = serverGotRange
	defer srv.Close()

	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	batch10VoiceSpecs(s)
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start first interrupted download: %v", err)
	}
	interrupted := batch10WaitPackTerminal(t, s, "speaking", 5*time.Second)
	if interrupted.State != voicePackStateNotDownloaded || interrupted.ErrorCode != "download_interrupted" ||
		!interrupted.Resumable || interrupted.PartialBytes != int64(half) {
		t.Fatalf("interrupted state contract wrong: %+v", interrupted)
	}
	partPath := filepath.Join(root, ".voice-download", "speaking", "model.bin.part")
	if fi, err := os.Stat(partPath); err != nil || fi.Size() != int64(half) {
		t.Fatalf("partial .part not retained: fi=%v err=%v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(root, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("interrupted download must not enable target")
	}

	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start resumed download: %v", err)
	}
	select {
	case <-resumedSignal:
	case <-time.After(5 * time.Second):
		t.Fatal("second download did not send Range request")
	}
	active := batch10WaitPackActive(t, s, "speaking", 3*time.Second, func(st voicePackState) bool {
		return st.State == voicePackStateDownloading && st.ResumeMode == "range_206" && st.ResumedBytes == int64(half)
	})
	if active.TotalBytes != int64(len(payload)) || active.DownloadedBytes < int64(half) || !active.Resumable || active.PartialBytes != int64(half) {
		t.Fatalf("resumed active fields wrong: %+v", active)
	}
	resumedMu.Lock()
	rng := serverGotRange
	resumedMu.Unlock()
	if rng != fmt.Sprintf("bytes=%d-", half) {
		t.Fatalf("server did not receive expected Range header: %q", rng)
	}
	if _, err := os.Stat(filepath.Join(root, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("target must not exist before verify completes")
	}
	close(allowFinish)
	avail := batch9WaitPackState(t, s, "speaking", voicePackStateAvailable, 5*time.Second)
	if !avail.Ready || avail.VerifiedFiles != 1 {
		t.Fatalf("resumed pack not available: %+v", avail)
	}
	got, _ := os.ReadFile(filepath.Join(root, "model.bin"))
	if string(got) != string(payload) {
		t.Fatalf("resumed target bytes mismatch: len=%d", len(got))
	}
	waitVoicePathGone(t, filepath.Join(root, ".voice-download", "speaking"), "temp partial dir not cleaned after success")
	if atomic.LoadInt32(&hits) != 2 || atomic.LoadInt32(&rangeHits) != 1 {
		t.Fatalf("unexpected server hits=%d rangeHits=%d", atomic.LoadInt32(&hits), atomic.LoadInt32(&rangeHits))
	}

	// 2) 服务器忽略 Range 返回 200：如实全量重下并标注 full_200_no_range。
	payload2 := payload
	half2 := len(payload2) / 2
	allow200 := make(chan struct{})
	signal200 := make(chan struct{}, 1)
	var hits2, rangeHits2 int32
	var gotRange2 string
	var mu2 sync.Mutex
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "resume-ignore-range",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload2)), SHA256: batch9SHA256(payload2), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			n := atomic.AddInt32(&hits2, 1)
			rng := strings.TrimSpace(r.Header.Get("Range"))
			if rng != "" {
				atomic.AddInt32(&rangeHits2, 1)
				mu2.Lock()
				gotRange2 = rng
				mu2.Unlock()
			}
			if n == 1 && rng == "" {
				hj, ok := w.(http.Hijacker)
				if !ok {
					http.Error(w, "no hijack", 500)
					return
				}
				conn, buf, err := hj.Hijack()
				if err != nil {
					return
				}
				_, _ = fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(payload2))
				_, _ = buf.Write(payload2[:half2])
				_ = buf.Flush()
				_ = conn.Close()
				return
			}
			// 忽略 Range，直接返回 200 全量。
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload2)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload2[:1024])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case signal200 <- struct{}{}:
			default:
			}
			<-allow200
			_, _ = w.Write(payload2[1024:])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv2.Close()
	root2 := t.TempDir()
	s2 := newVoiceService(root2, &fakeVoiceRunner{})
	batch10VoiceSpecs(s2)
	if _, err := s2.StartPackDownload("speaking", srv2.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start first interrupted download #2: %v", err)
	}
	inter2 := batch10WaitPackTerminal(t, s2, "speaking", 5*time.Second)
	if inter2.ErrorCode != "download_interrupted" || inter2.PartialBytes != int64(half2) || !inter2.Resumable {
		t.Fatalf("interrupted #2 state wrong: %+v", inter2)
	}
	if _, err := s2.StartPackDownload("speaking", srv2.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start retry #2: %v", err)
	}
	select {
	case <-signal200:
	case <-time.After(5 * time.Second):
		t.Fatal("retry #2 did not receive 200 full response")
	}
	active2 := batch10WaitPackActive(t, s2, "speaking", 3*time.Second, func(st voicePackState) bool {
		return st.State == voicePackStateDownloading && st.ResumeMode == "full_200_no_range"
	})
	if active2.ResumedBytes != 0 {
		t.Fatalf("full 200 restart must reset resumed_bytes: %+v", active2)
	}
	if active2.DownloadedBytes >= int64(half2) {
		t.Fatalf("full 200 restart should reset progress to newly downloaded bytes, got %+v", active2)
	}
	mu2.Lock()
	rng2 := gotRange2
	mu2.Unlock()
	if rng2 != fmt.Sprintf("bytes=%d-", half2) || atomic.LoadInt32(&rangeHits2) != 1 {
		t.Fatalf("retry #2 should send Range header once: got %q hits=%d", rng2, atomic.LoadInt32(&rangeHits2))
	}
	close(allow200)
	avail2 := batch9WaitPackState(t, s2, "speaking", voicePackStateAvailable, 5*time.Second)
	if !avail2.Ready {
		t.Fatalf("retry #2 pack not available: %+v", avail2)
	}
	got2, _ := os.ReadFile(filepath.Join(root2, "model.bin"))
	if string(got2) != string(payload2) {
		t.Fatalf("full 200 redownload bytes mismatch: len=%d", len(got2))
	}
}

func TestBatch10VoicePackConcurrentBusyAndCancelQuarantine(t *testing.T) {
	payload := batch10VoicePayload()
	// 1) 并发同包 pack_busy：下载阻塞期间第二次启动被明确拒绝，且仅一个下载任务。
	release := make(chan struct{})
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "busy-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			atomic.AddInt32(&hits, 1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			<-release
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	batch10VoiceSpecs(s)
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start busy pack: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt32(&hits) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	st2, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second)
	var ve *voiceStateError
	if err == nil || !errors.As(err, &ve) || ve.Code != "pack_busy" || ve.NextAction != "pack_status" || st2.State != voicePackStateDownloading {
		t.Fatalf("concurrent start contract wrong: st=%+v err=%v", st2, err)
	}
	close(release)
	avail := batch9WaitPackState(t, s, "speaking", voicePackStateAvailable, 5*time.Second)
	if !avail.Ready || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("busy pack result wrong: %+v hits=%d", avail, atomic.LoadInt32(&hits))
	}

	// 2) 取消后残片隔离清理：已写入一半时取消 -> not_downloaded + download_canceled + 残片进隔离区 + 下载目录清空。
	half := len(payload) / 2
	var cancelHits int32
	block := make(chan struct{})
	srvCancel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "cancel-partial-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			atomic.AddInt32(&cancelHits, 1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload[:half])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-block:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvCancel.Close()
	defer close(block)
	rootC := t.TempDir()
	sC := newVoiceService(rootC, &fakeVoiceRunner{})
	batch10VoiceSpecs(sC)
	if _, err := sC.StartPackDownload("speaking", srvCancel.URL+"/manifest.json", "", 30*time.Second); err != nil {
		t.Fatalf("start cancel-partial download: %v", err)
	}
	partPath := filepath.Join(rootC, ".voice-download", "speaking", "model.bin.part")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(partPath); err == nil && fi.Size() >= int64(half) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fi, err := os.Stat(partPath); err != nil || fi.Size() < int64(half) {
		t.Fatalf("partial was not written before cancel: fi=%v err=%v", fi, err)
	}
	_ = batch10WaitPackActive(t, sC, "speaking", 3*time.Second, func(st voicePackState) bool {
		return st.State == voicePackStateDownloading && st.PartialBytes >= int64(half)
	})
	canceled, err := sC.CancelPackDownload("speaking")
	if err != nil {
		t.Fatalf("CancelPackDownload: %v", err)
	}
	if canceled.State != voicePackStateNotDownloaded || canceled.ErrorCode != "download_canceled" ||
		canceled.Resumable || canceled.PartialBytes != 0 || canceled.Ready || canceled.NextAction != "download_pack" || canceled.NextStep == "" {
		t.Fatalf("cancel state contract wrong: %+v", canceled)
	}
	if _, err := os.Stat(filepath.Join(rootC, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("canceled pack must not enable model.bin")
	}
	waitVoicePathGone(t, filepath.Join(rootC, ".voice-download", "speaking"), "canceled partial download dir not cleaned")
	if len(canceled.Quarantined) == 0 {
		t.Fatalf("canceled partial must be quarantined: %+v", canceled)
	}
	qFile := filepath.Join(rootC, filepath.FromSlash(canceled.Quarantined[0]))
	if fi, err := os.Stat(qFile); err != nil || fi.Size() < int64(half) {
		t.Fatalf("quarantined partial missing/short: %s fi=%v err=%v", qFile, fi, err)
	}
	if atomic.LoadInt32(&cancelHits) != 1 {
		t.Fatalf("cancel scenario hit count wrong: %d", cancelHits)
	}

	// 3) 磁盘空间不足预检：明确 disk_full，不发起下载请求、不落目标文件、状态可查。
	var diskHits int32
	srvDisk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "disk-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			atomic.AddInt32(&diskHits, 1)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvDisk.Close()
	rootD := t.TempDir()
	sD := newVoiceService(rootD, &fakeVoiceRunner{})
	sD.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	sD.freeSpace = func(string) (int64, error) { return 1024, nil }
	stD, errD := sD.StartPackDownload("speaking", srvDisk.URL+"/manifest.json", "", 10*time.Second)
	var veD *voiceStateError
	if errD == nil || !errors.As(errD, &veD) || veD.Code != "disk_full" || veD.NextAction != "free_disk_space" || veD.NextStep == "" {
		t.Fatalf("disk_full error contract wrong: err=%v st=%+v", errD, stD)
	}
	if stD.State != voicePackStateNotDownloaded || stD.ErrorCode != "disk_full" || stD.Resumable || stD.PartialBytes != 0 || stD.Ready {
		t.Fatalf("disk_full start state wrong: %+v", stD)
	}
	time.Sleep(100 * time.Millisecond)
	if atomic.LoadInt32(&diskHits) != 0 {
		t.Fatalf("disk_full precheck must not issue file requests: hits=%d", diskHits)
	}
	if _, err := os.Stat(filepath.Join(rootD, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("disk_full must not create target file")
	}
	statusD := sD.packState("speaking")
	if statusD.ErrorCode != "disk_full" || statusD.NextAction != "free_disk_space" || statusD.Resumable {
		t.Fatalf("disk_full status not persisted: %+v", statusD)
	}
	// 空间恢复后可正常下载。
	sD.freeSpace = func(string) (int64, error) { return 1 << 30, nil }
	if _, err := sD.StartPackDownload("speaking", srvDisk.URL+"/manifest.json", "", 10*time.Second); err != nil {
		t.Fatalf("start after disk freed: %v", err)
	}
	availD := batch9WaitPackState(t, sD, "speaking", voicePackStateAvailable, 5*time.Second)
	if !availD.Ready || atomic.LoadInt32(&diskHits) != 1 {
		t.Fatalf("download after disk freed failed: %+v hits=%d", availD, atomic.LoadInt32(&diskHits))
	}
	_ = context.Background
	_ = io.EOF
}

// waitVoicePathGone 等待异步清理的临时目录消失：状态先切到终态，临时目录
// 在下载协程的 defer 中清理，高负载下两者之间有极短时间差。
func waitVoicePathGone(t *testing.T, path, msg string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := os.Stat(path)
		if os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", msg, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
