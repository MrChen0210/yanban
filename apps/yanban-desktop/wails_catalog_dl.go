package main

// 云端目录层 + 按需下载层（Rust crates/yanban-core/src/catalog.rs 与
// apps/yanban-desktop/src/catalog_ipc.rs 的 Go 重写）。
//
// 已有覆盖（不重复造）：wails_skills_catalog.go 是 skills.sh 在线搜索，
// wails_expert_remote.go 是 agency-agents-zh 远程专家按 ID 下载；两者都不是
// 「目录清单 + 许可白名单 + SHA256 校验 + Range 断点续传」的通用目录层，
// 本文件补这一层，并把注入接到现有 store（专家 parseExpertMarkdown +
// saveCustomExpert；技能 installSkillPackage；连接器 createCustomConnector）。
//
// 个人包与 Rust 一致门控：账号权益未接通前 personal 条目只展示不下载，
// 如实标注「个人包需登录（待接入微信账号）」，不伪造可用。

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	catSchemaVersion   = 1
	catMaxManifestSize = 4 << 20
	catMaxEntrySize    = 64 << 20
	catMaxAttempts     = 3
	catDefaultURL      = "https://github.com/MrChen0210/yanban/releases/latest/download/catalog-v1.json"
)

var catAllowedLicenses = []string{
	"MIT", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC",
	"MPL-2.0", "0BSD", "CC0-1.0", "Unlicense", "Zlib",
}

// catLicenseAllowed 许可白名单（大小写不敏感，支持 "MIT OR Apache-2.0" 表达式）。
// 空许可返回 false：无许可专家不得进入 public 目录。
func catLicenseAllowed(license string) bool {
	for _, token := range strings.FieldsFunc(license, func(r rune) bool {
		return unicode.IsSpace(r) || r == '/' || r == '|' || r == '+' || r == '(' || r == ')'
	}) {
		token = strings.Trim(strings.TrimSpace(token), "()")
		if token == "" {
			continue
		}
		for _, allowed := range catAllowedLicenses {
			if strings.EqualFold(allowed, token) {
				return true
			}
		}
	}
	return false
}

type catEntry struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"` // expert | skill | connector
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Category    string          `json:"category,omitempty"`
	Version     string          `json:"version"`
	License     string          `json:"license,omitempty"`
	DownloadURL string          `json:"download_url"`
	SHA256      string          `json:"sha256"`
	Size        uint64          `json:"size"`
	Entry       string          `json:"entry"`
	Visibility  string          `json:"visibility,omitempty"` // public | personal，默认 public
	Connector   json.RawMessage `json:"connector,omitempty"`
}

func (e *catEntry) visibility() string {
	if e.Visibility == "" {
		return "public"
	}
	return e.Visibility
}

func (e *catEntry) isPublic() bool {
	return e.visibility() == "public" && catLicenseAllowed(e.License)
}

func (e *catEntry) isPersonal() bool { return e.visibility() == "personal" }

func catValidID(s string) bool {
	if s == "" || len(s) > 120 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func catSafeRel(s string) bool {
	if s == "" || len(s) > 4096 || strings.HasPrefix(s, "/") || strings.Contains(s, "\\") {
		return false
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func catValidSemver(v string) bool {
	core := v
	if i := strings.IndexByte(core, '+'); i >= 0 {
		if i == len(core)-1 {
			return false
		}
		core = core[:i]
	}
	if i := strings.IndexByte(core, '-'); i >= 0 {
		if i == len(core)-1 {
			return false
		}
		for _, ident := range strings.Split(core[i+1:], ".") {
			if ident == "" || strings.IndexFunc(ident, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
			}) >= 0 {
				return false
			}
		}
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return false
		}
		if _, e := strconv.ParseUint(part, 10, 64); e != nil {
			return false
		}
	}
	return true
}

// catValidateURL 仅 https，或本机回环 http（本地测试/镜像）；不得带凭据/查询/片段。
func catValidateURL(s string) error {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" {
		return errors.New("目录下载地址无效")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return errors.New("目录下载地址仅支持 HTTPS，或本机回环 HTTP")
	}
	if u.User != nil {
		return errors.New("目录下载地址不能包含凭据")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("目录下载地址不能包含查询或片段")
	}
	return nil
}

func (e *catEntry) validate() error {
	if !catValidID(e.ID) {
		return fmt.Errorf("条目 ID 无效（需 1–120 位字母/数字/-/_）：%s", e.ID)
	}
	switch e.Kind {
	case "expert", "skill", "connector":
	default:
		return fmt.Errorf("条目 %s 类型无效（expert|skill|connector）", e.ID)
	}
	if strings.TrimSpace(e.Name) == "" || len(e.Name) > 200 {
		return fmt.Errorf("条目 %s 名称缺失或过长", e.ID)
	}
	if len(e.Description) > 4096 {
		return fmt.Errorf("条目 %s 描述过长", e.ID)
	}
	if len(e.Category) > 80 {
		return fmt.Errorf("条目 %s 分类过长", e.ID)
	}
	if !catValidSemver(e.Version) {
		return fmt.Errorf("条目 %s 版本不是语义化版本：%s", e.ID, e.Version)
	}
	if e := catValidateURL(e.DownloadURL); e != nil {
		return e
	}
	if len(e.SHA256) != 64 {
		return fmt.Errorf("条目 %s SHA256 必须为 64 位十六进制", e.ID)
	}
	if _, err := hex.DecodeString(e.SHA256); err != nil {
		return fmt.Errorf("条目 %s SHA256 必须为 64 位十六进制", e.ID)
	}
	if e.Size == 0 || e.Size > catMaxEntrySize {
		return fmt.Errorf("条目 %s 大小无效（1–%d 字节）", e.ID, catMaxEntrySize)
	}
	if !catSafeRel(e.Entry) {
		return fmt.Errorf("条目 %s 入口路径无效或不安全", e.ID)
	}
	if v := e.visibility(); v != "public" && v != "personal" {
		return fmt.Errorf("条目 %s 可见性须为 public 或 personal", e.ID)
	}
	if len(e.Connector) > 0 && string(e.Connector) != "null" {
		var obj map[string]any
		if json.Unmarshal(e.Connector, &obj) != nil || obj == nil {
			return fmt.Errorf("条目 %s 的连接器配置必须是 JSON 对象", e.ID)
		}
	}
	return nil
}

type catManifest struct {
	SchemaVersion  uint32     `json:"schema_version"`
	GeneratedAt    string     `json:"generated_at,omitempty"`
	CatalogVersion string     `json:"catalog_version,omitempty"`
	Entries        []catEntry `json:"entries"`
}

func catParseManifest(data []byte) (*catManifest, error) {
	if len(data) == 0 {
		return nil, errors.New("目录清单为空")
	}
	if len(data) > catMaxManifestSize {
		return nil, errors.New("目录清单超过大小上限")
	}
	var manifest catManifest
	if e := json.Unmarshal(data, &manifest); e != nil {
		return nil, errors.New("目录清单 JSON 无效")
	}
	if manifest.SchemaVersion != catSchemaVersion {
		return nil, fmt.Errorf("目录清单版本不支持：%d（期望 %d）", manifest.SchemaVersion, catSchemaVersion)
	}
	if len(manifest.Entries) > 5000 {
		return nil, errors.New("目录条目数量过多")
	}
	seen := map[string]bool{}
	for i := range manifest.Entries {
		entry := &manifest.Entries[i]
		if e := entry.validate(); e != nil {
			return nil, e
		}
		if seen[entry.ID] {
			return nil, fmt.Errorf("目录条目 ID 重复：%s", entry.ID)
		}
		seen[entry.ID] = true
	}
	return &manifest, nil
}

func (m *catManifest) publicEntries() []*catEntry {
	out := []*catEntry{}
	for i := range m.Entries {
		if m.Entries[i].isPublic() {
			out = append(out, &m.Entries[i])
		}
	}
	return out
}

func (m *catManifest) find(id string) *catEntry {
	for i := range m.Entries {
		if m.Entries[i].ID == id {
			return &m.Entries[i]
		}
	}
	return nil
}

// catStore 目录下载缓存：root/blobs/<sha256> 完整载荷，<sha256>.part 断点文件，
// root/manifest.json 最近一次成功清单（离线兜底）。
type catStore struct {
	root string

	mu       sync.Mutex
	locks    map[string]*sync.Mutex
	manifest *catManifest

	httpClient *http.Client // 测试注入
	retryDelay func(attempt int) time.Duration
}

func openCatStore(root string) (*catStore, error) {
	if e := os.MkdirAll(filepath.Join(root, "blobs"), 0700); e != nil {
		return nil, errors.New("创建目录缓存失败")
	}
	store := &catStore{root: root, locks: map[string]*sync.Mutex{}}
	if data, e := os.ReadFile(filepath.Join(root, "manifest.json")); e == nil {
		if manifest, e := catParseManifest(data); e == nil {
			store.manifest = manifest
		}
	}
	return store, nil
}

func (s *catStore) client() *http.Client {
	base := s.httpClient
	var clone http.Client
	if base != nil {
		clone = *base
	} else {
		clone = http.Client{Timeout: 60 * time.Second}
	}
	if clone.Timeout == 0 {
		clone.Timeout = 60 * time.Second
	}
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("重定向次数过多")
		}
		// 每一跳都必须满足目录 URL 规则，防止 https 跳到明文/内网地址。
		return catValidateURL(req.URL.String())
	}
	return &clone
}

func (s *catStore) blobPath(entry *catEntry) string {
	return filepath.Join(s.root, "blobs", strings.ToLower(entry.SHA256))
}

func (s *catStore) partPath(entry *catEntry) string {
	return filepath.Join(s.root, "blobs", strings.ToLower(entry.SHA256)+".part")
}

func (s *catStore) lockFor(key string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock := s.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		s.locks[key] = lock
	}
	return lock
}

// state: absent | partial | downloaded（按文件存在性与大小确定性判断）。
func (s *catStore) state(entry *catEntry) string {
	if meta, e := os.Stat(s.blobPath(entry)); e == nil && uint64(meta.Size()) == entry.Size {
		return "downloaded"
	}
	if _, e := os.Stat(s.partPath(entry)); e == nil {
		return "partial"
	}
	return "absent"
}

func (s *catStore) isCached(entry *catEntry) bool { return s.state(entry) == "downloaded" }

func (s *catStore) cachedPath(entry *catEntry) (string, bool) {
	if s.isCached(entry) {
		return s.blobPath(entry), true
	}
	return "", false
}

// readCached 读取已缓存载荷并复核 SHA256（严于 Rust：缓存被改坏时注入前拦下）。
func (s *catStore) readCached(entry *catEntry) ([]byte, error) {
	path, ok := s.cachedPath(entry)
	if !ok {
		return nil, fmt.Errorf("条目 %s 尚未下载", entry.ID)
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return nil, errors.New("读取缓存载荷失败")
	}
	if uint64(len(data)) != entry.Size || !strings.EqualFold(sha256Hex(data), entry.SHA256) {
		return nil, fmt.Errorf("条目 %s 缓存完整性校验失败，请移除缓存后重新下载", entry.ID)
	}
	return data, nil
}

func (s *catStore) remove(entry *catEntry) error {
	lock := s.lockFor(strings.ToLower(entry.SHA256))
	lock.Lock()
	defer lock.Unlock()
	for _, path := range []string{s.blobPath(entry), s.partPath(entry)} {
		if e := os.Remove(path); e != nil && !errors.Is(e, os.ErrNotExist) {
			return errors.New("删除缓存载荷失败")
		}
	}
	return nil
}

func (s *catStore) sleep(ctx context.Context, attempt int) {
	delay := 200 * time.Millisecond * time.Duration(attempt+1)
	if s.retryDelay != nil {
		delay = s.retryDelay(attempt)
	}
	if delay <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(delay):
	}
}

// download 按需下载：缓存命中直接返回；流式写 .part，Range 断点续传，
// 完整后校验 size+SHA256 再原子 rename；失败最多重试 catMaxAttempts-1 次；
// 并发同一 sha256 串行去重。
func (s *catStore) download(ctx context.Context, entry *catEntry) (string, error) {
	if e := entry.validate(); e != nil {
		return "", e
	}
	lock := s.lockFor(strings.ToLower(entry.SHA256))
	lock.Lock()
	defer lock.Unlock()
	dest := s.blobPath(entry)
	if s.isCached(entry) {
		return dest, nil
	}
	if e := os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return "", errors.New("创建缓存目录失败")
	}
	part := s.partPath(entry)
	lastErr := errors.New("下载未开始")
	for attempt := 0; attempt < catMaxAttempts; attempt++ {
		if e := s.tryDownload(ctx, entry, part); e == nil {
			lastErr = nil
			break
		} else {
			lastErr = e
			if attempt+1 < catMaxAttempts {
				s.sleep(ctx, attempt)
			}
		}
	}
	if lastErr != nil {
		return "", fmt.Errorf("下载失败（已重试 %d 次）：%s", catMaxAttempts, lastErr)
	}
	meta, e := os.Stat(part)
	if e != nil {
		return "", errors.New("下载文件缺失")
	}
	if uint64(meta.Size()) != entry.Size {
		_ = os.Remove(part)
		return "", fmt.Errorf("下载大小不符：期望 %d 实际 %d", entry.Size, meta.Size())
	}
	data, e := os.ReadFile(part)
	if e != nil {
		return "", errors.New("读取下载文件失败")
	}
	if digest := sha256Hex(data); !strings.EqualFold(digest, entry.SHA256) {
		_ = os.Remove(part)
		return "", fmt.Errorf("SHA256 校验失败：期望 %s 实际 %s", entry.SHA256, digest)
	}
	_ = os.Remove(dest) // Windows 上 rename 不能覆盖已有（大小不符的旧 blob）
	if e := os.Rename(part, dest); e != nil {
		return "", errors.New("提交缓存文件失败")
	}
	return dest, nil
}

func (s *catStore) tryDownload(ctx context.Context, entry *catEntry, part string) error {
	var existing uint64
	if meta, e := os.Stat(part); e == nil {
		existing = uint64(meta.Size())
	}
	if existing > entry.Size {
		_ = os.Remove(part)
		existing = 0
	}
	if existing == entry.Size {
		return nil
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, entry.DownloadURL, nil)
	if e != nil {
		return errors.New("目录下载地址无效")
	}
	req.Header.Set("User-Agent", "Yanban/1.0 catalog (local user request)")
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
	}
	resp, e := s.client().Do(req)
	if e != nil {
		return cpNetworkError(ctx, e)
	}
	defer resp.Body.Close()
	appendMode := existing > 0 && resp.StatusCode == http.StatusPartialContent
	if !appendMode && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 {
		base := uint64(0)
		if appendMode {
			base = existing
		}
		if base+uint64(resp.ContentLength) > entry.Size {
			return errors.New("服务器返回内容超过声明大小")
		}
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	written := uint64(0)
	if appendMode {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		written = existing
	}
	file, e := os.OpenFile(part, flags, 0600)
	if e != nil {
		return errors.New("创建下载临时文件失败")
	}
	buf := make([]byte, 64<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			written += uint64(n)
			if written > entry.Size {
				_ = file.Close()
				return errors.New("下载内容超过声明大小")
			}
			if _, e := file.Write(buf[:n]); e != nil {
				_ = file.Close()
				return errors.New("写入下载文件失败")
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = file.Close()
			return errors.New("读取下载数据中断")
		}
	}
	_ = file.Sync()
	if e := file.Close(); e != nil {
		return errors.New("写入下载文件失败")
	}
	if written != entry.Size {
		return fmt.Errorf("下载未完成：%d/%d 字节", written, entry.Size)
	}
	return nil
}

// fetchManifest 获取并校验目录清单（超时/重试），成功落盘供离线兜底。
func (s *catStore) fetchManifest(ctx context.Context, rawURL string) (*catManifest, error) {
	if e := catValidateURL(rawURL); e != nil {
		return nil, e
	}
	lastErr := errors.New("目录获取未开始")
	for attempt := 0; attempt < catMaxAttempts; attempt++ {
		manifest, e := s.fetchManifestOnce(ctx, rawURL)
		if e == nil {
			s.saveManifest(manifest)
			s.mu.Lock()
			s.manifest = manifest
			s.mu.Unlock()
			return manifest, nil
		}
		lastErr = e
		if attempt+1 < catMaxAttempts {
			s.sleep(ctx, attempt)
		}
	}
	return nil, fmt.Errorf("目录不可达（已重试 %d 次）：%s", catMaxAttempts, lastErr)
}

func (s *catStore) fetchManifestOnce(ctx context.Context, rawURL string) (*catManifest, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if e != nil {
		return nil, errors.New("目录下载地址无效")
	}
	req.Header.Set("User-Agent", "Yanban/1.0 catalog (local user request)")
	req.Header.Set("Accept", "application/json")
	resp, e := s.client().Do(req)
	if e != nil {
		return nil, cpNetworkError(ctx, e)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("目录不可达：HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > catMaxManifestSize {
		return nil, errors.New("目录清单过大")
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, catMaxManifestSize+1))
	if e != nil {
		return nil, errors.New("读取目录清单失败")
	}
	if len(data) > catMaxManifestSize {
		return nil, errors.New("目录清单过大")
	}
	return catParseManifest(data)
}

func (s *catStore) saveManifest(manifest *catManifest) {
	if data, e := json.MarshalIndent(manifest, "", "  "); e == nil {
		_ = durableAtomicWrite(filepath.Join(s.root, "manifest.json"), data, 0600)
	}
}

func (s *catStore) cachedManifest() *catManifest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.manifest
}

// ---- 视图 + 注入 + HTTP 调用面 ----

const catPersonalGateReason = "个人包需登录（待接入微信账号）"

type catItemView struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	Category      string `json:"category"`
	Version       string `json:"version"`
	License       string `json:"license"`
	Size          uint64 `json:"size"`
	Visibility    string `json:"visibility"`
	State         string `json:"state"` // absent | partial | downloaded
	PersonalGated bool   `json:"personal_gated"`
	Reason        string `json:"reason"`
}

type catView struct {
	URL               string        `json:"url"`
	Source            string        `json:"source"` // remote | cache | none
	Message           string        `json:"message"`
	PersonalAvailable bool          `json:"personal_available"`
	ItemCount         int           `json:"item_count"`
	Items             []catItemView `json:"items"`
}

type catService struct {
	store      *catStore
	experts    *expertStore
	skills     *skillInstallStore
	connectors *connectorStore
}

func (s *catService) buildView(rawURL, source, message string) catView {
	items := []catItemView{}
	if manifest := s.store.cachedManifest(); manifest != nil {
		for i := range manifest.Entries {
			entry := &manifest.Entries[i]
			// 公开且许可白名单，或 personal（门控展示）；许可不合规的伪公开条目过滤。
			if !entry.isPublic() && !entry.isPersonal() {
				continue
			}
			gated := entry.isPersonal() // 账号权益未接通：个人包一律门控
			reason := ""
			if gated {
				reason = catPersonalGateReason
			}
			items = append(items, catItemView{
				ID: entry.ID, Kind: entry.Kind, Name: entry.Name,
				Description: entry.Description, Category: entry.Category,
				Version: entry.Version, License: entry.License, Size: entry.Size,
				Visibility: entry.visibility(), State: s.store.state(entry),
				PersonalGated: gated, Reason: reason,
			})
		}
	}
	return catView{
		URL: rawURL, Source: source, Message: message,
		PersonalAvailable: false, ItemCount: len(items), Items: items,
	}
}

func (s *catService) findEntry(id string) (*catEntry, error) {
	manifest := s.store.cachedManifest()
	if manifest == nil {
		return nil, errors.New("请先获取云端目录")
	}
	entry := manifest.find(strings.TrimSpace(id))
	if entry == nil {
		return nil, fmt.Errorf("找不到条目：%s", id)
	}
	return entry, nil
}

// use 下载（或用缓存）并注入现有 store，返回 {kind, message}。
func (s *catService) use(ctx context.Context, entryID string) (map[string]any, error) {
	entry, e := s.findEntry(entryID)
	if e != nil {
		return nil, e
	}
	if entry.isPersonal() {
		return nil, errors.New(catPersonalGateReason)
	}
	if !entry.isPublic() {
		return nil, errors.New("条目许可不在白名单内，不能注入公开目录内容")
	}
	if !s.store.isCached(entry) {
		if _, e := s.store.download(ctx, entry); e != nil {
			return nil, e
		}
	}
	data, e := s.store.readCached(entry)
	if e != nil {
		return nil, e
	}
	switch entry.Kind {
	case "expert":
		if s.experts == nil {
			return nil, errors.New("专家库未接通，无法注入")
		}
		def, e := parseExpertMarkdown(entry.Entry, data)
		if e != nil {
			return nil, e
		}
		def.Remote = true
		def.SourceURL = entry.DownloadURL
		def.SourceRevision = entry.Version
		if _, _, e := s.experts.saveCustomExpert(def); e != nil {
			return nil, e
		}
		return map[string]any{"kind": "expert",
			"message": fmt.Sprintf("已注入专家「%s」，可在专家库「我的专家」中使用", def.Name)}, nil
	case "skill":
		if s.skills == nil {
			return nil, errors.New("技能库未接通，无法注入")
		}
		var files map[string][]byte
		kind := "file"
		if strings.HasSuffix(strings.ToLower(entry.Entry), ".zip") {
			files, e = decodeSkillZip(data, entry.Entry)
			kind = "zip"
		} else {
			files = map[string][]byte{entry.Entry: data}
		}
		if e != nil {
			return nil, e
		}
		info, e := s.skills.installSkillPackage(skillPackageInfo{
			Kind: kind, Location: "catalog:" + entry.ID, Files: files,
		})
		if e != nil {
			if errors.Is(e, os.ErrExist) {
				return nil, errors.New("同名来源技能已安装；请先卸载再注入")
			}
			return nil, e
		}
		return map[string]any{"kind": "skill",
			"message": fmt.Sprintf("已注入技能「%s」", info.Name)}, nil
	case "connector":
		return s.useConnector(entry)
	}
	return nil, errors.New("条目类型待接入")
}

// useConnector 把条目内联连接器配置映射到 Go 自定义连接器。
// 认两种形状：Rust connectors::Config（transport=http + url）与
// Go 自定义连接器（url/method/auth_header/auth_prefix/description）。
// stdio/builtin/git/github 传输 Go 侧无通用保存通道，如实报待接入。
func (s *catService) useConnector(entry *catEntry) (map[string]any, error) {
	if s.connectors == nil {
		return nil, errors.New("连接器库未接通，无法注入")
	}
	if len(entry.Connector) == 0 || string(entry.Connector) == "null" {
		return nil, fmt.Errorf("连接器条目 %s 未提供内联配置，暂标记待接入", entry.ID)
	}
	var cfg struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Transport   string `json:"transport"`
		Command     string `json:"command"`
		URL         string `json:"url"`
		Method      string `json:"method"`
		AuthHeader  string `json:"auth_header"`
		AuthPrefix  string `json:"auth_prefix"`
	}
	if json.Unmarshal(entry.Connector, &cfg) != nil {
		return nil, errors.New("连接器配置无法映射到自定义连接器")
	}
	transport := strings.ToLower(strings.TrimSpace(cfg.Transport))
	if transport != "" && transport != "http" {
		return nil, fmt.Errorf("连接器传输 %s 暂未接通 Go 连接器库，标记待接入", transport)
	}
	name := firstNonEmpty(cfg.Name, entry.Name)
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, fmt.Errorf("连接器条目 %s 未提供 http 地址，暂标记待接入", entry.ID)
	}
	if rows, e := s.connectors.readCustomRecords(); e == nil {
		for _, row := range rows {
			if strings.EqualFold(row.Name, name) {
				return map[string]any{"kind": "connector",
					"message": fmt.Sprintf("连接器「%s」已在本机配置，可在连接器页测试连接", name)}, nil
			}
		}
	}
	desc := firstNonEmpty(cfg.Description, entry.Description)
	if _, _, e := s.connectors.createCustomConnector(
		name, cfg.URL, desc, "", cfg.AuthHeader, cfg.AuthPrefix, cfg.Method); e != nil {
		return nil, e
	}
	return map[string]any{"kind": "connector",
		"message": fmt.Sprintf("已写入连接器「%s」配置，请测试连接验证真实状态", name)}, nil
}

func (s *catService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/catalog" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != http.MethodPost {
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
			Action  string `json:"action"`
			URL     string `json:"url"`
			EntryID string `json:"entry_id"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		fail := func(message string) {
			writeJSONError(w, 400, "catalog_error", message)
		}
		switch q.Action {
		case "catalog_settings":
			emitChat(w, catView{
				URL: catDefaultURL, Source: "none",
				Message: "配置云端目录地址后获取；目录不可达时仍可从本地导入专家/技能/连接器。",
				Items:   []catItemView{},
			})
		case "catalog_view":
			cached := s.store.cachedManifest() != nil
			source, message := "none", "尚无目录，请点击「获取目录」"
			if cached {
				source, message = "cache", "已载入本地缓存目录"
			}
			emitChat(w, s.buildView(catDefaultURL, source, message))
		case "catalog_fetch":
			target := strings.TrimSpace(q.URL)
			if target == "" {
				target = catDefaultURL
			}
			manifest, e := s.store.fetchManifest(r.Context(), target)
			if e != nil {
				if s.store.cachedManifest() != nil {
					emitChat(w, s.buildView(target, "cache",
						fmt.Sprintf("目录不可达，展示上次缓存；可本地导入。原因：%s", e)))
					return
				}
				fail(fmt.Sprintf("目录不可达，请检查网络或改用本地导入：%s", e))
				return
			}
			emitChat(w, s.buildView(target, "remote",
				fmt.Sprintf("目录获取成功，共 %d 条", len(manifest.Entries))))
		case "catalog_download":
			entry, e := s.findEntry(q.EntryID)
			if e != nil {
				fail(e.Error())
				return
			}
			if entry.isPersonal() {
				fail(catPersonalGateReason)
				return
			}
			if _, e := s.store.download(r.Context(), entry); e != nil {
				fail(e.Error())
				return
			}
			emitChat(w, s.buildView(catDefaultURL, "cache", "下载完成"))
		case "catalog_remove":
			entry, e := s.findEntry(q.EntryID)
			if e != nil {
				fail(e.Error())
				return
			}
			if e := s.store.remove(entry); e != nil {
				fail(e.Error())
				return
			}
			emitChat(w, s.buildView(catDefaultURL, "cache", "已移除缓存"))
		case "catalog_use":
			result, e := s.use(r.Context(), q.EntryID)
			if e != nil {
				fail(e.Error())
				return
			}
			emitChat(w, result)
		default:
			fail("不支持的 action：" + q.Action)
		}
	})
}
