package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// 本地/压缩包/Git 技能导入：
// - 必须含合法 SKILL.md（frontmatter 的 name 合法、正文非空），所有文件不执行；
// - 脚本按扩展名标记并隔离保存，scripts_enabled 恒为 false（默认不启用）；
// - 来源（folder/zip/git/file + 本地路径/URL/文件名）写入 receipt 与列表，重启保持；
// - 路径穿越、符号链接、超大文件/包体全部拒绝。

const (
	maxSkillPackageFiles = 200
	maxSkillFileBytes    = 1 << 20
	maxSkillPackageBytes = 8 << 20
)

type skillPackageInfo struct {
	Kind     string
	Location string
	Revision string
	Files    map[string][]byte
	Replace  bool // 更新时允许原子替换同一来源的已安装技能目录
}

func skillSafeRelPath(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if s == "" || len(s) > 240 || strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", errors.New("技能包文件路径不合法")
	}
	if strings.HasPrefix(s, "/") || strings.Contains(s, ":") {
		return "", errors.New("技能包不允许绝对路径：" + raw)
	}
	clean := path.Clean(s)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || clean != strings.TrimPrefix(clean, "./") {
		if clean != strings.TrimPrefix(s, "./") {
			return "", errors.New("技能包包含路径穿越：" + raw)
		}
	}
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("技能包包含路径穿越：" + raw)
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("技能包包含非法路径：" + raw)
		}
	}
	return clean, nil
}

func isSkillScriptPath(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".sh", ".bash", ".zsh", ".ps1", ".bat", ".cmd", ".py", ".js", ".mjs", ".cjs", ".ts",
		".rb", ".pl", ".php", ".exe", ".dll", ".com", ".vbs", ".jar", ".msi", ".scr", ".app":
		return true
	}
	return false
}

func validateSkillManifestText(manifest []byte) (name, desc string, e error) {
	if len(manifest) == 0 || len(manifest) > maxSkillManifest || !utf8.Valid(manifest) || bytes.IndexByte(manifest, 0) >= 0 {
		return "", "", errors.New("SKILL.md 无效、为空或超过 128KB")
	}
	text := strings.ReplaceAll(string(manifest), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", "", errors.New("SKILL.md 缺少开头 --- frontmatter")
	}
	block, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if !ok || strings.TrimSpace(body) == "" {
		return "", "", errors.New("SKILL.md 缺少结束 --- 或技能说明正文为空")
	}
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if len([]rune(v)) > 500 {
			v = string([]rune(v)[:500])
		}
		switch k {
		case "name":
			if name != "" {
				return "", "", errors.New("SKILL.md frontmatter 出现重复 name")
			}
			name = v
		case "description":
			if desc == "" {
				desc = v
			}
		}
	}
	if !skillSegment.MatchString(name) {
		return "", "", errors.New("SKILL.md 的 name 缺失或不合法（仅字母数字开头，允许 . _ -，最长 80）")
	}
	return name, desc, nil
}

// normalizeSkillPackageFiles validates paths/sizes, locates SKILL.md at root or
// inside one common top-level folder, and strips that common folder.
func normalizeSkillPackageFiles(raw map[string][]byte) (map[string][]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("技能包为空")
	}
	if len(raw) > maxSkillPackageFiles {
		return nil, fmt.Errorf("技能包文件数超过上限 %d", maxSkillPackageFiles)
	}
	norm := make(map[string][]byte, len(raw))
	seenLower := map[string]string{}
	total := 0
	for k, v := range raw {
		rel, e := skillSafeRelPath(k)
		if e != nil {
			return nil, e
		}
		low := strings.ToLower(rel)
		if prev, ok := seenLower[low]; ok && prev != rel {
			return nil, errors.New("技能包包含大小写冲突路径：" + prev + " / " + rel)
		}
		seenLower[low] = rel
		if len(v) > maxSkillFileBytes {
			return nil, fmt.Errorf("文件 %s 超过 1MB 上限", rel)
		}
		total += len(v)
		if total > maxSkillPackageBytes {
			return nil, errors.New("技能包总大小超过 8MB 上限")
		}
		norm[rel] = v
	}
	// Locate SKILL.md candidates.
	var candidates []string
	for rel := range norm {
		if strings.EqualFold(path.Base(rel), "skill.md") {
			candidates = append(candidates, rel)
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("技能包缺少 SKILL.md")
	}
	sort.Strings(candidates)
	root := ""
	if len(candidates) == 1 {
		root = path.Dir(candidates[0])
	} else {
		// Prefer root SKILL.md; otherwise only accept one non-root candidate.
		for _, c := range candidates {
			if path.Dir(c) == "." {
				root = "."
				break
			}
		}
		if root == "" {
			return nil, errors.New("技能包包含多个 SKILL.md，无法确定入口")
		}
	}
	if root != "." && root != "" {
		prefix := root + "/"
		for rel := range norm {
			if !strings.HasPrefix(rel, prefix) {
				return nil, errors.New("SKILL.md 不在技能包根目录或统一顶层文件夹内")
			}
		}
		stripped := make(map[string][]byte, len(norm))
		for rel, v := range norm {
			stripped[strings.TrimPrefix(rel, prefix)] = v
		}
		norm = stripped
	}
	if _, ok := norm["SKILL.md"]; !ok {
		// Normalize case to canonical SKILL.md if a root-level skill.md exists.
		for rel, v := range norm {
			if rel != "SKILL.md" && path.Dir(rel) == "." && strings.EqualFold(rel, "skill.md") {
				delete(norm, rel)
				norm["SKILL.md"] = v
				break
			}
		}
	}
	if _, ok := norm["SKILL.md"]; !ok {
		return nil, errors.New("技能包根目录缺少 SKILL.md")
	}
	return norm, nil
}

func (s *skillInstallStore) installSkillPackage(pkg skillPackageInfo) (installedSkillInfo, error) {
	files, e := normalizeSkillPackageFiles(pkg.Files)
	if e != nil {
		return installedSkillInfo{}, e
	}
	// AgentShield 安装前扫描（Rust skill_store::put 同口径）：block 直接拒绝，
	// 不落盘、不执行包内代码。
	shieldFiles := make([]agentShieldFile, 0, len(files))
	for path, body := range files {
		shieldFiles = append(shieldFiles, agentShieldFile{Path: path, Bytes: body})
	}
	if err := agentShieldBlockError(agentShieldScanSkillFiles(shieldFiles, agentShieldOptions{})); err != nil {
		return installedSkillInfo{}, err
	}
	manifest := files["SKILL.md"]
	name, desc, e := validateSkillManifestText(manifest)
	if e != nil {
		return installedSkillInfo{}, e
	}
	kind := strings.TrimSpace(pkg.Kind)
	switch kind {
	case "folder", "zip", "git", "file", "market":
	default:
		return installedSkillInfo{}, errors.New("不支持的技能来源类型")
	}
	location := strings.TrimSpace(pkg.Location)
	revision := strings.ToLower(strings.TrimSpace(pkg.Revision))
	switch kind {
	case "git":
		if !skillCommit.MatchString(revision) {
			return installedSkillInfo{}, errors.New("Git 技能来源缺少合法提交 revision")
		}
	case "market":
		sum := sha256.Sum256(manifest)
		revision = hex.EncodeToString(sum[:])[:40]
	default:
		sum := sha256.Sum256(append(append([]byte{}, manifest...), []byte("\n"+location)...))
		revision = hex.EncodeToString(sum[:])[:40]
	}
	owner, repo := "local", kind
	if kind == "market" {
		owner, repo = "market", "market"
	}
	identity := skillIdentity{Owner: owner, Repo: repo, ID: name, Revision: revision}
	key, e := identity.key()
	if e != nil {
		return installedSkillInfo{}, e
	}
	manifestSum := sha256.Sum256(manifest)
	fileList := make([]string, 0, len(files))
	scripts := []string{}
	for rel := range files {
		fileList = append(fileList, rel)
		if isSkillScriptPath(rel) {
			scripts = append(scripts, rel)
		}
	}
	sort.Strings(fileList)
	sort.Strings(scripts)
	rec := installedSkill{
		skillIdentity:  identity,
		ManifestSHA256: hex.EncodeToString(manifestSum[:]),
		SourceKind:     kind,
		SourceLocation: location,
		Files:          fileList,
		Scripts:        scripts,
		ScriptsEnabled: false,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e = os.MkdirAll(s.root, 0700); e != nil {
		return installedSkillInfo{}, e
	}
	dest := filepath.Join(s.root, key)
	replacing := false
	if _, e = os.Lstat(dest); e == nil {
		// 只允许同一来源原子替换（市场同一来源可重装/更新；Git 更新需显式 Replace）。
		oldRaw, re := os.ReadFile(filepath.Join(dest, "receipt.json"))
		var oldRec installedSkill
		sameSource := re == nil && json.Unmarshal(oldRaw, &oldRec) == nil &&
			oldRec.SourceKind == kind && oldRec.SourceLocation == location && oldRec.ID == name
		allowReplace := sameSource && (pkg.Replace || kind == "market")
		if !allowReplace {
			return installedSkillInfo{}, os.ErrExist
		}
		replacing = true
	} else if !errors.Is(e, os.ErrNotExist) {
		return installedSkillInfo{}, e
	}
	stage, e := os.MkdirTemp(s.root, ".skill-")
	if e != nil {
		return installedSkillInfo{}, e
	}
	defer os.RemoveAll(stage)
	raw, _ := json.Marshal(rec)
	if len(raw) > maxSkillReceipt {
		return installedSkillInfo{}, errors.New("技能包文件清单过大")
	}
	if e = os.WriteFile(filepath.Join(stage, "receipt.json"), raw, 0600); e != nil {
		return installedSkillInfo{}, e
	}
	if e = os.WriteFile(filepath.Join(stage, "SKILL.md"), manifest, 0600); e != nil {
		return installedSkillInfo{}, e
	}
	for rel, data := range files {
		if rel == "SKILL.md" {
			continue
		}
		p := filepath.Join(stage, "files", filepath.FromSlash(rel))
		if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return installedSkillInfo{}, e
		}
		if e = os.WriteFile(p, data, 0600); e != nil {
			return installedSkillInfo{}, e
		}
	}
	if replacing {
		backup := stage + ".old"
		if e = os.Rename(dest, backup); e != nil {
			return installedSkillInfo{}, e
		}
		if e = os.Rename(stage, dest); e != nil {
			_ = os.Rename(backup, dest)
			return installedSkillInfo{}, e
		}
		_ = os.RemoveAll(backup)
	} else if e = os.Rename(stage, dest); e != nil {
		return installedSkillInfo{}, e
	}
	return installedSkillInfo{
		ID: name, Name: name, Description: desc,
		Source: owner + "/" + repo, Owner: owner, Repo: repo, Revision: revision, Key: key,
		SourceKind: kind, SourceLocation: location, Files: fileList, Scripts: scripts, ScriptsEnabled: false,
	}, nil
}

func decodeSkillZip(data []byte, location string) (map[string][]byte, error) {
	if len(data) == 0 || len(data) > maxSkillPackageBytes {
		return nil, errors.New("技能压缩包为空或超过 8MB 上限")
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil {
		return nil, errors.New("技能压缩包格式无效（仅支持 zip）")
	}
	if len(z.File) > maxSkillPackageFiles*2 {
		return nil, errors.New("技能压缩包文件数过多")
	}
	out := map[string][]byte{}
	total := 0
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") || f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 || !f.Mode().IsRegular() {
			return nil, errors.New("技能压缩包不允许符号链接或特殊文件：" + f.Name)
		}
		rel, e := skillSafeRelPath(f.Name)
		if e != nil {
			return nil, e
		}
		if f.UncompressedSize64 > maxSkillFileBytes {
			return nil, fmt.Errorf("压缩包内文件 %s 超过 1MB 上限", rel)
		}
		r, e := f.Open()
		if e != nil {
			return nil, errors.New("读取技能压缩包条目失败")
		}
		raw, e := io.ReadAll(io.LimitReader(r, maxSkillFileBytes+1))
		r.Close()
		if e != nil || len(raw) > maxSkillFileBytes {
			return nil, fmt.Errorf("压缩包内文件 %s 读取失败或超过上限", rel)
		}
		total += len(raw)
		if total > maxSkillPackageBytes {
			return nil, errors.New("技能包总大小超过 8MB 上限")
		}
		if _, dup := out[rel]; dup {
			return nil, errors.New("压缩包包含重复路径：" + rel)
		}
		out[rel] = raw
	}
	_ = location
	return out, nil
}

func readSkillFolderFiles(root string) (map[string][]byte, error) {
	info, e := os.Lstat(root)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("技能文件夹不存在或不是普通目录")
	}
	out := map[string][]byte{}
	total := 0
	count := 0
	e = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("技能文件夹不允许符号链接：" + p)
		}
		fi, e := d.Info()
		if e != nil || !fi.Mode().IsRegular() {
			return errors.New("技能文件夹仅允许普通文件")
		}
		count++
		if count > maxSkillPackageFiles {
			return errors.New("技能文件夹文件数超过上限")
		}
		if fi.Size() > maxSkillFileBytes {
			return fmt.Errorf("文件 %s 超过 1MB 上限", name)
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		raw, e := os.ReadFile(p)
		if e != nil || len(raw) > maxSkillFileBytes {
			return errors.New("读取技能文件失败或超过上限")
		}
		total += len(raw)
		if total > maxSkillPackageBytes {
			return errors.New("技能文件夹总大小超过 8MB 上限")
		}
		out[filepath.ToSlash(rel)] = raw
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

func readSkillPathPackage(localPath string) (skillPackageInfo, error) {
	p := strings.TrimSpace(localPath)
	if p == "" || len(p) > 1024 || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 }) >= 0 {
		return skillPackageInfo{}, errors.New("技能路径为空或不合法")
	}
	info, e := os.Lstat(p)
	if e != nil {
		return skillPackageInfo{}, errors.New("无法读取技能路径：" + e.Error())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return skillPackageInfo{}, errors.New("技能导入不允许符号链接")
	}
	if info.IsDir() {
		files, e := readSkillFolderFiles(p)
		if e != nil {
			return skillPackageInfo{}, e
		}
		abs, _ := filepath.Abs(p)
		return skillPackageInfo{Kind: "folder", Location: abs, Files: files}, nil
	}
	if !info.Mode().IsRegular() || info.Size() > maxSkillPackageBytes {
		return skillPackageInfo{}, errors.New("技能文件不是普通文件或超过 8MB 上限")
	}
	raw, e := os.ReadFile(p)
	if e != nil {
		return skillPackageInfo{}, errors.New("读取技能文件失败")
	}
	abs, _ := filepath.Abs(p)
	if strings.EqualFold(filepath.Ext(p), ".zip") {
		files, e := decodeSkillZip(raw, abs)
		if e != nil {
			return skillPackageInfo{}, e
		}
		return skillPackageInfo{Kind: "zip", Location: abs, Files: files}, nil
	}
	if strings.EqualFold(filepath.Ext(p), ".md") {
		return skillPackageInfo{Kind: "file", Location: abs, Files: map[string][]byte{"SKILL.md": raw}}, nil
	}
	return skillPackageInfo{}, errors.New("仅支持技能文件夹、.zip 压缩包或 SKILL.md 文件")
}

func validateSkillGitURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" || len(u) > 1024 || strings.HasPrefix(u, "-") || strings.ContainsAny(u, " \r\n\t\"'`;$|&<>") {
		return "", errors.New("Git 仓库地址不合法")
	}
	lower := strings.ToLower(u)
	for _, p := range []string{"https://", "http://", "file://", "ssh://", "git://", "git@"} {
		if strings.HasPrefix(lower, p) {
			return u, nil
		}
	}
	return "", errors.New("Git 地址仅支持 https://、http://、ssh://、git:// 或 git@host:repo 形式")
}

func (s *skillInstallStore) importGitSkill(ctx context.Context, url, subdirectory string) (installedSkillInfo, error) {
	repoURL, e := validateSkillGitURL(url)
	if e != nil {
		return installedSkillInfo{}, e
	}
	subdir := strings.TrimSpace(subdirectory)
	subdir = strings.ReplaceAll(subdir, "\\", "/")
	if subdir != "" {
		clean, e := skillSafeRelPath(subdir)
		if e != nil {
			return installedSkillInfo{}, e
		}
		subdir = strings.Trim(clean, "/")
	}
	tmp, e := os.MkdirTemp("", "yanban-skill-git-*")
	if e != nil {
		return installedSkillInfo{}, e
	}
	defer os.RemoveAll(tmp)
	cloneDir := filepath.Join(tmp, "repo")
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	args := []string{"clone", "--depth", "1", "--no-tags", "--single-branch", "--", repoURL, cloneDir}
	out, code, e := runHiddenOutput(cctx, "git", args, []string{"GIT_TERMINAL_PROMPT=0"}, tmp, 60*time.Second)
	if e != nil || code != 0 {
		return installedSkillInfo{}, fmt.Errorf("git clone 失败（exit=%d）：%s", code, limitRunes(strings.TrimSpace(out), 300))
	}
	revOut, code, e := runHiddenOutput(cctx, "git", []string{"-C", cloneDir, "rev-parse", "HEAD"}, nil, tmp, 15*time.Second)
	if e != nil || code != 0 {
		return installedSkillInfo{}, errors.New("无法读取 Git 提交 revision")
	}
	revision := strings.ToLower(strings.TrimSpace(revOut))
	revision = strings.Split(revision, "\n")[0]
	if !skillCommit.MatchString(revision) {
		return installedSkillInfo{}, errors.New("Git revision 格式无效")
	}
	srcDir := cloneDir
	if subdir != "" {
		srcDir = filepath.Join(cloneDir, filepath.FromSlash(subdir))
		absClone, _ := filepath.Abs(cloneDir)
		absSrc, _ := filepath.Abs(srcDir)
		if !strings.HasPrefix(absSrc+string(os.PathSeparator), absClone+string(os.PathSeparator)) {
			return installedSkillInfo{}, errors.New("subdirectory 超出仓库范围")
		}
		if fi, e := os.Lstat(srcDir); e != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return installedSkillInfo{}, errors.New("Git 仓库中找不到指定的 subdirectory")
		}
	}
	files, e := readSkillFolderFiles(srcDir)
	if e != nil {
		return installedSkillInfo{}, e
	}
	location := repoURL
	if subdir != "" {
		location += "::" + subdir
	}
	return s.installSkillPackage(skillPackageInfo{Kind: "git", Location: location, Revision: revision, Files: files})
}

func skillInstallReport(info installedSkillInfo) map[string]any {
	return map[string]any{
		"ok": true, "installed": 1, "rejected": 0,
		"skill_id": info.ID, "skill": info,
		"files": len(info.Files), "scripts": info.Scripts, "scripts_quarantined": len(info.Scripts),
		"scripts_enabled": false,
		"source_kind":     info.SourceKind, "source_location": info.SourceLocation,
		"message": "安装成功；脚本已隔离且默认不启用（未执行任何脚本）",
	}
}

func decodeSkillUploadBytes(filename, b64, content string) ([]byte, error) {
	_ = filename
	if strings.TrimSpace(content) != "" {
		return []byte(content), nil
	}
	raw, e := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if e != nil || len(raw) > maxSkillPackageBytes {
		return nil, errors.New("文件内容不是合法 base64 或超过 8MB 上限")
	}
	return raw, nil
}

func skillPackageFromUploads(files []struct {
	Path    string `json:"path"`
	Bytes   string `json:"bytes"`
	Content string `json:"content"`
}) (map[string][]byte, error) {
	if len(files) == 0 {
		return nil, errors.New("files 不能为空")
	}
	out := make(map[string][]byte, len(files))
	for _, f := range files {
		rel, e := skillSafeRelPath(f.Path)
		if e != nil {
			return nil, e
		}
		raw, e := decodeSkillUploadBytes(rel, f.Bytes, f.Content)
		if e != nil {
			return nil, e
		}
		if _, dup := out[rel]; dup {
			return nil, errors.New("重复文件路径：" + rel)
		}
		out[rel] = raw
	}
	return out, nil
}
