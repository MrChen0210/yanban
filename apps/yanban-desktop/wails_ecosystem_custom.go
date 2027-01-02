package main

// 第三批补齐的未迁移 action：自定义专家/专家团、技能本地/压缩包/Git 导入、
// 文档生成/读取/编辑。所有写入都落盘（experts-state.json / skills 安装目录），
// 重启保持；所有读取/执行都基于真实文件或真实 git 进程，不返回假成功。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxExpertMarkdownBytes = 64 << 10

var customExpertIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)
var avatarColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

const expertSampleMarkdown = `---
id: "custom-origin-chart-engineer"
name: "Origin 图表工程师"
description: "把实验数据整理成可直接投稿的 Origin 图（示例导入模板）"
department: "科研绘图"
avatar_text: "O"
avatar_color: "#7c3aed"
deliverables: ["可直接投稿的 Origin 图", "绘图步骤与参数清单"]
---
你是 Origin 科研绘图工程师。先核对数据列、单位与分组，再给出图层、坐标轴、字号与导出分辨率的具体步骤，不编造数据。
`

func randomHexBytes(n int) string {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

func trimRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func normalizeCustomExpert(def expertDef) (expertDef, error) {
	def.ID = strings.TrimSpace(def.ID)
	def.Name = trimRunes(def.Name, 120)
	def.Department = trimRunes(def.Department, 80)
	def.Description = trimRunes(def.Description, 2000)
	def.AvatarText = trimRunes(def.AvatarText, 4)
	def.AvatarColor = strings.TrimSpace(def.AvatarColor)
	def.Persona = strings.TrimSpace(def.Persona)
	if def.Name == "" {
		return def, errors.New("专家名称 name 不能为空")
	}
	if def.Persona == "" {
		return def, errors.New("专家人设 Persona（系统提示）不能为空")
	}
	if utf8.RuneCountInString(def.Persona) > 16000 {
		return def, errors.New("专家人设超过 16000 字符上限")
	}
	if def.Department == "" {
		def.Department = "自定义"
	}
	if def.AvatarText == "" {
		def.AvatarText = string([]rune(def.Name)[0])
	}
	if !avatarColorRe.MatchString(def.AvatarColor) {
		def.AvatarColor = "#2563eb"
	}
	if len(def.Deliverables) > 20 {
		return def, errors.New("期望交付物最多 20 条")
	}
	ds := make([]string, 0, len(def.Deliverables))
	for _, d := range def.Deliverables {
		d = trimRunes(d, 200)
		if d != "" {
			ds = append(ds, d)
		}
	}
	def.Deliverables = ds
	if def.ID == "" {
		slug := strings.ToLower(def.Name)
		var b strings.Builder
		for _, r := range slug {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else if r == ' ' || r == '-' || r == '_' {
				b.WriteByte('-')
			}
			if b.Len() >= 32 {
				break
			}
		}
		slug = strings.Trim(b.String(), "-")
		if slug == "" {
			slug = "expert-" + randomHexBytes(4)
		}
		def.ID = "custom-" + slug
	}
	if !customExpertIDRe.MatchString(def.ID) {
		return def, errors.New("专家 id 不合法（字母数字开头，允许 . _ -，最长 80）")
	}
	if _, ok := expertByID(def.ID); ok {
		return def, errors.New("专家 id 与内置专家冲突，不能覆盖内置专家：" + def.ID)
	}
	return def, nil
}

func exportExpertMarkdown(def expertDef) string {
	js := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	arr := func(v []string) string {
		if v == nil {
			v = []string{}
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", js(def.ID))
	fmt.Fprintf(&b, "name: %s\n", js(def.Name))
	fmt.Fprintf(&b, "description: %s\n", js(def.Description))
	fmt.Fprintf(&b, "department: %s\n", js(def.Department))
	fmt.Fprintf(&b, "avatar_text: %s\n", js(def.AvatarText))
	fmt.Fprintf(&b, "avatar_color: %s\n", js(def.AvatarColor))
	fmt.Fprintf(&b, "deliverables: %s\n", arr(def.Deliverables))
	b.WriteString("---\n")
	b.WriteString(def.Persona)
	b.WriteString("\n")
	return b.String()
}

func scalarOrJSON(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if strings.HasPrefix(v, `"`) {
		var s string
		if json.Unmarshal([]byte(v), &s) != nil {
			return "", errors.New("frontmatter 引号字符串无效")
		}
		return s, nil
	}
	if strings.HasPrefix(v, "'") && strings.HasSuffix(v, "'") && len(v) >= 2 {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'"), nil
	}
	if strings.HasPrefix(v, "[") {
		var arr []string
		if json.Unmarshal([]byte(v), &arr) != nil {
			return "", errors.New("frontmatter 列表需为 JSON 字符串数组或缩进 - 列表")
		}
	}
	if strings.HasPrefix(v, "!") || strings.HasPrefix(v, "&") || strings.HasPrefix(v, "*") || strings.HasPrefix(v, "{") || strings.HasPrefix(v, "[") || strings.HasPrefix(v, "|") || strings.HasPrefix(v, ">") {
		return "", errors.New("frontmatter 不支持 YAML 标签/锚点/复杂值")
	}
	return v, nil
}

func parseExpertMarkdown(filename string, data []byte) (expertDef, error) {
	if filename != "" && !strings.HasSuffix(strings.ToLower(filename), ".md") {
		return expertDef{}, errors.New("仅支持 .md 专家文件")
	}
	if len(data) == 0 || len(data) > maxExpertMarkdownBytes || !utf8.Valid(data) {
		return expertDef{}, errors.New("专家文件为空、非 UTF-8 或超过 64KB 上限")
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	if !strings.HasPrefix(text, "---\n") {
		return expertDef{}, errors.New("专家文件缺少开头 --- frontmatter")
	}
	block, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if !ok {
		return expertDef{}, errors.New("专家文件缺少 frontmatter 结束 ---")
	}
	allowed := map[string]bool{
		"id": true, "name": true, "description": true, "version": true, "tags": true,
		"default_skills": true, "default_connectors": true, "example_questions": true,
		"emoji": true, "color": true, "department": true, "avatar_text": true, "avatar_color": true,
		"deliverables": true, "persona": true, "source": true,
	}
	fields := map[string]string{}
	lists := map[string][]string{}
	listKey := ""
	for _, rawLine := range strings.Split(block, "\n") {
		line := strings.TrimRight(rawLine, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			trim := strings.TrimSpace(line)
			if listKey == "" || !strings.HasPrefix(trim, "- ") {
				return expertDef{}, errors.New("frontmatter 不支持嵌套对象或多行标量；系统提示请放正文")
			}
			val, e := scalarOrJSON(strings.TrimSpace(strings.TrimPrefix(trim, "- ")))
			if e != nil {
				return expertDef{}, e
			}
			lists[listKey] = append(lists[listKey], val)
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			return expertDef{}, errors.New("frontmatter 字段应为 key: value")
		}
		key = strings.TrimSpace(key)
		if !allowed[key] {
			return expertDef{}, errors.New("frontmatter 含未知字段：" + key)
		}
		if _, dup := fields[key]; dup {
			return expertDef{}, errors.New("frontmatter 重复字段：" + key)
		}
		val = strings.TrimSpace(val)
		if key == "source" {
			// legacy export source object: ignore for local import, must be valid JSON object if present
			var obj map[string]any
			if json.Unmarshal([]byte(val), &obj) != nil {
				return expertDef{}, errors.New("source 字段需为 JSON 对象")
			}
			fields[key] = ""
			listKey = ""
			continue
		}
		if val == "" {
			fields[key] = ""
			listKey = key
			continue
		}
		if strings.HasPrefix(val, "[") {
			var arr []string
			if json.Unmarshal([]byte(val), &arr) != nil {
				return expertDef{}, errors.New("frontmatter 列表格式无效：" + key)
			}
			lists[key] = arr
			fields[key] = val
			listKey = ""
			continue
		}
		s, e := scalarOrJSON(val)
		if e != nil {
			return expertDef{}, e
		}
		fields[key] = s
		listKey = ""
	}
	def := expertDef{
		ID:           fields["id"],
		Name:         fields["name"],
		Department:   fields["department"],
		Description:  fields["description"],
		AvatarText:   fields["avatar_text"],
		AvatarColor:  fields["avatar_color"],
		Deliverables: append([]string{}, lists["deliverables"]...),
		Persona:      strings.TrimSpace(body),
	}
	if def.AvatarText == "" {
		def.AvatarText = fields["emoji"]
	}
	if def.AvatarColor == "" {
		def.AvatarColor = fields["color"]
	}
	if def.Description == "" {
		def.Description = fields["description"]
	}
	if def.Persona == "" {
		def.Persona = strings.TrimSpace(fields["persona"])
	}
	if def.ID == "" && filename != "" {
		base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
		slug := strings.ToLower(base)
		var b strings.Builder
		for _, r := range slug {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else if r == ' ' || r == '-' || r == '_' {
				b.WriteByte('-')
			}
		}
		slug = strings.Trim(b.String(), "-")
		if slug != "" {
			def.ID = "custom-" + slug
		}
	}
	return normalizeCustomExpert(def)
}

func (s *expertStore) saveCustomExpert(def expertDef) (expertView, expertState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return expertView{}, st, e
	}
	norm, e := normalizeCustomExpert(def)
	if e != nil {
		return expertView{}, st, e
	}
	if len(st.CustomExperts) >= 200 {
		if _, exists := st.CustomExperts[norm.ID]; !exists {
			return expertView{}, st, errors.New("自定义专家数量已达上限 200")
		}
	}
	st.CustomExperts[norm.ID] = norm
	if e := s.write(st); e != nil {
		return expertView{}, st, errors.New("保存自定义专家失败：" + e.Error())
	}
	_, pinned := st.Pinned[norm.ID]
	return expertView{expertDef: norm, Pinned: pinned, LastUsedAt: st.LastUsed[norm.ID], UseCount: st.UseCount[norm.ID], Builtin: false, Custom: true}, st, nil
}

func (s *expertStore) deleteCustomExpert(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("expert_id 不能为空")
	}
	if _, ok := expertByID(id); ok {
		return errors.New("内置专家不能删除")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return e
	}
	if _, ok := st.CustomExperts[id]; !ok {
		return os.ErrNotExist
	}
	delete(st.CustomExperts, id)
	delete(st.Pinned, id)
	delete(st.LastUsed, id)
	delete(st.UseCount, id)
	if e := s.write(st); e != nil {
		return errors.New("保存专家状态失败：" + e.Error())
	}
	return nil
}

func normalizeCustomTeam(st expertState, team expertTeam) (expertTeam, error) {
	team.ID = strings.TrimSpace(team.ID)
	team.Name = trimRunes(team.Name, 120)
	team.Description = trimRunes(team.Description, 2000)
	if team.Name == "" {
		return team, errors.New("专家团名称 name 不能为空")
	}
	if team.ID == "" {
		team.ID = "custom-team-" + randomHexBytes(4)
	}
	if !customExpertIDRe.MatchString(team.ID) {
		return team, errors.New("专家团 id 不合法（字母数字开头，允许 . _ -，最长 80）")
	}
	if _, ok := expertTeamByID(team.ID); ok {
		return team, errors.New("专家团 id 与内置专家团冲突，不能覆盖：" + team.ID)
	}
	if team.AvatarText == "" {
		team.AvatarText = string([]rune(team.Name)[0])
	}
	team.AvatarText = trimRunes(team.AvatarText, 4)
	if !avatarColorRe.MatchString(team.AvatarColor) {
		team.AvatarColor = "#2563eb"
	}
	if len(team.Members) == 0 {
		return team, errors.New("专家团至少需要 1 名成员")
	}
	if len(team.Members) > 16 {
		return team, errors.New("专家团最多 16 名成员")
	}
	seen := map[string]bool{}
	members := make([]expertTeamMember, 0, len(team.Members))
	for _, m := range team.Members {
		m.ExpertID = strings.TrimSpace(m.ExpertID)
		m.Role = trimRunes(m.Role, 120)
		if _, ok := expertInState(st, m.ExpertID); !ok {
			return team, fmt.Errorf("专家团成员不存在：%s", m.ExpertID)
		}
		if seen[m.ExpertID] {
			return team, fmt.Errorf("专家团成员重复：%s", m.ExpertID)
		}
		seen[m.ExpertID] = true
		if m.Role == "" {
			m.Role = "成员"
		}
		members = append(members, m)
	}
	team.Members = members
	var ds []string
	for _, d := range team.Deliverables {
		if d = trimRunes(d, 200); d != "" {
			ds = append(ds, d)
		}
	}
	if len(ds) > 20 {
		return team, errors.New("专家团期望交付物最多 20 条")
	}
	team.Deliverables = ds
	team.Builtin, team.Custom = false, true
	return team, nil
}

func (s *expertStore) saveCustomTeam(team expertTeam) (expertTeam, expertState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return team, st, e
	}
	norm, e := normalizeCustomTeam(st, team)
	if e != nil {
		return team, st, e
	}
	if len(st.CustomTeams) >= 100 {
		if _, exists := st.CustomTeams[norm.ID]; !exists {
			return team, st, errors.New("自定义专家团数量已达上限 100")
		}
	}
	st.CustomTeams[norm.ID] = norm
	if e := s.write(st); e != nil {
		return team, st, errors.New("保存专家团失败：" + e.Error())
	}
	return norm, st, nil
}

func (s *expertStore) deleteCustomTeam(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("team_id 不能为空")
	}
	if _, ok := expertTeamByID(id); ok {
		return errors.New("内置专家团不能删除")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return e
	}
	if _, ok := st.CustomTeams[id]; !ok {
		return os.ErrNotExist
	}
	delete(st.CustomTeams, id)
	if e := s.write(st); e != nil {
		return errors.New("保存专家团状态失败：" + e.Error())
	}
	return nil
}

func (s *expertStore) lookupExpert(id string) (expertDef, bool, error) {
	if def, ok := expertByID(id); ok {
		return def, true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return expertDef{}, false, e
	}
	def, ok := st.CustomExperts[id]
	if ok {
		return def, true, nil
	}
	def, ok = st.CachedExperts[id]
	return def, ok, nil
}

func (s *expertStore) lookupTeam(id string) (expertTeam, bool, error) {
	if t, ok := expertTeamByID(id); ok {
		return t, true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return expertTeam{}, false, e
	}
	t, ok := st.CustomTeams[id]
	return t, ok, nil
}

func (s *ecosystemService) resolveExpertDef(id string) (expertDef, bool, error) {
	if s.experts == nil {
		def, ok := expertByID(id)
		return def, ok, nil
	}
	return s.experts.lookupExpert(id)
}

func (s *ecosystemService) resolveTeamDef(id string) (expertTeam, bool, error) {
	if s.experts == nil {
		t, ok := expertTeamByID(id)
		return t, ok, nil
	}
	return s.experts.lookupTeam(id)
}

// ---------------- ecosystem action handlers ----------------

func (s *ecosystemService) actionExpertSample(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	return map[string]any{"filename": "expert-sample.md", "content": expertSampleMarkdown, "format": "markdown"}, true, nil
}

func readBoundedDocumentPath(p string, max int) ([]byte, string, error) {
	p = strings.TrimSpace(p)
	if p == "" || len(p) > 1024 || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 }) >= 0 {
		return nil, "", errors.New("路径不合法")
	}
	st, e := os.Lstat(p)
	if e != nil {
		return nil, "", errors.New("无法读取文件：" + e.Error())
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return nil, "", errors.New("仅支持读取普通文件（不支持符号链接/目录）")
	}
	if st.Size() > int64(max) {
		return nil, "", errors.New("文件超过大小上限")
	}
	raw, e := os.ReadFile(p)
	if e != nil || len(raw) > max {
		return nil, "", errors.New("读取文件失败或超过上限")
	}
	return raw, filepath.Base(p), nil
}

func resolveLocalExpertPath(directory, filePath string) (string, error) {
	fp := strings.TrimSpace(filePath)
	dir := strings.TrimSpace(directory)
	if fp != "" {
		if !filepath.IsAbs(fp) && dir != "" {
			fp = filepath.Join(dir, fp)
		}
		return fp, nil
	}
	if dir == "" {
		return "", errors.New("directory 或 path 必填")
	}
	st, e := os.Lstat(dir)
	if e != nil {
		return "", errors.New("无法读取目录：" + e.Error())
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("不允许符号链接目录")
	}
	if st.Mode().IsRegular() {
		return dir, nil
	}
	if !st.IsDir() {
		return "", errors.New("不是文件或目录")
	}
	for _, name := range []string{"expert.md", "EXPERT.md", "expert.json"} {
		p := filepath.Join(dir, name)
		if fi, e := os.Lstat(p); e == nil && fi.Mode().IsRegular() {
			if strings.HasSuffix(strings.ToLower(name), ".json") {
				return "", errors.New("本地专家目录包含 expert.json：当前仅支持 Markdown 专家包（expert.md）")
			}
			return p, nil
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return "", e
	}
	var mds []string
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
			mds = append(mds, filepath.Join(dir, ent.Name()))
		}
	}
	if len(mds) == 1 {
		return mds[0], nil
	}
	return "", errors.New("目录内未找到唯一的 expert.md 或 Markdown 专家文件")
}

func (s *ecosystemService) actionScanLocalExperts(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Root string `json:"root"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	root := strings.TrimSpace(in.Root)
	if len(root) > 1024 {
		return nil, true, errors.New("root 路径过长")
	}
	roots := []string{}
	effectiveRoot := root
	if root == "" {
		// 未指定目录时自动定位本机 WorkBuddy 专家插件目录（可读则返回 workbuddy 列表）。
		roots = defaultWorkBuddyExpertRoots()
		if len(roots) > 0 {
			effectiveRoot = roots[0]
		}
	} else {
		st, e := os.Lstat(root)
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, true, errors.New("root 不存在或不是普通目录")
		}
		roots = []string{root}
	}
	entries := []map[string]any{}
	add := func(p, name string) {
		if len(entries) >= 200 {
			return
		}
		if st, e := os.Lstat(p); e != nil || !st.Mode().IsRegular() || st.Size() > maxExpertMarkdownBytes {
			return
		}
		raw, e := os.ReadFile(p)
		item := map[string]any{"path": p}
		if e != nil {
			item["valid"] = false
			item["error"] = "读取失败"
			entries = append(entries, item)
			return
		}
		def, e := parseExpertMarkdown(name, raw)
		if e != nil {
			item["valid"] = false
			item["error"] = e.Error()
		} else {
			item["valid"] = true
			item["id"] = def.ID
			item["name"] = def.Name
			item["department"] = def.Department
			item["description"] = def.Description
		}
		entries = append(entries, item)
	}
	for _, scanRoot := range roots {
		top, e := os.ReadDir(scanRoot)
		if e != nil {
			continue
		}
		for _, ent := range top {
			if len(entries) >= 200 {
				break
			}
			p := filepath.Join(scanRoot, ent.Name())
			if ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			if ent.IsDir() {
				sub, e := os.ReadDir(p)
				if e != nil {
					continue
				}
				for _, se := range sub {
					if len(entries) >= 200 {
						break
					}
					if se.Type()&os.ModeSymlink != 0 || se.IsDir() {
						continue
					}
					if strings.HasSuffix(strings.ToLower(se.Name()), ".md") {
						add(filepath.Join(p, se.Name()), se.Name())
					}
				}
			} else if strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
				add(p, ent.Name())
			}
		}
	}
	out := map[string]any{"root": effectiveRoot, "entries": entries, "count": len(entries), "truncated": len(entries) >= 200}
	// WorkBuddy 插件包（plugin.json + agents/*.md + skills/*/SKILL.md）：供「从 WorkBuddy 导入」直接列出。
	if wbItems := scanWorkBuddyExpertPlugins(roots, wbMaxPlugins); len(wbItems) > 0 {
		out["workbuddy"] = wbItems
		out["workbuddy_count"] = len(wbItems)
	}
	return out, true, nil
}

func (s *ecosystemService) actionPreviewLocalExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Directory string `json:"directory"`
		Path      string `json:"path"`
		Persona   string `json:"persona"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	p, e := resolveLocalExpertPath(in.Directory, in.Path)
	if e != nil {
		return nil, true, e
	}
	rawBytes, name, e := readBoundedDocumentPath(p, maxExpertMarkdownBytes)
	if e != nil {
		return nil, true, e
	}
	def, e := parseExpertMarkdown(name, rawBytes)
	if e != nil {
		return nil, true, e
	}
	if strings.TrimSpace(in.Persona) != "" {
		override := expertDef{ID: def.ID, Name: def.Name, Department: def.Department, Description: def.Description,
			AvatarText: def.AvatarText, AvatarColor: def.AvatarColor, Deliverables: def.Deliverables, Persona: strings.TrimSpace(in.Persona)}
		def, e = normalizeCustomExpert(override)
		if e != nil {
			return nil, true, e
		}
	}
	sum := sha256.Sum256(rawBytes)
	return map[string]any{"path": p, "sha256": hex.EncodeToString(sum[:]), "expert": def}, true, nil
}

func (s *ecosystemService) actionImportLocalExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Directory string `json:"directory"`
		Path      string `json:"path"`
		Persona   string `json:"persona"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	p, e := resolveLocalExpertPath(in.Directory, in.Path)
	if e != nil {
		return nil, true, e
	}
	rawBytes, name, e := readBoundedDocumentPath(p, maxExpertMarkdownBytes)
	if e != nil {
		return nil, true, e
	}
	def, e := parseExpertMarkdown(name, rawBytes)
	if e != nil {
		return nil, true, e
	}
	if strings.TrimSpace(in.Persona) != "" {
		def.Persona = strings.TrimSpace(in.Persona)
	}
	// 本地导入若 id 已存在（自定义）则覆盖同一自定义专家；内置 id 拒绝
	view, _, e := s.experts.saveCustomExpert(def)
	if e != nil {
		return nil, true, e
	}
	sum := sha256.Sum256(rawBytes)
	return map[string]any{"ok": true, "expert": view, "path": p, "sha256": hex.EncodeToString(sum[:]), "message": "本地专家已导入并落盘"}, true, nil
}

func (s *ecosystemService) actionImportExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Filename string `json:"filename"`
		Bytes    string `json:"bytes"`
		Content  string `json:"content"`
		Text     string `json:"text"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	filename := strings.TrimSpace(in.Filename)
	if filename == "" {
		filename = "expert.md"
	}
	if len(filename) > 240 || strings.ContainsAny(filename, `/\`) || strings.IndexFunc(filename, func(r rune) bool { return r < 0x20 }) >= 0 {
		return nil, true, errors.New("filename 不合法（仅文件名，不含路径）")
	}
	var rawBytes []byte
	if strings.TrimSpace(in.Content) != "" || strings.TrimSpace(in.Text) != "" {
		if in.Content != "" {
			rawBytes = []byte(in.Content)
		} else {
			rawBytes = []byte(in.Text)
		}
	} else if strings.TrimSpace(in.Bytes) != "" {
		b, e := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Bytes))
		if e != nil || len(b) > maxExpertMarkdownBytes {
			return nil, true, errors.New("bytes 不是合法 base64 或超过 64KB 上限")
		}
		rawBytes = b
	} else {
		return nil, true, errors.New("content 或 bytes 必填")
	}
	def, e := parseExpertMarkdown(filename, rawBytes)
	if e != nil {
		return nil, true, e
	}
	// 导入时若自定义 id 已存在，自动加后缀避免静默覆盖
	if _, ok, _ := s.experts.lookupExpert(def.ID); ok {
		if _, builtin := expertByID(def.ID); builtin {
			return nil, true, errors.New("专家 id 与内置专家冲突：" + def.ID)
		}
		base := def.ID
		for i := 2; i < 100; i++ {
			cand := fmt.Sprintf("%s-%d", base, i)
			if _, exists, _ := s.experts.lookupExpert(cand); !exists {
				def.ID = cand
				break
			}
		}
	}
	view, _, e := s.experts.saveCustomExpert(def)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "expert": view, "message": "专家文件已导入并落盘"}, true, nil
}

func (s *ecosystemService) actionImportExpertPath(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	rawBytes, name, e := readBoundedDocumentPath(in.Path, maxExpertMarkdownBytes)
	if e != nil {
		return nil, true, e
	}
	def, e := parseExpertMarkdown(name, rawBytes)
	if e != nil {
		return nil, true, e
	}
	if _, ok, _ := s.experts.lookupExpert(def.ID); ok {
		if _, builtin := expertByID(def.ID); builtin {
			return nil, true, errors.New("专家 id 与内置专家冲突：" + def.ID)
		}
		base := def.ID
		for i := 2; i < 100; i++ {
			cand := fmt.Sprintf("%s-%d", base, i)
			if _, exists, _ := s.experts.lookupExpert(cand); !exists {
				def.ID = cand
				break
			}
		}
	}
	view, _, e := s.experts.saveCustomExpert(def)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "expert": view, "path": in.Path, "message": "本地专家文件已导入并落盘"}, true, nil
}

type expertInputDef struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Department   string   `json:"department"`
	Description  string   `json:"description"`
	AvatarText   string   `json:"avatar_text"`
	AvatarColor  string   `json:"avatar_color"`
	Deliverables []string `json:"deliverables"`
	Persona      string   `json:"persona"`
	Builtin      *bool    `json:"builtin"`
	Custom       *bool    `json:"custom"`
}

type expertActionInput struct {
	Expert       *expertInputDef `json:"expert"`
	ExpertID     string          `json:"expert_id"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Department   string          `json:"department"`
	Description  string          `json:"description"`
	AvatarText   string          `json:"avatar_text"`
	AvatarColor  string          `json:"avatar_color"`
	Deliverables []string        `json:"deliverables"`
	Persona      string          `json:"persona"`
}

func expertFromActionInput(in expertActionInput) expertDef {
	if in.Expert != nil {
		def := expertDef{ID: in.Expert.ID, Name: in.Expert.Name, Department: in.Expert.Department, Description: in.Expert.Description,
			AvatarText: in.Expert.AvatarText, AvatarColor: in.Expert.AvatarColor, Deliverables: in.Expert.Deliverables, Persona: in.Expert.Persona}
		if def.ID == "" {
			def.ID = pickID(in.ExpertID, in.ID)
		}
		if def.Persona == "" {
			def.Persona = in.Persona
		}
		if def.Name == "" {
			def.Name = in.Name
		}
		return def
	}
	return expertDef{ID: pickID(in.ExpertID, in.ID), Name: in.Name, Department: in.Department, Description: in.Description,
		AvatarText: in.AvatarText, AvatarColor: in.AvatarColor, Deliverables: in.Deliverables, Persona: in.Persona}
}

func (s *ecosystemService) actionSaveExpert(raw json.RawMessage) (any, bool, error) {
	var in expertActionInput
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	def := expertFromActionInput(in)
	if strings.TrimSpace(in.ExpertID) != "" && def.ID == "" {
		def.ID = strings.TrimSpace(in.ExpertID)
	}
	view, _, e := s.experts.saveCustomExpert(def)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "expert": view, "message": "自定义专家已保存并落盘"}, true, nil
}

func (s *ecosystemService) actionDeleteExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	id := pickID(in.ExpertID, in.ID)
	if _, builtin := expertByID(id); builtin {
		return nil, true, errors.New("内置专家不能删除")
	}
	if e := s.experts.deleteCustomExpert(id); e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil, true, errors.New("custom expert not found")
		}
		return nil, true, e
	}
	s.mu.Lock()
	st, e := s.loadStateLocked()
	if e != nil {
		s.mu.Unlock()
		return nil, true, e
	}
	if st.Selection.ExpertID == id {
		st.Selection.ExpertID = "general"
		if e := s.saveStateLocked(st); e != nil {
			s.mu.Unlock()
			return nil, true, errors.New("expert deleted but ecosystem selection could not be saved")
		}
	}
	s.mu.Unlock()
	return map[string]any{"ok": true, "deleted": id}, true, nil
}

func (s *ecosystemService) actionExportExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.ExpertID, in.ID)
	def, ok, e := s.resolveExpertDef(id)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("expert not found")
	}
	if _, builtin := expertByID(id); builtin {
		def.ID = "custom-" + def.ID
	}
	content := exportExpertMarkdown(def)
	filename := def.ID + ".md"
	return map[string]any{"ok": true, "filename": filename, "content": content, "expert_id": id}, true, nil
}

func (s *expertStore) customDefOrNil(id string) (expertDef, bool) {
	if s == nil {
		return expertDef{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.read()
	if e != nil {
		return expertDef{}, false
	}
	d, ok := st.CustomExperts[id]
	return d, ok
}

func (s *ecosystemService) actionExportExpertFile(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
		Path     string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.ExpertID, in.ID)
	target := strings.TrimSpace(in.Path)
	if target == "" || len(target) > 1024 || strings.IndexFunc(target, func(r rune) bool { return r < 0x20 }) >= 0 {
		return nil, true, errors.New("path 必填且不能含控制字符")
	}
	def, ok, e := s.resolveExpertDef(id)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("expert not found")
	}
	if _, builtin := expertByID(id); builtin {
		def.ID = "custom-" + def.ID
	}
	content := exportExpertMarkdown(def)
	// O_EXCL：不覆盖已有文件
	f, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return nil, true, errors.New("无法创建导出文件（不覆盖已有文件，请检查路径与目录权限）：" + e.Error())
	}
	_, werr := f.WriteString(content)
	if werr == nil {
		werr = f.Sync()
	}
	if ce := f.Close(); werr == nil {
		werr = ce
	}
	if werr != nil {
		_ = os.Remove(target)
		return nil, true, errors.New("写入导出文件失败：" + werr.Error())
	}
	return map[string]any{"ok": true, "path": target, "bytes": len(content), "expert_id": id}, true, nil
}

func (s *ecosystemService) actionSaveExpertTeam(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Team         *expertTeam        `json:"team"`
		TeamID       string             `json:"team_id"`
		ID           string             `json:"id"`
		Name         string             `json:"name"`
		Description  string             `json:"description"`
		AvatarText   string             `json:"avatar_text"`
		AvatarColor  string             `json:"avatar_color"`
		Members      []expertTeamMember `json:"members"`
		Deliverables []string           `json:"deliverables"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	var team expertTeam
	if in.Team != nil {
		team = *in.Team
		if team.ID == "" {
			team.ID = pickID(in.TeamID, in.ID)
		}
	} else {
		team = expertTeam{ID: pickID(in.TeamID, in.ID), Name: in.Name, Description: in.Description, AvatarText: in.AvatarText, AvatarColor: in.AvatarColor, Members: in.Members, Deliverables: in.Deliverables}
	}
	saved, _, e := s.experts.saveCustomTeam(team)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "team": saved, "message": "自定义专家团已保存并落盘"}, true, nil
}

func (s *ecosystemService) actionDeleteExpertTeam(raw json.RawMessage) (any, bool, error) {
	var in struct {
		TeamID string `json:"team_id"`
		ID     string `json:"id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	id := pickID(in.TeamID, in.ID)
	if _, builtin := expertTeamByID(id); builtin {
		return nil, true, errors.New("内置专家团不能删除")
	}
	if e := s.experts.deleteCustomTeam(id); e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil, true, errors.New("custom expert team not found")
		}
		return nil, true, e
	}
	return map[string]any{"ok": true, "deleted": id}, true, nil
}

// ---------------- skill import actions ----------------

func (s *ecosystemService) actionInstallSkillPath(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.skills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	pkg, e := readSkillPathPackage(in.Path)
	if e != nil {
		return nil, true, e
	}
	info, e := s.skills.installSkillPackage(pkg)
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return nil, true, errors.New("同名来源技能已安装；请先卸载再导入")
		}
		return nil, true, e
	}
	return skillInstallReport(info), true, nil
}

func (s *ecosystemService) actionInstallSkillFile(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Filename string `json:"filename"`
		Bytes    string `json:"bytes"`
		Content  string `json:"content"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.skills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	filename := strings.TrimSpace(in.Filename)
	if filename == "" || len(filename) > 240 || strings.ContainsAny(filename, `/\`) || strings.IndexFunc(filename, func(r rune) bool { return r < 0x20 }) >= 0 {
		return nil, true, errors.New("filename 必须是纯文件名")
	}
	payload, e := decodeSkillUploadBytes(filename, in.Bytes, in.Content)
	if e != nil {
		return nil, true, e
	}
	var files map[string][]byte
	kind := "file"
	if strings.HasSuffix(strings.ToLower(filename), ".zip") {
		files, e = decodeSkillZip(payload, filename)
		kind = "zip"
	} else if strings.HasSuffix(strings.ToLower(filename), ".md") {
		files = map[string][]byte{"SKILL.md": payload}
	} else {
		return nil, true, errors.New("install_skill_file 仅支持 .zip 或 .md 文件")
	}
	if e != nil {
		return nil, true, e
	}
	info, e := s.skills.installSkillPackage(skillPackageInfo{Kind: kind, Location: filename, Files: files})
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return nil, true, errors.New("同名来源技能已安装；请先卸载再导入")
		}
		return nil, true, e
	}
	return skillInstallReport(info), true, nil
}

func (s *ecosystemService) actionInstallSkillFolder(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Directory string `json:"directory"`
		Files     []struct {
			Path    string `json:"path"`
			Bytes   string `json:"bytes"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.skills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	var pkg skillPackageInfo
	if strings.TrimSpace(in.Directory) != "" {
		rawPkg, e := readSkillPathPackage(in.Directory)
		if e != nil {
			return nil, true, e
		}
		if rawPkg.Kind != "folder" {
			return nil, true, errors.New("directory 必须是本地技能文件夹路径")
		}
		pkg = rawPkg
		pkg.Kind = "folder"
	} else {
		files, e := skillPackageFromUploads(in.Files)
		if e != nil {
			return nil, true, e
		}
		pkg = skillPackageInfo{Kind: "folder", Location: "upload", Files: files}
	}
	info, e := s.skills.installSkillPackage(pkg)
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return nil, true, errors.New("同名来源技能已安装；请先卸载再导入")
		}
		return nil, true, e
	}
	return skillInstallReport(info), true, nil
}

func (s *ecosystemService) actionInstallSkillGit(raw json.RawMessage) (any, bool, error) {
	var in struct {
		URL          string `json:"url"`
		Subdirectory string `json:"subdirectory"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if s.skills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	info, e := s.skills.importGitSkill(context.Background(), in.URL, in.Subdirectory)
	if e != nil {
		if errors.Is(e, os.ErrExist) {
			return nil, true, errors.New("同来源同名技能已安装；请先卸载再导入")
		}
		return nil, true, e
	}
	return skillInstallReport(info), true, nil
}

// ---------------- document actions ----------------

func decodeDocumentInput(name, b64, pathStr string) ([]byte, string, error) {
	if strings.TrimSpace(pathStr) != "" {
		raw, base, e := readBoundedDocumentPath(pathStr, maxDocumentBytes)
		if e != nil {
			return nil, "", e
		}
		if strings.TrimSpace(name) == "" {
			name = base
		}
		return raw, name, nil
	}
	if strings.TrimSpace(name) == "" || strings.TrimSpace(b64) == "" {
		return nil, "", errors.New("name 与 base64（或 path）必填")
	}
	raw, e := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if e != nil || len(raw) == 0 || len(raw) > maxDocumentBytes {
		return nil, "", errors.New("base64 文档内容无效或超过 8MB 上限")
	}
	return raw, name, nil
}

func (s *ecosystemService) actionReadDocument(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name   string `json:"name"`
		Base64 string `json:"base64"`
		Path   string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	data, name, e := decodeDocumentInput(in.Name, in.Base64, in.Path)
	if e != nil {
		return nil, true, e
	}
	view, e := ReadDocumentBytes(name, data)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "document": view}, true, nil
}

func (s *ecosystemService) actionGenerateDocument(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Format     string            `json:"format"`
		Name       string            `json:"name"`
		Draft      *documentDraft    `json:"draft"`
		Title      string            `json:"title"`
		Content    string            `json:"content"`
		Text       string            `json:"text"`
		Paragraphs []string          `json:"paragraphs"`
		Sections   []documentSection `json:"sections"`
		Sheets     []documentSheet   `json:"sheets"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	draft := documentDraft{}
	if in.Draft != nil {
		draft = *in.Draft
	}
	if draft.Title == "" {
		draft.Title = in.Title
	}
	if draft.Content == "" {
		if in.Content != "" {
			draft.Content = in.Content
		} else {
			draft.Content = in.Text
		}
	}
	if len(draft.Paragraphs) == 0 {
		draft.Paragraphs = in.Paragraphs
	}
	if len(draft.Sections) == 0 {
		draft.Sections = in.Sections
	}
	if len(draft.Sheets) == 0 {
		draft.Sheets = in.Sheets
	}
	art, e := GenerateDocument(in.Name, in.Format, draft)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "artifact": art, "name": art.Name, "format": art.Format, "base64": art.Base64, "sha256": art.SHA256, "document": art.Document}, true, nil
}

func (s *ecosystemService) actionEditDocument(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name   string `json:"name"`
		Base64 string `json:"base64"`
		Path   string `json:"path"`
		From   string `json:"from"`
		To     string `json:"to"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	data, name, e := decodeDocumentInput(in.Name, in.Base64, in.Path)
	if e != nil {
		return nil, true, e
	}
	art, e := EditDocument(name, data, in.From, in.To)
	if e != nil {
		return nil, true, e
	}
	return map[string]any{"ok": true, "artifact": art, "name": art.Name, "format": art.Format, "base64": art.Base64, "sha256": art.SHA256, "document": art.Document}, true, nil
}

// unavailableActions lists intentionally unavailable actions with reasons so
// frontends / assistants see them in list_actions without fake success.
// BATCH16: desktop_control 已接入现有真电脑操控驱动并受权限档约束，本清单为空。
func unavailableEcosystemActions() []ecosystemActionMeta {
	return []ecosystemActionMeta{}
}

func sortStringsCopy(v []string) []string {
	cp := append([]string{}, v...)
	sort.Strings(cp)
	return cp
}
