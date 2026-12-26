package main

import (
	"context"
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

func TestWailsRoomPairBrowser(t *testing.T) {
	edge := os.Getenv("YANBAN_TEST_EDGE")
	if edge == "" {
		t.Skip("set YANBAN_TEST_EDGE for Windows browser smoke")
	}
	dir := t.TempDir()
	r := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	fake := &roomFakeRelay{}
	c, e := openRoomPairDesktop(fake, r, filepath.Join(dir, "binding.dpapi"))
	if e != nil {
		t.Fatal(e)
	}
	ui, e := fs.Sub(frontend, "ui")
	if e != nil {
		t.Fatal(e)
	}
	static := http.FileServerFS(ui)
	c.tasks = &roomTaskAPI{ledger: &roomLedger{path: filepath.Join(dir, "tasks.json")}, room: r}
	muse, _, e := c.invite(context.Background(), "Muse")
	if e != nil {
		t.Fatal(e)
	}
	fake.want = roomRelayRequest{"m1", "pair", []byte("{\"assistant\":\"Muse\",\"confirm\":true}")}
	if e = c.poll(context.Background(), muse); e != nil || fake.result != nil {
		t.Fatal(e, fake.result)
	}
	if e = c.decide(context.Background(), muse, true); e != nil {
		t.Fatal(e)
	}
	result := make(chan string, 1)
	handler := c.desktopPair(c.tasks.desktop(r.desktop(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/pairtest":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(roomBrowserHTML))
		case "/pair-incoming":
			s := c.snapshot()
			id := ""
			for _, item := range s {
				if item.Name == "Dot" {
					id = item.ID
				}
			}
			if id == "" {
				http.Error(w, "no route", 409)
				return
			}
			fake.want = roomRelayRequest{"r1", "pair", []byte("{\"assistant\":\"Dot\",\"confirm\":true}")}
			if e := c.poll(q.Context(), id); e != nil || fake.result != nil {
				http.Error(w, "pair failed", 409)
				return
			}
			w.WriteHeader(204)
		case "/result":
			select {
			case result <- q.URL.Query().Get("value"):
			default:
			}
			w.WriteHeader(204)
		default:
			static.ServeHTTP(w, q)
		}
	}))))
	srv := httptest.NewServer(handler)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, edge, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--no-proxy-server", "--user-data-dir="+filepath.Join(dir, "edge"), srv.URL+"/pairtest")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	select {
	case v := <-result:
		if v != "pass" {
			t.Fatal(v)
		}
	case <-ctx.Done():
		t.Fatal("Edge timed out")
	}
}

var roomBrowserHTML = strings.Join([]string{
	"<!doctype html><meta charset='utf-8'><iframe src='/wails-room.html'></iframe><script>",
	"const f=document.querySelector('iframe');const el=s=>f.contentDocument?.querySelector(s);",
	"const wait=async fn=>{for(let i=0;i<100;i++){if(fn())return;await new Promise(r=>setTimeout(r,60));}throw Error('controls timed out')};",
	"(async()=>{await wait(()=>el('#roomPair')&&!el('#roomPair').hidden);",
	"el('#roomPairName').value='Dot';el('#roomPairAdd').click();await wait(()=>el('#roomPairURL').value.includes('/yanbanMcp/mcp/'));",
	"if(!(await fetch('/pair-incoming')).ok)throw Error('fixture pair failed');",
	"await wait(()=>el('#roomPairRoster li button')?.textContent==='\u5141\u8bb8');el('#roomPairRoster li button').click();",
	"await wait(()=>el('#roomPairRoster li')?.textContent.includes('\u5df2\u8fde\u63a5'));",
	"if(!el('#roomPairURL').hidden)throw Error('invitation still exposed');",
	"await wait(()=>el('#taskSubmit')&&!el('#taskSubmit').disabled);",
	"const byName=(s,n)=>Array.from(el(s).options).find(x=>x.text===n).value;",
	"el('#taskTitle').value='Windows fixture';el('#taskFiles').value='ui/test.js';el('#taskCriteria').value='Open and check';",
	"el('#taskWorker').value=byName('#taskWorker','Muse');el('#taskReviewer').value=byName('#taskReviewer','Dot');el('#taskSubmit').click();",
	"await wait(()=>el('#taskRows li')?.textContent.includes('Windows fixture'));",
	"await fetch('/result?value=pass');})().catch(e=>fetch('/result?value='+encodeURIComponent(e.message)));",
	"</script>",
}, "\n")
