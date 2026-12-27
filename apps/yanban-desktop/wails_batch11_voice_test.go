package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func batch11VoiceMultiServer(t *testing.T, payloadA, payloadB []byte, blockA, blockB <-chan struct{}, startedA, startedB chan<- struct{}, partialA bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest-speaking.json":
			_ = json.NewEncoder(w).Encode(voicePackManifest{Schema: 1, Pack: "speaking", Version: "spk-multi-v1",
				Files: []voicePackFile{{Rel: "speaking.bin", Size: int64(len(payloadA)), SHA256: batch9SHA256(payloadA), URL: "/speaking.bin"}}})
		case "/manifest-singing.json":
			_ = json.NewEncoder(w).Encode(voicePackManifest{Schema: 1, Pack: "singing", Version: "sng-multi-v1",
				Files: []voicePackFile{{Rel: "singing.bin", Size: int64(len(payloadB)), SHA256: batch9SHA256(payloadB), URL: "/singing.bin"}}})
		case "/speaking.bin":
			select {
			case startedA <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payloadA)))
			if partialA {
				_, _ = w.Write(payloadA[:len(payloadA)/2])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case <-r.Context().Done():
				case <-blockA:
				}
				return
			}
			<-blockA
			_, _ = w.Write(payloadA)
		case "/singing.bin":
			select {
			case startedB <- struct{}{}:
			default:
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payloadB)))
			<-blockB
			_, _ = w.Write(payloadB)
		default:
			http.NotFound(w, r)
		}
	}))
}

func batch11VoiceSetup(root string, srv *httptest.Server) *voiceService {
	s := newVoiceService(root, &fakeVoiceRunner{})
	s.httpClient = srv.Client()
	s.speakingSpecs = []voiceFileSpec{{Rel: "speaking.bin", MinBytes: 8}}
	s.singingSpecs = []voiceFileSpec{{Rel: "singing.bin", MinBytes: 8}}
	s.freeSpace = func(string) (int64, error) { return 1 << 30, nil }
	return s
}

func TestBatch11VoiceMultiPackConcurrentIsolation(t *testing.T) {
	payloadA := []byte(strings.Repeat("SPEAKING-PACK-AAA-0123456789", 600))
	payloadB := []byte(strings.Repeat("SINGING-PACK-BBB-9876543210", 900))
	startA := make(chan struct{}, 1)
	startB := make(chan struct{}, 1)
	relA := make(chan struct{})
	relB := make(chan struct{})
	srv := batch11VoiceMultiServer(t, payloadA, payloadB, relA, relB, startA, startB, false)
	defer srv.Close()
	root := t.TempDir()
	s := batch11VoiceSetup(root, srv)
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest-speaking.json", "", 20*time.Second); err != nil {
		t.Fatalf("start speaking: %v", err)
	}
	if _, err := s.StartPackDownload("singing", srv.URL+"/manifest-singing.json", "", 20*time.Second); err != nil {
		t.Fatalf("start singing: %v", err)
	}
	for _, pair := range []struct {
		name string
		ch   chan struct{}
	}{{"speaking", startA}, {"singing", startB}} {
		select {
		case <-pair.ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s download request not received", pair.name)
		}
		active := batch10WaitPackActive(t, s, pair.name, 3*time.Second, func(st voicePackState) bool {
			return st.State == voicePackStateDownloading
		})
		if active.Pack != pair.name || active.ManifestVersion == "" || active.Ready || active.ErrorCode != "" {
			t.Fatalf("%s active state cross-talk/wrong: %+v", pair.name, active)
		}
	}
	// 同一包并发启动仍只跑一个：speaking 返回 pack_busy，singing 状态不被影响。
	stBusy, errBusy := s.StartPackDownload("speaking", srv.URL+"/manifest-speaking.json", "", 20*time.Second)
	var ve *voiceStateError
	if errBusy == nil || !errors.As(errBusy, &ve) || ve.Code != "pack_busy" || stBusy.Pack != "speaking" || stBusy.State != voicePackStateDownloading {
		t.Fatalf("same pack concurrent start contract wrong: st=%+v err=%v", stBusy, errBusy)
	}
	if sing := s.packState("singing"); sing.State != voicePackStateDownloading || sing.Pack != "singing" {
		t.Fatalf("singing state disturbed by speaking busy: %+v", sing)
	}
	// 两个包独立放行：进度与落盘内容互不串扰。
	close(relA)
	availA := batch9WaitPackState(t, s, "speaking", voicePackStateAvailable, 5*time.Second)
	close(relB)
	availB := batch9WaitPackState(t, s, "singing", voicePackStateAvailable, 5*time.Second)
	if !availA.Ready || !availB.Ready || availA.TotalBytes != int64(len(payloadA)) || availB.TotalBytes != int64(len(payloadB)) ||
		availA.ManifestVersion != "spk-multi-v1" || availB.ManifestVersion != "sng-multi-v1" ||
		availA.DownloadedBytes != int64(len(payloadA)) || availB.DownloadedBytes != int64(len(payloadB)) {
		t.Fatalf("multi-pack terminal states cross-talk: A=%+v B=%+v", availA, availB)
	}
	gotA, errA := os.ReadFile(filepath.Join(root, "speaking.bin"))
	gotB, errB := os.ReadFile(filepath.Join(root, "singing.bin"))
	if errA != nil || errB != nil || string(gotA) != string(payloadA) || string(gotB) != string(payloadB) {
		t.Fatalf("multi-pack files mixed/corrupt: errA=%v errB=%v lenA=%d lenB=%d", errA, errB, len(gotA), len(gotB))
	}
	for _, pack := range []string{"speaking", "singing"} {
		if _, err := os.Stat(filepath.Join(root, ".voice-download", pack)); !os.IsNotExist(err) {
			t.Fatalf("temp dir not cleaned for %s", pack)
		}
	}
}

func TestBatch11VoiceMultiPackCancelOneDoesNotAffectOther(t *testing.T) {
	payloadA := []byte(strings.Repeat("SPEAKING-CANCEL-AAA-0123456789", 600))
	payloadB := []byte(strings.Repeat("SINGING-OK-BBB-9876543210", 700))
	startA := make(chan struct{}, 1)
	startB := make(chan struct{}, 1)
	relA := make(chan struct{})
	relB := make(chan struct{})
	defer close(relA)
	srv := batch11VoiceMultiServer(t, payloadA, payloadB, relA, relB, startA, startB, true)
	defer srv.Close()
	root := t.TempDir()
	s := batch11VoiceSetup(root, srv)
	var hitsA, hitsB int32
	// 计数包装：真实 server 已经进入对应分支；用 started 通道证明两个请求并行。
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest-speaking.json", "", 20*time.Second); err != nil {
		t.Fatalf("start speaking: %v", err)
	}
	if _, err := s.StartPackDownload("singing", srv.URL+"/manifest-singing.json", "", 20*time.Second); err != nil {
		t.Fatalf("start singing: %v", err)
	}
	select {
	case <-startA:
		atomic.AddInt32(&hitsA, 1)
	case <-time.After(5 * time.Second):
		t.Fatal("speaking request not received")
	}
	select {
	case <-startB:
		atomic.AddInt32(&hitsB, 1)
	case <-time.After(5 * time.Second):
		t.Fatal("singing request not received")
	}
	partPath := filepath.Join(root, ".voice-download", "speaking", "speaking.bin.part")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(partPath); err == nil && fi.Size() >= int64(len(payloadA)/2) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fi, err := os.Stat(partPath); err != nil || fi.Size() < int64(len(payloadA)/2) {
		t.Fatalf("speaking partial missing before cancel: fi=%v err=%v", fi, err)
	}
	// 取消 speaking，不影响 singing 继续完成。
	canceled, err := s.CancelPackDownload("speaking")
	if err != nil {
		t.Fatalf("cancel speaking: %v", err)
	}
	if canceled.State != voicePackStateNotDownloaded || canceled.ErrorCode != "download_canceled" || canceled.Ready || canceled.Pack != "speaking" {
		t.Fatalf("speaking cancel state wrong: %+v", canceled)
	}
	if sing := s.packState("singing"); sing.State != voicePackStateDownloading || sing.Pack != "singing" || sing.ErrorCode != "" {
		t.Fatalf("singing disturbed after canceling speaking: %+v", sing)
	}
	close(relB)
	availB := batch9WaitPackState(t, s, "singing", voicePackStateAvailable, 6*time.Second)
	if !availB.Ready || availB.Pack != "singing" || availB.TotalBytes != int64(len(payloadB)) {
		t.Fatalf("singing not available after canceling speaking: %+v", availB)
	}
	gotB, err := os.ReadFile(filepath.Join(root, "singing.bin"))
	if err != nil || string(gotB) != string(payloadB) {
		t.Fatalf("singing file wrong: len=%d err=%v", len(gotB), err)
	}
	if _, err := os.Stat(filepath.Join(root, "speaking.bin")); !os.IsNotExist(err) {
		t.Fatalf("canceled speaking must not enable speaking.bin")
	}
	if _, err := os.Stat(filepath.Join(root, ".voice-download", "speaking")); !os.IsNotExist(err) {
		t.Fatalf("speaking partial dir not cleaned after cancel")
	}
	finalSpeaking := s.packState("speaking")
	if finalSpeaking.State != voicePackStateNotDownloaded || finalSpeaking.ErrorCode != "download_canceled" || finalSpeaking.Ready {
		t.Fatalf("speaking final state wrong: %+v", finalSpeaking)
	}
	if atomic.LoadInt32(&hitsA) != 1 || atomic.LoadInt32(&hitsB) != 1 {
		t.Fatalf("request counts wrong: A=%d B=%d", hitsA, hitsB)
	}
}
