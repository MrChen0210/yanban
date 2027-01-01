package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

// BATCH13: skill_create —— 参考 DeepSeek Harness skill-filesystem 的创建入口。
// 参数：name, description, content/body/instructions（或 skill_md/markdown 完整 SKILL.md），scope=custom|project|user，overwrite。
func (s *ecosystemService) actionSkillCreate(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name         string `json:"name"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		Content      string `json:"content"`
		Body         string `json:"body"`
		Instructions string `json:"instructions"`
		Scope        string `json:"scope"`
		SkillMD      string `json:"skill_md"`
		Markdown     string `json:"markdown"`
		Overwrite    bool   `json:"overwrite"`
		// 创建后立即应用启用/自动匹配状态（前端「创建后立即启用」勾选与 auto_match:false）。
		Enabled   *bool `json:"enabled"`
		AutoMatch *bool `json:"auto_match"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.fsSkills == nil {
		return nil, true, errors.New("filesystem skills unavailable")
	}
	name := strings.TrimSpace(pickID(in.Name, in.Title))
	content := in.Content
	if strings.TrimSpace(content) == "" {
		content = in.Body
	}
	if strings.TrimSpace(content) == "" {
		content = in.Instructions
	}
	fullMD := strings.TrimSpace(pickID(in.SkillMD, in.Markdown))
	if fullMD != "" {
		// 完整 SKILL.md：目录名取 name；未传 name 时从 frontmatter 的 name 行推断。
		if name == "" {
			for _, line := range strings.Split(strings.ReplaceAll(fullMD, "\r\n", "\n"), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "name:") {
					name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "name:")), "'\"")
					break
				}
			}
		}
		if name == "" {
			return nil, true, errors.New("name is required")
		}
		gotName, desc, body, err := parseFSSkill(name, []byte(fullMD))
		if err != nil {
			return nil, true, err
		}
		if strings.TrimSpace(in.Description) != "" {
			desc = strings.TrimSpace(in.Description)
		}
		meta, manifest, warnings, err := s.fsSkills.create(gotName, desc, body, in.Scope, in.Overwrite)
		if err != nil {
			return nil, true, err
		}
		return s.skillCreateResponse(meta, manifest, warnings, in.Enabled, in.AutoMatch)
	}
	if name == "" || strings.TrimSpace(in.Description) == "" || strings.TrimSpace(content) == "" {
		return nil, true, errors.New("name, description and content are required")
	}
	// 允许 content 自带 frontmatter（完整 SKILL.md）。
	if strings.HasPrefix(strings.TrimSpace(content), "---") {
		gotName, desc, body, err := parseFSSkill(name, []byte(content))
		if err != nil {
			return nil, true, err
		}
		if strings.TrimSpace(in.Description) != "" {
			desc = strings.TrimSpace(in.Description)
		}
		meta, manifest, warnings, err := s.fsSkills.create(gotName, desc, body, in.Scope, in.Overwrite)
		if err != nil {
			return nil, true, err
		}
		return s.skillCreateResponse(meta, manifest, warnings, in.Enabled, in.AutoMatch)
	}
	meta, manifest, warnings, err := s.fsSkills.create(name, in.Description, content, in.Scope, in.Overwrite)
	if err != nil {
		return nil, true, err
	}
	return s.skillCreateResponse(meta, manifest, warnings, in.Enabled, in.AutoMatch)
}

func (s *ecosystemService) skillCreateResponse(meta filesystemSkillMeta, manifest []byte, warnings []string, enabled, autoMatch *bool) (any, bool, error) {
	s.mu.Lock()
	st, e := s.loadStateLocked()
	if e == nil && (enabled != nil || autoMatch != nil) {
		if enabled != nil {
			if *enabled {
				st.SkillPolicy.Disabled = removeString(st.SkillPolicy.Disabled, meta.ID)
			} else if !hasString(st.SkillPolicy.Disabled, meta.ID) {
				st.SkillPolicy.Disabled = uniqStrings(append(st.SkillPolicy.Disabled, meta.ID))
			}
		}
		if autoMatch != nil {
			if *autoMatch {
				st.SkillPolicy.AutoMatchDisabled = removeString(st.SkillPolicy.AutoMatchDisabled, meta.ID)
			} else if !hasString(st.SkillPolicy.AutoMatchDisabled, meta.ID) {
				st.SkillPolicy.AutoMatchDisabled = uniqStrings(append(st.SkillPolicy.AutoMatchDisabled, meta.ID))
			}
		}
		e = s.saveStateLocked(st)
	}
	s.mu.Unlock()
	if e != nil {
		return nil, true, e
	}
	rows, e := s.installedSkillRows(st)
	if e != nil {
		return nil, true, e
	}
	var row map[string]any
	for _, r := range rows {
		if r["id"] == meta.ID && r["scope"] == meta.Scope {
			row = r
			break
		}
	}
	if row == nil {
		return nil, true, errors.New("created skill not found in installed list")
	}
	sha := meta.SHA256
	return map[string]any{
		"ok": true, "created": true, "skill": row, "skills": rows,
		"path": meta.Path, "scope": meta.Scope, "priority": meta.Priority,
		"revision": sha, "size_bytes": len(manifest), "warnings": warnings,
		"directory_fields": []string{"name", "description"},
		"message":          "技能已创建并出现在已安装列表；/name 显式调用与 description 自动匹配均重新读取 SKILL.md 正文",
	}, true, nil
}

// removeFilesystemSkill 供 uninstall_skill 对文件系统技能做真实目录删除。
func (s *ecosystemService) removeFilesystemSkill(id string) (filesystemSkillMeta, error) {
	if s.fsSkills == nil {
		return filesystemSkillMeta{}, os.ErrNotExist
	}
	return s.fsSkills.remove(id)
}
