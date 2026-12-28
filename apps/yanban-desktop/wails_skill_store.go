package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

const maxSkillManifest = 128 << 10
const maxSkillReceipt = 64 << 10

var skillSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$`)
var skillCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

type skillIdentity struct {
	Owner    string
	Repo     string
	ID       string
	Revision string
}
type installedSkill struct {
	skillIdentity
	ManifestSHA256 string
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceLocation string   `json:"source_location,omitempty"`
	Files          []string `json:"files,omitempty"`
	Scripts        []string `json:"scripts,omitempty"`
	ScriptsEnabled bool     `json:"scripts_enabled,omitempty"`
}
type skillInstallStore struct {
	root string
	mu   sync.Mutex
	// 技能市场/GitHub 下载依赖（nil/空使用真实网络与默认端点，测试可注入本地 TLS mock）
	httpClient      *http.Client
	marketSearchURL string
	githubAPIBase   string
	githubRawBase   string
	getenv          func(string) string
}

func (s skillIdentity) key() (string, error) {
	if !skillSegment.MatchString(s.Owner) || !skillSegment.MatchString(s.Repo) || !skillSegment.MatchString(s.ID) || !skillCommit.MatchString(s.Revision) {
		return "", errors.New("invalid skill identity or source revision")
	}
	// Windows-safe and independent of source-controlled filenames.
	key := sha256.Sum256([]byte(strings.ToLower(s.Owner + "/" + s.Repo + "/" + s.ID)))
	return hex.EncodeToString(key[:]), nil
}
func (s *skillInstallStore) install(identity skillIdentity, manifest []byte) (installedSkill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var none installedSkill
	key, err := identity.key()
	if err != nil {
		return none, err
	}
	if len(manifest) > maxSkillManifest || !utf8.Valid(manifest) {
		return none, errors.New("invalid skill text")
	}
	// AgentShield 安装前扫描：密钥/注入 block 直接拒绝（warn 放行）。
	if err := agentShieldBlockError(agentShieldScanText("SKILL.md", string(manifest))); err != nil {
		return none, err
	}
	text := strings.ReplaceAll(string(manifest), "\r\n", "\n")
	first, rest, found := strings.Cut(text, "\n---\n")
	if !found || !strings.HasPrefix(first, "---\n") || strings.TrimSpace(rest) == "" {
		return none, errors.New("missing skill metadata or instructions")
	}
	gotName := ""
	for _, line := range strings.Split(first, "\n")[1:] {
		name, value, ok := strings.Cut(line, ":")
		if ok && name == "name" {
			if gotName != "" {
				return none, errors.New("duplicate skill name")
			}
			gotName = strings.Trim(strings.TrimSpace(value), "'\"")
		}
	}
	if gotName != identity.ID {
		return none, errors.New("skill name does not match selected entry")
	}
	sum := sha256.Sum256(manifest)
	rec := installedSkill{skillIdentity: identity, ManifestSHA256: hex.EncodeToString(sum[:])}
	if err = os.MkdirAll(s.root, 0700); err != nil {
		return none, err
	}
	dest := filepath.Join(s.root, key)
	if _, err = os.Lstat(dest); err == nil {
		return none, os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return none, err
	}
	stage, err := os.MkdirTemp(s.root, ".skill-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(stage)
	serialized, err := json.Marshal(rec)
	if err != nil {
		return none, err
	}
	if err = os.WriteFile(filepath.Join(stage, "receipt.json"), serialized, 0600); err != nil {
		return none, err
	}
	if err = os.WriteFile(filepath.Join(stage, "SKILL.md"), manifest, 0600); err != nil {
		return none, err
	}
	if err = os.Rename(stage, dest); err != nil {
		return none, err
	}
	return rec, nil
}

type installedSkillInfo struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Source         string   `json:"source"`
	Owner          string   `json:"owner"`
	Repo           string   `json:"repo"`
	Revision       string   `json:"revision"`
	Key            string   `json:"key"`
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceLocation string   `json:"source_location,omitempty"`
	Files          []string `json:"files,omitempty"`
	Scripts        []string `json:"scripts,omitempty"`
	ScriptsEnabled bool     `json:"scripts_enabled"`
}

// parseSkillMeta reads the YAML-like frontmatter written by skills.sh/packages.
func parseSkillMeta(manifest string) (string, string) {
	text := strings.ReplaceAll(manifest, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", ""
	}
	rest := strings.TrimPrefix(text, "---\n")
	block, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return "", ""
	}
	name, desc := "", ""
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
			if name == "" {
				name = v
			}
		case "description":
			if desc == "" {
				desc = v
			}
		}
	}
	return name, desc
}

func (s *skillInstallStore) listLocked() ([]installedSkillInfo, error) {
	items, e := os.ReadDir(s.root)
	if errors.Is(e, os.ErrNotExist) {
		return []installedSkillInfo{}, nil
	}
	if e != nil {
		return nil, e
	}
	out := []installedSkillInfo{}
	for _, d := range items {
		if !d.IsDir() || len(d.Name()) != 64 {
			continue
		}
		p := filepath.Join(s.root, d.Name(), "receipt.json")
		info, e := os.Lstat(p)
		if e != nil || !info.Mode().IsRegular() || info.Size() > maxSkillReceipt {
			continue
		}
		raw, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		var v installedSkill
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		key, e := v.skillIdentity.key()
		if e != nil || key != d.Name() {
			continue
		}
		body, e := s.loadLocked(v.skillIdentity)
		if e != nil {
			continue
		}
		name, desc := parseSkillMeta(body)
		if name == "" {
			name = v.ID
		}
		out = append(out, installedSkillInfo{
			ID: v.ID, Name: name, Description: desc,
			Source: v.Owner + "/" + v.Repo, Owner: v.Owner, Repo: v.Repo,
			Revision: v.Revision, Key: key,
			SourceKind: v.SourceKind, SourceLocation: v.SourceLocation,
			Files: append([]string{}, v.Files...), Scripts: append([]string{}, v.Scripts...),
			ScriptsEnabled: v.ScriptsEnabled,
		})
		if len(out) >= 200 {
			break
		}
	}
	return out, nil
}

func (s *skillInstallStore) list() ([]installedSkillInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

// resolveByID returns the unique installed skill for id and its manifest text.
func (s *skillInstallStore) resolveByID(id string) (installedSkillInfo, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.listLocked()
	if err != nil {
		return installedSkillInfo{}, "", err
	}
	var found *installedSkillInfo
	for i := range rows {
		if rows[i].ID == id {
			if found != nil {
				return installedSkillInfo{}, "", errors.New("skill id is ambiguous across multiple sources")
			}
			found = &rows[i]
		}
	}
	if found == nil {
		return installedSkillInfo{}, "", os.ErrNotExist
	}
	body, err := s.loadLocked(skillIdentity{Owner: found.Owner, Repo: found.Repo, ID: found.ID, Revision: found.Revision})
	if err != nil {
		return installedSkillInfo{}, "", err
	}
	return *found, body, nil
}

// uninstall removes an installed skill directory after verifying its receipt and
// manifest digest. Modified skills require force=true; nothing is executed.
func (s *skillInstallStore) uninstall(id string, force bool) (installedSkillInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items, e := os.ReadDir(s.root)
	if errors.Is(e, os.ErrNotExist) {
		return installedSkillInfo{}, os.ErrNotExist
	}
	if e != nil {
		return installedSkillInfo{}, e
	}
	var found *installedSkillInfo
	var foundDir string
	for _, d := range items {
		if !d.IsDir() || len(d.Name()) != 64 {
			continue
		}
		dir := filepath.Join(s.root, d.Name())
		recRaw, e := os.ReadFile(filepath.Join(dir, "receipt.json"))
		if e != nil || len(recRaw) > maxSkillReceipt {
			continue
		}
		var rec installedSkill
		if json.Unmarshal(recRaw, &rec) != nil || rec.ID != id {
			continue
		}
		key, ke := rec.skillIdentity.key()
		if ke != nil || key != d.Name() {
			continue
		}
		if found != nil {
			return installedSkillInfo{}, errors.New("skill id is ambiguous across multiple sources")
		}
		body, be := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if be != nil || len(body) > maxSkillManifest {
			return installedSkillInfo{}, errors.New("installed skill files are unreadable")
		}
		if !force && fmt.Sprintf("%x", sha256.Sum256(body)) != rec.ManifestSHA256 {
			return installedSkillInfo{}, errors.New("installed skill has been modified; pass force=true to delete it")
		}
		name, desc := parseSkillMeta(string(body))
		if name == "" {
			name = rec.ID
		}
		info := installedSkillInfo{
			ID: rec.ID, Name: name, Description: desc,
			Source: rec.Owner + "/" + rec.Repo, Owner: rec.Owner, Repo: rec.Repo,
			Revision: rec.Revision, Key: key,
			SourceKind: rec.SourceKind, SourceLocation: rec.SourceLocation,
			Files: append([]string{}, rec.Files...), Scripts: append([]string{}, rec.Scripts...),
			ScriptsEnabled: rec.ScriptsEnabled,
		}
		found, foundDir = &info, dir
	}
	if found == nil {
		return installedSkillInfo{}, os.ErrNotExist
	}
	st, e := os.Lstat(foundDir)
	if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return installedSkillInfo{}, errors.New("invalid installed skill directory")
	}
	if err := os.RemoveAll(foundDir); err != nil {
		return installedSkillInfo{}, err
	}
	return *found, nil
}

func (s *skillInstallStore) load(id skillIdentity) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked(id)
}

func (s *skillInstallStore) loadLocked(id skillIdentity) (string, error) {
	key, err := id.key()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.root, key)
	for _, name := range []string{"", "receipt.json", "SKILL.md"} {
		info, e := os.Lstat(filepath.Join(dir, name))
		if e != nil {
			return "", e
		}
		limit := int64(maxSkillManifest)
		if name == "receipt.json" {
			limit = maxSkillReceipt
		}
		if (name == "" && !info.IsDir()) || (name != "" && (!info.Mode().IsRegular() || info.Size() > limit)) {
			return "", errors.New("invalid locally installed skill")
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err != nil {
		return "", err
	}
	var rec installedSkill
	if err = json.Unmarshal(b, &rec); err != nil || rec.skillIdentity != id {
		return "", errors.New("installed skill revision does not match")
	}
	body, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(body)) != rec.ManifestSHA256 {
		return "", errors.New("installed skill has been changed")
	}
	return string(body), nil
}
