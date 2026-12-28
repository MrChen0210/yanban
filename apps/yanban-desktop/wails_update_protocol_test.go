package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateProtocolCanonicalMatchesSerdeJSON(t *testing.T) {
	// 键排序、<>& 与中文不转义、控制字符转义——与 serde_json 输出一致。
	got, err := updateProtocolCanonical(map[string]any{
		"b": []any{1, true, nil},
		"a": "<b>&中文\n\t\u0001",
		"c": map[string]any{"z": 2, "y": "x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":"<b>&中文\n\t\u0001","b":[1,true,null],"c":{"y":"x","z":2}}`
	if string(got) != want {
		t.Fatalf("canonical = %s, want %s", got, want)
	}
}

func TestUpdateProtocolSignVerifyDomainSeparation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	signed, err := updateProtocolSign("payload", priv, "yanban-artifact-v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := updateProtocolVerifySignature(signed, pubHex, "yanban-artifact-v1"); err != nil {
		t.Fatal(err)
	}
	// 换 domain 或篡改 payload 都必须失败。
	if err := updateProtocolVerifySignature(signed, pubHex, "yanban-manifest-v1"); err == nil {
		t.Fatal("cross-domain signature accepted")
	}
	signed.Payload = "tampered"
	if err := updateProtocolVerifySignature(signed, pubHex, "yanban-artifact-v1"); err == nil {
		t.Fatal("tampered payload accepted")
	}
}

func TestUpdateProtocolSemver(t *testing.T) {
	for _, bad := range []string{"v1.2.3", "1.2", "01.2.3", "1.2.3-", "1.2.3-01", "1.2.3+", "1.2.x", ""} {
		if _, err := updateProtocolParseVersion(bad); err == nil {
			t.Fatalf("version %q accepted", bad)
		}
	}
	cases := []struct {
		candidate, current string
		newer              bool
	}{
		{"1.3.28", "1.3.27", true},
		{"1.3.27", "1.3.27", false},
		{"2.0.0-alpha", "2.0.0", false},
		{"2.0.0", "2.0.0-rc.1", true},
		{"1.0.0+build2", "1.0.0+build1", false}, // precedence 忽略 build
		{"1.0.0-alpha.2", "1.0.0-alpha.10", false},
		{"1.0.0-alpha.beta", "1.0.0-beta", false},
	}
	for _, c := range cases {
		got, err := updateProtocolNewer(c.candidate, c.current)
		if err != nil || got != c.newer {
			t.Fatalf("newer(%s,%s)=%v,%v want %v", c.candidate, c.current, got, err, c.newer)
		}
	}
}

func TestUpdateProtocolURLs(t *testing.T) {
	if err := updateProtocolValidateURL("http://127.0.0.1:8765/win.exe"); err != nil {
		t.Fatal(err)
	}
	if err := updateProtocolValidateURL("http://[::1]:8765/win.exe"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"https://127.0.0.1/win.exe", "http://example.com/win.exe",
		"http://user@127.0.0.1/win.exe", "http://127.0.0.1/win.exe#frag",
	} {
		if err := updateProtocolValidateURL(bad); err == nil {
			t.Fatalf("local URL %q accepted", bad)
		}
	}
	good := "https://github.com/MrChen0210/yanban/releases/download/v1.3.28/yanban.exe"
	if err := updateProtocolValidateProductionURL(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"https://github.com/other/yanban/releases/download/v1/x.exe",
		"https://github.com/MrChen0210/yanban/releases/../x.exe",
		"http://github.com/MrChen0210/yanban/releases/download/v1/x.exe",
		"https://evil.example/MrChen0210/yanban/releases/download/v1/x.exe",
	} {
		if err := updateProtocolValidateProductionURL(bad); err == nil {
			t.Fatalf("production URL %q accepted", bad)
		}
	}
}

// buildUpdateProtocolRelease 构造一份完整合法的签名发布（本地测试环境）。
func buildUpdateProtocolRelease(t *testing.T) (updateProtocolRelease, updateProtocolTrust, ed25519.PrivateKey) {
	t.Helper()
	releasePub, releasePriv, _ := ed25519.GenerateKey(nil)
	musePub, musePriv, _ := ed25519.GenerateKey(nil)
	sshPub, sshPriv, _ := ed25519.GenerateKey(nil)
	trust := updateProtocolTrust{
		ReleasePublicKey:        hex.EncodeToString(releasePub),
		MusePublicKey:           hex.EncodeToString(musePub),
		SSHAttestationPublicKey: hex.EncodeToString(sshPub),
	}
	winHash := updateProtocolHashBytes([]byte("windows-binary"))
	manifest := updateProtocolManifest{
		SchemaVersion: 1, Version: "1.3.28", Channel: "stable", DataSchema: 2,
		MinCompatibleVersion: "1.3.0", ReleaseNotes: "notes",
		MuseProtocol: "muse-control/1", PublishedAtMs: 1_100_000,
		Artifacts: map[string]updateProtocolArtifact{
			"windows": {URL: "http://127.0.0.1:8765/win.exe", Size: 14, SHA256: winHash},
		},
		RollbackSHA256: updateProtocolHashBytes([]byte("rollback")),
		Environment:    "local-test",
	}
	for platform, a := range manifest.Artifacts {
		sig, err := updateProtocolSignArtifact(&manifest, platform, releasePriv)
		if err != nil {
			t.Fatal(err)
		}
		a.Signature = sig
		manifest.Artifacts[platform] = a
	}
	canonical, err := updateProtocolCanonical(&manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestHash := updateProtocolHashBytes(canonical)
	nonce := "00112233445566778899aabbccddeeff"
	challenge := &updateProtocolSSHChallenge{
		SchemaVersion: 1, Nonce: nonce, Version: "1.3.28", Channel: "stable",
		ManifestSHA256: manifestHash, CandidateSHA256: winHash,
		IssuedAtMs: 1_100_000, ExpiresAtMs: 1_400_000,
	}
	attestation := updateProtocolSSHAttestation{
		SchemaVersion: 1, Version: "1.3.28", Channel: "stable",
		ManifestSHA256: manifestHash, CandidateSHA256: winHash,
		Transport: "ssh", PeerHost: "203.0.113.7",
		HostKeySHA256: updateProtocolHashBytes([]byte("host-key")),
		TunnelID:      "ffeeddccbbaa99887766554433221100",
		Challenge:     nonce, WindowReadable: true, DispatchVerified: true,
		IssuedAtMs: 1_100_000, ExpiresAtMs: 1_400_000,
	}
	signedAtt, err := updateProtocolSign(attestation, sshPriv, "yanban-ssh-attestation-v1")
	if err != nil {
		t.Fatal(err)
	}
	proof := updateProtocolProof{
		SchemaVersion: 1, Version: "1.3.28", Channel: "stable",
		ManifestSHA256: manifestHash, Environment: "local-test",
		MuseIdentity: "muse/test", IssuedAtMs: 1_000_000, ExpiresAtMs: 1_600_000,
		Checks: map[string]updateProtocolCheck{
			"connectivity":     {Outcome: updateProtocolPassed, Evidence: "ok"},
			"read_dispatch":    {Outcome: updateProtocolPassed, Evidence: "ok"},
			"signature_tunnel": {Outcome: updateProtocolPassed, Evidence: updateProtocolSSHEvidence(&attestation)},
			"rollback":         {Outcome: updateProtocolPassed, Evidence: "ok"},
		},
		SSHAttestation: &signedAtt,
		SSHChallenge:   challenge,
	}
	signedManifest, err := updateProtocolSign(manifest, releasePriv, "yanban-manifest-v1")
	if err != nil {
		t.Fatal(err)
	}
	signedProof, err := updateProtocolSign(proof, musePriv, "yanban-muse-proof-v1")
	if err != nil {
		t.Fatal(err)
	}
	return updateProtocolRelease{Manifest: signedManifest, Proof: signedProof}, trust, releasePriv
}

func TestUpdateProtocolValidateRelease(t *testing.T) {
	release, trust, _ := buildUpdateProtocolRelease(t)
	if err := updateProtocolValidateRelease(&release, &trust, 1_200_000, true); err != nil {
		t.Fatalf("publishing validate: %v", err)
	}
	// 已发布后证明过期不作废（publishing=false，at 在发布时间之后）。
	if err := updateProtocolValidateRelease(&release, &trust, 9_999_999, false); err != nil {
		t.Fatalf("installed validate: %v", err)
	}
	// 发布时已过证明窗必须拒绝。
	if err := updateProtocolValidateRelease(&release, &trust, 1_600_000, true); err == nil {
		t.Fatal("expired proof accepted for publishing")
	}
	// 篡改清单版本（签名失效）必须拒绝。
	tampered := release
	tampered.Manifest.Payload.Version = "9.9.9"
	if err := updateProtocolValidateRelease(&tampered, &trust, 1_200_000, true); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	// SSH 公钥与 Muse 公钥重复必须拒绝。
	dupTrust := trust
	dupTrust.SSHAttestationPublicKey = trust.MusePublicKey
	if err := updateProtocolValidateRelease(&release, &dupTrust, 1_200_000, true); err == nil {
		t.Fatal("duplicate ssh key accepted")
	}
	// 严格解码：未知字段拒绝，合法 JSON 往返可验。
	raw, err := json.Marshal(release)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeUpdateProtocolRelease(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := updateProtocolValidateRelease(&decoded, &trust, 1_200_000, true); err != nil {
		t.Fatalf("round-trip validate: %v", err)
	}
	var withUnknown map[string]any
	if err := json.Unmarshal(raw, &withUnknown); err != nil {
		t.Fatal(err)
	}
	withUnknown["extra"] = 1
	rawUnknown, _ := json.Marshal(withUnknown)
	if _, err := decodeUpdateProtocolRelease(rawUnknown); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestUpdateProtocolVerifyArtifactFile(t *testing.T) {
	release, trust, _ := buildUpdateProtocolRelease(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "win.exe")
	if err := os.WriteFile(good, []byte("windows-binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &release.Manifest.Payload
	if err := updateProtocolVerifyArtifact(m, "windows", good, &trust); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.exe")
	if err := os.WriteFile(bad, []byte("windows-binarx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := updateProtocolVerifyArtifact(m, "windows", bad, &trust); err == nil {
		t.Fatal("tampered artifact accepted")
	}
	if err := updateProtocolVerifyArtifact(m, "linux", good, &trust); err == nil {
		t.Fatal("missing platform accepted")
	}
}

func TestMakeUpdatePatchRoundTrip(t *testing.T) {
	base := bytes.Repeat([]byte("yanban-desktop-binary-block-0123456789"), 8000) // ~304KB
	target := append([]byte{}, base...)
	copy(target[100_000:], []byte("PATCHED-REGION"))
	target = append(target, []byte("-tail")...)
	patch, summary, err := makeUpdatePatch(base, target, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch) >= len(target)/2 {
		t.Fatalf("patch %d bytes not much smaller than target %d; dictionary not used", len(patch), len(target))
	}
	if summary.PatchSize != len(patch) || summary.TargetSize != len(target) ||
		summary.BaseSHA256 != updateProtocolHashBytes(base) ||
		summary.TargetSHA256 != updateProtocolHashBytes(target) ||
		summary.PatchSHA256 != updateProtocolHashBytes(patch) {
		t.Fatalf("summary mismatch: %+v", summary)
	}
	restored, err := restoreUpdatePatch(base, patch, uint64(len(target)))
	if err != nil || !bytes.Equal(restored, target) {
		t.Fatalf("restore: %v equal=%v", err, bytes.Equal(restored, target))
	}
	// 错误字典还原必须失败或长度不符。
	wrongBase := bytes.Repeat([]byte("x"), len(base))
	if _, err := restoreUpdatePatch(wrongBase, patch, uint64(len(target))); err == nil {
		// zstd 字典不匹配时可能解出等长乱码；帧校验和应拦截，拦截不了则
		// 至少内容必须不同（客户端随后有 SHA-256 校验兜底）。
		restoredWrong, _ := restoreUpdatePatch(wrongBase, patch, uint64(len(target)))
		if bytes.Equal(restoredWrong, target) {
			t.Fatal("wrong dictionary restored target")
		}
	}
	// 超上限返回哨兵错误。
	if _, _, err := makeUpdatePatch(base, target, 10); err == nil ||
		!strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("oversize patch err = %v", err)
	}
	// 空目标与空基准不崩。
	if _, _, err := makeUpdatePatch(base, nil, 0); err != nil {
		t.Fatalf("empty target: %v", err)
	}
	if _, _, err := makeUpdatePatch(nil, target, 0); err != nil {
		t.Fatalf("empty base: %v", err)
	}
}
