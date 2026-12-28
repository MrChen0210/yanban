package main

// 夜里第三轮 B 类重写测试：更新协议接线、pairing 整组、
// orchestration worktree。全部真跑（本机回环/真 git/真 SQLite）。

import (
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- 更新协议接线 ---

func TestNight3SignedManifestFixtureVerifies(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "update-stable-v1.2.0.json"))
	if err != nil {
		t.Skipf("fixture 不在仓内布局中：%v", err)
	}
	if !looksLikeSignedRelease(raw) {
		t.Fatal("fixture 应被识别为签名形态")
	}
	// fixture published_at_ms=1797490377959，验签时刻取其后
	m, err := parseOnlineManifestBytes(raw, false, 1797490377959+60_000)
	if err != nil {
		t.Fatalf("真签名清单验签失败：%v", err)
	}
	if m.Version != "1.2.0" || m.Windows.Name != "yanban-1.2.0-setup.exe" || m.Windows.Size != 36741120 {
		t.Fatalf("转换结果不对：%+v", m.Windows)
	}
	if err := validateOnlineManifest(m, false); err != nil {
		t.Fatalf("转换后清单未过在线校验：%v", err)
	}
	// 篡改一字节签名 → 拒绝且不降级
	tampered := append([]byte{}, raw...)
	idx := strings.Index(string(tampered), "966b2b8a")
	if idx < 0 {
		t.Fatal("fixture 签名锚点缺失")
	}
	tampered[idx] = '0'
	if _, err := parseOnlineManifestBytes(tampered, false, 1797490377959+60_000); err == nil {
		t.Fatal("篡改签名清单被接受")
	}
}

func TestNight3SimpleManifestStillParses(t *testing.T) {
	raw := []byte(`{"schema_version":1,"version":"9.9.9","windows":{"name":"yanban-9.9.9-setup.exe","url":"https://github.com/MrChen0210/yanban/releases/download/v9.9.9/yanban-9.9.9-setup.exe","size":123,"sha256":"` +
		strings.Repeat("a", 64) + `"}}`)
	m, err := parseOnlineManifestBytes(raw, false, 0)
	if err != nil || m.Version != "9.9.9" {
		t.Fatalf("简单清单解析失败：%v %+v", err, m)
	}
	if _, err := parseOnlineManifestBytes([]byte(`{"manifest":{},"proof":{}}`), false, 0); err == nil {
		t.Fatal("空签名形态应被拒绝而非降级")
	}
}

func TestNight3UpdatePatchCLI(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.exe")
	target := filepath.Join(dir, "target.exe")
	out := filepath.Join(dir, "out.patch")
	baseBytes := []byte(strings.Repeat("yanban-base-", 500))
	targetBytes := append(append([]byte{}, baseBytes...), []byte("new-feature")...)
	if err := os.WriteFile(base, baseBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, targetBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runUpdatePatchCLI([]string{base, target, out}); code != 0 {
		t.Fatalf("patch CLI 退出码 %d", code)
	}
	patch, err := os.ReadFile(out)
	if err != nil || len(patch) == 0 {
		t.Fatalf("补丁未写出：%v", err)
	}
	restored, err := restoreUpdatePatch(baseBytes, patch, uint64(len(targetBytes)))
	if err != nil || string(restored) != string(targetBytes) {
		t.Fatalf("补丁还原不一致：%v", err)
	}
	if code := runUpdatePatchCLI([]string{base}); code != 2 {
		t.Fatalf("参数不足退出码应为 2，得 %d", code)
	}
	out2 := filepath.Join(dir, "out2.patch")
	if code := runUpdatePatchCLI([]string{base, target, out2, "10"}); code != 3 {
		t.Fatalf("超上限退出码应为 3，得 %d", code)
	}
	if _, err := os.Stat(out2); !os.IsNotExist(err) {
		t.Fatal("超上限时不应写补丁文件")
	}
}

// --- Noise / ChaChaPoly ---

func TestNight3ChaChaPolyRFC8439Vector(t *testing.T) {
	keyBytes, _ := hex.DecodeString("808182838485868788898a8b8c8d8e8f909192939495969798999a9b9c9d9e9f")
	nonceBytes, _ := hex.DecodeString("070000004041424344454647")
	aad, _ := hex.DecodeString("50515253c0c1c2c3c4c5c6c7")
	plaintext := []byte("Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it.")
	var key [32]byte
	var nonce [12]byte
	copy(key[:], keyBytes)
	copy(nonce[:], nonceBytes)
	sealed := chachaPolySeal(key, nonce, plaintext, aad)
	wantPrefix := "d31a8d34648e60db7b86afbc53ef7ec2a4aded51296e08fea9e2b5a736ee62d63dbea45e8ca9671282fafb69da92728b1a71de0a9e060b2905d6a5b67ecd3b3692ddbd7f2d778b8c9803aee328091b58fab324e4fad675945585808b4831d7bc3ff4def08e4b7a9de576d26586cec64b6116"
	wantTag := "1ae10b594f09e26a7e902ecbd0600691"
	got := hex.EncodeToString(sealed)
	if !strings.HasPrefix(got, wantPrefix) || !strings.HasSuffix(got, wantTag) {
		t.Fatalf("RFC8439 向量不一致：%s", got)
	}
	opened, err := chachaPolyOpen(key, nonce, sealed, aad)
	if err != nil || string(opened) != string(plaintext) {
		t.Fatalf("解密不一致：%v", err)
	}
	sealed[0] ^= 1
	if _, err := chachaPolyOpen(key, nonce, sealed, aad); err == nil {
		t.Fatal("篡改密文被接受")
	}
}

func TestNight3NoiseChannelRoundTripAndWrongSecret(t *testing.T) {
	var secret [32]byte
	copy(secret[:], []byte("0123456789abcdef0123456789abcdef"))
	clientConn, serverConn := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		channel, err := openPairingChannel(serverConn, secret, false)
		if err != nil {
			errCh <- err
			return
		}
		value, err := channel.Receive()
		if err != nil {
			errCh <- err
			return
		}
		msg, _ := value.(map[string]any)
		errCh <- channel.Send(map[string]any{"echo": msg["hello"]})
	}()
	channel, err := openPairingChannel(clientConn, secret, true)
	if err != nil {
		t.Fatalf("握手失败：%v", err)
	}
	big := strings.Repeat("x", pairingWireBlock*2+123)
	if err := channel.Send(map[string]any{"hello": big}); err != nil {
		t.Fatalf("发送失败：%v", err)
	}
	value, err := channel.Receive()
	if err != nil {
		t.Fatalf("接收失败：%v", err)
	}
	if value.(map[string]any)["echo"] != big {
		t.Fatal("大消息分块回环不一致")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("服务端错误：%v", err)
	}
	// 错误 secret：握手应失败
	var wrong [32]byte
	copy(wrong[:], []byte("fedcba9876543210fedcba9876543210"))
	c2, s2 := net.Pipe()
	go func() {
		_, _ = openPairingChannel(s2, secret, false)
	}()
	_ = c2.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := openPairingChannel(c2, wrong, true); err == nil {
		t.Fatal("错误 secret 握手被接受")
	}
	// tag/PSK 派生确定性
	if pairingTag(secret) != pairingTag(secret) || pairingNoisePSK(secret) == secret {
		t.Fatal("派生不确定或 PSK 等于 secret")
	}
}

func TestNight3NoiseDeterministicEphemeral(t *testing.T) {
	// 固定临时私钥时两条握手消息长度与结构确定（48 字节/条）。
	var secret [32]byte
	curve := ecdh.X25519()
	priv, err := curve.NewPrivateKey(make([]byte, 32))
	if err != nil {
		// 全零私钥在部分实现被拒，换确定性非零
		raw := make([]byte, 32)
		raw[0] = 1
		priv, err = curve.NewPrivateKey(raw)
		if err != nil {
			t.Skipf("无法构造确定性私钥：%v", err)
		}
	}
	c, s := net.Pipe()
	go func() {
		_, _, _ = noiseHandshake(s, secret, false, priv)
	}()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	send, recv, err := noiseHandshake(c, secret, true, priv)
	if err != nil {
		t.Fatalf("确定性握手失败：%v", err)
	}
	if send == recv {
		t.Fatal("双向传输密钥不应相同")
	}
}

// --- 中继 / WSS ---

func TestNight3RelayRendezvousAndDevicePair(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = servePairingRelay(listener) }()
	relayAddr := listener.Addr().String()

	dir := t.TempDir()
	store, err := openPairingDeviceStore(filepath.Join(dir, "devices.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := func(ctx context.Context, method string, args map[string]any, caller *string) (any, error) {
		return map[string]any{"echo": args, "method": method}, nil
	}
	host := newPairingDeviceHost(store, 0, handler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go host.Start(ctx)
	// 等本机监听起来（port 0 时 local_ready 仍置位，invite 走中继）
	deadline := time.Now().Add(3 * time.Second)
	for host.Status()["local_ready"] != true && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	invite, err := host.Invite(&relayAddr)
	if err != nil {
		t.Fatalf("invite 失败：%v", err)
	}
	code := invite["code"].(string)
	var paired map[string]any
	for i := 0; i < 50; i++ {
		paired, err = pairingDevicePairRelay(relayAddr, code, "Pixel 9", "phone", "Android 15")
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("中继配对失败：%v", err)
	}
	keyHex := paired["key"].(string)
	deviceID := paired["device"].(map[string]any)["id"].(string)
	// 经中继调用（host 需重新监听该设备 tag；Start 循环靠 change 触发）
	var reply any
	for i := 0; i < 50; i++ {
		reply, err = pairingDeviceCallRelay(relayAddr, keyHex, "device_status", map[string]any{"x": 1})
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("中继调用失败：%v", err)
	}
	if reply.(map[string]any)["method"] != "device_status" {
		t.Fatalf("调用结果不对：%v", reply)
	}
	if ok, err := host.Revoke(deviceID); err != nil || !ok {
		t.Fatalf("撤销失败：%v %v", ok, err)
	}
	if list, _ := host.List(); len(list) != 0 {
		t.Fatal("撤销后列表应为空")
	}
}

func TestNight3DevicePairLocalAndRevoke(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	probe.Close()
	dir := t.TempDir()
	store, err := openPairingDeviceStore(filepath.Join(dir, "devices.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := func(ctx context.Context, method string, args map[string]any, caller *string) (any, error) {
		return map[string]any{"echo": args}, nil
	}
	host := newPairingDeviceHost(store, port, handler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go host.Start(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for host.Status()["local_ready"] != true && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	invite, err := host.Invite(nil)
	if err != nil {
		t.Fatal(err)
	}
	paired, err := pairingDevicePairLocal(port, invite["code"].(string), "Pixel 9", "phone", "Android 15")
	if err != nil {
		t.Fatalf("本机配对失败：%v", err)
	}
	keyHex := paired["key"].(string)
	id := paired["device"].(map[string]any)["id"].(string)
	reply, err := pairingDeviceCallLocal(port, keyHex, "device_status", map[string]any{})
	if err != nil {
		t.Fatalf("本机调用失败：%v", err)
	}
	if _, ok := reply.(map[string]any)["echo"]; !ok {
		t.Fatalf("回包不对：%v", reply)
	}
	if ok, _ := host.Revoke(id); !ok {
		t.Fatal("撤销失败")
	}
	if _, err := pairingDeviceCallLocal(port, keyHex, "device_status", map[string]any{}); err == nil ||
		!(strings.Contains(err.Error(), "撤销") || strings.Contains(err.Error(), "无效")) {
		t.Fatalf("撤销后调用应被拒，得 %v", err)
	}
}

func TestNight3WSSURLAndFrameStream(t *testing.T) {
	url, err := parsePairingWSSURL("wss://example.com:8443/pair?x=1")
	if err != nil || url.Canonical() != "wss://example.com:8443/pair?x=1" {
		t.Fatalf("WSS URL 解析不对：%v %+v", err, url)
	}
	if _, err := parsePairingWSSURL("ws://example.com/"); err == nil {
		t.Fatal("ws:// 应被拒绝")
	}
	if _, err := parsePairingWSSURL("wss://bad_host/"); err == nil {
		t.Fatal("非法主机名应被拒绝")
	}
	clientConn, serverConn := net.Pipe()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		stream, err := pairingWSSServerHandshake(serverConn)
		if err != nil {
			t.Errorf("服务端握手失败：%v", err)
			return
		}
		buf := make([]byte, 5)
		if _, err := readFull(stream, buf); err != nil || string(buf) != "hello" {
			t.Errorf("服务端读帧不对：%v %q", err, buf)
			return
		}
		_, _ = stream.Write([]byte("world"))
	}()
	stream, err := pairingWSSClientHandshake(clientConn, pairingWSSURL{Host: "example.com", Port: 443, Path: "/"})
	if err != nil {
		t.Fatalf("客户端握手失败：%v", err)
	}
	if _, err := stream.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := readFull(stream, buf); err != nil || string(buf) != "world" {
		t.Fatalf("客户端读帧不对：%v %q", err, buf)
	}
	wg.Wait()
}

func readFull(r interface{ Read([]byte) (int, error) }, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// --- 云信箱 + Host ---

type fakeCloud struct {
	mu     sync.Mutex
	boxes  map[string][]pairingCloudFrame
	routes map[string]map[string]any
	seq    int
}

func (f *fakeCloud) handler(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	action, _ := body["action"].(string)
	box, _ := body["box"].(string)
	respond := func(data any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data})
	}
	switch action {
	case "mcp_route_register", "mcp_route_bind", "mcp_route_revoke":
		if f.routes == nil {
			f.routes = map[string]map[string]any{}
		}
		f.routes[action+":"+box] = body
		respond(map[string]any{"registered": true, "bound": true, "revoked": true})
	case "relay_poll":
		frames := f.boxes[box]
		if frames == nil {
			frames = []pairingCloudFrame{}
		}
		respond(map[string]any{"frames": frames})
	case "relay_put":
		f.seq++
		frame := pairingCloudFrame{
			ID: fmt.Sprintf("f%d", f.seq), Data: body["data"].(string),
			SID: body["sid"].(string), Seq: uint64(body["seq"].(float64)),
		}
		// from=h 的帧进同一信箱供测试读取；from=c 模拟助理帧
		f.boxes[box] = append(f.boxes[box], frame)
		respond(map[string]any{"stored": true})
	case "relay_ack":
		ids := map[string]bool{}
		for _, id := range body["ids"].([]any) {
			ids[id.(string)] = true
		}
		kept := f.boxes[box][:0]
		for _, frame := range f.boxes[box] {
			if !ids[frame.ID] {
				kept = append(kept, frame)
			}
		}
		f.boxes[box] = kept
		respond(map[string]any{"acked": true})
	case "relay_claim", "relay_ping":
		respond(map[string]any{"peer_online": true})
	default:
		respond(map[string]any{})
	}
}

func TestNight3PairingHostInviteApproveRemotePair(t *testing.T) {
	fake := &fakeCloud{boxes: map[string][]pairingCloudFrame{}}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	cloud := newPairingCloudClient()
	cloud.endpointOverride = srv.URL
	dir := t.TempDir()
	vault := pairingFileVault{Path: filepath.Join(dir, "bindings.dpapi")}
	handler := func(ctx context.Context, method string, args map[string]any, caller *string) (any, error) {
		return map[string]any{"method": method, "caller": *caller}, nil
	}
	host, err := newPairingHost(vault, pairingLocalPort, cloud, handler)
	if err != nil {
		t.Fatal(err)
	}
	invite, err := host.Invite(nil, strPtr("Dot"))
	if err != nil {
		t.Fatal(err)
	}
	if len(invite["code"].(string)) != 8 {
		t.Fatal("配对码应为 8 位数字")
	}
	if !strings.Contains(invite["remote_url"].(string), "/yanbanMcp/mcp/") {
		t.Fatalf("远程 URL 不对：%v", invite["remote_url"])
	}
	if !strings.Contains(invite["instruction"].(string), "助理名称：Dot") {
		t.Fatal("接入指令缺少助理名称")
	}
	// 取 box_hex 模拟远程 pair 帧
	host.mu.Lock()
	boxHex := host.state.invite.link.Remote.BoxHex
	host.mu.Unlock()
	ctx := context.Background()
	reply, err := host.handleRemoteRequest(ctx, pairingCloudDefaultRelay, boxHex, map[string]any{
		"name": "pair", "arguments": map[string]any{"assistant": "Dot", "confirm": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.(map[string]any)["pending"] != true {
		t.Fatalf("首次 pair 应回 pending：%v", reply)
	}
	if _, err := host.Approve(true); err != nil {
		t.Fatal(err)
	}
	// 后台确认绑定后重试 pair 幂等返回
	var bound map[string]any
	for i := 0; i < 50; i++ {
		reply, err = host.handleRemoteRequest(ctx, pairingCloudDefaultRelay, boxHex, map[string]any{
			"name": "pair", "arguments": map[string]any{"assistant": "Dot", "confirm": true},
		})
		if err == nil {
			if m, ok := reply.(map[string]any); ok && m["assistant"] == "Dot" && m["key"] != nil {
				bound = m
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if bound == nil {
		t.Fatal("审批后 pair 未完成绑定")
	}
	if host.BindingName() == nil || *host.BindingName() != "Dot" {
		t.Fatal("生效助理应为 Dot")
	}
	// 绑定落盘可被新 Host 读回（JSON 形状兼容）
	host2, err := newPairingHost(vault, pairingLocalPort, cloud, handler)
	if err != nil {
		t.Fatal(err)
	}
	if names := host2.BindingNames(); len(names) != 1 || names[0] != "Dot" {
		t.Fatalf("落盘绑定读回不对：%v", names)
	}
	// 已绑定助理调用工具
	result, err := host.handleRemoteRequest(ctx, pairingCloudDefaultRelay, boxHex, map[string]any{
		"name": "status", "arguments": map[string]any{},
	})
	if err != nil || result.(map[string]any)["caller"] != "Dot" {
		t.Fatalf("工具调用不对：%v %v", result, err)
	}
	// 撤销
	if ok, err := host.RevokeAssistant("Dot"); err != nil || !ok {
		t.Fatalf("撤销失败：%v %v", ok, err)
	}
	if _, err := host.handleRemoteRequest(ctx, pairingCloudDefaultRelay, boxHex, map[string]any{
		"name": "status", "arguments": map[string]any{},
	}); err == nil {
		t.Fatal("撤销后调用应被拒绝")
	}
	// MCP 工具定义 12 个
	if tools := pairingMCPTools(); len(tools) != 12 || tools[0]["name"] != "pair" {
		t.Fatalf("MCP 工具定义不对：%d", len(tools))
	}
}

func strPtr(s string) *string { return &s }

func TestNight3PairingAddressAndCodeKey(t *testing.T) {
	if addr, err := pairingAddress("relay.example.com:3473"); err != nil || addr != "relay.example.com:3473" {
		t.Fatalf("主机:端口 解析不对：%v %s", err, addr)
	}
	if _, err := pairingAddress("https://bad_host/yanbanAuth"); err == nil {
		t.Fatal("非法 https 主机应被拒绝")
	}
	k1, err := pairingCodeKey("12345678")
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := pairingCodeKey("12345678")
	if k1 != k2 {
		t.Fatal("code_key 不确定")
	}
	if _, err := pairingCodeKey("1234"); err == nil {
		t.Fatal("短码应被拒绝")
	}
	// control 校验
	if _, _, err := parsePairingDispatch(json.RawMessage(`{"request_id":"r1","prompt":"hi","bogus":1}`), true); err == nil {
		t.Fatal("未知字段应被拒绝")
	}
	d, digest, err := parsePairingDispatch(json.RawMessage(`{"request_id":"r1","prompt":"hi"}`), true)
	if err != nil || d.RequestID != "r1" || len(digest) != 64 {
		t.Fatalf("dispatch 解析不对：%v %+v", err, d)
	}
	if pairingEffort("xingchi") != "persistent" || pairingEffort("other") != "max" {
		t.Fatal("effort 映射不对")
	}
}

// --- orchestration worktree ---

func gitInit(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@localhost",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@localhost")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v 失败：%v %s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "base")
}

func TestNight3OrchWorktreePrepareCollectMerge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("无 git")
	}
	project := t.TempDir()
	gitInit(t, project)
	ctx := context.Background()
	gitRoot, isGit, base, err := orchProbeProject(ctx, project)
	if err != nil || !isGit || gitRoot == nil || base == nil {
		t.Fatalf("项目探测不对：%v %v", err, isGit)
	}
	runDir := t.TempDir()
	run := &orchRun{
		ID: 3, Goal: "g", ProjectDir: project, GitRoot: gitRoot, IsGit: true,
		BaseCommit: base, State: "running", RunDir: runDir,
	}
	task := orchNewTask(orchPlannedTask{ID: "t1", Title: "改文件", Instruction: "do"},
		orchResolveAssignee("model", []orchDispatchTarget{{ID: "m", Kind: "model", Name: "模型", Available: true}}))
	run.Tasks = []orchTask{task}
	var logs []string
	workdir, err := orchPrepareWorkspace(ctx, run, &run.Tasks[0], func(s string) { logs = append(logs, s) })
	if err != nil {
		t.Fatalf("worktree 创建失败：%v", err)
	}
	if run.Tasks[0].Branch == nil || !strings.HasPrefix(*run.Tasks[0].Branch, "yanban/run3-t1-") {
		t.Fatalf("分支名不对：%v", run.Tasks[0].Branch)
	}
	if err := os.WriteFile(filepath.Join(workdir, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, diff := orchCollectChanges(ctx, run, &run.Tasks[0], workdir, uint64(time.Now().UnixMilli()))
	if len(files) != 1 || files[0] != "b.txt" || !strings.Contains(diff, "b.txt") {
		t.Fatalf("改动收集不对：%v %q", files, diff)
	}
	run.Tasks[0].Status = orchTaskDone
	run.Tasks[0].ChangedFiles = files
	outcome := orchMergeWorktrees(ctx, run, nil)
	if !outcome.Merged {
		t.Fatalf("合并失败：%+v", outcome)
	}
	// Windows git 默认 core.autocrlf=true，合并检出会把 LF 转 CRLF；
	// 内容断言归一化换行（生产代码尊重用户仓库的 autocrlf 配置，不是缺陷）。
	if data, err := os.ReadFile(filepath.Join(project, "b.txt")); err != nil || strings.ReplaceAll(string(data), "\r\n", "\n") != "new\n" {
		t.Fatalf("合并后主工作区缺文件或内容不对：%v %q", err, data)
	}
	// checkpoint 落盘/恢复：中断任务回 Pending
	run.Tasks[0].Status = orchTaskRunning
	dataDir := t.TempDir()
	if err := orchPersistCheckpoint(dataDir, run); err != nil {
		t.Fatal(err)
	}
	restored, next := orchRestoreRuns(dataDir)
	if next != 3 || restored[3] == nil || restored[3].Tasks[0].Status != orchTaskPending {
		t.Fatalf("checkpoint 恢复不对：next=%d %+v", next, restored[3])
	}
	// 脏工作区拒绝
	if err := os.WriteFile(filepath.Join(project, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := orchProbeProject(ctx, project); err == nil {
		t.Fatal("脏工作区应被拒绝")
	}
}

func TestNight3OrchPlanValidationAndSetupDetect(t *testing.T) {
	if err := orchValidatePlan([]orchPlannedTask{
		{ID: "a", Title: "A", Instruction: "do", Dependencies: []string{"b"}},
		{ID: "b", Title: "B", Instruction: "do", Dependencies: []string{"a"}},
	}); err == nil || !strings.Contains(err.Error(), "环") {
		t.Fatalf("依赖环应被拒绝：%v", err)
	}
	if err := orchValidatePlan(nil); err == nil {
		t.Fatal("空计划应被拒绝")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".yanban"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, ".yanban", "setup.ps1"), []byte("echo"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "setup.sh"), []byte("echo"), 0o644)
	found := orchDetectSetupScripts(dir)
	if len(found) != 2 || found[0] != ".yanban/setup.ps1" || found[1] != "setup.sh" {
		t.Fatalf("setup 检测不对：%v", found)
	}
	args := orchNoHooksArgs([]string{"commit", "-m", "x"})
	if args[0] != "-c" || !strings.HasPrefix(args[1], "core.hooksPath=") || args[2] != "commit" {
		t.Fatalf("hooks 禁用参数不对：%v", args)
	}
	// 非 git 复制降级
	project := t.TempDir()
	_ = os.WriteFile(filepath.Join(project, "f.txt"), []byte("hi"), 0o644)
	run := &orchRun{ID: 1, ProjectDir: project, IsGit: false, RunDir: t.TempDir()}
	task := orchNewTask(orchPlannedTask{ID: "t", Title: "T", Instruction: "do"}, orchAssignee{})
	run.Tasks = []orchTask{task}
	workdir, err := orchPrepareWorkspace(context.Background(), run, &run.Tasks[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(workdir, "f.txt")); err != nil || string(data) != "hi" {
		t.Fatalf("非 git 复制不对：%v", err)
	}
}
