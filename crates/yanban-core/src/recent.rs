//! Shared recent-conversation preferences, locations and presentation rules.
use crate::session_store::TaskSummary;
use serde::{Deserialize, Serialize};
use std::collections::BTreeSet;

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RecentSort { #[default] Updated, Created, Title }
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RecentFilter { #[default] All, Unread, Pinned, Archived }
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RecentGrouping { None, #[default] Project, Time, Group }

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct RecentPreferences {
    pub sort: RecentSort,
    pub filter: RecentFilter,
    pub grouping: RecentGrouping,
    pub project_id: Option<String>,
    /// Local calendar boundaries, supplied by the shell; no device path or secret.
    pub utc_offset_minutes: i32,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct RecentProject {
    pub id: String,
    pub name: String,
    pub description: String,
    pub instructions: String,
    pub created_at_ms: u64,
    pub updated_at_ms: u64,
}
impl Default for RecentProject {
    fn default() -> Self { Self { id:String::new(), name:String::new(), description:String::new(), instructions:String::new(), created_at_ms:0, updated_at_ms:0 } }
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RecentGroup { pub id: String, pub name: String, pub project_id: String }
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(default)]
pub struct RecentState {
    pub schema_version: u32,
    pub revision: u64,
    pub next_location_id: u64,
    pub preferences: RecentPreferences,
    pub projects: Vec<RecentProject>,
    pub groups: Vec<RecentGroup>,
}
impl Default for RecentState {
    fn default() -> Self {
        Self { schema_version: 1, revision: 0, next_location_id: 1, preferences: RecentPreferences::default(),
            projects: vec![RecentProject { id: "default-project".into(), name: "默认项目".into(), ..Default::default() }], groups: Vec::new() }
    }
}
#[derive(Debug, Serialize)]
pub struct RecentSection { pub id: String, pub label: String, pub task_ids: Vec<u64> }
#[derive(Debug, Serialize)]
pub struct RecentView {
    pub state: RecentState,
    pub sections: Vec<RecentSection>,
    pub archived_count: usize,
}
#[derive(Debug, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum RecentAction {
    Preferences { preferences: RecentPreferences },
    Unread { task_id: u64, unread: bool },
    Project { task_id: u64, project_id: String },
    CreateProject { task_id: u64, name: String },
    Group { task_id: u64, group_id: Option<String> },
    CreateGroup { task_id: u64, name: String },
}
pub fn checked_name(name: &str) -> Result<String, String> {
    let name = name.trim();
    if name.is_empty() || name.chars().count() > 80 || name.chars().any(char::is_control) {
        return Err("名称必须为 1 至 80 个字符，且不能包含控制字符".into());
    }
    Ok(name.into())
}
impl RecentState {
    pub fn validate(&self) -> Result<(), String> {
        if self.schema_version != 1 || self.projects.len() > 100 || self.groups.len() > 200 { return Err("最近对话目录版本或大小无效".into()); }
        if !(-840..=840).contains(&self.preferences.utc_offset_minutes) { return Err("无效的本地时区".into()); }
        let mut ids = BTreeSet::new();
        for p in &self.projects {
            if p.id.is_empty() || !ids.insert(p.id.as_str()) { return Err("项目 ID 无效或重复".into()); }
            checked_name(&p.name)?;
            if p.description.len()>1024 || p.instructions.len()>256*1024 { return Err("项目描述或指令超过上限".into()); }
        }
        if !ids.contains("default-project") { return Err("缺少默认项目".into()); }
        if self.preferences.project_id.as_ref().is_some_and(|id| !ids.contains(id.as_str())) { return Err("筛选项目不存在".into()); }
        let mut groups = BTreeSet::new();
        for g in &self.groups {
            if g.id.is_empty() || !groups.insert(g.id.as_str()) || !ids.contains(g.project_id.as_str()) { return Err("分组引用无效".into()); }
            checked_name(&g.name)?;
        }
        Ok(())
    }
    /// Legacy snapshots already carried project_id. Preserve those identities.
    pub fn retain_legacy_project(&mut self, id: &str) {
        if !self.projects.iter().any(|p| p.id == id) {
            self.projects.push(RecentProject { id: id.into(), name: id.chars().take(80).collect(), ..Default::default() });
        }
    }
    pub fn create_project(&mut self, name: &str) -> Result<String, String> {
        let name = checked_name(name)?;
        if self.projects.len() >= 100 { return Err("项目数量达到上限 100".into()); }
        if self.projects.iter().any(|p| p.name == name) { return Err("已有同名项目，请选择已有项目".into()); }
        let id = self.location_id("project");
        self.projects.push(RecentProject { id: id.clone(), name, ..Default::default() }); Ok(id)
    }
    pub fn create_group(&mut self, project_id: &str, name: &str) -> Result<String, String> {
        let name = checked_name(name)?;
        if self.groups.len() >= 200 { return Err("分组数量达到上限 200".into()); }
        if !self.projects.iter().any(|p| p.id == project_id) { return Err("项目不存在".into()); }
        if self.groups.iter().any(|g| g.project_id == project_id && g.name == name) { return Err("此项目已有同名分组".into()); }
        let id = self.location_id("group");
        self.groups.push(RecentGroup { id: id.clone(), name, project_id: project_id.into() }); Ok(id)
    }
    fn location_id(&mut self, prefix: &str) -> String {
        loop {
            let id = format!("{prefix}-{}", self.next_location_id); self.next_location_id += 1;
            if !self.projects.iter().any(|p| p.id == id) && !self.groups.iter().any(|g| g.id == id) { return id; }
        }
    }
    pub fn sort_tasks(&self, tasks: &mut [TaskSummary]) {
        tasks.sort_by(|a, b| b.pinned.cmp(&a.pinned).then_with(|| match self.preferences.sort {
            RecentSort::Updated => b.updated_at_ms.cmp(&a.updated_at_ms),
            RecentSort::Created => b.created_at_ms.cmp(&a.created_at_ms),
            RecentSort::Title => a.title.to_lowercase().cmp(&b.title.to_lowercase()),
        }).then_with(|| b.id.cmp(&a.id)));
    }
    pub fn view(&self, tasks: &[TaskSummary], now_ms: u64) -> RecentView {
        let mut sections: Vec<RecentSection> = Vec::new();
        for t in tasks {
            let in_project_view = self.preferences.project_id.as_deref() == Some(t.project_id.as_str());
            let visible = match self.preferences.filter {
                RecentFilter::All => !t.archived || in_project_view, RecentFilter::Unread => !t.archived && t.unread,
                RecentFilter::Pinned => !t.archived && t.pinned, RecentFilter::Archived => t.archived,
            };
            if !visible || self.preferences.project_id.as_ref().is_some_and(|id| id != &t.project_id) { continue; }
            let project = self.projects.iter().find(|p| p.id == t.project_id).map(|p| p.name.as_str()).unwrap_or("默认项目");
            let group = t.group_id.as_ref().and_then(|id| self.groups.iter().find(|g| &g.id == id));
            let (id, label) = if t.archived && in_project_view && self.preferences.filter == RecentFilter::All {
                (format!("{}:archived", t.project_id), format!("{project} · 已归档"))
            } else if t.pinned && !t.archived { ("pinned".into(), "置顶".into()) } else { match self.preferences.grouping {
                RecentGrouping::None => ("all".into(), String::new()),
                RecentGrouping::Project => (format!("{}:{}", t.project_id, t.group_id.as_deref().unwrap_or("")),
                    group.map_or_else(|| project.into(), |g| format!("{project} / {}", g.name))),
                RecentGrouping::Group => (t.group_id.clone().unwrap_or_else(|| "ungrouped".into()),
                    group.map_or_else(|| "未分组".into(), |g| format!("{project} / {}", g.name))),
                RecentGrouping::Time => {
                    let offset = self.preferences.utc_offset_minutes as i128 * 60_000;
                    let today = (now_ms as i128 + offset).div_euclid(86_400_000);
                    let day = (t.updated_at_ms as i128 + offset).div_euclid(86_400_000);
                    let label = match today - day { ..=0 => "今天", 1 => "昨天", 2..=6 => "近 7 天", 7..=29 => "近 30 天", _ => "更早" };
                    (label.into(), label.into())
                }
            }};
            if let Some(s) = sections.iter_mut().find(|s| s.id == id) { s.task_ids.push(t.id); }
            else { sections.push(RecentSection { id, label, task_ids: vec![t.id] }); }
        }
        RecentView { state: self.clone(), sections, archived_count: tasks.iter().filter(|t| t.archived).count() }
    }
}
