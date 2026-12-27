package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BATCH13: expert_team_create —— 前端按团长/成员名称创建专家组团并落盘。
// 支持名称或 ID 解析（内置/自定义/远程缓存专家），团长自动排在首位并默认角色「团长」，
// 保存复用 saveCustomTeam 校验；随后可直接用 start_expert_team 真派发。
func (s *ecosystemService) actionExpertTeamCreate(raw json.RawMessage) (any, bool, error) {
	var in struct {
		TeamID       string          `json:"team_id"`
		ID           string          `json:"id"`
		Name         string          `json:"name"`
		Description  string          `json:"description"`
		AvatarText   string          `json:"avatar_text"`
		AvatarColor  string          `json:"avatar_color"`
		Leader       string          `json:"leader"`
		LeaderName   string          `json:"leader_name"`
		Captain      string          `json:"captain"`
		Lead         string          `json:"lead"`
		Members      json.RawMessage `json:"members"`
		MemberNames  []string        `json:"member_names"`
		Deliverables []string        `json:"deliverables"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.experts == nil {
		return nil, true, errors.New("experts unavailable")
	}
	leader := strings.TrimSpace(in.Leader)
	if leader == "" {
		leader = strings.TrimSpace(in.LeaderName)
	}
	if leader == "" {
		leader = strings.TrimSpace(in.Captain)
	}
	if leader == "" {
		leader = strings.TrimSpace(in.Lead)
	}
	reqs := []expertTeamMemberReq{}
	membersRaw := bytes.TrimSpace(in.Members)
	if len(membersRaw) > 0 && string(membersRaw) != "null" {
		if membersRaw[0] == '[' {
			parsed, err := parseExpertMemberArray(membersRaw)
			if err != nil {
				return nil, true, err
			}
			reqs = append(reqs, parsed...)
		} else if membersRaw[0] == '{' {
			var nested struct {
				Leader     string          `json:"leader"`
				LeaderName string          `json:"leader_name"`
				Captain    string          `json:"captain"`
				Members    json.RawMessage `json:"members"`
			}
			if err := json.Unmarshal(membersRaw, &nested); err != nil {
				return nil, true, errors.New("invalid members object")
			}
			if leader == "" {
				leader = strings.TrimSpace(pickID(pickID(nested.Leader, nested.LeaderName), nested.Captain))
			}
			inner := bytes.TrimSpace(nested.Members)
			if len(inner) > 0 && string(inner) != "null" {
				if inner[0] != '[' {
					return nil, true, errors.New("invalid members: expect array")
				}
				parsed, err := parseExpertMemberArray(inner)
				if err != nil {
					return nil, true, err
				}
				reqs = append(reqs, parsed...)
			}
		} else {
			return nil, true, errors.New("invalid members: expect array of names or {name, expert_id, role} objects")
		}
	}
	for _, n := range in.MemberNames {
		if n = strings.TrimSpace(n); n != "" {
			reqs = append(reqs, expertTeamMemberReq{Name: n})
		}
	}
	return s.saveExpertTeamByName(in.TeamID, in.ID, in.Name, in.Description, in.AvatarText, in.AvatarColor, leader, reqs, in.Deliverables)
}

type expertTeamMemberReq struct {
	ExpertID string
	Name     string
	Role     string
}

func parseExpertMemberArray(raw []byte) ([]expertTeamMemberReq, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errors.New("invalid members: expect array of names or {name, expert_id, role} objects")
	}
	out := make([]expertTeamMemberReq, 0, len(items))
	for _, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || string(item) == "null" {
			continue
		}
		switch item[0] {
		case '"':
			var name string
			if err := json.Unmarshal(item, &name); err != nil {
				return nil, errors.New("invalid member name")
			}
			if strings.TrimSpace(name) != "" {
				out = append(out, expertTeamMemberReq{Name: strings.TrimSpace(name)})
			}
		case '{':
			var obj struct {
				ExpertID string `json:"expert_id"`
				ID       string `json:"id"`
				Name     string `json:"name"`
				Role     string `json:"role"`
			}
			if err := json.Unmarshal(item, &obj); err != nil {
				return nil, errors.New("invalid member object")
			}
			out = append(out, expertTeamMemberReq{ExpertID: pickID(obj.ExpertID, obj.ID), Name: strings.TrimSpace(obj.Name), Role: strings.TrimSpace(obj.Role)})
		default:
			return nil, errors.New("invalid member entry: expect name string or object")
		}
	}
	return out, nil
}

func (s *ecosystemService) saveExpertTeamByName(teamID, id, name, desc, avText, avColor, leader string, reqs []expertTeamMemberReq, deliverables []string) (any, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, true, errors.New("专家团名称 name 不能为空")
	}
	_, views, _, err := s.expertState()
	if err != nil {
		return nil, true, err
	}
	resolve := func(expertID, expertName string) (expertView, error) {
		expertID = strings.TrimSpace(expertID)
		expertName = strings.TrimSpace(expertName)
		if expertID != "" {
			for _, v := range views {
				if v.ID == expertID {
					return v, nil
				}
			}
			return expertView{}, fmt.Errorf("未找到专家：%s", expertID)
		}
		if expertName == "" {
			return expertView{}, errors.New("成员名称不能为空")
		}
		matches := []expertView{}
		for _, v := range views {
			if strings.EqualFold(strings.TrimSpace(v.Name), expertName) || strings.EqualFold(v.ID, expertName) {
				matches = append(matches, v)
			}
		}
		if len(matches) == 0 {
			return expertView{}, fmt.Errorf("未找到专家：%s", expertName)
		}
		if len(matches) > 1 {
			return expertView{}, fmt.Errorf("专家名称重名，请改传 expert_id：%s", expertName)
		}
		return matches[0], nil
	}
	team := expertTeam{
		ID: pickID(teamID, id), Name: name, Description: strings.TrimSpace(desc),
		AvatarText: avText, AvatarColor: avColor, Deliverables: deliverables,
	}
	seen := map[string]bool{}
	add := func(v expertView, role string) {
		if seen[v.ID] {
			return
		}
		seen[v.ID] = true
		team.Members = append(team.Members, expertTeamMember{ExpertID: v.ID, Role: role})
	}
	if leader != "" {
		lv, err := resolve("", strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(leader), "@"), "＠"))
		if err != nil {
			return nil, true, fmt.Errorf("团长解析失败：%w", err)
		}
		add(lv, "团长")
	}
	for _, r := range reqs {
		v, err := resolve(r.ExpertID, strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(r.Name), "@"), "＠"))
		if err != nil {
			return nil, true, err
		}
		if seen[v.ID] {
			continue
		}
		role := strings.TrimSpace(r.Role)
		if role == "" {
			if len(team.Members) == 0 {
				role = "团长"
			} else {
				role = "成员"
			}
		}
		add(v, role)
	}
	if len(team.Members) == 0 {
		return nil, true, errors.New("专家团至少需要 1 名成员（leader 或 members）")
	}
	saved, _, e := s.experts.saveCustomTeam(team)
	if e != nil {
		return nil, true, e
	}
	resolved := []map[string]any{}
	for _, m := range saved.Members {
		expertName := m.ExpertID
		for _, v := range views {
			if v.ID == m.ExpertID {
				expertName = v.Name
				break
			}
		}
		resolved = append(resolved, map[string]any{"expert_id": m.ExpertID, "name": expertName, "role": m.Role})
	}
	leaderID := ""
	leaderName := ""
	if len(saved.Members) > 0 {
		leaderID = saved.Members[0].ExpertID
		for _, r := range resolved {
			if r["expert_id"] == leaderID {
				leaderName, _ = r["name"].(string)
			}
		}
	}
	return map[string]any{
		"ok": true, "team": saved, "team_id": saved.ID,
		"leader":             map[string]any{"expert_id": leaderID, "name": leaderName},
		"members_resolved":   resolved,
		"ready_for_dispatch": true,
		"message":            "专家团已保存并落盘；可调用 start_expert_team（team_id）真实派发",
	}, true, nil
}