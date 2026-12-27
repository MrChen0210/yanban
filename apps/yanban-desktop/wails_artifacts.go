package main

// 产物库（BATCH7 补强）：来自对话的产物，真落盘。
//   - 搜索：标题/全部版本正文全文 + 中文标题拼音首字母（内置常用字映射，见
//     wails_artifacts_pinyin.go，覆盖边界如实标注）；
//   - 版本链：同名同类型 create 自动追加版本；add-version 递增 version；旧版本
//     可通过 versions/get-version 读取；旧数据无 version 字段按序号兼容；
//   - 回收站：30 天到期（deleted_at <= now-30d）；purge-expired 支持 dry_run 清单，
//     真清理只删除到期项；普通 list/purge 仍保持既有自动清理行为；
//   - 分享：提取码只存随机盐 + SHA-256 哈希，不存明文；过期/撤销后 verify 立即失效；
//   - 导出：写入目标目录，重名自动加 (1)/(2) 序号且绝不覆盖已有文件。
import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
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
	"time"
	"unicode"
	"unicode/utf8"
)

type artifactVersion struct {
	Content string `json:"content"`
	Created int64  `json:"created_at_ms"`
	Version int    `json:"version,omitempty"` // BATCH7；旧数据缺失按序号
}
type artifactShare struct {
	ID        string `json:"id"`
	CodeHash  string `json:"code_hash,omitempty"` // sha256(salt + ":" + code)，仅哈希落盘
	CodeSalt  string `json:"code_salt,omitempty"`
	Created   int64  `json:"created_at_ms"`
	ExpiresAt int64  `json:"expires_at_ms"`
	RevokedAt int64  `json:"revoked_at_ms,omitempty"`
}
type artifact struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Kind         string            `json:"kind"` // markdown|html|code|text|csv|json
	Conversation string            `json:"conversation_id,omitempty"`
	Favorite     bool              `json:"favorite"`
	Created      int64             `json:"created_at_ms"`
	Updated      int64             `json:"updated_at_ms"`
	DeletedAt    int64             `json:"deleted_at_ms,omitempty"`
	Versions     []artifactVersion `json:"versions"`
	Shares       []artifactShare   `json:"shares,omitempty"` // BATCH7
	// BATCH9: 仅搜索结果视图填充，不落盘（omitempty）
	MatchKind    string `json:"match_kind,omitempty"`
	MatchField   string `json:"match_field,omitempty"`
	SearchSource string `json:"search_source,omitempty"`
}
type artifactStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}
type artifactRequest struct {
	Action           string `json:"action"`
	ID               string `json:"id"`
	Title            string `json:"title"`
	Kind             string `json:"kind"`
	Content          string `json:"content"`
	Conversation     string `json:"conversation_id"`
	Query            string `json:"query"`
	FavoriteOnly     bool   `json:"favorite_only"`
	Trash            bool   `json:"trash"`
	Version          int    `json:"version"`
	DryRun           bool   `json:"dry_run"`
	Code             string `json:"code"`
	ShareID          string `json:"share_id"`
	ExpiresInSeconds int64  `json:"expires_in_seconds"`
	ExpiresAtMS      int64  `json:"expires_at_ms"`
	Dir              string `json:"dir"`
	Filename         string `json:"filename"`
}

var artifactKinds = map[string]bool{"markdown": true, "html": true, "code": true, "text": true, "csv": true, "json": true}

func artifactValid(a artifact) bool {
	if strings.TrimSpace(a.Title) != a.Title || a.Title == "" || utf8.RuneCountInString(a.Title) > 120 ||
		strings.IndexFunc(a.Title, unicode.IsControl) >= 0 || !artifactKinds[a.Kind] ||
		len(a.Versions) == 0 || len(a.Versions) > 100 {
		return false
	}
	for _, v := range a.Versions {
		if len(v.Content) > 4*1024*1024 {
			return false
		}
	}
	for _, sh := range a.Shares {
		if len(sh.ID) != 32 || len(sh.CodeHash) != 64 || len(sh.CodeSalt) != 32 {
			return false
		}
		if _, e := hex.DecodeString(sh.ID); e != nil {
			return false
		}
		if _, e := hex.DecodeString(sh.CodeHash); e != nil {
			return false
		}
		if _, e := hex.DecodeString(sh.CodeSalt); e != nil {
			return false
		}
	}
	return true
}
func (s *artifactStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
func (s *artifactStore) read() ([]artifact, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []artifact{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 64*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []artifact
	bad := errors.New("invalid artifact database")
	if len(data) > 64*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > 2000 {
		return nil, bad
	}
	ids := map[string]bool{}
	for _, v := range all {
		if len(v.ID) != 32 || ids[v.ID] || !artifactValid(v) {
			return nil, bad
		}
		if _, err := hex.DecodeString(v.ID); err != nil {
			return nil, bad
		}
		ids[v.ID] = true
	}
	return all, nil
}
func (s *artifactStore) write(all []artifact) error {
	return durableWriteJSON(s.path, all, 0600)
}

const artifactTrashRetention = 30 * 24 * time.Hour

func (s *artifactStore) trashCutoff() int64 {
	return s.clock().Add(-artifactTrashRetention).UnixMilli()
}

// purgeTrash 删除回收站中达到/超过 30 天的产物，返回是否发生了变更。
func (s *artifactStore) purgeTrash(all []artifact) ([]artifact, bool) {
	cutoff := s.trashCutoff()
	out := all[:0]
	changed := false
	for _, a := range all {
		if a.DeletedAt > 0 && a.DeletedAt <= cutoff {
			changed = true
			continue
		}
		out = append(out, a)
	}
	return out, changed
}

func artifactVersionNumber(v artifactVersion, idx int) int {
	if v.Version > 0 {
		return v.Version
	}
	return idx + 1
}

func artifactNextVersion(a artifact) int {
	next := 1
	for i, v := range a.Versions {
		if n := artifactVersionNumber(v, i); n >= next {
			next = n + 1
		}
	}
	return next
}

// artifactPublic 返回给前端的视图：补齐旧版本号，隐藏提取码哈希/盐。
func artifactPublic(a artifact) artifact {
	out := a
	out.Versions = make([]artifactVersion, len(a.Versions))
	for i, v := range a.Versions {
		v.Version = artifactVersionNumber(v, i)
		out.Versions[i] = v
	}
	if len(a.Shares) > 0 {
		out.Shares = make([]artifactShare, len(a.Shares))
		for i, sh := range a.Shares {
			sh.CodeHash = ""
			sh.CodeSalt = ""
			out.Shares[i] = sh
		}
	}
	return out
}

func artifactMatchInfo(a artifact, q searchQueryInfo) searchMatch {
	fields := []searchField{{Name: "title", Text: a.Title, Weight: 20}}
	for _, v := range a.Versions {
		fields = append(fields, searchField{Name: "content", Text: v.Content, Weight: 0})
	}
	return q.Match(fields...)
}

func artifactMatches(a artifact, query string) bool {
	if strings.TrimSpace(query) == "" {
		return true
	}
	q := newSearchQueryInfo(query)
	if q.Empty || q.TooLong {
		return false
	}
	return artifactMatchInfo(a, q).Score > 0
}

// ---------------- 分享提取码 ----------------

func artifactValidShareCode(code string) bool {
	if len(code) < 4 || len(code) > 12 {
		return false
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

func artifactGenerateShareCode() string {
	raw := make([]byte, 6)
	if _, e := rand.Read(raw); e != nil {
		return "000000"
	}
	for i := range raw {
		raw[i] = '0' + raw[i]%10
	}
	return string(raw)
}

func artifactHashShareCode(salt, code string) string {
	h := sha256.Sum256([]byte(salt + ":" + code))
	return hex.EncodeToString(h[:])
}

func artifactFail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "error": msg})
}

func artifactShareView(sh artifactShare, now int64) map[string]any {
	active := sh.RevokedAt == 0 && sh.ExpiresAt > now
	return map[string]any{
		"share_id": sh.ID, "created_at_ms": sh.Created, "expires_at_ms": sh.ExpiresAt,
		"revoked_at_ms": sh.RevokedAt, "active": active,
	}
}

// artifactSanitizeFilename 仅保留安全文件名，去掉路径分隔符/Windows 非法字符/控制字符。
func artifactSanitizeFilename(name, fallback string) string {
	name = strings.TrimSpace(name)
	var b strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ". ")
	if out == "" || out == "." || out == ".." {
		out = fallback
	}
	if utf8.RuneCountInString(out) > 80 {
		rr := []rune(out)
		out = string(rr[:80])
	}
	return out
}

func artifactExportExt(kind string) string {
	switch kind {
	case "markdown":
		return ".md"
	case "html":
		return ".html"
	case "csv":
		return ".csv"
	case "json":
		return ".json"
	case "code", "text":
		return ".txt"
	}
	return ".txt"
}

func (s *artifactStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/artifacts" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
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
		var q artifactRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
		if e != nil {
			http.Error(w, "artifact storage unavailable", 500)
			return
		}
		// purge-expired 需先展示 dry-run 清单，不能在进入 action 前自动清理。
		if q.Action != "purge-expired" {
			if purged, changed := s.purgeTrash(all); changed {
				all = purged
				_ = s.write(all)
			}
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		now := s.clock().UnixMilli()
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		save := func() bool {
			if e = s.write(all); e != nil {
				http.Error(w, "could not save artifacts", 500)
				return false
			}
			return true
		}
		switch q.Action {
		case "list":
			if len([]rune(strings.TrimSpace(q.Query))) > unifiedSearchMaxQueryRunes {
				artifactFail(w, 400, "query_too_long", "搜索词过长（最多 128 个字）")
				return
			}
			searchInfo := newSearchQueryInfo(q.Query)
			out := []artifact{}
			scores := map[string]int{}
			for _, a := range all {
				if q.Trash != (a.DeletedAt > 0) {
					continue
				}
				if q.FavoriteOnly && !a.Favorite {
					continue
				}
				item := artifactPublic(a)
				if !searchInfo.Empty {
					m := artifactMatchInfo(a, searchInfo)
					if m.Score == 0 {
						continue
					}
					item.MatchKind, item.MatchField, item.SearchSource = m.Kind, m.Field, "artifacts"
					scores[item.ID] = m.Score
				}
				out = append(out, item)
			}
			sort.Slice(out, func(i, j int) bool {
				if !searchInfo.Empty && scores[out[i].ID] != scores[out[j].ID] {
					return scores[out[i].ID] > scores[out[j].ID]
				}
				return out[i].Updated > out[j].Updated
			})
			emit(out)
		case "create":
			title := strings.TrimSpace(q.Title)
			// 同名同类型产物：自动追加新版本，旧版本保留可读。
			existing := -1
			for n := range all {
				if all[n].DeletedAt == 0 && all[n].Title == title && all[n].Kind == q.Kind {
					existing = n
					break
				}
			}
			if existing >= 0 {
				if len(all[existing].Versions) >= 100 || len(q.Content) > 4*1024*1024 {
					http.Error(w, "invalid artifact version", 400)
					return
				}
				vn := artifactNextVersion(all[existing])
				all[existing].Versions = append(all[existing].Versions, artifactVersion{Content: q.Content, Created: now, Version: vn})
				all[existing].Updated = now
				if save() {
					emit(map[string]any{"artifact": artifactPublic(all[existing]), "versioned": true, "version": vn})
				}
				return
			}
			a := artifact{Title: title, Kind: q.Kind, Conversation: q.Conversation,
				Created: now, Updated: now, Versions: []artifactVersion{{Content: q.Content, Created: now, Version: 1}}}
			if !artifactValid(a) {
				http.Error(w, "invalid artifact fields", 400)
				return
			}
			if len(all) >= 2000 {
				http.Error(w, "artifact limit reached", 409)
				return
			}
			var id [16]byte
			if _, e = rand.Read(id[:]); e != nil {
				http.Error(w, "cannot assign artifact id", 500)
				return
			}
			a.ID = hex.EncodeToString(id[:])
			all = append(all, a)
			if save() {
				emit(map[string]any{"artifact": artifactPublic(a), "versioned": false, "version": 1})
			}
		case "add-version":
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			if len(q.Content) > 4*1024*1024 || len(all[idx].Versions) >= 100 {
				http.Error(w, "invalid artifact version", 400)
				return
			}
			vn := artifactNextVersion(all[idx])
			all[idx].Versions = append(all[idx].Versions, artifactVersion{Content: q.Content, Created: now, Version: vn})
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": artifactPublic(all[idx]), "version": vn})
			}
		case "versions":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			a := all[idx]
			vers := make([]map[string]any, 0, len(a.Versions))
			for i, v := range a.Versions {
				vers = append(vers, map[string]any{
					"version": artifactVersionNumber(v, i), "created_at_ms": v.Created, "chars": utf8.RuneCountInString(v.Content),
				})
			}
			emit(map[string]any{"ok": true, "artifact_id": a.ID, "title": a.Title, "current_version": artifactNextVersion(a) - 1, "versions": vers})
		case "get-version":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			a := all[idx]
			want := q.Version
			if want == 0 {
				want = len(a.Versions)
			}
			found := -1
			for i, v := range a.Versions {
				if artifactVersionNumber(v, i) == want {
					found = i
					break
				}
			}
			if found < 0 {
				http.Error(w, "artifact version not found", 404)
				return
			}
			v := a.Versions[found]
			emit(map[string]any{"ok": true, "artifact_id": a.ID, "title": a.Title, "kind": a.Kind,
				"version": artifactVersionNumber(v, found), "created_at_ms": v.Created,
				"content": v.Content, "chars": utf8.RuneCountInString(v.Content), "total_versions": len(a.Versions)})
		case "favorite":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			all[idx].Favorite = !all[idx].Favorite
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": artifactPublic(all[idx])})
			}
		case "delete": // 进回收站
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			all[idx].DeletedAt = now
			all[idx].Updated = now
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "restore":
			if idx < 0 || all[idx].DeletedAt == 0 {
				http.Error(w, "artifact not in trash", 404)
				return
			}
			all[idx].DeletedAt = 0
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"artifact": artifactPublic(all[idx])})
			}
		case "purge": // 回收站内彻底删除
			if idx < 0 || all[idx].DeletedAt == 0 {
				http.Error(w, "artifact not in trash", 404)
				return
			}
			all = append(all[:idx], all[idx+1:]...)
			if save() {
				emit(map[string]bool{"ok": true})
			}
		case "purge-expired":
			cutoff := s.trashCutoff()
			type expiredRow struct {
				ID          string `json:"id"`
				Title       string `json:"title"`
				DeletedAt   int64  `json:"deleted_at_ms"`
				ExpiredAt   int64  `json:"expired_at_ms"`
				DaysInTrash int64  `json:"days_in_trash"`
			}
			var expired []expiredRow
			for _, a := range all {
				if a.DeletedAt > 0 && a.DeletedAt <= cutoff {
					exp := a.DeletedAt + int64(artifactTrashRetention/time.Millisecond)
					expired = append(expired, expiredRow{ID: a.ID, Title: a.Title, DeletedAt: a.DeletedAt, ExpiredAt: exp,
						DaysInTrash: (now - a.DeletedAt) / int64(24*time.Hour/time.Millisecond)})
				}
			}
			if expired == nil {
				expired = []expiredRow{}
			}
			if q.DryRun {
				emit(map[string]any{"ok": true, "dry_run": true, "cutoff_ms": cutoff, "count": len(expired), "expired": expired})
				return
			}
			if len(expired) > 0 {
				keep := make([]artifact, 0, len(all)-len(expired))
				expiredSet := map[string]bool{}
				for _, row := range expired {
					expiredSet[row.ID] = true
				}
				for _, a := range all {
					if !expiredSet[a.ID] {
						keep = append(keep, a)
					}
				}
				all = keep
				if !save() {
					return
				}
			}
			emit(map[string]any{"ok": true, "dry_run": false, "cutoff_ms": cutoff, "removed_count": len(expired), "removed": expired})
		case "share-create", "share":
			if idx < 0 || all[idx].DeletedAt > 0 {
				artifactFail(w, http.StatusNotFound, "artifact_not_found", "产物不存在或已在回收站")
				return
			}
			code := strings.TrimSpace(q.Code)
			generated := false
			if code == "" {
				code = artifactGenerateShareCode()
				generated = true
			}
			if !artifactValidShareCode(code) {
				artifactFail(w, http.StatusBadRequest, "invalid_share_code", "提取码需为 4-12 位字母或数字")
				return
			}
			expires := int64(0)
			if q.ExpiresAtMS > 0 {
				expires = q.ExpiresAtMS
			} else {
				secs := q.ExpiresInSeconds
				if secs <= 0 {
					secs = 7 * 24 * 3600
				}
				if secs < 1 {
					secs = 1
				}
				if secs > 30*24*3600 {
					secs = 30 * 24 * 3600
				}
				expires = s.clock().Add(time.Duration(secs) * time.Second).UnixMilli()
			}
			if expires <= now {
				artifactFail(w, http.StatusBadRequest, "invalid_expiry", "分享过期时间必须晚于当前时间")
				return
			}
			var sid [16]byte
			var saltRaw [16]byte
			if _, e = rand.Read(sid[:]); e != nil {
				artifactFail(w, http.StatusInternalServerError, "random_failed", "无法生成分享 ID")
				return
			}
			if _, e = rand.Read(saltRaw[:]); e != nil {
				artifactFail(w, http.StatusInternalServerError, "random_failed", "无法生成提取码盐")
				return
			}
			salt := hex.EncodeToString(saltRaw[:])
			sh := artifactShare{ID: hex.EncodeToString(sid[:]), CodeSalt: salt,
				CodeHash: artifactHashShareCode(salt, code), Created: now, ExpiresAt: expires}
			all[idx].Shares = append(all[idx].Shares, sh)
			all[idx].Updated = now
			if !save() {
				return
			}
			respShare := map[string]any{"ok": true, "artifact_id": all[idx].ID, "share_id": sh.ID,
				"expires_at_ms": sh.ExpiresAt, "share": artifactShareView(sh, now)}
			if generated {
				// 仅自动生成的提取码在创建响应里回显一次；调用方自带的 code 不回显、不落盘。
				respShare["code"] = code
			}
			emit(respShare)
		case "share-verify":
			if idx < 0 || all[idx].DeletedAt > 0 {
				artifactFail(w, http.StatusForbidden, "artifact_unavailable", "产物不存在或已在回收站")
				return
			}
			var sh *artifactShare
			for i := range all[idx].Shares {
				if all[idx].Shares[i].ID == q.ShareID {
					sh = &all[idx].Shares[i]
					break
				}
			}
			if sh == nil {
				artifactFail(w, http.StatusNotFound, "share_not_found", "分享不存在")
				return
			}
			if sh.RevokedAt > 0 {
				artifactFail(w, http.StatusGone, "share_revoked", "分享已撤销，提取码立即失效")
				return
			}
			if sh.ExpiresAt <= now {
				artifactFail(w, http.StatusGone, "share_expired", "分享已过期，提取码立即失效")
				return
			}
			code := strings.TrimSpace(q.Code)
			if !artifactValidShareCode(code) || subtle.ConstantTimeCompare([]byte(artifactHashShareCode(sh.CodeSalt, code)), []byte(sh.CodeHash)) != 1 {
				artifactFail(w, http.StatusForbidden, "invalid_share_code", "提取码不正确")
				return
			}
			emit(map[string]any{"ok": true, "artifact": artifactPublic(all[idx]), "version": len(all[idx].Versions), "share_id": sh.ID})
		case "share-revoke":
			if idx < 0 {
				artifactFail(w, http.StatusNotFound, "artifact_not_found", "产物不存在")
				return
			}
			found := -1
			for i := range all[idx].Shares {
				if all[idx].Shares[i].ID == q.ShareID {
					found = i
					break
				}
			}
			if found < 0 {
				artifactFail(w, http.StatusNotFound, "share_not_found", "分享不存在")
				return
			}
			if all[idx].Shares[found].RevokedAt == 0 {
				all[idx].Shares[found].RevokedAt = now
				all[idx].Updated = now
				if !save() {
					return
				}
			}
			emit(map[string]any{"ok": true, "share_id": q.ShareID, "revoked_at_ms": all[idx].Shares[found].RevokedAt})
		case "share-list":
			if idx < 0 {
				artifactFail(w, http.StatusNotFound, "artifact_not_found", "产物不存在")
				return
			}
			shares := make([]map[string]any, 0, len(all[idx].Shares))
			for _, sh := range all[idx].Shares {
				shares = append(shares, artifactShareView(sh, now))
			}
			emit(map[string]any{"ok": true, "artifact_id": all[idx].ID, "shares": shares})
		case "export":
			if idx < 0 || all[idx].DeletedAt > 0 {
				artifactFail(w, http.StatusNotFound, "artifact_not_found", "产物不存在或已在回收站")
				return
			}
			a := all[idx]
			want := q.Version
			if want == 0 {
				want = len(a.Versions)
			}
			found := -1
			for i, v := range a.Versions {
				if artifactVersionNumber(v, i) == want {
					found = i
					break
				}
			}
			if found < 0 {
				artifactFail(w, http.StatusNotFound, "artifact_version_not_found", "产物版本不存在")
				return
			}
			dir := strings.TrimSpace(q.Dir)
			if dir == "" {
				dir = filepath.Join(filepath.Dir(s.path), "exports")
			}
			if strings.ContainsRune(dir, 0) {
				artifactFail(w, http.StatusBadRequest, "invalid_export_dir", "导出目录不合法")
				return
			}
			if e := os.MkdirAll(dir, 0700); e != nil {
				artifactFail(w, http.StatusInternalServerError, "export_dir_failed", "无法创建导出目录："+e.Error())
				return
			}
			base := artifactSanitizeFilename(q.Filename, artifactSanitizeFilename(a.Title, "artifact-"+a.ID[:8]))
			if base == "" {
				base = "artifact-" + a.ID[:8]
			}
			ext := filepath.Ext(base)
			stem := base
			if ext == "" {
				ext = artifactExportExt(a.Kind)
			} else {
				stem = strings.TrimSuffix(base, ext)
			}
			chosen := ""
			conflict := false
			for i := 0; i < 1000; i++ {
				name := stem + ext
				if i > 0 {
					name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
				}
				cand := filepath.Join(dir, name)
				f, oe := os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
				if oe == nil {
					_, we := f.WriteString(a.Versions[found].Content)
					if we == nil {
						we = f.Sync()
					}
					if ce := f.Close(); we == nil {
						we = ce
					}
					if we != nil {
						_ = os.Remove(cand)
						artifactFail(w, http.StatusInternalServerError, "export_write_failed", "导出写入失败")
						return
					}
					chosen = cand
					conflict = i > 0
					break
				}
				if errors.Is(oe, os.ErrExist) {
					continue
				}
				// Windows 上同名目录/只读冲突也尝试下一个序号；其他 I/O 错误如实报错。
				if _, se := os.Stat(cand); se == nil {
					continue
				}
				artifactFail(w, http.StatusInternalServerError, "export_create_failed", "无法创建导出文件："+oe.Error())
				return
			}
			if chosen == "" {
				artifactFail(w, http.StatusConflict, "export_name_exhausted", "同名导出文件过多，无法分配新文件名")
				return
			}
			emit(map[string]any{"ok": true, "path": chosen, "filename": filepath.Base(chosen), "dir": dir,
				"version": artifactVersionNumber(a.Versions[found], found), "conflict_resolved": conflict,
				"bytes": len(a.Versions[found].Content)})
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}
