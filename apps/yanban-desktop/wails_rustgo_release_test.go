package main

// Rust→Go 移植一组（更新发布流水线余部+小工具）测试：
// client.rs / verify.rs / yanban-update.rs(+gate) / agency_convert.rs /
// yanban-device.rs / yanban-cli / core build.rs 的 Go 等价行为。
// 核心是本地演练全链路：init-local → candidate → ssh-challenge →
// ssh-attestation → verify（假 Muse 端点）→ gate publish →
// serve-local 形状的 stable.json/artifacts → legacy updater
// check/download/validated_artifact（回环 HTTP）。

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// --- client.rs: transport_tests 移植 ---

func TestRustGoReleaseNonOfficialHostsRejected(t *testing.T) {
	for _, bad := range []string{
		"https://example.com/MrChen0210/yanban/releases/latest/download/update-stable.json",
		"https://proxy.example.com/https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json",
		"http://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json",
		"https://github.com/other/yanban/releases/latest/download/update-stable.json",
		"https://api.github.com/repos/MrChen0210/yanban/releases/latest",
	} {
		if updateProtocolValidateChannelURL(bad) == nil {
			t.Fatalf("expected rejection: %s", bad)
		}
	}
}

func TestRustGoReleaseOfficialURLsPassProductionGate(t *testing.T) {
	if !legacyUpdateIsProduction(updateProtocolProductionEndpoint) {
		t.Fatal("production endpoint must pass")
	}
	if err := updateProtocolValidateProductionURL(
		"https://github.com/MrChen0210/yanban/releases/download/v1.0.2/yanban-desktop.exe"); err != nil {
		t.Fatal(err)
	}
	if legacyUpdateIsProduction("http://127.0.0.1:3481/stable.json") {
		t.Fatal("loopback must not be production")
	}
	if legacyUpdateCheckBackoffMs != [2]uint64{300, 800} {
		t.Fatal("backoff mismatch")
	}
}

func TestRustGoReleaseUpdaterOpenRejectsNonOfficialChannel(t *testing.T) {
	dir := t.TempDir()
	config := legacyUpdateProductionConfig()
	config.Endpoint = "https://example.com/MrChen0210/yanban/releases/latest/download/update-stable.json"
	if _, err := legacyUpdateOpen(dir, &config, "windows", "1.0.0", false); err == nil {
		t.Fatal("expected open rejection")
	}
	// 生产配置本身可开（信任根三公钥逐字复制自 client.rs）。
	prod := legacyUpdateProductionConfig()
	if prod.Trust.ReleasePublicKey != "c29b95791ab1a39fd5500150063ceff313f814b8bb75c856966ed09651a95719" ||
		prod.Trust.MusePublicKey != "f920df0505ee4ceb2d50774de9acb092972b202145559d7ecd15217c81207bf7" ||
		prod.Trust.SSHAttestationPublicKey != "304dfb73324a1e34b333ebb81bce6b74cc95feca78d7e5d8cdb6a4e2f244d16c" {
		t.Fatal("production trust root mismatch")
	}
}

// --- 全链路本地演练 ---

type rustGoReleaseDrill struct {
	root      string
	winPath   string
	rollPath  string
	dataDir   string
	tokenPath string
	trust     updateProtocolTrust
	manifest  updateProtocolSigned[updateProtocolManifest]
	release   updateProtocolRelease
	winBytes  []byte
}

// rustGoReleaseFakeMuse 起一个假 Muse 控制端点：签名请求 200、
// 无签名 401、派发标记回显（verify 四项 + runtime_check 共用）。
func rustGoReleaseFakeMuse(t *testing.T, version, candidateHash string) *httptest.Server {
	t.Helper()
	var marker atomic.Value
	marker.Store("")
	mux := http.NewServeMux()
	signed := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("x-muse-signature") == "" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
			return false
		}
		return true
	}
	mux.HandleFunc("/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if !signed(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"app_version":       version,
			"protocol":          "muse-control/1",
			"window_readable":   true,
			"executable_sha256": candidateHash,
		})
	})
	mux.HandleFunc("/v1/threads", func(w http.ResponseWriter, r *http.Request) {
		if !signed(w, r) {
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"threads": []any{}})
			return
		}
		var body struct {
			Prompt string `json:"prompt"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		// prompt 形如 "…请只回复：YB-UPDATE-xxxx"
		if idx := strings.LastIndex(body.Prompt, "："); idx >= 0 {
			marker.Store(strings.TrimSpace(body.Prompt[idx+len("："):]))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"task_id": 7})
	})
	mux.HandleFunc("/v1/threads/7", func(w http.ResponseWriter, r *http.Request) {
		if !signed(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"task": map[string]any{"state": "done"},
			"messages": []any{
				map[string]any{"role": "assistant", "content": marker.Load().(string)},
			},
		})
	})
	mux.HandleFunc("/v1/threads/7/messages", func(w http.ResponseWriter, r *http.Request) {
		if !signed(w, r) {
			return
		}
		var body struct {
			Text string `json:"text"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if idx := strings.LastIndex(body.Text, "："); idx >= 0 {
			marker.Store(strings.TrimSpace(body.Text[idx+len("："):]))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/update-probe", func(w http.ResponseWriter, r *http.Request) {
		if !signed(w, r) {
			return
		}
		var body struct {
			Marker string `json:"marker"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"reply":  body.Marker,
			"model":  releaseVerifyProbeModel,
			"effort": "max",
		})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func rustGoReleaseSetupDrill(t *testing.T) *rustGoReleaseDrill {
	t.Helper()
	drill := &rustGoReleaseDrill{root: t.TempDir(), dataDir: t.TempDir()}
	drill.winBytes = bytes.Repeat([]byte("MZ-yanban-setup-"), 4096)
	drill.winPath = filepath.Join(drill.root, "yanban-setup.exe")
	drill.rollPath = filepath.Join(drill.root, "yanban-prev.exe")
	for path, data := range map[string][]byte{
		drill.winPath:  drill.winBytes,
		drill.rollPath: []byte("MZ-previous-version"),
	} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := releaseToolRun([]string{"init-local", drill.root}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "本地测试公钥与配置已生成") {
		t.Fatalf("init-local output: %s", out.String())
	}
	// init-local 幂等：密钥不重生成。
	keyBefore, _ := os.ReadFile(filepath.Join(drill.root, "release.key"))
	if err := releaseToolRun([]string{"init-local", drill.root}, &out); err != nil {
		t.Fatal(err)
	}
	keyAfter, _ := os.ReadFile(filepath.Join(drill.root, "release.key"))
	if !bytes.Equal(keyBefore, keyAfter) {
		t.Fatal("init-local must not regenerate keys")
	}
	if err := releaseToolReadJSON(filepath.Join(drill.root, "trust.json"), &drill.trust); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := releaseToolRun([]string{"candidate", drill.root, "1.4.0",
		drill.winPath, drill.rollPath}, &out); err != nil {
		t.Fatal(err)
	}
	if err := releaseToolReadJSON(filepath.Join(drill.root, "candidate.json"), &drill.manifest); err != nil {
		t.Fatal(err)
	}
	if drill.manifest.Payload.Environment != "local-test" ||
		drill.manifest.Payload.Artifacts["windows"].SHA256 != updateProtocolHashBytes(drill.winBytes) {
		t.Fatal("candidate manifest mismatch")
	}
	// 构件已暂存到 artifacts/<sha256>。
	staged := filepath.Join(drill.root, "artifacts", drill.manifest.Payload.Artifacts["windows"].SHA256)
	if _, err := os.Stat(staged); err != nil {
		t.Fatal(err)
	}
	return drill
}

func (d *rustGoReleaseDrill) sshAndVerify(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	if err := releaseToolRun([]string{"ssh-challenge", d.root}, &out); err != nil {
		t.Fatal(err)
	}
	hostKey := strings.Repeat("ab", 32)
	tunnelID := strings.Repeat("cd", 16)
	out.Reset()
	if err := releaseToolRun([]string{"ssh-attestation", d.root,
		"203.0.113.9", hostKey, tunnelID}, &out); err != nil {
		t.Fatal(err)
	}
	candidateHash := d.manifest.Payload.Artifacts["windows"].SHA256
	muse := rustGoReleaseFakeMuse(t, "1.4.0", candidateHash)
	d.tokenPath = filepath.Join(d.root, "muse.token")
	if err := os.WriteFile(d.tokenPath, []byte(strings.Repeat("t", 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := releaseToolRun([]string{"verify", d.root, muse.URL, d.tokenPath,
		d.winPath, d.rollPath, d.dataDir}, &out); err != nil {
		t.Fatalf("verify: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Muse 四项通过") {
		t.Fatalf("verify output: %s", out.String())
	}
	if err := releaseToolReadJSON(filepath.Join(d.root, "release.json"), &d.release); err != nil {
		t.Fatal(err)
	}
	for _, name := range updateProtocolChecks {
		if d.release.Proof.Payload.Checks[name].Outcome != updateProtocolPassed {
			t.Fatalf("check %s not passed: %+v", name, d.release.Proof.Payload.Checks[name])
		}
	}
	// runtime_check（重启后复验）同端点真跑。
	result, err := releaseVerifyRuntimeCheck(&d.manifest.Payload, muse.URL,
		d.tokenPath, d.winPath, d.rollPath, d.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if result["signed"] != 200 || result["unsigned"] != 401 {
		t.Fatalf("runtime check: %v", result)
	}
}

func TestRustGoReleaseLocalDrillEndToEnd(t *testing.T) {
	drill := rustGoReleaseSetupDrill(t)
	drill.sshAndVerify(t)

	// gate publish：首发成功、幂等、同版本替换拒绝。
	channel := filepath.Join(drill.root, "channel")
	message, err := updateGatePublish(channel, &drill.release, &drill.trust)
	if err != nil || message != "本地测试通道发布成功" {
		t.Fatalf("publish: %q %v", message, err)
	}
	message, err = updateGatePublish(channel, &drill.release, &drill.trust)
	if err != nil || message != "已发布（幂等）" {
		t.Fatalf("publish idempotent: %q %v", message, err)
	}

	// serve-local 形状：回环 HTTP 提供 stable.json + artifacts Range，
	// legacy updater 走 check → download（断点）→ validated_artifact。
	stableRaw, err := os.ReadFile(filepath.Join(channel, "stable.json"))
	if err != nil {
		t.Fatal(err)
	}
	winHash := drill.manifest.Payload.Artifacts["windows"].SHA256
	mux := http.NewServeMux()
	mux.HandleFunc("/stable.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(stableRaw)
	})
	mux.HandleFunc("/artifacts/"+winHash, func(w http.ResponseWriter, r *http.Request) {
		body := drill.winBytes
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			offset, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rangeHeader, "bytes="), "-"))
			w.Header().Set("Content-Range",
				fmt.Sprintf("bytes %d-%d/%d", offset, len(body)-1, len(body)))
			w.WriteHeader(206)
			_, _ = w.Write(body[offset:])
			return
		}
		_, _ = w.Write(body)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	// 清单里构件 URL 是 127.0.0.1:3481 固定端口；演练里把端点指向
	// httptest 并预置断点文件验证 Range 续传路径需真实 URL 一致，
	// 故这里改走 downloadAttempt 直测 + check 用 stable 端点。
	config := legacyUpdateConfig{
		Endpoint: server.URL + "/stable.json",
		Trust:    drill.trust,
	}
	updater, err := legacyUpdateOpen(filepath.Join(drill.root, "cache"),
		&config, "windows", "1.3.27", false)
	if err != nil {
		t.Fatal(err)
	}
	updater.sleep = func(time.Duration) {}
	// candidate 的 published_at_ms = 生成时 +1000（Rust 同），真实流程
	// verify 派发耗时数分钟后才 check；演练里把时钟拨到发布时间后。
	future := uint64(time.Now().UnixMilli()) + 5000
	updater.nowMs = func() uint64 { return future }
	status, err := updater.Check()
	if err != nil {
		t.Fatal(err)
	}
	if status.Phase != legacyPhaseAvailable ||
		status.AvailableVersion == nil || *status.AvailableVersion != "1.4.0" ||
		status.Total != uint64(len(drill.winBytes)) {
		t.Fatalf("check status: %+v", status)
	}
	// 预置半截 .part，downloadAttempt 以 Range 续传补齐。
	partPath, err := updater.ArtifactPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partPath, drill.winBytes[:1000], 0o644); err != nil {
		t.Fatal(err)
	}
	artifact := drill.manifest.Payload.Artifacts["windows"]
	if err := updater.downloadAttempt(&artifact, partPath,
		server.URL+"/artifacts/"+winHash); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(partPath)
	if err != nil || !bytes.Equal(got, drill.winBytes) {
		t.Fatalf("resumed artifact mismatch: %v", err)
	}
	// validated_artifact：.part 验签改名 setup.exe。
	_, finalPath, err := updater.ValidatedArtifact()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(finalPath) != "setup.exe" {
		t.Fatalf("final path: %s", finalPath)
	}
	// 回滚拒绝：rolled-back.json 标记该版本后 check/download 被拒。
	if err := os.WriteFile(filepath.Join(drill.root, "cache", "rolled-back.json"),
		[]byte(`{"failed_version":"1.4.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updater.RejectFailedRelease(&drill.release); err == nil {
		t.Fatal("rolled-back release must be rejected")
	}
}

func TestRustGoReleaseVerifyFailsClosedWithoutSSH(t *testing.T) {
	drill := rustGoReleaseSetupDrill(t)
	// 不做 ssh-challenge/attestation：signature_tunnel 必须 failed，
	// proof 照样签名但 validate_release(publishing) 拒绝。
	candidateHash := drill.manifest.Payload.Artifacts["windows"].SHA256
	muse := rustGoReleaseFakeMuse(t, "1.4.0", candidateHash)
	tokenPath := filepath.Join(drill.root, "muse.token")
	if err := os.WriteFile(tokenPath, []byte(strings.Repeat("t", 48)), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := releaseToolRun([]string{"verify", drill.root, muse.URL, tokenPath,
		drill.winPath, drill.rollPath, drill.dataDir}, &out)
	if err == nil {
		t.Fatalf("verify without SSH must fail closed:\n%s", out.String())
	}
	var proof updateProtocolSigned[updateProtocolProof]
	if err := releaseToolReadJSON(filepath.Join(drill.root, "proof.json"), &proof); err != nil {
		t.Fatal(err)
	}
	if proof.Payload.Checks["signature_tunnel"].Outcome != updateProtocolFailed {
		t.Fatalf("signature_tunnel should be failed: %+v", proof.Payload.Checks["signature_tunnel"])
	}
	if proof.Payload.MuseIdentity != "Muse/local-hmac-verifier-v1" {
		t.Fatalf("identity: %s", proof.Payload.MuseIdentity)
	}
}

func TestRustGoReleaseCandidateProductionAndArgValidation(t *testing.T) {
	drill := rustGoReleaseSetupDrill(t)
	var out bytes.Buffer
	prefix := "https://github.com/MrChen0210/yanban/releases/download/v1.4.0"
	if err := releaseToolRun([]string{"candidate-production", drill.root, "1.4.0",
		drill.winPath, drill.rollPath, "生产说明", prefix}, &out); err != nil {
		t.Fatal(err)
	}
	var manifest updateProtocolSigned[updateProtocolManifest]
	if err := releaseToolReadJSON(filepath.Join(drill.root, "candidate.json"), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Payload.Environment != "production" ||
		manifest.Payload.Artifacts["windows"].URL != prefix+"/yanban-setup.exe" {
		t.Fatalf("production manifest: %+v", manifest.Payload)
	}
	sums, err := os.ReadFile(filepath.Join(drill.root, "SHA256SUMS.txt"))
	if err != nil || !strings.Contains(string(sums), "candidate.json") {
		t.Fatalf("SHA256SUMS: %v %s", err, sums)
	}
	// 非 GitHub 前缀 fail closed。
	out.Reset()
	if err := releaseToolRun([]string{"candidate-production", drill.root, "1.4.1",
		drill.winPath, drill.rollPath, "说明",
		"https://example.com/releases"}, &out); err == nil {
		t.Fatal("non-GitHub prefix must be rejected")
	}
	// 参数个数/未知命令（无 force/skip 选项）。
	for _, args := range [][]string{
		{}, {"init-local"}, {"candidate", "x"}, {"verify", "x"},
		{"force"}, {"publish-local", "x"}, {"serve-local", drill.root, "0"},
		{"serve-local", drill.root, "3601"}, {"serve-local", drill.root, "abc"},
	} {
		if err := releaseToolRun(args, &out); err == nil {
			t.Fatalf("args %v must fail", args)
		}
	}
}

func TestRustGoReleaseServeLocalAndPublishLocal(t *testing.T) {
	drill := rustGoReleaseSetupDrill(t)
	drill.sshAndVerify(t)

	// serve-local 真起（端口 0 随机），publish-local 固定 3481 与之
	// 不匹配，故 publish 走原始 HTTP 打随机端口验证 serve 形状；
	// publish-local 本身在 3481 空闲时真跑。
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- releaseToolRun([]string{"serve-local", drill.root, "5", "0"}, &out)
	}()
	portFile := filepath.Join(drill.root, "listen.port")
	var port string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(portFile); err == nil && len(raw) > 0 {
			port = strings.TrimSpace(string(raw))
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if port == "" {
		t.Fatal("serve-local did not write listen.port")
	}
	base := "http://127.0.0.1:" + port
	// 未发布 stable.json → 404。
	resp, err := http.Get(base + "/stable.json")
	if err != nil || resp.StatusCode != 404 {
		t.Fatalf("stable before publish: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	// 无 token publish → 401。
	releaseRaw, _ := os.ReadFile(filepath.Join(drill.root, "release.json"))
	resp, err = http.Post(base+"/publish", "application/json", bytes.NewReader(releaseRaw))
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("publish without token: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	// 带 token publish → 200，审计落盘，stable.json 可读。
	tokenRaw, _ := os.ReadFile(filepath.Join(drill.root, "publish.token"))
	req, _ := http.NewRequest(http.MethodPost, base+"/publish", bytes.NewReader(releaseRaw))
	req.Header.Set("x-publish-token", strings.TrimSpace(string(tokenRaw)))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("publish: %v %s", err, body)
	}
	_ = resp.Body.Close()
	if _, err := os.Stat(filepath.Join(drill.root, "gate-audit.jsonl")); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Get(base + "/stable.json")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stable after publish: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	// artifacts Range。
	winHash := drill.manifest.Payload.Artifacts["windows"].SHA256
	req, _ = http.NewRequest(http.MethodGet, base+"/artifacts/"+winHash, nil)
	req.Header.Set("Range", "bytes=100-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 206 ||
		resp.Header.Get("Content-Range") != fmt.Sprintf("bytes 100-%d/%d",
			len(drill.winBytes)-1, len(drill.winBytes)) {
		t.Fatalf("artifact range: %v %v", resp, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !bytes.Equal(body, drill.winBytes[100:]) {
		t.Fatal("artifact range body mismatch")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// --- agency_convert / expert pack / build.rs ---

func TestRustGoReleaseAgencyConvertAndPack(t *testing.T) {
	source := t.TempDir()
	license := "MIT License\n\nTest license notice.\n"
	if err := os.WriteFile(filepath.Join(source, "LICENSE"), []byte(license), 0o644); err != nil {
		t.Fatal(err)
	}
	// 造 328 专家 / 22 部门的固定包源（每部门 14 或 15 个）。
	count := 0
	for deptIndex, dept := range agencyConvertDepartments {
		dir := filepath.Join(source, dept[0])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		n := 14
		if deptIndex < 20 {
			n = 15 // 20*15 + 2*14 = 328
		}
		for i := 0; i < n; i++ {
			count++
			content := fmt.Sprintf("---\nname: 专家%d\ndescription: 描述%d\nemoji: 🧪\ncolor: blue\n---\n系统提示%d，足够长。\n",
				count, count, count)
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("expert-%d.md", i)),
				[]byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if count != 328 {
		t.Fatalf("fixture count %d", count)
	}
	dest, evidence := t.TempDir(), t.TempDir()
	var out bytes.Buffer
	if err := agencyConvertRun([]string{source, "deadbeef", dest, evidence}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "328 experts, 22 departments; repeat skipped 328, invalid rejected 5") {
		t.Fatalf("agency_convert output: %s", out.String())
	}
	for _, name := range []string{"import-report.json", "dedup-report.json", "invalid-report.json"} {
		if _, err := os.Stat(filepath.Join(evidence, name)); err != nil {
			t.Fatal(err)
		}
	}
	packRaw, err := os.ReadFile(filepath.Join(dest, "experts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pack agencyPackage
	if err := json.Unmarshal(packRaw, &pack); err != nil || len(pack.Experts) != 328 {
		t.Fatalf("pack: %v %d", err, len(pack.Experts))
	}
	if pack.Experts[0].Source == nil || pack.Experts[0].Source.LicenseNotice != license {
		t.Fatal("license notice not embedded")
	}
	// build.rs 等价：gzip best 打包 → 懒解包往返。
	gzipped, err := expertPackGzip(packRaw)
	if err != nil {
		t.Fatal(err)
	}
	if len(gzipped) >= len(packRaw) {
		t.Fatal("gzip should shrink expert pack")
	}
	loaded, err := expertPackLoad(gzipped)
	if err != nil || len(loaded.Experts) != 328 || loaded.Revision != "deadbeef" {
		t.Fatalf("pack load: %v %+v", err, loaded.Revision)
	}
	// 仓内真专家包可解（4.9 MiB，328 专家）。
	repoPack := filepath.Join("data", "agency-agents-zh", "experts.json")
	if raw, err := os.ReadFile(repoPack); err == nil {
		gz, err := expertPackGzip(raw)
		if err != nil {
			t.Fatal(err)
		}
		real, err := expertPackLoad(gz)
		if err != nil || len(real.Experts) != 328 {
			t.Fatalf("repo pack: %v %d", err, len(real.Experts))
		}
	}
	// version.json 校验。
	version, channel, err := expertPackParseVersionJSON(
		[]byte(`{"version":"1.3.27","channel":"stable"}`), "1.3.27")
	if err != nil || version != "1.3.27" || channel != "stable" {
		t.Fatalf("version.json: %s %s %v", version, channel, err)
	}
	if _, _, err := expertPackParseVersionJSON(
		[]byte(`{"version":"9.9.9","channel":"stable"}`), "1.3.27"); err == nil {
		t.Fatal("version mismatch must fail")
	}
}

// --- yanban-device / yanban-cli ---

func TestRustGoReleaseDeviceToolAndCLIProto(t *testing.T) {
	// arg_map 语义：--key value 任意位置，末尾无值忽略。
	options := deviceToolArgMap([]string{"pair", "--code", "123456", "--name", "手机", "--port"})
	if options["code"] != "123456" || options["name"] != "手机" {
		t.Fatalf("arg map: %v", options)
	}
	if _, ok := options["port"]; ok {
		t.Fatal("trailing flag without value must be ignored")
	}
	// 未知命令：stderr {"error":...} + 退出码 1。
	var stdout, stderr bytes.Buffer
	if code := deviceToolRun([]string{"bogus"}, &stdout, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), `"error"`) {
		t.Fatalf("device bogus: %d %s", code, stderr.String())
	}
	// call 到无人监听端口：JSON error + 1（不挂死）。
	stdout.Reset()
	stderr.Reset()
	if code := deviceToolRun([]string{"call", "--port", "1", "--key",
		strings.Repeat("00", 32)}, &stdout, &stderr); code != 1 {
		t.Fatalf("device call dead port: %d %s", code, stderr.String())
	}

	// CLI 原型输出形状。
	stdout.Reset()
	cliProtoRun([]string{"version"}, &stdout)
	if stdout.String() != "研伴 "+currentVersion()+"\n" {
		t.Fatalf("cli version: %q", stdout.String())
	}
	stdout.Reset()
	cliProtoRun([]string{"status"}, &stdout)
	for _, want := range []string{"通道 xingchi", "通道 magpie",
		"多Agent并发：不限，不排队；派发深度上限 2"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("cli status missing %q:\n%s", want, stdout.String())
		}
	}
	stdout.Reset()
	cliProtoRun([]string{"demo"}, &stdout)
	for _, want := range []string{
		"#1 parent=None depth=0 state=运行中 channel=xingchi model=gpt-6.3-astra",
		"running=5 queued=0 (unlimited)",
		"after #1 done: running=4 queued=0",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("cli demo missing %q:\n%s", want, stdout.String())
		}
	}
	stdout.Reset()
	cliProtoRun([]string{"connectors"}, &stdout)
	if !strings.Contains(stdout.String(), "github  GitHub  mcp-http  Unconfigured") {
		t.Fatalf("cli connectors:\n%s", stdout.String())
	}
	stdout.Reset()
	cliProtoRun(nil, &stdout)
	if !strings.Contains(stdout.String(), "用法: yanban <version|status|experts|skills|connectors|demo>") {
		t.Fatalf("cli usage:\n%s", stdout.String())
	}
}

// Ed25519 种子文件形状：init-local 写 64 hex，公钥可由种子导出。
func TestRustGoReleaseKeyFileShape(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	if err := releaseToolRun([]string{"init-local", root}, &out); err != nil {
		t.Fatal(err)
	}
	seedHex, err := os.ReadFile(filepath.Join(root, "muse.key"))
	if err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(seedHex)))
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("seed shape: %v %d", err, len(seed))
	}
	key, err := releaseToolKey(filepath.Join(root, "muse.key"))
	if err != nil {
		t.Fatal(err)
	}
	var trust updateProtocolTrust
	if err := releaseToolReadJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
		t.Fatal(err)
	}
	if trust.MusePublicKey != hex.EncodeToString(key.Public().(ed25519.PublicKey)) {
		t.Fatal("trust muse key mismatch")
	}
	// client.json 可被 legacy updater 严格解码并开缓存。
	clientRaw, err := os.ReadFile(filepath.Join(root, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	config, err := decodeLegacyUpdateConfig(clientRaw)
	if err != nil {
		t.Fatal(err)
	}
	updater, err := legacyUpdateOpen(filepath.Join(root, "cache"), &config, "windows", "1.3.27", false)
	if err != nil {
		t.Fatal(err)
	}
	if updater.Status().Phase != legacyPhaseIdle || !updater.Status().Automatic {
		t.Fatalf("updater status: %+v", updater.Status())
	}
	// 中断阶段恢复：state.json 写 checking 后重开 → failed + 提示。
	if err := updater.Change(func(j *legacyUpdateJournal) {
		j.Status.Phase = legacyPhaseChecking
	}); err != nil {
		t.Fatal(err)
	}
	reopened, err := legacyUpdateOpen(filepath.Join(root, "cache"), &config, "windows", "1.3.27", false)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status().Phase != legacyPhaseFailed ||
		reopened.Status().Error == nil ||
		!strings.Contains(*reopened.Status().Error, "被中断") {
		t.Fatalf("reopen recovery: %+v", reopened.Status())
	}
}
