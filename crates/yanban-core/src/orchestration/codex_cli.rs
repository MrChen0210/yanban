//! CodexCliExecutor：把 task 交给本机 `codex exec --json -C <worktree> <prompt>`。
//!
//! 输出为 NDJSON（thread/turn/item 事件），由 WorkerHandle 逐行解析。退出码与
//! 最终 agent_message 作为完成权威。默认 `workspace-write` 沙箱把写操作限制在
//! worktree 内；可用环境变量 `YANBAN_CODEX_SANDBOX=bypass` 切到无沙箱模式（仅
//! 用于已在外层隔离的自动化环境）。不向子进程注入任何研伴密钥。

use std::process::Command;

use super::run::TaskNode;
use super::worker::{WorkerExecutor, WorkerHandle};
use super::worktree::WorktreeLease;

pub struct CodexCliExecutor {
    pub codex_bin: String,
    /// true => 追加 `--dangerously-bypass-approvals-and-sandbox`。
    pub bypass_sandbox: bool,
    /// 追加到 `codex exec` 的额外参数（如 `-m <model>`），供 E2E / 定制。
    pub extra_args: Vec<String>,
}

impl CodexCliExecutor {
    pub fn from_env() -> Self {
        let codex_bin = std::env::var("YANBAN_CODEX_BIN").ok().filter(|s| !s.trim().is_empty()).unwrap_or_else(|| "codex".to_string());
        let bypass_sandbox = std::env::var("YANBAN_CODEX_SANDBOX")
            .map(|v| v.eq_ignore_ascii_case("bypass") || v == "1")
            .unwrap_or(false);
        let extra_args = std::env::var("YANBAN_CODEX_EXTRA_ARGS")
            .ok()
            .map(|v| v.split_whitespace().map(str::to_string).collect())
            .unwrap_or_default();
        CodexCliExecutor { codex_bin, bypass_sandbox, extra_args }
    }

    /// 构造一个固定配置的执行器（测试用）。
    pub fn new(codex_bin: impl Into<String>, bypass_sandbox: bool, extra_args: Vec<String>) -> Self {
        CodexCliExecutor { codex_bin: codex_bin.into(), bypass_sandbox, extra_args }
    }
}

impl Default for CodexCliExecutor {
    fn default() -> Self {
        Self::from_env()
    }
}

impl WorkerExecutor for CodexCliExecutor {
    fn spawn(&self, task: &TaskNode, lease: &WorktreeLease) -> Result<WorkerHandle, String> {
        let mut command = Command::new(&self.codex_bin);
        command.arg("exec").arg("--json").arg("-C").arg(&lease.path);
        if self.bypass_sandbox {
            command.arg("--dangerously-bypass-approvals-and-sandbox");
        } else {
            command.arg("-s").arg("workspace-write");
            command.arg("-c").arg("approval_policy=\"never\"");
        }
        for extra in &self.extra_args {
            command.arg(extra);
        }
        // prompt 作为位置参数；stdin 由 WorkerHandle 置 null（立即 EOF 开始本轮）。
        command.arg(&task.prompt);

        // 日志路径：优先用 Orchestrator 指定的 run 目录；缺省时落在 worktree 内。
        let log_dir = if lease.log_dir.as_os_str().is_empty() {
            lease.path.join(".yanban-worker")
        } else {
            lease.log_dir.clone()
        };
        let log_path = log_dir.join("log.ndjson");
        WorkerHandle::spawn(&task.run_id, task, lease, log_path, command)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn executor_bin_defaults_to_codex() {
        // 不依赖真实 codex：仅验证环境解析逻辑。
        std::env::remove_var("YANBAN_CODEX_BIN");
        let ex = CodexCliExecutor::from_env();
        assert!(!ex.codex_bin.is_empty());
    }
}
