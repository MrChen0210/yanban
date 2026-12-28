package main

// Go 重写 crates/yanban-core/src/plugins.rs（202 行，本地插件注册表）+
// apps/yanban-desktop/src/plugins_ipc.rs（81 行，plugin_view/upload/remove）。
//
// 语义对齐 Rust 版：插件是经校验的 manifest，只贡献技能到真实技能库，
// 不执行任何插件代码；移除插件真移除其技能。注册表落盘形状与 serde
// 一致（<data>/plugins-v1/registry.json 数组 + packages/<id>/plugin.json
// 归档），同一数据目录两版可互读。
//
// 与 Rust 版的差异（如实标注）：
//   - Go 技能库（skillInstallStore）以 SKILL.md frontmatter 的 name 为
//     技能 ID，故生成的 SKILL.md 中 name 写技能 ID、展示名另存
//     display_name 字段；Rust 版 name 为展示名、id 单独成字段。
//   - Rust 版先装技能再登记，登记失败回滚技能；Go 版先查重再装，
//     失败同样回滚已装技能，错误文案一致。
//   - Rust 版移除时本地改过的技能副本保留文件但已从生态状态摘除；
//     Go 版同理保留文件，并把该技能加入禁用名单确保不进任务工具集，
//     响应额外带 kept_modified_skills 列明（前端可忽略）。

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------- manifest / record（JSON 形状与 serde 一致） ----------

type pluginSkillManifest struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	OriginalName string `json:"original_name"`
	Category     string `json:"category"`
}

type pluginManifest struct {
	SchemaVersion uint32                `json:"schema_version"`
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Version       string                `json:"version"`
	Description   string                `json:"description"`
	Author        string                `json:"author"`
	Category      string                `json:"category"`
	Skills        []pluginSkillManifest `json:"skills"`
}

type pluginRecord struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Description   string   `json:"description"`
	Author        string   `json:"author"`
	Category      string   `json:"category"`
	SkillIDs      []string `json:"skill_ids"`
	InstalledAtMs uint64   `json:"installed_at_ms"`
}

type pluginView struct {
	Plugins      []pluginRecord `json:"plugins"`
	RegistryPath string         `json:"registry_path"`
}

// ---------- 注册表存储（plugins.rs PluginStore） ----------

type pluginStore struct {
	directory string
	plugins   []pluginRecord
}

func openPluginStore(directory string) (*pluginStore, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, errors.New("创建插件注册表目录失败")
	}
	path := filepath.Join(directory, "registry.json")
	plugins := []pluginRecord{}
	if raw, err := os.ReadFile(path); err == nil {
		if len(raw) > 4*1024*1024 {
			return nil, errors.New("插件注册表超限")
		}
		if json.Unmarshal(raw, &plugins) != nil || plugins == nil {
			return nil, errors.New("插件注册表格式无效")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("读取插件注册表失败")
	}
	return &pluginStore{directory: directory, plugins: plugins}, nil
}

func (s *pluginStore) view() pluginView {
	plugins := append([]pluginRecord{}, s.plugins...)
	if plugins == nil {
		plugins = []pluginRecord{}
	}
	return pluginView{
		Plugins:      plugins,
		RegistryPath: filepath.Join(s.directory, "registry.json"),
	}
}

func pluginPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (s *pluginStore) save() error {
	raw, err := pluginPrettyJSON(s.plugins)
	if err != nil {
		return errors.New("插件注册表编码失败")
	}
	temp := filepath.Join(s.directory, "registry.tmp")
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return errors.New("写入插件注册表失败")
	}
	if err := os.Rename(temp, filepath.Join(s.directory, "registry.json")); err != nil {
		return errors.New("提交插件注册表失败")
	}
	return nil
}

func (s *pluginStore) has(id string) bool {
	for _, p := range s.plugins {
		if p.ID == id {
			return true
		}
	}
	return false
}

func (s *pluginStore) recordInstall(manifest *pluginManifest, skillIDs []string, now uint64) (pluginRecord, error) {
	if s.has(manifest.ID) {
		return pluginRecord{}, errors.New("插件 ID 已安装，请先移除旧版本")
	}
	record := pluginRecord{
		ID: manifest.ID, Name: manifest.Name, Version: manifest.Version,
		Description: manifest.Description, Author: manifest.Author,
		Category: manifest.Category, SkillIDs: skillIDs, InstalledAtMs: now,
	}
	s.plugins = append(s.plugins, record)
	if err := s.save(); err != nil {
		s.plugins = s.plugins[:len(s.plugins)-1]
		return pluginRecord{}, err
	}
	return record, nil
}

func (s *pluginStore) remove(id string) (pluginRecord, error) {
	for i, p := range s.plugins {
		if p.ID == id {
			s.plugins = append(s.plugins[:i], s.plugins[i+1:]...)
			if err := s.save(); err != nil {
				s.plugins = append(s.plugins, pluginRecord{})
				copy(s.plugins[i+1:], s.plugins[i:])
				s.plugins[i] = p
				return pluginRecord{}, err
			}
			return p, nil
		}
	}
	return pluginRecord{}, errors.New("找不到插件")
}

func (s *pluginStore) pluginDir(id string) string {
	return filepath.Join(s.directory, "packages", id)
}

func (s *pluginStore) archiveManifest(id string, manifest *pluginManifest) error {
	dir := s.pluginDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("创建插件目录失败")
	}
	raw, err := pluginPrettyJSON(manifest)
	if err != nil {
		return errors.New("插件 manifest 编码失败")
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o600); err != nil {
		return errors.New("保存插件 manifest 失败")
	}
	return nil
}

func (s *pluginStore) removeArchive(id string) {
	_ = os.RemoveAll(s.pluginDir(id))
}

func pluginManifestPath(directory string) string {
	return filepath.Join(directory, "registry.json")
}

// ---------- 校验（validate_manifest + 技能字段校验） ----------

// pluginValidID 对齐 skills.rs valid_id：1–80 位小写字母、数字、短横线。
func pluginValidID(s string) bool {
	if s == "" || len(s) > 80 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// pluginValidSemver 对齐 semver::Version::parse（严格 SemVer 2.0：
// 三段数字无前导零，可带 -prerelease 与 +build）。
func pluginValidSemver(v string) bool {
	core := v
	if i := strings.IndexByte(core, '+'); i >= 0 {
		build := core[i+1:]
		core = core[:i]
		if build == "" {
			return false
		}
		for _, id := range strings.Split(build, ".") {
			if id == "" || !pluginSemverIdentChars(id) {
				return false
			}
		}
	}
	if i := strings.IndexByte(core, '-'); i >= 0 {
		pre := core[i+1:]
		core = core[:i]
		if pre == "" {
			return false
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" || !pluginSemverIdentChars(id) {
				return false
			}
			if pluginAllDigits(id) && len(id) > 1 && id[0] == '0' {
				return false
			}
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || !pluginAllDigits(p) || len(p) > 1 && p[0] == '0' {
			return false
		}
		if _, err := strconv.ParseUint(p, 10, 64); err != nil {
			return false
		}
	}
	return true
}

func pluginAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func pluginSemverIdentChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return len(s) > 0
}

func validatePluginManifest(manifest *pluginManifest) error {
	if manifest.SchemaVersion != 1 {
		return errors.New("插件 manifest 版本必须是 1")
	}
	if !pluginValidID(manifest.ID) || len(manifest.ID) > 64 {
		return errors.New("插件 ID 需为 1–64 位小写字母、数字或短横线")
	}
	if strings.TrimSpace(manifest.Name) == "" || len(manifest.Name) > 160 {
		return errors.New("插件名称不能为空且最长 160 字节")
	}
	if !pluginValidSemver(manifest.Version) {
		return errors.New("插件版本需为语义化版本")
	}
	if len(manifest.Skills) == 0 || len(manifest.Skills) > 32 {
		return errors.New("插件需包含 1–32 个技能")
	}
	for _, skill := range manifest.Skills {
		if strings.TrimSpace(skill.Name) == "" || len(skill.Name) > 160 ||
			strings.TrimSpace(skill.Instructions) == "" || len(skill.Instructions) > 48*1024 {
			return errors.New("插件技能名称或正文无效")
		}
	}
	return nil
}

// pluginSkill 是 manifest 转换出的真实技能（对齐 skills.rs Skill 字段）。
type pluginSkill struct {
	ID           string
	Name         string
	Description  string
	Version      string
	Trigger      string
	Category     string
	Instructions string
	OriginalName string
	License      string
}

// validate 对齐 Skill::validate 中与插件技能相关的字段约束
// （Rust 版在 import_folder 解析 SKILL.md 时生效）。
func (sk pluginSkill) validate() error {
	if !pluginValidID(sk.ID) {
		return errors.New("技能 ID 需为 1–80 位小写字母、数字、短横线")
	}
	for _, f := range []struct {
		v   string
		max int
	}{
		{sk.Name, 160}, {sk.Description, 2048}, {sk.Trigger, 2048},
		{sk.Category, 80}, {sk.Instructions, 48 * 1024},
	} {
		if strings.TrimSpace(f.v) == "" || len(f.v) > f.max ||
			strings.ContainsFunc(f.v, func(c rune) bool {
				return unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t'
			}) {
			return errors.New("技能字段为空、过长或含控制字符")
		}
	}
	if len(sk.OriginalName) > 240 || strings.ContainsFunc(sk.OriginalName, unicode.IsControl) ||
		len(sk.License) > 2048 || strings.ContainsFunc(sk.License, func(c rune) bool {
		return unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t'
	}) {
		return errors.New("技能原名或许可证说明过长")
	}
	if !pluginValidSemver(sk.Version) {
		return errors.New("技能 version 需为语义化版本")
	}
	if strings.Contains(sk.Instructions, "<yanban-skills>") ||
		strings.Contains(sk.Instructions, "</yanban-skills>") {
		return errors.New("正文包含保留的技能上下文分隔符")
	}
	return nil
}

// pluginSkillsFromManifest 对齐 skills_from_manifest：技能 ID 内嵌插件 ID，
// 移除时可确定性找回。
func pluginSkillsFromManifest(manifest *pluginManifest) ([]pluginSkill, error) {
	if err := validatePluginManifest(manifest); err != nil {
		return nil, err
	}
	skills := make([]pluginSkill, 0, len(manifest.Skills))
	for i, item := range manifest.Skills {
		rawID := fmt.Sprintf("plugin-%s-%d", manifest.ID, i+1)
		id := rawID
		if len(rawID) > 80 {
			id = strings.TrimRight(rawID[:80], "-")
		}
		desc := item.Description
		if strings.TrimSpace(desc) == "" {
			desc = item.Name
		}
		category := item.Category
		if strings.TrimSpace(category) == "" {
			category = "插件"
		}
		author := manifest.Author
		if author == "" {
			author = "作者未提供"
		}
		sk := pluginSkill{
			ID:           id,
			Name:         item.Name,
			Description:  desc,
			Version:      manifest.Version,
			Trigger:      fmt.Sprintf("安装插件「%s」后，在适合该技能的任务中使用", manifest.Name),
			Category:     category,
			Instructions: item.Instructions,
			OriginalName: item.OriginalName,
			License:      fmt.Sprintf("插件「%s」· %s", manifest.Name, author),
		}
		if err := sk.validate(); err != nil {
			return nil, err
		}
		skills = append(skills, sk)
	}
	return skills, nil
}

// markdown 生成装进 Go 技能库的 SKILL.md。Go 库以 name 为技能 ID 且
// description 只读单行，故 name 写 ID、展示名存 display_name、
// description 折成单行（完整字段仍在 frontmatter 其余行与插件归档里）。
func (sk pluginSkill) markdown() string {
	quote := func(s string) string {
		raw, _ := json.Marshal(s)
		return string(raw)
	}
	desc := strings.Join(strings.Fields(sk.Description), " ")
	if r := []rune(desc); len(r) > 500 {
		desc = string(r[:500])
	}
	return fmt.Sprintf("---\nname: %s\ndescription: %s\nid: %s\ndisplay_name: %s\nversion: %s\ntrigger: %s\ncategory: %s\noriginal_name: %s\nlicense: %s\nscripts: []\nresources: []\n---\n%s\n",
		sk.ID, quote(desc), sk.ID, quote(sk.Name), sk.Version,
		quote(sk.Trigger), quote(sk.Category), quote(sk.OriginalName),
		quote(sk.License), sk.Instructions)
}

// ---------- manifest 解析（manifest_from_bytes） ----------

func pluginManifestFromBytes(name string, raw []byte) (*pluginManifest, error) {
	if len(raw) > 2*1024*1024 {
		return nil, errors.New("插件 manifest 超过 2 MiB")
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".zip") {
		files, err := pluginUnzip(raw)
		if err != nil {
			return nil, err
		}
		manifestRaw, ok := files["plugin.json"]
		if !ok {
			manifestRaw, ok = files["PLUGIN.json"]
		}
		if !ok {
			return nil, errors.New("ZIP 内缺少 plugin.json")
		}
		return pluginDecodeManifest(manifestRaw, "plugin.json 格式无效")
	}
	if !strings.HasSuffix(lower, ".json") {
		return nil, errors.New("上传插件请选择 .json manifest 或包含 plugin.json 的 .zip")
	}
	return pluginDecodeManifest(raw, "插件 manifest 需为有效 JSON")
}

func pluginDecodeManifest(raw []byte, errText string) (*pluginManifest, error) {
	// 必填字段缺失与类型错误都按格式无效处理（serde 同口径）；
	// 未知字段忽略（serde 默认）。
	var probe struct {
		SchemaVersion *uint32               `json:"schema_version"`
		ID            *string               `json:"id"`
		Name          *string               `json:"name"`
		Version       *string               `json:"version"`
		Description   string                `json:"description"`
		Author        string                `json:"author"`
		Category      string                `json:"category"`
		Skills        []pluginSkillManifest `json:"skills"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&probe); err != nil ||
		probe.SchemaVersion == nil || probe.ID == nil ||
		probe.Name == nil || probe.Version == nil || probe.Skills == nil {
		return nil, errors.New(errText)
	}
	// 技能条目 name/instructions 必填（serde 无 default）。
	var rawSkills struct {
		Skills []struct {
			Name         *string `json:"name"`
			Instructions *string `json:"instructions"`
		} `json:"skills"`
	}
	if json.Unmarshal(raw, &rawSkills) != nil {
		return nil, errors.New(errText)
	}
	for _, sk := range rawSkills.Skills {
		if sk.Name == nil || sk.Instructions == nil {
			return nil, errors.New(errText)
		}
	}
	return &pluginManifest{
		SchemaVersion: *probe.SchemaVersion, ID: *probe.ID,
		Name: *probe.Name, Version: *probe.Version,
		Description: probe.Description, Author: probe.Author,
		Category: probe.Category, Skills: probe.Skills,
	}, nil
}

// pluginSafePath 对齐 skills.rs safe_path。
func pluginSafePath(p string) error {
	if p == "" || len(p) > 240 || strings.ContainsRune(p, '\\') ||
		strings.HasPrefix(p, "/") || strings.ContainsFunc(p, unicode.IsControl) {
		return errors.New("包路径无效或越界")
	}
	reserved := map[string]bool{
		"CON": true, "PRN": true, "AUX": true, "NUL": true,
		"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
		"COM6": true, "COM7": true, "COM8": true, "COM9": true,
		"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
		"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	}
	for _, part := range strings.Split(p, "/") {
		device := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if part == "" || part == "." || part == ".." ||
			strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") ||
			strings.ContainsAny(part, ":<>|?*") ||
			strings.EqualFold(part, ".git") || strings.EqualFold(part, ".yanban") ||
			reserved[device] {
			return errors.New("包路径穿越、保留名称或隐藏控制目录被拒绝")
		}
	}
	return nil
}

// pluginValidateFile 对齐 skills.rs validate_file（脚本须 UTF-8，
// 可执行二进制/快捷方式/活动内容拦截）。返回是否脚本。
func pluginValidateFile(p string, raw []byte) (bool, error) {
	if err := pluginSafePath(p); err != nil {
		return false, err
	}
	if len(raw) > 2*1024*1024 {
		return false, errors.New("单文件超过 2 MiB")
	}
	ext := ""
	if i := strings.LastIndexByte(p, '.'); i >= 0 {
		ext = strings.ToLower(p[i+1:])
	}
	script := map[string]bool{
		"py": true, "sh": true, "ps1": true, "js": true, "mjs": true,
		"cjs": true, "rb": true, "bat": true, "cmd": true, "rhai": true,
	}[ext]
	binary := map[string]bool{
		"exe": true, "dll": true, "com": true, "msi": true, "scr": true,
		"so": true, "dylib": true, "apk": true, "jar": true, "wasm": true,
		"lnk": true, "url": true, "vbs": true, "hta": true,
	}[ext]
	if binary || bytes.HasPrefix(raw, []byte("MZ")) ||
		bytes.HasPrefix(raw, []byte("\x7fELF")) ||
		bytes.HasPrefix(raw, []byte("\x00asm")) ||
		bytes.HasPrefix(raw, []byte{0xcf, 0xfa, 0xed, 0xfe}) {
		return false, errors.New("可执行二进制、快捷方式或活动内容被拦截")
	}
	if script && !utf8.Valid(raw) {
		return false, errors.New("脚本必须为 UTF-8 文本")
	}
	return script, nil
}

// pluginUnzip 对齐 skill_store.rs unzip 的限额与校验
// （16 MiB 包体/256 文件/单文件 2 MiB/总量 16 MiB/大小写冲突/符号链接拒绝）。
func pluginUnzip(raw []byte) (map[string][]byte, error) {
	if len(raw) > 16*1024*1024 {
		return nil, errors.New("ZIP 超过16MiB")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, errors.New("ZIP 格式无效")
	}
	if len(zr.File) > 256 {
		return nil, errors.New("ZIP 文件数超过256")
	}
	files := map[string][]byte{}
	seen := map[string]bool{}
	total := 0
	for _, f := range zr.File {
		name := strings.TrimRight(f.Name, "/")
		if err := pluginSafePath(name); err != nil {
			return nil, err
		}
		if seen[strings.ToLower(name)] {
			return nil, errors.New("ZIP 路径重复或大小写冲突")
		}
		seen[strings.ToLower(name)] = true
		if mode := f.Mode(); mode&os.ModeSymlink != 0 ||
			!mode.IsRegular() && !mode.IsDir() {
			return nil, errors.New("ZIP 符号链接/特殊文件被拒绝")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > 2*1024*1024 {
			return nil, errors.New("ZIP 单文件超过2MiB")
		}
		total += int(f.UncompressedSize64)
		if total > 16*1024*1024 {
			return nil, errors.New("ZIP 解压总量超过16MiB")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, errors.New("ZIP 条目不可读或加密")
		}
		body, err := io.ReadAll(io.LimitReader(rc, 2*1024*1024+1))
		rc.Close()
		if err != nil {
			return nil, errors.New("ZIP 解压失败")
		}
		if _, err := pluginValidateFile(name, body); err != nil {
			return nil, err
		}
		files[name] = body
	}
	return files, nil
}

// ---------- 生态 action 接线（plugins_ipc.rs 三命令） ----------

// pluginRegMu 串行化插件注册表读写（注册表每次从磁盘打开，
// 与 Rust 版 Arc<Mutex<PluginStore>> 等价且不新增服务字段）。
var pluginRegMu sync.Mutex

func (s *ecosystemService) pluginStoreDir() string {
	// Rust 版 data_dir/plugins-v1；Go 生态状态文件就在数据目录根下。
	return filepath.Join(filepath.Dir(s.path), "plugins-v1")
}

func (s *ecosystemService) openPluginStore() (*pluginStore, error) {
	return openPluginStore(s.pluginStoreDir())
}

func (s *ecosystemService) actionPluginView(raw json.RawMessage) (any, bool, error) {
	pluginRegMu.Lock()
	defer pluginRegMu.Unlock()
	store, err := s.openPluginStore()
	if err != nil {
		return nil, true, err
	}
	return store.view(), true, nil
}

// pluginUploadBytes 兼容数字数组与 base64 字符串两种字节形状。
func pluginUploadBytes(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("插件文件内容为空")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		for _, enc := range []*base64.Encoding{
			base64.StdEncoding, base64.RawStdEncoding,
			base64.URLEncoding, base64.RawURLEncoding,
		} {
			if body, err := enc.DecodeString(text); err == nil {
				return body, nil
			}
		}
		return nil, errors.New("插件文件内容不是有效的 base64")
	}
	var nums []int
	if json.Unmarshal(raw, &nums) == nil {
		body := make([]byte, len(nums))
		for i, n := range nums {
			if n < 0 || n > 255 {
				return nil, errors.New("插件文件内容无效")
			}
			body[i] = byte(n)
		}
		return body, nil
	}
	return nil, errors.New("插件文件内容无效")
}

func (s *ecosystemService) actionPluginUpload(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Filename string          `json:"filename"`
		Bytes    json.RawMessage `json:"bytes"`
		Content  json.RawMessage `json:"content"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.skills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	payloadRaw := in.Bytes
	if len(payloadRaw) == 0 {
		payloadRaw = in.Content
	}
	payload, err := pluginUploadBytes(payloadRaw)
	if err != nil {
		return nil, true, err
	}
	manifest, err := pluginManifestFromBytes(in.Filename, payload)
	if err != nil {
		return nil, true, err
	}
	if err := validatePluginManifest(manifest); err != nil {
		return nil, true, err
	}
	skills, err := pluginSkillsFromManifest(manifest)
	if err != nil {
		return nil, true, err
	}

	pluginRegMu.Lock()
	defer pluginRegMu.Unlock()
	store, err := s.openPluginStore()
	if err != nil {
		return nil, true, err
	}
	if store.has(manifest.ID) {
		return nil, true, errors.New("插件 ID 已安装，请先移除旧版本")
	}
	// 同 ID 技能已被其他来源占用时先拒绝，避免装一半再回滚出歧义。
	if existing, err := s.skills.list(); err == nil {
		taken := map[string]bool{}
		for _, row := range existing {
			taken[row.ID] = true
		}
		for _, sk := range skills {
			if taken[sk.ID] {
				return nil, true, errors.New("同名来源技能已安装；请先卸载再导入")
			}
		}
	}

	installedIDs := []string{}
	rollback := func() {
		for _, id := range installedIDs {
			_, _ = s.skills.uninstall(id, false)
		}
	}
	for _, sk := range skills {
		info, err := s.skills.installSkillPackage(skillPackageInfo{
			Kind:     "file",
			Location: "plugin:" + manifest.ID,
			Files:    map[string][]byte{"SKILL.md": []byte(sk.markdown())},
		})
		if err != nil {
			rollback()
			if errors.Is(err, os.ErrExist) {
				return nil, true, errors.New("同名来源技能已安装；请先卸载再导入")
			}
			return nil, true, err
		}
		installedIDs = append(installedIDs, info.ID)
	}
	if err := store.archiveManifest(manifest.ID, manifest); err != nil {
		rollback()
		store.removeArchive(manifest.ID)
		return nil, true, err
	}
	now := uint64(time.Now().UnixMilli())
	if s.now != nil {
		now = uint64(s.now().UnixMilli())
	}
	if _, err := store.recordInstall(manifest, installedIDs, now); err != nil {
		rollback()
		store.removeArchive(manifest.ID)
		return nil, true, err
	}
	return store.view(), true, nil
}

func (s *ecosystemService) actionPluginRemove(raw json.RawMessage) (any, bool, error) {
	var in struct {
		PluginID string `json:"plugin_id"`
		PluginId string `json:"pluginId"`
		ID       string `json:"id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := in.PluginID
	if id == "" {
		id = in.PluginId
	}
	if id == "" {
		id = in.ID
	}
	if strings.TrimSpace(id) == "" {
		return nil, true, errors.New("plugin_id is required")
	}

	pluginRegMu.Lock()
	defer pluginRegMu.Unlock()
	store, err := s.openPluginStore()
	if err != nil {
		return nil, true, err
	}
	record, err := store.remove(id)
	if err != nil {
		return nil, true, err
	}
	kept := []string{}
	if s.skills != nil {
		for _, skillID := range record.SkillIDs {
			// 本地改过的副本保留在技能库目录中，不随插件移除被静默删除；
			// 但必须从选择/启用状态摘除，任务工具集里真消失。
			if _, err := s.skills.uninstall(skillID, false); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				kept = append(kept, skillID)
			}
		}
	}
	if len(record.SkillIDs) > 0 {
		s.mu.Lock()
		if st, err := s.loadStateLocked(); err == nil {
			for _, skillID := range record.SkillIDs {
				st.Selection.SkillIDs = removeString(st.Selection.SkillIDs, skillID)
				st.SkillPolicy.AutoMatchDisabled = removeString(st.SkillPolicy.AutoMatchDisabled, skillID)
				for agent, list := range st.SkillPolicy.DisabledAgents {
					if list = removeString(list, skillID); len(list) == 0 {
						delete(st.SkillPolicy.DisabledAgents, agent)
					} else {
						st.SkillPolicy.DisabledAgents[agent] = list
					}
				}
				for agent, list := range st.SkillPolicy.SelectedAgents {
					if list = removeString(list, skillID); len(list) == 0 {
						delete(st.SkillPolicy.SelectedAgents, agent)
					} else {
						st.SkillPolicy.SelectedAgents[agent] = list
					}
				}
			}
			for _, skillID := range kept {
				found := false
				for _, d := range st.SkillPolicy.Disabled {
					if d == skillID {
						found = true
					}
				}
				if !found {
					st.SkillPolicy.Disabled = append(st.SkillPolicy.Disabled, skillID)
				}
			}
			_ = s.saveStateLocked(st)
		}
		s.mu.Unlock()
	}
	store.removeArchive(id)
	view := store.view()
	if len(kept) > 0 {
		return map[string]any{
			"plugins": view.Plugins, "registry_path": view.RegistryPath,
			"kept_modified_skills": kept,
		}, true, nil
	}
	return view, true, nil
}
