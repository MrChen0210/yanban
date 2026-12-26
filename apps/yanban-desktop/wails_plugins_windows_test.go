package main

import (
	"context"
	"encoding/json"
	"io"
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

func TestPluginNavigationInEdge(t *testing.T) {
	edge := os.Getenv("YANBAN_TEST_EDGE")
	if edge == "" {
		t.Skip("set YANBAN_TEST_EDGE")
	}
	ui, err := fs.Sub(frontend, "ui")
	if err != nil {
		t.Fatal(err)
	}
	page, err := fs.ReadFile(ui, "wails-plugins.html")
	if err != nil {
		t.Fatal(err)
	}
	const fixture = `<script>window.addEventListener('load',async()=>{
const at=id=>document.getElementById(id);
const test=(ok,label)=>{if(!ok)throw Error(label)};
try {
 test(document.querySelectorAll('.yb-plugin-tabs:not(.is-sub) [role=tab]').length===3,'top tabs');
 test(document.querySelector('nav a[aria-current=page]').dataset.destination==='plugins','sidebar');
 test(at('panel-skills').hidden&&at('panel-team').hidden,'initial');
 at('expert-one').dispatchEvent(new KeyboardEvent('keydown',{key:'ArrowRight',bubbles:true}));
 test(!at('panel-team').hidden&&at('panel-one').hidden&&document.activeElement===at('expert-team'),'expert keyboard');
 at('plug-skills').click();
 test(!at('panel-skills').hidden&&at('panel-experts').hidden,'skills');
 at('skillQuery').value='research';at('skillSearch').requestSubmit();  const until=Date.now()+2500;  while(!at('skillResults').querySelector('a')&&Date.now()<until) await new Promise(r=>setTimeout(r,25));  test(at('skillResults').querySelector('a')?.href==='https://skills.sh/example/repo/research','catalog rendering');
 at('skillResults').querySelector('button').click();const dialogUntil=Date.now()+2800;while(at('skillInstallConfirm').disabled&&Date.now()<dialogUntil)await new Promise(r=>setTimeout(r,20));test(at('skillInstallDialog').open&&!at('skillInstallConfirm').disabled&&at('skillInstallText').textContent==='Reviewed fixture','inspect skill');at('skillInstallConfirm').click();const installUntil=Date.now()+2800;while(at('skillInstallClose').disabled&&Date.now()<installUntil)await new Promise(r=>setTimeout(r,20));test(at('skillInstallStatus').textContent.includes('已安装'),'install confirmation');at('skillInstallClose').click();
 at('plug-links').click();
 test(!at('panel-links').hidden&&at('panel-skills').hidden&&at('panel-links').querySelector('a').getAttribute('href')==='./wails-room.html','connectors');
 at('plug-experts').click();
 test(!at('panel-team').hidden&&at('panel-one').hidden,'nested state');
 test(getComputedStyle(at('plug-experts')).transitionDuration==='0s','reduced motion');
 fetch('/test-result?v=ok');
} catch(e){fetch('/test-result?v='+encodeURIComponent(e.message));}
});</script>`
	result := make(chan string, 1)
	files := http.FileServerFS(ui)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wails-plugins.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, strings.Replace(string(page), "</body>", fixture+"</body>", 1))
		case "/migration/skills/search":
			if r.URL.Query().Get("q") != "research" {
				http.Error(w, "invalid", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `[{"source":"example/repo","skillId":"research","url":"https://skills.sh/example/repo/research"}]`)
		case "/migration/skills/inspect":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"Source":"example/repo","ID":"research","Revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Digest":"mock","Text":"Reviewed fixture"}`)
		case "/migration/skills/install":
			var s skillSelection
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&s) != nil || s.ID != "research" || s.Digest != "mock" {
				http.Error(w, "invalid", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{}`)
		case "/test-result":
			select {
			case result <- r.URL.Query().Get("v"):
			default:
			}
			w.WriteHeader(204)
		default:
			files.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, edge, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--no-proxy-server", "--force-prefers-reduced-motion", "--user-data-dir="+filepath.Join(t.TempDir(), "edge"), srv.URL+"/wails-plugins.html")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	select {
	case got := <-result:
		if got != "ok" {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal("plugin UI did not report")
	}
}
