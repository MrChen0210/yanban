package main

// Rust→Go 移植一组测试：plugins.rs + plugins_ipc.rs / device_ipc.rs /
// voice_engine.rs。真文件系统、真技能库、真 SQLite 设备注册表、
// 假 voxcpm2-cli 脚本端到端；Windows 专属路径（SAPI 真识别、
// voxcpm2-cli 真推理）不在本机验，见报告未验项。

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---------- plugins ----------

func testPluginManifest() *pluginManifest {
	return &pluginManifest{
		SchemaVersion: 1, ID: "demo-plugin", Name: "演示插件", Version: "1.2.3",
		Description: "演示用", Author: "作者甲", Category: "工具",
		Skills: []pluginSkillManifest{
			{Name: "技能一", Description: "做一件事", Instructions: "按步骤做一件事。", Category: "效率"},
			{Name: "技能二", Instructions: "做另一件事。"},
		},
	}
}

func TestPluginManifestValidate(t *testing.T) {
	if err := validatePluginManifest(testPluginManifest()); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		mutate func(*pluginManifest)
		want   string
	}{
		{func(m *pluginManifest) { m.SchemaVersion = 2 }, "版本必须是 1"},
		{func(m *pluginManifest) { m.ID = "Bad_ID" }, "插件 ID"},
		{func(m *pluginManifest) { m.ID = strings.Repeat("a", 65) }, "插件 ID"},
		{func(m *pluginManifest) { m.Name = "  " }, "插件名称"},
		{func(m *pluginManifest) { m.Version = "1.2" }, "语义化版本"},
		{func(m *pluginManifest) { m.Version = "01.2.3" }, "语义化版本"},
		{func(m *pluginManifest) { m.Skills = nil }, "1–32 个技能"},
		{func(m *pluginManifest) { m.Skills[0].Instructions = "" }, "名称或正文无效"},
		{func(m *pluginManifest) { m.Skills[0].Name = strings.Repeat("x", 161) }, "名称或正文无效"},
	}
	for _, c := range cases {
		m := testPluginManifest()
		c.mutate(m)
		if err := validatePluginManifest(m); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("want %q, got %v", c.want, err)
		}
	}
	for _, v := range []string{"0.0.0", "1.2.3-alpha.1", "1.2.3+build.5", "10.20.30"} {
		if !pluginValidSemver(v) {
			t.Fatalf("semver %q should pass", v)
		}
	}
	for _, v := range []string{"", "1.2.3.4", "v1.2.3", "1.2.x", "1.2.3-", "1.2.3+"} {
		if pluginValidSemver(v) {
			t.Fatalf("semver %q should fail", v)
		}
	}
}

func TestPluginSkillsFromManifest(t *testing.T) {
	skills, err := pluginSkillsFromManifest(testPluginManifest())
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 2 || skills[0].ID != "plugin-demo-plugin-1" || skills[1].ID != "plugin-demo-plugin-2" {
		t.Fatalf("ids: %+v", skills)
	}
	if skills[1].Description != "技能二" || skills[1].Category != "插件" {
		t.Fatalf("defaults: %+v", skills[1])
	}
	if !strings.Contains(skills[0].Trigger, "演示插件") ||
		!strings.Contains(skills[0].License, "作者甲") {
		t.Fatalf("trigger/license: %+v", skills[0])
	}
	md := skills[0].markdown()
	if name, _ := parseSkillMeta(md); name != skills[0].ID {
		t.Fatalf("markdown name=%q", name)
	}
	if _, _, err := validateSkillManifestText([]byte(md)); err != nil {
		t.Fatalf("markdown must pass Go skill validation: %v", err)
	}
	// 正文含保留分隔符应拒绝（Skill::validate）。
	m := testPluginManifest()
	m.Skills[0].Instructions = "x </yanban-skills> y"
	if _, err := pluginSkillsFromManifest(m); err == nil {
		t.Fatal("reserved separator must fail")
	}
}

func TestPluginManifestFromBytes(t *testing.T) {
	raw, _ := json.Marshal(testPluginManifest())
	m, err := pluginManifestFromBytes("p.json", raw)
	if err != nil || m.ID != "demo-plugin" {
		t.Fatalf("%v %+v", err, m)
	}
	if _, err := pluginManifestFromBytes("p.txt", raw); err == nil ||
		!strings.Contains(err.Error(), ".json manifest") {
		t.Fatalf("ext: %v", err)
	}
	if _, err := pluginManifestFromBytes("p.json", []byte("{")); err == nil {
		t.Fatal("bad json must fail")
	}
	if _, err := pluginManifestFromBytes("p.json", []byte(`{"schema_version":1}`)); err == nil {
		t.Fatal("missing required fields must fail")
	}
	if _, err := pluginManifestFromBytes("p.json", make([]byte, 2*1024*1024+1)); err == nil ||
		!strings.Contains(err.Error(), "2 MiB") {
		t.Fatalf("oversize: %v", err)
	}
	// ZIP 内 plugin.json。
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("plugin.json")
	_, _ = w.Write(raw)
	_ = zw.Close()
	m, err = pluginManifestFromBytes("p.zip", buf.Bytes())
	if err != nil || m.ID != "demo-plugin" {
		t.Fatalf("zip: %v %+v", err, m)
	}
	// ZIP 缺 plugin.json / 路径穿越。
	buf.Reset()
	zw = zip.NewWriter(&buf)
	w, _ = zw.Create("../evil.json")
	_, _ = w.Write(raw)
	_ = zw.Close()
	if _, err := pluginManifestFromBytes("p.zip", buf.Bytes()); err == nil {
		t.Fatal("traversal zip must fail")
	}
	buf.Reset()
	zw = zip.NewWriter(&buf)
	w, _ = zw.Create("readme.md")
	_, _ = w.Write([]byte("hi"))
	_ = zw.Close()
	if _, err := pluginManifestFromBytes("p.zip", buf.Bytes()); err == nil ||
		!strings.Contains(err.Error(), "缺少 plugin.json") {
		t.Fatalf("missing manifest: %v", err)
	}
}

func TestPluginStoreRoundtrip(t *testing.T) {
	dir := t.TempDir()
	store, err := openPluginStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v := store.view(); len(v.Plugins) != 0 || !strings.HasSuffix(v.RegistryPath, "registry.json") {
		t.Fatalf("view: %+v", v)
	}
	m := testPluginManifest()
	rec, err := store.recordInstall(m, []string{"plugin-demo-plugin-1"}, 12345)
	if err != nil || rec.InstalledAtMs != 12345 {
		t.Fatalf("%v %+v", err, rec)
	}
	if _, err := store.recordInstall(m, nil, 1); err == nil ||
		!strings.Contains(err.Error(), "已安装") {
		t.Fatalf("dup: %v", err)
	}
	if err := store.archiveManifest(m.ID, m); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "packages", m.ID, "plugin.json")); err != nil {
		t.Fatal(err)
	}
	// 重开读回（与 serde 同形）。
	store2, err := openPluginStore(dir)
	if err != nil || len(store2.view().Plugins) != 1 ||
		store2.view().Plugins[0].SkillIDs[0] != "plugin-demo-plugin-1" {
		t.Fatalf("reopen: %v %+v", err, store2.view())
	}
	removed, err := store2.remove(m.ID)
	if err != nil || removed.ID != m.ID {
		t.Fatalf("remove: %v %+v", err, removed)
	}
	store2.removeArchive(m.ID)
	if _, err := os.Stat(filepath.Join(dir, "packages", m.ID)); !os.IsNotExist(err) {
		t.Fatal("archive dir must be gone")
	}
	if _, err := store2.remove(m.ID); err == nil || !strings.Contains(err.Error(), "找不到插件") {
		t.Fatalf("remove again: %v", err)
	}
	// 损坏注册表如实报错。
	if err := os.WriteFile(filepath.Join(dir, "registry.json"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openPluginStore(dir); err == nil || !strings.Contains(err.Error(), "格式无效") {
		t.Fatalf("corrupt: %v", err)
	}
}

func testEcosystemWithSkills(t *testing.T) (*ecosystemService, string) {
	t.Helper()
	dir := t.TempDir()
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	return newEcosystemService(dir, nil, nil, nil, skills), dir
}

func TestPluginActionsUploadRemove(t *testing.T) {
	s, dir := testEcosystemWithSkills(t)
	raw, _ := json.Marshal(testPluginManifest())

	// plugin_view 空。
	v, handled, err := s.action("desktop", "plugin_view", json.RawMessage(`{}`))
	if !handled || err != nil || len(v.(pluginView).Plugins) != 0 {
		t.Fatalf("view: %v %v %+v", handled, err, v)
	}
	// plugin_upload（base64）。
	params, _ := json.Marshal(map[string]any{
		"filename": "demo.json",
		"bytes":    base64.StdEncoding.EncodeToString(raw),
	})
	v, handled, err = s.action("desktop", "plugin_upload", params)
	if !handled || err != nil {
		t.Fatalf("upload: %v %v", handled, err)
	}
	view := v.(pluginView)
	if len(view.Plugins) != 1 || len(view.Plugins[0].SkillIDs) != 2 {
		t.Fatalf("view after upload: %+v", view)
	}
	// 技能真进技能库。
	rows, err := s.skills.list()
	if err != nil || len(rows) != 2 {
		t.Fatalf("skills list: %v %+v", err, rows)
	}
	// 重复上传拒绝且不重复装技能。
	if _, _, err := s.action("desktop", "plugin_upload", params); err == nil ||
		!strings.Contains(err.Error(), "已安装") {
		t.Fatalf("dup upload: %v", err)
	}
	if rows, _ := s.skills.list(); len(rows) != 2 {
		t.Fatalf("skills after dup: %+v", rows)
	}
	// plugin_remove（pluginId 别名）：技能真消失、注册表空、归档删。
	v, _, err = s.action("desktop", "plugin_remove", json.RawMessage(`{"pluginId":"demo-plugin"}`))
	if err != nil || len(v.(pluginView).Plugins) != 0 {
		t.Fatalf("remove: %v %+v", err, v)
	}
	if rows, _ := s.skills.list(); len(rows) != 0 {
		t.Fatalf("skills after remove: %+v", rows)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugins-v1", "packages", "demo-plugin")); !os.IsNotExist(err) {
		t.Fatal("archive must be removed")
	}
	// 数字数组 bytes 形状也能装。
	nums := make([]int, len(raw))
	for i, b := range raw {
		nums[i] = int(b)
	}
	params, _ = json.Marshal(map[string]any{"filename": "demo.json", "bytes": nums})
	if _, _, err := s.action("desktop", "plugin_upload", params); err != nil {
		t.Fatalf("array upload: %v", err)
	}
	// 无效 manifest 不留半成品。
	bad := testPluginManifest()
	bad.ID = "other-plugin"
	bad.Skills[0].Instructions = strings.Repeat("x", 48*1024+1)
	badRaw, _ := json.Marshal(bad)
	params, _ = json.Marshal(map[string]any{
		"filename": "bad.json", "bytes": base64.StdEncoding.EncodeToString(badRaw),
	})
	if _, _, err := s.action("desktop", "plugin_upload", params); err == nil {
		t.Fatal("bad manifest must fail")
	}
	if rows, _ := s.skills.list(); len(rows) != 2 {
		t.Fatalf("no partial install expected: %+v", rows)
	}
}

func TestPluginRemoveKeepsModifiedSkillDisabled(t *testing.T) {
	s, _ := testEcosystemWithSkills(t)
	raw, _ := json.Marshal(testPluginManifest())
	params, _ := json.Marshal(map[string]any{
		"filename": "demo.json", "bytes": base64.StdEncoding.EncodeToString(raw),
	})
	if _, _, err := s.action("desktop", "plugin_upload", params); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.skills.list()
	var key string
	for _, r := range rows {
		if r.ID == "plugin-demo-plugin-1" {
			key = r.Key
		}
	}
	if key == "" {
		t.Fatalf("rows: %+v", rows)
	}
	skillPath := filepath.Join(s.skills.root, key, "SKILL.md")
	body, _ := os.ReadFile(skillPath)
	if err := os.WriteFile(skillPath, append(body, []byte("\n本地改动\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	v, _, err := s.action("desktop", "plugin_remove", json.RawMessage(`{"plugin_id":"demo-plugin"}`))
	if err != nil {
		t.Fatal(err)
	}
	out, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("expected kept map, got %T", v)
	}
	kept, _ := out["kept_modified_skills"].([]string)
	if len(kept) != 1 || kept[0] != "plugin-demo-plugin-1" {
		t.Fatalf("kept: %+v", out)
	}
	// 改过的副本文件保留，未改的技能真删；改过的副本因完整性校验
	// 不再出现在技能列表（loadLocked 哈希不符即过滤），工具集真消失。
	if _, err := os.Stat(skillPath); err != nil {
		t.Fatal("modified copy must survive")
	}
	rows, _ = s.skills.list()
	if len(rows) != 0 {
		t.Fatalf("rows after: %+v", rows)
	}
	// 且被禁用，不进任务工具集。
	s.mu.Lock()
	st, err := s.loadStateLocked()
	s.mu.Unlock()
	if err != nil || !hasString(st.SkillPolicy.Disabled, "plugin-demo-plugin-1") {
		t.Fatalf("disabled: %v %+v", err, st.SkillPolicy)
	}
}

// ---------- device_ipc ----------

func testDeviceService(t *testing.T, deviceRemote bool) (*deviceIPCService, *pairingDeviceStore, context.CancelFunc) {
	t.Helper()
	dir := t.TempDir()
	store, err := openPairingDeviceStore(filepath.Join(dir, "yanban.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	host := newPairingDeviceHost(store, port, devicePairingHandler)
	ctx, cancel := context.WithCancel(context.Background())
	go host.Start(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ready, _ := host.Status()["local_ready"].(bool); ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	prefs := &preferences{path: filepath.Join(dir, "preferences.json")}
	var v settings
	normalizeSettings(&v)
	v.DeviceRemote = &deviceRemote
	if err := prefs.write(v); err != nil {
		t.Fatal(err)
	}
	return newDeviceIPCService(host, prefs), store, cancel
}

func TestDeviceIPCSnapshotAndPairing(t *testing.T) {
	svc, store, cancel := testDeviceService(t, true)
	defer cancel()
	var key [32]byte
	rec, err := store.Add("Pixel 9", "phone", "Android 15", "", "tag-test-1", key)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := svc.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap["enabled"] != true || snap["mobile_available"] != false ||
		snap["remote_plugin_version"] != "1.1.0.98" ||
		snap["remote_plugin_component"] != "研伴 Remote" {
		t.Fatalf("snapshot: %+v", snap)
	}
	local := snap["local"].(map[string]any)
	if local["id"] != "local-windows" || local["can_disconnect"] != false ||
		local["version"] != currentVersion() {
		t.Fatalf("local: %+v", local)
	}
	devices := snap["devices"].([]map[string]any)
	if len(devices) != 1 || devices[0]["kind_label"] != "手机" ||
		devices[0]["connected"] != true || devices[0]["can_disconnect"] != true {
		t.Fatalf("devices: %+v", devices)
	}
	if sig := svc.signature(); !strings.HasPrefix(sig, rec.ID+":") {
		t.Fatalf("signature: %q", sig)
	}
	// 配对邀请：6 位码。
	invite, err := svc.pairingBegin(nil)
	if err != nil || len(invite["code"].(string)) != 6 {
		t.Fatalf("invite: %v %+v", err, invite)
	}
	status, err := svc.pairingStatus()
	if err != nil || status["enabled"] != true || status["pending"] == nil {
		t.Fatalf("status: %v %+v", err, status)
	}
	// 断开：本机拒绝、未知拒绝、真设备撤销后列表空。
	if _, err := svc.disconnect("local-windows"); err == nil ||
		!strings.Contains(err.Error(), "不能断开") {
		t.Fatalf("disconnect local: %v", err)
	}
	if _, err := svc.disconnect("nope"); err == nil ||
		!strings.Contains(err.Error(), "不存在或已断开") {
		t.Fatalf("disconnect unknown: %v", err)
	}
	snap, err = svc.disconnect(rec.ID)
	if err != nil || len(snap["devices"].([]map[string]any)) != 0 {
		t.Fatalf("disconnect: %v %+v", err, snap)
	}
}

func TestDeviceIPCDisabledAndMiddleware(t *testing.T) {
	svc, _, cancel := testDeviceService(t, false)
	defer cancel()
	if _, err := svc.pairingBegin(nil); err == nil ||
		!strings.Contains(err.Error(), "已关闭") {
		t.Fatalf("disabled begin: %v", err)
	}
	handler := svc.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fallthrough", 404)
	}))
	req := httptest.NewRequest("POST", "/migration/device",
		strings.NewReader(`{"action":"device_list"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"local-windows"`) {
		t.Fatalf("middleware list: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/migration/device",
		strings.NewReader(`{"action":"device_pairing_begin","relay":null}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "已关闭") {
		t.Fatalf("middleware begin disabled: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/other", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("fallthrough: %d", rec.Code)
	}
}

func TestDeviceHostPortEnv(t *testing.T) {
	t.Setenv("YANBAN_DEVICE_PORT", "")
	if deviceHostPort() != 3475 {
		t.Fatal("default port")
	}
	t.Setenv("YANBAN_DEVICE_PORT", "4567")
	if deviceHostPort() != 4567 {
		t.Fatal("env port")
	}
	t.Setenv("YANBAN_DEVICE_PORT", "80")
	if deviceHostPort() != 3475 {
		t.Fatal("privileged port rejected")
	}
	t.Setenv("YANBAN_DEVICE_PORT", "abc")
	if deviceHostPort() != 3475 {
		t.Fatal("bad port rejected")
	}
}

func TestDevicePairingHandler(t *testing.T) {
	out, err := devicePairingHandler(context.Background(), "device_status", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["type"] != "device_status" || m["version"] != currentVersion() {
		t.Fatalf("status event: %+v", m)
	}
	if _, err := devicePairingHandler(context.Background(), "bogus", nil, nil); err == nil ||
		!strings.Contains(err.Error(), "未知设备操作") {
		t.Fatalf("unknown method: %v", err)
	}
	// command 校验层真跑，执行如实报错。
	_, err = devicePairingHandler(context.Background(), "device_command",
		map[string]any{"action": "pause", "task_id": float64(1)}, nil)
	if err == nil || !strings.Contains(err.Error(), "尚未接通") {
		t.Fatalf("command exec: %v", err)
	}
}

// ---------- voice_engine ----------

func TestVoicePresetStyleSeed(t *testing.T) {
	if voiceStyledText("你好", "gentle_female", 0.75) != "(温柔安静、语速偏慢的年轻女性声音，语速慢)你好" {
		t.Fatal(voiceStyledText("你好", "gentle_female", 0.75))
	}
	if voicePresetStyle("unknown") != voicePresetStyle("life_jiejie") {
		t.Fatal("default preset")
	}
	seeds := map[string]uint32{"gentle_female": 73, "news_anchor": 91, "english_female": 131, "life_jiejie": 42}
	for preset, want := range seeds {
		if voiceSeedForPreset(preset) != want {
			t.Fatalf("seed %s", preset)
		}
	}
}

func TestFindVoxCPM2CLI(t *testing.T) {
	dir := t.TempDir()
	oldExe := voiceEngineExePath
	voiceEngineExePath = func() (string, error) { return filepath.Join(dir, "app", "yanban.exe"), nil }
	defer func() { voiceEngineExePath = oldExe }()
	t.Setenv("YANBAN_VOXCPM2_CLI", "")
	if cli, note := findVoxCPM2CLI(dir); cli != "" || !strings.Contains(note, "未找到 voxcpm2-cli") {
		t.Fatalf("missing: %q %q", cli, note)
	}
	engineDir := filepath.Join(dir, "voice-engine")
	if err := os.MkdirAll(engineDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cliPath := filepath.Join(engineDir, "voxcpm2-cli.exe")
	if err := os.WriteFile(cliPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if cli, _ := findVoxCPM2CLI(dir); cli != cliPath {
		t.Fatalf("found: %q", cli)
	}
	// 环境变量优先。
	envCLI := filepath.Join(dir, "custom-cli.exe")
	if err := os.WriteFile(envCLI, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YANBAN_VOXCPM2_CLI", envCLI)
	if cli, _ := findVoxCPM2CLI(dir); cli != envCLI {
		t.Fatalf("env first: %q", cli)
	}
}

func sinePCM(sr int, seconds, freq, amp float64) []float32 {
	n := int(float64(sr) * seconds)
	pcm := make([]float32, n)
	for i := range pcm {
		pcm[i] = float32(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(sr)))
	}
	return pcm
}

func TestVoiceWAVRoundtripAndParse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.wav")
	orig := voiceSynthOutput{SampleRate: 16000, PCM: sinePCM(16000, 0.5, 440, 0.5)}
	if err := voiceEngineWriteWAV(path, orig); err != nil {
		t.Fatal(err)
	}
	parsed, err := voiceEngineParseWAV(path)
	if err != nil || parsed.SampleRate != 16000 || len(parsed.PCM) != len(orig.PCM) {
		t.Fatalf("roundtrip: %v %+v", err, parsed.SampleRate)
	}
	if math.Abs(float64(parsed.PCM[100]-orig.PCM[100])) > 0.001 {
		t.Fatal("pcm drift")
	}
	if _, err := voiceEngineParseWAVBytes([]byte("not wav")); err == nil {
		t.Fatal("bad wav must fail")
	}
	if _, err := voiceEngineParseWAV(filepath.Join(dir, "missing.wav")); err == nil ||
		!strings.Contains(err.Error(), "无法读取") {
		t.Fatalf("missing: %v", err)
	}
}

func TestVoiceTrimNormalizePlausible(t *testing.T) {
	sr := uint32(16000)
	pcm := make([]float32, 0, 48000)
	pcm = append(pcm, make([]float32, 16000)...)
	pcm = append(pcm, sinePCM(16000, 1, 440, 0.5)...)
	pcm = append(pcm, make([]float32, 16000)...)
	trimmed := voiceTrimSilence(voiceSynthOutput{SampleRate: sr, PCM: pcm})
	if len(trimmed.PCM) >= len(pcm) || len(trimmed.PCM) < 16000 {
		t.Fatalf("trimmed len %d", len(trimmed.PCM))
	}
	norm, err := voiceNormalize(voiceSynthOutput{SampleRate: sr, PCM: sinePCM(16000, 1, 440, 0.01)})
	if err != nil {
		t.Fatal(err)
	}
	var peak float32
	for _, s := range norm.PCM {
		if a := float32(math.Abs(float64(s))); a > peak {
			peak = a
		}
	}
	if peak <= 0.05 || peak > 0.96 {
		t.Fatalf("normalized peak %v", peak)
	}
	if _, err := voiceNormalize(voiceSynthOutput{SampleRate: sr, PCM: make([]float32, 16000)}); err == nil ||
		!strings.Contains(err.Error(), "接近静音") {
		t.Fatalf("silence normalize: %v", err)
	}
	one := voiceSynthOutput{SampleRate: sr, PCM: sinePCM(16000, 1, 440, 0.5)}
	if !voicePlausibleDuration(one, "你好世界这是一个测试") {
		t.Fatal("1s for 10 chars plausible")
	}
	long := voiceSynthOutput{SampleRate: sr, PCM: sinePCM(16000, 20, 440, 0.5)}
	if voicePlausibleDuration(long, "你好") {
		t.Fatal("20s for 2 chars implausible")
	}
}

func zeroCrossings(pcm []float32) int {
	n := 0
	for i := 1; i < len(pcm); i++ {
		if (pcm[i-1] < 0) != (pcm[i] < 0) {
			n++
		}
	}
	return n
}

func TestVoiceStretch(t *testing.T) {
	in := voiceSynthOutput{SampleRate: 16000, PCM: sinePCM(16000, 1, 440, 0.5)}
	same, err := voiceStretch(in, 1)
	if err != nil || len(same.PCM) != len(in.PCM) {
		t.Fatalf("rate1: %v %d", err, len(same.PCM))
	}
	fast, err := voiceStretch(in, 2)
	if err != nil || len(fast.PCM) != 8000 {
		t.Fatalf("rate2: %v %d", err, len(fast.PCM))
	}
	// WSOLA 保音高：0.5 秒仍是 440Hz，过零约 440；
	// 若是重采样变调则变成 880Hz、过零约 880。
	if zc := zeroCrossings(fast.PCM); zc < 350 || zc > 550 {
		t.Fatalf("rate2 crossings %d, pitch not preserved", zc)
	}
	slow, err := voiceStretch(in, 0.5)
	if err != nil || len(slow.PCM) != 32000 {
		t.Fatalf("rate0.5: %v %d", err, len(slow.PCM))
	}
	// 2 秒仍是 440Hz，过零约 1760；重采样变调则约 880。
	if zc := zeroCrossings(slow.PCM); zc < 1400 || zc > 2100 {
		t.Fatalf("rate0.5 crossings %d", zc)
	}
	if _, err := voiceStretch(in, 3); err == nil || !strings.Contains(err.Error(), "超出支持范围") {
		t.Fatalf("rate3: %v", err)
	}
	silent := voiceSynthOutput{SampleRate: 16000, PCM: make([]float32, 16000)}
	if _, err := voiceStretch(silent, 1.5); err == nil ||
		!strings.Contains(err.Error(), "没有产生音频") {
		t.Fatalf("silent stretch: %v", err)
	}
}

func writeFakeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunVoxCPM2CLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake cli is a shell script")
	}
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.wav")
	if err := voiceEngineWriteWAV(fixture, voiceSynthOutput{
		SampleRate: 16000, PCM: sinePCM(16000, 1, 440, 0.5)}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_WAV", fixture)
	cli := writeFakeScript(t, dir, "voxcpm2-cli", `
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then shift; out="$1"; fi
  shift
done
cp "$FAKE_WAV" "$out"
`)
	out := filepath.Join(dir, "out.wav")
	if err := runVoxCPM2CLI(context.Background(), cli, "base.gguf", "acoustic.gguf",
		"你好", out, 42, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
	failCLI := writeFakeScript(t, dir, "fail-cli", "echo boom-detail >&2\nexit 3\n")
	err := runVoxCPM2CLI(context.Background(), failCLI, "b", "a", "你好", out, 42, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "推理失败：boom-detail") {
		t.Fatalf("fail cli: %v", err)
	}
	slowCLI := writeFakeScript(t, dir, "slow-cli", "sleep 5\n")
	err = runVoxCPM2CLI(context.Background(), slowCLI, "b", "a", "你好", out, 42, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "已终止") {
		t.Fatalf("timeout cli: %v", err)
	}
	noOutCLI := writeFakeScript(t, dir, "noout-cli", "exit 0\n")
	err = runVoxCPM2CLI(context.Background(), noOutCLI, "b", "a", "你好",
		filepath.Join(dir, "never.wav"), 42, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "没有输出音频") {
		t.Fatalf("no out: %v", err)
	}
}

func TestVoiceTranscribeWAV(t *testing.T) {
	dir := t.TempDir()
	if _, err := voiceTranscribeWAV(context.Background(),
		filepath.Join(dir, "missing.wav"), time.Second); err == nil ||
		!strings.Contains(err.Error(), "找不到") {
		t.Fatalf("missing: %v", err)
	}
	empty := filepath.Join(dir, "empty.wav")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := voiceTranscribeWAV(context.Background(), empty, time.Second); err == nil ||
		!strings.Contains(err.Error(), "为空或过大") {
		t.Fatalf("empty: %v", err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("fake powershell is a shell script")
	}
	// 假 powershell 输出 RESULT:<base64>，验解析口径。
	wav := filepath.Join(dir, "in.wav")
	if err := voiceEngineWriteWAV(wav, voiceSynthOutput{
		SampleRate: 16000, PCM: sinePCM(16000, 0.5, 440, 0.5)}); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("你好世界"))
	writeFakeScript(t, dir, "powershell",
		"echo 'RESULT:"+encoded+"'\necho DONE\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	text, err := voiceTranscribeWAV(context.Background(), wav, 10*time.Second)
	if err != nil || text != "你好世界" {
		t.Fatalf("transcribe: %v %q", err, text)
	}
}

func TestVoxCPM2StatusAndSynthesize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake cli is a shell script")
	}
	dataDir := t.TempDir()
	modelDir := filepath.Join(dataDir, "voice-models")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 小规格 manifest 覆盖（YANBAN_VOICE_MODEL_MANIFEST 口径）。
	specs := []voxCPM2ModelFile{}
	for _, id := range []string{"baselm", "acoustic"} {
		body := []byte("fake-model-" + id)
		sum := sha256.Sum256(body)
		name := id + ".gguf"
		if err := os.WriteFile(filepath.Join(modelDir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		specs = append(specs, voxCPM2ModelFile{
			ID: id, FileName: name, Size: uint64(len(body)),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	manifestRaw, _ := json.Marshal(map[string]any{"files": specs})
	manifestPath := filepath.Join(dataDir, "manifest.json")
	if err := os.WriteFile(manifestPath, manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YANBAN_VOICE_MODEL_MANIFEST", manifestPath)

	// 无标记时 lite 状态未就绪，full 校验算哈希并写标记后就绪。
	if st := voxCPM2Status(dataDir, false); st.Ready {
		t.Fatal("lite status must not claim ready without marker")
	}
	if st := voxCPM2Status(dataDir, true); !st.Ready || st.State != "ready" || st.Percent != 100 {
		t.Fatalf("full status: %+v", st)
	}
	if st := voxCPM2Status(dataDir, false); !st.Ready {
		t.Fatal("marker must make lite status ready")
	}

	// 假 CLI + 合成端到端。
	fixture := filepath.Join(dataDir, "fixture.wav")
	if err := voiceEngineWriteWAV(fixture, voiceSynthOutput{
		SampleRate: 16000, PCM: sinePCM(16000, 1, 440, 0.5)}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_WAV", fixture)
	cli := writeFakeScript(t, dataDir, "voxcpm2-cli", `
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then shift; out="$1"; fi
  shift
done
cp "$FAKE_WAV" "$out"
`)
	t.Setenv("YANBAN_VOXCPM2_CLI", cli)

	svc := newVoiceService(filepath.Join(dataDir, "voice-dafeiyu"), nil)
	if ok, note := svc.voxCPM2Availability(); !ok {
		t.Fatalf("availability: %s", note)
	}
	info := svc.voxCPM2EngineInfo()
	if info["tts_engine"] != "voxcpm2" || info["voxcpm2_ready"] != true {
		t.Fatalf("engine info: %+v", info)
	}
	out, err := svc.synthesizeVoxCPM2(context.Background(),
		"你好世界这是一个测试", "life_jiejie", 1.25)
	if err != nil {
		t.Fatal(err)
	}
	if out["engine"] != "voxcpm2" || out["size"].(int) < 2000 ||
		out["base64"].(string) == "" {
		t.Fatalf("synth out: %+v", out)
	}
	if ms := out["duration_ms"].(uint64); ms < 700 || ms > 900 {
		t.Fatalf("duration after 1.25x stretch: %dms", ms)
	}
	// middleware action 接线。
	handler := svc.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fallthrough", 404)
	}))
	req := httptest.NewRequest("POST", "/migration/voice",
		strings.NewReader(`{"action":"voxcpm2-status"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"voxcpm2_ready":true`) {
		t.Fatalf("middleware status: %d %s", rec.Code, rec.Body.String())
	}
	// 模型缺失时如实报错，不冒充。
	t.Setenv("YANBAN_VOXCPM2_CLI", "")
	emptySvc := newVoiceService(filepath.Join(t.TempDir(), "voice-dafeiyu"), nil)
	if ok, note := emptySvc.voxCPM2Availability(); ok || !strings.Contains(note, "未下载") {
		t.Fatalf("empty availability: %v %s", ok, note)
	}
	if _, err := emptySvc.synthesizeVoxCPM2(context.Background(), "你好", "", 1); err == nil {
		t.Fatal("synth without model must fail")
	}
}
