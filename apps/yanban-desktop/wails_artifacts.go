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
	Note    string `json:"note,omitempty"`
	// 来源对话消息序号（产物卡片挂回对话用）；指针区分无来源与第 0 条。
	SourceMessageSeq *int `json:"source_message_seq,omitempty"`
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
	ProjectID    string            `json:"project_id,omitempty"`
	WindowID     string            `json:"window_id,omitempty"`
	ProjectName  string            `json:"project_name,omitempty"`
	WindowName   string            `json:"window_name,omitempty"`
	Path         string            `json:"path,omitempty"`
	Content      string            `json:"content,omitempty"` // 列表视图直接带最新版本正文
	Favorite     bool              `json:"favorite"`
	Created      int64             `json:"created_at_ms"`
	Updated      int64             `json:"updated_at_ms"`
	DeletedAt    int64             `json:"deleted_at_ms,omitempty"`
	Versions     []artifactVersion `json:"versions"`
	Shares       []artifactShare   `json:"shares,omitempty"` // BATCH7
	Lang         string            `json:"lang,omitempty"`
	Source       string            `json:"source,omitempty"`
	InKB         bool              `json:"in_kb,omitempty"`
	// CloudBase 公开分享状态（主页面分享弹窗）；ShareToken 不回前端。
	Shared         bool   `json:"shared,omitempty"`
	ShareURL       string `json:"share_url,omitempty"`
	ShareCode      string `json:"share_code,omitempty"`
	ShareCodeOn    bool   `json:"share_code_on,omitempty"`
	ShareDays      int    `json:"share_days,omitempty"`
	ShareExpiresAt int64  `json:"share_expires_at_ms,omitempty"`
	ShareToken     string `json:"share_token,omitempty"`
	// BATCH9: 仅搜索结果视图填充，不落盘（omitempty）
	MatchKind    string `json:"match_kind,omitempty"`
	MatchField   string `json:"match_field,omitempty"`
	SearchSource string `json:"search_source,omitempty"`
}
type artifactStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
	// shareCreds 由主程序装配登录会话（endpoint/token/是否已登录）。
	shareCreds func() (string, string, bool)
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
	Favorite         *bool  `json:"favorite"`
	Note             string `json:"note"`
	Format           string `json:"format"`
	Days             int    `json:"days"`
	CodeOn           bool   `json:"code_on"`
	Path             string `json:"path"`
	All              bool   `json:"all"`
	Lang             string `json:"lang"`
	Source           string `json:"source"`
	ProjectID        string `json:"project_id"`
	WindowID         string `json:"window_id"`
	ProjectName      string `json:"project_name"`
	WindowName       string `json:"window_name"`
}

var artifactKinds = map[string]bool{"markdown": true, "html": true, "code": true, "text": true, "csv": true, "json": true, "doc": true, "sheet": true, "chart": true, "web": true, "slides": true}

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
	if len(a.ProjectID) > 128 || len(a.WindowID) > 128 || len(a.ProjectName) > 200 || len(a.WindowName) > 200 || len(a.Path) > 1024 {
		return false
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
	out.ShareToken = ""
	if len(a.Versions) > 0 {
		out.Content = a.Versions[len(a.Versions)-1].Content
	}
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
	case "doc", "slides":
		return ".md"
	case "sheet":
		return ".csv"
	case "chart":
		return ".json"
	case "web":
		return ".html"
	}
	return ".txt"
}

// upsertTaskArtifact 把任务执行产生的正文落为真实 artifact（按项目 + 窗口 + 标题 + 类型聚合版本）。
func (s *artifactStore) upsertTaskArtifact(projectID, windowID, projectName, windowName, title, kind, path, source, content string) (artifact, error) {
	projectID, windowID = strings.TrimSpace(projectID), strings.TrimSpace(windowID)
	projectName, windowName = strings.TrimSpace(projectName), strings.TrimSpace(windowName)
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	if content == "" {
		return artifact{}, errors.New("empty task artifact content")
	}
	if title == "" {
		title = "任务产出"
	}
	title = artifactSanitizeFilename(title, "任务产出")
	if kind == "" || !artifactKinds[kind] {
		kind = "markdown"
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "任务产物"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return artifact{}, e
	}
	now := s.clock().UnixMilli()
	for n := range all {
		a := &all[n]
		if a.DeletedAt == 0 && a.Title == title && a.Kind == kind && a.ProjectID == projectID && a.WindowID == windowID {
			if len(a.Versions) >= 100 {
				return *a, nil
			}
			vn := artifactNextVersion(*a)
			trimmed := content
			if len(trimmed) > 4*1024*1024 {
				trimmed = trimmed[:4*1024*1024]
			}
			a.Versions = append(a.Versions, artifactVersion{Content: trimmed, Created: now, Version: vn})
			a.Updated = now
			if a.ProjectName == "" {
				a.ProjectName = projectName
			}
			if a.WindowName == "" {
				a.WindowName = windowName
			}
			if a.Path == "" {
				a.Path = path
			}
			if a.Source == "" {
				a.Source = source
			}
			if e := s.write(all); e != nil {
				return artifact{}, e
			}
			return artifactPublic(*a), nil
		}
	}
	if len(all) >= 2000 {
		return artifact{}, errors.New("artifact limit reached")
	}
	if len(content) > 4*1024*1024 {
		content = content[:4*1024*1024]
	}
	var id [16]byte
	if _, e := rand.Read(id[:]); e != nil {
		return artifact{}, e
	}
	a := artifact{
		ID: hex.EncodeToString(id[:]), Title: title, Kind: kind,
		ProjectID: projectID, WindowID: windowID, ProjectName: projectName, WindowName: windowName, Path: path,
		Source: source, Created: now, Updated: now,
		Versions: []artifactVersion{{Content: content, Created: now, Version: 1}},
	}
	if !artifactValid(a) {
		return artifact{}, errors.New("invalid task artifact")
	}
	all = append(all, a)
	if e := s.write(all); e != nil {
		return artifact{}, e
	}
	return artifactPublic(a), nil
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
				if !q.All && q.Trash != (a.DeletedAt > 0) {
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
				if all[n].DeletedAt == 0 && all[n].Title == title && all[n].Kind == q.Kind &&
					all[n].ProjectID == q.ProjectID && all[n].WindowID == q.WindowID {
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
				if all[existing].ProjectName == "" {
					all[existing].ProjectName = q.ProjectName
				}
				if all[existing].WindowName == "" {
					all[existing].WindowName = q.WindowName
				}
				if all[existing].Path == "" {
					all[existing].Path = q.Path
				}
				if all[existing].Source == "" {
					all[existing].Source = q.Source
				}
				if save() {
					emit(map[string]any{"artifact": artifactPublic(all[existing]), "versioned": true, "version": vn})
				}
				return
			}
			content := q.Content
			if content == "" {
				content = artifactBlankTemplate(q.Kind)
			}
			a := artifact{Title: title, Kind: q.Kind, Conversation: q.Conversation,
				ProjectID: q.ProjectID, WindowID: q.WindowID, ProjectName: q.ProjectName, WindowName: q.WindowName, Path: q.Path,
				Lang: q.Lang, Source: q.Source,
				Created: now, Updated: now, Versions: []artifactVersion{{Content: content, Created: now, Version: 1, Note: q.Note}}}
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
			all[idx].Versions = append(all[idx].Versions, artifactVersion{Content: q.Content, Created: now, Version: vn, Note: q.Note})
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
			if q.Favorite != nil {
				all[idx].Favorite = *q.Favorite
			} else {
				all[idx].Favorite = !all[idx].Favorite
			}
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

		case "rename":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			title := strings.TrimSpace(q.Title)
			if title == "" || utf8.RuneCountInString(title) > 120 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
				artifactFail(w, 400, "invalid_title", "产物名称不能为空且不超过 120 字")
				return
			}
			all[idx].Title = title
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"ok": true, "artifact": artifactPublic(all[idx])})
			}
		case "duplicate":
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			if len(all) >= 2000 {
				http.Error(w, "artifact limit reached", 409)
				return
			}
			cp := all[idx]
			cp.Title = cp.Title + " 副本"
			if utf8.RuneCountInString(cp.Title) > 120 {
				cp.Title = string([]rune(cp.Title)[:120])
			}
			cp.Favorite = false
			cp.DeletedAt = 0
			cp.InKB = false
			cp.Shared, cp.ShareURL, cp.ShareCode, cp.ShareToken = false, "", "", ""
			cp.ShareCodeOn, cp.ShareDays, cp.ShareExpiresAt = false, 0, 0
			cp.Shares = nil
			cp.Created, cp.Updated = now, now
			cp.Versions = append([]artifactVersion{}, all[idx].Versions...)
			var id [16]byte
			if _, e = rand.Read(id[:]); e != nil {
				http.Error(w, "cannot assign artifact id", 500)
				return
			}
			cp.ID = hex.EncodeToString(id[:])
			all = append(all, cp)
			if save() {
				emit(map[string]any{"ok": true, "artifact": artifactPublic(cp)})
			}
		case "empty-trash":
			keep := make([]artifact, 0, len(all))
			removed := 0
			for _, a := range all {
				if a.DeletedAt > 0 {
					removed++
					continue
				}
				keep = append(keep, a)
			}
			all = keep
			if save() {
				emit(map[string]any{"ok": true, "removed_count": removed})
			}
		case "restore-version":
			if idx < 0 || all[idx].DeletedAt > 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			found := -1
			for i, v := range all[idx].Versions {
				if artifactVersionNumber(v, i) == q.Version {
					found = i
					break
				}
			}
			if found < 0 {
				http.Error(w, "artifact version not found", 404)
				return
			}
			if len(all[idx].Versions) >= 100 {
				http.Error(w, "invalid artifact version", 400)
				return
			}
			vn := artifactNextVersion(all[idx])
			all[idx].Versions = append(all[idx].Versions, artifactVersion{
				Content: all[idx].Versions[found].Content, Created: now, Version: vn,
				Note: fmt.Sprintf("恢复版本 %d", q.Version),
			})
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"ok": true, "artifact": artifactPublic(all[idx]), "version": vn})
			}
		case "mark-kb":
			if idx < 0 {
				http.Error(w, "artifact not found", 404)
				return
			}
			all[idx].InKB = true
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"ok": true, "artifact": artifactPublic(all[idx])})
			}
		case "root":
			emit(s.rootInfo())
		case "root-set":
			info, err := s.setRoot(q.Path)
			if err != nil {
				artifactFail(w, 400, "invalid_root", err.Error())
				return
			}
			emit(info)
		case "reveal", "export-format":
			if idx < 0 || all[idx].DeletedAt > 0 {
				artifactFail(w, 404, "artifact_not_found", "产物不存在或已在回收站")
				return
			}
			a := all[idx]
			want := q.Version
			if want == 0 {
				want = artifactNextVersion(a) - 1
			}
			found := -1
			for i, v := range a.Versions {
				if artifactVersionNumber(v, i) == want {
					found = i
					break
				}
			}
			if found < 0 {
				artifactFail(w, 404, "artifact_version_not_found", "产物版本不存在")
				return
			}
			format := q.Format
			if q.Action == "reveal" {
				format = strings.TrimPrefix(artifactExportExt(a.Kind), ".")
			}
			data, ext, err := artifactExportBytes(a, a.Versions[found].Content, format)
			if err != nil {
				artifactFail(w, 400, "export_failed", err.Error())
				return
			}
			path, err := s.writeArtifactFile(a.Title, ext, data)
			if err != nil {
				artifactFail(w, 500, "export_write_failed", "导出写入失败："+err.Error())
				return
			}
			if q.Action == "reveal" {
				if err := revealArtifactFile(path); err != nil {
					artifactFail(w, 500, "reveal_failed", "已导出到 "+path+"，但打开文件夹失败："+err.Error())
					return
				}
			}
			emit(map[string]any{"ok": true, "path": path, "filename": filepath.Base(path), "bytes": len(data)})
		case "share-get":
			if idx < 0 {
				artifactFail(w, 404, "artifact_not_found", "产物不存在")
				return
			}
			a := all[idx]
			endpoint, _, loggedIn := s.shareCredentials()
			emit(map[string]any{
				"configured": endpoint != "", "logged_in": loggedIn,
				"enabled": a.Shared, "days": a.ShareDays, "code_on": a.ShareCodeOn,
				"code": a.ShareCode, "url": a.ShareURL, "expires_at": a.ShareExpiresAt,
				"qr_data": nil,
			})
		case "share-enable":
			if idx < 0 || all[idx].DeletedAt > 0 {
				artifactFail(w, 404, "artifact_not_found", "产物不存在或已在回收站")
				return
			}
			if q.Days != 0 && q.Days != 7 && q.Days != 30 {
				artifactFail(w, 400, "invalid_days", "分享有效期仅支持 7 天、30 天或长期")
				return
			}
			a := all[idx]
			latest := a.Versions[len(a.Versions)-1]
			if _, mapping, err := Redact(latest.Content); err != nil || len(mapping) > 0 {
				artifactFail(w, 400, "share_sensitive", "分享内容含有密钥、密码等敏感信息，已拦下；请先清理后再分享")
				return
			}
			code := ""
			if q.CodeOn {
				if a.ShareCodeOn && len([]rune(a.ShareCode)) == 4 {
					code = a.ShareCode
				} else {
					code = artifactShareCode4()
				}
			}
			data, err := s.shareRequest(r.Context(), "share_create", map[string]any{
				"artifact": map[string]any{
					"id": a.ID, "title": a.Title, "kind": a.Kind,
					"version": artifactVersionNumber(latest, len(a.Versions)-1),
					"content": latest.Content,
				},
				"days": q.Days, "code": code,
			})
			if err != nil {
				artifactFail(w, 502, "share_relay_failed", err.Error())
				return
			}
			url, _ := data["url"].(string)
			token, _ := data["share_token"].(string)
			if strings.TrimSpace(url) == "" || strings.TrimSpace(token) == "" {
				artifactFail(w, 502, "share_relay_failed", "CloudBase 未返回有效分享链接，本次未开启分享")
				return
			}
			expires := int64(0)
			if v, ok := data["expires_at_ms"].(float64); ok {
				expires = int64(v)
			} else if q.Days > 0 {
				expires = now + int64(q.Days)*24*3600*1000
			}
			all[idx].Shared = true
			all[idx].ShareURL = url
			all[idx].ShareCode = code
			all[idx].ShareCodeOn = q.CodeOn
			all[idx].ShareDays = q.Days
			all[idx].ShareExpiresAt = expires
			all[idx].ShareToken = token
			all[idx].Updated = now
			if save() {
				emit(map[string]any{
					"ok": true, "enabled": true, "days": q.Days, "code_on": q.CodeOn,
					"code": code, "url": url, "expires_at": expires, "qr_data": nil,
					"artifact": artifactPublic(all[idx]),
				})
			}
		case "share-disable":
			if idx < 0 {
				artifactFail(w, 404, "artifact_not_found", "产物不存在")
				return
			}
			if all[idx].Shared && all[idx].ShareURL != "" {
				if _, err := s.shareRequest(r.Context(), "share_revoke", map[string]any{"artifact_id": all[idx].ID}); err != nil {
					artifactFail(w, 502, "share_relay_failed", "无法关闭 CloudBase 上的分享链接："+err.Error())
					return
				}
			}
			all[idx].Shared = false
			all[idx].ShareURL = ""
			all[idx].ShareCode = ""
			all[idx].ShareCodeOn = false
			all[idx].ShareToken = ""
			all[idx].ShareExpiresAt = 0
			all[idx].Updated = now
			if save() {
				emit(map[string]any{"ok": true, "enabled": false, "artifact": artifactPublic(all[idx])})
			}
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}
