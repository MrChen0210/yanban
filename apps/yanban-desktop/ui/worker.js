// worker 终端只读视图：订阅 worker-stream 显示 codex NDJSON/文本，显示状态与退出码。
// 不主动改任何文件，不做业务判断；只渲染主进程转发的事件与快照。
(() => {
  const $ = (id) => document.getElementById(id);
  const params = new URLSearchParams(location.search);
  const runId = params.get("run") || "";
  const taskId = Number(params.get("task") || "0");

  $("w-task").textContent = String(taskId);
  document.title = `Worker · 任务 ${taskId}`;

  const T = window.__TAURI__;
  const invoke = T?.core?.invoke;
  const listen = T?.event?.listen;

  const term = $("w-term");
  let atBottom = true;
  term.addEventListener("scroll", () => {
    atBottom = term.scrollHeight - term.scrollTop - term.clientHeight < 40;
  });

  function classify(line) {
    // 把一行 NDJSON 归类并做轻度可读化；解析失败就原样显示。
    try {
      const v = JSON.parse(line);
      const type = v.type || "";
      if (type === "item.completed" && v.item) {
        const it = v.item;
        if (it.type === "agent_message" && it.text) return { kind: "msg", text: it.text };
        if (it.type === "command_execution") return { kind: "cmd", text: `$ ${it.command || ""}\n${it.aggregated_output || ""}` };
        if (it.type === "tool_call") return { kind: "tool", text: `[tool] ${it.tool || ""}` };
        if (it.type === "mcp_tool_call") return { kind: "tool", text: `[mcp] ${it.server || ""}.${it.tool || ""}` };
      }
      if (type === "turn.completed") return { kind: "done", text: "— 本轮完成 —" };
      if (type === "turn.failed") return { kind: "err", text: `✗ ${(v.error && v.error.message) || "失败"}` };
      if (type === "error") return { kind: "err", text: `✗ ${v.message || ""}` };
      return { kind: "raw", text: `[${type || "event"}]` };
    } catch {
      return { kind: "raw", text: line };
    }
  }

  function appendLine(line) {
    const { kind, text } = classify(line);
    const el = document.createElement("div");
    el.className = `line ${kind}`;
    el.textContent = text;
    term.appendChild(el);
    if (atBottom) term.scrollTop = term.scrollHeight;
  }

  function setState(state, label) {
    const el = $("w-state");
    el.textContent = label;
    el.dataset.state = state;
  }

  async function refreshSnapshot() {
    if (!invoke || !runId) return;
    try {
      const view = await invoke("orchestration_snapshot", { runId });
      const task = (view.tasks || []).find((t) => t.task_id === taskId);
      if (!task) return;
      setState(task.state, taskStateLabel(task.state));
      if (task.exit_code != null) $("w-exit").textContent = `退出码 ${task.exit_code}`;
      $("w-meta").textContent = `工作树：${task.worktree || "（未创建）"}`;
      if (task.reason) $("w-exit").textContent = (task.exit_code != null ? `退出码 ${task.exit_code} · ` : "") + task.reason;
    } catch {
      /* 忽略瞬时错误 */
    }
  }

  function taskStateLabel(s) {
    return {
      pending: "待开始", ready: "就绪", dispatched: "已派发", running: "运行中",
      blocked: "被阻塞", done: "已完成", failed: "失败", skipped: "已跳过", interrupted: "已中断",
    }[s] || s;
  }

  if (listen) {
    listen("worker-stream", (e) => {
      const p = e.payload || {};
      if (p.run_id === runId && p.task_id === taskId) appendLine(p.line);
    });
    listen("worker-done", (e) => {
      const p = e.payload || {};
      if (p.run_id === runId && p.task_id === taskId) {
        const ok = String(p.status).toLowerCase().includes("ok");
        setState(ok ? "done" : "failed", ok ? "已完成" : "失败");
        if (p.exit_code != null) $("w-exit").textContent = `退出码 ${p.exit_code}`;
        if (p.reason) appendLine(JSON.stringify({ type: "turn.failed", error: { message: p.reason } }));
        refreshSnapshot();
      }
    });
    listen("orchestration-updated", (e) => {
      if (e.payload === runId) refreshSnapshot();
    });
  }

  refreshSnapshot();
  setInterval(refreshSnapshot, 1500);
})();
