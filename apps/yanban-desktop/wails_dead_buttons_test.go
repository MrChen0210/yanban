package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIConfigSaveSecretMaskedAndPreserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("providerProtect 是 Windows DPAPI，非 Windows 无安全存储（与模型密钥同约束）")
	}
	dir := t.TempDir()
	m := newCLIManager(dir, func(string) (string, error) { return "/bin/true", nil })
	label := "我的 Codex"
	env := []cliEnvEntry{{Key: "FOO", Value: "bar"}, {Key: "MY_API_KEY", Value: "sk-secret"}}
	view, err := m.updateCLIConfig("codex", cliConfigPatch{Label: &label, Env: &env})
	if err != nil {
		t.Fatal(err)
	}
	if view.Label != label || len(view.Env) != 2 {
		t.Fatalf("view = %+v", view)
	}
	for _, e := range view.Env {
		if e.Key == "MY_API_KEY" && (e.Value != "" || !e.Secret) {
			t.Fatalf("secret env echoed: %+v", e)
		}
	}
	// 密钥空值保存 = 保留原值；落盘文件不含明文密钥。
	env2 := []cliEnvEntry{{Key: "MY_API_KEY", Value: ""}}
	if _, err := m.updateCLIConfig("codex", cliConfigPatch{Env: &env2}); err != nil {
		t.Fatal(err)
	}
	cfg := m.cliConfig("codex")
	if len(cfg.Env) != 1 || cfg.Env[0].Value != "sk-secret" {
		t.Fatalf("secret not preserved: %+v", cfg.Env)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "provider-config.dpapi"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-secret") {
		t.Fatal("secret stored in plaintext")
	}
	// 隔离目录变量拒绝覆盖。
	bad := []cliEnvEntry{{Key: "CODEX_HOME", Value: "C:\\x"}}
	if _, err := m.updateCLIConfig("codex", cliConfigPatch{Env: &bad}); err == nil {
		t.Fatal("CODEX_HOME override accepted")
	}
	// 路径必须存在。
	missing := filepath.Join(dir, "nope.exe")
	if _, err := m.updateCLIConfig("codex", cliConfigPatch{Executable: &missing}); err == nil {
		t.Fatal("missing executable accepted")
	}
}

func TestKnowledgeAutoIngestTogglePersists(t *testing.T) {
	dir := t.TempDir()
	s := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	if s.autoIngestEnabled() {
		t.Fatal("default should be off")
	}
	if err := s.setAutoIngest(true); err != nil {
		t.Fatal(err)
	}
	if !s.autoIngestEnabled() {
		t.Fatal("toggle not persisted")
	}
}

func TestAttachmentAddImageAndText(t *testing.T) {
	dir := t.TempDir()
	handler := attachmentAddMiddleware(dir)(http.NotFoundHandler())
	post := func(name string, content []byte) map[string]any {
		body, _ := json.Marshal(map[string]string{
			"name": name, "base64": base64.StdEncoding.EncodeToString(content),
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/migration/attachment-add", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("bad json %s", rec.Body.String())
		}
		out["_status"] = float64(rec.Code)
		return out
	}
	img := post("截图.png", []byte{0x89, 'P', 'N', 'G'})
	if img["kind"] != "image" || img["path"] == "" {
		t.Fatalf("image = %v", img)
	}
	if _, err := os.Stat(img["path"].(string)); err != nil {
		t.Fatal("image not on disk", err)
	}
	txt := post("笔记.md", []byte("# 氟含量\n0.8 mg/L"))
	if txt["kind"] != "text" || !strings.Contains(txt["text"].(string), "氟含量") {
		t.Fatalf("text = %v", txt)
	}
	again := post("笔记.md", []byte("# 氟含量\n0.8 mg/L"))
	if again["deduplicated"] != true {
		t.Fatalf("dedupe = %v", again)
	}
	bad := post("程序.exe", []byte("MZ"))
	if bad["_status"] != float64(http.StatusUnsupportedMediaType) {
		t.Fatalf("exe = %v", bad)
	}
}

func TestControlModeAndPauseEnforced(t *testing.T) {
	s := newControlService(nil)
	if _, err := s.SetMode("plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetMode("bogus"); err == nil {
		t.Fatal("bogus mode accepted")
	}
	// plan 模式键鼠拒绝（在授权检查之前给出模式原因）。
	if _, err := s.Perform(t.Context(), controlAction{Kind: "click"}); err == nil ||
		!strings.Contains(err.Error(), "只规划") {
		t.Fatalf("plan perform err = %v", err)
	}
	s.SetPaused(true)
	if _, _, _, err := s.Capture(t.Context()); err == nil || !strings.Contains(err.Error(), "暂停") {
		t.Fatalf("paused capture err = %v", err)
	}
	snap := s.SetPaused(false)
	if snap.Paused || snap.Mode != "plan" {
		t.Fatalf("snapshot = %+v", snap)
	}
}
