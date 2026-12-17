// 多 Agent 编排总控面板：创建 Run、添加 Task、派发、查看依赖/inbox、gate 同意/拒绝。
// 只做渲染与 IPC；状态机/并发/超时/worktree 全在 Rust Orchestrator 内。
(() => {
  const $ = (id) => document.getElementById(id);
  const T = window.__TAURI__;
  const invoke = (cmd, args) => T.core.invoke(cmd, args);
  const listen = T?.event?.listen;

  let currentRun = null;   // RunView
  let inboxCursors = {};   // run_id -> cursor
  let busy = false;

  const stateLabel = (s) => ({
    pending: "待开始", ready: "就绪", dispatched: "已派发", running: "运行中",
    blocked: "被阻塞", done: "已完成", failed: "失败", skipped: "已跳过", interrupted: "已中断",
  }[s] || s);

  function notice(msg) {
    const el = $("orch-notice");
    if (el) el.textContent = msg || "";
  }

  async function loadRuns() {
    try {
      const runs = await invoke("orchestration_list_runs");
      const box = $("orch-runs");
      box.innerHTML = "";
      if (!runs.length) {
        box.innerHTML = '<p class="orch-empty">还没有 Run。请在右侧创建。</p>';
        return;
      }
      for (const run of runs) {
        const item = document.createElement("button");
        item.className = "orch-run-item" + (currentRun && currentRun.run_id === run.run_id ? " active" : "");
        item.innerHTML = `<strong>${escapeHtml(run.goal || "(无目标)")}</strong><small>${run.run_id}</small><span class="orch-run-status" data-status="${run.status}">${run.status}</span>`;
        item.onclick = () => selectRun(run.run_id);
        box.appendChild(item);
      }
    } catch (e) {
      notice("加载 Run 列表失败：" + e);
    }
  }

  async function selectRun(runId) {
    try {
      currentRun = await invoke("orchestration_snapshot", { runId });
      renderRun();
      await loadRuns();
      await loadInbox();
    } catch (e) {
      notice("读取 Run 失败：" + e);
    }
  }

  async function refreshCurrent() {
    if (!currentRun) return;
    try {
      currentRun = await invoke("orchestration_snapshot", { runId: currentRun.run_id });
      renderRun();
      await loadInbox();
    } catch (e) {
      notice("刷新失败：" + e);
    }
  }

  function renderRun() {
    const head = $("orch-run-head");
    const tasksBox = $("orch-tasks");
    if (!currentRun) {
      head.innerHTML = '<p class="orch-empty">选择一个 Run 查看任务与依赖。</p>';
      tasksBox.innerHTML = "";
      return;
    }
    const r = currentRun;
    head.innerHTML = `<div class="orch-head-row"><strong>${escapeHtml(r.goal)}</strong><span class="orch-run-status" data-status="${r.status}">${r.status}</span></div>
      <small>run=${r.run_id} · base=${short(r.base_commit)} · repo=${escapeHtml(r.repo_root)}</small>`;

    tasksBox.innerHTML = "";
    if (!r.tasks.length) {
      tasksBox.innerHTML = '<p class="orch-empty">还没有任务。用下方表单添加。</p>';
      return;
    }
    for (const t of r.tasks) {
      const card = document.createElement("div");
      card.className = "orch-task";
      const deps = t.depends_on.length ? t.depends_on.map((d) => "#" + d).join(", ") : "—";
      const badge = `<span class="orch-task-state" data-state="${t.state}">${stateLabel(t.state)}</span>`;
      const detail = [];
      if (t.summary) detail.push(`摘要：${escapeHtml(t.summary)}`);
      if (t.reason) detail.push(`原因：${escapeHtml(t.reason)}`);
      if (t.exit_code != null) detail.push(`退出码：${t.exit_code}`);
      if (t.verdict_passed != null) detail.push(`验收：${t.verdict_passed ? "通过" : "未通过"}`);
      if (t.worktree) detail.push(`worktree：${escapeHtml(t.worktree)}`);
      card.innerHTML = `<div class="orch-task-head"><span class="orch-task-id">#${t.task_id}</span>
        <strong>${escapeHtml(t.title)}</strong>${badge}
        <span class="orch-task-gate">gate:${t.gate}</span>
        <span class="orch-task-deps">依赖 ${deps}</span></div>
        <div class="orch-task-prompt">${escapeHtml(t.prompt)}</div>
        ${detail.length ? `<div class="orch-task-detail">${detail.join(" · ")}</div>` : ""}`;

      const actions = document.createElement("div");
      actions.className = "orch-task-actions";
      const dispatchBtn = mkBtn("派发", () => doDispatch(t.task_id), t.state === "ready" || t.state === "pending");
      actions.appendChild(dispatchBtn);
      if (t.awaiting_gate) {
        actions.appendChild(mkBtn("同意", () => doGate(t.task_id, true), true, "primary"));
        actions.appendChild(mkBtn("拒绝", () => doGate(t.task_id, false), true, "danger"));
      }
      if (!["done", "failed", "skipped"].includes(t.state)) {
        actions.appendChild(mkBtn("取消", () => doCancel(t.task_id), true));
      }
      if (["dispatched", "running", "done", "failed"].includes(t.state)) {
        actions.appendChild(mkBtn("验收", () => doVerify(t.task_id), true));
      }
      card.appendChild(actions);
      tasksBox.appendChild(card);
    }
  }

  function mkBtn(text, onClick, enabled, cls) {
    const b = document.createElement("button");
    b.className = "orch-btn " + (cls || "");
    b.textContent = text;
    b.disabled = !enabled;
    b.onclick = onClick;
    return b;
  }

  async function doDispatch(taskId) {
    if (busy) return;
    busy = true;
    try {
      await invoke("orchestration_dispatch", { runId: currentRun.run_id, taskId });
      notice(`任务 #${taskId} 已派发，worker 窗口正在打开…`);
      await refreshCurrent();
    } catch (e) {
      notice("派发失败：" + e);
    } finally {
      busy = false;
    }
  }

  async function doGate(taskId, approve) {
    try {
      currentRun = await invoke("orchestration_gate", { runId: currentRun.run_id, taskId, approve, note: approve ? "总控同意" : "总控拒绝" });
      renderRun();
      await loadInbox();
    } catch (e) {
      notice("审批失败：" + e);
    }
  }

  async function doCancel(taskId) {
    try {
      currentRun = await invoke("orchestration_cancel", { runId: currentRun.run_id, taskId });
      renderRun();
    } catch (e) {
      notice("取消失败：" + e);
    }
  }

  async function doVerify(taskId) {
    try {
      const verdict = await invoke("orchestration_verify", { runId: currentRun.run_id, taskId });
      notice(`任务 #${taskId} 验收：${verdict.passed ? "通过" : "未通过"} — ${verdict.detail}`);
      await refreshCurrent();
    } catch (e) {
      notice("验收失败：" + e);
    }
  }

  async function createRun() {
    if (busy) return;
    const goal = $("orch-goal").value.trim();
    let repo = $("orch-repo").value.trim();
    if (!goal) { notice("请填写 Run 目标"); return; }
    if (!repo) {
      try { repo = (await invoke("app_state")).project_path || ""; } catch { repo = ""; }
    }
    if (!repo) { notice("请填写仓库路径"); return; }
    busy = true;
    try {
      const view = await invoke("orchestration_create_run", { goal, repoPath: repo });
      $("orch-goal").value = "";
      currentRun = view;
      renderRun();
      await loadRuns();
      notice(`已创建 Run ${view.run_id}`);
    } catch (e) {
      notice("创建 Run 失败：" + e);
    } finally {
      busy = false;
    }
  }

  async function addTask(ev) {
    ev.preventDefault();
    if (!currentRun) { notice("请先创建或选择一个 Run"); return; }
    const title = $("orch-task-title").value.trim();
    const prompt = $("orch-task-prompt").value.trim();
    if (!prompt) { notice("请填写任务 prompt"); return; }
    const depsRaw = $("orch-task-deps").value.trim();
    const depends_on = depsRaw ? depsRaw.split(",").map((s) => Number(s.trim())).filter((n) => Number.isFinite(n) && n > 0) : [];
    const gate = $("orch-task-gate").value;
    const verifyRaw = $("orch-task-verify").value.trim();
    let verify = { kind: "NonEmptyCommit" };
    if (verifyRaw) {
      const files = verifyRaw.split(",").map((s) => s.trim()).filter(Boolean).map((entry) => {
        const idx = entry.indexOf("=");
        return idx >= 0 ? [entry.slice(0, idx).trim(), entry.slice(idx + 1)] : [entry, null];
      });
      verify = { kind: "FilesExist", value: files };
    }
    const spec = { title, prompt, depends_on, gate, timeout_secs: 900, keep_worktree: false, verify };
    try {
      const taskId = await invoke("orchestration_add_task", { runId: currentRun.run_id, spec });
      $("orch-task-title").value = "";
      $("orch-task-prompt").value = "";
      $("orch-task-deps").value = "";
      $("orch-task-verify").value = "";
      notice(`已添加任务 #${taskId}`);
      await refreshCurrent();
    } catch (e) {
      notice("添加任务失败：" + e);
    }
  }

  async function loadInbox() {
    if (!currentRun) return;
    const cursor = inboxCursors[currentRun.run_id] || 0;
    try {
      const page = await invoke("orchestration_inbox", { runId: currentRun.run_id, cursor });
      inboxCursors[currentRun.run_id] = page.cursor;
      const box = $("orch-inbox");
      if ((page.messages || []).length) {
        for (const m of page.messages) {
          const row = document.createElement("div");
          row.className = "orch-inbox-row";
          row.innerHTML = `<span class="orch-inbox-seq">#${m.seq}</span><span class="orch-inbox-task">任务 ${m.task_id}</span><span class="orch-inbox-kind">${m.kind}</span><span class="orch-inbox-body">${escapeHtml(JSON.stringify(m.payload))}</span>`;
          box.prepend(row);
        }
      }
    } catch (e) {
      /* 忽略 */
    }
  }

  function short(s) { return s ? String(s).slice(0, 10) : "—"; }
  function escapeHtml(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  function wire() {
    const createBtn = $("orch-create-run");
    if (createBtn) createBtn.onclick = createRun;
    const form = $("orch-task-form");
    if (form) form.addEventListener("submit", addTask);
    // 侧栏入口点击后加载。
    const nav = $("nav-orchestration");
    if (nav) nav.addEventListener("click", () => setTimeout(loadRuns, 0));
    if (listen) {
      listen("orchestration-updated", (e) => {
        loadRuns();
        if (currentRun && (e.payload === currentRun.run_id || !e.payload)) refreshCurrent();
      });
    }
    // 面板可见时轮询（依赖 worker 完成由后端 tick 推进）。
    setInterval(() => {
      const panel = $("panel-orchestration");
      if (panel && !panel.classList.contains("hidden")) {
        loadRuns();
        if (currentRun) refreshCurrent();
      }
    }, 2000);
    loadRuns();
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", wire);
  else wire();
})();
