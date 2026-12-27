package main

import (
	"path/filepath"
	"testing"
)

// 1.3.25 合并契约：连接器 availability（腾讯文档业务工具已登记，
// 现 available；REA 卡恢复）、coming-soon 拒绝收集密钥/假启用、
// 微信登录默认端点。
func TestConnectorAvailabilityMergeContract(t *testing.T) {
	for _, id := range []string{"github", "tencent-docs", "qq-mail", "tencent-cloudbase", "rea-reverse"} {
		def, ok := connectorByID(id)
		if !ok || def.Availability != "available" || def.comingSoon() {
			t.Fatalf("%s def=%+v ok=%v", id, def, ok)
		}
	}
	soon := connectorDef{ID: "x", Name: "X", Availability: "coming_soon",
		AvailabilityNote: "即将推出",
		Fields:           []connectorField{{Key: "k", Label: "密钥", Type: "password", Secret: true}}}
	s := &connectorStore{path: filepath.Join(t.TempDir(), "c.json"),
		getenv: func(string) string { return "" }}
	_, _, reason, _ := s.configureState(soon, connectorState{}, map[string]string{"k": "v"})
	if reason != "coming_soon_secret" {
		t.Fatalf("secret refusal reason=%q", reason)
	}
	if connectorViewOf(soon, connectorState{Enabled: true}).Enabled {
		t.Fatal("coming-soon must not surface as enabled")
	}
	if got := customConnectorDef(customConnectorRecord{ID: "custom-1", Name: "c"}); got.Availability != "available" {
		t.Fatalf("custom availability=%q", got.Availability)
	}
}

func TestMiniQRDefaultEndpointMerge(t *testing.T) {
	t.Setenv("YANBAN_WECHAT_AUTH_URL", "")
	d := newMiniQRDesktop(filepath.Join(t.TempDir(), "wechat-session.dpapi"))
	if d.svc == nil || d.view().State == "unconfigured" {
		t.Fatal("shipped build must default to the live login endpoint")
	}
	t.Setenv("YANBAN_WECHAT_AUTH_URL", "not-a-url")
	if newMiniQRDesktop(filepath.Join(t.TempDir(), "x.dpapi")).svc != nil {
		t.Fatal("explicit invalid override must stay unconfigured")
	}
}
