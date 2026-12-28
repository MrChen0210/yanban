package main

// Go 重写 crates/yanban-core/src/bin/yanban-update.rs（B 类：发布签名 /
// serve-local）与它依赖的 update/gate.rs（atomic_json + publish 通道门）。
//
// 桌面子命令入口：yanban yanban-update <command> ...（wails_main.go 在
// GUI 启动前分发，与 yanban-patch 同惯例）。命令面与 Rust 版逐字一致：
// init-local / ssh-challenge / candidate / candidate-production /
// ssh-attestation / verify / publish-local / serve-local；参数个数校验、
// 退出码（错误 1 并把文案打到 stderr）、stdout 文案、落盘文件
// （release.key/muse.key/ssh.key/trust.json/client.json/candidate.json/
// SHA256SUMS.txt/ssh-challenge.json/ssh-attestation.json/proof.json/
// release.json/publish.token/listen.port/gate-audit.jsonl/channel/stable.json）
// 与 Rust 版一致。不存在强制 / 跳过证明选项。
//
// serve-local 是原始 TCP HTTP/1.1 实现（对齐 Rust 手写 serve/respond）：
// POST /publish（x-publish-token 鉴权 → gate publish → 审计 jsonl）、
// GET /stable.json、GET /artifacts/<sha256>（Range 断点）。只绑回环、
// 限时 1–3600 秒自动退出。

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// --- update/gate.rs 等价 ---

// updateGateAtomicJSON 对齐 gate::atomic_json：规范 JSON 写临时文件、
// fsync、rename 原子替换。临时名 .update-<24 hex>.tmp。
func updateGateAtomicJSON(path string, value any) error {
	parent := filepath.Dir(path)
	if parent == "" {
		return errors.New("路径无父目录")
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return errors.New("无法创建目录")
	}
	suffix, err := releaseVerifyRandomHex(12)
	if err != nil {
		return err
	}
	tmp := filepath.Join(parent, ".update-"+suffix+".tmp")
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return errors.New("无法写入临时文件")
	}
	canonical, err := updateProtocolCanonical(value)
	if err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := file.Write(canonical); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return errors.New("无法持久化文件")
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return errors.New("无法持久化文件")
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return errors.New("无法持久化文件")
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return errors.New("原子替换失败")
	}
	return nil
}

// updateGatePublish 对齐 gate::publish：通道唯一写入路径。独占锁、
// 全量验签（publishing=true）、幂等、拒绝降级/同版本替换。
func updateGatePublish(root string, release *updateProtocolRelease, trust *updateProtocolTrust) (string, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", errors.New("通道目录不可用")
	}
	lock, err := os.OpenFile(filepath.Join(root, "publish.lock"),
		os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return "", errors.New("通道锁不可用")
	}
	defer lock.Close()
	if err := releaseToolTryLock(lock); err != nil {
		return "", err
	}
	defer releaseToolUnlock(lock)
	if err := updateProtocolValidateRelease(release, trust, releaseVerifyNowMs(), true); err != nil {
		return "", err
	}
	path := filepath.Join(root, "stable.json")
	if _, err := os.Stat(path); err == nil {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", errors.New("通道读取失败")
		}
		current, err := decodeUpdateProtocolRelease(raw)
		if err != nil {
			return "", errors.New("现有通道损坏")
		}
		currentCanonical, err := updateProtocolCanonical(&current)
		if err != nil {
			return "", err
		}
		releaseCanonical, err := updateProtocolCanonical(release)
		if err != nil {
			return "", err
		}
		if bytes.Equal(currentCanonical, releaseCanonical) {
			return "已发布（幂等）", nil
		}
		newer, err := updateProtocolNewer(
			release.Manifest.Payload.Version,
			current.Manifest.Payload.Version)
		if err != nil {
			return "", err
		}
		if !newer {
			return "", errors.New("拒绝通道降级或同版本替换")
		}
	}
	if err := updateGateAtomicJSON(path, release); err != nil {
		return "", err
	}
	return "本地测试通道发布成功", nil
}

// --- yanban-update.rs 等价 ---

func releaseToolReadJSON(path string, dst any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("输入文件不可读")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("输入格式无效")
	}
	return nil
}

// releaseToolKey 对齐 key()：hex 32 字节种子 → Ed25519 私钥。
func releaseToolKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("签名密钥未配置")
	}
	seed, err := updateProtocolUnhex(strings.TrimSpace(string(raw)), ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func releaseToolFileName(path string) (string, error) {
	name := filepath.Base(path)
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "", errors.New("构件文件名无效")
	}
	return name, nil
}

// releaseToolStageAndSign：暂存 Windows 构件、算
// size/sha256、逐构件签名、清单签名。
func releaseToolStageAndSign(root string, manifest updateProtocolManifest, windows string, releaseKey ed25519.PrivateKey, urlFor func(path, hash string) (string, error)) (updateProtocolSigned[updateProtocolManifest], error) {
	artifactDir := filepath.Join(root, "artifacts")
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		return updateProtocolSigned[updateProtocolManifest]{}, errors.New("构件目录创建失败")
	}
	if manifest.Artifacts == nil {
		manifest.Artifacts = map[string]updateProtocolArtifact{}
	}
	for _, item := range []struct{ platform, path string }{
		{"windows", windows},
	} {
		hash, err := updateProtocolHashFile(item.path)
		if err != nil {
			return updateProtocolSigned[updateProtocolManifest]{}, err
		}
		if err := releaseToolCopyFile(item.path, filepath.Join(artifactDir, hash)); err != nil {
			return updateProtocolSigned[updateProtocolManifest]{}, errors.New("构件暂存失败")
		}
		artifactURL, err := urlFor(item.path, hash)
		if err != nil {
			return updateProtocolSigned[updateProtocolManifest]{}, err
		}
		info, err := os.Stat(item.path)
		if err != nil {
			return updateProtocolSigned[updateProtocolManifest]{}, errors.New("构件缺失")
		}
		manifest.Artifacts[item.platform] = updateProtocolArtifact{
			URL:       artifactURL,
			Size:      uint64(info.Size()),
			SHA256:    hash,
			Signature: strings.Repeat("00", 64),
		}
	}
	for _, platform := range []string{"windows"} {
		signature, err := updateProtocolSignArtifact(&manifest, platform, releaseKey)
		if err != nil {
			return updateProtocolSigned[updateProtocolManifest]{}, err
		}
		artifact := manifest.Artifacts[platform]
		artifact.Signature = signature
		manifest.Artifacts[platform] = artifact
	}
	return updateProtocolSign(manifest, releaseKey, "yanban-manifest-v1")
}

func releaseToolCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// runReleaseToolCLI 是 Rust yanban-update 的 Go 入口。返回进程退出码。
func runReleaseToolCLI(args []string) int {
	if err := releaseToolRun(args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func releaseToolRun(args []string, stdout io.Writer) error {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	okLen := false
	switch cmd {
	case "init-local", "ssh-challenge":
		okLen = len(args) == 2
	case "candidate":
		okLen = len(args) == 5
	case "candidate-production": // <root> <ver> <win> <rollback> <notes> <url_prefix> [min_compatible]
		okLen = len(args) == 7 || len(args) == 8
	case "verify":
		okLen = len(args) == 7
	case "publish-local":
		okLen = len(args) == 3
	case "serve-local":
		okLen = len(args) == 3 || len(args) == 4
	case "ssh-attestation": // <root> <peer_host> <host_key_sha256> <tunnel_id>
		okLen = len(args) == 5
	}
	if !okLen {
		return errors.New("命令或参数无效；不存在强制 / 跳过证明选项")
	}
	get := func(n int) (string, error) {
		if n >= len(args) {
			return "", errors.New("缺少参数，请参阅 docs/UPDATE.md")
		}
		return args[n], nil
	}
	arg := func(n int) string {
		value, _ := get(n)
		return value
	}

	switch cmd {
	case "init-local":
		root := arg(1)
		if err := os.MkdirAll(root, 0o755); err != nil {
			return errors.New("创建失败")
		}
		for _, name := range []string{"release.key", "muse.key", "ssh.key"} {
			path := filepath.Join(root, name)
			if _, err := os.Stat(path); os.IsNotExist(err) {
				seed := make([]byte, 32)
				if _, err := rand.Read(seed); err != nil {
					return errors.New("随机数失败")
				}
				if err := os.WriteFile(path, []byte(updateProtocolHex(seed)), 0o600); err != nil {
					return errors.New("密钥写入失败")
				}
			}
		}
		publicKey := func(name string) (string, error) {
			key, err := releaseToolKey(filepath.Join(root, name))
			if err != nil {
				return "", err
			}
			return updateProtocolHex(key.Public().(ed25519.PublicKey)), nil
		}
		releasePub, err := publicKey("release.key")
		if err != nil {
			return err
		}
		musePub, err := publicKey("muse.key")
		if err != nil {
			return err
		}
		// Independent external SSH verifier key; trust fails closed until an
		// attestation signed by this key is supplied for the fresh challenge.
		sshPub, err := publicKey("ssh.key")
		if err != nil {
			return err
		}
		trust := updateProtocolTrust{
			ReleasePublicKey:        releasePub,
			MusePublicKey:           musePub,
			SSHAttestationPublicKey: sshPub,
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
			return err
		}
		config := legacyUpdateConfig{
			Endpoint: "http://127.0.0.1:3481/stable.json",
			Trust:    trust,
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "client.json"), &config); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "本地测试公钥与配置已生成；密钥未输出")

	case "ssh-challenge":
		root := arg(1)
		var manifest updateProtocolSigned[updateProtocolManifest]
		if err := releaseToolReadJSON(filepath.Join(root, "candidate.json"), &manifest); err != nil {
			return err
		}
		var trust updateProtocolTrust
		if err := releaseToolReadJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
			return err
		}
		if err := updateProtocolVerifySignature(manifest, trust.ReleasePublicKey, "yanban-manifest-v1"); err != nil {
			return err
		}
		m := &manifest.Payload
		if err := updateProtocolValidateManifest(m); err != nil {
			return err
		}
		issued := releaseVerifyNowMs()
		nonce, err := releaseVerifyRandomHex(16)
		if err != nil {
			return err
		}
		canonical, err := updateProtocolCanonical(m)
		if err != nil {
			return err
		}
		challenge := updateProtocolSSHChallenge{
			SchemaVersion:   1,
			Nonce:           nonce,
			Version:         m.Version,
			Channel:         m.Channel,
			ManifestSHA256:  updateProtocolHashBytes(canonical),
			CandidateSHA256: m.Artifacts["windows"].SHA256,
			IssuedAtMs:      issued,
			ExpiresAtMs:     issued + 5*60*1000,
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "ssh-challenge.json"), &challenge); err != nil {
			return err
		}
		pretty, _ := json.MarshalIndent(challenge, "", "  ")
		fmt.Fprintln(stdout, string(pretty))

	case "candidate":
		root, version := arg(1), arg(2)
		windows, rollback := arg(3), arg(4)
		releaseKey, err := releaseToolKey(filepath.Join(root, "release.key"))
		if err != nil {
			return err
		}
		rollbackHash, err := updateProtocolHashFile(rollback)
		if err != nil {
			return err
		}
		manifest := updateProtocolManifest{
			SchemaVersion:        1,
			Version:              version,
			Channel:              "stable",
			DataSchema:           2,
			MinCompatibleVersion: "1.0.0",
			ReleaseNotes:         "本地自动检查、断点下载、签名校验和更新状态。注意：此版本仅用于本地更新演练。",
			MuseProtocol:         "muse-control/1",
			PublishedAtMs:        releaseVerifyNowMs() + 1000,
			Artifacts:            map[string]updateProtocolArtifact{},
			RollbackSHA256:       rollbackHash,
			Environment:          "local-test",
		}
		signed, err := releaseToolStageAndSign(root, manifest, windows, releaseKey,
			func(_ string, hash string) (string, error) {
				return "http://127.0.0.1:3481/artifacts/" + hash, nil
			})
		if err != nil {
			return err
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "candidate.json"), &signed); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "候选已暂存，未进入更新通道")

	case "candidate-production":
		root, version := arg(1), arg(2)
		windows, rollback := arg(3), arg(4)
		releaseNotes := arg(5)
		urlPrefix := strings.TrimRight(arg(6), "/")
		minCompatible := "1.0.0"
		if len(args) > 7 {
			minCompatible = args[7]
		}
		releaseKey, err := releaseToolKey(filepath.Join(root, "release.key"))
		if err != nil {
			return err
		}
		rollbackHash, err := updateProtocolHashFile(rollback)
		if err != nil {
			return err
		}
		manifest := updateProtocolManifest{
			SchemaVersion:        1,
			Version:              version,
			Channel:              "stable",
			DataSchema:           2,
			MinCompatibleVersion: minCompatible,
			ReleaseNotes:         releaseNotes,
			MuseProtocol:         "muse-control/1",
			PublishedAtMs:        releaseVerifyNowMs() + 1000,
			Artifacts:            map[string]updateProtocolArtifact{},
			RollbackSHA256:       rollbackHash,
			Environment:          updateProtocolProductionEnvironment,
		}
		signed, err := releaseToolStageAndSign(root, manifest, windows, releaseKey,
			func(path, _ string) (string, error) {
				name, err := releaseToolFileName(path)
				if err != nil {
					return "", err
				}
				return urlPrefix + "/" + name, nil
			})
		if err != nil {
			return err
		}
		// Fail closed if the produced production manifest is not contract-valid
		// (e.g. a non-GitHub download prefix).
		if err := updateProtocolValidateManifest(&signed.Payload); err != nil {
			return err
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "candidate.json"), &signed); err != nil {
			return err
		}
		// SHA256SUMS over the release binaries the user downloads, plus the
		// candidate manifest (final update-stable.json is produced after `verify`).
		var sums strings.Builder
		for _, path := range []string{windows, rollback} {
			hash, err := updateProtocolHashFile(path)
			if err != nil {
				return err
			}
			name, err := releaseToolFileName(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&sums, "%s  %s\n", hash, name)
		}
		candidateHash, err := updateProtocolHashFile(filepath.Join(root, "candidate.json"))
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  %s\n", candidateHash, "candidate.json")
		if err := os.WriteFile(filepath.Join(root, "SHA256SUMS.txt"), []byte(sums.String()), 0o644); err != nil {
			return errors.New("SHA256SUMS 写入失败")
		}
		fmt.Fprintln(stdout, "生产候选已生成：candidate.json（environment=production）+ SHA256SUMS.txt")
		fmt.Fprintf(stdout, "  artifacts URL 前缀：%s\n", urlPrefix)
		fmt.Fprintln(stdout, "  下一步：ssh-challenge → ssh-attestation → verify → 将 release.json 作为 update-stable.json 上传")

	case "ssh-attestation":
		root := arg(1)
		peerHost, hostKeySHA256, tunnelID := arg(2), arg(3), arg(4)
		var manifest updateProtocolSigned[updateProtocolManifest]
		if err := releaseToolReadJSON(filepath.Join(root, "candidate.json"), &manifest); err != nil {
			return err
		}
		var challenge updateProtocolSSHChallenge
		if err := releaseToolReadJSON(filepath.Join(root, "ssh-challenge.json"), &challenge); err != nil {
			return err
		}
		var trust updateProtocolTrust
		if err := releaseToolReadJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
			return err
		}
		at := releaseVerifyNowMs()
		if at < challenge.IssuedAtMs {
			return errors.New("SSH 挑战尚未生效（时间戳在未来）")
		}
		// Keep the attestation valid for the full challenge window: the Muse
		// verification performs a real model dispatch that can take minutes.
		expires := challenge.ExpiresAtMs
		if expires <= at {
			return errors.New("SSH 挑战已过期，请重新执行 ssh-challenge")
		}
		sshKey, err := releaseToolKey(filepath.Join(root, "ssh.key"))
		if err != nil {
			return err
		}
		attestation, err := updateProtocolSign(updateProtocolSSHAttestation{
			SchemaVersion:    1,
			Version:          challenge.Version,
			Channel:          challenge.Channel,
			ManifestSHA256:   challenge.ManifestSHA256,
			CandidateSHA256:  challenge.CandidateSHA256,
			Transport:        "ssh",
			PeerHost:         peerHost,
			HostKeySHA256:    hostKeySHA256,
			TunnelID:         tunnelID,
			Challenge:        challenge.Nonce,
			WindowReadable:   true,
			DispatchVerified: true,
			IssuedAtMs:       at,
			ExpiresAtMs:      expires,
		}, sshKey, "yanban-ssh-attestation-v1")
		if err != nil {
			return err
		}
		// Self-check binding against the fresh challenge and trust root.
		if err := updateProtocolValidateSSH(&manifest.Payload, &challenge, &attestation, &trust, at, false); err != nil {
			return err
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "ssh-attestation.json"), &attestation); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "SSH 证明已生成并绑定当前候选（本地测试密钥；生产必须由独立外部 SSH 验证器出具，不冒充外部身份）")

	case "verify":
		root := arg(1)
		var manifest updateProtocolSigned[updateProtocolManifest]
		if err := releaseToolReadJSON(filepath.Join(root, "candidate.json"), &manifest); err != nil {
			return err
		}
		var trust updateProtocolTrust
		if err := releaseToolReadJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
			return err
		}
		if err := updateProtocolVerifySignature(manifest, trust.ReleasePublicKey, "yanban-manifest-v1"); err != nil {
			return err
		}
		museKey, err := releaseToolKey(filepath.Join(root, "muse.key"))
		if err != nil {
			return err
		}
		proof, err := releaseVerifyRun(&manifest.Payload, releaseVerifyProbeConfig{
			Endpoint:           arg(2),
			TokenFile:          arg(3),
			Candidate:          arg(4),
			Rollback:           arg(5),
			DataDir:            arg(6),
			SSHChallengeFile:   filepath.Join(root, "ssh-challenge.json"),
			SSHAttestationFile: filepath.Join(root, "ssh-attestation.json"),
			Trust:              &trust,
		}, museKey)
		if err != nil {
			return err
		}
		release := updateProtocolRelease{Manifest: manifest, Proof: proof}
		result := updateProtocolValidateRelease(&release, &trust, releaseVerifyNowMs(), true)
		if err := updateGateAtomicJSON(filepath.Join(root, "proof.json"), &proof); err != nil {
			return err
		}
		if err := updateGateAtomicJSON(filepath.Join(root, "release.json"), &release); err != nil {
			return err
		}
		pretty, _ := json.MarshalIndent(proof.Payload.Checks, "", "  ")
		fmt.Fprintln(stdout, string(pretty))
		if result != nil {
			return result
		}
		fmt.Fprintln(stdout, "Muse 四项通过；证明已留档；未发布")

	case "publish-local":
		root := arg(1)
		var value json.RawMessage
		if err := releaseToolReadJSON(arg(2), &value); err != nil {
			return err
		}
		tokenRaw, err := os.ReadFile(filepath.Join(root, "publish.token"))
		if err != nil {
			return errors.New("发布端尚未启动")
		}
		return releaseToolPublishLocal(value, strings.TrimSpace(string(tokenRaw)), stdout)

	case "serve-local":
		root := arg(1)
		seconds, err := strconv.ParseUint(arg(2), 10, 64)
		if err != nil {
			return errors.New("服务超时无效")
		}
		if seconds == 0 || seconds > 3600 {
			return errors.New("本地服务限时 1–3600 秒")
		}
		var trust updateProtocolTrust
		if err := releaseToolReadJSON(filepath.Join(root, "trust.json"), &trust); err != nil {
			return err
		}
		token, err := releaseVerifyRandomHex(32)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root, "publish.token"), []byte(token), 0o600); err != nil {
			return errors.New("发布认证写入失败")
		}
		port := 3481
		if len(args) > 3 {
			parsed, err := strconv.ParseUint(args[3], 10, 16)
			if err != nil {
				return errors.New("本地测试端口无效")
			}
			port = int(parsed)
		}
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return errors.New("本地测试通道端口被占用")
		}
		defer listener.Close()
		actualPort := listener.Addr().(*net.TCPAddr).Port
		if err := os.WriteFile(filepath.Join(root, "listen.port"), []byte(strconv.Itoa(actualPort)), 0o644); err != nil {
			return errors.New("端口记录失败")
		}
		fmt.Fprintf(stdout, "本地通道 127.0.0.1:%d；自动退出 %d 秒\n", actualPort, seconds)
		deadline := time.Now().Add(time.Duration(seconds) * time.Second)
		for time.Now().Before(deadline) {
			if tcpListener, ok := listener.(*net.TCPListener); ok {
				_ = tcpListener.SetDeadline(time.Now().Add(50 * time.Millisecond))
			}
			stream, err := listener.Accept()
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					continue
				}
				break
			}
			_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
			_ = stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := releaseToolServe(stream, root, &trust, token); err != nil {
				_ = releaseToolRespond(stream, 400, []byte(err.Error()), "")
			}
			_ = stream.Close()
		}

	default:
		return errors.New("未知命令；无 force / skip / 人工放行选项")
	}
	return nil
}

// releaseToolPublishLocal 对齐 publish-local：把 release JSON POST 到
// 本地通道 /publish，打印 HTTP 状态与响应体，非 2xx 报错。
func releaseToolPublishLocal(value json.RawMessage, token string, stdout io.Writer) error {
	client := &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
		},
	}
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:3481/publish",
		bytes.NewReader(value))
	if err != nil {
		return errors.New("HTTP 初始化失败")
	}
	req.Header.Set("x-publish-token", token)
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("通道端请求失败")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Fprintf(stdout, "HTTP %d %s: %s\n", resp.StatusCode, http.StatusText(resp.StatusCode), string(body))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("发布被拒绝")
	}
	return nil
}

// releaseToolRespond 对齐 respond()。
func releaseToolRespond(stream net.Conn, status int, body []byte, contentRange string) error {
	reason := "Bad Request"
	switch status {
	case 200:
		reason = "OK"
	case 206:
		reason = "Partial Content"
	case 401:
		reason = "Unauthorized"
	case 403:
		reason = "Forbidden"
	case 404:
		reason = "Not Found"
	}
	rangeHeader := ""
	if contentRange != "" {
		rangeHeader = fmt.Sprintf("Content-Range: %s\r\n", contentRange)
	}
	header := fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Length: %d\r\nContent-Type: application/json\r\nCache-Control: no-store\r\nAccept-Ranges: bytes\r\n%sConnection: close\r\n\r\n",
		status, reason, len(body), rangeHeader)
	if _, err := io.WriteString(stream, header); err != nil {
		return errors.New("响应失败")
	}
	if _, err := stream.Write(body); err != nil {
		return errors.New("响应中断")
	}
	return nil
}

// releaseToolServe 对齐 serve()：手写 HTTP/1.1 请求解析。
func releaseToolServe(stream net.Conn, root string, trust *updateProtocolTrust, token string) error {
	var raw []byte
	buf := make([]byte, 8192)
	headerEnd := -1
	for headerEnd < 0 {
		n, err := stream.Read(buf)
		if err != nil {
			return errors.New("请求读取超时")
		}
		if n == 0 {
			return errors.New("请求中断")
		}
		raw = append(raw, buf[:n]...)
		if len(raw) > 512*1024 {
			return errors.New("请求过大")
		}
		if idx := bytes.Index(raw, []byte("\r\n\r\n")); idx >= 0 {
			headerEnd = idx + 4
		}
	}
	header := string(raw[:headerEnd])
	lines := strings.Split(strings.ReplaceAll(header, "\r\n", "\n"), "\n")
	request := strings.Fields(lines[0])
	if len(request) != 3 {
		return errors.New("请求无效")
	}
	headers := map[string]string{}
	for _, line := range lines[1:] {
		if key, value, ok := strings.Cut(line, ":"); ok {
			headers[strings.ToLower(key)] = strings.TrimSpace(value)
		}
	}
	size := 0
	if parsed, err := strconv.Atoi(headers["content-length"]); err == nil {
		size = parsed
	}
	if size > 256*1024 {
		return errors.New("请求体过大")
	}
	for len(raw) < headerEnd+size {
		n, err := stream.Read(buf)
		if err != nil {
			return errors.New("请求体超时")
		}
		if n == 0 {
			return errors.New("请求中断")
		}
		raw = append(raw, buf[:n]...)
	}
	method, path := request[0], request[1]
	switch {
	case method == "POST" && path == "/publish":
		if headers["x-publish-token"] != token {
			return releaseToolRespond(stream, 401, []byte("publish authentication required"), "")
		}
		release, decodeErr := decodeUpdateProtocolRelease(raw[headerEnd : headerEnd+size])
		var result string
		var publishErr error
		if decodeErr != nil {
			publishErr = errors.New("Muse 证明缺失 / 清单格式错误")
		} else {
			result, publishErr = updateGatePublish(filepath.Join(root, "channel"), &release, trust)
		}
		status := 200
		if publishErr != nil {
			status = 403
			result = publishErr.Error()
		}
		body, _ := json.Marshal(map[string]any{
			"status": status,
			"result": result,
			"at_ms":  releaseVerifyNowMs(),
		})
		audit, err := os.OpenFile(filepath.Join(root, "gate-audit.jsonl"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return errors.New("审计写入失败")
		}
		writer := bufio.NewWriter(audit)
		_, _ = writer.Write(body)
		_ = writer.WriteByte('\n')
		_ = writer.Flush()
		_ = audit.Close()
		return releaseToolRespond(stream, status, body, "")
	case method == "GET" && path == "/stable.json":
		body, err := os.ReadFile(filepath.Join(root, "channel", "stable.json"))
		if err != nil {
			return releaseToolRespond(stream, 404, []byte("no published update"), "")
		}
		return releaseToolRespond(stream, 200, body, "")
	case method == "GET" && strings.HasPrefix(path, "/artifacts/"):
		hash := strings.TrimPrefix(path, "/artifacts/")
		if _, err := updateProtocolUnhex(hash, 32); err != nil {
			return err
		}
		body, err := os.ReadFile(filepath.Join(root, "artifacts", hash))
		if err != nil {
			return errors.New("构件不存在")
		}
		offset := 0
		if rangeHeader, ok := headers["range"]; ok {
			if rest, ok := strings.CutPrefix(rangeHeader, "bytes="); ok {
				if rest, ok := strings.CutSuffix(rest, "-"); ok {
					if parsed, err := strconv.Atoi(rest); err == nil {
						offset = parsed
					}
				}
			}
		}
		if offset >= len(body) {
			return releaseToolRespond(stream, 400, []byte("invalid range"), "")
		}
		if offset > 0 {
			return releaseToolRespond(stream, 206, body[offset:],
				fmt.Sprintf("bytes %d-%d/%d", offset, len(body)-1, len(body)))
		}
		return releaseToolRespond(stream, 200, body, "")
	default:
		return releaseToolRespond(stream, 404, []byte("unknown local-test endpoint"), "")
	}
}
