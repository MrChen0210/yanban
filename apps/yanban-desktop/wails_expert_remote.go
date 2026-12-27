package main

// 在线专家下载/缓存（旧版 agency-agents-zh 远程专家源）：
//   - 专家 ID 格式沿用旧目录：agency-<department>-<sha256(相对路径)[:20]>；
//     下载时经 GitHub API 目录树按路径哈希定位真实 Markdown 文件，不伪造内容。
//   - 成功解析 frontmatter + 人设正文后写入 experts-state.json 的 cached_experts，
//     重启保持；delete_expert_cache 真删除并清理置顶/使用统计。
//   - 网络不可达、仓库/文件不存在、ID 无效时明确报错与下一步，不假成功。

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
	"strings"
	"time"
	"unicode/utf8"
)

var agencyDepartmentNames = map[string]string{
	"academic": "学术", "company": "企业", "design": "设计", "engineering": "工程",
	"finance": "财务", "game-development": "游戏开发", "gis": "地理信息", "healthcare": "医疗健康",
	"hr": "人力资源", "legal": "法律", "marketing": "营销", "paid-media": "付费媒体",
	"product": "产品", "project-management": "项目管理", "research": "研究", "sales": "销售",
	"security": "安全", "spatial-computing": "空间计算", "specialized": "专项", "supply-chain": "供应链",
	"support": "支持", "testing": "测试",
}

func (s *expertStore) httpClientValue() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (s *expertStore) agencyAPIBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.agencyAPIBase), "/"); v != "" {
		return v
	}
	return "https://api.github.com"
}

func (s *expertStore) agencyRawBaseValue() string {
	if v := strings.TrimRight(strings.TrimSpace(s.agencyRawBase), "/"); v != "" {
		return v
	}
	return "https://raw.githubusercontent.com/MrChen0210/agency-agents-zh"
}

func (s *expertStore) agencyRepoValue() string {
	if v := strings.TrimSpace(s.agencyRepo); v != "" {
		return v
	}
	return "MrChen0210/agency-agents-zh"
}

func parseAgencyExpertID(id string) (dept, hash string, ok bool) {
	id = strings.TrimSpace(id)
	if !strings.HasPrefix(id, "agency-") || len(id) <= len("agency-")+21 {
		return "", "", false
	}
	hash = id[len(id)-20:]
	dept = id[len("agency-") : len(id)-21]
	if _, known := agencyDepartmentNames[dept]; !known {
		return "", "", false
	}
	for _, r := range hash {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return "", "", false
		}
	}
	return dept, hash, true
}

func expertPathHash(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(sum[:])[:20]
}

func agencyGetJSON(ctx context.Context, c *http.Client, rawURL string, dst any) (int, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if e != nil {
		return 0, e
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "yanban-desktop-expert")
	resp, e := c.Do(req)
	if e != nil {
		return 0, e
	}
	defer resp.Body.Close()
	body, e := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if e != nil {
		return resp.StatusCode, e
	}
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil
	}
	if json.Unmarshal(body, dst) != nil {
		return resp.StatusCode, errors.New("JSON 响应无法解析")
	}
	return resp.StatusCode, nil
}

func (s *expertStore) fetchAgencyFile(ctx context.Context, repo, branch, relPath string) ([]byte, error) {
	rawURL := s.agencyRawBaseValue() + "/" + strings.TrimPrefix(repo, "/") + "/" + url.PathEscape(branch) + "/" + skillMarketEscapePath(relPath)
	var last string
	for attempt := 0; attempt < 3; attempt++ {
		req, e := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
		if e != nil {
			return nil, e
		}
		req.Header.Set("User-Agent", "yanban-desktop-expert")
		resp, e := s.httpClientValue().Do(req)
		if e == nil {
			body, re := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
			_ = resp.Body.Close()
			if re == nil && resp.StatusCode == 200 && len(body) > 0 && len(body) <= 64*1024 {
				return body, nil
			}
			if re != nil {
				last = re.Error()
			} else {
				last = fmt.Sprintf("HTTP %d", resp.StatusCode)
				if resp.StatusCode == 404 {
					break
				}
			}
		} else {
			last = e.Error()
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				last = ctx.Err().Error()
				attempt = 2
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	// Fallback: Contents API base64
	apiURL := s.agencyAPIBaseValue() + "/repos/" + repo + "/contents/" + skillMarketEscapePath(relPath) + "?ref=" + url.QueryEscape(branch)
	var content struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		Size     int    `json:"size"`
	}
	status, e := agencyGetJSON(ctx, s.httpClientValue(), apiURL, &content)
	if e == nil && status == 200 && content.Encoding == "base64" && content.Size <= 64*1024 {
		decoded, de := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(content.Content), ""))
		if de == nil && len(decoded) > 0 && len(decoded) <= 64*1024 {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("下载 %s 失败（%s；Contents API status=%d）", relPath, last, status)
}

func convertAgencyExpertMarkdown(relative string, data []byte, revision string) (expertDef, error) {
	if len(data) == 0 || len(data) > 64*1024 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return expertDef{}, errors.New("远程专家文件为空、不是合法 UTF-8 或超过 64KiB")
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return expertDef{}, errors.New("远程专家 Markdown 缺少 frontmatter")
	}
	rest := strings.TrimPrefix(text, "---\n")
	header, body, ok := strings.Cut(rest, "\n---\n")
	if !ok || strings.TrimSpace(body) == "" {
		return expertDef{}, errors.New("远程专家 Markdown frontmatter 不完整或正文为空")
	}
	fields := map[string]string{}
	for _, line := range strings.Split(header, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		switch k {
		case "name", "description", "emoji", "color":
			fields[k] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	name := fields["name"]
	if name == "" {
		return expertDef{}, errors.New("远程专家 Markdown 缺少 frontmatter.name")
	}
	desc := fields["description"]
	if desc == "" {
		desc = "来自 agency-agents-zh 的远程专家"
	}
	parts := strings.Split(relative, "/")
	if len(parts) < 2 || parts[0] == "" {
		return expertDef{}, errors.New("远程专家文件路径无效")
	}
	deptName := agencyDepartmentNames[parts[0]]
	if deptName == "" {
		deptName = parts[0]
	}
	avatar := []rune(strings.TrimSpace(name))
	avatarText := "专"
	if len(avatar) > 0 {
		avatarText = string(avatar[0])
	}
	color := strings.TrimSpace(fields["color"])
	if color == "" || !strings.HasPrefix(color, "#") {
		color = "#2563eb"
	}
	return expertDef{
		ID:             "", // filled by caller
		Name:           name,
		Department:     deptName,
		Description:    desc,
		AvatarText:     avatarText,
		AvatarColor:    color,
		Deliverables:   []string{"按远程专家人设完成任务，并给出可核查依据与限制"},
		Persona:        strings.TrimSpace(body),
		Remote:         true,
		SourceURL:      "https://github.com/" + "MrChen0210/agency-agents-zh",
		SourcePath:     relative,
		SourceRevision: revision,
	}, nil
}

func (s *expertStore) fetchRemoteExpert(ctx context.Context, id string) (expertDef, error) {
	dept, hash, ok := parseAgencyExpertID(id)
	if !ok {
		return expertDef{}, errors.New("expert_id 无效：远程专家 ID 需为 agency-<部门>-<20位路径哈希>（如 agency-academic-2567ea987d1cf0bbd224），可在专家目录中查看")
	}
	repo := s.agencyRepoValue()
	apiBase := s.agencyAPIBaseValue()
	client := s.httpClientValue()
	var meta struct {
		DefaultBranch string `json:"default_branch"`
		FullName      string `json:"full_name"`
	}
	status, e := agencyGetJSON(ctx, client, apiBase+"/repos/"+repo, &meta)
	if e != nil {
		return expertDef{}, fmt.Errorf("远程专家源不可达：GitHub 仓库 %s 请求失败（%v）；下一步：检查网络/代理或稍后重试", repo, e)
	}
	if status != 200 {
		next := "确认远程专家仓库可访问"
		if status == 401 || status == 403 {
			next = "仓库访问受限或触发 GitHub 限流：稍后重试或配置网络后重试"
		}
		return expertDef{}, fmt.Errorf("远程专家源不可达：GitHub 仓库 %s 返回 HTTP %d；下一步：%s", repo, status, next)
	}
	branch := strings.TrimSpace(meta.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	var tree struct {
		SHA  string `json:"sha"`
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	status, e = agencyGetJSON(ctx, client, apiBase+"/repos/"+repo+"/git/trees/"+url.PathEscape(branch)+"?recursive=1", &tree)
	if e != nil {
		return expertDef{}, fmt.Errorf("远程专家源不可达：GitHub 仓库 %s 目录树请求失败（%v）；下一步：检查网络后重试", repo, e)
	}
	if status != 200 || len(tree.Tree) == 0 {
		return expertDef{}, fmt.Errorf("远程专家源不可达：GitHub 仓库 %s 目录树返回 HTTP %d；下一步：稍后重试", repo, status)
	}
	relPath := ""
	for _, it := range tree.Tree {
		if it.Type != "blob" || !strings.HasPrefix(it.Path, dept+"/") || !strings.HasSuffix(it.Path, ".md") {
			continue
		}
		if expertPathHash(it.Path) == hash {
			relPath = it.Path
			break
		}
	}
	if relPath == "" {
		return expertDef{}, fmt.Errorf("远程专家目录中找不到专家 ID %s（部门 %s）；下一步：刷新专家目录确认 ID，或检查远程仓库版本", id, dept)
	}
	data, e := s.fetchAgencyFile(ctx, repo, branch, relPath)
	if e != nil {
		return expertDef{}, fmt.Errorf("远程专家源不可达：%v；下一步：检查网络/代理后重试", e)
	}
	rev := strings.TrimSpace(tree.SHA)
	if rev == "" {
		rev = branch
	}
	def, e := convertAgencyExpertMarkdown(relPath, data, rev)
	if e != nil {
		return expertDef{}, fmt.Errorf("远程专家解析失败：%v；未写入缓存", e)
	}
	def.ID = id
	def.SourceURL = "https://github.com/" + repo
	return def, nil
}

func (s *ecosystemService) actionDownloadExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.ExpertID, in.ID)
	if id == "" {
		return nil, true, errors.New("expert_id 必填")
	}
	if _, ok := expertByID(id); ok {
		return map[string]any{"expert_id": id, "downloaded": false, "cached": false, "message": "内置专家已随应用提供，无需在线下载"}, true, nil
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	s.experts.mu.Lock()
	st, e := s.experts.read()
	if e != nil {
		s.experts.mu.Unlock()
		return nil, true, errors.New("专家状态读取失败：" + e.Error())
	}
	if _, ok := st.CustomExperts[id]; ok {
		s.experts.mu.Unlock()
		return map[string]any{"expert_id": id, "downloaded": false, "cached": true, "custom": true, "message": "自定义专家已保存在本机，无需在线下载"}, true, nil
	}
	if def, ok := st.CachedExperts[id]; ok {
		s.experts.mu.Unlock()
		return map[string]any{"expert_id": id, "downloaded": false, "cached": true, "expert": def, "message": "远程专家已在本地缓存，可离线选择/调用；如需重新下载可先 delete_expert_cache"}, true, nil
	}
	s.experts.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	def, e := s.experts.fetchRemoteExpert(ctx, id)
	if e != nil {
		return nil, true, e
	}
	s.experts.mu.Lock()
	defer s.experts.mu.Unlock()
	st, e = s.experts.read()
	if e != nil {
		return nil, true, errors.New("专家状态读取失败：" + e.Error())
	}
	st.CachedExperts[id] = def
	if e = s.experts.write(st); e != nil {
		return nil, true, errors.New("远程专家缓存写入失败：" + e.Error())
	}
	return map[string]any{
		"expert_id": id, "downloaded": true, "cached": true, "expert": def,
		"source":  map[string]any{"repo": "MrChen0210/agency-agents-zh", "path": def.SourcePath, "revision": def.SourceRevision},
		"message": "远程专家已下载并缓存到本机（来源已标注），重启后仍可选择/召唤",
	}, true, nil
}

func (s *ecosystemService) actionDeleteExpertCache(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.ExpertID, in.ID)
	if id == "" {
		return nil, true, errors.New("expert_id 必填")
	}
	if _, ok := expertByID(id); ok {
		return nil, true, errors.New("内置专家不是远程缓存，不能删除缓存")
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	s.experts.mu.Lock()
	defer s.experts.mu.Unlock()
	st, e := s.experts.read()
	if e != nil {
		return nil, true, errors.New("专家状态读取失败：" + e.Error())
	}
	if _, ok := st.CustomExperts[id]; ok {
		return nil, true, errors.New("该 ID 是自定义专家，不是远程缓存；请使用 delete_expert 删除自定义专家")
	}
	if _, ok := st.CachedExperts[id]; !ok {
		return nil, true, errors.New("远程专家缓存不存在：" + id)
	}
	delete(st.CachedExperts, id)
	delete(st.Pinned, id)
	delete(st.LastUsed, id)
	delete(st.UseCount, id)
	if e = s.experts.write(st); e != nil {
		return nil, true, errors.New("专家缓存删除落盘失败：" + e.Error())
	}
	selectionCleared := false
	s.mu.Lock()
	if est, le := s.loadStateLocked(); le == nil && est.Selection.ExpertID == id {
		est.Selection.ExpertID = "general"
		if s.saveStateLocked(est) == nil {
			selectionCleared = true
		}
	}
	s.mu.Unlock()
	return map[string]any{"expert_id": id, "deleted": true, "cached": false, "selection_cleared": selectionCleared, "message": "已删除本机远程专家缓存并清理置顶/使用统计"}, true, nil
}
