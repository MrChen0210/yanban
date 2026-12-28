package main

// Go 重写 crates/yanban-core/src/update/protocol.rs（B 类：更新签名协议）。
// 字节兼容目标：与 Rust 版相同的规范 JSON（对象键字典序、serde_json 字符串
// 转义）、相同的签名消息（domain + 0x00 + canonical(payload)）、相同的
// Ed25519 签名与 hex 编码，因此 Rust 版签出的清单/证明可由本文件验证，
// 本文件签出的也可由 Rust 版验证。校验规则与错误文案逐条对齐 Rust 版。
// 已接线：wails_update_wire.go 在在线更新检查时对签名形态清单验签转换；
// 安卓端已删除：新清单只含 Windows；旧签名清单含 android 时仍可验签读取。

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
)

const updateProtocolProofWindowMs uint64 = 15 * 60 * 1000
const updateProtocolMaxArtifact uint64 = 1024 * 1024 * 1024

const updateProtocolRepository = "MrChen0210/yanban"
const updateProtocolProductionEndpoint = "https://github.com/MrChen0210/yanban/releases/latest/download/update-stable.json"
const updateProtocolProductionEnvironment = "production"

var updateProtocolChecks = [4]string{
	"connectivity",
	"read_dispatch",
	"signature_tunnel",
	"rollback",
}

func updateProtocolHex(bytes []byte) string { return hex.EncodeToString(bytes) }

// updateProtocolUnhex 对齐 Rust unhex：长度必须恰为 n*2，大小写 hex 均可。
func updateProtocolUnhex(s string, n int) ([]byte, error) {
	if len(s) != n*2 {
		return nil, errors.New("编码长度无效")
	}
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != n {
		return nil, errors.New("编码无效")
	}
	return b, nil
}

func updateProtocolHashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func updateProtocolHashFile(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", errors.New("无法读取构件")
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", errors.New("无法读取构件")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// updateProtocolCanonical 生成与 Rust canonical() 相同的字节：先序列化为
// JSON 值，再递归按对象键字典序输出。字符串转义对齐 serde_json：仅转义
// 引号、反斜杠与控制字符（\b \f \n \r \t，其余 \u00XX），不转义
// < > & 与非 ASCII（Go encoding/json 默认转义 <>&，故不用它输出）。
func updateProtocolCanonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, errors.New("无法序列化")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, errors.New("无法序列化")
	}
	var buf bytes.Buffer
	if err := updateProtocolWriteCanonical(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func updateProtocolWriteCanonical(buf *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if v {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		// 协议字段只有整数；原样保留数字文本与 serde_json 一致。
		buf.WriteString(v.String())
	case string:
		updateProtocolWriteJSONString(buf, v)
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := updateProtocolWriteCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			updateProtocolWriteJSONString(buf, k)
			buf.WriteByte(':')
			if err := updateProtocolWriteCanonical(buf, v[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return errors.New("无法序列化")
	}
	return nil
}

func updateProtocolWriteJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

type updateProtocolSigned[T any] struct {
	Payload   T      `json:"payload"`
	Signature string `json:"signature"`
}

func updateProtocolSign[T any](payload T, key ed25519.PrivateKey, domain string) (updateProtocolSigned[T], error) {
	canonical, err := updateProtocolCanonical(payload)
	if err != nil {
		return updateProtocolSigned[T]{}, err
	}
	msg := make([]byte, 0, len(domain)+1+len(canonical))
	msg = append(msg, domain...)
	msg = append(msg, 0)
	msg = append(msg, canonical...)
	return updateProtocolSigned[T]{
		Payload:   payload,
		Signature: hex.EncodeToString(ed25519.Sign(key, msg)),
	}, nil
}

func updateProtocolVerifySignature[T any](v updateProtocolSigned[T], keyHex, domain string) error {
	keyBytes, err := updateProtocolUnhex(keyHex, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	sigBytes, err := updateProtocolUnhex(v.Signature, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	canonical, err := updateProtocolCanonical(v.Payload)
	if err != nil {
		return err
	}
	msg := make([]byte, 0, len(domain)+1+len(canonical))
	msg = append(msg, domain...)
	msg = append(msg, 0)
	msg = append(msg, canonical...)
	if !ed25519.Verify(ed25519.PublicKey(keyBytes), msg, sigBytes) {
		return errors.New("签名验证失败")
	}
	return nil
}

// --- 语义化版本（对齐 Rust semver crate 的严格解析与比较） ---

type updateProtocolVersion struct {
	major, minor, patch uint64
	pre                 []string
	build               []string
}

func updateProtocolParseVersion(s string) (updateProtocolVersion, error) {
	var v updateProtocolVersion
	rest := s
	if i := strings.IndexByte(rest, '+'); i >= 0 {
		build := rest[i+1:]
		rest = rest[:i]
		if build == "" {
			return v, errors.New("语义化版本无效")
		}
		for _, id := range strings.Split(build, ".") {
			if id == "" || !updateProtocolIdentChars(id) {
				return v, errors.New("语义化版本无效")
			}
			v.build = append(v.build, id)
		}
	}
	if i := strings.IndexByte(rest, '-'); i >= 0 {
		pre := rest[i+1:]
		rest = rest[:i]
		if pre == "" {
			return v, errors.New("语义化版本无效")
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" || !updateProtocolIdentChars(id) {
				return v, errors.New("语义化版本无效")
			}
			if updateProtocolIsNumeric(id) && len(id) > 1 && id[0] == '0' {
				return v, errors.New("语义化版本无效")
			}
			v.pre = append(v.pre, id)
		}
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 3 {
		return v, errors.New("语义化版本无效")
	}
	nums := make([]uint64, 3)
	for i, p := range parts {
		if p == "" || !updateProtocolIsNumeric(p) || (len(p) > 1 && p[0] == '0') {
			return v, errors.New("语义化版本无效")
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return v, errors.New("语义化版本无效")
		}
		nums[i] = n
	}
	v.major, v.minor, v.patch = nums[0], nums[1], nums[2]
	return v, nil
}

func updateProtocolIdentChars(id string) bool {
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
			return false
		}
	}
	return len(id) > 0
}

func updateProtocolIsNumeric(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// cmpPrecedence 对齐 semver::Version::cmp_precedence（忽略 build）。
func (v updateProtocolVersion) cmpPrecedence(o updateProtocolVersion) int {
	if v.major != o.major {
		return cmpUint64(v.major, o.major)
	}
	if v.minor != o.minor {
		return cmpUint64(v.minor, o.minor)
	}
	if v.patch != o.patch {
		return cmpUint64(v.patch, o.patch)
	}
	return updateProtocolCmpIdents(v.pre, o.pre, true)
}

// cmp 对齐 semver::Version 的 Ord（precedence 相同再比 build）。
func (v updateProtocolVersion) cmp(o updateProtocolVersion) int {
	if c := v.cmpPrecedence(o); c != 0 {
		return c
	}
	return updateProtocolCmpIdents(v.build, o.build, false)
}

func cmpUint64(a, b uint64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// prerelease=true 时空列表（正式版）大于非空；build 比较时空小于非空。
func updateProtocolCmpIdents(a, b []string, prerelease bool) int {
	if len(a) == 0 || len(b) == 0 {
		switch {
		case len(a) == len(b):
			return 0
		case len(a) == 0:
			if prerelease {
				return 1
			}
			return -1
		default:
			if prerelease {
				return -1
			}
			return 1
		}
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		aNum, bNum := updateProtocolIsNumeric(a[i]), updateProtocolIsNumeric(b[i])
		switch {
		case aNum && bNum:
			an, _ := strconv.ParseUint(a[i], 10, 64)
			bn, _ := strconv.ParseUint(b[i], 10, 64)
			if an != bn {
				return cmpUint64(an, bn)
			}
			// 数值相等但文本不同（build 允许前导零）：semver crate
			// 按标识符文本继续比较。
			return strings.Compare(a[i], b[i])
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			return strings.Compare(a[i], b[i])
		}
	}
	return cmpUint64(uint64(len(a)), uint64(len(b)))
}

func updateProtocolNewer(candidate, current string) (bool, error) {
	c, err := updateProtocolParseVersion(candidate)
	if err != nil {
		return false, err
	}
	cur, err := updateProtocolParseVersion(current)
	if err != nil {
		return false, err
	}
	return c.cmpPrecedence(cur) > 0, nil
}

// --- 协议结构（字段与 JSON 名对齐 Rust serde 定义） ---

type updateProtocolArtifact struct {
	URL       string `json:"url"`
	Size      uint64 `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

type updateProtocolReleaseNotes struct {
	New      []string `json:"new"`
	Improved []string `json:"improved"`
	Fixed    []string `json:"fixed"`
}

type updateProtocolManifest struct {
	SchemaVersion        uint32 `json:"schema_version"`
	Version              string `json:"version"`
	Channel              string `json:"channel"`
	DataSchema           uint32 `json:"data_schema"`
	MinCompatibleVersion string `json:"min_compatible_version"`
	ReleaseNotes         string `json:"release_notes"`
	// 缺失时不进规范字节，旧签名清单保持逐字节可验（同 Rust skip_serializing_if）。
	ReleaseNotesSections *updateProtocolReleaseNotes       `json:"release_notes_sections,omitempty"`
	FullChangelogURL     *string                           `json:"full_changelog_url,omitempty"`
	MuseProtocol         string                            `json:"muse_protocol"`
	PublishedAtMs        uint64                            `json:"published_at_ms"`
	Artifacts            map[string]updateProtocolArtifact `json:"artifacts"`
	RollbackSHA256       string                            `json:"rollback_sha256"`
	Environment          string                            `json:"environment"`
}

type updateProtocolOutcome string

const (
	updateProtocolPassed  updateProtocolOutcome = "passed"
	updateProtocolFailed  updateProtocolOutcome = "failed"
	updateProtocolUnknown updateProtocolOutcome = "unknown"
)

type updateProtocolCheck struct {
	Outcome  updateProtocolOutcome `json:"outcome"`
	Evidence string                `json:"evidence"`
}

type updateProtocolProof struct {
	SchemaVersion  uint32                                              `json:"schema_version"`
	Version        string                                              `json:"version"`
	Channel        string                                              `json:"channel"`
	ManifestSHA256 string                                              `json:"manifest_sha256"`
	Environment    string                                              `json:"environment"`
	MuseIdentity   string                                              `json:"muse_identity"`
	IssuedAtMs     uint64                                              `json:"issued_at_ms"`
	ExpiresAtMs    uint64                                              `json:"expires_at_ms"`
	Checks         map[string]updateProtocolCheck                      `json:"checks"`
	SSHAttestation *updateProtocolSigned[updateProtocolSSHAttestation] `json:"ssh_attestation,omitempty"`
	SSHChallenge   *updateProtocolSSHChallenge                         `json:"ssh_challenge,omitempty"`
}

type updateProtocolSSHChallenge struct {
	SchemaVersion   uint32 `json:"schema_version"`
	Nonce           string `json:"nonce"`
	Version         string `json:"version"`
	Channel         string `json:"channel"`
	ManifestSHA256  string `json:"manifest_sha256"`
	CandidateSHA256 string `json:"candidate_sha256"`
	IssuedAtMs      uint64 `json:"issued_at_ms"`
	ExpiresAtMs     uint64 `json:"expires_at_ms"`
}

type updateProtocolSSHAttestation struct {
	SchemaVersion    uint32 `json:"schema_version"`
	Version          string `json:"version"`
	Channel          string `json:"channel"`
	ManifestSHA256   string `json:"manifest_sha256"`
	CandidateSHA256  string `json:"candidate_sha256"`
	Transport        string `json:"transport"`
	PeerHost         string `json:"peer_host"`
	HostKeySHA256    string `json:"host_key_sha256"`
	TunnelID         string `json:"tunnel_id"`
	Challenge        string `json:"challenge"`
	WindowReadable   bool   `json:"window_readable"`
	DispatchVerified bool   `json:"dispatch_verified"`
	IssuedAtMs       uint64 `json:"issued_at_ms"`
	ExpiresAtMs      uint64 `json:"expires_at_ms"`
}

type updateProtocolRelease struct {
	Manifest updateProtocolSigned[updateProtocolManifest] `json:"manifest"`
	Proof    updateProtocolSigned[updateProtocolProof]    `json:"proof"`
}

type updateProtocolTrust struct {
	ReleasePublicKey        string `json:"release_public_key"`
	MusePublicKey           string `json:"muse_public_key"`
	SSHAttestationPublicKey string `json:"ssh_attestation_public_key,omitempty"`
}

// decodeUpdateProtocolRelease 对齐 Rust deny_unknown_fields 的严格解码。
func decodeUpdateProtocolRelease(raw []byte) (updateProtocolRelease, error) {
	var r updateProtocolRelease
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return r, errors.New("清单尾部有多余数据")
	}
	return r, nil
}

func updateProtocolValidateManifest(m *updateProtocolManifest) error {
	if m.SchemaVersion != 1 || m.Channel != "stable" || m.DataSchema != 2 || m.MuseProtocol != "muse-control/1" {
		return errors.New("清单契约或通道不兼容")
	}
	v, err := updateProtocolParseVersion(m.Version)
	if err != nil {
		return err
	}
	minV, err := updateProtocolParseVersion(m.MinCompatibleVersion)
	if err != nil {
		return err
	}
	if minV.cmp(v) > 0 || len(m.ReleaseNotes) > 16000 {
		return errors.New("清单兼容版本或说明无效")
	}
	if m.Environment != "local-test" && m.Environment != updateProtocolProductionEnvironment {
		return errors.New("不支持的更新环境")
	}
	if len(m.Artifacts) < 1 || len(m.Artifacts) > 2 {
		return errors.New("必须包含 Windows 构件")
	}
	if _, ok := m.Artifacts["windows"]; !ok {
		return errors.New("必须包含 Windows 构件")
	}
	for platform := range m.Artifacts {
		if platform != "windows" && platform != "android" { // android 仅兼容旧签名清单
			return errors.New("不支持的构件平台")
		}
	}
	if _, err := updateProtocolUnhex(m.RollbackSHA256, 32); err != nil {
		return err
	}
	for _, a := range m.Artifacts {
		var err error
		if m.Environment == "local-test" {
			err = updateProtocolValidateURL(a.URL)
		} else {
			err = updateProtocolValidateProductionURL(a.URL)
		}
		if err != nil {
			return err
		}
		if a.Size == 0 || a.Size > updateProtocolMaxArtifact {
			return errors.New("构件大小无效")
		}
		if _, err := updateProtocolUnhex(a.SHA256, 32); err != nil {
			return err
		}
		if _, err := updateProtocolUnhex(a.Signature, 64); err != nil {
			return err
		}
	}
	return nil
}

func updateProtocolValidateURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("更新地址无效")
	}
	host := u.Hostname()
	loopback := host == "127.0.0.1" || host == "::1"
	if u.Scheme != "http" || !loopback || u.User != nil || u.Fragment != "" || strings.Contains(s, "#") {
		return errors.New("本地测试更新地址必须为回环 HTTP")
	}
	return nil
}

// 正式更新构件只允许 GitHub yanban Release 路径下的 HTTPS 地址。
func updateProtocolValidateProductionURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("更新地址无效")
	}
	prefix := "/" + updateProtocolRepository + "/releases/"
	// reqwest::Url 会规范化 . / .. 路径段；Go url.Parse 不会，故显式拒绝
	// 含点段的路径，避免前缀检查被 /releases/../ 绕过。
	clean := path.Clean(u.Path)
	if strings.HasSuffix(u.Path, "/") && clean != "/" {
		clean += "/"
	}
	if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "github.com") || u.User != nil ||
		u.Fragment != "" || strings.Contains(s, "#") ||
		!strings.HasPrefix(u.Path, prefix) || clean != u.Path {
		return errors.New("正式更新地址必须为 GitHub yanban Release HTTPS")
	}
	return nil
}

// 渠道地址接受回环 HTTP（本地测试）或官方 GitHub Release 清单 HTTPS。
func updateProtocolValidateChannelURL(s string) error {
	if updateProtocolValidateURL(s) == nil {
		return nil
	}
	return updateProtocolValidateProductionURL(s)
}

func updateProtocolArtifactMessage(m *updateProtocolManifest, platform string) (string, error) {
	a, ok := m.Artifacts[platform]
	if !ok {
		return "", errors.New("平台缺包")
	}
	return fmt.Sprintf("%s\n%s\n%s\n%d\n%s", m.Version, m.Channel, platform, a.Size, a.SHA256), nil
}

func updateProtocolSignArtifact(m *updateProtocolManifest, platform string, key ed25519.PrivateKey) (string, error) {
	msg, err := updateProtocolArtifactMessage(m, platform)
	if err != nil {
		return "", err
	}
	signed, err := updateProtocolSign(msg, key, "yanban-artifact-v1")
	if err != nil {
		return "", err
	}
	return signed.Signature, nil
}

func updateProtocolVerifyArtifact(m *updateProtocolManifest, platform, filePath string, trust *updateProtocolTrust) error {
	a, ok := m.Artifacts[platform]
	if !ok {
		return errors.New("平台缺包")
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return errors.New("构件不存在")
	}
	hash, err := updateProtocolHashFile(filePath)
	if err != nil {
		return err
	}
	if uint64(info.Size()) != a.Size || hash != a.SHA256 {
		return errors.New("构件大小 / SHA-256 校验失败，已拒绝安装")
	}
	msg, err := updateProtocolArtifactMessage(m, platform)
	if err != nil {
		return err
	}
	return updateProtocolVerifySignature(
		updateProtocolSigned[string]{Payload: msg, Signature: a.Signature},
		trust.ReleasePublicKey, "yanban-artifact-v1")
}

func updateProtocolValidateRelease(r *updateProtocolRelease, trust *updateProtocolTrust, at uint64, publishing bool) error {
	m := &r.Manifest.Payload
	p := &r.Proof.Payload
	if err := updateProtocolValidateManifest(m); err != nil {
		return err
	}
	if err := updateProtocolVerifySignature(r.Manifest, trust.ReleasePublicKey, "yanban-manifest-v1"); err != nil {
		return err
	}
	if err := updateProtocolVerifySignature(r.Proof, trust.MusePublicKey, "yanban-muse-proof-v1"); err != nil {
		return err
	}
	canonical, err := updateProtocolCanonical(m)
	if err != nil {
		return err
	}
	if p.SchemaVersion != 1 || p.Version != m.Version || p.Channel != m.Channel ||
		p.Environment != m.Environment ||
		p.ManifestSHA256 != updateProtocolHashBytes(canonical) ||
		strings.TrimSpace(p.MuseIdentity) == "" {
		return errors.New("Muse 证明版本 / 构件 / 环境绑定不符")
	}
	if p.ExpiresAtMs <= p.IssuedAtMs ||
		p.ExpiresAtMs-p.IssuedAtMs > updateProtocolProofWindowMs ||
		m.PublishedAtMs < p.IssuedAtMs ||
		m.PublishedAtMs > p.ExpiresAtMs ||
		(publishing && (at < p.IssuedAtMs || at >= p.ExpiresAtMs)) {
		return errors.New("Muse 证明过期或时间窗无效")
	}
	// 已安装客户端校验不可变的发布时间；证明过期不作废已发布版本。
	if !publishing && (at < m.PublishedAtMs || at < p.IssuedAtMs) {
		return errors.New("清单来自未来")
	}
	if len(p.Checks) != 4 {
		return errors.New("Muse 四项验证未全部通过，禁止推送")
	}
	for _, c := range updateProtocolChecks {
		check, ok := p.Checks[c]
		if !ok || check.Outcome != updateProtocolPassed || strings.TrimSpace(check.Evidence) == "" {
			return errors.New("Muse 四项验证未全部通过，禁止推送")
		}
	}
	if p.SSHChallenge == nil {
		return errors.New("缺少本候选的 SSH 挑战，禁止推送")
	}
	if p.SSHAttestation == nil {
		return errors.New("缺少独立 SSH 隧道证明，禁止推送")
	}
	if err := updateProtocolValidateSSH(m, p.SSHChallenge, p.SSHAttestation, trust, at, publishing); err != nil {
		return err
	}
	evidence := p.Checks["signature_tunnel"].Evidence
	if evidence != updateProtocolSSHEvidence(&p.SSHAttestation.Payload) ||
		strings.Contains(evidence, "loopback") ||
		strings.Contains(evidence, "local-hmac") ||
		p.MuseIdentity == "Muse/local-hmac-verifier-v1" ||
		p.SSHAttestation.Payload.ExpiresAtMs > p.ExpiresAtMs {
		return errors.New("SSH 签名证据与本次验证不符")
	}
	for platform, artifact := range m.Artifacts {
		msg, err := updateProtocolArtifactMessage(m, platform)
		if err != nil {
			return err
		}
		if err := updateProtocolVerifySignature(
			updateProtocolSigned[string]{Payload: msg, Signature: artifact.Signature},
			trust.ReleasePublicKey, "yanban-artifact-v1"); err != nil {
			return err
		}
	}
	return nil
}

func updateProtocolSSHEvidence(a *updateProtocolSSHAttestation) string {
	return fmt.Sprintf("ssh-v1 verified tunnel=%s host-key-sha256=%s challenge=%s HMAC=200/401",
		a.TunnelID, a.HostKeySHA256, a.Challenge)
}

func updateProtocolValidateSSH(m *updateProtocolManifest, c *updateProtocolSSHChallenge,
	signed *updateProtocolSigned[updateProtocolSSHAttestation], trust *updateProtocolTrust,
	at uint64, publishing bool) error {
	key := trust.SSHAttestationPublicKey
	if key == "" || strings.EqualFold(key, trust.MusePublicKey) || strings.EqualFold(key, trust.ReleasePublicKey) {
		return errors.New("独立 SSH 验证公钥未配置或与本地签名密钥重复")
	}
	if err := updateProtocolVerifySignature(*signed, key, "yanban-ssh-attestation-v1"); err != nil {
		return err
	}
	windows, ok := m.Artifacts["windows"]
	if !ok {
		return errors.New("缺少 Windows 构件")
	}
	canonical, err := updateProtocolCanonical(m)
	if err != nil {
		return err
	}
	nonce, err := updateProtocolUnhex(c.Nonce, 16)
	if err != nil {
		return err
	}
	publishedFloor := uint64(0)
	if m.PublishedAtMs > 1000 {
		publishedFloor = m.PublishedAtMs - 1000
	}
	if c.SchemaVersion != 1 || c.Version != m.Version || c.Channel != m.Channel ||
		c.ManifestSHA256 != updateProtocolHashBytes(canonical) ||
		c.CandidateSHA256 != windows.SHA256 ||
		bytes.Equal(nonce, make([]byte, 16)) ||
		c.ExpiresAtMs <= c.IssuedAtMs ||
		c.ExpiresAtMs-c.IssuedAtMs > 5*60*1000 ||
		c.IssuedAtMs < publishedFloor ||
		c.IssuedAtMs > at ||
		(publishing && c.ExpiresAtMs <= at) {
		return errors.New("SSH 挑战过期或未绑定当前候选")
	}
	a := &signed.Payload
	// 必须是解析出的 SSH 远端 IP，不能是本地转发端口或 DNS 别名。
	peer, err := netip.ParseAddr(a.PeerHost)
	if err != nil {
		return errors.New("SSH 证明缺少远端 IP")
	}
	peer = peer.Unmap()
	hostKey, err := updateProtocolUnhex(a.HostKeySHA256, 32)
	if err != nil {
		return err
	}
	tunnelID, err := updateProtocolUnhex(a.TunnelID, 16)
	if err != nil {
		return err
	}
	if a.SchemaVersion != 1 || a.Version != m.Version || a.Channel != m.Channel ||
		a.ManifestSHA256 != c.ManifestSHA256 ||
		a.CandidateSHA256 != windows.SHA256 ||
		a.Challenge != c.Nonce ||
		a.Transport != "ssh" ||
		peer.IsLoopback() || peer.IsUnspecified() || peer.IsMulticast() ||
		bytes.Equal(hostKey, make([]byte, 32)) ||
		bytes.Equal(tunnelID, make([]byte, 16)) ||
		!a.WindowReadable || !a.DispatchVerified ||
		a.ExpiresAtMs <= a.IssuedAtMs ||
		a.IssuedAtMs < c.IssuedAtMs ||
		a.ExpiresAtMs > c.ExpiresAtMs ||
		a.IssuedAtMs > at ||
		(publishing && a.ExpiresAtMs <= at) {
		return errors.New("SSH 证明缺少有效远端隧道、主机密钥或候选派发绑定")
	}
	return nil
}
