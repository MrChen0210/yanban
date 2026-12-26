package main

import (
	"context"
	"image"
	"image/png"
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

func TestWailsProjectBrowser(t *testing.T) {
	edge := os.Getenv("YANBAN_TEST_EDGE")
	if edge == "" {
		t.Skip("set YANBAN_TEST_EDGE to run browser acceptance")
	}
	dir := t.TempDir()
	ui, err := fs.Sub(frontend, "ui")
	if err != nil {
		t.Fatal(err)
	}
	static := http.FileServerFS(ui)
	p := &projects{path: filepath.Join(dir, "projects.json")}
	pref := &preferences{path: filepath.Join(dir, "preferences.json")}
	result := make(chan string, 1)
	room := &roomMessages{path: filepath.Join(dir, "room-messages.json"), owner: "desktop-owner"}
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	provider := newProviderSettings(filepath.Join(dir, "provider.dpapi"))
	listTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			if r.Header.Get("Authorization") != "" {
				t.Error("browser forwarded API key to favicon")
			}
			w.Header().Set("Content-Type", "image/png")
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2, 2)))
			return
		}
		if r.URL.Path == "/v1/magpie/quotas/cards" && r.Method == "GET" && r.Header.Get("Authorization") == "Bearer quota-fixture" {
			_, _ = io.WriteString(w, `{"data":[{"name":"Quota fixture","windows":[{"name":"5h","used":28}]}]}`)
			return
		}
		if r.URL.Path != "/v1/models" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer browser-test-only" {
			t.Error("unexpected listing request")
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"model-z"},{"id":"model-a"}]}`)
	}))
	defer listTLS.Close()
	provider.configure = func(endpoint, key, name string) (*compatibleModel, error) {
		m, e := newCompatibleModel(endpoint, key, name)
		if e == nil {
			m.client.Transport = listTLS.Client().Transport
		}
		return m, e
	}
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	if _, e := skills.install(skillIdentity{Owner: "example", Repo: "skills", ID: "paper-check", Revision: strings.Repeat("a", 40)}, []byte("---\nname: paper-check\n---\nCheck the sample headings.")); e != nil {
		t.Fatal(e)
	}
	qrd := &miniQRDesktop{svc: miniQRDesktopFixture{}}
	qr := qrd.taskListMiddleware(qrd.middleware(http.NotFoundHandler()))
	chat.provider = provider
	chat.models["stoppable"] = stoppableFixture{}
	srv := httptest.NewServer(pref.middleware(p.middleware(provider.middleware(chat.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/smoke":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, strings.ReplaceAll(smokeHTML, "https://example.invalid", listTLS.URL))
		case "/migration/magpie-quota":
			magpiePreviewWith(http.NotFoundHandler(), func(endpoint, key string) (*magpieQuotaClient, error) {
				m, e := newMagpieQuotaClient(endpoint, key)
				if e == nil {
					m.client.Transport = listTLS.Client().Transport
				}
				return m, e
			}).ServeHTTP(w, r)
		case "/migration/skills/installed", "/migration/skills/task-text":
			skillTask(http.NotFoundHandler(), skills).ServeHTTP(w, r)
		case "/migration/wechat/qr", "/migration/wechat/tasks":
			qr.ServeHTTP(w, r)
		case "/word-fixture":
			w.Write(wordFixtureZip(wordFixtureBody))
		case "/migration/chat-docx":
			chatDocx(http.NotFoundHandler()).ServeHTTP(w, r)
		case "/migration/provider-icon":
			providerIcons(http.NotFoundHandler(), listTLS.Client()).ServeHTTP(w, r)
		case "/migration/cli":
			cliDiscovery(http.NotFoundHandler(), func(id string) (string, error) {
				if id == "codex" {
					return filepath.Join(dir, "codex.exe"), nil
				}
				return "", os.ErrNotExist
			}).ServeHTTP(w, r)
		case "/migration/collaboration":
			room.desktop(http.NotFoundHandler()).ServeHTTP(w, r)
		case "/done":
			b, _ := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
			select {
			case result <- string(b):
			default:
			}
			w.WriteHeader(204)
		default:
			static.ServeHTTP(w, r)
		}
	}))))))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, edge, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--no-proxy-server", "--user-data-dir="+filepath.Join(dir, "edge"), srv.URL+"/smoke")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	select {
	case report := <-result:
		if report != "PASS" {
			t.Fatal(report)
		}
		t.Log("Original project UI created, edited, survived reload, and deleted the project")
	case <-ctx.Done():
		t.Fatal("Edge did not report a browser result")
	}
}

var smokeHTML = strings.Join([]string{
	"<!doctype html><meta charset='utf-8'><iframe style='width:1000px;height:720px'></iframe>",
	"<script>",
	"const frame=document.querySelector('iframe');",
	"const delay=()=>new Promise(r=>setTimeout(r,50));",
	"async function wait(fn,msg){for(let i=0;i<120;i++){const x=fn();if(x)return x;await delay()}throw Error(msg)}",
	"const get=s=>frame.contentDocument?.querySelector(s);",
	"async function open(){const loaded=new Promise(r=>frame.onload=r);frame.src='/index.html?runtime=wails';await loaded;await wait(()=>get('#projectsPage.on'), 'project view not ready; '+frame.contentDocument?.documentElement.dataset.lastError)}",
	"function fill(name,desc,notes){for(const [id,v] of [['#projName',name],['#projDesc',desc],['#projInstructions',notes]]){const e=get(id);e.value=v;e.dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}))}}",
	"async function run(){",
	"await fetch('/migration/preferences', {method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({appearance:'dark',font_scale:5})});await open();await wait(()=>frame.contentDocument.documentElement.dataset.theme==='dark'&&frame.contentDocument.documentElement.dataset.fontStep==='5'&&frame.contentDocument.documentElement.style.zoom==='1.16','saved appearance/font scale not applied globally: '+JSON.stringify({...frame.contentDocument.documentElement.dataset}));get('#projNewBtn').click();await wait(()=>get('#projOverlay.open'),'create form not open');",
	"fill('Browser test','Initial','Instruction');get('#projCreate').click();",
	"await wait(()=>get('.proj-card h3')?.textContent==='Browser test','project not shown');",
	"get('[data-proj-more]').click();get('[data-proj-rename]').click();",
	"await wait(()=>get('#projOverlay.open'),'edit form not open');",
	"fill('Browser edited','Updated','Updated instructions');get('#projCreate').click();",
	"await wait(()=>get('.proj-card h3')?.textContent==='Browser edited','edit not shown');",
	"await open();await wait(()=>get('.proj-card h3')?.textContent==='Browser edited','edited name not restored');",
	"if(get('.proj-desc').textContent!=='Updated')throw Error('edited description not restored');",
	"if(get('[data-proj-roles]'))throw Error('unported project roles still shown');",
	"get('[data-proj-more]').click();get('[data-proj-delete]').click();",
	"await wait(()=>get('#confirmOverlay.open'),'delete confirmation missing');get('#confirmOk').click();",
	"await wait(()=>get('.proj-empty'),'project still visible after delete');",
	"await open();await wait(()=>get('.proj-empty'),'deleted project returned on reload');",
	"async function openChat(){const loaded=new Promise(r=>frame.onload=r);frame.src='/wails-chat.html';await loaded;await wait(()=>!get('#newChat').disabled,'chat not ready')}", "await openChat();get('#newChat').click();await wait(()=>!get('#draft').disabled,'conversation did not open');get('#draft').value='Only reply OK';get('#draft').dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}));get('#send').click();", "await wait(()=>get('#messages').textContent.includes('离线模拟的示例回复'),'fixture reply not rendered');await wait(()=>!get('#draft').disabled,'reply not persisted');await openChat();await wait(()=>get('#messages').textContent.includes('Only reply OK'),'conversation not restored');get('#delete').click();get('#delete').click();await wait(()=>get('#messages').textContent==='','deleted conversation still rendered');",
	"async function openProvider(){const loaded=new Promise(r=>frame.onload=r);frame.src='/wails-provider.html';await loaded;await wait(()=>get('#save') && !get('#save').disabled,'settings not ready: '+get('#feedback')?.textContent)}", "await openProvider();await wait(()=>get('#localCLI').textContent.includes('Codex CLI')&&get('#supportedCLI').textContent.includes('Claude Code'),'CLI detection view not ready');get('#vendor').value='deepseek';get('#vendor').dispatchEvent(new frame.contentWindow.Event('change'));if(get('#endpoint').value!=='https://api.deepseek.com/chat/completions'||get('#model').value!=='deepseek-flash')throw Error('vendor default missing');if(!get('#endpointField').hidden||!get('#modelField').hidden)throw Error('preset still asks for details');get('#providerAdvanced').click();if(get('#modelField').hidden)throw Error('advanced options unavailable');get('#vendor').value='';get('#vendor').dispatchEvent(new frame.contentWindow.Event('change'));get('#endpoint').value='https://example.invalid/v1/chat/completions';get('#model').value='preview-model';get('#key').value='browser-test-only';get('#getProviderIcon').click();await wait(()=>!get('#providerIcon').hidden&&get('#providerIcon').complete&&get('#providerIcon').naturalWidth===2,'provider icon did not render');get('#list').click();await wait(()=>get('#options option[value=model-z]'),'list failed: '+get('#feedback')?.textContent);get('#filter').value='model-z';get('#filter').dispatchEvent(new frame.contentWindow.Event('input'));if(get('#options').options.length!==1)throw Error('model search did not filter');get('#options').value='model-z';get('#options').dispatchEvent(new frame.contentWindow.Event('change'));get('#save').click();await wait(()=>get('#key').value==='' && !get('#save').disabled,'settings did not save: '+get('#feedback')?.textContent);", "await openProvider();if(get('#endpoint').value!=='https://example.invalid/v1/chat/completions'||get('#model').value!=='model-z'||get('#key').value!=='')throw Error('settings did not reload or leaked key');", "await openChat();await wait(()=>get('#model option[value=compatible]'),'saved model not available in chat');if(get('#model').value!=='fixture')throw Error('paid model selected by default');",
	"const ready=new Promise(r=>frame.onload=r);frame.src='/wails-magpie.html';await ready;get('#mode').value='remote';get('#mode').dispatchEvent(new frame.contentWindow.Event('change'));get('#endpoint').value='https://example.invalid/v1';get('#key').value='quota-fixture';get('#read').click();await wait(()=>get('#result').textContent.includes('72%'),'quota missing: '+get('#status')?.textContent);",
	"await openChat();get('#newChat').click();await wait(()=>!get('#draft').disabled,'second chat did not load');", "const slow=get('#model');slow.add(new frame.contentWindow.Option('Slow fixture','stoppable'));slow.value='stoppable';", "get('#draft').value='Stop test';get('#draft').dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}));get('#send').click();", "await wait(()=>get('#messages').textContent.includes('partial text')&&!get('#stopReply').hidden,'incremental text did not display');get('#stopReply').click();", "await wait(()=>get('#status').textContent.includes('\u5df2\u505c\u6b62')&&get('#stopReply').hidden,'stop control did not finish');", "await openChat();await wait(()=>get('#messages').textContent.includes('partial text')&&get('#messages').textContent.includes('\u5df2\u505c\u6b62'),'partial reply did not restore');", "get('#newChat').click();await wait(()=>!get('#draft').disabled,'attachment chat did not open');", "const selectFile=(name,content)=>{const w=frame.contentWindow,d=new w.DataTransfer();d.items.add(new w.File([content],name));const i=get('#chatFile');i.files=d.files;i.dispatchEvent(new w.Event('change'));};", "get('#draft').value='Attachment fixture';get('#draft').dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}));", "selectFile('broken.pdf','bad');await wait(()=>get('#chatFiles').textContent.includes('broken.pdf')&&get('#send').disabled,'bad file did not block send');", "get('#chatFiles button').click();selectFile('notes.txt','local text');await wait(()=>!get('#send').disabled,'valid file did not become ready');get('#send').click();", "await wait(()=>!get('#draft').disabled&&get('#messages').textContent.includes('notes.txt')&&get('#messages').textContent.includes('离线模拟的示例回复'),'attachment did not persist');", "get('#newChat').click();await wait(()=>!get('#draft').disabled,'Word chat did not open');", "get('#draft').value='Word fixture';get('#draft').dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}));", "selectFile('notes.docx',await (await fetch('/word-fixture')).arrayBuffer());await wait(()=>!get('#send').disabled,'Word text was not extracted');get('#send').click();", "await wait(()=>!get('#draft').disabled&&get('#messages').textContent.includes('notes.docx')&&get('#messages').textContent.includes('离线模拟的示例回复'),'Word attachment did not persist');", "get('#newChat').click();await wait(()=>!get('#draft').disabled,'skill chat not ready');get('#chatSkillsRefresh').click();await wait(()=>get('#chatSkillPicker').options.length===2,'skills not listed');get('#chatSkillPicker').value='0';get('#chatSkillAttach').click();await wait(()=>get('#chatFiles').textContent.includes('skill-paper-check.md'),'skill did not attach');get('#draft').value='Check this task';get('#draft').dispatchEvent(new frame.contentWindow.Event('input',{bubbles:true}));get('#send').click();await wait(()=>!get('#draft').disabled&&get('#messages').textContent.includes('skill-paper-check.md')&&get('#messages').textContent.includes('离线模拟的示例回复'),'selected skill did not survive send');", "async function openRoom(){const loaded=new Promise(r=>frame.onload=r);frame.src='/wails-room.html';await loaded;} await openRoom();get('#roomDraft').value='owner browser fixture';get('#roomSend').click();await wait(()=>get('#roomMessages').textContent.includes('owner browser fixture'),'room send did not render');await openRoom();await wait(()=>get('#roomMessages').textContent.includes('owner browser fixture'),'room did not persist');",
	"const navIDs=['projects','chat','room','plugins','provider','magpie','cloud']; const css=(x)=>frame.contentWindow.getComputedStyle(x);", "async function hop(id){const a=get('#yb-nav a[data-destination='+id+']');if(!a)throw Error('navigation unavailable: '+id);const done=new Promise(r=>frame.onload=r);a.click();await done;await wait(()=>get('#yb-nav [aria-current=page]')?.dataset.destination===id,'wrong selected section '+id);}", "for(const id of navIDs){await hop(id);if(get('#yb-nav').querySelectorAll('a').length!==navIDs.length)throw Error('incomplete nav');const main=get(id==='projects'?'.app':'.yb-content');if(!main||css(main).viewTransitionName!=='yb-main')throw Error('transition surface missing: '+id);}", "await wait(()=>!get('#miniQRStart').hidden,'wechat start missing');get('#miniQRStart').click();await wait(()=>!get('#miniQRImage').hidden,'QR not rendered');get('#miniQRCancel').click();await wait(()=>get('#miniQRImage').hidden&&!get('#miniQRStart').disabled,'QR cancel failed');get('#miniQRStart').click();await wait(()=>get('#miniQRStatus').textContent.includes('已登录')&&!get('#miniProfile').hidden,'QR confirmation did not render');", "get('#miniTaskLoad').click();await wait(()=>get('#miniTaskList').textContent.includes('Mobile fixture task')&&get('#miniTaskList').textContent.includes('Offline fixture result'),'mobile task result was not rendered');", "const sheet=Array.from(frame.contentDocument.styleSheets).find(s=>s.href?.endsWith('/wails-workbench.css'));const rules=Array.from(sheet?.cssRules||[]).map(x=>x.cssText).join(' ');if(!rules.includes('navigation: auto')||!rules.includes('prefers-reduced-motion: reduce'))throw Error('motion rules unavailable');", "frame.style.width='510px';await hop('chat');await wait(()=>css(get('#yb-nav')).position==='relative','compact navigation did not adapt');const doc=frame.contentDocument;if(doc.documentElement.scrollWidth>doc.documentElement.clientWidth+5)throw Error('horizontal overflow at compact size');frame.style.width='1000px';", "if(frame.contentDocument.documentElement.dataset.lastError)throw Error(frame.contentDocument.documentElement.dataset.lastError);",
	"}",
	"run().then(()=>fetch('/done',{method:'POST',body:'PASS'}),e=>fetch('/done',{method:'POST',body:String(e)}));",
	"</script>",
}, "\n")
