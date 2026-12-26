package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

const maxSkillManifest = 128 << 10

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
}
type skillInstallStore struct {
	root string
	mu   sync.Mutex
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
func (s *skillInstallStore) load(id skillIdentity) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
		if (name == "" && !info.IsDir()) || (name != "" && (!info.Mode().IsRegular() || info.Size() > maxSkillManifest)) {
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
