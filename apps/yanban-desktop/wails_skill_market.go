package main

// 技能市场安装与全量更新（真网络，可本地 TLS mock 验证）：
//   - skill_market_install：解析 owner/repo/skill_id（或按关键词查 skills.sh 市场），
//     经 GitHub API 定位 SKILL.md，下载文本参考文件；不下载/不执行任何可执行脚本。
//   - update_all_skills：Git 来源重新浅克隆比较 revision，市场来源重新下载比较
//     SKILL.md 摘要，变化时原子替换；本地 folder/zip/file 来源如实 skipped。
// 市场/GitHub 不可达、私有仓库需授权或同名冲突时返回明确错误与下一步，不假成功。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	skillMarketHTTPBodyLimit = 4 << 20
	skillMarketFileLimit     = 512 << 10
	skillMarketMaxFiles      = 64
	skillMarketMaxPackage    = 8 << 20
)

var errSkillResponseTooLarge = errors.New("下载内容超过大小上限")

func (s *skillInstallStore) envValue(key string) string {
	if s.getenv != nil {
		return s.getenv(key)
	}
	return os.Getenv(key)
}

func (s *skillInstallStore) marketTimeoutValue() time.Duration {
	if raw := strings.TrimSpace(s.envValue("YANBAN_SKILL_MARKET_TIMEOUT_MS")); raw != "" {
		if n, e := strconv.Atoi(raw); e == nil && n >= 100 && n <= 600000 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 90 * time.Second
}

func (s *skillInstallStore) httpClientValue() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (s *skillInstallStore) marketSearchURLValue() string {
	if v := strings.TrimSpace(s.marketSearchURL); v != "" {
		return v
	}
	if v := strings.TrimSpace(s.envValue("YANBAN_SKILL_MARKET_URL")); v != "" {
		return v
	}
	return "https://skills.sh/api/search"
}

func (s *skillInstallStore) githubAPIBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.githubAPIBase), "/"); v != "" {
		return v
	}
	if v := strings.TrimRight(strings.TrimSpace(s.envValue("YANBAN_GITHUB_API")), "/"); v != "" {
		return v
	}
	return "https://api.github.com"
}

func (s *skillInstallStore) githubRawBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.githubRawBase), "/"); v != "" {
		return v
	}
	if v := strings.TrimRight(strings.TrimSpace(s.envValue("YANBAN_GITHUB_RAW")), "/"); v != "" {
		return v
	}
	return "https://raw.githubusercontent.com"
}

func skillMarketHTTPGetLimit(ctx context.Context, c *http.Client, rawURL, token string, maxBytes int64) (int, []byte, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if e != nil {
		return 0, nil, e
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "yanban-desktop-skill-market")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := c.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return 0, nil, fmt.Errorf("请求超时或已取消：%w", ctx.Err())
		}
		return 0, nil, e
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if e != nil {
		if ctx.Err() != nil {
			return resp.StatusCode, nil, fmt.Errorf("读取响应超时或已取消：%w", ctx.Err())
		}
		return resp.StatusCode, nil, e
	}
	if int64(len(body)) > maxBytes {
		return resp.StatusCode, nil, fmt.Errorf("%w（超过 %d 字节）", errSkillResponseTooLarge, maxBytes)
	}
	return resp.StatusCode, body, nil
}

func skillMarketHTTPGet(ctx context.Context, c *http.Client, rawURL, token string) (int, []byte, error) {
	return skillMarketHTTPGetLimit(ctx, c, rawURL, token, skillMarketHTTPBodyLimit)
}

func skillMarketEscapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// splitSkillMarketID parses owner/repo/skill_id; owner with a dot is rejected
// as non-GitHub source (only public GitHub repositories are supported).
func splitSkillMarketID(raw string) (owner, repo, skillID string, e error) {
	raw = strings.Trim(strings.TrimSpace(raw), "/")
	parts := strings.Split(raw, "/")
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return "", "", "", errors.New("market_id 格式无效：需要 owner/repo/skill_id")
	}
	owner, repo = parts[0], parts[1]
	if strings.Contains(owner, ".") {
		return "", "", "", fmt.Errorf("技能来源 %s/%s 不是 GitHub 仓库（当前仅支持公开 GitHub 仓库技能）", owner, repo)
	}
	if !skillSegment.MatchString(owner) || !skillSegment.MatchString(repo) {
		return "", "", "", errors.New("market_id 的 owner/repo 片段不合法")
	}
	for _, seg := range parts[2:] {
		if seg == "" || seg == "." || seg == ".." || len(seg) > 120 || strings.ContainsAny(seg, "\\?#%") {
			return "", "", "", errors.New("market_id 的技能路径片段不合法")
		}
	}
	skillID = strings.Join(parts[2:], "/")
	if skillID == "SKILL.md" {
		skillID = ""
	} else if strings.HasSuffix(skillID, "/SKILL.md") {
		skillID = strings.TrimSuffix(skillID, "/SKILL.md")
	}
	return owner, repo, skillID, nil
}

func marketIDLabel(owner, repo, skillID string) string {
	if skillID == "" {
		return owner + "/" + repo + "/SKILL.md"
	}
	return owner + "/" + repo + "/" + skillID
}

// resolveMarketSearchID queries the skills.sh market when market_id is a keyword
// or bare skill name instead of owner/repo/skill_id.
func (s *skillInstallStore) resolveMarketSearchID(ctx context.Context, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("market_id 必填：推荐 owner/repo/skill_id，或技能关键词")
	}
	base := s.marketSearchURLValue()
	u, e := url.Parse(base)
	if e != nil || u.Host == "" {
		return "", errors.New("技能市场地址不合法：请检查 YANBAN_SKILL_MARKET_URL 配置")
	}
	qs := u.Query()
	qs.Set("q", query)
	u.RawQuery = qs.Encode()
	status, body, e := skillMarketHTTPGet(ctx, s.httpClientValue(), u.String(), "")
	if e != nil {
		return "", fmt.Errorf("技能市场不可达：%s 请求失败（%v）；下一步：检查网络/代理或配置 YANBAN_SKILL_MARKET_URL 后重试", base, e)
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("技能市场不可达：%s 返回 HTTP %d；下一步：稍后重试或直接传入 owner/repo/skill_id 并从 GitHub 安装", base, status)
	}
	var out struct {
		Skills []struct {
			ID       string `json:"id"`
			Source   string `json:"source"`
			SkillID  string `json:"skillId"`
			SkillID2 string `json:"skill_id"`
			Name     string `json:"name"`
		} `json:"skills"`
	}
	if json.Unmarshal(body, &out) != nil || len(out.Skills) == 0 {
		return "", fmt.Errorf("技能市场中找不到“%s”的匹配条目；下一步：换关键词或直接传入 owner/repo/skill_id", query)
	}
	for _, it := range out.Skills {
		sid := it.SkillID
		if sid == "" {
			sid = it.SkillID2
		}
		if it.ID == query || sid == query || it.Name == query {
			if it.ID != "" {
				return it.ID, nil
			}
			if it.Source != "" && sid != "" {
				return it.Source + "/" + sid, nil
			}
		}
	}
	it := out.Skills[0]
	if it.ID != "" {
		return it.ID, nil
	}
	sid := it.SkillID
	if sid == "" {
		sid = it.SkillID2
	}
	if it.Source != "" && sid != "" {
		return it.Source + "/" + sid, nil
	}
	return "", fmt.Errorf("技能市场返回的条目无法解析（缺少 id/source）；下一步：直接传入 owner/repo/skill_id")
}

type marketSkillDownload struct {
	Pkg            skillPackageInfo
	MarketID       string
	Owner          string
	Repo           string
	SkillID        string
	SkippedScripts int
	SkippedFiles   int
}

func (s *skillInstallStore) fetchMarketFile(ctx context.Context, owner, repo, branch, p string) ([]byte, error) {
	token := strings.TrimSpace(s.envValue("YANBAN_GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(s.envValue("GITHUB_TOKEN"))
	}
	rawBase := s.githubRawBaseValue()
	rawURL := rawBase + "/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/" + url.PathEscape(branch) + "/" + skillMarketEscapePath(p)
	var last string
	for attempt := 0; attempt < 3; attempt++ {
		status, body, e := skillMarketHTTPGetLimit(ctx, s.httpClientValue(), rawURL, token, skillMarketFileLimit)
		if e == nil && status == 200 && len(body) > 0 && len(body) <= skillMarketFileLimit {
			return body, nil
		}
		if errors.Is(e, errSkillResponseTooLarge) {
			return nil, fmt.Errorf("下载 %s 失败：%v；下一步：该文件超过 512KB 单文件上限，已拒绝下载", p, e)
		}
		if e != nil {
			last = e.Error()
			if ctx.Err() != nil {
				return nil, fmt.Errorf("下载 %s 超时或已取消：%v", p, ctx.Err())
			}
		} else {
			last = fmt.Sprintf("HTTP %d", status)
			if status == 404 {
				break
			}
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("下载 %s 超时或已取消：%v", p, ctx.Err())
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	// Fallback: GitHub Contents API (base64)
	apiBase := s.githubAPIBaseValue()
	contentsURL := apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/contents/" + skillMarketEscapePath(p) + "?ref=" + url.QueryEscape(branch)
	status, body, e := skillMarketHTTPGet(ctx, s.httpClientValue(), contentsURL, token)
	if e == nil && status == 200 {
		var content struct {
			Encoding string `json:"encoding"`
			Content  string `json:"content"`
			Size     int    `json:"size"`
		}
		if json.Unmarshal(body, &content) == nil && content.Encoding == "base64" && content.Size <= skillMarketFileLimit {
			decoded, de := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(content.Content), ""))
			if de == nil && len(decoded) > 0 && len(decoded) <= skillMarketFileLimit {
				return decoded, nil
			}
		}
	}
	if e != nil {
		last = fmt.Sprintf("%s；Contents API：%v", last, e)
	} else if status != 200 {
		last = fmt.Sprintf("%s；Contents API HTTP %d", last, status)
	}
	return nil, fmt.Errorf("下载 %s 失败（%s）", p, last)
}

// downloadMarketSkill downloads one market skill package to memory (no install).
func (s *skillInstallStore) downloadMarketSkill(ctx context.Context, rawID string) (marketSkillDownload, error) {
	var out marketSkillDownload
	if ctx == nil {
		ctx = context.Background()
	}
	if e := ctx.Err(); e != nil {
		return out, fmt.Errorf("技能市场下载超时或已取消：%v；下一步：检查网络或提高超时时间后重试", e)
	}
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return out, errors.New("market_id 必填：需要 owner/repo/skill_id")
	}
	owner, repo, skillID, e := splitSkillMarketID(rawID)
	if e != nil {
		// 也可能是关键词/裸技能名 → 走市场搜索
		if !strings.Contains(rawID, "/") {
			resolved, re := s.resolveMarketSearchID(ctx, rawID)
			if re != nil {
				return out, re
			}
			rawID = resolved
			owner, repo, skillID, e = splitSkillMarketID(rawID)
		}
	}
	if e != nil {
		return out, e
	}
	apiBase := s.githubAPIBaseValue()
	token := strings.TrimSpace(s.envValue("YANBAN_GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(s.envValue("GITHUB_TOKEN"))
	}
	client := s.httpClientValue()
	metaURL := apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	status, body, e := skillMarketHTTPGet(ctx, client, metaURL, token)
	if e != nil {
		return out, fmt.Errorf("技能市场源不可达：GitHub 仓库 %s/%s 信息请求失败（%v）；下一步：检查网络/代理或仓库是否公开后重试", owner, repo, e)
	}
	if status != 200 {
		next := "确认 market_id 的 owner/repo 正确且仓库公开"
		if status == 401 || status == 403 {
			next = "仓库可能需要授权或触发 GitHub 限流：可设置 YANBAN_GITHUB_TOKEN/GITHUB_TOKEN 或稍后重试"
		}
		return out, fmt.Errorf("技能市场源不可达：GitHub 仓库 %s/%s 返回 HTTP %d；下一步：%s", owner, repo, status, next)
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if json.Unmarshal(body, &meta) != nil || strings.TrimSpace(meta.DefaultBranch) == "" {
		meta.DefaultBranch = "main"
	}
	branch := strings.TrimSpace(meta.DefaultBranch)
	treeURL := apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/git/trees/" + url.PathEscape(branch) + "?recursive=1"
	status, body, e = skillMarketHTTPGet(ctx, client, treeURL, token)
	if e != nil {
		return out, fmt.Errorf("技能市场源不可达：GitHub 仓库 %s/%s 目录树请求失败（%v）；下一步：检查网络后重试", owner, repo, e)
	}
	if status != 200 {
		return out, fmt.Errorf("技能市场源不可达：GitHub 仓库 %s/%s 目录树返回 HTTP %d；下一步：稍后重试或确认仓库默认分支 %s 存在", owner, repo, status, branch)
	}
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if json.Unmarshal(body, &tree) != nil || len(tree.Tree) == 0 {
		return out, fmt.Errorf("技能市场源响应异常：GitHub 仓库 %s/%s 目录树无法解析；下一步：稍后重试", owner, repo)
	}
	if tree.Truncated {
		return out, fmt.Errorf("技能市场源仓库 %s/%s 目录树超过 GitHub 返回上限被截断，无法安全完整枚举；下一步：更换更小的技能仓库或直接导入本地技能包", owner, repo)
	}
	skillPath := ""
	if skillID == "" {
		best := ""
		for _, it := range tree.Tree {
			if it.Type != "blob" || !strings.EqualFold(path.Base(it.Path), "SKILL.md") {
				continue
			}
			if best == "" || len(it.Path) < len(best) {
				best = it.Path
			}
		}
		skillPath = best
	} else {
		want := skillID + "/SKILL.md"
		best := ""
		for _, it := range tree.Tree {
			if it.Type != "blob" {
				continue
			}
			if it.Path == want || strings.HasSuffix(it.Path, "/"+want) {
				if best == "" || len(it.Path) < len(best) {
					best = it.Path
				}
			}
		}
		skillPath = best
	}
	if skillPath == "" {
		return out, fmt.Errorf("仓库 %s/%s 中找不到技能 %s 的 SKILL.md；下一步：确认 market_id 的技能路径或仓库分支", owner, repo, marketIDLabel(owner, repo, skillID))
	}
	dir := ""
	if i := strings.LastIndex(skillPath, "/"); i >= 0 {
		dir = skillPath[:i+1]
	}
	manifest, e := s.fetchMarketFile(ctx, owner, repo, branch, skillPath)
	if e != nil {
		return out, fmt.Errorf("技能市场源不可达：%s；下一步：检查网络/代理或 GitHub 是否限流后重试", e)
	}
	if _, _, ve := validateSkillManifestText(manifest); ve != nil {
		return out, fmt.Errorf("技能 %s 的 SKILL.md 无效：%v；未安装任何内容", marketIDLabel(owner, repo, skillID), ve)
	}
	files := map[string][]byte{"SKILL.md": manifest}
	skippedScripts, skippedFiles := 0, 0
	// Collect and sort entries for deterministic downloads.
	entries := append([]struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}{}, tree.Tree...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	// 下载前按目录树预估体积/文件数上限，避免先发起大量请求再失败。
	plannedFiles := 1
	plannedBytes := int64(len(manifest))
	plannedSeen := map[string]bool{"SKILL.md": true}
	for _, it := range entries {
		if it.Type != "blob" || it.Path == skillPath {
			continue
		}
		if dir != "" && !strings.HasPrefix(it.Path, dir) {
			continue
		}
		rel := strings.TrimPrefix(it.Path, dir)
		if _, pe := skillSafeRelPath(rel); pe != nil || isSkillScriptPath(rel) {
			continue
		}
		lower := strings.ToLower(rel)
		allowed := false
		for _, ext := range []string{".md", ".markdown", ".txt", ".json", ".yaml", ".yml", ".csv"} {
			if strings.HasSuffix(lower, ext) {
				allowed = true
				break
			}
		}
		if !allowed || rel == "SKILL.md" || plannedSeen[rel] {
			continue
		}
		plannedSeen[rel] = true
		if it.Size < 0 || it.Size > skillMarketFileLimit {
			return out, fmt.Errorf("技能包文件 %s 超过 512KB 单文件上限（声明 %d 字节），已拒绝下载；下一步：精简技能包后重试", rel, it.Size)
		}
		plannedFiles++
		if plannedFiles > skillMarketMaxFiles {
			return out, fmt.Errorf("技能包文件数量超过 %d 个上限，已拒绝下载；下一步：精简技能包后重试", skillMarketMaxFiles)
		}
		plannedBytes += it.Size
		if plannedBytes > skillMarketMaxPackage {
			return out, fmt.Errorf("技能包总大小超过 8MB 上限，已拒绝下载；下一步：精简技能包后重试")
		}
	}
	total := len(manifest)
	for _, it := range entries {
		if e := ctx.Err(); e != nil {
			return out, fmt.Errorf("技能市场下载超时或已取消：%v；下一步：检查网络或提高超时时间后重试", e)
		}
		if it.Type != "blob" || it.Path == skillPath {
			continue
		}
		if dir != "" && !strings.HasPrefix(it.Path, dir) {
			continue
		}
		rel := strings.TrimPrefix(it.Path, dir)
		if _, pe := skillSafeRelPath(rel); pe != nil {
			skippedFiles++
			continue
		}
		if isSkillScriptPath(rel) {
			// 市场安装明确不下载可执行脚本，更不执行。
			skippedScripts++
			continue
		}
		lower := strings.ToLower(rel)
		allowed := false
		for _, ext := range []string{".md", ".markdown", ".txt", ".json", ".yaml", ".yml", ".csv"} {
			if strings.HasSuffix(lower, ext) {
				allowed = true
				break
			}
		}
		if !allowed || rel == "SKILL.md" {
			skippedFiles++
			continue
		}
		if it.Size < 0 || it.Size > skillMarketFileLimit {
			return out, fmt.Errorf("技能包文件 %s 超过 512KB 单文件上限（声明 %d 字节），已拒绝下载；下一步：精简技能包后重试", rel, it.Size)
		}
		if len(files) >= skillMarketMaxFiles {
			return out, fmt.Errorf("技能包文件数量超过 %d 个上限，已拒绝下载；下一步：精简技能包后重试", skillMarketMaxFiles)
		}
		if total+int(it.Size) > skillMarketMaxPackage {
			return out, fmt.Errorf("技能包总大小超过 8MB 上限，已拒绝下载；下一步：精简技能包后重试")
		}
		data, fe := s.fetchMarketFile(ctx, owner, repo, branch, it.Path)
		if fe != nil {
			return out, fmt.Errorf("技能包文件 %s 下载失败：%v；下一步：检查网络后重试", rel, fe)
		}
		if len(data) > skillMarketFileLimit {
			return out, fmt.Errorf("技能包文件 %s 超过 512KB 单文件上限，已拒绝下载", rel)
		}
		if total+len(data) > skillMarketMaxPackage {
			return out, fmt.Errorf("技能包总大小超过 8MB 上限，已拒绝下载")
		}
		files[rel] = data
		total += len(data)
	}
	sum := sha256.Sum256(manifest)
	revision := hex.EncodeToString(sum[:])[:40]
	label := marketIDLabel(owner, repo, skillID)
	out = marketSkillDownload{
		Pkg:      skillPackageInfo{Kind: "market", Location: label, Revision: revision, Files: files},
		MarketID: label, Owner: owner, Repo: repo, SkillID: skillID,
		SkippedScripts: skippedScripts, SkippedFiles: skippedFiles,
	}
	return out, nil
}

// skillGitPackage clones a Git repo (hidden, 60s timeout) and returns a validated
// package without installing it, for import_git and update_all_skills.
func skillGitPackage(ctx context.Context, repoURLInput, subdirectory string) (skillPackageInfo, error) {
	repoURL, e := validateSkillGitURL(repoURLInput)
	if e != nil {
		return skillPackageInfo{}, e
	}
	subdir := strings.TrimSpace(subdirectory)
	subdir = strings.ReplaceAll(subdir, "\\", "/")
	if subdir != "" {
		clean, e := skillSafeRelPath(subdir)
		if e != nil {
			return skillPackageInfo{}, e
		}
		subdir = strings.Trim(clean, "/")
	}
	tmp, e := os.MkdirTemp("", "yanban-skill-git-*")
	if e != nil {
		return skillPackageInfo{}, e
	}
	defer os.RemoveAll(tmp)
	cloneDir := filepath.Join(tmp, "repo")
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	args := []string{"clone", "--depth", "1", "--no-tags", "--single-branch", "--", repoURL, cloneDir}
	out, code, e := runHiddenOutput(cctx, "git", args, []string{"GIT_TERMINAL_PROMPT=0"}, tmp, 60*time.Second)
	if e != nil || code != 0 {
		return skillPackageInfo{}, fmt.Errorf("git clone 失败（exit=%d）：%s", code, limitRunes(strings.TrimSpace(out), 300))
	}
	revOut, code, e := runHiddenOutput(cctx, "git", []string{"-C", cloneDir, "rev-parse", "HEAD"}, nil, tmp, 15*time.Second)
	if e != nil || code != 0 {
		return skillPackageInfo{}, errors.New("无法读取 Git 提交 revision")
	}
	revision := strings.ToLower(strings.TrimSpace(revOut))
	revision = strings.Split(revision, "\n")[0]
	if !skillCommit.MatchString(revision) {
		return skillPackageInfo{}, errors.New("Git revision 格式无效")
	}
	srcDir := cloneDir
	if subdir != "" {
		srcDir = filepath.Join(cloneDir, filepath.FromSlash(subdir))
		absClone, _ := filepath.Abs(cloneDir)
		absSrc, _ := filepath.Abs(srcDir)
		if !strings.HasPrefix(absSrc+string(os.PathSeparator), absClone+string(os.PathSeparator)) {
			return skillPackageInfo{}, errors.New("subdirectory 超出仓库范围")
		}
		if fi, e := os.Lstat(srcDir); e != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return skillPackageInfo{}, errors.New("Git 仓库中找不到指定的 subdirectory")
		}
	}
	files, e := readSkillFolderFiles(srcDir)
	if e != nil {
		return skillPackageInfo{}, e
	}
	location := repoURL
	if subdir != "" {
		location += "::" + subdir
	}
	return skillPackageInfo{Kind: "git", Location: location, Revision: revision, Files: files}, nil
}

func splitSkillGitLocation(loc string) (repoURL, subdir string) {
	loc = strings.TrimSpace(loc)
	if i := strings.LastIndex(loc, "::"); i > 0 {
		return loc[:i], loc[i+2:]
	}
	return loc, ""
}

type skillUpdateRow struct {
	SkillID        string `json:"skill_id"`
	SourceKind     string `json:"source_kind"`
	SourceLocation string `json:"source_location"`
	Status         string `json:"status"` // updated | up_to_date | skipped | failed
	OldRevision    string `json:"old_revision,omitempty"`
	NewRevision    string `json:"new_revision,omitempty"`
	Message        string `json:"message"`
}

func (s *ecosystemService) actionSkillMarketInstall(raw json.RawMessage) (any, bool, error) {
	var in struct {
		MarketID string `json:"market_id"`
		ID       string `json:"id"`
		Query    string `json:"query"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.skills == nil {
		return nil, true, errors.New("skills store unavailable")
	}
	rawID := pickID(in.MarketID, in.ID)
	if rawID == "" {
		rawID = strings.TrimSpace(in.Query)
	}
	if rawID == "" {
		return nil, true, errors.New("market_id 必填：owner/repo/skill_id，或技能关键词")
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.skills.marketTimeoutValue())
	defer cancel()
	startedAt := time.Now()
	ledgerDir := filepath.Dir(s.path)
	ledgerCode := func(e error) string {
		if e == nil {
			return ""
		}
		msg := e.Error()
		switch {
		case strings.Contains(msg, "超时") || strings.Contains(msg, "已取消"):
			return "timeout"
		case strings.Contains(msg, "上限") || strings.Contains(msg, "超过"):
			return "too_large"
		case strings.Contains(msg, "必填") || strings.Contains(msg, "无效") || strings.Contains(msg, "不是 GitHub"):
			return "invalid_args"
		case strings.Contains(msg, "401") || strings.Contains(msg, "403") || strings.Contains(msg, "授权"):
			return "needs_auth"
		case strings.Contains(msg, "404") || strings.Contains(msg, "找不到"):
			return "not_found"
		default:
			return "skill_market_failed"
		}
	}
	dl, e := s.skills.downloadMarketSkill(ctx, rawID)
	if e != nil {
		code := ledgerCode(e)
		callLedgerRecord(ledgerDir, "skill_market", "skill_market", "", "skill_market_install", "skill_market_install",
			"failed", "failed", code, e.Error(), startedAt, time.Now(), false, code != "invalid_args", 1)
		return nil, true, e
	}
	callLedgerRecord(ledgerDir, "skill_market", "skill_market", "", "skill_market_install", "skill_market_install",
		"success", "success", "", "", startedAt, time.Now(), true, true, 1)
	info, e := s.skills.installSkillPackage(dl.Pkg)
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return nil, true, fmt.Errorf("同名技能已存在且来源不同，未覆盖：%s；下一步：先卸载同名技能再安装", dl.Pkg.Location)
		}
		return nil, true, fmt.Errorf("技能市场包已下载但安装失败：%v", e)
	}
	rep := skillInstallReport(info)
	rep["market_id"] = dl.MarketID
	rep["source"] = dl.Owner + "/" + dl.Repo
	rep["revision"] = dl.Pkg.Revision
	rep["skipped_scripts"] = dl.SkippedScripts
	rep["skipped_files"] = dl.SkippedFiles
	rep["message"] = "已从技能市场安装并落盘（不下载/不执行可执行脚本；脚本默认不启用）"
	if dl.SkippedScripts > 0 {
		rep["scripts_note"] = fmt.Sprintf("技能包中的 %d 个可执行脚本已跳过，未下载、未执行", dl.SkippedScripts)
	}
	return rep, true, nil
}

func (s *ecosystemService) actionUpdateAllSkills(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if len(strings.TrimSpace(string(raw))) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	if s.skills == nil {
		return nil, true, errors.New("skills store unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	rows, e := s.skills.list()
	if e != nil {
		return nil, true, errors.New("读取已安装技能列表失败：" + e.Error())
	}
	results := make([]skillUpdateRow, 0, len(rows))
	updated, upToDate, skipped, failed := 0, 0, 0, 0
	for _, row := range rows {
		r := skillUpdateRow{SkillID: row.ID, SourceKind: row.SourceKind, SourceLocation: row.SourceLocation, OldRevision: row.Revision}
		fail := func(msg string) {
			r.Status = "failed"
			r.Message = msg
			failed++
			results = append(results, r)
		}
		if ctx.Err() != nil {
			fail("更新超时或已取消：" + ctx.Err().Error())
			continue
		}
		switch row.SourceKind {
		case "git":
			urlPart, sub := splitSkillGitLocation(row.SourceLocation)
			pkg, ge := skillGitPackage(ctx, urlPart, sub)
			if ge != nil {
				fail("Git 更新失败：" + ge.Error())
				continue
			}
			name, _, ve := validateSkillManifestText(pkg.Files["SKILL.md"])
			if ve != nil {
				fail("远端 SKILL.md 校验失败：" + ve.Error())
				continue
			}
			if name != row.ID {
				fail(fmt.Sprintf("远端 SKILL.md 的 name=%q 与已安装技能 %q 不一致；为避免覆盖不同技能，未自动更新", name, row.ID))
				continue
			}
			if pkg.Revision == row.Revision {
				r.Status, r.Message = "up_to_date", "Git 提交未变化"
				upToDate++
				results = append(results, r)
				continue
			}
			pkg.Replace = true
			info, ie := s.skills.installSkillPackage(pkg)
			if ie != nil {
				fail("Git 新版本安装失败：" + ie.Error())
				continue
			}
			r.Status, r.NewRevision, r.Message = "updated", info.Revision, "Git 来源已重新拉取并原子更新"
			updated++
			results = append(results, r)
		case "market":
			startedAt := time.Now()
			ledgerDir := filepath.Dir(s.path)
			dl, me := s.skills.downloadMarketSkill(ctx, row.SourceLocation)
			if me != nil {
				code := "skill_market_failed"
				msg := me.Error()
				if strings.Contains(msg, "超时") || strings.Contains(msg, "已取消") {
					code = "timeout"
				} else if strings.Contains(msg, "上限") || strings.Contains(msg, "超过") {
					code = "too_large"
				} else if strings.Contains(msg, "401") || strings.Contains(msg, "403") || strings.Contains(msg, "授权") {
					code = "needs_auth"
				} else if strings.Contains(msg, "404") || strings.Contains(msg, "找不到") {
					code = "not_found"
				}
				callLedgerRecord(ledgerDir, "skill_market", "skill_market", "", "skill_market_update", row.ID,
					"failed", "failed", code, msg, startedAt, time.Now(), false, true, 1)
				fail("技能市场更新失败：" + me.Error())
				continue
			}
			callLedgerRecord(ledgerDir, "skill_market", "skill_market", "", "skill_market_update", row.ID,
				"success", "success", "", "", startedAt, time.Now(), true, true, 1)
			name, _, ve := validateSkillManifestText(dl.Pkg.Files["SKILL.md"])
			if ve != nil {
				fail("远端 SKILL.md 校验失败：" + ve.Error())
				continue
			}
			if name != row.ID {
				fail(fmt.Sprintf("远端 SKILL.md 的 name=%q 与已安装技能 %q 不一致，未自动更新", name, row.ID))
				continue
			}
			if dl.Pkg.Revision == row.Revision {
				r.Status, r.Message = "up_to_date", "市场包 SKILL.md 摘要未变化"
				upToDate++
				results = append(results, r)
				continue
			}
			dl.Pkg.Replace = true
			info, ie := s.skills.installSkillPackage(dl.Pkg)
			if ie != nil {
				fail("市场新版本安装失败：" + ie.Error())
				continue
			}
			r.Status, r.NewRevision, r.Message = "updated", info.Revision, "技能市场来源已重新下载并原子更新"
			updated++
			results = append(results, r)
		case "folder", "zip", "file", "":
			r.Status = "skipped"
			r.Message = "本地来源（" + row.SourceKind + "）没有远端更新源；请重新导入新版技能包"
			skipped++
			results = append(results, r)
		default:
			r.Status = "skipped"
			r.Message = "未知来源类型（" + row.SourceKind + "），不自动更新"
			skipped++
			results = append(results, r)
		}
	}
	resp := map[string]any{
		"ok": failed == 0, "checked": len(results), "updated": updated,
		"up_to_date": upToDate, "skipped": skipped, "failed": failed, "results": results,
	}
	if failed > 0 {
		resp["next_step"] = "查看 results 中 status=failed 的 message 后重试；未变化的技能不受影响"
	}
	if len(results) == 0 {
		resp["message"] = "当前没有已安装技能可更新"
	}
	return resp, true, nil
}
