package main

import (
	"io/fs"
	"strings"
	"testing"
)

// 连接器页契约（2026-12-26 主人反馈「字体图标太大了不协调功能也没用」）：
// 尺寸与插件页专家/技能同一套；数据走后端真接口；没真接通明标即将推出，
// 点卡直达配置、授权真跳转，不许假「已连接」/假连接动画复活。
func TestConnectorPageSizesAndHonestWiring(t *testing.T) {
	read := func(name string) string {
		data, err := fs.ReadFile(frontend, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(data)
	}
	index := read("ui/index.html")
	css := read("ui/connectors.css")
	js := read("ui/connectors.js")
	pluginsCSS := read("ui/wails-plugins.css")
	pluginsJS := read("ui/wails-plugins-data.js")

	// 主界面必须加载连接器模块（否则又回到 index 写死的假状态）。
	for _, want := range []string{
		`<link rel="stylesheet" href="connectors.css">`,
		`<script src="connectors.js"></script>`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// 图标 32 与技能 .plug-icon 一致，弹窗 40；46x48/52 的大图标不许回来。
	if strings.Contains(index, ".conn-tile{width:46px") ||
		strings.Contains(index, ".plug-modal-head .conn-tile{width:52px") {
		t.Error("index.html: connector tile back to oversized 46/52px")
	}
	for _, want := range []string{
		".cn-item .conn-tile{width:32px;height:32px",
		".cn-item .plug-name{font-size:14.5px",
		".cn-item .plug-desc{font-size:13px",
		".cn-item .plug-meta{font-size:12.5px",
		".cn-modal-head .conn-tile{width:40px;height:40px",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("connectors.css missing %q", want)
		}
	}
	// 子页连接器列表同套字号，不用正文大字。
	for _, want := range []string{
		"#connectorList .cn-name{font-size:14.5px",
		"#connectorList .cn-desc{font-size:13px",
		"#connectorList .cn-meta{font-size:12.5px",
	} {
		if !strings.Contains(pluginsCSS, want) {
			t.Errorf("wails-plugins.css missing %q", want)
		}
	}
	// 真接通：列表/配置/授权都走后端；点卡进配置；授权真打开 URL。
	for _, want := range []string{
		"fetch('/migration/connectors'",
		"action: 'list'", "action: 'configure'", "action: 'authorize'",
		"window.renderConnectors", "window.openConnectorModal",
		"data-connector-id", "data-conn-config",
		"window.open(r.authorize_url, '_blank')",
		"即将推出",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("connectors.js missing %q", want)
		}
	}
	for _, want := range []string{
		"action:'authorize'", "window.open(r.authorize_url, '_blank')",
		"即将推出", "input.disabled = true",
	} {
		if !strings.Contains(pluginsJS, want) {
			t.Errorf("wails-plugins-data.js missing %q", want)
		}
	}
	// 不装假：连接器模块不许出现定时假连接与旧 Tauri IPC。
	for _, banned := range []string{"setTimeout", "connector_directory", "__TAURI__.core.invoke"} {
		if strings.Contains(js, banned) {
			t.Errorf("connectors.js contains banned fake/legacy %q", banned)
		}
	}
	// 密钥字段：已真接通（available）可填并 DPAPI 保存；即将推出期间禁用
	// 并明说暂不收集（腾讯文档 OAuth 两项后端放行除外）。留空不改已存
	// 密钥——collect 必须跳过空密钥，绝不发空串把已存密钥清掉。
	for _, want := range []string{
		"disabled placeholder=\"即将推出，暂不收集\"",
		"c.availability === 'available'",
		"data-cn-secret",
		"input.dataset.cnSecret && v === ''",
		"id=\"cnToggle\"",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("connectors.js missing %q", want)
		}
	}
	for _, want := range []string{
		"input.dataset.cnSecret && v === ''",
		"dataset.cnSecret",
	} {
		if !strings.Contains(pluginsJS, want) {
			t.Errorf("wails-plugins-data.js missing %q", want)
		}
	}
}
