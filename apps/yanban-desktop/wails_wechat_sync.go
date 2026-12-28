package main

// Go 重写 crates/yanban-core/src/wechat_sync.rs（B 类：微信云同步）。
// 只补现有 Go 缺口：wails_mobile_sync.go 已有账号隔离的项目/对话/知识库
// 云同步（明文 payload + revision 冲突），本文件补 Rust 的加密信封层：
//   - AccountId：openid/unionid 原文只在内存派生，从不落盘/写日志，
//     对外只有 account_hash（sha256 前 16 字节 hex，与 Rust 同公式）；
//   - 同步密钥 HMAC-SHA256 派生（key="yanban/wechat/sync-key/v1/<raw>"，
//     msg="yanban-wechat-sync"，与 Rust crypto::hmac_sha256 同序）；
//   - ChaCha20-Poly1305 信封（复用 wails_pairing_noise.go 的 RFC 8439
//     实现），AAD 绑定 account_hash+版本，跨账号拒绝解密/合并；
//   - 本地 SyncStore：<root>/<account_hash>/sync.json，原子写、上限校验、
//     revision 合并（KeepNewer/KeepBoth 冲突策略），与 Rust JSON 互读；
//   - CloudClient 接口 + LocalMockCloud（演练用，不冒充真实微信云）+
//     push_with_retry/sync_up/sync_down。
// 未移植（如实列剩余）：真实微信云开发/云托管客户端——Rust 本身也未接入
// （trait + mock），Go 侧 HTTP 动作 sync_up/sync_down 在未注入真实
// CloudClient 时如实报错，不伪造成功。

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const (
	wechatSyncEnvelopeVersion = 1
	wechatSyncMaxRecords      = 4096
	wechatSyncMaxBytes        = 4 * 1024 * 1024
)

// wechatSyncAccount 对齐 Rust AccountId：raw 只在内存，不序列化。
type wechatSyncAccount struct{ raw string }

func newWechatSyncAccount(raw string) (wechatSyncAccount, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 256 {
		return wechatSyncAccount{}, errors.New("微信账号标识无效（openid/unionid 不能为空且不超过 256 字节）")
	}
	for _, c := range trimmed {
		if unicode.IsControl(c) {
			return wechatSyncAccount{}, errors.New("微信账号标识包含非法控制字符")
		}
	}
	return wechatSyncAccount{raw: trimmed}, nil
}

// hash 可展示、可落盘的账号哈希（命名空间 ID），与 Rust 同公式。
func (a wechatSyncAccount) hash() string {
	digest := sha256.Sum256([]byte("yanban/wechat/account-hash/v1/" + a.raw))
	return hex.EncodeToString(digest[:16])
}

func (a wechatSyncAccount) syncKey() [32]byte {
	mac := hmac.New(sha256.New, []byte("yanban/wechat/sync-key/v1/"+a.raw))
	mac.Write([]byte("yanban-wechat-sync"))
	var key [32]byte
	copy(key[:], mac.Sum(nil))
	return key
}

// String 绝不打印 openid 原文，只暴露派生 hash（对齐 Rust Debug）。
func (a wechatSyncAccount) String() string { return "AccountId(" + a.hash() + ")" }

type wechatSyncNamespace struct{ accountHash string }

func (a wechatSyncAccount) namespace() wechatSyncNamespace {
	return wechatSyncNamespace{accountHash: a.hash()}
}
func (n wechatSyncNamespace) dir(root string) string { return filepath.Join(root, n.accountHash) }

// wechatSyncEnvelope 加密信封，JSON 形状与 Rust SyncEnvelope 一致。
type wechatSyncEnvelope struct {
	Version     uint32 `json:"version"`
	AccountHash string `json:"account_hash"`
	Nonce       string `json:"nonce"`      // 12 字节 hex
	Ciphertext  string `json:"ciphertext"` // base64（含 Poly1305 tag）
	CreatedAt   uint64 `json:"created_at"`
}

func wechatSyncAAD(accountHash string, version uint32) []byte {
	return []byte(fmt.Sprintf("yanban/wechat/envelope/v1|%s|v%d", accountHash, version))
}

func wechatSyncSealWith(key [32]byte, accountHash string, plaintext []byte) (wechatSyncEnvelope, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return wechatSyncEnvelope{}, errors.New("生成随机 nonce 失败")
	}
	ct := chachaPolySeal(key, nonce, plaintext, wechatSyncAAD(accountHash, wechatSyncEnvelopeVersion))
	return wechatSyncEnvelope{
		Version: wechatSyncEnvelopeVersion, AccountHash: accountHash,
		Nonce: hex.EncodeToString(nonce[:]), Ciphertext: base64.StdEncoding.EncodeToString(ct),
		CreatedAt: uint64(time.Now().UnixMilli()),
	}, nil
}

func wechatSyncOpenWith(key [32]byte, expectedHash string, env wechatSyncEnvelope) ([]byte, error) {
	if env.Version != wechatSyncEnvelopeVersion {
		return nil, fmt.Errorf("不支持的同步信封版本：%d", env.Version)
	}
	if subtle.ConstantTimeCompare([]byte(env.AccountHash), []byte(expectedHash)) != 1 {
		return nil, errors.New("账号不匹配：拒绝跨账号解密")
	}
	nonceBytes, err := hex.DecodeString(env.Nonce)
	if err != nil || len(nonceBytes) != 12 {
		return nil, errors.New("同步信封 nonce 长度无效")
	}
	var nonce [12]byte
	copy(nonce[:], nonceBytes)
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, errors.New("同步信封密文编码无效")
	}
	pt, err := chachaPolyOpen(key, nonce, ct, wechatSyncAAD(env.AccountHash, env.Version))
	if err != nil {
		return nil, errors.New("同步信封解密失败：账号不符或数据被篡改")
	}
	return pt, nil
}

func wechatSyncSeal(account wechatSyncAccount, plaintext []byte) (wechatSyncEnvelope, error) {
	return wechatSyncSealWith(account.syncKey(), account.hash(), plaintext)
}
func (e wechatSyncEnvelope) open(account wechatSyncAccount) ([]byte, error) {
	return wechatSyncOpenWith(account.syncKey(), account.hash(), e)
}

// wechatSyncRecord 单条同步记录：逻辑键 + revision + 加密信封。
type wechatSyncRecord struct {
	Key      string             `json:"key"`
	Revision uint64             `json:"revision"`
	Envelope wechatSyncEnvelope `json:"envelope"`
}

type wechatSyncConflictPolicy int

const (
	wechatSyncKeepNewer wechatSyncConflictPolicy = iota
	wechatSyncKeepBoth
)

type wechatSyncMergeOutcome struct {
	Inserted   int      `json:"inserted"`
	Replaced   int      `json:"replaced"`
	Identical  int      `json:"identical"`
	Superseded int      `json:"superseded"`
	Conflicts  []string `json:"conflicts"`
	KeptBoth   []string `json:"kept_both"`
}

type wechatSyncDocument struct {
	Version     uint32                      `json:"version"`
	AccountHash string                      `json:"account_hash"`
	Revision    uint64                      `json:"revision"`
	Records     map[string]wechatSyncRecord `json:"records"`
}

// wechatSyncStore 本地同步状态，按账号哈希分目录隔离。
type wechatSyncStore struct {
	root       string
	namespace  wechatSyncNamespace
	key        [32]byte
	maxRecords int
	maxBytes   int
	doc        wechatSyncDocument
	mu         sync.Mutex
}

func openWechatSyncStore(root string, account wechatSyncAccount) (*wechatSyncStore, error) {
	return openWechatSyncStoreLimits(root, account, wechatSyncMaxRecords, wechatSyncMaxBytes)
}

func openWechatSyncStoreLimits(root string, account wechatSyncAccount, maxRecords, maxBytes int) (*wechatSyncStore, error) {
	if maxRecords == 0 || maxBytes == 0 {
		return nil, errors.New("同步存储上限必须为正")
	}
	ns := account.namespace()
	path := filepath.Join(ns.dir(root), "sync.json")
	doc := wechatSyncDocument{Version: wechatSyncEnvelopeVersion, AccountHash: ns.accountHash,
		Records: map[string]wechatSyncRecord{}}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(data) > maxBytes {
			return nil, errors.New("本地同步状态文件超过大小上限")
		}
		if json.Unmarshal(data, &doc) != nil {
			return nil, errors.New("本地同步状态损坏")
		}
		if doc.AccountHash != ns.accountHash {
			return nil, errors.New("本地同步状态属于其他微信账号，已隔离拒绝载入")
		}
		if doc.Records == nil {
			doc.Records = map[string]wechatSyncRecord{}
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, errors.New("无法读取本地同步状态")
	}
	return &wechatSyncStore{root: root, namespace: ns, key: account.syncKey(),
		maxRecords: maxRecords, maxBytes: maxBytes, doc: doc}, nil
}

func (s *wechatSyncStore) accountHash() string { return s.namespace.accountHash }
func (s *wechatSyncStore) revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc.Revision
}
func (s *wechatSyncStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.doc.Records)
}
func (s *wechatSyncStore) get(key string) (wechatSyncRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.doc.Records[key]
	return rec, ok
}

// snapshot 按 key 排序的全部记录（用于推送；Rust BTreeMap 同序）。
func (s *wechatSyncStore) snapshot() []wechatSyncRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.doc.Records))
	for k := range s.doc.Records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]wechatSyncRecord, 0, len(keys))
	for _, k := range keys {
		out = append(out, s.doc.Records[k])
	}
	return out
}

func (s *wechatSyncStore) reveal(key string) ([]byte, error) {
	s.mu.Lock()
	rec, ok := s.doc.Records[key]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("同步记录不存在：%s", key)
	}
	return wechatSyncOpenWith(s.key, s.namespace.accountHash, rec.Envelope)
}

// put 写入/更新一条记录：本账号密钥加密，revision 递增。
func (s *wechatSyncStore) put(key string, plaintext []byte) (uint64, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 || strings.ContainsFunc(key, unicode.IsControl) {
		return 0, errors.New("同步键无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.doc.Records[key]; !exists && len(s.doc.Records) >= s.maxRecords {
		return 0, errors.New("同步记录数量超过上限")
	}
	revision := s.doc.Revision + 1
	env, err := wechatSyncSealWith(s.key, s.namespace.accountHash, plaintext)
	if err != nil {
		return 0, err
	}
	s.doc.Records[key] = wechatSyncRecord{Key: key, Revision: revision, Envelope: env}
	s.doc.Revision = revision
	return revision, nil
}

// merge 合并远端记录：任一跨账号/无法校验整体拒绝，不部分写入。
func (s *wechatSyncStore) merge(incoming []wechatSyncRecord, policy wechatSyncConflictPolicy) (wechatSyncMergeOutcome, error) {
	outcome := wechatSyncMergeOutcome{Conflicts: []string{}, KeptBoth: []string{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range incoming {
		if subtle.ConstantTimeCompare([]byte(rec.Envelope.AccountHash), []byte(s.namespace.accountHash)) != 1 {
			return outcome, fmt.Errorf("跨账号同步被拒绝：记录 %s 属于其他微信账号", rec.Key)
		}
		if _, err := wechatSyncOpenWith(s.key, s.namespace.accountHash, rec.Envelope); err != nil {
			return outcome, fmt.Errorf("同步记录 %s 无法用本账号密钥校验", rec.Key)
		}
	}
	for _, rec := range incoming {
		existing, exists := s.doc.Records[rec.Key]
		switch {
		case !exists:
			s.doc.Revision = max(s.doc.Revision, rec.Revision)
			s.doc.Records[rec.Key] = rec
			outcome.Inserted++
		case rec.Revision > existing.Revision:
			s.doc.Revision = max(s.doc.Revision, rec.Revision)
			s.doc.Records[rec.Key] = rec
			outcome.Replaced++
		case rec.Revision < existing.Revision:
			outcome.Superseded++
		case existing.Envelope == rec.Envelope && existing.Key == rec.Key:
			outcome.Identical++
		default: // 同 revision、内容不同 → 冲突
			outcome.Conflicts = append(outcome.Conflicts, rec.Key)
			if policy == wechatSyncKeepNewer {
				if rec.Envelope.CreatedAt > existing.Envelope.CreatedAt {
					s.doc.Records[rec.Key] = rec
				}
				outcome.Replaced++
			} else {
				alias := fmt.Sprintf("%s#conflict-%d", rec.Key, rec.Revision)
				if len(s.doc.Records) < s.maxRecords {
					kept := rec
					kept.Key = alias
					s.doc.Revision = max(s.doc.Revision, rec.Revision)
					s.doc.Records[alias] = kept
					outcome.KeptBoth = append(outcome.KeptBoth, alias)
				}
			}
		}
	}
	return outcome, nil
}

// flush 原子落盘（复用 durableAtomicWrite：临时文件+fsync+rename）；超上限拒绝。
func (s *wechatSyncStore) flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.doc.Records) > s.maxRecords {
		return errors.New("同步记录数量超过上限，拒绝写入")
	}
	data, err := json.Marshal(s.doc)
	if err != nil {
		return errors.New("序列化本地同步状态失败")
	}
	if len(data) > s.maxBytes {
		return errors.New("本地同步状态超过大小上限，拒绝写入")
	}
	if err := durableAtomicWrite(filepath.Join(s.namespace.dir(s.root), "sync.json"), data, 0600); err != nil {
		return errors.New("写入本地同步状态失败")
	}
	return nil
}

// wechatSyncCloudClient 云同步客户端接口（真实微信云待接入，同 Rust）。
type wechatSyncCloudClient interface {
	push(ctx context.Context, records []wechatSyncRecord) error
	pull(ctx context.Context, sinceRevision *uint64) ([]wechatSyncRecord, error)
}

// wechatSyncMockCloud 本地演练用——不是真实微信云，绝不冒充真实登录/云端。
type wechatSyncMockCloud struct {
	mu       sync.Mutex
	records  map[string]wechatSyncRecord
	failNext atomic.Int64
	pushes   atomic.Int64
}

func newWechatSyncMockCloud() *wechatSyncMockCloud {
	return &wechatSyncMockCloud{records: map[string]wechatSyncRecord{}}
}
func (c *wechatSyncMockCloud) setFailNext(n int64) { c.failNext.Store(n) }
func (c *wechatSyncMockCloud) pushCount() int64    { return c.pushes.Load() }
func (c *wechatSyncMockCloud) recordCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.records)
}
func (c *wechatSyncMockCloud) push(_ context.Context, records []wechatSyncRecord) error {
	c.pushes.Add(1)
	if c.failNext.Load() > 0 {
		c.failNext.Add(-1)
		return errors.New("模拟云服务暂时不可用")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rec := range records {
		if cur, ok := c.records[rec.Key]; !ok || rec.Revision >= cur.Revision {
			c.records[rec.Key] = rec
		}
	}
	return nil
}
func (c *wechatSyncMockCloud) pull(_ context.Context, sinceRevision *uint64) ([]wechatSyncRecord, error) {
	var since uint64
	if sinceRevision != nil {
		since = *sinceRevision
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []wechatSyncRecord{}
	for _, rec := range c.records {
		if rec.Revision > since {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// wechatSyncPushWithRetry 带重试推送：attempts 至少 1，全部失败返回最后错误。
func wechatSyncPushWithRetry(ctx context.Context, client wechatSyncCloudClient, records []wechatSyncRecord, attempts int) error {
	if attempts < 1 {
		attempts = 1
	}
	last := "未尝试推送"
	for i := 0; i < attempts; i++ {
		if err := client.push(ctx, records); err == nil {
			return nil
		} else {
			last = err.Error()
		}
	}
	return fmt.Errorf("云同步推送失败（重试 %d 次）：%s", attempts, last)
}

func wechatSyncUp(ctx context.Context, store *wechatSyncStore, client wechatSyncCloudClient, attempts int) error {
	return wechatSyncPushWithRetry(ctx, client, store.snapshot(), attempts)
}

func wechatSyncDown(ctx context.Context, store *wechatSyncStore, client wechatSyncCloudClient, policy wechatSyncConflictPolicy) (wechatSyncMergeOutcome, error) {
	since := store.revision()
	incoming, err := client.pull(ctx, &since)
	if err != nil {
		return wechatSyncMergeOutcome{}, err
	}
	return store.merge(incoming, policy)
}

// ---- HTTP 接线：POST /migration/wechat-sync ----
// accountRaw 由装配层注入（当前登录账号 ID，只在内存派生）；未登录如实报错。
// cloud 未注入（生产默认）时 sync_up/sync_down 如实报错，不冒充云端成功。
type wechatSyncService struct {
	root       string
	accountRaw func() (string, bool)
	cloud      wechatSyncCloudClient
}

func (s *wechatSyncService) store() (*wechatSyncStore, error) {
	if s == nil || s.accountRaw == nil {
		return nil, errors.New("微信云同步未接入")
	}
	raw, ok := s.accountRaw()
	if !ok {
		return nil, errors.New("未登录微信账号，无法使用云同步")
	}
	account, err := newWechatSyncAccount(raw)
	if err != nil {
		return nil, err
	}
	return openWechatSyncStore(filepath.Join(s.root, "wechat-sync"), account)
}

func (s *wechatSyncService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/migration/wechat-sync" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q struct {
			Action  string             `json:"action"`
			Key     string             `json:"key"`
			Value   string             `json:"value"` // 明文（base64 或原文由 encoding 指定）
			Records []wechatSyncRecord `json:"records"`
			Policy  string             `json:"policy"` // keep_newer | keep_both
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024))
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(err error) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		}
		store, err := s.store()
		if err != nil {
			fail(err)
			return
		}
		policy := wechatSyncKeepNewer
		if q.Policy == "keep_both" {
			policy = wechatSyncKeepBoth
		}
		switch q.Action {
		case "status":
			emit(map[string]any{"ok": true, "account_hash": store.accountHash(),
				"revision": store.revision(), "records": store.len(),
				"cloud_connected": s.cloud != nil})
		case "put":
			rev, err := store.put(q.Key, []byte(q.Value))
			if err == nil {
				err = store.flush()
			}
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "revision": rev})
		case "get":
			pt, err := store.reveal(q.Key)
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "key": q.Key, "value": string(pt)})
		case "snapshot":
			emit(map[string]any{"ok": true, "records": store.snapshot()})
		case "merge":
			outcome, err := store.merge(q.Records, policy)
			if err == nil {
				err = store.flush()
			}
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "outcome": outcome})
		case "sync_up", "sync_down":
			if s.cloud == nil {
				fail(errors.New("微信云同步云端尚未接入，本机加密信封已保留"))
				return
			}
			if q.Action == "sync_up" {
				if err := wechatSyncUp(r.Context(), store, s.cloud, 3); err != nil {
					fail(err)
					return
				}
				emit(map[string]any{"ok": true, "records": store.len()})
			} else {
				outcome, err := wechatSyncDown(r.Context(), store, s.cloud, policy)
				if err == nil {
					err = store.flush()
				}
				if err != nil {
					fail(err)
					return
				}
				emit(map[string]any{"ok": true, "outcome": outcome})
			}
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
