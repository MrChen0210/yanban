package main

import (
	"errors"
	"strings"
)

// 仅保存选择 ID，每轮重新解析，避免已停用的技能或旧版人设继续生效。
type chatSelection struct {
	ExpertID     string   `json:"expert_id,omitempty"`
	SkillIDs     []string `json:"skill_ids,omitempty"`
	ExpertTeamID string   `json:"expert_team_id,omitempty"`
}

func (v chatSelection) empty() bool {
	return v.ExpertID == "" && v.ExpertTeamID == "" && v.SkillIDs == nil
}
func (s *chatStore) selectionContext(v chatSelection, prompt string) (string, error) {
	if v.ExpertID != "" && v.ExpertTeamID != "" {
		return "", errors.New("expert_id 与 expert_team_id 只能选择一项")
	}
	if s.ecosystem == nil {
		return "", errors.New("生态服务未就绪")
	}
	if len(v.SkillIDs) > 32 {
		return "", errors.New("技能选择过多")
	}
	for _, id := range v.SkillIDs {
		if strings.TrimSpace(id) == "" {
			return "", errors.New("技能 ID 不能为空")
		}
	}
	prep, err := s.ecosystem.prepareExecution(ecosystemSelection{ExpertID: v.ExpertID, SkillIDs: v.SkillIDs}, prompt)
	if err != nil {
		return "", err
	}
	if v.ExpertTeamID == "" {
		return prep.SystemContext, nil
	}
	team, ok, err := s.ecosystem.resolveTeamDef(v.ExpertTeamID)
	if err != nil {
		return "", err
	}
	if !ok || len(team.Members) == 0 {
		return "", errors.New("未找到专家团或成员")
	}
	var b strings.Builder
	b.WriteString("【专家团】" + team.Name + "，请综合以下成员的专业视角作答，不得声称成员已独立执行。")
	for _, member := range team.Members {
		def, ok, err := s.ecosystem.resolveExpertDef(member.ExpertID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errors.New("专家团成员已失效")
		}
		b.WriteString("\n" + def.Name + "（" + member.Role + "）" + def.Persona)
	}
	b.WriteString("\n" + prep.SystemContext)
	if len([]rune(b.String())) > 16000 {
		return "", errors.New("专家团与技能正文过长，请减少选择")
	}
	return b.String(), nil
}
