//! Cross-platform, credential-free ecosystem data and deterministic state rules.
use crate::{builtin_experts, builtin_skills};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet};

pub const ECOSYSTEM_SCHEMA_VERSION: u32 = 7;
const MAX_PROMPT_BYTES: usize = 32 * 1024;
const MAX_LIBRARY_TEXT_BYTES: usize = 2 * 1024 * 1024;

/// A per-expert preferred model binding. The expert still runs on *any* model
/// chosen at send time; this only records the default the user picked for the
/// expert so summoning it prefills that channel/model and its source-provided
/// thinking level. The thinking level is validated against the real catalogue
/// by the desktop IPC layer before it is ever stored here.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ExpertModelPref {
    pub channel_id: String,
    pub model: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reasoning_effort: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Selection {
    pub expert_id: String,
    pub skill_ids: Vec<String>,
    /// Connectors chosen for this task. Connector entries are validated against
    /// the shared registry; their real connection state still comes from a probe.
    #[serde(default)]
    pub connector_ids: Vec<String>,
}

impl Default for Selection {
    fn default() -> Self {
        Self { expert_id: "general".into(), skill_ids: Vec::new(), connector_ids: Vec::new() }
    }
}

impl Selection {
    pub fn new(expert_id: &str, skill_ids: Vec<String>, connector_ids: Vec<String>) -> Self {
        Self { expert_id: expert_id.into(), skill_ids, connector_ids }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ConnectorStatus { Unconfigured, Configured, Connected, Error }

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ConnectorState {
    pub connector_id: String,
    pub status: ConnectorStatus,
    /// Machine-local path; excluded from portable snapshots and synchronization payloads.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub local_path: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_error: Option<String>,
    pub checked_at_ms: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ScheduledTask {
    pub schedule_id: String,
    pub project_id: String,
    pub prompt: String,
    pub timezone: String,
    pub run_at_ms: u64,
    pub enabled: bool,
    pub selection: Selection,
    pub library_item_ids: Vec<String>,
    pub last_run_at_ms: Option<u64>,
    #[serde(default)]
    pub last_status: Option<String>,
    #[serde(default)]
    pub last_result: Option<String>,
    pub revision: u64,
    // 任务20 B12：名称/cron/间隔/下次运行/模型引用（旧数据默认空=单次）
    #[serde(default)] pub name: String,
    #[serde(default)] pub cron: String,
    #[serde(default)] pub interval_ms: u64,
    #[serde(default)] pub next_run_ms: u64,
    #[serde(default)] pub model_ref: String,
    #[serde(default)] pub missed_note: String,
    // 任务23：真实时区偏移（东为正）与回退标注；旧数据 None 时按本地时区计算。
    #[serde(default)] pub tz_offset_min: Option<i64>,
    #[serde(default)] pub tz_fallback_note: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct LibraryItem {
    pub item_id: String,
    pub project_id: String,
    pub name: String,
    pub source: String,
    pub text: String,
    pub content_hash: String,
    pub updated_at_ms: u64,
    pub revision: u64,
    pub deleted_at_ms: Option<u64>,
    /// Auto-assigned classification (文档/代码/配置/数据/日志/资料). Derived
    /// deterministically from the file name/path on import; kept empty for
    /// legacy rows so older snapshots still load.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub category: String,
    /// Relative path inside an imported folder, preserving the folder's internal
    /// structure (a folder becomes one project without being flattened). Empty
    /// for single-file imports.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DownloadedExpert {
    pub expert: crate::Expert,
    pub downloaded_at_ms: u64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EcosystemSnapshot {
    pub schema_version: u32,
    pub selection: Selection,
    pub connectors: Vec<ConnectorState>,
    pub schedules: Vec<ScheduledTask>,
    pub library: Vec<LibraryItem>,
    #[serde(default)]
    pub custom_experts: Vec<crate::Expert>,
    #[serde(default, skip_serializing_if="BTreeMap::is_empty")]
    pub local_experts: BTreeMap<String,crate::local_experts::Registration>,
    #[serde(default)]
    pub custom_teams: Vec<crate::teams::ExpertTeam>,
    #[serde(default)]
    pub expert_last_used_at_ms: BTreeMap<String,u64>,
    /// Local summon counts for the "最热" sort. Only real local usage is stored.
    #[serde(default, skip_serializing_if="BTreeMap::is_empty")]
    pub expert_usage_counts: BTreeMap<String,u64>,
    /// Downloaded agency-agents-zh experts cached locally for reuse/removal.
    #[serde(default, skip_serializing_if="BTreeMap::is_empty")]
    pub downloaded_experts: BTreeMap<String, DownloadedExpert>,
    /// Per-expert preferred model binding (channel/model + source thinking level).
    #[serde(default, skip_serializing_if="BTreeMap::is_empty")]
    pub expert_models: BTreeMap<String, ExpertModelPref>,
    #[serde(default)] pub installed_skills: Vec<crate::skills::InstalledSkill>,
    #[serde(default)] pub skill_policy: crate::skills::SkillPolicy,
}

impl Default for EcosystemSnapshot {
    fn default() -> Self {
        Self {
            schema_version: ECOSYSTEM_SCHEMA_VERSION,
            selection: Selection::default(),
            connectors: vec![
                ConnectorState { connector_id: "github".into(), status: ConnectorStatus::Unconfigured, local_path: None, last_error: None, checked_at_ms: None },
                ConnectorState { connector_id: "filesystem".into(), status: ConnectorStatus::Unconfigured, local_path: None, last_error: None, checked_at_ms: None },
            ],
            schedules: Vec::new(),
            library: Vec::new(),
            custom_experts: Vec::new(),
            local_experts: BTreeMap::new(),
            custom_teams: Vec::new(),
            expert_last_used_at_ms:BTreeMap::new(),
            expert_usage_counts:BTreeMap::new(),
            downloaded_experts:BTreeMap::new(),
            expert_models:BTreeMap::new(),
            installed_skills: Vec::new(), skill_policy: Default::default(),
        }
    }
}

#[derive(Debug, Clone, Default)]
pub struct EcosystemStore {
    pub(crate) snapshot: EcosystemSnapshot,
    next_id: u64,
}

impl EcosystemStore {
    pub fn from_snapshot(mut snapshot: EcosystemSnapshot) -> Result<Self, String> {
        if !(1..=ECOSYSTEM_SCHEMA_VERSION).contains(&snapshot.schema_version) {
            return Err(format!("不支持生态数据版本 {}", snapshot.schema_version));
        }
        snapshot.schema_version = ECOSYSTEM_SCHEMA_VERSION;
        if snapshot.installed_skills.len()>crate::skills::MAX_INSTALLED {return Err("已安装技能超过100个".into());}
        let mut skill_ids=BTreeSet::new();
        for item in &snapshot.installed_skills {item.skill.validate()?;if item.skill.builtin || crate::skills::builtin_skills_ref().iter().any(|s|s.id==item.skill.id)||!skill_ids.insert(item.skill.id.clone()){return Err("安装技能 ID 重复或与内置冲突".into());}}
        let mut ids = BTreeSet::new();
        for expert in &snapshot.custom_experts {
            expert.validate()?;
            if expert.builtin || !expert.id.starts_with("custom-") || !ids.insert(expert.id.clone()) { return Err("自定义专家 ID 无效或重复".into()); }
        }
        for (id, downloaded) in &snapshot.downloaded_experts {
            if id != &downloaded.expert.id { return Err("下载专家缓存 ID 不匹配".into()); }
            downloaded.expert.validate()?;
            if downloaded.expert.source.as_ref().map(|s| s.package.as_str()) != Some("agency-agents-zh") {
                return Err("下载专家缓存来源无效".into());
            }
        }
        for (id, pref) in &snapshot.expert_models {
            if id.trim().is_empty() || id.len() > 80 { return Err("专家模型绑定 id 无效".into()); }
            if pref.channel_id.trim().is_empty() || pref.channel_id.len() > 80 || pref.channel_id.chars().any(char::is_control) {
                return Err("专家模型绑定的通道无效".into());
            }
            if pref.model.trim().is_empty() || pref.model.len() > 200 || pref.model.chars().any(char::is_control) {
                return Err("专家模型绑定的模型无效".into());
            }
            if pref.reasoning_effort.as_ref().is_some_and(|e| e.len() > 64 || e.chars().any(char::is_control)) {
                return Err("专家模型绑定的思考等级无效".into());
            }
        }
        let mut store = Self { snapshot, next_id: 1 };
        crate::local_experts::validate_registry(&store.snapshot)?;
        if !store.snapshot.custom_teams.is_empty(){let experts=store.experts(); let mut ids=BTreeSet::new();
        for team in &store.snapshot.custom_teams { team.validate(&experts)?; if team.builtin || !team.id.starts_with("custom-") || !ids.insert(&team.id) { return Err("自定义专家团 ID 无效或重复".into()); } }}
        let selection = store.snapshot.selection.clone();
        store.set_selection(selection)?;
        let item_ids: BTreeSet<_> = store.snapshot.library.iter().filter(|item| item.deleted_at_ms.is_none()).map(|item| item.item_id.clone()).collect();
        if store.snapshot.schedules.iter().any(|job| job.enabled && job.library_item_ids.iter().any(|id| !item_ids.contains(id))) {
            return Err("定时任务引用了不存在的资料".into());
        }
        Ok(store)
    }

    pub fn snapshot(&self) -> EcosystemSnapshot { self.snapshot.clone() }

    pub fn expert_refs(&self)->impl Iterator<Item=&crate::Expert> {let downloaded=&self.snapshot.downloaded_experts;crate::experts::builtin_catalog().iter().chain(crate::expert_catalog::agency_experts().iter().filter(move|e|!downloaded.contains_key(&e.id))).chain(downloaded.values().map(|d|&d.expert)).chain(self.snapshot.custom_experts.iter())}
    pub fn expert(&self,id:&str)->Option<&crate::Expert> {self.expert_refs().find(|e|e.id==id)}
    pub fn experts(&self) -> Vec<crate::Expert> { self.expert_refs().cloned().collect() }
    pub fn expert_cards(&self)->Vec<crate::expert_catalog::ExpertCard>{let downloaded=self.snapshot.downloaded_experts.keys().cloned().collect::<BTreeSet<_>>();self.expert_refs().map(|e|{let mut card=crate::expert_catalog::ExpertCard::new(e,self.snapshot.expert_last_used_at_ms.get(&e.id).copied());card.usage_count=*self.snapshot.expert_usage_counts.get(&e.id).unwrap_or(&0);card.downloaded=downloaded.contains(&e.id);card}).collect()}
    pub fn query_experts(&self,q:&crate::expert_catalog::CatalogQuery)->Result<crate::expert_catalog::CatalogPage,String>{let downloaded=self.snapshot.downloaded_experts.keys().cloned().collect::<BTreeSet<_>>();crate::expert_catalog::query_catalog(self.expert_refs(),&self.snapshot.expert_last_used_at_ms,&self.snapshot.expert_usage_counts,&downloaded,q)}
    pub fn summon_expert(&mut self,id:&str,now:u64)->Result<(),String>{let selected=self.expert_selection(id)?;self.set_selection(selected)?;self.snapshot.expert_last_used_at_ms.insert(id.into(),now);*self.snapshot.expert_usage_counts.entry(id.into()).or_insert(0)+=1;Ok(())}
    pub fn record_downloaded_expert(&mut self,expert:crate::Expert,now:u64)->Result<(),String>{expert.validate()?;let id=expert.id.clone();self.snapshot.downloaded_experts.insert(id,DownloadedExpert{expert,downloaded_at_ms:now});Ok(())}
    pub fn remove_downloaded_expert(&mut self,id:&str)->Result<(),String>{self.snapshot.downloaded_experts.remove(id).map(|_|()).ok_or("该专家没有本地下载缓存".into())}
    pub fn downloaded_expert(&self,id:&str)->Option<&crate::Expert>{self.snapshot.downloaded_experts.get(id).map(|d|&d.expert)}
    pub fn teams(&self) -> Vec<crate::teams::ExpertTeam> { let mut all=crate::teams::builtin_teams(); all.extend(crate::teams::agency_teams()); all.extend(self.snapshot.custom_teams.clone()); all }
    pub fn expert_selection(&self, id: &str) -> Result<Selection, String> {
        let e=self.expert(id).ok_or("找不到专家")?;
        let mut skills=e.default_skills.clone();
        if let Some(import)=self.snapshot.local_experts.get(id){skills.extend(import.skill_ids.iter().cloned());}
        Ok(Selection::new(&e.id,skills,e.default_connectors.clone()))
    }
    /// Preferred model binding for an expert, if one was saved.
    pub fn expert_model(&self, id: &str) -> Option<ExpertModelPref> { self.snapshot.expert_models.get(id).cloned() }
    /// Save (or clear) the preferred model binding for an expert. The caller is
    /// responsible for validating the channel/model/effort against the real
    /// catalogue; here we only enforce structural bounds and existence rules.
    pub fn set_expert_model(&mut self, id: &str, pref: ExpertModelPref) -> Result<(), String> {
        if self.expert(id).is_none() { return Err("找不到专家".into()); }
        if pref.channel_id.trim().is_empty() || pref.model.trim().is_empty() {
            self.snapshot.expert_models.remove(id);
            return Ok(());
        }
        if self.snapshot.expert_models.len() >= 500 && !self.snapshot.expert_models.contains_key(id) {
            return Err("专家模型绑定最多 500 项".into());
        }
        self.snapshot.expert_models.insert(id.to_string(), pref);
        Ok(())
    }
    pub fn save_expert(&mut self, expert: crate::Expert, replace: bool) -> Result<(), String> {
        if self.snapshot.local_experts.contains_key(&expert.id){return Err("请从本地专家预览更新此条目，或另存为自定义专家".into());}
        expert.validate()?;
        if expert.builtin || !expert.id.starts_with("custom-") { return Err("只能保存 custom- 开头的自定义专家；内置专家可导出后另存".into()); }
        if let Some(index)=self.snapshot.custom_experts.iter().position(|e|e.id==expert.id) {
            if !replace { return Err("专家 ID 已存在，请编辑已有专家或使用新 ID".into()); }
            self.snapshot.custom_experts[index]=expert;
        } else { if self.snapshot.custom_experts.len()>=100 { return Err("自定义专家最多 100 位".into()); } self.snapshot.custom_experts.push(expert); }
        Ok(())
    }
    pub fn delete_expert(&mut self, id:&str) -> Result<(),String> {
        if !self.snapshot.custom_experts.iter().any(|e|e.id==id) { return Err("只能删除自定义专家".into()); }
        if self.teams().iter().any(|t|t.leader.expert_id==id || t.members.iter().any(|m|m.expert_id==id)) || self.snapshot.schedules.iter().any(|j|j.selection.expert_id==id) { return Err("专家仍被专家团或定时任务引用，请先删除相关定义".into()); }
        self.snapshot.custom_experts.retain(|e|e.id!=id);
        if let Some(import)=self.snapshot.local_experts.remove(id){
            for skill in import.skill_ids {self.uninstall_skill(&skill)?;}
        }
        self.snapshot.expert_last_used_at_ms.remove(id);
        self.snapshot.expert_models.remove(id);
        if self.snapshot.selection.expert_id==id { self.snapshot.selection=Selection::default(); }
        Ok(())
    }
    pub fn save_team(&mut self, team:crate::teams::ExpertTeam) -> Result<(),String> {
        team.validate(&self.experts())?;
        if team.builtin || !team.id.starts_with("custom-") { return Err("自定义专家团 ID 必须以 custom- 开头".into()); }
        if let Some(index)=self.snapshot.custom_teams.iter().position(|t|t.id==team.id) { self.snapshot.custom_teams[index]=team; }
        else { if self.snapshot.custom_teams.len()>=50 { return Err("自定义专家团最多 50 个".into()); } self.snapshot.custom_teams.push(team); }
        Ok(())
    }
    pub fn delete_team(&mut self,id:&str)->Result<(),String> {
        if !self.snapshot.custom_teams.iter().any(|t|t.id==id) { return Err("只能删除自定义专家团".into()); }
        self.snapshot.custom_teams.retain(|t|t.id!=id); Ok(())
    }
    pub fn directives(&self,selection:&Selection)->Result<String,String> {
        let mut base=selection.clone();base.skill_ids.clear();
        let text=directives_for_expert(&base,self.expert(&selection.expert_id).ok_or("找不到所选专家")?)?;
        Ok(text+self.skill_directives(selection,&[],"")?.as_str())
    }
    pub fn skills(&self)->Vec<crate::Skill>{let mut all=builtin_skills();all.extend(self.snapshot.installed_skills.iter().map(|s|s.skill.clone()));all}
    pub fn install_skill(&mut self,item:crate::skills::InstalledSkill,replace:bool)->Result<(),String>{
        item.skill.validate()?;if crate::skills::builtin_skills_ref().iter().any(|s|s.id==item.skill.id){return Err("不能覆盖内置技能".into());}
        if let Some(i)=self.snapshot.installed_skills.iter().position(|s|s.skill.id==item.skill.id){if !replace{return Err("技能 ID 已安装，拒绝重复安装".into());}self.snapshot.installed_skills[i]=item;}
        else{if self.snapshot.installed_skills.len()>=crate::skills::MAX_INSTALLED{return Err("安装技能上限100个".into());}self.snapshot.installed_skills.push(item);}Ok(())
    }
    pub fn uninstall_skill(&mut self,id:&str)->Result<crate::skills::InstalledSkill,String>{
        if self.snapshot.local_experts.values().any(|r|r.skill_ids.iter().any(|s|s==id)){return Err("此技能由本地专家管理，可停用或随专家删除".into());}
        let i=self.snapshot.installed_skills.iter().position(|s|s.skill.id==id).ok_or("只能卸载导入的技能")?;
        let item=self.snapshot.installed_skills.remove(i);self.snapshot.selection.skill_ids.retain(|s|s!=id);for j in &mut self.snapshot.schedules{j.selection.skill_ids.retain(|s|s!=id);}self.snapshot.skill_policy.remove(id);Ok(item)
    }
    pub fn set_skill_enabled(&mut self,id:&str,agent:Option<&str>,enabled:bool)->Result<(),String>{
        if !self.skills().iter().any(|s|s.id==id){return Err("找不到技能".into());}self.snapshot.skill_policy.set(id,agent,enabled)
    }
    pub fn select_agent_skill(&mut self,id:&str,agent:&str,selected:bool)->Result<(),String>{
        crate::skills::validate_scope(agent)?;if !self.skills().iter().any(|s|s.id==id){return Err("找不到技能".into());}let set=self.snapshot.skill_policy.selected_agents.entry(agent.into()).or_default();if selected{set.insert(id.into());}else{set.remove(id);}Ok(())
    }
    pub fn skill_directives(&self,selection:&Selection,scopes:&[String],prompt:&str)->Result<String,String>{
        let mut text=String::from("\n<yanban-skills>\n");
        // 任务24 优化：按 id 在静态内置表/已安装列表中借用查找，不再整表克隆。
        let find_skill=|id:&str| crate::skills::builtin_skills_ref().iter().find(|s|s.id==id)
            .or_else(|| self.snapshot.installed_skills.iter().map(|i|&i.skill).find(|s|s.id==id));let mut ids:BTreeSet<String>=selection.skill_ids.iter().cloned().collect();
        let mut all_scopes=vec![format!("expert:{}",selection.expert_id)];all_scopes.extend_from_slice(scopes);
        for scope in &all_scopes{if let Some(add)=self.snapshot.skill_policy.selected_agents.get(scope){ids.extend(add.iter().cloned());}}
        let enabled = |id:&str| self.snapshot.skill_policy.enabled(id,None)&&all_scopes.iter().all(|a|self.snapshot.skill_policy.enabled(id,Some(a)));
        // using-superpowers: every conversation starts with the trigger check.
        if enabled("superpowers-using-superpowers") {
            let using=crate::builtin_packs::using_superpowers_instruction();
            if !using.is_empty() {
                text.push_str("【Superpowers · 每对话开头判断】\n");
                text.push_str(using);
                text.push('\n');
            }
        }
        // Code requests get ONE merged directive (Superpowers process + Ponytail
        // restraint + ECC security), so the three packs never double-trigger.
        if crate::builtin_packs::looks_like_code_work(prompt) {
            let merged=crate::builtin_packs::merged_coding_directive(&|id|enabled(id));
            if !merged.trim().is_empty() { text.push_str(&merged); }
        }
        for id in ids {let skill=find_skill(&id).ok_or("选择中包含未知技能")?;
            if !enabled(&id){continue;}
            // Pack skills already participate through the always-on/merged blocks.
            if crate::builtin_packs::is_pack_skill(&id){continue;}
            text.push_str(&format!("技能「{}」 v{}（{}）\n触发：{}\n{}\n",skill.name,skill.version,skill.description,skill.trigger,skill.instructions));
            if !skill.scripts.is_empty(){text.push_str("脚本属于未授权资源；不得自动运行、不得用外部命令绕过权限确认与受限沙箱。\n");}
            if text.len()>256*1024{return Err("选中技能指令超过256KiB，请减少选择".into());}
        }
        text.push_str("</yanban-skills>\n");Ok(text)
    }

    /// Portable payload for Windows/Android sync. Machine-local connector state never leaves the device.
    pub fn portable_snapshot(&self) -> EcosystemSnapshot {
        let mut snapshot = self.snapshot();
        crate::local_experts::exclude_private(&mut snapshot);
        snapshot.downloaded_experts.clear();
        // Defense in depth: even if a credential slipped into a stored row, never
        // let it leave the device inside a sync payload.
        for item in &mut snapshot.library { item.text = redact_secrets(&item.text); }
        for s in &mut snapshot.installed_skills {s.source.local_repo=String::new();if s.source.kind!="git"{s.source.location=String::new();}}
        for connector in &mut snapshot.connectors {
            if connector.connector_id == "filesystem" {
                connector.status = ConnectorStatus::Unconfigured;
                connector.local_path = None;
                connector.last_error = None;
                connector.checked_at_ms = None;
            }
        }
        snapshot
    }

    pub fn set_selection(&mut self, mut selection: Selection) -> Result<(), String> {
        if self.expert(&selection.expert_id).is_none() {
            return Err("找不到所选专家".into());
        }
        let all_skills=self.skills();
        let known: BTreeSet<&str> = all_skills.iter().map(|skill| skill.id.as_str()).collect();
        if selection.skill_ids.iter().any(|id| !known.contains(id.as_str())) {
            return Err("选择中包含未知技能".into());
        }
        let known_connectors: BTreeSet<&str> = crate::builtin_connectors().iter().map(|connector| connector.id).collect();
        if selection.connector_ids.iter().any(|id| !known_connectors.contains(id.as_str()) && !crate::connectors::catalog().iter().any(|e|e.id==*id) && !(id.starts_with("custom-")&&crate::connectors::valid_id(id))) {
            return Err("选择中包含未知连接器".into());
        }
        selection.skill_ids.sort();
        selection.skill_ids.dedup();
        let mut seen_connectors = BTreeSet::new();
        selection.connector_ids.retain(|id| seen_connectors.insert(id.clone()));
        self.snapshot.selection = selection;
        Ok(())
    }

    pub fn probe_filesystem(&mut self, path: &str, now_ms: u64) -> ConnectorState {
        let path = path.trim();
        let state = if path.is_empty() {
            ConnectorState { connector_id: "filesystem".into(), status: ConnectorStatus::Unconfigured, local_path: None, last_error: None, checked_at_ms: Some(now_ms) }
        } else {
            match std::fs::read_dir(path).and_then(|mut entries| match entries.next() {
                Some(entry) => entry.map(|_| ()),
                None => Ok(()),
            }) {
                Ok(()) => {
                    ConnectorState { connector_id: "filesystem".into(), status: ConnectorStatus::Connected, local_path: Some(path.into()), last_error: None, checked_at_ms: Some(now_ms) }
                }
                Err(error) => ConnectorState { connector_id: "filesystem".into(), status: ConnectorStatus::Error, local_path: Some(path.into()), last_error: Some(error.kind().to_string()), checked_at_ms: Some(now_ms) },
            }
        };
        self.replace_connector(state.clone());
        state
    }

    pub fn add_schedule(&mut self, project_id: String, prompt: String, timezone: String, run_at_ms: u64, selection: Selection, library_item_ids: Vec<String>) -> Result<ScheduledTask, String> {
        let prompt = prompt.trim();
        if project_id.trim().is_empty() || project_id.len() > 128 { return Err("项目 ID 无效".into()); }
        if prompt.is_empty() || prompt.len() > MAX_PROMPT_BYTES { return Err("定时任务内容必须为 1 至 32768 字节".into()); }
        if timezone.is_empty() || timezone.len() > 96 || timezone.chars().any(char::is_control) { return Err("时区无效".into()); }
        let mut normalized = selection;
        // Validate selection without mutating the global default.
        let mut verifier = self.clone(); verifier.set_selection(normalized.clone())?; normalized = verifier.snapshot.selection;
        let available: BTreeSet<_> = self.snapshot.library.iter().filter(|item| item.deleted_at_ms.is_none()).map(|item| item.item_id.as_str()).collect();
        if library_item_ids.iter().any(|id| !available.contains(id.as_str())) { return Err("定时任务选择了不存在的资料".into()); }
        let (tz_offset_min, tz_parsed) = crate::task20::resolve_timezone(&timezone);
        let tz_fallback_note = if tz_parsed { String::new() } else { format!("时区「{}」无法解析，已回退系统本地时区（UTC{:+}）", timezone, tz_offset_min as f64 / 60.0) };
        let schedule = ScheduledTask { schedule_id: self.id("schedule"), project_id, prompt: prompt.into(), timezone, run_at_ms, enabled: true, selection: normalized, library_item_ids, last_run_at_ms: None, last_status: None, last_result: None, revision: 1, name: String::new(), cron: String::new(), interval_ms: 0, next_run_ms: run_at_ms, model_ref: String::new(), missed_note: String::new(), tz_offset_min: Some(tz_offset_min), tz_fallback_note };
        self.snapshot.schedules.push(schedule.clone());
        Ok(schedule)
    }

    /// B12 定时本体：名称+计划(cron/间隔/单次)+模型引用；启停/改计划即时重算 next_run。
    pub fn add_schedule_v2(&mut self, name: String, project_id: String, prompt: String, timezone: String, cron: String, interval_ms: u64, run_at_ms: u64, model_ref: String, selection: Selection, library_item_ids: Vec<String>, now: u64, tz_offset_min: i64) -> Result<ScheduledTask, String> {
        let mut job = self.add_schedule(project_id, prompt, timezone, run_at_ms, selection, library_item_ids)?;
        job.name = name.chars().take(80).collect(); job.cron = cron.trim().into(); job.interval_ms = interval_ms; job.model_ref = model_ref;
        // 时区字段能解析则按它计算；不能解析时使用调用方传入的真实本地偏移。
        let offset = match crate::task20::timezone_offset_min(&job.timezone) {
            Some(value) => value,
            None => { job.tz_fallback_note = format!("时区「{}」无法解析，已回退系统本地时区（UTC{:+}）", job.timezone, tz_offset_min as f64 / 60.0); tz_offset_min }
        };
        job.tz_offset_min = Some(offset);
        job.next_run_ms = Self::plan_next(&job, now, offset)?.unwrap_or(run_at_ms);
        if let Some(stored) = self.snapshot.schedules.iter_mut().find(|j| j.schedule_id == job.schedule_id) { *stored = job.clone(); }
        Ok(job)
    }
    pub fn plan_of(job: &ScheduledTask) -> crate::task20::SchedulePlan {
        if !job.cron.trim().is_empty() { crate::task20::SchedulePlan::Cron { expr: job.cron.clone() } }
        else if job.interval_ms > 0 { crate::task20::SchedulePlan::Interval { every_ms: job.interval_ms } }
        else { crate::task20::SchedulePlan::Once { run_at_ms: job.run_at_ms } }
    }
    pub fn plan_next(job: &ScheduledTask, after: u64, tz_offset_min: i64) -> Result<Option<u64>, String> {
        crate::task20::plan_next_ms(&Self::plan_of(job), after, tz_offset_min)
    }
    pub fn update_schedule_plan(&mut self, id: &str, cron: String, interval_ms: u64, run_at_ms: u64, now: u64, tz_offset_min: i64) -> Result<ScheduledTask, String> {
        let job = self.snapshot.schedules.iter_mut().find(|job| job.schedule_id == id).ok_or("找不到定时任务")?;
        job.cron = cron.trim().into(); job.interval_ms = interval_ms; if run_at_ms > 0 { job.run_at_ms = run_at_ms; }
        let offset = job.tz_offset_min.unwrap_or(tz_offset_min);
        let next = Self::plan_next(job, now, offset)?;
        job.next_run_ms = next.unwrap_or(job.run_at_ms); job.revision += 1;
        Ok(job.clone())
    }
    pub fn set_schedule_enabled(&mut self, id: &str, enabled: bool) -> Result<(), String> {
        let job = self.snapshot.schedules.iter_mut().find(|job| job.schedule_id == id).ok_or("找不到定时任务")?;
        let periodic = !job.cron.trim().is_empty() || job.interval_ms > 0;
        if enabled && !periodic && job.last_run_at_ms.is_some() { return Err("单次定时任务已触发，请创建新的任务".into()); }
        job.enabled = enabled; job.revision += 1;
        let offset = job.tz_offset_min.unwrap_or_else(crate::task20::local_tz_offset_min);
        if enabled { if let Ok(Some(next)) = Self::plan_next(job, crate::task20::now_ms(), offset) { job.next_run_ms = next; } }
        Ok(())
    }

    pub fn delete_schedule(&mut self, id: &str) -> Result<(), String> {
        let index = self.snapshot.schedules.iter().position(|job| job.schedule_id == id).ok_or("找不到定时任务")?;
        if self.snapshot.schedules[index].last_status.as_deref() == Some("执行中") { return Err("定时任务正在执行，不能删除".into()); }
        self.snapshot.schedules.remove(index);
        Ok(())
    }

    /// 到点领取：单次领取即停用；周期领取后按计划重算 next_run（休眠错过
    /// 只补最近一次并标注），保持启用。调度粒度由桌面 1s 轮询（细于 30s 规格）。
    pub fn claim_due(&mut self, now_ms: u64) -> Vec<ScheduledTask> {
        let mut due = Vec::new();
        for job in &mut self.snapshot.schedules {
            let due_at = if job.next_run_ms > 0 { job.next_run_ms } else { job.run_at_ms };
            if job.enabled && due_at <= now_ms && due_at > 0 {
                let plan = Self::plan_of(job);
                let periodic = !matches!(plan, crate::task20::SchedulePlan::Once { .. });
                job.missed_note = if now_ms > due_at + 120_000 { crate::task20::missed_compensation(&plan, due_at, now_ms).unwrap_or("").into() } else { String::new() };
                if periodic {
                    let offset = job.tz_offset_min.unwrap_or_else(crate::task20::local_tz_offset_min);
                    job.next_run_ms = crate::task20::plan_next_ms(&plan, now_ms, offset).ok().flatten().unwrap_or(now_ms + 60_000);
                } else { job.enabled = false; }
                job.last_run_at_ms = Some(now_ms);
                job.last_status = Some("执行中".into());
                job.revision += 1;
                due.push(job.clone());
            }
        }
        due
    }

    pub fn complete_schedule(&mut self, id: &str, result: &Result<String, String>) -> Result<(), String> {
        let job = self.snapshot.schedules.iter_mut().find(|job| job.schedule_id == id).ok_or("找不到定时任务")?;
        let (status, text) = match result {
            Ok(text) => ("已完成", text.chars().take(16_384).collect::<String>()),
            Err(_) => ("未完成", "执行失败；可创建新的定时任务重试".into()),
        };
        job.last_status = Some(status.into());
        job.last_result = Some(text);
        job.revision += 1;
        Ok(())
    }

    /// Legacy single-file import: derives the category automatically and leaves
    /// the inner-folder path empty.
    pub fn add_library_item(&mut self, project_id: String, name: String, source: String, text: String, now_ms: u64) -> Result<LibraryItem, String> {
        let category = classify_category(&name, "", &source);
        self.add_library_document(project_id, name, source, String::new(), category, text, now_ms)
    }

    /// Import one document. `path` is the relative path inside an imported folder
    /// (kept intact so a folder maps to a single project without being broken up);
    /// `category` is the auto-classification. Content that looks like a credential
    /// is rejected before it ever enters the snapshot, so secrets are never
    /// indexed or synchronized.
    pub fn add_library_document(&mut self, project_id: String, name: String, source: String, path: String, category: String, text: String, now_ms: u64) -> Result<LibraryItem, String> {
        if name.trim().is_empty() || name.len() > 512 { return Err("资料名称必须为 1 至 512 字节".into()); }
        if text.trim().is_empty() || text.len() > MAX_LIBRARY_TEXT_BYTES { return Err("资料内容必须为 1 至 2097152 字节".into()); }
        if project_id.trim().is_empty() || source.trim().is_empty() { return Err("资料必须关联项目并标明来源".into()); }
        if path.len() > 4096 { return Err("资料路径过长".into()); }
        if let Some((line, kind)) = detect_secret(&text) {
            return Err(format!("《{}》第{}行疑似{}，为避免密钥被索引或同步已拒绝导入；请移除后重试。", name, line, kind));
        }
        let category = if category.trim().is_empty() { classify_category(&name, &path, &source) } else { category };
        let item = LibraryItem { item_id: self.id("item"), project_id, name, source, content_hash: fnv1a64(text.as_bytes()), text, updated_at_ms: now_ms, revision: 1, deleted_at_ms: None, category, path };
        self.snapshot.library.push(item.clone()); Ok(item)
    }

    pub fn search_library(&self, query: &str) -> Vec<LibraryItem> {
        let query = query.trim().to_lowercase();
        self.snapshot.library.iter().filter(|item| item.deleted_at_ms.is_none() && (query.is_empty() || item.name.to_lowercase().contains(&query) || item.text.to_lowercase().contains(&query))).cloned().collect()
    }

    pub fn delete_library_item(&mut self, id: &str, now_ms: u64) -> Result<(), String> {
        if self.snapshot.schedules.iter().any(|job| job.enabled && job.library_item_ids.iter().any(|item| item == id)) { return Err("启用的定时任务仍引用这份资料".into()); }
        let item = self.snapshot.library.iter_mut().find(|item| item.item_id == id && item.deleted_at_ms.is_none()).ok_or("找不到这份资料")?;
        item.deleted_at_ms = Some(now_ms); item.updated_at_ms = now_ms; item.revision += 1; Ok(())
    }

    pub fn context_for(&self, ids: &[String]) -> Result<String, String> {
        let mut result = String::new();
        for id in ids {
            let item = self.snapshot.library.iter().find(|item| item.item_id == *id && item.deleted_at_ms.is_none()).ok_or("选择的资料已不存在或已删除")?;
            result.push_str(&format!("\n\n本地资料《{}》（来源：{}）：\n{}", item.name, item.source, item.text));
            if result.len() > 8 * 1024 * 1024 { return Err("选中的资料总量过大".into()); }
        }
        Ok(result)
    }

    fn replace_connector(&mut self, connector: ConnectorState) {
        if let Some(current) = self.snapshot.connectors.iter_mut().find(|item| item.connector_id == connector.connector_id) { *current = connector; }
        else { self.snapshot.connectors.push(connector); }
    }

    fn id(&mut self, prefix: &str) -> String {
        let sequence = self.next_id; self.next_id = self.next_id.saturating_add(1);
        let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap_or_default().as_millis();
        format!("{prefix}-{now:x}-{sequence:x}")
    }
}

fn fnv1a64(bytes: &[u8]) -> String {
    let hash = bytes.iter().fold(0xcbf29ce484222325u64, |hash, byte| (hash ^ u64::from(*byte)).wrapping_mul(0x100000001b3));
    format!("fnv1a64:{hash:016x}")
}

/// Deterministic, structure-based classification from the file name/path (never
/// the semantic content). A folder import preserves each file's relative path, so
/// the extension reflects the real document type.
pub fn classify_category(name: &str, path: &str, _source: &str) -> String {
    let lower = if path.is_empty() { name } else { path }.to_lowercase();
    let ext = lower.rsplit('.').next().unwrap_or("").trim();
    let cat = match ext {
        "rs" | "ts" | "tsx" | "js" | "jsx" | "py" | "go" | "java" | "kt" | "kts" | "c" | "h"
        | "cpp" | "cc" | "cxx" | "hpp" | "cs" | "rb" | "php" | "swift" | "scala" | "sh" | "bash"
        | "bat" | "ps1" | "lua" | "sql" | "vue" | "svelte" | "html" | "htm" | "css" | "scss" | "less" => "代码",
        "toml" | "yaml" | "yml" | "ini" | "conf" | "cfg" | "env" | "properties" | "json" | "jsonc" => "配置",
        "csv" | "tsv" | "xls" | "xlsx" | "xlsb" | "ods" => "数据",
        "md" | "markdown" | "txt" | "rst" | "doc" | "docx" | "pdf" | "rtf" => "文档",
        "log" => "日志",
        _ => "资料",
    };
    cat.to_string()
}

/// Credential prefixes that are unambiguously API tokens/keys.
const SECRET_PREFIXES: &[(&str, &str)] = &[
    ("ghp_", "GitHub 令牌"),
    ("gho_", "GitHub 令牌"),
    ("ghu_", "GitHub 令牌"),
    ("ghs_", "GitHub 令牌"),
    ("ghr_", "GitHub 令牌"),
    ("github_pat_", "GitHub 令牌"),
    ("AKIA", "AWS 访问密钥"),
    ("ASIA", "AWS 临时访问密钥"),
    ("xoxb-", "Slack 令牌"),
    ("xoxp-", "Slack 令牌"),
    ("xoxa-", "Slack 令牌"),
    ("xoxr-", "Slack 令牌"),
    ("xoxs-", "Slack 令牌"),
];

fn prefixed_secret(line: &str, prefix: &str, min_after: usize) -> bool {
    let mut idx = 0usize;
    while let Some(pos) = line[idx..].find(prefix) {
        let at = idx + pos;
        let prev_alnum = line[..at].chars().last().map(|c| c.is_alphanumeric()).unwrap_or(false);
        let tail = &line[at + prefix.len()..];
        let run = tail
            .chars()
            .take_while(|c| c.is_ascii_alphanumeric() || *c == '_' || *c == '-')
            .count();
        if !prev_alnum && run >= min_after {
            return true;
        }
        idx = at + prefix.len();
    }
    false
}

fn assignment_secret(line: &str) -> bool {
    let l = line.to_lowercase();
    const KEY_NAMES: &[&str] = &[
        "api_key", "apikey", "api-key", "secret", "password", "passwd", "access_token",
        "access-token", "auth_token", "client_secret", "private_key", "private-key",
    ];
    if !KEY_NAMES.iter().any(|k| l.contains(k)) {
        return false;
    }
    let Some(sep) = line.find('=').or_else(|| line.find(':')) else { return false };
    let rhs = line[sep + 1..].trim().trim_matches(|c| c == '"' || c == '\'' || c == '`' || c == ' ');
    if rhs.len() < 20 || rhs.contains(char::is_whitespace) {
        return false;
    }
    let has_alpha = rhs.chars().any(|c| c.is_ascii_alphabetic());
    let has_digit = rhs.chars().any(|c| c.is_ascii_digit());
    let opaque = rhs.chars().all(|c| c.is_ascii_alphanumeric() || "+/_-=.".contains(c));
    has_alpha && has_digit && opaque
}

/// Classify one line as a credential (returns the human-readable kind) if it
/// matches a high-signal token prefix, a PEM private-key header, or a
/// key-name=opaque-long-value assignment. Rule-based by design: this is a
/// security guardrail, not semantic understanding.
fn line_secret_kind(line: &str) -> Option<&'static str> {
    if line.contains("-----BEGIN") && line.contains("PRIVATE KEY") {
        return Some("私钥文件");
    }
    for (prefix, kind) in SECRET_PREFIXES {
        if prefixed_secret(line, prefix, 16) {
            return Some(kind);
        }
    }
    // Generic model-provider keys (sk-…). The 20-char floor avoids code tokens
    // such as the `scikit`-style "sk-" fragment.
    if prefixed_secret(line, "sk-", 20) {
        return Some("大模型 API 密钥");
    }
    if assignment_secret(line) {
        return Some("访问密钥/令牌");
    }
    None
}

/// Returns the first (1-based line number, credential kind) if any line looks like
/// a secret. Used to reject imports before they can be indexed or synced.
pub fn detect_secret(text: &str) -> Option<(usize, &'static str)> {
    text.lines()
        .enumerate()
        .find_map(|(n, line)| line_secret_kind(line).map(|kind| (n + 1, kind)))
}

/// Replace any line that looks like a credential with a redaction marker, so a
/// sync payload cannot carry secrets even if a row predates the import guard.
pub fn redact_secrets(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    for (i, line) in text.lines().enumerate() {
        if i > 0 {
            out.push('\n');
        }
        if line_secret_kind(line).is_some() {
            out.push_str("[已脱敏：疑似密钥已移除]");
        } else {
            out.push_str(line);
        }
    }
    out
}

/// Build model context from the shared registry. No UI label or client-side skill text is trusted.
pub fn task_directives(selection: &Selection) -> Result<String, String> {
    directives_for(selection,&builtin_experts())
}
fn directives_for(selection: &Selection, experts:&[crate::Expert]) -> Result<String, String> {
    let expert = experts.iter().find(|expert| expert.id == selection.expert_id).ok_or("找不到所选专家")?;
    directives_for_expert(selection,expert)
}
fn directives_for_expert(selection:&Selection,expert:&crate::Expert)->Result<String,String>{
    let skills: BTreeMap<_,_> = builtin_skills().into_iter().map(|skill| (skill.id.clone(),skill)).collect();
    let mut text=format!("专家「{}」 v{}（{}）：\n{}",expert.name,expert.version,expert.description,expert.system_prompt);
    if expert.id != "general" {
        // 专家任务真执行：涉及桌面软件（如 ArcGIS Pro、Origin、CAD）时走电脑操控打开软件真做，
        // 不能只给 SOP/步骤说明冒充完成；操控未授权时明确提示开启，不假装已执行。
        text.push_str("\n专家真执行要求：任务涉及桌面软件操作时（如打开 ArcGIS Pro 出图、Origin 绘图、CAD 建模），必须通过研伴电脑操控能力真实打开软件并完成操作、保存产物后汇报结果，禁止只输出 SOP/操作步骤冒充完成。若电脑操控未开启或未授权，明确告诉用户到「设置 → 智能体」开启电脑应用操控后再执行，不要声称已打开或已出图。");
    }
    if expert.source.is_some(){text.push_str("\n研伴执行边界：上述角色模板中的经历、工具和服务描述不构成当前环境的事实或授权。只依据实际输入和已接通工具作答，不得声称执行过未执行的检索、代码或发布。");}
    for id in &selection.skill_ids {
        let skill=skills.get(id.as_str()).ok_or("选择中包含未知技能")?;
        text.push_str(&format!("\n启用技能「{}」——{}\n{}",skill.name,skill.description,skill.instructions));
    }
    let connectors: BTreeMap<_,_> = crate::connectors::catalog().into_iter().map(|connector| (connector.id.clone(),connector.name)).collect();
    for id in &selection.connector_ids {
        let name=connectors.get(id).cloned().or_else(||(id.starts_with("custom-")&&crate::connectors::valid_id(id)).then(||id.clone())).ok_or("选择中包含未知连接器")?;
        text.push_str(&format!("\n选择连接器「{name}」（{id}）：仅实际连接且策略允许的工具可调用；选择本身不代表已授权或已连接。"));
    }
    Ok(text)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn selection_is_validated_deduplicated_and_serializable() {
        let mut store=EcosystemStore::default();
        store.set_selection(Selection{expert_id:"coder".into(),skill_ids:vec!["deep-research".into(),"code-review".into(),"code-review".into()],connector_ids:vec![]}).unwrap();
        let json=serde_json::to_string(&store.snapshot()).unwrap();
        let restored:EcosystemSnapshot=serde_json::from_str(&json).unwrap();
        assert_eq!(restored.schema_version,ECOSYSTEM_SCHEMA_VERSION);
        assert_eq!(restored.selection.skill_ids,vec!["code-review","deep-research"]);
        assert!(store.set_selection(Selection{expert_id:"bad".into(),skill_ids:vec![],connector_ids:vec![]}).is_err());
        assert!(store.set_selection(Selection{expert_id:"general".into(),skill_ids:vec!["bad".into()],connector_ids:vec![]}).is_err());
    }

    #[test]
    fn directives_come_from_shared_registry() {
        let selection=Selection{expert_id:"coder".into(),skill_ids:vec!["code-review".into()],connector_ids:vec![]};
        let prompt=task_directives(&selection).unwrap();
        assert!(prompt.contains("代码开发、审查与验收"));
        assert!(prompt.contains("交付前自检与审查"));
    }

    #[test]
    fn filesystem_connector_is_only_connected_after_real_probe() {
        let mut store=EcosystemStore::default();
        let before=&store.snapshot().connectors[1];
        assert_eq!(before.status,ConnectorStatus::Unconfigured);
        let good=store.probe_filesystem(".",100);
        assert_eq!(good.status,ConnectorStatus::Connected);
        let bad=store.probe_filesystem("Z:\\yanban-missing-performance-test-path",101);
        assert_eq!(bad.status,ConnectorStatus::Error);
    }

    #[test]
    fn schedule_is_claimed_once_and_invalid_references_are_rejected() {
        let mut store=EcosystemStore::default();
        let job=store.add_schedule("default-project".into(),"到时执行".into(),"Asia/Shanghai".into(),100,Selection::default(),vec![]).unwrap();
        assert!(store.claim_due(99).is_empty());
        assert_eq!(store.claim_due(100).len(),1);
        let result=Ok("完成结果".to_string());
        store.complete_schedule(&job.schedule_id,&result).unwrap();
        assert!(store.claim_due(101).is_empty());
        assert!(!store.snapshot().schedules[0].enabled);
        assert_eq!(store.snapshot().schedules[0].last_status.as_deref(),Some("已完成"));
        assert_eq!(store.snapshot().schedules[0].last_result.as_deref(),Some("完成结果"));
        assert!(store.add_schedule("default-project".into(),"x".into(),"Asia/Shanghai".into(),100,Selection::default(),vec![job.schedule_id]).is_err());
    }

    #[test]
    fn library_search_context_tombstone_and_schedule_reference_are_consistent() {
        let mut store=EcosystemStore::default();
        let doc=store.add_library_item("project-1".into(),"release-notes.md".into(),"imported-file".into(),"修复网络失败与性能问题".into(),10).unwrap();
        assert_eq!(store.search_library("网络").len(),1);
        assert!(store.context_for(std::slice::from_ref(&doc.item_id)).unwrap().contains("网络失败"));
        store.add_schedule("project-1".into(),"review".into(),"Asia/Shanghai".into(),100,Selection::default(),vec![doc.item_id.clone()]).unwrap();
        assert!(store.delete_library_item(&doc.item_id,20).is_err());
        store.set_schedule_enabled(&store.snapshot().schedules[0].schedule_id.clone(),false).unwrap();
        store.delete_library_item(&doc.item_id,20).unwrap();
        assert!(store.search_library("").is_empty());
        assert!(store.context_for(&[doc.item_id]).is_err());
    }

    #[test]
    fn schema_version_and_size_limits_are_enforced() {
        let mut snapshot=EcosystemSnapshot::default();snapshot.schema_version=ECOSYSTEM_SCHEMA_VERSION+1;
        assert!(EcosystemStore::from_snapshot(snapshot).is_err());
        let mut store=EcosystemStore::default();
        assert!(store.add_library_item("p".into(),"a".into(),"file".into(),"x".repeat(MAX_LIBRARY_TEXT_BYTES+1),1).is_err());
    }

    #[test]
    fn portable_snapshot_keeps_shared_data_and_drops_machine_local_connector_state() {
        let mut store=EcosystemStore::default();
        store.probe_filesystem(".",100);
        let shared=store.portable_snapshot();
        let connector=shared.connectors.iter().find(|item|item.connector_id=="filesystem").unwrap();
        assert_eq!(connector.status,ConnectorStatus::Unconfigured);
        assert!(connector.local_path.is_none());
        assert!(connector.checked_at_ms.is_none());
        assert_eq!(store.snapshot().connectors.iter().find(|item|item.connector_id=="filesystem").unwrap().status,ConnectorStatus::Connected);
    }

    #[test]
    fn auto_category_is_derived_from_structure_not_content() {
        assert_eq!(classify_category("main.rs", "", "imported-text-file"), "代码");
        assert_eq!(classify_category("a.md", "", "x"), "文档");
        assert_eq!(classify_category("x", "proj/data.csv", "imported-folder"), "数据");
        assert_eq!(classify_category("c.toml", "", "x"), "配置");
        assert_eq!(classify_category("run.log", "", "x"), "日志");
        assert_eq!(classify_category("README", "", "x"), "资料");
    }

    #[test]
    fn secret_detection_blocks_credentials_and_ignores_normal_text() {
        assert!(detect_secret("普通文档，没有任何密钥。").is_none());
        assert!(detect_secret("示例：使用 cargo build 构建").is_none());
        assert_eq!(detect_secret("第一行\nconst TOKEN = \"ghp_FAKEFAKEFAKEFAKE1234567890ABCDEF\";\n"), Some((2, "GitHub 令牌")));
        assert!(detect_secret("-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n").is_some());
        assert!(detect_secret("client_secret = PLEASE_REPLACE_THIS_FAKE_SECRET_1234").is_some());
        assert!(detect_secret("password: please_change_me").is_none());
    }

    #[test]
    fn add_library_document_rejects_secret_and_keeps_folder_path_and_category() {
        let mut store = EcosystemStore::default();
        let err = store.add_library_document(
            "proj".into(), "keys.env".into(), "imported-folder".into(),
            "keys.env".into(), String::new(),
            "AWS_KEY = AKIAFAKEFAKEFAKE1234".into(), 1,
        ).unwrap_err();
        assert!(err.contains("拒绝导入"), "err={err}");
        assert!(store.search_library("").is_empty());
        let ok = store.add_library_document(
            "proj".into(), "notes.md".into(), "imported-folder".into(),
            "docs/notes.md".into(), String::new(),
            "这是一份普通的项目笔记，记录发布流程与检索命中测试。".into(), 2,
        ).unwrap();
        assert_eq!(ok.category, "文档");
        assert_eq!(ok.path, "docs/notes.md");
    }

    #[test]
    fn portable_snapshot_redacts_secrets_in_stored_rows() {
        let mut store = EcosystemStore::default();
        let mut item = store.add_library_item("p".into(), "a.txt".into(), "file".into(), "正常内容".into(), 1).unwrap();
        item.text = "token = ghp_FAKEFAKEFAKEFAKE1234567890ABCDEF".into();
        store.snapshot.library[0] = item;
        let portable = store.portable_snapshot();
        assert!(!portable.library[0].text.contains("ghp_"));
        assert!(portable.library[0].text.contains("已脱敏"));
        assert!(store.snapshot().library[0].text.contains("ghp_"));
    }
}
