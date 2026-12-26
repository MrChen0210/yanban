package main

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func callOnboarding(t *testing.T, s *onboardingStore, method, body string, expected int) onboardingState {
	t.Helper()
	r := httptest.NewRequest(method, "/migration/onboarding", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	if w.Code != expected {
		t.Fatalf("%s %s: HTTP %d vs %d: %s", method, body, w.Code, expected, w.Body)
	}
	var v onboardingState
	if expected == 200 {
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
			t.Fatalf("decode %s: %v", w.Body, e)
		}
	}
	return v
}

// 首次启动（无状态文件）三段都未完成，前端据此自动出登录引导；
// 逐段 mark/skip 落盘，重启后能续上；restart 清空供「重新运行引导」。
func TestOnboardingLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "onboarding.json")
	s := &onboardingStore{path: path}

	v := callOnboarding(t, s, "GET", "", 200)
	if v.LoginDone || v.AssistantDone || v.ModelDone || len(v.Skipped) != 0 {
		t.Fatalf("fresh state = %+v, want all pending", v)
	}

	v = callOnboarding(t, s, "POST", `{"action":"mark","stage":"login"}`, 200)
	if !v.LoginDone {
		t.Fatalf("mark login = %+v", v)
	}
	v = callOnboarding(t, s, "POST", `{"action":"skip","stage":"assistant"}`, 200)
	if len(v.Skipped) != 1 || v.Skipped[0] != "assistant" {
		t.Fatalf("skip assistant = %+v", v)
	}
	// 重复 skip 不叠加，mark 后从 skipped 移除。
	callOnboarding(t, s, "POST", `{"action":"skip","stage":"assistant"}`, 200)
	v = callOnboarding(t, s, "POST", `{"action":"mark","stage":"assistant"}`, 200)
	if !v.AssistantDone || len(v.Skipped) != 0 {
		t.Fatalf("mark assistant after skip = %+v", v)
	}

	// 新实例读同一文件：进度已落盘，重启不会重出已完成段。
	v = callOnboarding(t, &onboardingStore{path: path}, "GET", "", 200)
	if !v.LoginDone || !v.AssistantDone || v.ModelDone {
		t.Fatalf("persisted state = %+v", v)
	}

	v = callOnboarding(t, s, "POST", `{"action":"restart"}`, 200)
	if v.LoginDone || v.AssistantDone || v.ModelDone || len(v.Skipped) != 0 {
		t.Fatalf("restart state = %+v, want all pending", v)
	}
	v = callOnboarding(t, &onboardingStore{path: path}, "GET", "", 200)
	if v.LoginDone || v.AssistantDone || v.ModelDone {
		t.Fatalf("restart not persisted: %+v", v)
	}
}

func TestOnboardingRejectsBadRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "onboarding.json")
	s := &onboardingStore{path: path}
	callOnboarding(t, s, "POST", `{"action":"mark","stage":"nope"}`, 400)
	callOnboarding(t, s, "POST", `{"action":"explode"}`, 400)
	callOnboarding(t, s, "POST", `{"action":"mark","stage":"login","unknown":true}`, 400)
	callOnboarding(t, s, "PUT", `{"action":"restart"}`, 405)
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatalf("rejected requests must not create state file, stat err = %v", e)
	}
}

func TestOnboardingBadStoreNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "onboarding.json")
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	s := &onboardingStore{path: path}
	callOnboarding(t, s, "GET", "", 500)
	callOnboarding(t, s, "POST", `{"action":"mark","stage":"login"}`, 500)
	if data, e := os.ReadFile(path); e != nil || string(data) != "broken" {
		t.Fatalf("%q %v", data, e)
	}
}

// 前端接线：index 必须加载 wails-guide.js，且桥里启动读状态、
// 注册 __t12 引导子集——缺一处引导页就又会静默消失。
func TestGuideBridgeWiredInIndex(t *testing.T) {
	index, err := fs.ReadFile(frontend, "ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), `<script src="wails-guide.js"></script>`) {
		t.Error("index.html must load wails-guide.js")
	}
	bridge, err := fs.ReadFile(frontend, "ui/wails-guide.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/migration/onboarding",
		"window.__t12",
		"markOnboarding",
		"skipOnboarding",
		"restartOnboarding",
		"showLogin",
		"openAsstGuide",
		"openSetupWizard",
	} {
		if !strings.Contains(string(bridge), want) {
			t.Errorf("wails-guide.js missing %q", want)
		}
	}
}
