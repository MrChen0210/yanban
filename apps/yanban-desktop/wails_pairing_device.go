package main

// Go 重写 crates/yanban-core/src/pairing/device.rs + device.rs +
// pairing/control.rs（B 类：设备配对、设备注册表、任务/窗口策略校验）。
//
// 设备注册表 SQLite schema 与 Rust 版逐字一致（devices 表、tag 唯一、
// key_sealed 为 DPAPI 密封字节），同一数据库文件可被两版读写。
// 设备配对协议：6 位短码 → SHA256("yanban/device/invite/v1/<CODE>")
// → Noise 通道（本机端口或 TCP 中继），确认后发长期密钥（hex）。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

const pairingDeviceInvalid = "设备凭据已撤销或无效"
const pairingDeviceTTLms = 180_000
const pairingDeviceMaxAttempts = 5

type pairingDeviceRecord struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Platform   string `json:"platform"`
	PairedAtMs uint64 `json:"paired_at_ms"`
	LastSeenMs uint64 `json:"last_seen_ms"`
	Relay      string `json:"relay"`
}

type pairingDeviceStore struct {
	db *sql.DB
	mu sync.Mutex
}

func openPairingDeviceStore(path string) (*pairingDeviceStore, error) {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, errors.New("无法创建设备数据目录")
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, errors.New("无法打开设备数据库")
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE IF NOT EXISTS devices(
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			platform TEXT NOT NULL,
			paired_at_ms INTEGER NOT NULL,
			last_seen_ms INTEGER NOT NULL,
			relay TEXT NOT NULL DEFAULT '',
			tag TEXT NOT NULL UNIQUE,
			key_sealed BLOB NOT NULL,
			revoked_at_ms INTEGER
		);
		CREATE INDEX IF NOT EXISTS devices_tag ON devices(tag);`)
	if err != nil {
		db.Close()
		return nil, errors.New("初始化设备表失败")
	}
	return &pairingDeviceStore{db: db}, nil
}

func (s *pairingDeviceStore) Close() error { return s.db.Close() }

func (s *pairingDeviceStore) Add(name, kind, platform, relay, tag string, key [32]byte) (pairingDeviceRecord, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 48 || strings.ContainsFunc(name, unicode.IsControl) {
		return pairingDeviceRecord{}, errors.New("设备名称须为 1–48 个字符")
	}
	switch kind {
	case "phone", "tablet", "server", "desktop", "other":
	default:
		return pairingDeviceRecord{}, errors.New("设备类型无效")
	}
	if utf8.RuneCountInString(platform) > 80 || strings.ContainsFunc(platform, unicode.IsControl) {
		return pairingDeviceRecord{}, errors.New("设备平台信息无效")
	}
	id, err := pairingRandomHex(12)
	if err != nil {
		return pairingDeviceRecord{}, err
	}
	now := pairingNowMs()
	sealed, err := pairingSealBytes(key[:])
	if err != nil {
		return pairingDeviceRecord{}, err
	}
	record := pairingDeviceRecord{
		ID: id, Name: name, Kind: kind, Platform: platform,
		PairedAtMs: now, LastSeenMs: now, Relay: relay,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(
		`INSERT INTO devices(id,name,kind,platform,paired_at_ms,last_seen_ms,relay,tag,key_sealed)
		 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)`,
		record.ID, record.Name, record.Kind, record.Platform,
		int64(record.PairedAtMs), int64(record.LastSeenMs), record.Relay, tag, sealed)
	if err != nil {
		return pairingDeviceRecord{}, errors.New("写入设备注册表失败")
	}
	return record, nil
}

func (s *pairingDeviceStore) List() ([]pairingDeviceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,name,kind,platform,paired_at_ms,last_seen_ms,relay
		FROM devices WHERE revoked_at_ms IS NULL ORDER BY paired_at_ms DESC`)
	if err != nil {
		return nil, errors.New("读取设备列表失败")
	}
	defer rows.Close()
	out := []pairingDeviceRecord{}
	for rows.Next() {
		var r pairingDeviceRecord
		var paired, last int64
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Platform, &paired, &last, &r.Relay); err != nil {
			return nil, errors.New("读取设备列表失败")
		}
		r.PairedAtMs, r.LastSeenMs = uint64(paired), uint64(last)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *pairingDeviceStore) FindByTag(tag string) (*pairingDeviceRecord, [32]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var r pairingDeviceRecord
	var paired, last int64
	var sealed []byte
	err := s.db.QueryRow(`SELECT id,name,kind,platform,paired_at_ms,last_seen_ms,relay,key_sealed
		FROM devices WHERE tag=?1 AND revoked_at_ms IS NULL`, tag).
		Scan(&r.ID, &r.Name, &r.Kind, &r.Platform, &paired, &last, &r.Relay, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, [32]byte{}, nil
	}
	if err != nil {
		return nil, [32]byte{}, errors.New("读取设备凭据失败")
	}
	r.PairedAtMs, r.LastSeenMs = uint64(paired), uint64(last)
	plain, err := pairingUnsealBytes(sealed)
	if err != nil {
		return nil, [32]byte{}, err
	}
	if len(plain) != 32 {
		return nil, [32]byte{}, errors.New("设备凭据损坏")
	}
	var key [32]byte
	copy(key[:], plain)
	return &r, key, nil
}

func (s *pairingDeviceStore) TagForRecord(id string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var tag string
	err := s.db.QueryRow(`SELECT tag FROM devices WHERE id=?1 AND revoked_at_ms IS NULL`, id).Scan(&tag)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.New("读取设备路由标识失败")
	}
	return tag, true, nil
}

func (s *pairingDeviceStore) Touch(tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE devices SET last_seen_ms=?1 WHERE tag=?2 AND revoked_at_ms IS NULL`,
		int64(pairingNowMs()), tag)
	if err != nil {
		return errors.New("更新设备心跳失败")
	}
	return nil
}

func (s *pairingDeviceStore) Revoke(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE devices SET revoked_at_ms=?1 WHERE id=?2 AND revoked_at_ms IS NULL`,
		int64(pairingNowMs()), id)
	if err != nil {
		return false, errors.New("撤销设备失败")
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *pairingDeviceStore) IsRevoked(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var revoked sql.NullInt64
	err := s.db.QueryRow(`SELECT revoked_at_ms FROM devices WHERE id=?1`, id).Scan(&revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("读取设备状态失败")
	}
	return revoked.Valid, nil
}

// --- 设备 Host ---

func pairingDeviceCodeKey(code string) ([32]byte, error) {
	normalized := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	if len(normalized) != 6 {
		return [32]byte{}, errors.New("设备配对码应为 6 位字母数字")
	}
	for i := 0; i < len(normalized); i++ {
		c := normalized[i]
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') {
			return [32]byte{}, errors.New("设备配对码应为 6 位字母数字")
		}
	}
	return sha256.Sum256([]byte("yanban/device/invite/v1/" + normalized)), nil
}

type pairingDeviceInvite struct {
	key      [32]byte
	relay    *string
	expires  uint64
	attempts uint32
}

type pairingDeviceHost struct {
	store   *pairingDeviceStore
	mu      sync.Mutex
	invite  *pairingDeviceInvite
	ready   [][16]byte
	local   bool
	port    uint16
	handler pairingHandler
	enabled atomic.Bool
	change  chan struct{}
	slots   chan struct{}
}

func newPairingDeviceHost(store *pairingDeviceStore, port uint16, handler pairingHandler) *pairingDeviceHost {
	h := &pairingDeviceHost{
		store: store, port: port, handler: handler,
		change: make(chan struct{}, 1), slots: make(chan struct{}, 32),
	}
	h.enabled.Store(true)
	return h
}

func (h *pairingDeviceHost) notifyChange() {
	select {
	case h.change <- struct{}{}:
	default:
	}
}

func (h *pairingDeviceHost) SetEnabled(enabled bool) {
	h.enabled.Store(enabled)
	if !enabled {
		h.mu.Lock()
		h.invite = nil
		h.mu.Unlock()
	}
	h.notifyChange()
}

func (h *pairingDeviceHost) Enabled() bool { return h.enabled.Load() }

func (h *pairingDeviceHost) revokeExpiredLocked() {
	if h.invite != nil && pairingNowMs() >= h.invite.expires {
		h.invite = nil
	}
}

func (h *pairingDeviceHost) Status() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokeExpiredLocked()
	var pending any
	if h.invite != nil {
		ready := false
		if h.invite.relay != nil {
			tag := pairingTag(h.invite.key)
			for _, r := range h.ready {
				if r == tag {
					ready = true
				}
			}
		}
		pending = map[string]any{
			"expires_ms": h.invite.expires,
			"relay":      h.invite.relay,
			"ready":      ready,
		}
	}
	return map[string]any{
		"enabled":     h.Enabled(),
		"local_port":  h.port,
		"local_ready": h.local,
		"pending":     pending,
	}
}

// Invite 对齐 DeviceHost::invite。qr 为 null（Go 无 QR 编码器）。
func (h *pairingDeviceHost) Invite(relay *string) (map[string]any, error) {
	if !h.Enabled() {
		return nil, errors.New("允许移动设备远程连接已关闭，无法生成配对码")
	}
	var relayAddr *string
	if relay != nil {
		addr, err := pairingAddress(*relay)
		if err != nil {
			return nil, err
		}
		relayAddr = &addr
	}
	h.mu.Lock()
	local := h.local
	h.mu.Unlock()
	if relayAddr == nil && !local {
		return nil, errors.New("本机设备配对端口不可用，请检查端口占用")
	}
	code, err := pairingShortCode(6)
	if err != nil {
		return nil, err
	}
	key, err := pairingDeviceCodeKey(code)
	if err != nil {
		return nil, err
	}
	expires := pairingNowMs() + pairingDeviceTTLms
	h.mu.Lock()
	h.invite = &pairingDeviceInvite{key: key, relay: relayAddr, expires: expires}
	h.mu.Unlock()
	h.notifyChange()
	return map[string]any{
		"code": code, "qr": nil, "qr_content": "YANBAN:" + code, "expires_ms": expires,
	}, nil
}

func (h *pairingDeviceHost) Revoke(id string) (bool, error) {
	changed, err := h.store.Revoke(id)
	h.notifyChange()
	return changed, err
}

func (h *pairingDeviceHost) List() ([]pairingDeviceRecord, error) { return h.store.List() }

func (h *pairingDeviceHost) confirm(tag [16]byte, args map[string]any) (map[string]any, error) {
	if !h.Enabled() {
		return nil, errors.New("允许移动设备远程连接已关闭，新设备配对被拒绝")
	}
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	kind, _ := args["kind"].(string)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "phone"
	}
	platform, _ := args["platform"].(string)
	platform = strings.TrimSpace(platform)
	if name == "" {
		return nil, errors.New("请在设备侧提供设备名称")
	}
	if confirm, _ := args["confirm"].(bool); !confirm {
		return nil, errors.New("请在设备侧确认配对请求")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokeExpiredLocked()
	if h.invite == nil {
		return nil, errors.New(pairingDeviceInvalid)
	}
	if pairingTag(h.invite.key) != tag {
		return nil, errors.New(pairingDeviceInvalid)
	}
	if h.invite.attempts >= pairingDeviceMaxAttempts {
		h.invite = nil
		return nil, errors.New("配对尝试次数过多，请重新生成配对码")
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, errors.New("系统随机数失败")
	}
	tagHex := hex.EncodeToString(pairingTagBytes(key))
	relay := ""
	if h.invite.relay != nil {
		relay = *h.invite.relay
	}
	record, err := h.store.Add(name, kind, platform, relay, tagHex, key)
	if err != nil {
		return nil, err
	}
	h.invite = nil
	h.ready = nil
	h.notifyChange()
	return map[string]any{"paired": true, "device": record, "key": hex.EncodeToString(key[:])}, nil
}

func pairingTagBytes(key [32]byte) []byte {
	tag := pairingTag(key)
	return tag[:]
}

func (h *pairingDeviceHost) handle(ctx context.Context, tag [16]byte, req map[string]any) (any, error) {
	method, _ := req["name"].(string)
	if method == "" {
		return nil, errors.New("缺少设备操作名")
	}
	args, _ := req["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	if method == "pair" {
		return h.confirm(tag, args)
	}
	device, _, err := h.store.FindByTag(hex.EncodeToString(tag[:]))
	if err != nil {
		return nil, err
	}
	if device == nil {
		return nil, errors.New(pairingDeviceInvalid)
	}
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := h.handler(ctx, method, args, nil)
		done <- result{value, err}
	}()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case r := <-done:
			if r.err != nil {
				return nil, r.err
			}
			if revoked, _ := h.store.IsRevoked(device.ID); revoked {
				return nil, errors.New(pairingDeviceInvalid)
			}
			if err := h.store.Touch(hex.EncodeToString(tag[:])); err != nil {
				return nil, err
			}
			return r.value, nil
		case <-ticker.C:
			if revoked, _ := h.store.IsRevoked(device.ID); revoked {
				return nil, errors.New(pairingDeviceInvalid)
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// serve 对齐 DeviceHost::serve：8s 内完成头+Noise+首请求，
// 处理上限 310s，回包上限 10s。
func (h *pairingDeviceHost) serve(ctx context.Context, socket net.Conn, remote *[16]byte) error {
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		socket.Close()
		return errors.New("连接过多")
	}
	defer socket.Close()
	_ = socket.SetDeadline(time.Now().Add(8 * time.Second))
	var tag [16]byte
	if remote != nil {
		tag = *remote
	} else {
		hosting, parsed, err := pairingRelayParse(socket)
		if err != nil || hosting {
			return errors.New(pairingDeviceInvalid)
		}
		tag = parsed
	}
	h.mu.Lock()
	var key *[32]byte
	if h.invite != nil && pairingTag(h.invite.key) == tag {
		k := h.invite.key
		key = &k
	}
	h.mu.Unlock()
	if key == nil {
		record, found, err := h.store.FindByTag(hex.EncodeToString(tag[:]))
		if err != nil {
			return err
		}
		if record == nil {
			return errors.New(pairingDeviceInvalid)
		}
		key = &found
	}
	channel, err := openPairingChannel(socket, *key, false)
	if err != nil {
		return err
	}
	raw, err := channel.ReceiveRaw()
	if err != nil {
		return err
	}
	_ = socket.SetDeadline(time.Time{})
	var req map[string]any
	if json.Unmarshal(raw, &req) != nil {
		return errors.New(pairingDeviceInvalid)
	}
	callCtx, cancel := context.WithTimeout(ctx, 310*time.Second)
	result, callErr := h.handle(callCtx, tag, req)
	cancel()
	if callCtx.Err() == context.DeadlineExceeded && callErr != nil {
		callErr = errors.New("操作超时，请先查询状态")
	}
	var reply map[string]any
	if callErr != nil {
		reply = map[string]any{"error": callErr.Error()}
	} else {
		reply = map[string]any{"result": result}
	}
	_ = socket.SetDeadline(time.Now().Add(10 * time.Second))
	return channel.Send(reply)
}

func (h *pairingDeviceHost) listenRelay(ctx context.Context, tag [16]byte, address string, stop <-chan struct{}) {
	for {
		type joinResult struct {
			conn net.Conn
			err  error
		}
		joined := make(chan joinResult, 1)
		go func() {
			conn, err := pairingRelayJoin(address, tag, true)
			joined <- joinResult{conn, err}
		}()
		var socket net.Conn
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case r := <-joined:
			if r.err != nil {
				select {
				case <-stop:
					return
				case <-time.After(2 * time.Second):
					continue
				}
			}
			socket = r.conn
		case <-time.After(6 * time.Second):
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}
		h.mu.Lock()
		h.ready = append(h.ready, tag)
		h.mu.Unlock()
		matched := make(chan error, 1)
		go func() {
			_ = socket.SetReadDeadline(time.Now().Add(28 * time.Second))
			err := pairingRelayMatchedWait(socket)
			_ = socket.SetReadDeadline(time.Time{})
			matched <- err
		}()
		select {
		case <-stop:
			socket.Close()
			h.removeReady(tag)
			return
		case err := <-matched:
			h.removeReady(tag)
			if err == nil {
				go func() { _ = h.serve(ctx, socket, &tag) }()
			} else {
				socket.Close()
			}
		}
	}
}

func (h *pairingDeviceHost) removeReady(tag [16]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.ready[:0]
	for _, r := range h.ready {
		if r != tag {
			kept = append(kept, r)
		}
	}
	h.ready = kept
}

// Start 对齐 DeviceHost::start：本机端口监听 + 中继监听循环。
func (h *pairingDeviceHost) Start(ctx context.Context) {
	if listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", h.port)); err == nil {
		h.mu.Lock()
		h.local = true
		h.mu.Unlock()
		go func() {
			for {
				socket, err := listener.Accept()
				if err != nil {
					h.mu.Lock()
					h.local = false
					h.mu.Unlock()
					return
				}
				go func() { _ = h.serve(ctx, socket, nil) }()
			}
		}()
		defer listener.Close()
	}
	for {
		h.mu.Lock()
		h.revokeExpiredLocked()
		type relayJob struct {
			tag     [16]byte
			address string
		}
		var jobs []relayJob
		if h.invite != nil && h.invite.relay != nil {
			jobs = append(jobs, relayJob{pairingTag(h.invite.key), *h.invite.relay})
		}
		var expiry *uint64
		if h.invite != nil {
			e := h.invite.expires
			expiry = &e
		}
		h.mu.Unlock()
		if devices, err := h.store.List(); err == nil {
			for _, device := range devices {
				if device.Relay == "" {
					continue
				}
				if tagHex, ok, _ := h.store.TagForRecord(device.ID); ok {
					if raw, err := hex.DecodeString(tagHex); err == nil && len(raw) == 16 {
						var tag [16]byte
						copy(tag[:], raw)
						jobs = append(jobs, relayJob{tag, device.Relay})
					}
				}
			}
		}
		stop := make(chan struct{})
		for _, job := range jobs {
			go h.listenRelay(ctx, job.tag, job.address, stop)
		}
		if expiry != nil {
			wait := time.Duration(int64(*expiry)-int64(pairingNowMs())) * time.Millisecond
			if wait < 0 {
				wait = 0
			}
			select {
			case <-h.change:
			case <-time.After(wait):
				h.notifyChange()
			case <-ctx.Done():
				close(stop)
				return
			}
		} else {
			select {
			case <-h.change:
			case <-ctx.Done():
				close(stop)
				return
			}
		}
		close(stop)
	}
}

// pairingDevicePairLocal 对齐 pair_local（测试客户端）。
func pairingDevicePairLocal(port uint16, code, name, kind, platform string) (map[string]any, error) {
	key, err := pairingDeviceCodeKey(code)
	if err != nil {
		return nil, err
	}
	socket, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, errors.New("无法连接本机设备配对端口")
	}
	defer socket.Close()
	if err := pairingRelayHeader(socket, false, pairingTag(key)); err != nil {
		return nil, err
	}
	channel, err := openPairingChannel(socket, key, true)
	if err != nil {
		return nil, err
	}
	if err := channel.Send(map[string]any{
		"name":      "pair",
		"arguments": map[string]any{"name": name, "kind": kind, "platform": platform, "confirm": true},
	}); err != nil {
		return nil, err
	}
	return pairingDeviceReply(channel)
}

func pairingDeviceReply(channel *pairingChannel) (map[string]any, error) {
	value, err := channel.Receive()
	if err != nil {
		return nil, err
	}
	reply, _ := value.(map[string]any)
	if reply == nil {
		return nil, errors.New(pairingDeviceInvalid)
	}
	if msg, _ := reply["error"].(string); msg != "" {
		return nil, errors.New(msg)
	}
	result, _ := reply["result"].(map[string]any)
	if result == nil {
		// result 可能不是对象；包一层返回
		return map[string]any{"result": reply["result"]}, nil
	}
	return result, nil
}

// pairingDeviceCallLocal 对齐 call_local。
func pairingDeviceCallLocal(port uint16, keyHex, method string, arguments map[string]any) (any, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("设备长期凭据长度无效")
	}
	var key [32]byte
	copy(key[:], raw)
	socket, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, errors.New("无法连接本机设备端口")
	}
	defer socket.Close()
	if err := pairingRelayHeader(socket, false, pairingTag(key)); err != nil {
		return nil, err
	}
	channel, err := openPairingChannel(socket, key, true)
	if err != nil {
		return nil, err
	}
	if err := channel.Send(map[string]any{"name": method, "arguments": arguments}); err != nil {
		return nil, err
	}
	value, err := channel.Receive()
	if err != nil {
		return nil, err
	}
	reply, _ := value.(map[string]any)
	if msg, _ := reply["error"].(string); msg != "" {
		return nil, errors.New(msg)
	}
	return reply["result"], nil
}

// pairingDevicePairRelay / CallRelay 对齐 pair_relay / call_relay。
func pairingDevicePairRelay(relayAddress, code, name, kind, platform string) (map[string]any, error) {
	key, err := pairingDeviceCodeKey(code)
	if err != nil {
		return nil, err
	}
	socket, err := pairingRelayJoin(relayAddress, pairingTag(key), false)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	channel, err := openPairingChannel(socket, key, true)
	if err != nil {
		return nil, err
	}
	if err := channel.Send(map[string]any{
		"name":      "pair",
		"arguments": map[string]any{"name": name, "kind": kind, "platform": platform, "confirm": true},
	}); err != nil {
		return nil, err
	}
	return pairingDeviceReply(channel)
}

func pairingDeviceCallRelay(relayAddress, keyHex, method string, arguments map[string]any) (any, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("设备长期凭据长度无效")
	}
	var key [32]byte
	copy(key[:], raw)
	socket, err := pairingRelayJoin(relayAddress, pairingTag(key), false)
	if err != nil {
		return nil, err
	}
	defer socket.Close()
	channel, err := openPairingChannel(socket, key, true)
	if err != nil {
		return nil, err
	}
	if err := channel.Send(map[string]any{"name": method, "arguments": arguments}); err != nil {
		return nil, err
	}
	value, err := channel.Receive()
	if err != nil {
		return nil, err
	}
	reply, _ := value.(map[string]any)
	if msg, _ := reply["error"].(string); msg != "" {
		return nil, errors.New(msg)
	}
	return reply["result"], nil
}

// --- control.rs：任务/窗口策略校验层 ---
// Rust 版 submit/read/control 直接操作 DesktopSession；Go 侧会话层
// 形状不同，这里移植校验与组装逻辑，执行经回调注入（装配时接
// 现有 chat/delegation）。校验规则与错误文案逐条对齐。

var pairingCommandActions = []string{"send", "pause", "cancel", "switch_model"}

func pairingEffort(channel string) string {
	if channel == "xingchi" {
		return "persistent"
	}
	return "max"
}

type pairingDispatch struct {
	RequestID       string   `json:"request_id"`
	Prompt          string   `json:"prompt"`
	TaskID          *uint64  `json:"task_id"`
	ChannelID       *string  `json:"channel_id"`
	Model           *string  `json:"model"`
	ExpertID        *string  `json:"expert_id"`
	SkillIDs        []string `json:"skill_ids"`
	ConnectorIDs    []string `json:"connector_ids"`
	LibraryItemIDs  []string `json:"library_item_ids"`
	hasSkillIDs     bool
	hasConnectorIDs bool
	hasLibraryIDs   bool
}

// parsePairingDispatch 对齐 Dispatch 反序列化（deny_unknown_fields）
// 与 submit 前置校验。digest 为入参 JSON 规范形 SHA256 hex
// （Rust 版对 serde Value 的 Display 求哈希；Go 侧对原始字节求哈希，
// 调用方须传同一份原始入参以保证去重稳定）。
func parsePairingDispatch(input json.RawMessage, newWindow bool) (pairingDispatch, string, error) {
	digestBytes := sha256.Sum256(input)
	digest := hex.EncodeToString(digestBytes[:])
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return pairingDispatch{}, "", errors.New("请提供 request_id、prompt 和正确的窗口参数")
	}
	allowed := map[string]bool{
		"request_id": true, "prompt": true, "task_id": true, "channel_id": true,
		"model": true, "expert_id": true, "skill_ids": true,
		"connector_ids": true, "library_item_ids": true,
	}
	for k := range fields {
		if !allowed[k] {
			return pairingDispatch{}, "", errors.New("请提供 request_id、prompt 和正确的窗口参数")
		}
	}
	var d pairingDispatch
	dec := json.NewDecoder(strings.NewReader(string(input)))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil {
		return pairingDispatch{}, "", errors.New("请提供 request_id、prompt 和正确的窗口参数")
	}
	_, d.hasSkillIDs = fields["skill_ids"]
	_, d.hasConnectorIDs = fields["connector_ids"]
	_, d.hasLibraryIDs = fields["library_item_ids"]
	if newWindow != (d.TaskID == nil) ||
		strings.TrimSpace(d.RequestID) == "" ||
		len(d.RequestID) > 128 ||
		len(d.Prompt) > 256*1024 {
		return pairingDispatch{}, "", errors.New("指令或窗口参数无效")
	}
	return d, digest, nil
}

// pairingDeviceStatusEvent 对齐 device_status 组装（只读真实快照）。
func pairingDeviceStatusEvent(version string, tasks []map[string]any, currentTaskID *uint64, activeState string) map[string]any {
	running := 0
	for _, t := range tasks {
		switch t["state"] {
		case "queued", "running", "paused":
			running++
		}
	}
	if tasks == nil {
		tasks = []map[string]any{}
	}
	return map[string]any{
		"type":           "device_status",
		"version":        version,
		"readable":       true,
		"task_count":     len(tasks),
		"running_tasks":  running,
		"active_task_id": currentTaskID,
		"active_state":   activeState,
		"tasks":          tasks,
		"at_ms":          pairingNowMs(),
	}
}

// pairingControlCommand 对齐 control() 的校验与分发：send 拒绝走此
// 通道，其余动作经 exec 回调执行并组装 command_ack。
func pairingControlCommand(input map[string]any, exec func(action string, taskID uint64, input map[string]any) (state string, running bool, err error)) (map[string]any, error) {
	if t, ok := input["type"].(string); ok && t != "command" {
		return nil, errors.New("指令消息 type 应为 command")
	}
	action, _ := input["action"].(string)
	if action == "" {
		return nil, errors.New("指令缺少 action")
	}
	known := false
	for _, a := range pairingCommandActions {
		if a == action {
			known = true
		}
	}
	if !known {
		return nil, fmt.Errorf("未知指令动作：%s", action)
	}
	taskIDFloat, ok := input["task_id"].(float64)
	if !ok || taskIDFloat < 0 {
		return nil, errors.New("指令需要 task_id")
	}
	taskID := uint64(taskIDFloat)
	if action == "send" {
		return nil, errors.New("send 指令请走 submit 通道（需要通道/模型目录校验）")
	}
	if action == "switch_model" {
		if _, ok := input["channel_id"].(string); !ok {
			return nil, errors.New("切换模型需要 channel_id")
		}
		if _, ok := input["model"].(string); !ok {
			return nil, errors.New("切换模型需要 model")
		}
	}
	state, running, err := exec(action, taskID, input)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"type":    "command_ack",
		"action":  action,
		"task_id": taskID,
		"state":   state,
		"running": running,
		"at_ms":   pairingNowMs(),
	}, nil
}
