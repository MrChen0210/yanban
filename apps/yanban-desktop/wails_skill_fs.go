package main

// BATCH13: 文件系统技能（参考 DeepSeek Harness skill-filesystem 的最小 Go 实现）。
//
// 机制：
//   - 每个技能一个目录 <name>/SKILL.md，SKILL.md 首部为 YAML 风格 frontmatter（只识别 name/description）。
//   - 根目录只做一层发现（扫描根下的直接子目录）；优先级 project > custom > user，同名高优先级遮蔽低优先级并给出警告。
//   - 非法目录/缺失 frontmatter/名字与目录不一致均跳过并记入 warnings，不中断其他技能。
//   - 列表只在目录层暴露 name/description（以及 scope/priority 等定位/开关状态）；调用时重新读取磁盘正文，不缓存旧正文。
//   - 刷新策略：每次列表/解析/调用前做轻量一层扫描（纯标准库，无守护 goroutine），文件新增/修改/删除下一次访问即生效。
//   - 双开关独立：enabled（全局/助理/专家作用域，既有 SkillPolicy.Disabled 等）与 auto_match（描述自动匹配；
//     关闭后仍可通过 /name 显式调用；enabled=false 时两种调用都拒绝）。

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

var fsSkillNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

type skillFSRoot struct {
	Scope    string
	Priority int
	Dir      string
}

type filesystemSkillMeta struct {
	ID          string
	Name        string
	Description string
	Scope       string
	Priority    int
	Path        string
	SHA256      string
	ModTimeMS   int64
}

type skillFSService struct {
	mu        sync.Mutex
	roots     []skillFSRoot
	warnings  []string
	scanCount int
}

func newSkillFSService(dir string) *skillFSService {
	env := func(k, def string) string {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
		return def
	}
	// 优先级：project > custom > user。默认均位于研伴数据目录下，互不重叠。
	return &skillFSService{roots: []skillFSRoot{
		{Scope: "project", Priority: 3, Dir: env("YANBAN_SKILLS_PROJECT_DIR", filepath.Join(dir, "skills", "project"))},
		{Scope: "custom", Priority: 2, Dir: env("YANBAN_SKILLS_CUSTOM_DIR", filepath.Join(dir, "skills", "custom"))},
		{Scope: "user", Priority: 1, Dir: env("YANBAN_SKILLS_USER_DIR", filepath.Join(dir, "skills", "user"))},
	}}
}

func validFSSkillName(name string) bool {
	return fsSkillNameRE.MatchString(name) && name != "." && name != ".."
}

func fsSkillFrontmatter(name, description, body string) ([]byte, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if !validFSSkillName(name) {
		return nil, errors.New("invalid skill name: use letters, digits, '-', '_' or '.', max 64 chars")
	}
	if description == "" || utf8.RuneCountInString(description) > 500 || !utf8.ValidString(description) ||
		strings.ContainsAny(description, "\r\n") || strings.IndexFunc(description, unicode.IsControl) >= 0 {
		return nil, errors.New("invalid skill description: single line, 1-500 chars")
	}
	if body == "" || len(body) > maxSkillManifest-256 || !utf8.ValidString(body) {
		return nil, errors.New("invalid skill content: non-empty markdown, max 128KB")
	}
	if strings.HasPrefix(body, "---") {
		return nil, errors.New("skill content must be markdown body without frontmatter when name/description are supplied")
	}
	// 去掉 frontmatter 值里可能破坏 YAML 单行的引号/冒号歧义：用单引号包裹并转义单引号。
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
	text := "---\nname: " + quote(name) + "\ndescription: " + quote(description) + "\n---\n\n" + body + "\n"
	return []byte(text), nil
}

// parseFSSkill 严格解析 SKILL.md：必须有 frontmatter 的 name/description 且 name 与目录名一致。
func parseFSSkill(dirName string, raw []byte) (name, description, body string, err error) {
	if len(raw) == 0 || len(raw) > maxSkillManifest || !utf8.Valid(raw) {
		return "", "", "", errors.New("invalid SKILL.md size or encoding")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", "", "", errors.New("missing frontmatter")
	}
	rest := strings.TrimPrefix(text, "---\n")
	block, after, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return "", "", "", errors.New("unterminated frontmatter")
	}
	seenName, seenDesc := false, false
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '\'' && v[len(v)-1] == '\'') || (v[0] == '"' && v[len(v)-1] == '"')) {
			inner := v[1 : len(v)-1]
			if v[0] == '\'' {
				inner = strings.ReplaceAll(inner, "''", "'")
			}
			v = inner
		}
		switch k {
		case "name":
			if seenName {
				return "", "", "", errors.New("duplicate frontmatter name")
			}
			seenName = true
			name = v
		case "description":
			if seenDesc {
				return "", "", "", errors.New("duplicate frontmatter description")
			}
			seenDesc = true
			description = v
		}
	}
	if !seenName || !seenDesc || name == "" || description == "" {
		return "", "", "", errors.New("frontmatter must contain name and description")
	}
	if name != dirName {
		return "", "", "", fmt.Errorf("frontmatter name %q does not match directory %q", name, dirName)
	}
	if !validFSSkillName(name) {
		return "", "", "", errors.New("invalid frontmatter name")
	}
	if utf8.RuneCountInString(description) > 500 || !utf8.ValidString(description) || strings.IndexFunc(description, unicode.IsControl) >= 0 {
		return "", "", "", errors.New("invalid frontmatter description")
	}
	body = strings.TrimSpace(after)
	if body == "" {
		return "", "", "", errors.New("skill body is empty")
	}
	return name, description, body, nil
}

func isReparseOrSymlink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	// Windows junction/reparse point：FileInfo.Sys 若带 reparse tag 则拒绝；用 os.ModeIrregular 保守拒绝。
	return info.Mode()&os.ModeIrregular != 0 && info.IsDir()
}

// scan 重新扫描所有根目录一层子目录，返回按优先级去重后的技能元数据与警告。
func (f *skillFSService) scan() ([]filesystemSkillMeta, []string) {
	if f == nil {
		return nil, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scanCount++
	warnings := []string{}
	seen := map[string]bool{}
	out := []filesystemSkillMeta{}
	for _, root := range f.roots {
		info, err := os.Lstat(root.Dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: cannot read root: %v", root.Scope, err))
			continue
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			warnings = append(warnings, fmt.Sprintf("%s: root is not a regular directory", root.Scope))
			continue
		}
		entries, err := os.ReadDir(root.Dir)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: cannot list root: %v", root.Scope, err))
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			dir := filepath.Join(root.Dir, name)
			if !validFSSkillName(name) {
				warnings = append(warnings, fmt.Sprintf("%s/%s: invalid skill directory name (skipped)", root.Scope, name))
				continue
			}
			if entry.Type()&os.ModeSymlink != 0 || isReparseOrSymlink(dir) {
				warnings = append(warnings, fmt.Sprintf("%s/%s: symlink/reparse directory skipped", root.Scope, name))
				continue
			}
			file := filepath.Join(dir, "SKILL.md")
			fi, err := os.Lstat(file)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s/%s: missing SKILL.md (skipped)", root.Scope, name))
				continue
			}
			if !fi.Mode().IsRegular() || fi.Size() > maxSkillManifest {
				warnings = append(warnings, fmt.Sprintf("%s/%s: invalid SKILL.md file (skipped)", root.Scope, name))
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s/%s: cannot read SKILL.md (skipped)", root.Scope, name))
				continue
			}
			gotName, desc, _, err := parseFSSkill(name, raw)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s/%s: %v (skipped)", root.Scope, name, err))
				continue
			}
			key := strings.ToLower(gotName)
			if seen[key] {
				warnings = append(warnings, fmt.Sprintf("%s/%s: shadowed by higher-priority skill %q", root.Scope, name, gotName))
				continue
			}
			seen[key] = true
			sum := sha256.Sum256(raw)
			out = append(out, filesystemSkillMeta{
				ID: gotName, Name: gotName, Description: desc,
				Scope: root.Scope, Priority: root.Priority, Path: file,
				SHA256: hex.EncodeToString(sum[:]), ModTimeMS: fi.ModTime().UnixMilli(),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Priority > out[j].Priority
		}
		return out[i].Name < out[j].Name
	})
	f.warnings = warnings
	if len(out) > 200 {
		warnings = append(warnings, "skill directory truncated to 200 entries")
		f.warnings = warnings
		out = out[:200]
	}
	return out, append([]string(nil), warnings...)
}

// readBody 每次从磁盘重新读取并校验 SKILL.md 正文（调用时重读，避免旧缓存）。
func (f *skillFSService) readBody(id string) (filesystemSkillMeta, string, error) {
	rows, _ := f.scan()
	for _, row := range rows {
		if row.ID != id {
			continue
		}
		fi, err := os.Lstat(row.Path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxSkillManifest {
			return filesystemSkillMeta{}, "", errors.New("skill file is unreadable")
		}
		raw, err := os.ReadFile(row.Path)
		if err != nil {
			return filesystemSkillMeta{}, "", err
		}
		_, _, body, err := parseFSSkill(filepath.Base(filepath.Dir(row.Path)), raw)
		if err != nil {
			return filesystemSkillMeta{}, "", err
		}
		sum := sha256.Sum256(raw)
		row.SHA256 = hex.EncodeToString(sum[:])
		row.ModTimeMS = fi.ModTime().UnixMilli()
		return row, body, nil
	}
	return filesystemSkillMeta{}, "", os.ErrNotExist
}

func (f *skillFSService) rootForScope(scope string) (skillFSRoot, error) {
	if f == nil {
		return skillFSRoot{}, errors.New("filesystem skills unavailable")
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "custom"
	}
	for _, r := range f.roots {
		if r.Scope == scope {
			return r, nil
		}
	}
	return skillFSRoot{}, errors.New("unknown skill scope: use project, custom or user")
}

// create 在指定根目录创建 <name>/SKILL.md（目录只含 SKILL.md）；同名目录已存在则拒绝覆盖。
func (f *skillFSService) create(name, description, body, scope string, overwrite bool) (filesystemSkillMeta, []byte, []string, error) {
	root, err := f.rootForScope(scope)
	if err != nil {
		return filesystemSkillMeta{}, nil, nil, err
	}
	name = strings.TrimSpace(name)
	manifest, err := fsSkillFrontmatter(name, description, body)
	if err != nil {
		return filesystemSkillMeta{}, nil, nil, err
	}
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		return filesystemSkillMeta{}, nil, nil, fmt.Errorf("cannot create skill root: %w", err)
	}
	ri, err := os.Lstat(root.Dir)
	if err != nil || !ri.IsDir() || ri.Mode()&os.ModeSymlink != 0 || ri.Mode()&os.ModeIrregular != 0 {
		return filesystemSkillMeta{}, nil, nil, errors.New("skill root is not a regular directory")
	}
	targetDir := filepath.Join(root.Dir, name)
	if ti, err := os.Lstat(targetDir); err == nil {
		if ti.Mode()&os.ModeSymlink != 0 || !ti.IsDir() {
			return filesystemSkillMeta{}, nil, nil, errors.New("skill target is not a regular directory")
		}
		if !overwrite {
			return filesystemSkillMeta{}, nil, nil, errors.New("skill already exists")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return filesystemSkillMeta{}, nil, nil, err
	}
	if err := os.MkdirAll(targetDir, 0700); err != nil {
		return filesystemSkillMeta{}, nil, nil, err
	}
	targetFile := filepath.Join(targetDir, "SKILL.md")
	if err := durableAtomicWrite(targetFile, manifest, 0600); err != nil {
		return filesystemSkillMeta{}, nil, nil, fmt.Errorf("cannot write SKILL.md: %w", err)
	}
	rows, warnings := f.scan()
	for _, row := range rows {
		if row.ID == name && row.Scope == root.Scope {
			return row, manifest, warnings, nil
		}
	}
	return filesystemSkillMeta{}, manifest, warnings, errors.New("created skill did not appear in scan")
}

// remove 仅删除位于受管根目录内、带合法 SKILL.md 的技能目录。
func (f *skillFSService) remove(id string) (filesystemSkillMeta, error) {
	rows, _ := f.scan()
	for _, row := range rows {
		if row.ID != id {
			continue
		}
		root, err := f.rootForScope(row.Scope)
		if err != nil {
			return filesystemSkillMeta{}, err
		}
		dir := filepath.Dir(row.Path)
		absRoot, _ := filepath.Abs(root.Dir)
		absDir, _ := filepath.Abs(dir)
		rel, err := filepath.Rel(absRoot, absDir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
			return filesystemSkillMeta{}, errors.New("skill path escapes root")
		}
		if err := os.RemoveAll(dir); err != nil {
			return filesystemSkillMeta{}, err
		}
		return row, nil
	}
	return filesystemSkillMeta{}, os.ErrNotExist
}

// matchDescription 对提示词做轻量描述匹配：把描述切成 ASCII 词或中文 2 字片段，命中片段计数；
// 仅用于文件系统技能（项目/自定义/用户），不改变已显式选择技能的既有行为。
func skillDescriptionMatchScore(description, prompt string) int {
	desc := strings.ToLower(strings.TrimSpace(description))
	p := strings.ToLower(strings.TrimSpace(prompt))
	if desc == "" || p == "" {
		return 0
	}
	// 直接包含完整描述或名称时分数最高。
	if strings.Contains(p, desc) {
		return 100
	}
	seen := map[string]bool{}
	score := 0
	var hanBuf []rune
	flushHan := func() {
		if len(hanBuf) < 2 {
			hanBuf = hanBuf[:0]
			return
		}
		for i := 0; i+1 < len(hanBuf); i++ {
			term := string(hanBuf[i : i+2])
			if seen[term] {
				continue
			}
			seen[term] = true
			if strings.Contains(p, term) {
				score++
			}
		}
		hanBuf = hanBuf[:0]
	}
	var word strings.Builder
	flushWord := func() {
		if word.Len() >= 2 {
			term := word.String()
			if !seen[term] {
				seen[term] = true
				if strings.Contains(p, term) {
					score++
				}
			}
		}
		word.Reset()
	}
	for _, r := range desc {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			hanBuf = append(hanBuf, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word.WriteRune(r)
		default:
			flushHan()
			flushWord()
		}
	}
	flushHan()
	flushWord()
	return score
}

// matchSkills 返回自动匹配的文件系统技能 ID（按分数降序，最多 3 个）与 /name 显式调用的 ID。
func (f *skillFSService) matchSkills(prompt string, allowed func(id string) bool, autoMatchEnabled func(id string) bool) (explicit []string, auto []string) {
	rows, _ := f.scan()
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, nil
	}
	byID := map[string]filesystemSkillMeta{}
	for _, row := range rows {
		byID[strings.ToLower(row.ID)] = row
	}
	seenExplicit := map[string]bool{}
	for _, tok := range strings.Fields(prompt) {
		if len(tok) < 2 || (!strings.HasPrefix(tok, "/") && !strings.HasPrefix(tok, "／")) {
			continue
		}
		key := strings.TrimLeft(tok, "/／")
		key = strings.TrimRight(key, ".,;:!?，。；：！？")
		if key == "" {
			continue
		}
		if row, ok := byID[strings.ToLower(key)]; ok && allowed(row.ID) {
			if !seenExplicit[row.ID] {
				seenExplicit[row.ID] = true
				explicit = append(explicit, row.ID)
			}
		}
	}
	if autoMatchEnabled == nil {
		autoMatchEnabled = func(string) bool { return true }
	}
	type scored struct {
		id    string
		score int
	}
	cands := []scored{}
	for _, row := range rows {
		if seenExplicit[row.ID] || !allowed(row.ID) || !autoMatchEnabled(row.ID) {
			continue
		}
		sc := skillDescriptionMatchScore(row.Description, prompt)
		if sc > 0 {
			// 名称在提示词里出现也作为强匹配。
			if strings.Contains(strings.ToLower(prompt), strings.ToLower(row.Name)) {
				sc += 10
			}
			cands = append(cands, scored{id: row.ID, score: sc})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score == cands[j].score {
			return cands[i].id < cands[j].id
		}
		return cands[i].score > cands[j].score
	})
	for _, c := range cands {
		if len(auto) >= 3 {
			break
		}
		// 单片段命中噪声较大：中文描述至少 2 个片段或名称直接命中才自动采用。
		if c.score < 2 && !strings.Contains(strings.ToLower(prompt), strings.ToLower(c.id)) {
			continue
		}
		auto = append(auto, c.id)
	}
	return explicit, auto
}