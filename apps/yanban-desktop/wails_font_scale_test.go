package main

import (
	"io/fs"
	"strings"
	"testing"
)

// 字体大小六档必须全局生效（侧栏/设置/对话一起变），不能退回
// “第 5、6 档仅适用于对话区域”的旧行为：所有应用字号的入口
// 共用同一张缩放表、走整页 zoom，且不许再出现只放大对话区的
// 变量或文案。
func TestFontScaleAppliesGlobally(t *testing.T) {
	const scaleTable = "[0.87,0.94,1,1.07,1.16,1.29]"
	appliers := []string{
		"ui/task6-bridge.js",    // 主界面：启动应用 + 滑杆保存
		"ui/task16-bridge.js",   // 旧 Tauri 桥，与主界面同表
		"ui/wails-projects.js",  // 主界面早期应用
		"ui/wails-workbench.js", // 子页侧栏与内容
		"ui/wails-cloud.html",   // 外观设置页
	}
	for _, name := range appliers {
		data, err := fs.ReadFile(frontend, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		body := string(data)
		if !strings.Contains(body, scaleTable) {
			t.Errorf("%s: missing shared font scale table %s", name, scaleTable)
		}
		if !strings.Contains(body, "document.documentElement.style.zoom") {
			t.Errorf("%s: font scale must zoom the root element, not one region", name)
		}
		// body zoom 会让 100dvh 主区与 fixed 弹窗按倍数溢出视口。
		if strings.Contains(body, "body.style.zoom") {
			t.Errorf("%s: use root zoom, body zoom overflows the viewport", name)
		}
		if !strings.Contains(body, "--font-scale") {
			t.Errorf("%s: missing --font-scale variable", name)
		}
	}

	// 对话区单独缩放的旧机制与文案不许残留在任何字号相关文件里。
	for _, name := range append(appliers, "ui/index.html") {
		data, err := fs.ReadFile(frontend, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		body := string(data)
		for _, banned := range []string{
			"仅适用于对话区域",
			"only enlarge the conversation",
			"--yanban-chat-scale",
			"--wails-preview-scale",
		} {
			if strings.Contains(body, banned) {
				t.Errorf("%s: chat-only font scaling remnant %q", name, banned)
			}
		}
	}

	index, err := fs.ReadFile(frontend, "ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "调整侧栏、设置与对话等整个界面的字体大小。") {
		t.Error("index.html: font size description must say it applies to the whole interface")
	}

	// Wails 下滑杆保存必须走真实接口（没有 preferences_set 命令），
	// 且保留当前主题。
	task6, err := fs.ReadFile(frontend, "ui/task6-bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(task6), "fetch('/migration/preferences'") ||
		!strings.Contains(string(task6), "font_scale: step") {
		t.Error("task6-bridge.js: Wails font slider must persist via PUT /migration/preferences")
	}
}
