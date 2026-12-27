package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batch7CorruptBackups(t *testing.T, path string) []string {
	t.Helper()
	entries, e := os.ReadDir(filepath.Dir(path))
	if e != nil {
		t.Fatal(e)
	}
	prefix := filepath.Base(path) + ".corrupt-"
	var out []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasPrefix(ent.Name(), prefix) {
			out = append(out, filepath.Join(filepath.Dir(path), ent.Name()))
		}
	}
	return out
}

func TestBatch7FailClosedCorruptBackupPresets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presets.dpapi")
	original := []byte("broken-truncated-presets")
	if e := os.WriteFile(path, original, 0600); e != nil {
		t.Fatal(e)
	}
	s := newPresetStore(path)
	callGET := func() (int, string) {
		r := httptest.NewRequest("GET", "/migration/provider-presets", nil)
		w := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	code1, body1 := callGET()
	if code1 != 500 || !strings.Contains(body1, `"recovered_backup":true`) || !strings.Contains(body1, `"recovered_file"`) {
		t.Fatalf("first corrupt GET: %d %s", code1, body1)
	}
	if raw, _ := os.ReadFile(path); string(raw) != string(original) {
		t.Fatal("original corrupt preset file was modified")
	}
	backups1 := batch7CorruptBackups(t, path)
	if len(backups1) != 1 {
		t.Fatalf("expected one backup, got %v", backups1)
	}
	if data, e := os.ReadFile(backups1[0]); e != nil || string(data) != string(original) {
		t.Fatalf("backup content mismatch: %q %v", data, e)
	}
	code2, body2 := callGET()
	if code2 != 500 || !strings.Contains(body2, `"recovered_backup":true`) {
		t.Fatalf("second corrupt GET: %d %s", code2, body2)
	}
	if backups2 := batch7CorruptBackups(t, path); len(backups2) != 1 || backups2[0] != backups1[0] {
		t.Fatalf("repeated read generated duplicate backup: %v -> %v", backups1, backups2)
	}
	// 修复后正常读取，标记清零
	if e := os.WriteFile(path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	_ = os.Remove(path)
	s.mu.Lock()
	e := s.storeLocked(map[string]presetConfig{"deepseek": {Key: "k", Model: "m"}})
	s.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	code3, body3 := callGET()
	if code3 != 200 || !strings.Contains(body3, `"configured":true`) || strings.Contains(body3, "recovered_backup") {
		t.Fatalf("repaired preset GET: %d %s", code3, body3)
	}
}

func TestBatch7FailClosedCorruptBackupProviderPreferencesJournal(t *testing.T) {
	dir := t.TempDir()
	// provider: 截断加密配置；重复读一份备份；原字节不变；修复后可读
	pp := filepath.Join(dir, "model.dpapi")
	raw := []byte{0x01, 0x02, 0x03, 0x04, 0x05}
	if e := os.WriteFile(pp, raw, 0600); e != nil {
		t.Fatal(e)
	}
	s := newProviderSettings(pp)
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest("GET", "/migration/provider", nil)
		w := httptest.NewRecorder()
		s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != 500 || !strings.Contains(w.Body.String(), `"recovered_backup":true`) ||
			!strings.Contains(w.Body.String(), `"recovered_file"`) {
			t.Fatalf("provider corrupt GET %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if got, _ := os.ReadFile(pp); string(got) != string(raw) {
		t.Fatal("provider corrupt file changed")
	}
	if b := batch7CorruptBackups(t, pp); len(b) != 1 {
		t.Fatalf("provider backups: %v", b)
	}
	s.mu.Lock()
	e := s.store(providerConfig{Endpoint: "https://example.com/v1", Model: "m", Key: "k"})
	s.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	if cfg, e := s.read(); e != nil || cfg.Model != "m" || s.recoveredBackup {
		t.Fatalf("provider repaired read: %+v %v", cfg, e)
	}

	// preferences: 损坏 JSON；重复读；修复；旧格式可读
	pref := filepath.Join(dir, "preferences.json")
	if e := os.WriteFile(pref, []byte(`{"appearance":"dark"`), 0600); e != nil {
		t.Fatal(e)
	}
	p := &preferences{path: pref}
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest("GET", "/migration/preferences", nil)
		w := httptest.NewRecorder()
		p.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != 500 || !strings.Contains(w.Body.String(), `"recovered_backup":true`) {
			t.Fatalf("preferences corrupt GET %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if got, _ := os.ReadFile(pref); string(got) != `{"appearance":"dark"` {
		t.Fatal("preferences corrupt file changed")
	}
	if b := batch7CorruptBackups(t, pref); len(b) != 1 {
		t.Fatalf("preferences backups: %v", b)
	}
	oldFormat := []byte(`{"appearance":"light","font_scale":2}`)
	if e := os.WriteFile(pref, oldFormat, 0600); e != nil {
		t.Fatal(e)
	}
	if v, e := p.read(); e != nil || v.Appearance != "light" || v.FontScale != 2 || p.recoveredBackup {
		t.Fatalf("preferences old format/repair read: %+v %v", v, e)
	}

	// update journal: 截断 JSON；重复 recover 一份备份；原字节不变；修复可读
	jp := filepath.Join(dir, "versions.json")
	jorig := []byte(`{"Current":{"Version":"1.3.20","Hash":"` + strings.Repeat("a", 64))
	if e := os.WriteFile(jp, jorig, 0600); e != nil {
		t.Fatal(e)
	}
	j := &updateJournal{path: jp}
	for i := 0; i < 2; i++ {
		if _, e := j.recover(); e == nil {
			t.Fatal("corrupt journal trusted")
		}
		st := j.recoveryStatus()
		if st["recovered_backup"] != true || st["recovered_file"] == "" {
			t.Fatalf("journal recovery status: %+v", st)
		}
	}
	if got, _ := os.ReadFile(jp); string(got) != string(jorig) {
		t.Fatal("journal corrupt file changed")
	}
	if b := batch7CorruptBackups(t, jp); len(b) != 1 {
		t.Fatalf("journal backups: %v", b)
	}
	// 修复后旧格式（updateJournalState JSON 字段名）可正常读取
	b := updateBuild{"1.3.20", strings.Repeat("a", 64), 20}
	if e := os.WriteFile(jp, nil, 0600); e != nil {
		t.Fatal(e)
	}
	_ = os.Remove(jp)
	if e := j.init(b); e != nil {
		t.Fatal(e)
	}
	if got, e := j.recover(); e != nil || got != b || j.recoveredBackup {
		t.Fatalf("journal repaired read: %+v %v", got, e)
	}
}

func TestBatch7FailClosedBackupFailureReported(t *testing.T) {
	old := durableBackupCorruptCopyFn
	durableBackupCorruptCopyFn = func(string, func() time.Time) (string, error) {
		return "", errors.New("disk read-only")
	}
	defer func() { durableBackupCorruptCopyFn = old }()
	path := filepath.Join(t.TempDir(), "preferences.json")
	if e := os.WriteFile(path, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	p := &preferences{path: path}
	if _, e := p.read(); e == nil || !strings.Contains(e.Error(), "备份失败") || !strings.Contains(e.Error(), "disk read-only") {
		t.Fatalf("backup failure must be reported, got %v", e)
	}
	st := p.recoveryStatus()
	if st["recovered_backup"] != false || st["recovered_backup_error"] != "disk read-only" {
		t.Fatalf("status after backup failure: %+v", st)
	}
	if b := batch7CorruptBackups(t, path); len(b) != 0 {
		t.Fatalf("fake backup created despite failure: %v", b)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "broken" {
		t.Fatal("original changed after backup failure")
	}
}

// 确保旧格式（无新增字段）仍可被 encoding/json 读取，避免数据格式回退。
func TestBatch7CorruptBackupOldFormatsReadable(t *testing.T) {
	p := filepath.Join(t.TempDir(), "preferences.json")
	old := `{"appearance":"system","font_scale":3}`
	if e := os.WriteFile(p, []byte(old), 0600); e != nil {
		t.Fatal(e)
	}
	pref := &preferences{path: p}
	if v, e := pref.read(); e != nil || v.Appearance != "system" || v.FontScale != 3 {
		t.Fatalf("old preferences format: %+v %v", v, e)
	}
	var raw map[string]any
	if e := json.Unmarshal([]byte(old), &raw); e != nil {
		t.Fatal(e)
	}
}
