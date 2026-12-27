package main

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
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

func TestAgyParallelVerifiedInstallAndChecksumFailure(t *testing.T) {
	payload := make([]byte, 300*1024+123) // > 2 chunks with chunkBytes=64KiB
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	sum := sha512.Sum512(payload)
	hexSum := hex.EncodeToString(sum[:])
	var rangeHits atomic.Int32
	var failOnce atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/bin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(200)
			return
		}
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Write(payload)
			return
		}
		if failOnce.Add(1) == 1 {
			w.WriteHeader(500) // one flaky chunk; downloader must retry
			return
		}
		var start, end int
		if _, e := fmt.Sscanf(rng, "bytes=%d-%d", &start, &end); e != nil || start < 0 || end >= len(payload) || start > end {
			w.WriteHeader(416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(206)
		_, _ = w.Write(payload[start : end+1])
		rangeHits.Add(1)
	})
	var badSum atomic.Bool
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		s := hexSum
		if badSum.Load() {
			s = strings.Repeat("0", 128)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"version": "1.6.4", "url": "https://example.invalid/bin", "sha512": s,
		})
	})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Rewrite the manifest's placeholder URL to this test server.
		if r.URL.Path == "/manifest.json" {
			s := hexSum
			if badSum.Load() {
				s = strings.Repeat("0", 128)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"version": "1.6.4", "url": "https://" + r.Host + "/bin", "sha512": s,
			})
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	deps := agyInstallDeps{
		manifestURL: srv.URL + "/manifest.json", client: srv.Client(),
		targetDir: filepath.Join(dir, "bin"), workers: 4, chunkBytes: 64 << 10, skipSetup: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, e := installAntigravityCLI(ctx, deps)
	if e != nil {
		t.Fatalf("install: %v", e)
	}
	if !strings.Contains(out, "1.6.4") || !strings.Contains(out, "SHA-512 通过") || rangeHits.Load() < 3 {
		t.Fatalf("unexpected output/ranges: %s hits=%d", out, rangeHits.Load())
	}
	got, e := os.ReadFile(filepath.Join(deps.targetDir, "agy.exe"))
	if e != nil || len(got) != len(payload) {
		t.Fatalf("installed file: %v len=%d", e, len(got))
	}
	for i := range payload {
		if got[i] != payload[i] {
			t.Fatalf("installed bytes differ at %d", i)
		}
	}
	// Second call notices existing install and does not re-download.
	hitsBefore := rangeHits.Load()
	if _, e := installAntigravityCLI(ctx, deps); e != nil || rangeHits.Load() != hitsBefore {
		t.Fatalf("existing install handling: %v hits=%d/%d", e, rangeHits.Load(), hitsBefore)
	}

	// Checksum mismatch must fail and leave no agy.exe behind.
	badSum.Store(true)
	badDir := filepath.Join(dir, "bad")
	deps.targetDir = badDir
	if _, e := installAntigravityCLI(ctx, deps); e == nil || !strings.Contains(e.Error(), "SHA-512") {
		t.Fatalf("checksum mismatch accepted: %v", e)
	}
	if _, e := os.Stat(filepath.Join(badDir, "agy.exe")); !os.IsNotExist(e) {
		t.Fatalf("bad target left behind: %v", e)
	}
}

func TestAgyDownloadSingleStreamFallback(t *testing.T) {
	payload := []byte(strings.Repeat("antigravity-", 5000))
	sum := sha512.Sum512(payload)
	hexSum := hex.EncodeToString(sum[:])
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			// No Accept-Ranges -> single stream path.
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(200)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	n, e := downloadVerifiedFile(context.Background(), srv.Client(), srv.URL+"/file", hexSum, dest, 4, 64<<10)
	if e != nil || n != int64(len(payload)) {
		t.Fatalf("fallback: n=%d err=%v", n, e)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(payload) {
		t.Fatal("fallback content mismatch")
	}
}
