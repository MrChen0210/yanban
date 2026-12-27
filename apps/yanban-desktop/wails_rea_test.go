package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 内置技能：中文、合法边界、来源标注，且能在对话选用上限（5000 字节）内
// 真装进技能库并幂等。
func TestReaBuiltinSkillInstallsAndIsIdempotent(t *testing.T) {
	if len(reaSkillText) > 5000 {
		t.Fatalf("skill text %d bytes exceeds chat task-text limit", len(reaSkillText))
	}
	for _, want := range []string{
		"name: reverse-engineer-anything", "morluto/rea", "MIT",
		"只分析", "已获书面授权", "不做：绕过授权校验",
		"binary_overview", "analyze_javascript_application", "未知",
	} {
		if !strings.Contains(reaSkillText, want) {
			t.Errorf("skill text missing %q", want)
		}
	}
	svc := &reaService{skills: &skillInstallStore{root: filepath.Join(t.TempDir(), "installed-skills")}}
	already, err := svc.installSkill()
	if err != nil || already {
		t.Fatalf("first install already=%v err=%v", already, err)
	}
	body, err := svc.skills.load(reaSkillIdentity)
	if err != nil || body != reaSkillText {
		t.Fatalf("load installed skill err=%v match=%v", err, body == reaSkillText)
	}
	already, err = svc.installSkill()
	if err != nil || !already {
		t.Fatalf("second install already=%v err=%v", already, err)
	}
}

// 工具检测：注入假 PATH/环境，逐项状态与引导如实，不回传路径。
func TestReaDetectReportsToolsAndHints(t *testing.T) {
	svc := &reaService{
		look: func(cmd string) (string, error) {
			// 须是本机绝对路径：Windows 上 "/fake/bin/node" 不是绝对路径，
			// detect 会按未检测到处理（真机 LookPath 返回的也是绝对路径）。
			switch cmd {
			case "node", "npx":
				return filepath.Join(os.TempDir(), "yanban-fake-bin", cmd), nil
			}
			return "", errors.New("not found")
		},
		getenv: func(string) string { return "" },
		stat:   func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		runVersion: func(_ context.Context, path string, _ ...string) string {
			if strings.HasSuffix(path, "node") {
				return "v24.22.1"
			}
			return "10.9.4"
		},
	}
	tools := svc.detect(context.Background())
	byID := map[string]reaTool{}
	for _, tool := range tools {
		byID[tool.ID] = tool
		if tool.Hint == "" || tool.Source == "" {
			t.Errorf("tool %s missing hint/source", tool.ID)
		}
	}
	if !byID["node"].Detected || byID["node"].Version != "v24.22.1" || !byID["node"].Required {
		t.Fatalf("node %+v", byID["node"])
	}
	if !byID["npx"].Detected || byID["ghidra"].Detected || byID["ida"].Detected {
		t.Fatalf("unexpected detection %+v", byID)
	}
	if !strings.Contains(byID["ghidra"].Hint, "GHIDRA_INSTALL_DIR") ||
		!strings.Contains(byID["ida"].Hint, "不要用破解版") ||
		!strings.Contains(byID["rea"].Hint, "rea-agents@"+reaPinnedVersion) {
		t.Fatalf("hints not actionable: %+v", byID)
	}
	raw, _ := json.Marshal(tools)
	if strings.Contains(string(raw), "yanban-fake-bin") {
		t.Fatalf("detect leaked local path: %s", raw)
	}
}

// MCP 握手：假子进程回 initialize+tools/list，计数与样本正确；
// 版本注入（配置里塞命令片段）被拒、回落固定版。
func TestReaMCPProbeHandshakeAndVersionPin(t *testing.T) {
	dir := t.TempDir()
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json")}
	// 配置里塞注入形态的版本，必须被版本正则挡下。
	if err := connectors.write(map[string]connectorState{
		"rea-reverse": {Values: map[string]string{"rea_version": "7.2.0; rm -rf /"}},
	}); err != nil {
		t.Fatal(err)
	}
	svc := &reaService{connectors: connectors}
	if got := svc.reaVersion(); got != reaPinnedVersion {
		t.Fatalf("injected version accepted: %q", got)
	}
	svc.startMCP = func(_ context.Context, _ []string, version string) (io.WriteCloser, io.Reader, func(), error) {
		if version != reaPinnedVersion {
			t.Errorf("probe version=%q", version)
		}
		out := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"rea","version":"7.2.0"}}}`,
			`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"binary_overview"},{"name":"inspect_artifact"}]}}`,
		}, "\n") + "\n"
		return nopWriteCloser{&bytes.Buffer{}}, strings.NewReader(out), func() {}, nil
	}
	result, err := svc.probeMCP(context.Background())
	if err != nil || !result.OK || result.Server != "rea" || result.ToolCount != 2 ||
		len(result.SampleTools) != 2 || !strings.Contains(result.Note, "只分析自有或已授权") {
		t.Fatalf("probe result=%+v err=%v", result, err)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// 连接器目录：REA 已真接通标 available，但没确认合法用途不能启用；
// 确认后可启用并落盘。
func TestReaConnectorLegalAckGate(t *testing.T) {
	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"),
		getenv: func(string) string { return "" }}
	c := connectorFind(t, connectorList(t, s), "rea-reverse")
	if c.Availability != "available" || c.AuthType != "none" || c.Enabled || c.Configured {
		t.Fatalf("rea default %+v", c)
	}
	if w := connectorCall(t, s, `{"action":"toggle","id":"rea-reverse","enabled":true}`); w.Code != 409 ||
		!strings.Contains(w.Body.String(), "not_configured") {
		t.Fatalf("toggle before ack: %d %s", w.Code, w.Body)
	}
	w := connectorCall(t, s, `{"action":"configure","id":"rea-reverse","values":{"legal_ack":"仅分析自有/已授权软件（合法学习）","rea_version":"7.2.0"}}`)
	if w.Code != 200 {
		t.Fatalf("configure ack: %d %s", w.Code, w.Body)
	}
	if w := connectorCall(t, s, `{"action":"toggle","id":"rea-reverse","enabled":true}`); w.Code != 200 {
		t.Fatalf("toggle after ack: %d %s", w.Code, w.Body)
	}
	s2 := &connectorStore{path: s.path, getenv: s.getenv}
	if c := connectorFind(t, connectorList(t, s2), "rea-reverse"); !c.Enabled || !c.Configured {
		t.Fatalf("after restart %+v", c)
	}
}

// REA 接口：detect/skill/skill-install 真走通；跨站与未知动作被拒。
func TestReaMiddlewareActions(t *testing.T) {
	dir := t.TempDir()
	svc := &reaService{
		skills:     &skillInstallStore{root: filepath.Join(dir, "installed-skills")},
		connectors: &connectorStore{path: filepath.Join(dir, "connectors-state.json")},
		look:       func(string) (string, error) { return "", errors.New("none") },
		getenv:     func(string) string { return "" },
		stat:       func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	}
	call := func(body string, crossSite bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/migration/rea", bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		if crossSite {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		w := httptest.NewRecorder()
		svc.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}
	if w := call(`{"action":"detect"}`, false); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"id":"ghidra"`) {
		t.Fatalf("detect %d %s", w.Code, w.Body)
	}
	if w := call(`{"action":"skill-install"}`, false); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "reverse-engineer-anything") {
		t.Fatalf("skill-install %d %s", w.Code, w.Body)
	}
	if w := call(`{"action":"skill"}`, false); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"installed":true`) {
		t.Fatalf("skill %d %s", w.Code, w.Body)
	}
	if w := call(`{"action":"detect"}`, true); w.Code != 403 {
		t.Fatalf("cross-site %d", w.Code)
	}
	if w := call(`{"action":"exec","command":"id"}`, false); w.Code != 400 {
		t.Fatalf("unknown/injected action %d %s", w.Code, w.Body)
	}
}

// 界面契约：技能页有内置 REA 安装入口，连接器两处都有检测/验证按钮，
// 且不出现假「已连接」文案冒充 REA 状态。
func TestReaUIWiring(t *testing.T) {
	read := func(name string) string {
		data, err := fs.ReadFile(frontend, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(data)
	}
	pluginsHTML := read("ui/wails-plugins.html")
	pluginsJS := read("ui/wails-plugins-data.js")
	connectorsJS := read("ui/connectors.js")
	for _, want := range []string{"reaSkillInstall", "REA 逆向调查", "只分析自有或已授权软件"} {
		if !strings.Contains(pluginsHTML, want) {
			t.Errorf("wails-plugins.html missing %q", want)
		}
	}
	for _, want := range []string{"action:'detect'", "action:'mcp-probe'", "action:'skill-install'", "检测工具", "验证 MCP 连接", "安装引导"} {
		if !strings.Contains(pluginsJS, want) {
			t.Errorf("wails-plugins-data.js missing %q", want)
		}
	}
	for _, want := range []string{"cnReaDetect", "cnReaProbe", "cnToggle", "/migration/rea", "MCP 已真接通"} {
		if !strings.Contains(connectorsJS, want) {
			t.Errorf("connectors.js missing %q", want)
		}
	}
}
