package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(q *http.Request) (*http.Response, error) { return f(q) }
func TestYanbanUpdateResumeAndRejectRange(t *testing.T) {
	raw := "abcdef123456"
	h := sha256.Sum256([]byte(raw))
	b := updateBlob{"desktop.delta", hex.EncodeToString(h[:]), int64(len(raw))}
	validRange := false
	calls := 0
	client := &http.Client{Transport: releaseTransport(func(q *http.Request) (*http.Response, error) {
		calls++
		if q.URL.Host != "github.com" || q.URL.Path != "/MrChen0210/yanban/releases/download/2.0.0/desktop.delta" || q.Header.Get("Authorization") != "" {
			t.Error("download target not pinned")
		}
		body := "ab"
		code := 200
		header := http.Header{}
		if calls >= 2 {
			if q.Header.Get("Range") != "bytes=2-" {
				t.Error("range missing")
			}
			body = raw[2:]
			code = 206
			if validRange {
				header.Set("Content-Range", "bytes 2-11/12")
			} else {
				header.Set("Content-Range", "bytes 3-11/12")
			}
		}
		return &http.Response{StatusCode: code, Header: header, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	s := updateStaging{dir: t.TempDir(), network: client}
	if _, e := s.stage(context.Background(), "2.0.0", b); e == nil {
		t.Fatal("short transfer accepted")
	}
	partial := filepath.Join(s.dir, b.SHA256+".part")
	if buf, e := os.ReadFile(partial); e != nil || string(buf) != "ab" {
		t.Fatal("partial not retained", e)
	}
	if _, e := s.stage(context.Background(), "2.0.0", b); e == nil {
		t.Fatal("wrong range accepted")
	}
	validRange = true
	file, e := s.stage(context.Background(), "2.0.0", b)
	if e != nil {
		t.Fatal(e)
	}
	if buf, e := os.ReadFile(file); e != nil || string(buf) != raw {
		t.Fatal("bad output", e)
	}
	if _, e := s.stage(context.Background(), "2.0.0", b); e != nil || calls != 3 {
		t.Fatal("verified file fetched again", e, calls)
	}
	bad, _ := http.NewRequest("GET", "https://example.invalid/file", nil)
	if releaseAssetRedirect(bad, []*http.Request{bad}) == nil {
		t.Fatal("third-party redirect accepted")
	}
	good, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/asset", nil)
	if releaseAssetRedirect(good, []*http.Request{bad}) != nil {
		t.Fatal("official asset redirect rejected")
	}
}
