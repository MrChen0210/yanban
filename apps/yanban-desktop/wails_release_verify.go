package main

// Go 重写 crates/yanban-core/src/update/verify.rs（B 类：发布验证 runner）。
//
// Muse-driven verification runner. Failed/unknown probes are signed as
// failed; the publisher still refuses them. No secret is serialized into
// evidence. 四项检查（connectivity / read_dispatch / signature_tunnel /
// rollback）与 runtime_check（重启后复验）的请求形状、HMAC 签名头
// （x-muse-timestamp/nonce/signature，消息 = method\npath\nts\nnonce\n+body）、
// 派发渠道尝试顺序（codex-cli/max → xingchi/persistent）、标记相关性与
// 错误文案逐条对齐 Rust 版。
//
// 差异：reqwest blocking 改 net/http 同步客户端（无代理、无重定向、
// 连接超时 3s；runtime_check 总超时 26s，run 总超时 12s，与 Rust 一致）。

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"crypto/ed25519"
)

// releaseVerifyProbeModel 对齐 Rust PROBE_MODEL。
const releaseVerifyProbeModel = "gpt-6.3-astra"

// releaseVerifyProbeConfig 对齐 Rust ProbeConfig。
type releaseVerifyProbeConfig struct {
	Endpoint           string
	TokenFile          string
	Rollback           string
	Candidate          string
	DataDir            string
	SSHChallengeFile   string
	SSHAttestationFile string
	Trust              *updateProtocolTrust
}

func releaseVerifyRandomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.New("随机数失败")
	}
	return hex.EncodeToString(buf), nil
}

func releaseVerifyHMACSHA256(key, msg []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(msg)
	return mac.Sum(nil)
}

func releaseVerifyNowMs() uint64 {
	return uint64(time.Now().UnixMilli())
}

// releaseVerifyHTTPClient 对齐 reqwest blocking builder：no_proxy、
// redirect none、connect_timeout 3s、timeout total。
func releaseVerifyHTTPClient(total time.Duration) *http.Client {
	return &http.Client{
		Timeout: total,
		Transport: &http.Transport{
			Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
			DialContext: (&net.Dialer{
				Timeout: 3 * time.Second,
			}).DialContext,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// releaseVerifyReplyContains 对齐 reply_contains。
func releaseVerifyReplyContains(v map[string]any, expected string) bool {
	task, _ := v["task"].(map[string]any)
	if task["state"] != "done" && task["status"] != "done" {
		return false
	}
	messages, _ := v["messages"].([]any)
	for _, item := range messages {
		message, _ := item.(map[string]any)
		if message["role"] != "assistant" {
			continue
		}
		content, _ := message["content"].(string)
		if content == "" {
			content, _ = message["text"].(string)
		}
		if strings.TrimSpace(content) == expected {
			return true
		}
	}
	return false
}

// releaseVerifySignedCall 构造 HMAC 签名请求并返回 (status, JSON 值)。
// nonceBytes 对齐 Rust 两处 random_hex 长度（runtime 12 / run 16）。
func releaseVerifySignedCall(client *http.Client, endpoint, token string, nonceBytes int, contentType bool, method, path string, bodyValue any) (int, map[string]any, error) {
	var body []byte
	if method != http.MethodGet {
		body, _ = json.Marshal(bodyValue)
	}
	ts := fmt.Sprintf("%d", releaseVerifyNowMs())
	nonce, err := releaseVerifyRandomHex(nonceBytes)
	if err != nil {
		return 0, nil, err
	}
	msg := []byte(fmt.Sprintf("%s\n%s\n%s\n%s\n", method, path, ts, nonce))
	msg = append(msg, body...)
	req, err := http.NewRequest(method, endpoint+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("x-muse-timestamp", ts)
	req.Header.Set("x-muse-nonce", nonce)
	req.Header.Set("x-muse-signature",
		hex.EncodeToString(releaseVerifyHMACSHA256([]byte(strings.TrimSpace(token)), msg)))
	if contentType {
		req.Header.Set("content-type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, value, nil
}

// releaseVerifyRuntimeCheck 对齐 verify::runtime_check（重启后复验）。
func releaseVerifyRuntimeCheck(m *updateProtocolManifest, endpoint, tokenPath, candidate, previous, data string) (map[string]any, error) {
	if err := updateProtocolValidateURL(endpoint); err != nil {
		return nil, err
	}
	rollbackHash, err := updateProtocolHashFile(previous)
	if err != nil {
		return nil, err
	}
	if rollbackHash != m.RollbackSHA256 {
		return nil, errors.New("重启后回滚路径不可用")
	}
	if info, err := os.Stat(data); err != nil || !info.IsDir() {
		return nil, errors.New("重启后回滚路径不可用")
	}
	tokenRaw, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, errors.New("重启后 Muse 令牌不可读")
	}
	token := string(tokenRaw)
	client := releaseVerifyHTTPClient(26 * time.Second)
	call := func(method, path string, body any) (map[string]any, error) {
		status, value, err := releaseVerifySignedCall(client, endpoint, token, 12, false, method, path, body)
		if err != nil {
			// Rust 版区分连接失败与 JSON 不可读：200 但 body 非 JSON
			// 报数据不可读；非 200 非 JSON 只报 HTTP 状态；其余不可达。
			if status == 200 {
				return nil, errors.New("Muse 数据不可读")
			}
			if status != 0 {
				return nil, fmt.Errorf("重启后 Muse 请求失败：HTTP %d", status)
			}
			return nil, errors.New("重启后 Muse 不可达")
		}
		if status != 200 {
			detail, _ := value["message"].(string)
			if runes := []rune(detail); len(runes) > 120 {
				detail = string(runes[:120])
			}
			if detail == "" {
				return nil, fmt.Errorf("重启后 Muse 请求失败：HTTP %d", status)
			}
			return nil, fmt.Errorf("重启后 Muse 请求失败：HTTP %d %s", status, detail)
		}
		return value, nil
	}
	caps, err := call(http.MethodGet, "/v1/capabilities", nil)
	if err != nil {
		return nil, err
	}
	candidateHash, err := updateProtocolHashFile(candidate)
	if err != nil {
		return nil, err
	}
	if caps["app_version"] != m.Version ||
		caps["executable_sha256"] != candidateHash ||
		caps["window_readable"] != true {
		return nil, errors.New("重启后实际版本 / 窗口不符")
	}
	if _, err := call(http.MethodGet, "/v1/threads", nil); err != nil {
		return nil, err
	}
	unsignedResp, err := client.Get(endpoint + "/v1/capabilities")
	if err != nil {
		return nil, errors.New("无签名检查失败")
	}
	unsignedStatus := unsignedResp.StatusCode
	_ = unsignedResp.Body.Close()
	if unsignedStatus != 401 {
		return nil, errors.New("重启后未拒绝无签名请求")
	}
	suffix, err := releaseVerifyRandomHex(4)
	if err != nil {
		return nil, err
	}
	marker := "YB-RESTART-" + suffix
	result, err := call(http.MethodPost, "/v1/update-probe", map[string]any{"marker": marker})
	if err != nil {
		return nil, err
	}
	if result["reply"] != marker || result["model"] != releaseVerifyProbeModel || result["effort"] != "max" {
		return nil, errors.New("重启后派发结果不匹配")
	}
	return map[string]any{
		"version":         m.Version,
		"probe":           result,
		"window_readable": true,
		"signed":          200,
		"unsigned":        401,
		"rollback":        true,
		"data_readable":   true,
	}, nil
}

// releaseVerifyRun 对齐 verify::run：跑四项检查并用 Muse 密钥签 Proof。
// 检查失败也照样签名（outcome=failed），发布端拒绝。
func releaseVerifyRun(m *updateProtocolManifest, config releaseVerifyProbeConfig, key ed25519.PrivateKey) (updateProtocolSigned[updateProtocolProof], error) {
	if err := updateProtocolValidateManifest(m); err != nil {
		return updateProtocolSigned[updateProtocolProof]{}, err
	}
	if err := updateProtocolValidateURL(config.Endpoint); err != nil {
		return updateProtocolSigned[updateProtocolProof]{}, err
	}
	tokenRaw, err := os.ReadFile(config.TokenFile)
	if err != nil {
		return updateProtocolSigned[updateProtocolProof]{}, errors.New("Muse 令牌文件不可读")
	}
	token := string(tokenRaw)
	if len(strings.TrimSpace(token)) < 32 {
		return updateProtocolSigned[updateProtocolProof]{}, errors.New("Muse 令牌格式无效")
	}
	client := releaseVerifyHTTPClient(12 * time.Second)
	endpoint := strings.TrimRight(config.Endpoint, "/")

	var sshChallenge *updateProtocolSSHChallenge
	if raw, err := os.ReadFile(config.SSHChallengeFile); err == nil {
		var challenge updateProtocolSSHChallenge
		if json.Unmarshal(raw, &challenge) == nil {
			sshChallenge = &challenge
		}
	}
	var sshAttestation *updateProtocolSigned[updateProtocolSSHAttestation]
	if raw, err := os.ReadFile(config.SSHAttestationFile); err == nil {
		var attestation updateProtocolSigned[updateProtocolSSHAttestation]
		if json.Unmarshal(raw, &attestation) == nil {
			sshAttestation = &attestation
		}
	}

	request := func(method, path string, body any) (int, map[string]any, error) {
		status, value, err := releaseVerifySignedCall(client, endpoint, token, 16, true, method, path, body)
		if err != nil {
			if status != 0 {
				return 0, nil, errors.New("Muse 响应格式无效")
			}
			return 0, nil, errors.New("Muse 请求失败 / 超时")
		}
		return status, value, nil
	}

	checks := map[string]updateProtocolCheck{}
	record := func(name string, evidence string, err error) {
		if err != nil {
			checks[name] = updateProtocolCheck{Outcome: updateProtocolFailed, Evidence: err.Error()}
		} else {
			checks[name] = updateProtocolCheck{Outcome: updateProtocolPassed, Evidence: evidence}
		}
	}

	evidence, err := func() (string, error) {
		status, caps, err := request(http.MethodGet, "/v1/capabilities", nil)
		if err != nil {
			return "", err
		}
		candidateHash, hashErr := updateProtocolHashFile(config.Candidate)
		if hashErr != nil {
			return "", hashErr
		}
		if status != 200 ||
			caps["app_version"] != m.Version ||
			caps["protocol"] != m.MuseProtocol ||
			caps["window_readable"] != true ||
			caps["executable_sha256"] != candidateHash ||
			candidateHash != m.Artifacts["windows"].SHA256 {
			return "", errors.New("候选实际版本 / 窗口 / 散列 / 协议身份不符")
		}
		return fmt.Sprintf("signed capabilities HTTP 200; version=%s; executable=%s",
			m.Version, m.Artifacts["windows"].SHA256), nil
	}()
	record("connectivity", evidence, err)

	evidence, err = func() (string, error) {
		status, _, err := request(http.MethodGet, "/v1/threads", nil)
		if err != nil {
			return "", err
		}
		if status != 200 {
			return "", errors.New("threads 不可读")
		}
		// The official Codex CLI route is preferred because Xingchi rejects
		// direct third-party HTTP clients; direct Xingchi remains a fallback.
		attempts := [][2]string{{"codex-cli", "max"}, {"xingchi", "persistent"}}
		var errs []string
		for _, attempt := range attempts {
			channel, effort := attempt[0], attempt[1]
			suffix, err := releaseVerifyRandomHex(5)
			if err != nil {
				return "", err
			}
			marker := "YB-UPDATE-" + suffix
			evidence, dispatchErr := func() (string, error) {
				status, value, err := request(http.MethodPost, "/v1/threads", map[string]any{
					"prompt":           fmt.Sprintf("这是更新模块的无副作用验证任务。请只回复：%s", marker),
					"channel_id":       channel,
					"model":            releaseVerifyProbeModel,
					"reasoning_effort": effort,
				})
				if err != nil {
					return "", err
				}
				if status != 200 {
					return "", fmt.Errorf("create 派发失败 HTTP %d", status)
				}
				id, ok := releaseVerifyTaskID(value)
				if !ok {
					return "", errors.New("create 未返回任务 ID")
				}
				readPath := fmt.Sprintf("/v1/threads/%d", id)
				waitReply := func(expected string, seconds int) error {
					start := time.Now()
					for time.Since(start) < time.Duration(seconds)*time.Second {
						status, value, err := request(http.MethodGet, readPath, nil)
						if err == nil && status == 200 {
							if releaseVerifyReplyContains(value, expected) {
								return nil
							}
							task, _ := value["task"].(map[string]any)
							state, _ := task["state"].(string)
							if state == "failed" || state == "interrupted" || state == "paused" {
								detail := "任务未完成"
								messages, _ := value["messages"].([]any)
								for i := len(messages) - 1; i >= 0; i-- {
									message, _ := messages[i].(map[string]any)
									if message["role"] == "error" {
										text, _ := message["text"].(string)
										if text == "" {
											text, _ = message["content"].(string)
										}
										if text != "" {
											detail = text
										}
										break
									}
								}
								if runes := []rune(detail); len(runes) > 160 {
									detail = string(runes[:160])
								}
								return fmt.Errorf("任务状态 %s：%s", state, detail)
							}
						}
						time.Sleep(400 * time.Millisecond)
					}
					return fmt.Errorf("派发结果在 %d 秒内未回传", seconds)
				}
				if err := waitReply(marker, 60); err != nil {
					return "", err
				}
				status, _, err = request(http.MethodPost, readPath+"/messages", map[string]any{
					"text":             fmt.Sprintf("仍是验证任务。请只回复：%s-SEND", marker),
					"channel_id":       channel,
					"model":            releaseVerifyProbeModel,
					"reasoning_effort": effort,
				})
				if err != nil {
					return "", err
				}
				if status != 200 {
					return "", fmt.Errorf("send 派发失败 HTTP %d", status)
				}
				if err := waitReply(marker+"-SEND", 60); err != nil {
					return "", err
				}
				return fmt.Sprintf("threads/read/create/send HTTP 200; task_id=%d; channel=%s; model=%s; effort=%s; correlated marker=%s",
					id, channel, releaseVerifyProbeModel, effort, marker), nil
			}()
			if dispatchErr == nil {
				return evidence, nil
			}
			errs = append(errs, fmt.Sprintf("%s: %s", channel, dispatchErr))
		}
		return "", fmt.Errorf("派发失败：%s", strings.Join(errs, "; "))
	}()
	record("read_dispatch", evidence, err)

	evidence, err = func() (string, error) {
		unsignedResp, err := client.Get(endpoint + "/v1/capabilities")
		if err != nil {
			return "", errors.New("无签名请求超时")
		}
		unsigned := unsignedResp.StatusCode
		_ = unsignedResp.Body.Close()
		signed, _, err := request(http.MethodGet, "/v1/capabilities", nil)
		if err != nil {
			return "", err
		}
		if signed != 200 || unsigned != 401 {
			return "", fmt.Errorf("HMAC 验证失败 signed=%d, unsigned=%d", signed, unsigned)
		}
		candidateHash, err := updateProtocolHashFile(config.Candidate)
		if err != nil {
			return "", err
		}
		if candidateHash != m.Artifacts["windows"].SHA256 {
			return "", errors.New("Windows 候选散列不符")
		}
		now := releaseVerifyNowMs()
		if sshChallenge == nil {
			return "", errors.New("本候选没有新鲜 SSH 挑战，禁止把回环探针当成 SSH")
		}
		if sshAttestation == nil {
			return "", errors.New("独立外部 SSH 隧道证明缺失")
		}
		if err := updateProtocolValidateSSH(m, sshChallenge, sshAttestation, config.Trust, now, true); err != nil {
			return "", err
		}
		return updateProtocolSSHEvidence(&sshAttestation.Payload), nil
	}()
	record("signature_tunnel", evidence, err)

	evidence, err = func() (string, error) {
		rollbackHash, err := updateProtocolHashFile(config.Rollback)
		if err != nil {
			return "", err
		}
		if rollbackHash != m.RollbackSHA256 {
			return "", errors.New("上一版回滚构件缺失 / 哈希不符")
		}
		if info, err := os.Stat(config.DataDir); err != nil || !info.IsDir() {
			return "", errors.New("回滚数据路径不存在")
		}
		suffix, err := releaseVerifyRandomHex(6)
		if err != nil {
			return "", err
		}
		probe := filepath.Join(config.DataDir, "rollback-probe-"+suffix)
		if err := os.WriteFile(probe, []byte("rollback-ready"), 0o644); err != nil {
			return "", errors.New("回滚路径不可写")
		}
		if err := os.Remove(probe); err != nil {
			return "", errors.New("回滚路径清理失败")
		}
		return fmt.Sprintf("previous artifact SHA-256 %s; data path exists and writable; transactional restore helper available",
			m.RollbackSHA256), nil
	}()
	record("rollback", evidence, err)

	issued := m.PublishedAtMs
	if now := releaseVerifyNowMs(); now < issued {
		issued = now
	}
	canonical, err := updateProtocolCanonical(m)
	if err != nil {
		return updateProtocolSigned[updateProtocolProof]{}, err
	}
	identity := "Muse/local-hmac-verifier-v1"
	if checks["signature_tunnel"].Outcome == updateProtocolPassed {
		identity = "Muse/external-ssh-verifier-v1"
	}
	return updateProtocolSign(updateProtocolProof{
		SchemaVersion:  1,
		Version:        m.Version,
		Channel:        m.Channel,
		ManifestSHA256: updateProtocolHashBytes(canonical),
		Environment:    m.Environment,
		MuseIdentity:   identity,
		IssuedAtMs:     issued,
		ExpiresAtMs:    issued + updateProtocolProofWindowMs,
		Checks:         checks,
		SSHAttestation: sshAttestation,
		SSHChallenge:   sshChallenge,
	}, key, "yanban-muse-proof-v1")
}

func releaseVerifyTaskID(value map[string]any) (uint64, bool) {
	for _, key := range []string{"task_id", "current_task_id"} {
		if id, ok := value[key].(float64); ok {
			return uint64(id), true
		}
	}
	if snapshot, ok := value["snapshot"].(map[string]any); ok {
		if id, ok := snapshot["current_task_id"].(float64); ok {
			return uint64(id), true
		}
	}
	return 0, false
}
