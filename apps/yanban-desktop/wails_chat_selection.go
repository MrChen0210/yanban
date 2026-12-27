package main

import (
	"errors"
	"strings"
)

// 仅保存选择 ID，每轮重新解析，避免已停用的技能或旧版人设继续生效。
type chatSelection struct {
	ExpertID     string   `json:"expert_id,omitempty"`
	SkillIDs     []string `json:"skill_ids"` // 不带 omitempty：保留显式 [] 清空与 nil 未指定的区别
	ExpertTeamID string   `json:"expert_team_id,omitempty"`
}

func (v chatSelection) empty() bool {
	return v.ExpertID == "" && v.ExpertTeamID == "" && v.SkillIDs == nil
}

// resolveSendSelection 计算本轮生效的选择并判断是否写回会话：
//   - send 显式携带任一选择字段（含 skill_ids:[]）时按整体覆盖语义替换会话旧选择，
//     因此下一轮省略字段不会复活旧 expert/技能；
//   - 会话已有 expert_id 时，仅传 expert_team_id 视为与 create 相同的互斥错误（返回 400）；
//   - 双方都未指定技能时，回落到 ecosystem 当前 selection.skill_ids（UI「选用」）。
func (s *chatStore) resolveSendSelection(stored chatSelection, requested chatSelection) (chatSelection, bool, error) {
	if stored.ExpertID != "" && requested.ExpertTeamID != "" && requested.ExpertID == "" && requested.SkillIDs == nil {
		return chatSelection{}, false, errors.New("expert_id 与 expert_team_id 只能选择一项")
	}
	eff := stored
	changed := false
	if !requested.empty() {
		eff = requested
		changed = true
	}
	if eff.SkillIDs == nil && s.ecosystem != nil {
		s.ecosystem.mu.Lock()
		st, err := s.ecosystem.loadStateLocked()
		s.ecosystem.mu.Unlock()
		if err != nil {
			return chatSelection{}, false, errors.New("生态状态读取失败")
		}
		if len(st.Selection.SkillIDs) > 0 {
			eff.SkillIDs = append([]string{}, st.Selection.SkillIDs...)
		}
	}
	return eff, changed, nil
}

// checkExplicitSlashSkillsEnabled 确保提示词里显式 `/name` 调用的技能未停用：
// 停用技能必须整轮拒绝（400）且零上游请求，而不是静默跳过继续发送。
func (s *chatStore) checkExplicitSlashSkillsEnabled(v chatSelection, prompt string) error {
	if s.ecosystem == nil || s.ecosystem.fsSkills == nil || strings.TrimSpace(prompt) == "" {
		return nil
	}
	rows, _ := s.ecosystem.fsSkills.scan()
	if len(rows) == 0 {
		return nil
	}
	byKey := map[string]string{}
	for _, row := range rows {
		byKey[strings.ToLower(row.ID)] = row.ID
		byKey[strings.ToLower(row.Name)] = row.ID
	}
	explicit := map[string]bool{}
	for _, tok := range strings.Fields(strings.TrimSpace(prompt)) {
		if len(tok) < 2 || (!strings.HasPrefix(tok, "/") && !strings.HasPrefix(tok, "／")) {
			continue
		}
		key := strings.TrimLeft(tok, "/／")
		key = strings.TrimRight(key, ".,;:!?，。；：！？")
		if id, ok := byKey[strings.ToLower(key)]; ok {
			explicit[id] = true
		}
	}
	if len(explicit) == 0 {
		return nil
	}
	s.ecosystem.mu.Lock()
	st, err := s.ecosystem.loadStateLocked()
	s.ecosystem.mu.Unlock()
	if err != nil {
		return errors.New("生态状态读取失败")
	}
	for id := range explicit {
		if hasString(st.SkillPolicy.Disabled, id) || hasString(st.SkillPolicy.DisabledAgents["global"], id) {
			return errors.New("skill is disabled: " + id)
		}
		if v.ExpertID != "" && hasString(st.SkillPolicy.DisabledAgents["expert:"+v.ExpertID], id) {
			return errors.New("skill is disabled for scope expert: " + id)
		}
	}
	return nil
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
	if err := s.checkExplicitSlashSkillsEnabled(v, prompt); err != nil {
		return "", err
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
