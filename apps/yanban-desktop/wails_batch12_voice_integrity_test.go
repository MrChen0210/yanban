package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBatch12VoicePackIntegrityShaMismatchResumeMismatchAndDiskPrecheck(t *testing.T) {
	// 1) 下载完成 SHA256 不符：隔离坏包、状态 corrupt/checksum_mismatch、不启用目标文件。
	good := []byte("yanban-voice-batch12-fixture-0001")
	bad := append([]byte(nil), good...)
	bad[0] ^= 0xff
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := voicePackManifest{Schema: 1, Pack: "speaking", Version: "b12-1",
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(good)), SHA256: batch9SHA256(good), URL: "model.bin"}}}
			_ = json.NewEncoder(w).Encode(m)
		case "/model.bin":
			_, _ = w.Write(bad)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	batch10VoiceSpecs(s)
	if _, err := s.StartPackDownload("speaking", srv.URL+"/manifest.json", "", 20*time.Second); err != nil {
		t.Fatalf("start sha-mismatch download: %v", err)
	}
	st := batch9WaitPackState(t, s, "speaking", voicePackStateCorrupt, 5*time.Second)
	if st.ErrorCode != "checksum_mismatch" || st.Ready || len(st.CorruptFiles) != 1 || len(st.Quarantined) != 1 || st.NextStep == "" {
		t.Fatalf("sha mismatch state wrong: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(root, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("corrupt pack target must not be enabled: %v", err)
	}
	qFull := filepath.Join(root, filepath.FromSlash(st.Quarantined[0]))
	if fi, err := os.Stat(qFull); err != nil || fi.Size() != int64(len(bad)) {
		t.Fatalf("quarantined bad file missing/wrong: %v %+v", err, fi)
	}
	var ve *voiceStateError
	if err := s.Speak(context.Background(), "你好", filepath.Join(root, "out.wav")); !errors.As(err, &ve) || ve.Code != "checksum_mismatch" {
		t.Fatalf("speak on corrupt pack should return checksum_mismatch: %v", err)
	}
	// 重启后仍为 corrupt/checksum_mismatch（失败状态落盘）。
	// 失败标记在状态切换后异步落盘，等文件出现再模拟重启，避免与写盘竞态。
	markerPath := s.packFailureMarkerPath("speaking")
	markerDeadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(markerPath); err == nil {
			break
		}
		if time.Now().After(markerDeadline) {
			t.Fatalf("failure marker not persisted: %s", markerPath)
		}
		time.Sleep(20 * time.Millisecond)
	}
	sRestart := newVoiceService(root, &fakeVoiceRunner{})
	batch10VoiceSpecs(sRestart)
	if rs := sRestart.packState("speaking"); rs.State != voicePackStateCorrupt || rs.ErrorCode != "checksum_mismatch" || rs.Ready {
		t.Fatalf("corrupt state not persisted: %+v", rs)
	}
	t.Logf("voice sha mismatch verified: state=corrupt code=%s quarantined=%v", st.ErrorCode, st.Quarantined)

	// 2) 断点残片与新版本不一致：旧 resume.json/partial 必须清理，不发送 Range，不拼接旧残片。
	oldPayload := []byte(strings.Repeat("OLD-V1-PAYLOAD-", 12))
	newPayload := []byte(strings.Repeat("NEW-V2-CONTENT-", 12))
	for _, tc := range []struct {
		name    string
		metaVer string
		manVer  string
	}{
		{"manifest_version_changed", "old-v1", "new-v2"},
		{"same_version_sha_changed", "resume-1", "resume-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits int32
			var gotRange atomic.Value
			gotRange.Store("")
			srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/manifest.json":
					m := voicePackManifest{Schema: 1, Pack: "speaking", Version: tc.manVer,
						Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(newPayload)), SHA256: batch9SHA256(newPayload), URL: "model.bin"}}}
					_ = json.NewEncoder(w).Encode(m)
				case "/model.bin":
					atomic.AddInt32(&hits, 1)
					if rng := strings.TrimSpace(r.Header.Get("Range")); rng != "" {
						gotRange.Store(rng)
					}
					_, _ = w.Write(newPayload)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv2.Close()
			r2 := t.TempDir()
			s2 := newVoiceService(r2, &fakeVoiceRunner{})
			batch10VoiceSpecs(s2)
			tempRoot := voicePackTempRoot(r2, "speaking")
			if err := os.MkdirAll(tempRoot, 0o755); err != nil {
				t.Fatal(err)
			}
			oldPart := voicePackPartialPath(tempRoot, "model.bin")
			if err := os.WriteFile(oldPart, oldPayload[:len(oldPayload)/2], 0o600); err != nil {
				t.Fatal(err)
			}
			meta := voicePackResumeMeta{Pack: "speaking", ManifestVersion: tc.metaVer, UpdatedAtMS: time.Now().UnixMilli(),
				Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(oldPayload)), SHA256: batch9SHA256(oldPayload), URL: "model.bin"}}}
			if err := durableWriteJSON(voicePackResumeMetaPath(tempRoot), meta, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s2.StartPackDownload("speaking", srv2.URL+"/manifest.json", "", 20*time.Second); err != nil {
				t.Fatalf("start incompatible resume download: %v", err)
			}
			avail := batch9WaitPackState(t, s2, "speaking", voicePackStateAvailable, 5*time.Second)
			if !avail.Ready || avail.VerifiedFiles != 1 || avail.DownloadedBytes != int64(len(newPayload)) {
				t.Fatalf("incompatible resume final state wrong: %+v", avail)
			}
			got, err := os.ReadFile(filepath.Join(r2, "model.bin"))
			if err != nil || string(got) != string(newPayload) {
				t.Fatalf("resume stitched wrong content: err=%v got_len=%d want_len=%d prefix=%q", err, len(got), len(newPayload), string(got[:minIntVoice(16, len(got))]))
			}
			if string(gotRange.Load().(string)) != "" {
				t.Fatalf("old partial must not be resumed via Range: got %q", gotRange.Load())
			}
			if atomic.LoadInt32(&hits) != 1 {
				t.Fatalf("expected single full download hit, got %d", hits)
			}
			waitVoicePathGone(t, tempRoot, "old partial temp dir not cleaned after success")
			if _, err := os.Stat(oldPart); !os.IsNotExist(err) {
				t.Fatalf("old partial not cleaned: %v", err)
			}
			t.Logf("%s: no Range sent, hits=%d, final bytes match new payload", tc.name, hits)
		})
	}

	// 3) 磁盘空间不足预检：manifest 本地读取，不请求任何文件 URL，不落目标文件，状态 disk_full。
	manifestPath := filepath.Join(t.TempDir(), "manifest.json")
	payload := []byte("disk-check-payload")
	manifest := voicePackManifest{Schema: 1, Pack: "speaking", Version: "disk-1",
		Files: []voicePackFile{{Rel: "model.bin", Size: int64(len(payload)), SHA256: batch9SHA256(payload), URL: "http://127.0.0.1:1/never-should-be-requested"}}}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	rootDisk := t.TempDir()
	sDisk := newVoiceService(rootDisk, &fakeVoiceRunner{})
	sDisk.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	sDisk.freeSpace = func(string) (int64, error) { return 1 << 20, nil } // 1MB 可用，低于单文件需求+64MB 余量
	stDisk, derr := sDisk.StartPackDownload("speaking", "", manifestPath, 5*time.Second)
	if !errors.As(derr, &ve) || ve.Code != "disk_full" || stDisk.State != voicePackStateNotDownloaded || stDisk.ErrorCode != "disk_full" || stDisk.Ready || stDisk.NextAction != "free_disk_space" {
		t.Fatalf("disk precheck contract wrong: state=%+v err=%v", stDisk, derr)
	}
	if _, err := os.Stat(filepath.Join(rootDisk, "model.bin")); !os.IsNotExist(err) {
		t.Fatalf("disk-full must not create target: %v", err)
	}
	if _, err := os.Stat(voicePackTempRoot(rootDisk, "speaking")); !os.IsNotExist(err) {
		t.Fatalf("disk-full must not create download temp dir: %v", err)
	}
	if status := sDisk.packState("speaking"); status.ErrorCode != "disk_full" || status.Ready {
		t.Fatalf("disk-full state not recorded: %+v", status)
	}
	t.Logf("voice disk precheck verified: code=%s next_action=%s", stDisk.ErrorCode, stDisk.NextAction)
}

func minIntVoice(a, b int) int {
	if a < b {
		return a
	}
	return b
}
