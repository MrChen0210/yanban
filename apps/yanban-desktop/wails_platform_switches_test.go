package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPlatformProxyFuncModes(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1", nil)
	local, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:3425/v1", nil)

	if err := platformApplyProxy(settings{ProxyMode: "direct"}); err != nil {
		t.Fatal(err)
	}
	if u, _ := platformProxyFunc(req); u != nil {
		t.Fatalf("direct 不应走代理: %v", u)
	}

	if err := platformApplyProxy(settings{ProxyMode: "manual", ProxyURL: "http://127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	u, err := platformProxyFunc(req)
	if err != nil || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatalf("manual 应走填写代理: %v %v", u, err)
	}
	if u, _ := platformProxyFunc(local); u != nil {
		t.Fatalf("回环地址永不走代理: %v", u)
	}

	if err := platformApplyProxy(settings{ProxyMode: "manual", ProxyURL: "not-a-proxy"}); err == nil {
		t.Fatal("不合法代理地址应报错并回退直连")
	}
	if u, _ := platformProxyFunc(req); u != nil {
		t.Fatalf("不合法代理应回退直连: %v", u)
	}
	_ = platformApplyProxy(settings{ProxyMode: "direct"})
}

func TestSkillAutoUpdateDue(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if !skillAutoUpdateDue(dir, now) {
		t.Fatal("无戳记应到期")
	}
	stamp := skillAutoUpdateStampPath(dir)
	if err := os.WriteFile(stamp, []byte(now.Format(time.RFC3339)), 0o600); err != nil {
		t.Fatal(err)
	}
	if skillAutoUpdateDue(dir, now.Add(time.Hour)) {
		t.Fatal("24h 内不应重复自动更新")
	}
	if !skillAutoUpdateDue(dir, now.Add(25*time.Hour)) {
		t.Fatal("超过 24h 应到期")
	}
}

func TestReadFileAttachment(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "note.md")
	if err := os.WriteFile(good, []byte("# 标题\n正文"), 0o600); err != nil {
		t.Fatal(err)
	}
	att, err := readFileAttachment(good)
	if err != nil || att["name"] != "note.md" || att["text"] == "" {
		t.Fatalf("附件读取失败: %v %v", att, err)
	}
	bad := filepath.Join(dir, "x.exe")
	_ = os.WriteFile(bad, []byte("MZ"), 0o600)
	if _, err := readFileAttachment(bad); err == nil {
		t.Fatal("不支持类型应报错")
	}
}

func TestBlockedAppMatch(t *testing.T) {
	if hit := blockedAppMatch("WeChat.exe", []string{"微信", "WeChat"}); hit != "WeChat" {
		t.Fatalf("应命中 WeChat: %q", hit)
	}
	if hit := blockedAppMatch("notepad.exe", []string{"微信"}); hit != "" {
		t.Fatalf("不应命中: %q", hit)
	}
	if hit := blockedAppMatch("", []string{"微信"}); hit != "" {
		t.Fatalf("无前台应用不应命中: %q", hit)
	}
}

func TestNotifyScheduleFinishedGate(t *testing.T) {
	dir := t.TempDir()
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	on := true
	if err := prefs.write(settings{TimedTaskNotify: &on}); err != nil {
		t.Fatal(err)
	}
	sent := 0
	platformSetNotifier(func(title, body string) error { sent++; return nil })
	defer platformSetNotifier(nil)
	notifyScheduleFinished(prefs, "日报", true, "完成")
	if sent != 1 {
		t.Fatalf("开关开应发通知: %d", sent)
	}
	off := false
	if err := prefs.write(settings{TimedTaskNotify: &off}); err != nil {
		t.Fatal(err)
	}
	notifyScheduleFinished(prefs, "日报", true, "完成")
	if sent != 1 {
		t.Fatalf("开关关不应发通知: %d", sent)
	}
}
