package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBatch5UpdateActionsRealUpdaterFlow(t *testing.T) {
	// 未装配 updater：全部明确报错，不假成功。
	eco0, _, _, _, _, _ := newTestEcosystem(t)
	for _, name := range []string{"update_status", "update_check", "update_download", "update_install"} {
		if _, e := ecoAction(t, eco0, name, `{}`); e == nil || !strings.Contains(e.Error(), "未初始化") {
			t.Fatalf("%s without updater should error truthfully: %v", name, e)
		}
	}

	setupBytes := []byte("mock-yanban-setup-binary-0123456789")
	setupSum := sha256.Sum256(setupBytes)
	setupName := "yanban-1.0.1-setup.exe"
	var mu sync.Mutex
	manifestHits := 0
	setupHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update-stable.json":
			mu.Lock()
			manifestHits++
			mu.Unlock()
			m := onlineUpdateManifest{SchemaVersion: 1, Version: "1.0.1", PublishedAt: "2026-12-27T00:00:00Z"}
			m.Windows.Name = setupName
			m.Windows.URL = "http://" + r.Host + "/" + setupName
			m.Windows.Size = int64(len(setupBytes))
			m.Windows.SHA256 = hex.EncodeToString(setupSum[:])
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(m)
		case "/" + setupName:
			mu.Lock()
			setupHits++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(setupBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eco, _, _, _, _, dir := newTestEcosystem(t)
	updater := newOnlineUpdater(dir)
	updater.manifestURL = func() string { return srv.URL + "/update-stable.json" }
	updater.currentVer = func() string { return "1.0.0" }
	updater.network = srv.Client()
	appDir := t.TempDir()
	exePath := filepath.Join(appDir, "yanban-desktop.exe")
	if e := os.WriteFile(exePath, []byte("fake-installed-exe"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(appDir, "install.json"), []byte(`{"scope":"user"}`), 0600); e != nil {
		t.Fatal(e)
	}
	updater.executable = func() (string, error) { return exePath, nil }
	updater.isElevated = func() bool { return false }
	var launchedPath string
	var launchedArgs []string
	var launchedElevate bool
	updater.launchSetup = func(setupPath string, args []string, elevate bool) error {
		launchedPath, launchedArgs, launchedElevate = setupPath, append([]string{}, args...), elevate
		resultPath := updater.resultPath()
		for i, a := range args {
			if a == "--result-file" && i+1 < len(args) {
				resultPath = args[i+1]
			}
		}
		_ = os.MkdirAll(filepath.Dir(resultPath), 0700)
		return os.WriteFile(resultPath, []byte(`{"status":"ok","version":"1.0.1","previous_version":"1.0.0","at":"2026-12-27T00:00:00Z"}`), 0600)
	}
	updater.phase = "idle"
	eco.updater = updater

	// update_status：只读真状态（初始 idle，无最新版/无进度）。
	stResp := mustEcoAction(t, eco, "update_status", `{}`)
	st := stResp["status"].(map[string]any)
	if st["current_version"] != "1.0.0" || st["phase"] != "idle" || st["latest_version"] != "" || st["delta_available"] != false || st["downloaded"].(int64) != 0 || st["has_update_source"] != true {
		t.Fatalf("initial update_status wrong: %v", stResp)
	}
	// 未检查就下载/安装：触发前校验明确报错。
	if _, e := ecoAction(t, eco, "update_download", `{}`); e == nil || !strings.Contains(e.Error(), "update_check") {
		t.Fatalf("download before check should error: %v", e)
	}
	if _, e := ecoAction(t, eco, "update_install", `{}`); e == nil || !strings.Contains(e.Error(), "update_download") {
		t.Fatalf("install before check should error: %v", e)
	}
	// update_check：真拉 mock TLS/HTTP 清单并回读状态。
	chk := mustEcoAction(t, eco, "update_check", `{}`)
	st = chk["status"].(map[string]any)
	if st["phase"] != "available" || st["available_version"] != "1.0.1" || st["latest_version"] != "1.0.1" || st["current_version"] != "1.0.0" || st["delta_available"] != false || st["has_update_source"] != true {
		t.Fatalf("update_check status wrong: %v", st)
	}
	// 尚未下载就安装：仍在触发前校验拦截。
	if _, e := ecoAction(t, eco, "update_install", `{}`); e == nil || !strings.Contains(e.Error(), "没有待安装") {
		t.Fatalf("install before download should error: %v", e)
	}
	// update_download：只触发既有 updater.download，等真实下载/校验落盘。
	dl := mustEcoAction(t, eco, "update_download", `{}`)
	if dl["ok"] != true || dl["triggered"] != true {
		t.Fatalf("download trigger response wrong: %v", dl)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		s := updater.status()
		if s.Phase == "pending_restart" {
			break
		}
		if s.Phase == "failed" || time.Now().After(deadline) {
			t.Fatalf("download did not reach pending_restart: %+v", s)
		}
		time.Sleep(30 * time.Millisecond)
	}
	downloadedPath := filepath.Join(dir, "updates", setupName)
	gotSetup, e := os.ReadFile(downloadedPath)
	if e != nil || string(gotSetup) != string(setupBytes) {
		t.Fatalf("downloaded setup not persisted correctly: %v len=%d", e, len(gotSetup))
	}
	mu.Lock()
	mh, sh := manifestHits, setupHits
	mu.Unlock()
	if mh != 1 || sh < 1 {
		t.Fatalf("expected real manifest/download requests, manifest=%d setup=%d", mh, sh)
	}
	stResp = mustEcoAction(t, eco, "update_status", `{}`)
	st = stResp["status"].(map[string]any)
	if st["phase"] != "pending_restart" || st["downloaded"].(int64) != int64(len(setupBytes)) || st["total"].(int64) != int64(len(setupBytes)) || st["progress_percent"].(float64) != 100 || st["pending_install_ready"] != true {
		t.Fatalf("pending_restart status wrong: %v", st)
	}
	// 已下载后再次 download：幂等返回已下载，不重复触发。
	dl2 := mustEcoAction(t, eco, "update_download", `{}`)
	if dl2["triggered"] != false || dl2["already_downloaded"] != true {
		t.Fatalf("second download should be idempotent: %v", dl2)
	}
	// update_install：只触发既有 updater.install，并回读 update-result.json。
	inst := mustEcoAction(t, eco, "update_install", `{}`)
	if inst["ok"] != true || inst["triggered"] != true || inst["result_persisted"] != true {
		t.Fatalf("update_install response wrong: %v", inst)
	}
	if launchedPath != downloadedPath || len(launchedArgs) == 0 || launchedElevate {
		t.Fatalf("launchSetup not invoked correctly: path=%s args=%v elevate=%v", launchedPath, launchedArgs, launchedElevate)
	}
	joinedArgs := strings.Join(launchedArgs, " ")
	for _, want := range []string{"--silent-update", "--restart", "--result-file"} {
		if !strings.Contains(joinedArgs, want) {
			t.Fatalf("launch args missing %s: %v", want, launchedArgs)
		}
	}
	res, _ := inst["install_result"].(map[string]any)
	if res == nil || res["status"] != "ok" || res["version"] != "1.0.1" {
		t.Fatalf("install_result not read back: %v", inst)
	}
	if _, e := os.Stat(updater.resultPath()); e != nil {
		t.Fatalf("update-result.json not on disk: %v", e)
	}
	if updater.status().Phase != "installing" {
		t.Fatalf("updater phase after install should be installing: %s", updater.status().Phase)
	}
	// 重复安装：阶段已不是 pending_restart，明确拒绝。
	if _, e := ecoAction(t, eco, "update_install", `{}`); e == nil {
		t.Fatal("second install should be rejected")
	}

	// 无更新源/清单 404：update_check 报错，status 仍能读到失败真状态。
	bad := newOnlineUpdater(t.TempDir())
	bad.manifestURL = func() string { return srv.URL + "/no-such-manifest.json" }
	bad.currentVer = func() string { return "1.0.0" }
	bad.network = srv.Client()
	bad.phase = "idle"
	ecoBad := &ecosystemService{path: filepath.Join(t.TempDir(), "eco.json"), updater: bad, singleInstanceScope: t.TempDir()}
	if _, e := ecoAction(t, ecoBad, "update_check", `{}`); e == nil || !strings.Contains(e.Error(), "manifest_missing") {
		t.Fatalf("missing manifest should error truthfully: %v", e)
	}
	bs := mustEcoAction(t, ecoBad, "update_status", `{}`)
	bst := bs["status"].(map[string]any)
	if bst["phase"] != "failed" || bst["error_kind"] != "manifest_missing" || fmt.Sprint(bst["error"]) == "" {
		t.Fatalf("failed update status not truthful: %v", bs)
	}
	t.Logf("update_flow manifest_hits=%d setup_hits=%d setup_bytes=%d phase_after_install=installing result_file=%s", mh, sh, len(gotSetup), filepath.Base(updater.resultPath()))
}

func TestBatch5ProbeFilesystemWhitelistReadOnly(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	if e := os.MkdirAll(filepath.Join(dir, "docs"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "docs", "readme.txt"), []byte("hello-probe"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("TOP-SECRET-CONTENT"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "provider-presets.dpapi"), []byte("encrypted-secrets"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "connectors-state.json"), []byte(`{"secret":"x"}`), 0600); e != nil {
		t.Fatal(e)
	}

	// 目录列表：只返回元数据；敏感文件被跳过并计数；不泄漏文件内容。
	res := mustEcoAction(t, eco, "probe_filesystem", mustJSONString(map[string]any{"path": dir}))
	if res["read_only"] != true || res["type"] != "dir" || res["root"] != dir {
		t.Fatalf("probe dir response wrong: %v", res)
	}
	entries, _ := res["entries"].([]map[string]any)
	names := map[string]bool{}
	for _, e := range entries {
		names[e["name"].(string)] = true
		if _, hasContent := e["content"]; hasContent {
			t.Fatalf("probe entry leaked content field: %v", e)
		}
	}
	if !names["docs"] || !names["notes.txt"] || names["provider-presets.dpapi"] || names["connectors-state.json"] {
		t.Fatalf("probe entries wrong: %v", names)
	}
	if int(res["skipped_sensitive"].(int)) < 2 {
		t.Fatalf("sensitive files not skipped/counted: %v", res)
	}
	rawResp := mustJSONString(res)
	if strings.Contains(rawResp, "TOP-SECRET-CONTENT") || strings.Contains(rawResp, "encrypted-secrets") {
		t.Fatalf("probe response leaked file content: %s", rawResp)
	}
	// 合法单文件探针：只返回 size/modified 元数据。
	fileResp := mustEcoAction(t, eco, "probe_filesystem", mustJSONString(map[string]any{"path": filepath.Join(dir, "docs", "readme.txt")}))
	if fileResp["type"] != "file" || fileResp["size_bytes"].(int64) != int64(len("hello-probe")) || fileResp["name"] != "readme.txt" {
		t.Fatalf("probe file response wrong: %v", fileResp)
	}
	if _, ok := fileResp["content"]; ok {
		t.Fatalf("probe file must not read content: %v", fileResp)
	}
	// 敏感目标、越界路径、.. 片段、UNC、白名单外路径、不存在路径全部明确报错。
	badCases := []struct {
		path   string
		needle string
	}{
		{filepath.Join(dir, "provider-presets.dpapi"), "敏感"},
		{filepath.Join(dir, "connectors-state.json"), "敏感"},
		{dir + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(t.TempDir()), ".."},
		{filepath.Dir(dir), "白名单"},
		{`\\server\share\file.txt`, "UNC"},
		{filepath.Join(dir, "no-such-file.txt"), "不存在"},
	}
	for _, tc := range badCases {
		if _, e := ecoAction(t, eco, "probe_filesystem", mustJSONString(map[string]any{"path": tc.path})); e == nil || !strings.Contains(e.Error(), tc.needle) {
			t.Fatalf("probe %q should error containing %q, got %v", tc.path, tc.needle, e)
		}
	}
	// 额外白名单目录：通过 probeRoots 显式加入后才允许探测。
	extra := t.TempDir()
	_ = os.WriteFile(filepath.Join(extra, "ok.txt"), []byte("x"), 0600)
	if _, e := ecoAction(t, eco, "probe_filesystem", mustJSONString(map[string]any{"path": extra})); e == nil {
		t.Fatal("directory outside whitelist should be rejected before adding root")
	}
	eco.probeRoots = append(eco.probeRoots, extra)
	if r := mustEcoAction(t, eco, "probe_filesystem", mustJSONString(map[string]any{"path": extra})); r["count"].(int) != 1 {
		t.Fatalf("explicitly whitelisted dir probe failed: %v", r)
	}
}

func TestBatch5DesktopSessionReadOnlyStatus(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	// 单实例互斥量：未创建 -> false；创建后 -> true；释放后 -> false。
	res := mustEcoAction(t, eco, "desktop_session", `{}`)
	if res["read_only"] != true || res["ok"] != true {
		t.Fatalf("desktop_session response wrong: %v", res)
	}
	si := res["single_instance"].(map[string]any)
	if si["supported"] != true || si["mutex_held"] != false {
		t.Fatalf("mutex should not be held initially: %v", si)
	}
	if res["login"].(map[string]any)["available"] != false {
		t.Fatalf("login should report unavailable when desktopQR not wired: %v", res["login"])
	}
	wins := res["windows"].(map[string]any)
	if wins["title"] != "研伴" || wins["visible_count"].(int) < 0 {
		t.Fatalf("windows info wrong: %v", wins)
	}
	proc := res["process"].(map[string]any)
	if proc["pid"].(int) <= 0 || proc["current_version"] == "" {
		t.Fatalf("process info wrong: %v", proc)
	}
	release, first := acquireSingleInstance(dir)
	if !first {
		t.Fatal("first acquireSingleInstance should succeed for unique temp scope")
	}
	res = mustEcoAction(t, eco, "desktop_session", `{}`)
	if res["single_instance"].(map[string]any)["mutex_held"] != true {
		t.Fatalf("mutex held not detected: %v", res["single_instance"])
	}
	release()
	res = mustEcoAction(t, eco, "desktop_session", `{}`)
	if res["single_instance"].(map[string]any)["mutex_held"] != false {
		t.Fatalf("mutex release not detected: %v", res["single_instance"])
	}
	// 装配 desktopQR 后返回真实登录态（未登录 -> idle/qr_required=true，无假已连接）。
	eco.desktopQR = newMiniQRDesktop(filepath.Join(dir, "wechat-session.dpapi"))
	res = mustEcoAction(t, eco, "desktop_session", `{}`)
	login := res["login"].(map[string]any)
	if login["available"] != true || login["state"] != "idle" || login["qr_required"] != true || login["wechat_logged_in"] != false || login["connected"] != false {
		t.Fatalf("desktopQR login state wrong: %v", login)
	}
	if _, hasImage := login["image"]; hasImage {
		t.Fatalf("desktop_session must not expose QR image data: %v", login)
	}
}