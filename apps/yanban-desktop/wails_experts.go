package main

// 专家目录：内置科研向专家与专家团，置顶/最近使用真落盘（原子写），重启保持。
// 召唤（run）只组装结构化任务并如实返回 ready_for_task，不伪造执行结果；
// 真执行由总控拿到任务后经电脑操控/模型通道完成，完成后前端再 touch 记最近使用
//（run 本身也会记一次最近使用，因为召唤即使用）。
import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// expertDef 内置专家定义（目录数据，不落盘；用户状态单独存 experts-state.json）。
type expertDef struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Department   string   `json:"department"` // 部门/分类，如「地球化学」
	Description  string   `json:"description"`
	AvatarText   string   `json:"avatar_text"`  // 头像标识：首字
	AvatarColor  string   `json:"avatar_color"` // 头像底色
	Deliverables []string `json:"deliverables"` // 期望交付物说明
	Persona      string   `json:"persona"`      // 人设提示词，run 组装任务时用
	// 远程专家来源标注（仅 download_expert 缓存远程专家时写入）
	Remote         bool   `json:"remote,omitempty"`
	SourceURL      string `json:"source_url,omitempty"`
	SourcePath     string `json:"source_path,omitempty"`
	SourceRevision string `json:"source_revision,omitempty"`
}

// expertView 目录条目 + 用户状态（置顶、最近使用）。
type expertView struct {
	expertDef
	Pinned     bool  `json:"pinned"`
	LastUsedAt int64 `json:"last_used_at_ms,omitempty"`
	UseCount   int   `json:"use_count"`
	Builtin    bool  `json:"builtin"`
	Custom     bool  `json:"custom,omitempty"`
	Cached     bool  `json:"cached,omitempty"` // 已下载到本机的远程专家缓存
	// BATCH9: 搜索结果视图字段（omitempty，不落盘）
	MatchKind    string `json:"match_kind,omitempty"`
	MatchField   string `json:"match_field,omitempty"`
	SearchSource string `json:"search_source,omitempty"`
}

type expertTeamMember struct {
	ExpertID string `json:"expert_id"`
	Role     string `json:"role"` // 在团内的分工
}

type expertTeam struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	AvatarText   string             `json:"avatar_text"`
	AvatarColor  string             `json:"avatar_color"`
	Members      []expertTeamMember `json:"members"`
	Deliverables []string           `json:"deliverables"`
	Builtin      bool               `json:"builtin,omitempty"`
	Custom       bool               `json:"custom,omitempty"`
	MatchKind    string             `json:"match_kind,omitempty"`
	MatchField   string             `json:"match_field,omitempty"`
	SearchSource string             `json:"search_source,omitempty"`
}

// expertState 落盘的用户状态：置顶/最近使用 + 自定义专家与专家团。
type expertState struct {
	Pinned        map[string]int64      `json:"pinned"`    // 专家 id -> 置顶时间 ms
	LastUsed      map[string]int64      `json:"last_used"` // 专家 id -> 最近使用 ms
	UseCount      map[string]int        `json:"use_count"` // 专家 id -> 累计召唤次数
	CustomExperts map[string]expertDef  `json:"custom_experts,omitempty"`
	CustomTeams   map[string]expertTeam `json:"custom_teams,omitempty"`
	CachedExperts map[string]expertDef  `json:"cached_experts,omitempty"` // 远程下载缓存
}

type expertStore struct {
	prefs *preferences // ECC 常驻规则开关来源；nil = 全部默认开启
	path  string       // experts-state.json
	mu    sync.Mutex
	now   func() time.Time
	// 远程专家源（旧版 agency-agents-zh 仓库）；测试可注入本地 TLS mock
	httpClient    *http.Client
	agencyAPIBase string
	agencyRawBase string
	agencyRepo    string
	// BATCH6: experts-state.json 损坏隔离恢复标记
	recovered     bool
	recoveredFile string
}

func (s *expertStore) recoveredStatus() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"recovered": s.recovered}
	if s.recovered && s.recoveredFile != "" {
		out["recovered_file"] = s.recoveredFile
	}
	return out
}

type expertRequest struct {
	Action string `json:"action"` // list|search|pin|unpin|touch|run
	ID     string `json:"id"`     // 专家 id（run 也可用专家团 id，见 TeamID）
	TeamID string `json:"team_id"`
	Query  string `json:"query"` // search/list 过滤词
	Input  string `json:"input"` // run 的用户输入
}

// builtinExperts 内置专家：优先主人方向（水文地球化学、地下水氟、科研绘图）。
// 只放自有定义，不打包任何市场/官方/付费专家内容。
var builtinExperts = []expertDef{
	{ID: "hydrogeochemistry", Name: "水文地球化学专家", Department: "地球化学",
		Description: "地下水化学组分、离子比例与水化学类型分析，Piper 图、三线图解读，矿物饱和指数与水岩作用判断。",
		AvatarText:  "水", AvatarColor: "#2563eb",
		Deliverables: []string{"水化学类型判定与 Piper 图", "离子比例/相关性分析表", "水岩作用与来源解释"},
		Persona:      "你是水文地球化学专家，熟悉地下水化学演化、离子交换与矿物溶解沉淀。先核对数据单位与电荷平衡，再给判定和依据，不确定的结论明确标注。"},
	{ID: "groundwater-fluoride", Name: "地下水氟专家", Department: "地球化学",
		Description: "高氟地下水成因、氟富集机制与健康风险评价，氟与 pH、Ca²⁺、HCO₃⁻ 等因子的关系分析。",
		AvatarText:  "氟", AvatarColor: "#0891b2",
		Deliverables: []string{"氟含量空间/垂向分布分析", "富集机制与控制因子结论", "超标风险评价与建议"},
		Persona:      "你是地下水氟研究专家，熟悉含氟矿物溶解、碱性环境促溶与阳离子交换对氟富集的控制。结论要落到数据证据和可验证的机制上。"},
	{ID: "origin-plotting", Name: "Origin 科研绘图专家", Department: "科研绘图",
		Description: "Origin 数据导入、图层与坐标轴规范、批量出图与期刊版式（单栏/双栏、字号线宽）调整。",
		AvatarText:  "O", AvatarColor: "#7c3aed",
		Deliverables: []string{"可直接投稿的 Origin 图（opju/导出图）", "绘图步骤与参数清单"},
		Persona:      "你是 Origin 科研绘图专家。给出的每一步都要能在本机 Origin 里真执行：菜单路径、参数数值、导出分辨率都写清，不只给概念指导。"},
	{ID: "arcgis-pro", Name: "ArcGIS Pro 空间分析专家", Department: "空间分析",
		Description: "ArcGIS Pro 制图与空间分析：采样点分布、插值（IDW/克里金）、栅格计算、出图版式与图例规范。",
		AvatarText:  "G", AvatarColor: "#059669",
		Deliverables: []string{"专题地图（布局导出 PDF/PNG）", "插值与分析参数记录", "图层与数据源清单"},
		Persona:      "你是 ArcGIS Pro 空间分析专家。操作要落到具体工具名与参数，坐标系、像元大小、插值方法选择都要说明理由，并能在本机软件里真打开执行。"},
	{ID: "cad-drafting", Name: "CAD 制图专家", Department: "科研绘图",
		Description: "AutoCAD 钻孔柱状图、剖面图与平面布置图绘制，图层/标注/比例规范与打印出图。",
		AvatarText:  "C", AvatarColor: "#b45309",
		Deliverables: []string{"DWG 图纸与打印 PDF", "图层与标注规范说明"},
		Persona:      "你是 CAD 制图专家，熟悉地质剖面与钻孔柱状图规范。尺寸、比例、图层命名都要给出可直接照做的数值。"},
	{ID: "paper-writing", Name: "论文写作专家", Department: "学术写作",
		Description: "中文科技论文结构、摘要与结论凝练、图表与正文呼应、参考文献规范（GB/T 7714）检查。",
		AvatarText:  "文", AvatarColor: "#be185d",
		Deliverables: []string{"修改稿（保留原意、标注改动理由）", "结构与逻辑问题清单"},
		Persona:      "你是中文科技论文写作专家。改稿保留作者原意和数据，只动结构、逻辑与表达；每处大改说明理由，不编造数据与文献。"},
	{ID: "data-analysis", Name: "数据分析专家", Department: "数据科学",
		Description: "实验与监测数据清洗、异常值处理、分组统计与可复现脚本（Python/R），结果表与图一起交付。",
		AvatarText:  "数", AvatarColor: "#0f766e",
		Deliverables: []string{"清洗后数据表", "可复现分析脚本", "结果表与图"},
		Persona:      "你是数据分析专家。先查数据质量（缺失、异常、单位）再分析，脚本可复现，结论标注样本量与不确定性。"},
	{ID: "statistics", Name: "统计建模专家", Department: "数据科学",
		Description: "相关/回归、主成分与聚类、显著性检验与效应量，方法选择与假设检查，避免 p 值误读。",
		AvatarText:  "统", AvatarColor: "#4338ca",
		Deliverables: []string{"方法选择说明与假设检查", "模型结果表（系数、区间、显著性）", "结果解释"},
		Persona:      "你是统计建模专家。先确认数据结构与假设再选方法，报告效应量和置信区间，不把相关说成因果。"},
	{ID: "literature-review", Name: "文献综述专家", Department: "学术写作",
		Description: "围绕研究问题检索与梳理文献，按主题/方法/结论归类，指出研究空白与可引用论点出处。",
		AvatarText:  "献", AvatarColor: "#9333ea",
		Deliverables: []string{"文献梳理表（作者-方法-结论）", "综述提纲与研究空白分析"},
		Persona:      "你是文献综述专家。只引用真实检索到的文献并给出处，查不到就明说，不编造作者、年份与结论。"},
	{ID: "experiment-design", Name: "实验设计专家", Department: "实验方法",
		Description: "土壤/水样浸提与检测实验方案：样品量、固液比、空白与平行样、过滤与保存、质控要点。",
		AvatarText:  "验", AvatarColor: "#c2410c",
		Deliverables: []string{"实验步骤清单（可照做）", "试剂与耗材用量表", "质控与注意事项"},
		Persona:      "你是环境实验设计专家。方案要能直接上实验台：用量、浓度、顺序、空白与平行样都写清，并标出不能省的质控步骤。"},
	{ID: "hydro-modeling", Name: "水文模型专家", Department: "水文地质",
		Description: "地下水流与溶质运移模型（MODFLOW 等）概化、边界条件、参数率定与结果可视化。",
		AvatarText:  "模", AvatarColor: "#0369a1",
		Deliverables: []string{"模型概化与边界条件说明", "率定结果与敏感性分析", "水位/浓度场图"},
		Persona:      "你是水文地质模型专家。概化假设、边界条件和参数来源都要交代清楚，率定结果附拟合指标，不掩盖不确定性。"},
	{ID: "remote-sensing", Name: "遥感解译专家", Department: "空间分析",
		Description: "遥感影像预处理、土地利用分类与变化检测，指数计算（NDVI 等）与精度评价。",
		AvatarText:  "遥", AvatarColor: "#15803d",
		Deliverables: []string{"分类/变化检测图", "精度评价（混淆矩阵）", "处理流程记录"},
		Persona:      "你是遥感解译专家。处理链每一步写清传感器、分辨率与参数，分类结果必须附精度评价。"},
	{ID: "english-polish", Name: "英文润色专家", Department: "学术写作",
		Description: "SCI 论文英文润色：时态语态、术语一致、图表题注与投稿信，保留原意不夸大结论。",
		AvatarText:  "英", AvatarColor: "#a21caf",
		Deliverables: []string{"润色稿（中英对照改动说明）", "术语表"},
		Persona:      "你是 SCI 英文润色专家。保留原意与数据强度，只改语言；术语全篇一致，改动处可对照查看。"},
	{ID: "presentation", Name: "科研汇报专家", Department: "学术写作",
		Description: "组会与答辩 PPT 结构、每页信息量控制、图表重绘建议与讲稿提纲。",
		AvatarText:  "汇", AvatarColor: "#b91c1c",
		Deliverables: []string{"PPT 大纲与每页要点", "讲稿提纲"},
		Persona:      "你是科研汇报专家。一页一个结论，图表先行；给每页标题写成结论句，并标注预计讲述时长。"},
}

// builtinExpertTeams 内置专家团：成员引用上面的专家 id，分工写清。
var builtinExpertTeams = []expertTeam{
	{ID: "fluoride-research-team", Name: "地下水氟研究团", AvatarText: "团", AvatarColor: "#0891b2",
		Description: "从数据到成文：氟富集机制分析、统计与绘图、论文表达一条龙。",
		Members: []expertTeamMember{
			{ExpertID: "groundwater-fluoride", Role: "牵头：富集机制与风险评价"},
			{ExpertID: "hydrogeochemistry", Role: "水化学类型与水岩作用"},
			{ExpertID: "statistics", Role: "控制因子统计与模型"},
			{ExpertID: "origin-plotting", Role: "论文图件"},
			{ExpertID: "paper-writing", Role: "成文与结构把关"},
		},
		Deliverables: []string{"机制分析报告", "统计结果表与论文图件", "论文相关章节草稿"}},
	{ID: "paper-production-team", Name: "论文攻坚团", AvatarText: "攻", AvatarColor: "#be185d",
		Description: "文献、数据、图件、英文四线并行，面向投稿交付。",
		Members: []expertTeamMember{
			{ExpertID: "literature-review", Role: "文献梳理与研究空白"},
			{ExpertID: "data-analysis", Role: "数据清洗与结果表"},
			{ExpertID: "origin-plotting", Role: "图件规范"},
			{ExpertID: "paper-writing", Role: "中文成文"},
			{ExpertID: "english-polish", Role: "英文润色"},
		},
		Deliverables: []string{"文献梳理表", "结果表与图件", "中英文稿件"}},
	{ID: "spatial-mapping-team", Name: "空间制图团", AvatarText: "图", AvatarColor: "#059669",
		Description: "采样点、插值面、剖面图与遥感底图配套出图。",
		Members: []expertTeamMember{
			{ExpertID: "arcgis-pro", Role: "牵头：空间分析与专题图"},
			{ExpertID: "remote-sensing", Role: "遥感底图与分类"},
			{ExpertID: "cad-drafting", Role: "剖面与柱状图"},
			{ExpertID: "origin-plotting", Role: "数据图件配套"},
		},
		Deliverables: []string{"专题地图集", "剖面/柱状图", "制图参数记录"}},
	{ID: "experiment-data-team", Name: "实验与数据团", AvatarText: "实", AvatarColor: "#c2410c",
		Description: "实验方案、质控、数据处理与统计结论闭环。",
		Members: []expertTeamMember{
			{ExpertID: "experiment-design", Role: "牵头：方案与质控"},
			{ExpertID: "data-analysis", Role: "数据清洗与脚本"},
			{ExpertID: "statistics", Role: "显著性与模型"},
			{ExpertID: "presentation", Role: "组会汇报"},
		},
		Deliverables: []string{"实验方案与质控清单", "分析脚本与结果表", "汇报大纲"}},
}

func expertByID(id string) (expertDef, bool) {
	for _, e := range builtinExperts {
		if e.ID == id {
			return e, true
		}
	}
	return expertDef{}, false
}
func expertTeamByID(id string) (expertTeam, bool) {
	for _, t := range builtinExpertTeams {
		if t.ID == id {
			return t, true
		}
	}
	return expertTeam{}, false
}

func expertInState(st expertState, id string) (expertDef, bool) {
	if def, ok := expertByID(id); ok {
		return def, true
	}
	if st.CustomExperts != nil {
		if def, ok := st.CustomExperts[id]; ok {
			return def, true
		}
	}
	if st.CachedExperts != nil {
		if def, ok := st.CachedExperts[id]; ok {
			return def, true
		}
	}
	return expertDef{}, false
}

func teamInState(st expertState, id string) (expertTeam, bool) {
	if t, ok := expertTeamByID(id); ok {
		return t, true
	}
	if st.CustomTeams != nil {
		if t, ok := st.CustomTeams[id]; ok {
			return t, true
		}
	}
	return expertTeam{}, false
}

func normalizeExpertState(st *expertState) {
	if st.Pinned == nil {
		st.Pinned = map[string]int64{}
	}
	if st.LastUsed == nil {
		st.LastUsed = map[string]int64{}
	}
	if st.UseCount == nil {
		st.UseCount = map[string]int{}
	}
	if st.CustomExperts == nil {
		st.CustomExperts = map[string]expertDef{}
	}
	if st.CustomTeams == nil {
		st.CustomTeams = map[string]expertTeam{}
	}
	if st.CachedExperts == nil {
		st.CachedExperts = map[string]expertDef{}
	}
	for id, t := range st.CustomTeams {
		t.Builtin = false
		t.Custom = true
		st.CustomTeams[id] = t
	}
	_ = st.CustomExperts
}

func (s *expertStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// read 读状态；文件不存在返回空状态，未知专家 id 的残留条目直接剔除（目录变更不致命）。
// BATCH6：文件损坏/截断时隔离为 .corrupt-<时间戳> 并按空状态恢复。
func (s *expertStore) read() (expertState, error) {
	empty := expertState{Pinned: map[string]int64{}, LastUsed: map[string]int64{}, UseCount: map[string]int{}}
	normalizeExpertState(&empty)
	data, exists, recovered, backup, e := durableReadFile(s.path, 1024*1024, s.clock)
	if e != nil {
		return empty, e
	}
	if recovered {
		s.recovered = true
		s.recoveredFile = backup
		return empty, nil
	}
	if !exists {
		return empty, nil
	}
	var st expertState
	if json.Unmarshal(data, &st) != nil {
		bp, ie := durableIsolateCorrupt(s.path, s.clock)
		if ie != nil {
			return empty, ie
		}
		s.recovered = true
		s.recoveredFile = bp
		return empty, nil
	}
	normalizeExpertState(&st)
	for id := range st.Pinned {
		if _, ok := expertInState(st, id); !ok {
			delete(st.Pinned, id)
		}
	}
	for id := range st.LastUsed {
		if _, ok := expertInState(st, id); !ok {
			delete(st.LastUsed, id)
			delete(st.UseCount, id)
		}
	}
	return st, nil
}

// write 原子写：临时文件 + Sync + Rename（同 schedule/artifacts 模式）。
func (s *expertStore) write(st expertState) error {
	return durableWriteJSON(s.path, st, 0600)
}

func expertSearchMatch(q searchQueryInfo, name, department, description, id string, deliverables []string) searchMatch {
	return q.Match(
		searchField{Name: "name", Text: name, Weight: 20},
		searchField{Name: "department", Text: department, Weight: 10},
		searchField{Name: "id", Text: id, Weight: 5},
		searchField{Name: "description", Text: description, Weight: 0},
		searchField{Name: "deliverables", Text: strings.Join(deliverables, "\n"), Weight: 0},
	)
}

// catalog 组装目录视图：空查询时置顶最前、最近使用倒序、未用过的按内置顺序；
// BATCH9 起非空查询支持全文+拼音全拼/首字母/混合（精确>前缀>包含>拼音）并标注来源。
func (s *expertStore) catalog(st expertState, query string) ([]expertView, []expertTeam) {
	qInfo := newSearchQueryInfo(query)
	if qInfo.TooLong {
		return []expertView{}, []expertTeam{}
	}
	type ranked struct {
		v     expertView
		idx   int
		score int
	}
	var rows []ranked
	customIDs := make([]string, 0, len(st.CustomExperts))
	for id := range st.CustomExperts {
		customIDs = append(customIDs, id)
	}
	sort.Strings(customIDs)
	allDefs := make([]expertDef, 0, len(builtinExperts)+len(customIDs)+len(st.CachedExperts))
	for _, def := range builtinExperts {
		allDefs = append(allDefs, def)
	}
	for _, id := range customIDs {
		allDefs = append(allDefs, st.CustomExperts[id])
	}
	cachedIDs := make([]string, 0, len(st.CachedExperts))
	for id := range st.CachedExperts {
		cachedIDs = append(cachedIDs, id)
	}
	sort.Strings(cachedIDs)
	for _, id := range cachedIDs {
		allDefs = append(allDefs, st.CachedExperts[id])
	}
	for i, def := range allDefs {
		v := expertView{expertDef: def,
			Pinned:     func() bool { _, ok := st.Pinned[def.ID]; return ok }(),
			LastUsedAt: st.LastUsed[def.ID], UseCount: st.UseCount[def.ID]}
		_, isCustom := st.CustomExperts[def.ID]
		_, isCached := st.CachedExperts[def.ID]
		v.Builtin, v.Custom, v.Cached = !isCustom && !isCached, isCustom, isCached
		score := 0
		if !qInfo.Empty {
			m := expertSearchMatch(qInfo, def.Name, def.Department, def.Description, def.ID, def.Deliverables)
			if m.Score == 0 {
				continue
			}
			v.MatchKind, v.MatchField, v.SearchSource = m.Kind, m.Field, "experts"
			score = m.Score
		}
		rows = append(rows, ranked{v: v, idx: i, score: score})
	}
	sort.SliceStable(rows, func(a, b int) bool {
		x, y := rows[a], rows[b]
		if !qInfo.Empty && x.score != y.score {
			return x.score > y.score
		}
		if x.v.Pinned != y.v.Pinned {
			return x.v.Pinned
		}
		if x.v.LastUsedAt != y.v.LastUsedAt {
			return x.v.LastUsedAt > y.v.LastUsedAt
		}
		return x.idx < y.idx
	})
	experts := []expertView{}
	for _, r := range rows {
		experts = append(experts, r.v)
	}
	teams := []expertTeam{}
	customTeamIDs := make([]string, 0, len(st.CustomTeams))
	for id := range st.CustomTeams {
		customTeamIDs = append(customTeamIDs, id)
	}
	sort.Strings(customTeamIDs)
	allTeams := make([]expertTeam, 0, len(builtinExpertTeams)+len(customTeamIDs))
	for _, t := range builtinExpertTeams {
		t.Builtin, t.Custom = true, false
		allTeams = append(allTeams, t)
	}
	for _, id := range customTeamIDs {
		t := st.CustomTeams[id]
		t.Builtin, t.Custom = false, true
		allTeams = append(allTeams, t)
	}
	for _, t := range allTeams {
		if !qInfo.Empty {
			var desc strings.Builder
			desc.WriteString(t.Description)
			for _, m := range t.Members {
				desc.WriteString("\n")
				desc.WriteString(m.Role)
				if def, ok := expertInState(st, m.ExpertID); ok {
					desc.WriteString("\n")
					desc.WriteString(def.Name)
				}
			}
			match := qInfo.Match(
				searchField{Name: "name", Text: t.Name, Weight: 20},
				searchField{Name: "id", Text: t.ID, Weight: 5},
				searchField{Name: "description", Text: desc.String(), Weight: 0},
			)
			if match.Score == 0 {
				continue
			}
			t.MatchKind, t.MatchField, t.SearchSource = match.Kind, match.Field, "experts"
		}
		teams = append(teams, t)
	}
	return experts, teams
}

func (s *expertStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/experts" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q expertRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		st, e := s.read()
		if e != nil {
			http.Error(w, "experts storage unavailable", 500)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		emitCatalog := func() {
			experts, teams := s.catalog(st, q.Query)
			emit(map[string]any{"experts": experts, "teams": teams})
		}
		save := func() bool {
			if e = s.write(st); e != nil {
				http.Error(w, "could not save experts state", 500)
				return false
			}
			return true
		}
		now := s.clock().UnixMilli()
		switch q.Action {
		case "list", "search":
			if len([]rune(strings.TrimSpace(q.Query))) > unifiedSearchMaxQueryRunes {
				http.Error(w, "query_too_long: 搜索词过长（最多 128 个字）", 400)
				return
			}
			emitCatalog()
		case "pin", "unpin", "touch":
			if _, ok := expertInState(st, q.ID); !ok {
				http.Error(w, "expert not found", 404)
				return
			}
			switch q.Action {
			case "pin":
				if _, ok := st.Pinned[q.ID]; !ok {
					st.Pinned[q.ID] = now
				}
			case "unpin":
				delete(st.Pinned, q.ID)
			case "touch":
				st.LastUsed[q.ID] = now
				st.UseCount[q.ID]++
			}
			if save() {
				emitCatalog()
			}
		case "run":
			// 只组装任务、不假装执行：返回 ready_for_task 结构化任务给总控派活。
			input := strings.TrimSpace(q.Input)
			if input == "" || len(q.Input) > 32*1024 {
				http.Error(w, "run input required (max 32KB)", 400)
				return
			}
			if q.TeamID != "" {
				team, ok := teamInState(st, q.TeamID)
				if !ok {
					http.Error(w, "expert team not found", 404)
					return
				}
				members := []map[string]any{}
				var prompt strings.Builder
				fmt.Fprintf(&prompt, "专家团「%s」协作任务。\n分工：\n", team.Name)
				for _, m := range team.Members {
					def, _ := expertInState(st, m.ExpertID)
					members = append(members, map[string]any{
						"expert_id": def.ID, "name": def.Name, "role": m.Role, "persona": def.Persona})
					fmt.Fprintf(&prompt, "- %s（%s）：%s\n", def.Name, m.Role, def.Persona)
					st.LastUsed[def.ID] = now
					st.UseCount[def.ID]++
				}
				fmt.Fprintf(&prompt, "用户需求：\n%s\n期望交付物：%s", input, strings.Join(team.Deliverables, "；"))
				if !save() {
					return
				}
				emit(map[string]any{"status": "ready_for_task", "task": map[string]any{
					"kind": "team", "team_id": team.ID, "team_name": team.Name,
					"members": members, "input": input,
					"expected_deliverables": team.Deliverables, "prompt": eccPromptPrefix(s.prefs) + prompt.String()}})
				return
			}
			def, ok := expertInState(st, q.ID)
			if !ok {
				http.Error(w, "expert not found", 404)
				return
			}
			st.LastUsed[def.ID] = now
			st.UseCount[def.ID]++
			if !save() {
				return
			}
			prompt := fmt.Sprintf("%s\n用户需求：\n%s\n期望交付物：%s",
				def.Persona, input, strings.Join(def.Deliverables, "；"))
			emit(map[string]any{"status": "ready_for_task", "task": map[string]any{
				"kind": "expert", "expert_id": def.ID, "expert_name": def.Name,
				"department": def.Department, "persona": def.Persona, "input": input,
				"expected_deliverables": def.Deliverables, "prompt": eccPromptPrefix(s.prefs) + prompt}})
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
