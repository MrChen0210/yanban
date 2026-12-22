//! Template-based work decomposition, shared by both shells.
use serde::{Deserialize, Serialize};
use crate::experts::Expert;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct TeamMember {
    pub expert_id: String,
    pub channel_id: String,
    pub model: String,
    /// Source-provided thinking level for this member's model. Validated against
    /// the real catalogue by the desktop IPC layer; `None` means the model reports
    /// no selectable level (the request then must not invent one).
    #[serde(default)]
    pub reasoning_effort: Option<String>,
    pub assignment: String,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ExpertTeam {
    pub schema_version: u32,
    pub id: String,
    pub name: String,
    pub description: String,
    pub members: Vec<TeamMember>,
    pub leader: TeamMember,
    #[serde(default)]
    pub builtin: bool,
}
impl ExpertTeam {
    pub fn validate(&self, experts: &[Expert]) -> Result<(), String> {
        if self.schema_version != 1 { return Err("不支持的专家团版本".into()); }
        if self.id.is_empty() || self.id.len()>80 || !self.id.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b==b'-') { return Err("专家团 id 无效".into()); }
        if self.name.trim().is_empty() || self.name.len()>160 || self.description.len()>2048 { return Err("团名不能为空且最长 160 字节；简介最长 2048 字节".into()); }
        if !(2..=8).contains(&self.members.len()) { return Err("专家团需有 2–8 位成员，超出 3 位自动排队".into()); }
        for m in self.members.iter().chain(std::iter::once(&self.leader)) {
            if !experts.iter().any(|e| e.id==m.expert_id) { return Err("专家团引用了不存在的专家".into()); }
            // Any provider channel is allowed (星驰, magpie, custom providers); the
            // desktop layer resolves and validates it against the live catalogue.
            if m.channel_id.trim().is_empty() || m.channel_id.len()>80 || m.channel_id.chars().any(char::is_control) || m.model.trim().is_empty() || m.model.len()>200 || m.model.chars().any(char::is_control) { return Err("请为每位成员和团长选择有效的通道与模型".into()); }
            if m.reasoning_effort.as_ref().is_some_and(|e| e.len()>64 || e.chars().any(char::is_control)) { return Err("成员思考等级格式无效".into()); }
            if m.assignment.trim().is_empty() || m.assignment.len()>2048 || m.assignment.contains('\0') { return Err("成员分工需为 1–2048 字节".into()); }
        }
        Ok(())
    }
    pub fn member_prompt(&self, goal: &str, index: usize) -> String {
        format!("专家团：{}\n共同目标：{}\n你的分工（成员 {}/{}）：{}\n独立完成此分工并提供可核查的交付物、依据与限制。不要假装已获得其他成员的结果。", self.name, goal, index+1, self.members.len(), self.members[index].assignment)
    }
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TeamRun {
    pub team: ExpertTeam,
    pub goal: String,
    pub member_task_ids: Vec<u64>,
    /// members | acceptance | complete | interrupted
    pub phase: String,
}
pub fn agency_teams() -> Vec<ExpertTeam> {
    let m=|expert:&str,assignment:&str| TeamMember{expert_id:expert.into(),channel_id:"xingchi".into(),model:crate::DEFAULT_MODEL.into(),reasoning_effort:None,assignment:assignment.into()};
    let picks=[("engineering","技术工程专家团","从架构、实现到审查的真实专家组队"),("product","产品设计专家团","需求、体验与交付标准一起把关"),("design","设计专家团","视觉、交互与品牌一致性"),("marketing","营销增长专家团","定位、内容与渠道投放协同"),("finance","金融投资专家团","财务测算、风险与合规一起审"),("research","研究与教育专家团","资料、证据与表达结构"),("sales","销售商务专家团","客户、方案与商务条款"),("security","安全审查专家团","威胁建模、安全审查与响应"),("legal","法务合规专家团","合同、合规与风险提示"),("hr","人力资源专家团","组织、招聘与员工关系"),("support","支持专家团","支持流程、知识与用户沟通")];
    let all=crate::expert_catalog::agency_experts();
    let mut teams=Vec::new();
    for (dept,name,description) in picks {
        let experts=all.iter().filter(|e|e.department==dept).take(4).collect::<Vec<_>>();
        if experts.len()<3 {continue;}
        let leader=experts[0];
        let members=experts[1..4].iter().map(|e|m(&e.id,&format!("以{}身份完成分工，给出可核查的交付、依据与限制，不假装获得其他成员结果。",e.name))).collect::<Vec<_>>();
        teams.push(ExpertTeam{schema_version:1,id:format!("agency-{dept}-team"),name:name.into(),description:format!("{description}；成员与团长均来自 agency-agents-zh 真实专家库，召唤前会按需下载对应专家。"),members,leader:m(&leader.id,"汇总全部成员交付，核对共同目标、分歧与验证证据，给出结论"),builtin:true});
    }
    teams
}
pub fn builtin_teams() -> Vec<ExpertTeam> {
    let m=|expert:&str,assignment:&str| TeamMember{expert_id:expert.into(),channel_id:"xingchi".into(),model:crate::DEFAULT_MODEL.into(),reasoning_effort:None,assignment:assignment.into()};
    vec![
        ExpertTeam{schema_version:1,id:"development".into(),name:"开发团".into(),description:"开发、独立审查、测试设计并行，团长核对交付与证据".into(),members:vec![m("coder","给出符合目标的实现或方案，说明边界与错误处理"),m("reviewer","独立分析方案风险，列出具体审查问题与改进"),m("tester","提供正常、异常、边界用例及预期；明确是否实际执行")],leader:m("reviewer","整合全部交付，核对共同目标、分歧和验证证据，给出结论"),builtin:true},
        ExpertTeam{schema_version:1,id:"research".into(),name:"调研团".into(),description:"证据整理、分析、写作并行，团长汇总核查来源与结论".into(),members:vec![m("researcher","提取可用资料证据，逐一注明来源，明确检索限制"),m("data-analyst","独立比较数据与论点，核对计算、假设和局限"),m("writer","根据已提供资料起草面向读者的结构与短文，不虚构来源")],leader:m("researcher","综合证据、分析与文稿，解决分歧并核验引用与限制"),builtin:true},
    ]
}
