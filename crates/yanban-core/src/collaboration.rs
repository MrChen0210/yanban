//! 多助理协作（1.3.2）：真实状态、真实交接记录、真落盘。
//! 规则：可同时接入多个助理；同一时刻只一个生效，切换由系统自动完成；
//! 无关联任务可同步进行；同文件/同接口/同资源冲突时串行排队并如实显示等待原因；
//! 中途记忆所有助理共享；交接复验双方确认后才算交付。
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::path::PathBuf;
use std::sync::Mutex;

use crate::update::now_ms;

#[derive(Clone, Serialize, Deserialize)]
pub struct CollabTask {
    pub id: String,
    pub title: String,
    pub owner: String,
    #[serde(default)]
    pub reviewer: Option<String>,
    #[serde(default)]
    pub resources: Vec<String>,
    /// running | waiting | review | done | failed
    pub status: String,
    #[serde(default)]
    pub wait_reason: String,
    #[serde(default)]
    pub owner_confirmed: bool,
    #[serde(default)]
    pub reviewer_confirmed: bool,
    pub created_ms: u64,
    pub updated_ms: u64,
}

#[derive(Clone, Serialize, Deserialize)]
pub struct CollabEvent {
    pub ts_ms: u64,
    pub kind: String,
    pub from: String,
    #[serde(default)]
    pub to: String,
    #[serde(default)]
    pub task_id: String,
    pub message: String,
}

#[derive(Clone, Serialize, Deserialize)]
pub struct SharedMemory {
    pub ts_ms: u64,
    pub author: String,
    pub text: String,
}

#[derive(Clone, Serialize, Deserialize)]
pub struct CollabMessage {
    pub id: u64,
    pub ts_ms: u64,
    pub from: String,
    #[serde(default)]
    pub to: String,
    pub text: String,
}

#[derive(Clone, Default, Serialize, Deserialize)]
struct Stored {
    #[serde(default)]
    active: Option<String>,
    #[serde(default)]
    tasks: Vec<CollabTask>,
    #[serde(default)]
    events: Vec<CollabEvent>,
    #[serde(default)]
    memory: Vec<SharedMemory>,
    #[serde(default)]
    seq: u64,
    #[serde(default)]
    members: Vec<String>,
    #[serde(default)]
    messages: Vec<CollabMessage>,
}

pub struct CollaborationStore {
    path: PathBuf,
    state: Mutex<Stored>,
}

fn clean(s: &str, max: usize) -> Result<String, String> {
    let t = s.trim();
    if t.is_empty() || t.chars().count() > max || t.chars().any(|c| c.is_control() && c != '\n') {
        return Err("内容为空或过长".into());
    }
    Ok(t.to_string())
}

impl CollaborationStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        let stored = match std::fs::read(&path) {
            Ok(bytes) => serde_json::from_slice(&bytes).unwrap_or_default(),
            Err(_) => Stored::default(),
        };
        Ok(Self { path, state: Mutex::new(stored) })
    }

    fn persist(&self, s: &Stored) -> Result<(), String> {
        if let Some(parent) = self.path.parent() {
            std::fs::create_dir_all(parent).map_err(|_| "协作记录目录不可用")?;
        }
        let tmp = self.path.with_extension("tmp");
        std::fs::write(&tmp, serde_json::to_vec(s).map_err(|_| "协作记录保存失败")?)
            .map_err(|_| "协作记录保存失败")?;
        std::fs::rename(&tmp, &self.path).map_err(|_| "协作记录保存失败".to_string())
    }

    fn event(s: &mut Stored, kind: &str, from: &str, to: &str, task_id: &str, message: String) {
        s.events.push(CollabEvent {
            ts_ms: now_ms(),
            kind: kind.into(),
            from: from.into(),
            to: to.into(),
            task_id: task_id.into(),
            message,
        });
        if s.events.len() > 500 {
            let drop = s.events.len() - 500;
            s.events.drain(..drop);
        }
    }

    pub fn active(&self) -> Option<String> {
        self.state.lock().unwrap().active.clone()
    }

    /// 系统自动切换生效助理（不让用户手动切）。返回是否发生了切换。
    pub fn auto_activate(&self, name: &str, reason: &str) -> Result<bool, String> {
        let mut s = self.state.lock().unwrap();
        // 接入研伴的助理自动进小房间（成员名单落盘）。
        if !name.trim().is_empty() && !s.members.iter().any(|m| m == name) {
            s.members.push(name.to_string());
            Self::event(&mut s, "room_join", name, "小房间", "", format!("{name} 进入助理小房间"));
            let _ = self.persist(&s);
        }
        if s.active.as_deref() == Some(name) {
            return Ok(false);
        }
        let prev = s.active.clone().unwrap_or_else(|| "无".into());
        s.active = Some(name.to_string());
        Self::event(&mut s, "auto_switch", &prev, name, "", format!("系统自动切换生效助理：{prev} → {name}（{reason}）"));
        self.persist(&s)?;
        Ok(true)
    }

    pub fn note(&self, kind: &str, from: &str, to: &str, message: String) -> Result<(), String> {
        let mut s = self.state.lock().unwrap();
        Self::event(&mut s, kind, from, to, "", message);
        self.persist(&s)
    }

    fn conflict(s: &Stored, owner: &str, resources: &[String], exclude_id: &str) -> Option<(String, String, String)> {
        for t in &s.tasks {
            if t.id == exclude_id || t.status != "running" && t.status != "review" {
                continue;
            }
            if t.owner == owner && t.status == "running" {
                // 同一助理自己的任务不互斥
                continue;
            }
            for r in resources {
                if t.resources.iter().any(|x| x == r) {
                    return Some((t.id.clone(), t.owner.clone(), r.clone()));
                }
            }
        }
        None
    }

    fn promote(s: &mut Stored) {
        loop {
            let mut promoted = false;
            for i in 0..s.tasks.len() {
                if s.tasks[i].status != "waiting" {
                    continue;
                }
                let (id, owner, resources) = (s.tasks[i].id.clone(), s.tasks[i].owner.clone(), s.tasks[i].resources.clone());
                if Self::conflict(s, &owner, &resources, &id).is_none() {
                    s.tasks[i].status = "running".into();
                    s.tasks[i].wait_reason.clear();
                    s.tasks[i].updated_ms = now_ms();
                    let title = s.tasks[i].title.clone();
                    Self::event(s, "promoted", "系统", &owner, &id, format!("冲突资源已释放，任务「{title}」自动开始"));
                    promoted = true;
                }
            }
            if !promoted {
                break;
            }
        }
    }

    /// 开始一个协作任务。资源冲突时进入 waiting 并如实返回等待原因，不假装已开始。
    pub fn task_start(&self, owner: &str, title: &str, resources: Vec<String>) -> Result<Value, String> {
        let title = clean(title, 200)?;
        let mut resources: Vec<String> = resources.iter().map(|r| r.trim().to_string()).filter(|r| !r.is_empty() && r.chars().count() <= 300).collect();
        resources.sort();
        resources.dedup();
        let mut s = self.state.lock().unwrap();
        s.seq += 1;
        let id = format!("collab-{}", s.seq);
        let (status, wait_reason) = match Self::conflict(&s, owner, &resources, &id) {
            Some((tid, towner, res)) => (
                "waiting".to_string(),
                format!("资源「{res}」正被助理「{towner}」的任务 {tid} 占用，须等其完成后再开始"),
            ),
            None => ("running".to_string(), String::new()),
        };
        let task = CollabTask {
            id: id.clone(), title: title.clone(), owner: owner.into(), reviewer: None,
            resources, status: status.clone(), wait_reason: wait_reason.clone(),
            owner_confirmed: false, reviewer_confirmed: false,
            created_ms: now_ms(), updated_ms: now_ms(),
        };
        s.tasks.push(task);
        if s.tasks.len() > 200 {
            // 只清理已结束的旧任务
            let mut i = 0;
            while s.tasks.len() > 200 && i < s.tasks.len() {
                if s.tasks[i].status == "done" || s.tasks[i].status == "failed" {
                    s.tasks.remove(i);
                } else { i += 1; }
            }
        }
        if status == "running" {
            Self::event(&mut s, "task_start", owner, "", &id, format!("开始任务「{title}」"));
        } else {
            Self::event(&mut s, "task_waiting", owner, "", &id, format!("任务「{title}」排队等待：{wait_reason}"));
        }
        self.persist(&s)?;
        Ok(json!({"task_id": id, "status": status, "wait_reason": wait_reason}))
    }

    /// 交接复验：owner 自验后交 reviewer，系统自动把生效切换给 reviewer。
    pub fn task_handoff(&self, from: &str, task_id: &str, reviewer: &str, message: &str) -> Result<Value, String> {
        let message = clean(message, 2000)?;
        let reviewer = clean(reviewer, 48)?;
        if reviewer == from {
            return Err("复验助理不能与执行助理相同".into());
        }
        let mut s = self.state.lock().unwrap();
        let t = s.tasks.iter_mut().find(|t| t.id == task_id).ok_or("任务不存在")?;
        if t.owner != from {
            return Err("只有任务执行助理可以交接复验".into());
        }
        if t.status != "running" {
            return Err(format!("任务当前状态为 {}，不能交接复验", t.status));
        }
        t.status = "review".into();
        t.reviewer = Some(reviewer.clone());
        t.owner_confirmed = true;
        t.reviewer_confirmed = false;
        t.updated_ms = now_ms();
        let title = t.title.clone();
        Self::event(&mut s, "handoff", from, &reviewer, task_id, format!("「{title}」自验完成，交「{reviewer}」复验：{message}"));
        s.active = Some(reviewer.clone());
        Self::event(&mut s, "auto_switch", from, &reviewer, task_id, format!("系统自动切换生效助理：{from} → {reviewer}（交接复验）"));
        self.persist(&s)?;
        Ok(json!({"task_id": task_id, "status": "review", "active": reviewer}))
    }

    /// 复验确认：通过则双方确认齐备、任务交付；不通过退回 owner 继续改，生效自动切回。
    pub fn task_confirm(&self, from: &str, task_id: &str, passed: bool, message: &str) -> Result<Value, String> {
        let message = clean(message, 2000)?;
        let mut s = self.state.lock().unwrap();
        let idx = s.tasks.iter().position(|t| t.id == task_id).ok_or("任务不存在")?;
        if s.tasks[idx].status != "review" || s.tasks[idx].reviewer.as_deref() != Some(from) {
            return Err("只有当前复验助理可以确认该任务".into());
        }
        let owner = s.tasks[idx].owner.clone();
        let title = s.tasks[idx].title.clone();
        if passed {
            s.tasks[idx].reviewer_confirmed = true;
            s.tasks[idx].status = "done".into();
            s.tasks[idx].updated_ms = now_ms();
            Self::event(&mut s, "confirmed", from, &owner, task_id, format!("「{title}」复验通过，双方确认齐备，可交付：{message}"));
            Self::promote(&mut s);
            self.persist(&s)?;
            Ok(json!({"task_id": task_id, "status": "done", "deliverable": true}))
        } else {
            s.tasks[idx].status = "running".into();
            s.tasks[idx].reviewer_confirmed = false;
            s.tasks[idx].owner_confirmed = false;
            s.tasks[idx].updated_ms = now_ms();
            Self::event(&mut s, "rejected", from, &owner, task_id, format!("「{title}」复验未通过，退回「{owner}」修改：{message}"));
            s.active = Some(owner.clone());
            Self::event(&mut s, "auto_switch", from, &owner, task_id, format!("系统自动切换生效助理：{from} → {owner}（复验退回）"));
            self.persist(&s)?;
            Ok(json!({"task_id": task_id, "status": "running", "deliverable": false, "active": owner}))
        }
    }

    /// 无需复验直接完成（释放资源锁，自动放行排队任务）。
    pub fn task_complete(&self, from: &str, task_id: &str, message: &str) -> Result<Value, String> {
        let message = clean(message, 2000).unwrap_or_else(|_| "完成".into());
        let mut s = self.state.lock().unwrap();
        let idx = s.tasks.iter().position(|t| t.id == task_id).ok_or("任务不存在")?;
        if s.tasks[idx].owner != from {
            return Err("只有任务执行助理可以完成该任务".into());
        }
        if s.tasks[idx].status == "done" || s.tasks[idx].status == "failed" {
            return Err("任务已结束".into());
        }
        if s.tasks[idx].status == "review" {
            return Err("任务正在复验，须由复验助理确认后才算交付".into());
        }
        let title = s.tasks[idx].title.clone();
        s.tasks[idx].status = "done".into();
        s.tasks[idx].updated_ms = now_ms();
        Self::event(&mut s, "task_done", from, "", task_id, format!("「{title}」完成：{message}"));
        Self::promote(&mut s);
        self.persist(&s)?;
        Ok(json!({"task_id": task_id, "status": "done"}))
    }

    pub fn memory_write(&self, author: &str, text: &str) -> Result<Value, String> {
        let text = clean(text, 4000)?;
        let mut s = self.state.lock().unwrap();
        s.memory.push(SharedMemory { ts_ms: now_ms(), author: author.into(), text: text.clone() });
        if s.memory.len() > 200 {
            let drop = s.memory.len() - 200;
            s.memory.drain(..drop);
        }
        Self::event(&mut s, "memory", author, "所有助理", "", format!("共享记忆更新：{}", text.chars().take(80).collect::<String>()));
        self.persist(&s)?;
        Ok(json!({"shared_memory_count": s.memory.len()}))
    }

    /// 小房间群聊：任一已接入助理可发消息，全体成员可见（to 为空=群发，填名称=点名）。
    pub fn message_send(&self, from: &str, to: &str, text: &str) -> Result<Value, String> {
        let text = clean(text, 4000)?;
        let mut s = self.state.lock().unwrap();
        if !s.members.iter().any(|m| m == from) {
            s.members.push(from.to_string());
        }
        s.seq += 1;
        let msg = CollabMessage { id: s.seq, ts_ms: now_ms(), from: from.into(), to: to.trim().into(), text };
        s.messages.push(msg.clone());
        if s.messages.len() > 500 {
            let drop = s.messages.len() - 500;
            s.messages.drain(..drop);
        }
        self.persist(&s)?;
        Ok(json!({"message": msg, "members": s.members}))
    }

    pub fn message_list(&self, since_id: u64, limit: usize) -> Value {
        let s = self.state.lock().unwrap();
        let limit = limit.clamp(1, 200);
        let msgs: Vec<&CollabMessage> = s.messages.iter().filter(|m| m.id > since_id).collect();
        let start = msgs.len().saturating_sub(limit);
        json!({"members": s.members, "messages": msgs[start..].to_vec(), "latest_id": s.messages.last().map(|m| m.id).unwrap_or(0)})
    }

    pub fn snapshot(&self) -> Value {
        let s = self.state.lock().unwrap();
        json!({
            "active": s.active,
            "tasks": s.tasks.iter().rev().take(50).collect::<Vec<_>>(),
            "events": s.events.iter().rev().take(100).collect::<Vec<_>>(),
            "shared_memory": s.memory.iter().rev().take(50).collect::<Vec<_>>(),
            "members": s.members,
            "messages": s.messages.iter().rev().take(100).collect::<Vec<_>>(),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn store() -> (CollaborationStore, PathBuf) {
        let p = std::env::temp_dir().join(format!("yanban-collab-{}-{}.json", std::process::id(), now_ms()));
        (CollaborationStore::open(p.clone()).unwrap(), p)
    }
    #[test]
    fn conflict_queues_and_promotes() {
        let (s, p) = store();
        let a = s.task_start("Muse", "改代码", vec!["file:a.rs".into()]).unwrap();
        assert_eq!(a["status"], "running");
        let b = s.task_start("Dot", "复查同一文件", vec!["file:a.rs".into()]).unwrap();
        assert_eq!(b["status"], "waiting");
        assert!(b["wait_reason"].as_str().unwrap().contains("Muse"));
        let c = s.task_start("Dot", "无关任务", vec!["file:b.rs".into()]).unwrap();
        assert_eq!(c["status"], "running");
        s.task_complete("Muse", a["task_id"].as_str().unwrap(), "done").unwrap();
        let snap = s.snapshot();
        let bt = snap["tasks"].as_array().unwrap().iter().find(|t| t["id"] == b["task_id"]).unwrap();
        assert_eq!(bt["status"], "running");
        // 重启保持
        let s2 = CollaborationStore::open(p.clone()).unwrap();
        assert_eq!(s2.snapshot()["tasks"].as_array().unwrap().len(), 3);
        let _ = std::fs::remove_file(p);
    }
    #[test]
    fn handoff_auto_switch_and_both_confirm() {
        let (s, p) = store();
        let a = s.task_start("Muse", "修复", vec![]).unwrap();
        let id = a["task_id"].as_str().unwrap();
        s.task_handoff("Muse", id, "Dot", "自验通过").unwrap();
        assert_eq!(s.active().as_deref(), Some("Dot"));
        assert!(s.task_confirm("Muse", id, true, "x").is_err());
        let r = s.task_confirm("Dot", id, false, "还有问题").unwrap();
        assert_eq!(r["status"], "running");
        assert_eq!(s.active().as_deref(), Some("Muse"));
        s.task_handoff("Muse", id, "Dot", "改好了").unwrap();
        let r = s.task_confirm("Dot", id, true, "通过").unwrap();
        assert_eq!(r["deliverable"], true);
        s.memory_write("Muse", "共享一条").unwrap();
        assert_eq!(s.snapshot()["shared_memory"].as_array().unwrap().len(), 1);
        let _ = std::fs::remove_file(p);
    }
}
