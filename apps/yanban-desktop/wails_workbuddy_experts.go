package main

// WorkBuddy 本机专家插件扫描：
// scan_local_experts 除了兼容原有 Markdown 专家目录扫描（entries），
// 还能直接解析 WorkBuddy 插件市场里的专家包（.codebuddy-plugin/plugin.json +
// agents/*.md + skills/*/SKILL.md），以 workbuddy 字段返回给前端「从 WorkBuddy 导入」：
//   - root 为空时自动定位本机 ~/.workbuddy/plugins/marketplaces/experts/plugins
//     （可用环境变量 YANBAN_WORKBUDDY_PLUGINS_DIR 覆盖，供测试与自定义安装目录）；
//   - root 非空时扫描该目录（既可传插件市场根目录，也可直接传单个专家插件目录）。
// 只读扫描，不写盘、不执行包内脚本；不跟随符号链接。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	wbPluginManifestMaxBytes = 1 << 20
	wbAgentMarkdownMaxBytes  = 512 << 10
	wbSkillMarkdownMaxBytes  = 256 << 10
	wbMaxPlugins             = 200
	wbMaxAgentsPerPlugin     = 24
	wbMaxSkillsPerPlugin     = 60
)

// wbExpertAgent 是前端 agent 列表项（与预览/文件夹解析结果同构）。
type wbExpertAgent struct {
	AgentName  string `json:"agentName"`
	File       string `json:"file"`
	Name       string `json:"name"`
	Profession string `json:"profession"`
	Persona    string `json:"persona"`
}

type wbExpertSkill struct {
	Name string `json:"name"`
	Desc string `json:"desc"`
}

// wbExpertItem 是 scan_local_experts 返回的 workbuddy 项（与 plugin-hub-plus normalizeSeedItem 对应）。
type wbExpertItem struct {
	Key         string          `json:"key"`
	ExpertType  string          `json:"expertType"` // agent | team
	Name        string          `json:"name"`
	Profession  string          `json:"profession"`
	Description string          `json:"description"`
	Version     string          `json:"version"`
	Department  string          `json:"department"`
	Color       string          `json:"color"`
	Tags        []string        `json:"tags"`
	LastUsedAt  int64           `json:"lastUsedAt"`
	InitPrompt  string          `json:"initPrompt"`
	Path        string          `json:"path"`
	LeadKey     string          `json:"leadKey,omitempty"`
	Skills      []wbExpertSkill `json:"skills"`
	Agents      []wbExpertAgent `json:"agents"`
	Persona     string          `json:"persona"`
}

var wbDeptStyle = map[string][2]string{
	"01-ProductDesign":   {"设计", "#5B4BD6"},
	"02-Engineering":     {"编程", "#2E6BE6"},
	"03-Data":            {"数据", "#1E8A5A"},
	"04-Marketing":       {"营销", "#D97A16"},
	"05-Finance":         {"财务", "#2B579A"},
	"06-ContentCreative": {"写作", "#B4622A"},
	"07-Office":          {"办公", "#33465E"},
	"08-Research":        {"科研", "#0E7C6B"},
}

var (
	wbDeptResearchRe = regexp.MustCompile(`地下水|GIS|文献|论文|学术|科研|材料|表征|化学`)
	wbDeptCodeRe     = regexp.MustCompile(`(?i)小程序|CloudBase|Agent|代码|全栈|开发`)
	wbDeptDataRe     = regexp.MustCompile(`数据`)
	wbDeptOfficeRe   = regexp.MustCompile(`文档`)
	wbDeptSystemRe   = regexp.MustCompile(`电脑|系统|清理|网络|管家|路由`)
)

// wbDeptFor 与前端 wbDeptFor 同口径：已知分类直接映射，其余按名称/标签关键词归类。
func wbDeptFor(catID, name string, tags []string) (string, string) {
	catID = strings.TrimSpace(catID)
	if v, ok := wbDeptStyle[catID]; ok {
		return v[0], v[1]
	}
	t := name + " " + strings.Join(tags, " ")
	switch {
	case wbDeptResearchRe.MatchString(t):
		return "科研", "#0E7C6B"
	case wbDeptCodeRe.MatchString(t):
		return "编程", "#2E6BE6"
	case wbDeptDataRe.MatchString(t):
		return "数据", "#1E8A5A"
	case wbDeptOfficeRe.MatchString(t):
		return "办公", "#33465E"
	case wbDeptSystemRe.MatchString(t):
		return "办公", "#52687F"
	}
	return "通用", "#52687F"
}

func wbTrimRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// wbLocText 读取 WorkBuddy 的本地化字段：字符串原样，{zh,en} 对象优先中文。
func wbLocText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		for _, k := range []string{"zh", "zh-CN", "en"} {
			if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		// 兜底：取第一个非空字符串值（按 key 排序保证稳定）。
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// wbUnquoteYAML 去掉 YAML 单双引号并处理常见转义。
func wbUnquoteYAML(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if s, e := strconv.Unquote(v); e == nil {
			return s
		}
		return strings.Trim(v, `"`)
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], `''`, `'`)
	}
	return v
}

// wbParseMarkdown 解析 WorkBuddy 的 YAML frontmatter（支持 zh/en 嵌套与 - 列表）并返回正文。
type wbFrontmatter struct {
	scalars map[string]string
	nested  map[string]map[string]string
	lists   map[string][]string
	body    string
}

func wbParseMarkdown(raw []byte) wbFrontmatter {
	fm := wbFrontmatter{scalars: map[string]string{}, nested: map[string]map[string]string{}, lists: map[string][]string{}}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		fm.body = strings.TrimSpace(text)
		return fm
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		fm.body = strings.TrimSpace(text)
		return fm
	}
	fm.body = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	cur := ""
	for i := 1; i < end; i++ {
		ln := strings.ReplaceAll(lines[i], "\t", "  ")
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := strings.HasPrefix(ln, " ") && cur != ""
		if indented {
			if strings.HasPrefix(trimmed, "- ") {
				fm.lists[cur] = append(fm.lists[cur], wbUnquoteYAML(strings.TrimSpace(trimmed[2:])))
				continue
			}
			if idx := strings.Index(trimmed, ":"); idx > 0 {
				k := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
				v := wbUnquoteYAML(trimmed[idx+1:])
				if fm.nested[cur] == nil {
					fm.nested[cur] = map[string]string{}
				}
				fm.nested[cur][k] = v
			}
			continue
		}
		idx := strings.Index(ln, ":")
		if idx <= 0 {
			cur = ""
			continue
		}
		key := strings.TrimSpace(ln[:idx])
		val := strings.TrimSpace(ln[idx+1:])
		if val == "" {
			cur = strings.ToLower(key)
			continue
		}
		cur = ""
		kl := strings.ToLower(key)
		// 去掉行尾注释不需要；WorkBuddy frontmatter 的标量值可能带引号。
		fm.scalars[kl] = wbUnquoteYAML(val)
	}
	return fm
}

func (fm wbFrontmatter) loc(key string) string {
	k := strings.ToLower(key)
	if m := fm.nested[k]; m != nil {
		for _, lang := range []string{"zh", "en"} {
			if s := strings.TrimSpace(m[lang]); s != "" {
				return s
			}
		}
	}
	return strings.TrimSpace(fm.scalars[k])
}

func wbReadRegularFile(path string, max int) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > int64(max) {
		return nil, errors.New("not a regular file or too large")
	}
	return os.ReadFile(path)
}

func wbPathInside(base, target string) bool {
	rel, e := filepath.Rel(base, target)
	if e != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// wbParseAgent 解析单个 agents/*.md：WorkBuddy 的 displayName/profession 可能嵌套 en/zh。
func wbParseAgent(path string) (wbExpertAgent, bool) {
	raw, e := wbReadRegularFile(path, wbAgentMarkdownMaxBytes)
	if e != nil || len(raw) == 0 {
		return wbExpertAgent{}, false
	}
	fm := wbParseMarkdown(raw)
	fileBase := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	agentName := strings.TrimSpace(fm.scalars["name"])
	if agentName == "" {
		agentName = fileBase
	}
	disp := fm.loc("displayname")
	prof := fm.loc("profession")
	name := disp
	if name == "" {
		name = agentName
	}
	persona := strings.TrimSpace(fm.body)
	if persona == "" {
		// 没有正文也保留元数据，但人设留空由前端兜底，避免把 frontmatter 当人设。
		persona = ""
	}
	return wbExpertAgent{AgentName: agentName, File: fileBase, Name: name, Profession: prof, Persona: persona}, true
}

// wbParseSkillMeta 解析技能 SKILL.md 的 name/description。
func wbParseSkillMeta(path string) (string, string, bool) {
	raw, e := wbReadRegularFile(path, wbSkillMarkdownMaxBytes)
	if e != nil || len(raw) == 0 {
		return "", "", false
	}
	fm := wbParseMarkdown(raw)
	name := strings.TrimSpace(fm.scalars["name"])
	desc := strings.TrimSpace(fm.scalars["description"])
	if desc == "" {
		// 个别技能 description 写成分段或带换行的引号值，退化为取正文首段。
		desc = strings.TrimSpace(strings.Split(fm.body, "\n")[0])
	}
	desc = strings.Join(strings.Fields(desc), " ")
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(filepath.Dir(path)), string(filepath.Separator))
	}
	return strings.ToLower(strings.TrimSpace(name)), wbTrimRunes(desc, 240), true
}

// wbLoadPlugin 解析一个 WorkBuddy 专家插件目录。
func wbLoadPlugin(dir string) (wbExpertItem, bool) {
	dir = filepath.Clean(dir)
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return wbExpertItem{}, false
	}
	manifestPath := filepath.Join(dir, ".codebuddy-plugin", "plugin.json")
	if _, e := os.Lstat(manifestPath); e != nil {
		manifestPath = filepath.Join(dir, "plugin.json")
	}
	raw, e := wbReadRegularFile(manifestPath, wbPluginManifestMaxBytes)
	if e != nil {
		return wbExpertItem{}, false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return wbExpertItem{}, false
	}
	dirName := filepath.Base(dir)
	pluginName := strings.TrimSpace(wbLocText(m["name"]))
	if pluginName == "" {
		pluginName = dirName
	}
	name := wbLocText(m["displayName"])
	if name == "" {
		name = pluginName
	}
	profession := wbLocText(m["profession"])
	description := wbLocText(m["displayDescription"])
	if description == "" {
		description = wbLocText(m["description"])
	}
	if description == "" {
		description = profession
	}
	version := wbLocText(m["version"])
	if version == "" {
		version = "1.0.0"
	}
	tags := []string{}
	if arr, ok := m["tags"].([]any); ok {
		for _, t := range arr {
			if s := wbLocText(t); s != "" {
				tags = append(tags, wbTrimRunes(s, 40))
				if len(tags) >= 3 {
					break
				}
			}
		}
	}
	// agents：优先按清单顺序（保留 *.md 路径），再补 agents/ 目录里清单未列出的 .md。
	agentPaths := []string{}
	seenAgents := map[string]bool{}
	addAgent := func(p string) {
		if len(agentPaths) >= wbMaxAgentsPerPlugin {
			return
		}
		p = filepath.Clean(p)
		if !wbPathInside(dir, p) || seenAgents[p] {
			return
		}
		if st, e := os.Lstat(p); e != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
			return
		}
		if !strings.EqualFold(filepath.Ext(p), ".md") {
			return
		}
		seenAgents[p] = true
		agentPaths = append(agentPaths, p)
	}
	if arr, ok := m["agents"].([]any); ok {
		for _, a := range arr {
			p := ""
			switch v := a.(type) {
			case string:
				p = v
			case map[string]any:
				p = wbLocText(v["path"])
				if p == "" {
					p = wbLocText(v["file"])
				}
			}
			p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
			p = strings.TrimPrefix(strings.TrimPrefix(p, "./"), "/")
			if p == "" {
				continue
			}
			addAgent(filepath.Join(dir, filepath.FromSlash(p)))
		}
	}
	if entries, e := os.ReadDir(filepath.Join(dir, "agents")); e == nil {
		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			if strings.EqualFold(filepath.Ext(ent.Name()), ".md") {
				names = append(names, ent.Name())
			}
		}
		sort.Strings(names)
		for _, nm := range names {
			addAgent(filepath.Join(dir, "agents", nm))
		}
	}
	agents := make([]wbExpertAgent, 0, len(agentPaths))
	for _, p := range agentPaths {
		if ag, ok := wbParseAgent(p); ok {
			agents = append(agents, ag)
		}
	}
	// 团长排第一（前端按 agents[0] 作为团长/主专家）。
	leadKey := strings.TrimSpace(wbLocText(m["agentName"]))
	if leadKey != "" && len(agents) > 1 {
		for i := 1; i < len(agents); i++ {
			if agents[i].AgentName == leadKey || agents[i].File == leadKey {
				lead := agents[i]
				copy(agents[1:i+1], agents[0:i])
				agents[0] = lead
				break
			}
		}
	}
	// 技能：扫描 skills/<name>/SKILL.md（与 plugin.json 的 skills 清单并集）。
	skills := []wbExpertSkill{}
	seenSkill := map[string]bool{}
	addSkill := func(skName, skDesc string) {
		skName = strings.ToLower(strings.TrimSpace(skName))
		if skName == "" || seenSkill[skName] || len(skills) >= wbMaxSkillsPerPlugin {
			return
		}
		seenSkill[skName] = true
		skills = append(skills, wbExpertSkill{Name: skName, Desc: wbTrimRunes(skDesc, 240)})
	}
	if entries, e := os.ReadDir(filepath.Join(dir, "skills")); e == nil {
		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			if ent.IsDir() && ent.Type()&os.ModeSymlink == 0 {
				names = append(names, ent.Name())
			}
		}
		sort.Strings(names)
		for _, nm := range names {
			skillDir := filepath.Join(dir, "skills", nm)
			md := filepath.Join(skillDir, "SKILL.md")
			if n, d, ok := wbParseSkillMeta(md); ok {
				addSkill(n, d)
			}
		}
	}
	if arr, ok := m["skills"].([]any); ok {
		for _, s := range arr {
			rel := strings.TrimSpace(strings.ReplaceAll(wbLocText(s), "\\", "/"))
			rel = strings.TrimPrefix(strings.TrimPrefix(rel, "./"), "/")
			if rel == "" {
				continue
			}
			base := strings.TrimSuffix(filepath.Base(filepath.FromSlash(rel)), "/")
			md := filepath.Join(dir, filepath.FromSlash(rel), "SKILL.md")
			if n, d, ok := wbParseSkillMeta(md); ok {
				addSkill(n, d)
				continue
			}
			// 清单里有但缺 SKILL.md：仅登记名字，description 留空（不编造）。
			if seenSkill[strings.ToLower(base)] == false && len(skills) < wbMaxSkillsPerPlugin {
				addSkill(base, "")
			}
		}
	}

	expertType := strings.ToLower(strings.TrimSpace(wbLocText(m["expertType"])))
	if expertType != "team" && expertType != "agent" {
		if len(agents) > 1 {
			expertType = "team"
		} else {
			expertType = "agent"
		}
	}
	catID := strings.TrimSpace(wbLocText(m["categoryId"]))
	dept, color := wbDeptFor(catID, name+" "+profession, tags)
	persona := ""
	if len(agents) > 0 {
		persona = agents[0].Persona
	}
	item := wbExpertItem{
		Key:         dirName,
		ExpertType:  expertType,
		Name:        wbTrimRunes(name, 200),
		Profession:  wbTrimRunes(profession, 200),
		Description: wbTrimRunes(description, 900),
		Version:     wbTrimRunes(version, 40),
		Department:  dept,
		Color:       color,
		Tags:        tags,
		LastUsedAt:  0,
		InitPrompt:  wbTrimRunes(wbLocText(m["defaultInitPrompt"]), 500),
		Path:        dir,
		LeadKey:     leadKey,
		Skills:      skills,
		Agents:      agents,
		Persona:     persona,
	}
	if item.Tags == nil {
		item.Tags = []string{}
	}
	return item, true
}

// wbLooksLikePluginDir 判断目录是否本身就是一个 WorkBuddy 专家插件目录。
func wbLooksLikePluginDir(dir string) bool {
	for _, rel := range []string{filepath.Join(".codebuddy-plugin", "plugin.json"), "plugin.json"} {
		if st, e := os.Lstat(filepath.Join(dir, rel)); e == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// scanWorkBuddyExpertPlugins 扫描一个或多个目录里的 WorkBuddy 专家插件（只读、限数量）。
func scanWorkBuddyExpertPlugins(roots []string, limit int) []wbExpertItem {
	if limit <= 0 || limit > wbMaxPlugins {
		limit = wbMaxPlugins
	}
	items := []wbExpertItem{}
	seenDir := map[string]bool{}
	seenKey := map[string]int{}
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "" {
			continue
		}
		st, e := os.Lstat(root)
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		dirs := []string{}
		if wbLooksLikePluginDir(root) {
			dirs = append(dirs, root)
		} else {
			entries, e := os.ReadDir(root)
			if e != nil {
				continue
			}
			names := make([]string, 0, len(entries))
			for _, ent := range entries {
				if !ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
					continue
				}
				names = append(names, ent.Name())
			}
			sort.Strings(names)
			for _, nm := range names {
				dirs = append(dirs, filepath.Join(root, nm))
			}
		}
		for _, dir := range dirs {
			if len(items) >= limit {
				return items
			}
			key := strings.ToLower(filepath.Clean(dir))
			if seenDir[key] {
				continue
			}
			seenDir[key] = true
			item, ok := wbLoadPlugin(dir)
			if !ok {
				continue
			}
			// 同名目录 key 去重（与前端文件夹解析口径一致：追加 -2/-3...）。
			if n := seenKey[item.Key]; n > 0 {
				for i := 2; ; i++ {
					cand := item.Key + "-" + strconv.Itoa(i)
					if seenKey[cand] == 0 {
						item.Key = cand
						break
					}
				}
			}
			seenKey[item.Key]++
			items = append(items, item)
		}
	}
	return items
}

// defaultWorkBuddyExpertRoots 定位本机 WorkBuddy 专家插件目录（不存在则返回空）。
func defaultWorkBuddyExpertRoots() []string {
	cands := []string{}
	if v := strings.TrimSpace(os.Getenv("YANBAN_WORKBUDDY_PLUGINS_DIR")); v != "" {
		cands = append(cands, v)
	}
	if home, e := os.UserHomeDir(); e == nil && home != "" {
		cands = append(cands,
			filepath.Join(home, ".workbuddy", "plugins", "marketplaces", "experts", "plugins"),
			filepath.Join(home, ".workbuddy", "plugins", "marketplaces", "my-experts"),
		)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, c := range cands {
		c = filepath.Clean(c)
		if c == "" || seen[strings.ToLower(c)] {
			continue
		}
		if st, e := os.Lstat(c); e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
			seen[strings.ToLower(c)] = true
			out = append(out, c)
		}
	}
	return out
}
