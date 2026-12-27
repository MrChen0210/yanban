package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// BATCH15: >4MiB 附件云存储临时直链下载、安全校验、完整性校验与失败清理。

type batch15LinkCloud struct {
	*batch14FakeCloud
	link      miniTaskFileLink
	linkErr   error
	linkCalls []string
}

func (c *batch15LinkCloud) fileLink(_ context.Context, _ string, _ string, fileID string) (miniTaskFileLink, error) {
	c.linkCalls = append(c.linkCalls, fileID)
	if c.linkErr != nil {
		return miniTaskFileLink{}, c.linkErr
	}
	l := c.link
	if l.FileID == "" {
		l.FileID = fileID
	}
	return l, nil
}

func TestBatch15MiniTaskLargeAttachmentTempLinkDownload(t *testing.T) {
	t.Setenv("YANBAN_TASK_ALLOW_LOCAL_LINK", "1")
	// 4MiB + 1234 字节，超过 base64 通道 4MiB 上限。
	data := bytes.Repeat([]byte("0123456789ABCDEF"), (4*1024*1024)/16+77)
	data = append(data, bytes.Repeat([]byte{0x5a}, 1234)...)
	sum := sha256.Sum256(data)
	wantSHA := hex.EncodeToString(sum[:])
	var hits int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tmp/big.bin" || r.URL.Query().Get("sign") != "abc" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt64(&hits, 1)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	env := batch14NewEnv(t)
	env.executor.linkHTTPClient = srv.Client()
	fc := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	cloud := &batch15LinkCloud{batch14FakeCloud: fc, link: miniTaskFileLink{
		FileID: "cloud://env/b15/big.bin", Name: "大文件.bin", URL: srv.URL + "/tmp/big.bin?sign=abc", MaxAgeSec: 300,
	}}
	cloud.batch14FakeCloud.tasks = []miniTaskSummary{{
		ID: "task-b15-large-01", Title: "大附件任务", Content: "请处理大附件", Model: "task-model-a",
		Attachments: []miniTaskAttachment{{Name: "大文件.bin", Kind: "file", Size: int64(len(data)), FileID: "cloud://env/b15/big.bin"}},
	}}
	out, err := env.executor.claimAndExecute(context.Background(), "tok", cloud, "pc")
	if err != nil {
		t.Fatalf("claimAndExecute: %v", err)
	}
	if out["tasks"].([]map[string]any)[0]["status"] != "done" {
		t.Fatalf("large attachment task should done: %+v", out)
	}
	done := batch14LastUpdate(t, fc, "done")
	atts := batch14ListOfMaps(batch14Adopted(t, done)["attachments"])
	if len(atts) != 1 || atts[0]["status"] != "downloaded" || atts[0]["channel"] != "link" || atts[0]["bytes"] != float64(len(data)) || atts[0]["sha256"] != wantSHA {
		t.Fatalf("large attachment adopted wrong: %+v", atts)
	}
	wsPath := filepath.Join(env.dir, "mini-task-workspace", "task-b15-large-01", "大文件.bin")
	got, rerr := os.ReadFile(wsPath)
	if rerr != nil || len(got) != len(data) || sha256.Sum256(got) != sum {
		t.Fatalf("large file missing/corrupt: len=%d err=%v", len(got), rerr)
	}
	if len(fc.downloadCalls) != 0 {
		t.Fatalf("4MiB+ file must not go through base64 download: %v", fc.downloadCalls)
	}
	if len(cloud.linkCalls) != 1 || cloud.linkCalls[0] != "cloud://env/b15/big.bin" {
		t.Fatalf("fileLink calls wrong: %v", cloud.linkCalls)
	}
	if atomic.LoadInt64(&hits) != 1 {
		t.Fatalf("link server hits=%d want 1", hits)
	}
	// 模型真实执行未被大附件卡住，回复正常回写。
	if !strings.Contains(strings.TrimSpace(done["result"].(string)), "已完成") && !strings.Contains(strings.TrimSpace(done["result"].(string)), "任务完成") {
		t.Fatalf("result missing model reply: %v", done["result"])
	}
}

func TestBatch15MiniTaskLargeAttachmentSecurityAndFailures(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 2048)
	var hits int64
	var mode atomic.Value
	mode.Store("ok")
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&hits, 1)
		switch mode.Load().(string) {
		case "short":
			_, _ = w.Write(data[:100])
		case "redirect-meta":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		case "redirect-loop":
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		default:
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	bigSize := int64(4*1024*1024 + 10)
	runCase := func(t *testing.T, allowLocal string, link miniTaskFileLink, declared int64, useLink bool) (map[string]any, *batch15LinkCloud, *batch14FakeCloud, string) {
		t.Helper()
		t.Setenv("YANBAN_TASK_ALLOW_LOCAL_LINK", allowLocal)
		env := batch14NewEnv(t)
		env.executor.linkHTTPClient = srv.Client()
		fc := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
		var cloud miniTaskService = fc
		var lc *batch15LinkCloud
		if useLink {
			lc = &batch15LinkCloud{batch14FakeCloud: fc, link: link}
			cloud = lc
		}
		taskID := "task-b15-bad-" + miniTaskSafeWorkspaceID(t.Name())
		fc.tasks = []miniTaskSummary{{
			ID: taskID, Title: "大附件失败测试", Content: "处理附件", Model: "task-model-a",
			Attachments: []miniTaskAttachment{{Name: "big.bin", Kind: "file", Size: declared, FileID: "cloud://env/b15/big.bin"}},
		}}
		out, err := env.executor.claimAndExecute(context.Background(), "tok", cloud, "pc")
		if err != nil {
			t.Fatalf("claimAndExecute: %v", err)
		}
		if out["tasks"].([]map[string]any)[0]["status"] != "failed" {
			t.Fatalf("expected failed task: %+v", out)
		}
		failed := batch14LastUpdate(t, fc, "failed")
		ad := batch14Adopted(t, failed)
		atts := batch14ListOfMaps(ad["attachments"])
		if len(atts) != 1 || atts[0]["status"] != "failed" {
			t.Fatalf("attachment should be failed: %+v", atts)
		}
		return atts[0], lc, fc, filepath.Join(env.dir, "mini-task-workspace", taskID)
	}

	t.Run("metadata link rejected even local allowed", func(t *testing.T) {
		before := atomic.LoadInt64(&hits)
		att, lc, _, _ := runCase(t, "1", miniTaskFileLink{URL: "http://169.254.169.254/latest/meta-data", Name: "big.bin"}, bigSize, true)
		if att["error_code"] != "unsafe_link" {
			t.Fatalf("metadata should be unsafe_link: %+v", att)
		}
		if lc == nil || len(lc.linkCalls) != 1 {
			t.Fatal("fileLink ownership step should be called before URL reject")
		}
		if atomic.LoadInt64(&hits) != before {
			t.Fatal("metadata URL must never reach any HTTP server")
		}
	})
	t.Run("loopback rejected unless explicit env", func(t *testing.T) {
		before := atomic.LoadInt64(&hits)
		att, _, _, _ := runCase(t, "", miniTaskFileLink{URL: srv.URL + "/ok", Name: "big.bin"}, bigSize, true)
		if att["error_code"] != "unsafe_link" {
			t.Fatalf("loopback without env should be unsafe_link: %+v", att)
		}
		if atomic.LoadInt64(&hits) != before {
			t.Fatal("loopback link must not be requested when env not allowed")
		}
	})
	t.Run("userinfo rejected", func(t *testing.T) {
		before := atomic.LoadInt64(&hits)
		u := strings.Replace(srv.URL, "https://", "https://user:pass@", 1)
		att, _, _, _ := runCase(t, "1", miniTaskFileLink{URL: u + "/ok", Name: "big.bin"}, bigSize, true)
		if att["error_code"] != "unsafe_link" {
			t.Fatalf("userinfo url should be unsafe_link: %+v", att)
		}
		if atomic.LoadInt64(&hits) != before {
			t.Fatal("userinfo URL must not be requested")
		}
	})
	t.Run("size mismatch removes partial file", func(t *testing.T) {
		mode.Store("short")
		att, _, _, ws := runCase(t, "1", miniTaskFileLink{URL: srv.URL + "/ok", Name: "big.bin"}, bigSize, true)
		mode.Store("ok")
		if att["error_code"] != "size_mismatch" {
			t.Fatalf("short body should size_mismatch: %+v", att)
		}
		if _, err := os.Stat(filepath.Join(ws, "big.bin")); !os.IsNotExist(err) {
			t.Fatalf("partial file must be cleaned up: %v", err)
		}
	})
	t.Run("declared over 500MiB rejected before link", func(t *testing.T) {
		att, lc, _, _ := runCase(t, "1", miniTaskFileLink{URL: srv.URL + "/ok", Name: "big.bin"}, miniTaskLinkMaxBytes+1, true)
		if att["error_code"] != "file_too_large" {
			t.Fatalf("over 500MiB should file_too_large: %+v", att)
		}
		if lc == nil || len(lc.linkCalls) != 0 {
			t.Fatal("over 500MiB must not call fileLink")
		}
	})
	t.Run("link unsupported explicit error", func(t *testing.T) {
		att, _, fc, _ := runCase(t, "1", miniTaskFileLink{}, bigSize, false)
		if att["error_code"] != "MTASK_FILE_TOO_LARGE" || !strings.Contains(fmtAny(att["reason"]), "临时直链") {
			t.Fatalf("no link service should fail explicitly MTASK_FILE_TOO_LARGE: %+v", att)
		}
		if len(fc.downloadCalls) != 0 {
			t.Fatalf("large file should not call 4MiB base64 endpoint: %v", fc.downloadCalls)
		}
	})
	t.Run("redirect to metadata rejected per hop", func(t *testing.T) {
		mode.Store("redirect-meta")
		att, _, _, _ := runCase(t, "1", miniTaskFileLink{URL: srv.URL + "/go", Name: "big.bin"}, bigSize, true)
		mode.Store("ok")
		if att["error_code"] != "unsafe_link" {
			t.Fatalf("redirect to metadata should unsafe_link: %+v", att)
		}
	})
	t.Run("redirect loop capped", func(t *testing.T) {
		mode.Store("redirect-loop")
		att, _, _, _ := runCase(t, "1", miniTaskFileLink{URL: srv.URL + "/loop", Name: "big.bin"}, bigSize, true)
		mode.Store("ok")
		if att["error_code"] != "too_many_redirects" {
			t.Fatalf("redirect loop should too_many_redirects: %+v", att)
		}
	})
}

func TestBatch15MiniTaskLargeAttachmentFallbackFromBase64TooLarge(t *testing.T) {
	t.Setenv("YANBAN_TASK_ALLOW_LOCAL_LINK", "1")
	data := bytes.Repeat([]byte("Z"), 4096)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	env := batch14NewEnv(t)
	env.executor.linkHTTPClient = srv.Client()
	fc := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{
		"cloud://env/b15/fallback.bin": {err: &miniCloudError{Code: "MTASK_FILE_TOO_LARGE", Message: "附件超过单文件 4MiB 下载上限"}},
	}}
	cloud := &batch15LinkCloud{batch14FakeCloud: fc, link: miniTaskFileLink{
		FileID: "cloud://env/b15/fallback.bin", Name: "fallback.bin", URL: srv.URL + "/fallback.bin",
	}}
	// 清单未写 size → 先走 base64 通道；收到 MTASK_FILE_TOO_LARGE 后走临时直链（不退化为假下载）。
	fc.tasks = []miniTaskSummary{{
		ID: "task-b15-fallback-01", Title: "回退直链", Content: "处理", Model: "task-model-a",
		Attachments: []miniTaskAttachment{{Name: "fallback.bin", Kind: "file", Size: 0, FileID: "cloud://env/b15/fallback.bin"}},
	}}
	out, err := env.executor.claimAndExecute(context.Background(), "tok", cloud, "pc")
	if err != nil {
		t.Fatal(err)
	}
	if out["tasks"].([]map[string]any)[0]["status"] != "done" {
		t.Fatalf("fallback task should done: %+v", out)
	}
	if len(fc.downloadCalls) != 1 || len(cloud.linkCalls) != 1 {
		t.Fatalf("expected base64 attempt then link fallback: base64=%v link=%v", fc.downloadCalls, cloud.linkCalls)
	}
	done := batch14LastUpdate(t, fc, "done")
	atts := batch14ListOfMaps(batch14Adopted(t, done)["attachments"])
	if len(atts) != 1 || atts[0]["status"] != "downloaded" || atts[0]["channel"] != "link" || atts[0]["bytes"] != float64(len(data)) {
		t.Fatalf("fallback adopted wrong: %+v", atts)
	}
}
