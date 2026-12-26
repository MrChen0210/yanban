package main

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWorkbenchActualPageTransition(t *testing.T) {
	edge := os.Getenv("YANBAN_TEST_EDGE")
	if edge == "" {
		t.Skip("set YANBAN_TEST_EDGE for actual navigation")
	}
	ui, e := fs.Sub(frontend, "ui")
	if e != nil {
		t.Fatal(e)
	}
	files := http.FileServerFS(ui)
	for _, less := range []bool{false, true} {
		result := make(chan string, 1)
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/motion-result":
				select {
				case result <- r.URL.Query().Get("value"):
				default:
				}
				w.WriteHeader(204)
			case r.URL.Query().Get("motion") == "test" && (r.URL.Path == "/index.html" || r.URL.Path == "/wails-chat.html"):
				path := strings.TrimPrefix(r.URL.Path, "/")
				asset, err := fs.ReadFile(ui, path)
				if err != nil {
					http.Error(w, "missing page", 404)
					return
				}
				s := string(asset)
				script := ""
				if path == "index.html" {
					script = `<script>window.addEventListener('load',()=>requestAnimationFrame(()=>requestAnimationFrame(()=>setTimeout(()=>location.href='/wails-chat.html?motion=test',120))));</script>`
				} else {
					script = `<script>window.addEventListener('pagereveal',e=>{const kind=e.viewTransition?'transition':'no-transition';const reduced=matchMedia('(prefers-reduced-motion: reduce)').matches;fetch('/motion-result?value='+kind+':'+reduced);},{once:true});</script>`
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				// Register pagereveal before the incoming document renders.
				fmt.Fprint(w, strings.Replace(s, "</title>", "</title>"+script, 1))
			default:
				files.ServeHTTP(w, r)
			}
		})
		srv := httptest.NewServer(handler)
		args := []string{"--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--no-proxy-server", "--user-data-dir=" + filepath.Join(t.TempDir(), "edge")}
		want := "transition:false"
		if less {
			args = append(args, "--force-prefers-reduced-motion")
			want = "no-transition:true"
		}
		args = append(args, srv.URL+"/index.html?runtime=wails&motion=test")
		ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
		cmd := exec.CommandContext(ctx, edge, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if e = cmd.Start(); e != nil {
			cancel()
			srv.Close()
			t.Fatal(e)
		}
		var got string
		select {
		case got = <-result:
		case <-ctx.Done():
			got = "timeout"
		}
		cancel()
		_ = cmd.Wait()
		srv.Close()
		if got != want {
			t.Fatalf("animation check: wanted %s, got %s", want, got)
		}
	}
}
