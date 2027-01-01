package main

import (
	"strings"
)

// 窗口共享连接器 key（前端 WIN_CONNS）与后端连接器目录 ID 的映射。
var windowConnectorBackendIDs = map[string]string{
	"github":    "github",
	"txdoc":     "tencent-docs",
	"qqmail":    "qq-mail",
	"cloudbase": "tencent-cloudbase",
	"rea":       "rea-reverse",
}

var backendConnectorWindowKeys = map[string]string{
	"github":            "github",
	"tencent-docs":      "txdoc",
	"qq-mail":           "qqmail",
	"tencent-cloudbase": "cloudbase",
	"rea-reverse":       "rea",
}

// delegationConnectorBackendIDs 把窗口白名单（前端 key 或后端 connector_id）
// 规范化为后端连接器 ID 列表；只接受 5 个合法窗口连接器枚举，去重保序。
func delegationConnectorBackendIDs(keys []string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, raw := range keys {
		k := strings.TrimSpace(raw)
		if k == "" {
			continue
		}
		if id, ok := windowConnectorBackendIDs[k]; ok {
			add(id)
			continue
		}
		if _, ok := backendConnectorWindowKeys[k]; ok {
			add(k)
		}
	}
	return out
}

// normalizeDelegationConnectorKeys 把前端 key 或后端 connector_id 统一成窗口 key 列表。
func normalizeDelegationConnectorKeys(in []string) []string {
	keys := make([]string, 0, len(in))
	for _, raw := range in {
		k := strings.TrimSpace(raw)
		if wk, ok := backendConnectorWindowKeys[k]; ok {
			k = wk
		}
		keys = append(keys, k)
	}
	return normalizeWindowConnectors(keys)
}

// delegationConnectorManifest 生成仅包含本窗口白名单连接器及其工具的提示片段；
// 未在白名单中的连接器绝不出现，避免模型误以为可用全局已授权连接器。
func delegationConnectorManifest(keys []string) string {
	ids := delegationConnectorBackendIDs(keys)
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【本窗口共享连接器】仅以下连接器属于本窗口白名单，窗口内所有成员共同拥有这些连接器权限；未列出的连接器一律不可用，不要假设或虚构其调用结果。")
	for _, id := range ids {
		name, desc := id, ""
		if def, ok := connectorByID(id); ok {
			if strings.TrimSpace(def.Name) != "" {
				name = def.Name
			}
			desc = strings.TrimSpace(def.Description)
		}
		b.WriteString("\n- ")
		b.WriteString(name)
		b.WriteString("（connector_id=")
		b.WriteString(id)
		b.WriteString("）")
		if desc != "" {
			b.WriteString("：")
			b.WriteString(limitRunes(desc, 140))
		}
		tools := connectorToolsFor(id)
		if len(tools) == 0 {
			b.WriteString("；工具由该连接器/MCP 提供")
			continue
		}
		b.WriteString("；可用工具：")
		for i, t := range tools {
			if i >= 12 {
				b.WriteString(" 等")
				break
			}
			if i > 0 {
				b.WriteString("、")
			}
			b.WriteString(t.Name)
			if strings.TrimSpace(t.Description) != "" {
				b.WriteString("（")
				b.WriteString(limitRunes(strings.TrimSpace(t.Description), 60))
				b.WriteString("）")
			}
		}
	}
	b.WriteString("\n调用这些连接器工具时按任务作用域执行（scope=task，key=任务 task_id）；是否获授权以真实连接器状态为准，未授权时如实说明所需授权步骤。")
	return limitRunes(b.String(), 8000)
}

type delegationSkillCandidate struct {
	Name     string
	ID       string
	Source   string
	Priority int
	FS       bool
}

type delegationSkillDoc struct {
	Name   string
	Source string
	Body   string
}

// delegationSkillContext 按 Bot 绑定的技能名/ID 从已安装技能库（文件系统技能优先，
// 其次 GitHub/市场安装包）读取 SKILL.md 正文；只注入当前 Bot 的上下文。
func (s *ecosystemService) delegationSkillContext(names []string) string {
	if s == nil {
		return ""
	}
	queries := normalizeBotSkills(names)
	if len(queries) == 0 {
		return ""
	}
	cands := []delegationSkillCandidate{}
	if s.fsSkills != nil {
		if metas, _ := s.fsSkills.scan(); len(metas) > 0 {
			for _, m := range metas {
				cands = append(cands, delegationSkillCandidate{Name: m.Name, ID: m.ID, Source: "filesystem/" + m.Scope, Priority: m.Priority, FS: true})
			}
		}
	}
	if s.skills != nil {
		if installed, e := s.skills.list(); e == nil {
			for _, sk := range installed {
				cands = append(cands, delegationSkillCandidate{Name: sk.Name, ID: sk.ID, Source: sk.Source, Priority: 0})
			}
		}
	}
	if len(cands) == 0 {
		return ""
	}
	docs := []delegationSkillDoc{}
	used := map[string]bool{}
	var total int
	for _, q := range queries {
		if len(docs) >= 12 || total >= 24000 {
			break
		}
		lq := strings.ToLower(q)
		var picked *delegationSkillCandidate
		for i := range cands {
			c := &cands[i]
			if strings.ToLower(strings.TrimSpace(c.Name)) != lq && strings.ToLower(strings.TrimSpace(c.ID)) != lq {
				continue
			}
			if picked == nil || c.Priority > picked.Priority {
				picked = c
			}
		}
		if picked == nil {
			continue
		}
		key := picked.Source + "|" + picked.ID + "|" + picked.Name
		if used[key] {
			continue
		}
		var body string
		if picked.FS {
			if s.fsSkills == nil {
				continue
			}
			_, text, e := s.fsSkills.readBody(picked.ID)
			if e != nil {
				continue
			}
			body = text
		} else {
			if s.skills == nil {
				continue
			}
			_, text, e := s.skills.resolveByID(picked.ID)
			if e != nil {
				continue
			}
			body = text
		}
		body = limitRunes(strings.TrimSpace(body), 6000)
		if body == "" {
			continue
		}
		used[key] = true
		docs = append(docs, delegationSkillDoc{Name: picked.Name, Source: picked.Source, Body: body})
		total += len([]rune(body))
	}
	if len(docs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("【Bot 绑定技能】以下技能已绑定到本 Bot，任务中优先按这些技能的说明执行：")
	for _, d := range docs {
		b.WriteString("\n\n### 技能：")
		b.WriteString(d.Name)
		if d.Source != "" {
			b.WriteString("（来源：")
			b.WriteString(d.Source)
			b.WriteString("）")
		}
		b.WriteString("\n")
		b.WriteString(d.Body)
	}
	return limitRunes(b.String(), 26000)
}

// delegationExpertContext 按 expert_type/expert_id/expert_name 从专家库解析绑定；
// expert 注入最新 persona 与交付物，team 注入团队分工与成员人设供模型协同。
func (s *ecosystemService) delegationExpertContext(typ, id, name string) string {
	typ = strings.ToLower(strings.TrimSpace(typ))
	id, name = strings.TrimSpace(id), strings.TrimSpace(name)
	if s == nil || s.experts == nil || (typ != "expert" && typ != "team") || (id == "" && name == "") {
		return ""
	}
	st, e := s.experts.read()
	if e != nil {
		return ""
	}
	experts, teams := s.experts.catalog(st, "")
	if typ == "expert" {
		// id 优先；找不到再按名称匹配（含 id/name 都传但 id 不匹配时回退名称）。
		var found *expertView
		for i := range experts {
			if id != "" && strings.EqualFold(experts[i].ID, id) {
				found = &experts[i]
				break
			}
		}
		if found == nil && name != "" {
			for i := range experts {
				if strings.EqualFold(experts[i].Name, name) {
					found = &experts[i]
					break
				}
			}
		}
		if found == nil {
			return ""
		}
		def := found.expertDef
		var b strings.Builder
		b.WriteString("【专家角色增强】")
		b.WriteString(def.Name)
		if strings.TrimSpace(def.Department) != "" {
			b.WriteString("（")
			b.WriteString(strings.TrimSpace(def.Department))
			b.WriteString("）")
		}
		if p := strings.TrimSpace(def.Persona); p != "" {
			b.WriteString("\n")
			b.WriteString(limitRunes(p, 2000))
		}
		if len(def.Deliverables) > 0 {
			b.WriteString("\n【期望交付物】")
			b.WriteString(limitRunes(strings.Join(def.Deliverables, "、"), 400))
		}
		return limitRunes(b.String(), 2800)
	}
	var found *expertTeam
	for i := range teams {
		if id != "" && strings.EqualFold(teams[i].ID, id) {
			found = &teams[i]
			break
		}
		if (id == "" || !strings.EqualFold(teams[i].ID, id)) && name != "" && strings.EqualFold(teams[i].Name, name) {
			if found == nil || id == "" {
				found = &teams[i]
			}
		}
	}
	if found == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("【协作专家团分工】")
	b.WriteString(found.Name)
	if strings.TrimSpace(found.Description) != "" {
		b.WriteString("：")
		b.WriteString(limitRunes(strings.TrimSpace(found.Description), 300))
	}
	for _, m := range found.Members {
		b.WriteString("\n- ")
		if strings.TrimSpace(m.Role) != "" {
			b.WriteString(limitRunes(strings.TrimSpace(m.Role), 120))
			b.WriteString("｜")
		}
		if def, ok := expertInState(st, m.ExpertID); ok {
			b.WriteString(def.Name)
			if p := strings.TrimSpace(def.Persona); p != "" {
				b.WriteString("：")
				b.WriteString(limitRunes(p, 180))
			}
		} else {
			b.WriteString(m.ExpertID)
		}
	}
	if len(found.Deliverables) > 0 {
		b.WriteString("\n【团队交付物】")
		b.WriteString(limitRunes(strings.Join(found.Deliverables, "、"), 300))
	}
	b.WriteString("\n请按以上团内分工协同完成任务，由你统一汇总并按要求输出最终结果。")
	return limitRunes(b.String(), 5000)
}

// delegationPolicyContext 把子任务的执行策略（权限/工作目录/执行器）写进模型上下文。
// 权限以任务级生效档 run.Permission 为准（全树最严），避免子节点按自身声明的宽松档误判。
func delegationPolicyContext(node *delegationNode, run *delegationRun) string {
	if node == nil {
		return ""
	}
	effective := node.Permission
	if run != nil && strings.TrimSpace(run.Permission) != "" {
		effective = run.Permission
	}
	lines := []string{}
	switch n, _ := normalizePermission(effective); n {
	case permReadonly:
		lines = append(lines, "权限：只读（只可读取与检索，不得修改文件、执行写操作或调用写类工具）")
	case permAsk:
		lines = append(lines, "权限：操作前确认（写类操作必须先说明并等待批准，未获批准不得执行）")
	case permAllowAll:
		lines = append(lines, "权限：全部允许（读类与写类操作均可执行，但不得超出工作目录）")
	}
	if w := strings.TrimSpace(node.Workdir); w != "" {
		lines = append(lines, "工作目录："+w+"（读写与命令执行以此为工作目录与边界，不得访问该目录之外的文件）")
	}
	if a := strings.TrimSpace(node.Agent); a != "" {
		lines = append(lines, "执行器："+a)
	}
	if len(lines) == 0 {
		return ""
	}
	return "【任务执行策略】\n" + strings.Join(lines, "\n")
}

func (s *delegationService) delegationContextForNode(run *delegationRun, node *delegationNode) string {
	if s == nil || run == nil || node == nil {
		return ""
	}
	parts := []string{}
	if p := delegationPolicyContext(node, run); p != "" {
		parts = append(parts, p)
	}
	if c := delegationConnectorManifest(run.Connectors); c != "" {
		parts = append(parts, c)
	}
	if s.eco != nil && len(node.Skills) > 0 {
		if sk := s.eco.delegationSkillContext(node.Skills); sk != "" {
			parts = append(parts, sk)
		}
	}
	if s.eco != nil && node.ExpertType != "" {
		if ex := s.eco.delegationExpertContext(node.ExpertType, node.ExpertID, node.ExpertName); ex != "" {
			parts = append(parts, ex)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(parts, "\n\n")
}

// registerDelegationScope 为派活任务建立任务级连接器执行作用域：
// 仅白名单内连接器可用于 scope=task 的工具调用；空列表即不开放任何连接器。
// permission 为任务有效权限（已按全局与子任务取最严）；workdir 为任务工作目录（可空）。
func (s *ecosystemService) registerDelegationScope(taskID string, connectorKeys []string, permission, workdir string) error {
	if s == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	mode := strings.TrimSpace(permission)
	if _, ok := normalizePermission(mode); !ok {
		mode, _ = s.globalPermission()
	}
	return s.setTaskScope(taskID, delegationConnectorBackendIDs(connectorKeys), mode, workdir)
}
