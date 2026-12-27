package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BATCH15: 语音/ASR 状态上报真实性与未开放 action 清单复核。
func TestBatch15VoiceASRStatusTruthful(t *testing.T) {
	root := t.TempDir()
	// 1) 默认 Python 运行时缺少 transcribe.py：supported=true 但 ready=false + 明确错误与下一步。
	s := newVoiceService(root, &pythonVoiceRunner{})
	st := s.Status()
	if !st.ASR.Supported || st.ASR.Ready || st.ASR.ErrorCode != "asr_runtime_missing" || st.ASR.NextAction == "" || st.ASR.NextStep == "" {
		t.Fatalf("missing transcribe.py status wrong: %+v", st.ASR)
	}
	// 2) 仅支持说话/唱歌的运行时不谎称支持 ASR。
	sNo := newVoiceService(root, &fakeVoiceRunner{})
	if a := sNo.Status().ASR; a.Supported || a.Ready || a.ErrorCode != "asr_not_supported" || a.NextAction == "" {
		t.Fatalf("runner without ASR must report unsupported: %+v", a)
	}
	// 3) 注入真实 transcriber 能力：supported+ready，runtime 标注 injected（测试替身不等于真模型）。
	sYes := newVoiceService(root, &batch14VoiceRunner{text: "ok"})
	if a := sYes.Status().ASR; !a.Supported || !a.Ready || a.Runtime != "injected" {
		t.Fatalf("injected transcriber status wrong: %+v", a)
	}
	// 4) HTTP status 下发 asr 字段。
	r := httptest.NewRequest("POST", "/migration/voice", strings.NewReader(`{"action":"status"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	sNo.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("voice status not json: %v", err)
	}
	stMap, _ := out["status"].(map[string]any)
	asr, _ := stMap["asr"].(map[string]any)
	if asr == nil || asr["supported"] != false || asr["error_code"] != "asr_not_supported" {
		t.Fatalf("voice status HTTP missing truthful asr: %s", w.Body.String())
	}
	// 5) transcribe.py 存在但无 Python 运行时（或可用）都不得假报 ready：
	//    写入 transcribe.py 后若 Ready 则 runtime 注明 python:transcribe.py，否则 error_code 明确。
	_ = os.WriteFile(filepath.Join(root, "transcribe.py"), []byte("#!/usr/bin/env python3\n"), 0600)
	stPy := s.Status().ASR
	if stPy.Ready {
		if stPy.Runtime != "python:transcribe.py" || stPy.ErrorCode != "" {
			t.Fatalf("ready python ASR status wrong: %+v", stPy)
		}
	} else if stPy.ErrorCode == "" || stPy.NextAction == "" {
		t.Fatalf("not-ready python ASR status must explain why: %+v", stPy)
	}
}

func TestBatch15ActionRegistryOnlyDesktopControlNotAvailable(t *testing.T) {
	env := batch14NewEnv(t)
	var seen map[string]map[string]any
	seen = map[string]map[string]any{}
	for _, row := range env.eco.actions() {
		name, _ := row["name"].(string)
		seen[name] = row
	}
	// BATCH16: desktop_control 已接入现有真电脑操控驱动（受权限档约束），注册表不再有 not_available 占位项。
	if seen["desktop_control"] == nil || seen["desktop_control"]["availability"] != "implemented" {
		t.Fatalf("desktop_control should be implemented in BATCH16: %+v", seen["desktop_control"])
	}
	note := mustJSON(seen["desktop_control"])
	if !strings.Contains(note, "权限") || !strings.Contains(note, "status") {
		t.Fatalf("desktop_control note should carry permission gate + readonly status contract: %s", note)
	}
	for _, name := range []string{"probe_filesystem", "probe_filesystem_write", "desktop_session", "call_connector_tool", "mini_task_approval_list", "mini_task_approval_decide"} {
		if seen[name] == nil || seen[name]["availability"] != "implemented" {
			t.Fatalf("action %s should be implemented: %+v", name, seen[name])
		}
	}
	for name, row := range seen {
		if av, _ := row["availability"].(string); av == "not_available" || av == "coming_soon" || av == "placeholder" {
			t.Fatalf("unexpected unavailable action %s: %+v", name, row)
		}
	}
}
