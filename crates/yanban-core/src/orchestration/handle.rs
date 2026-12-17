//! 稳定句柄：Run/Task 标识与可跨重启寻址的 AgentHandle。
//!
//! 窗口 label 规则固定为 `worker-<run_id>-<task_id>`，重启后依据 run.json
//! 重建的句柄仍能指向同一个 worker 窗口/日志，不靠「按焦点猜面板」。

use serde::{Deserialize, Serialize};

pub type RunId = String;
pub type TaskId = u64;

/// 句柄所属角色。Orchestrator 自身与 worker 子进程/子窗口共用同一套地址结构。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum AgentKind {
    Orchestrator,
    Worker,
}

/// 可序列化的稳定地址，持久化进 run.json / inbox，重启后可重建。
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct AgentHandle {
    pub run_id: RunId,
    pub task_id: TaskId,
    pub session_key: String,
    pub window_label: String,
    pub kind: AgentKind,
}

impl AgentHandle {
    /// worker 句柄：window_label 必须为 `worker-<run_id>-<task_id>`（跨重启稳定）。
    pub fn worker(run_id: &str, task_id: TaskId) -> Self {
        AgentHandle {
            run_id: run_id.to_string(),
            task_id,
            session_key: format!("w-{task_id}"),
            window_label: worker_window_label(run_id, task_id),
            kind: AgentKind::Worker,
        }
    }

    /// 总控句柄（Run 命名空间的收件箱拥有者）。
    pub fn orchestrator(run_id: &str) -> Self {
        AgentHandle {
            run_id: run_id.to_string(),
            task_id: 0,
            session_key: "orchestrator".to_string(),
            window_label: format!("orchestrator-{run_id}"),
            kind: AgentKind::Orchestrator,
        }
    }
}

/// 窗口 label 的唯一定义点，禁止在别处拼接。
pub fn worker_window_label(run_id: &str, task_id: TaskId) -> String {
    format!("worker-{run_id}-{task_id}")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn worker_window_label_is_stable_and_addressable() {
        let handle = AgentHandle::worker("run-20261217-ab12cd", 3);
        assert_eq!(handle.window_label, "worker-run-20261217-ab12cd-3");
        // 同一 (run, task) 无论重建多少次，label 一致（可寻址）。
        assert_eq!(handle.window_label, AgentHandle::worker("run-20261217-ab12cd", 3).window_label);
        assert_eq!(handle.session_key, "w-3");
        assert_eq!(handle.kind, AgentKind::Worker);
    }

    #[test]
    fn handles_round_trip_through_json() {
        let handle = AgentHandle::orchestrator("run-x");
        let json = serde_json::to_string(&handle).unwrap();
        let back: AgentHandle = serde_json::from_str(&json).unwrap();
        assert_eq!(handle, back);
    }
}
