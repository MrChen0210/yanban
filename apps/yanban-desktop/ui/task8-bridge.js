/* Task 8 bridge: the minimal orchestration panel. Every value comes from real
 * orchestration IPC; this file only renders runs, task DAG status, per-task logs
 * and the summary report. */
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const esc = (value) => {
    if (typeof window.escHtml === 'function') return window.escHtml(String(value == null ? '' : value));
    return String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  };

  const STATUS_LABELS = {
    pending: '待派发', dispatching: '派发中', running: '运行中',
    retrying: '重试中', done: '完成', failed: '失败', blocked: '已阻塞'
  };
  const RUN_LABELS = { running: '运行中', done: '已完成', failed: '失败' };
  const TERMINAL = new Set(['done', 'failed', 'blocked']);

  const state = {
    runs: [],
    targets: [],
    current: null,
    expanded: new Set(),
    timer: null,
    listening: false,
    viewSeq: 0,
    refreshSeq: 0
  };

  function statusPill(status) {
    const key = String(status || 'pending');
    const pulse = key === 'running' || key === 'dispatching' || key === 'retrying';
    const failed = key === 'failed' || key === 'blocked';
    return '<span class="orch-status ' + esc(key) + '" data-orch-status="' + esc(key) + '">' +
      (pulse ? '<span class="run-dot"></span>' : '') +
      (failed ? '<span class="unread-dot"></span>' : '') +
      esc(STATUS_LABELS[key] || key) + '</span>';
  }

  function durationText(ms) {
    if (ms == null) return '';
    if (ms < 1000) return Math.round(ms) + 'ms';
    if (ms < 60000) return (ms / 1000).toFixed(1) + 's';
    return Math.floor(ms / 60000) + 'm' + Math.round((ms % 60000) / 1000) + 's';
  }

  function timeText(ms) {
    if (!ms) return '';
    try { return new Date(ms).toLocaleTimeString(); } catch (error) { return ''; }
  }

  function skeletonHtml() {
    return '<div class="wb-pers orch-page" id="orchPage">' +
      '<div class="wb-card">' +
      '<div class="wb-label">编排目标</div>' +
      '<textarea class="orch-goal" id="orchGoal" placeholder="一句话描述要完成的目标，例如：修改 alpha.txt 和 beta.txt 中的版本号，两处互不依赖"></textarea>' +
      '<div class="orch-row"><input class="orch-input" id="orchProject" placeholder="项目目录（默认当前工作区）" spellcheck="false">' +
      '<button class="orch-btn" id="orchStart">开始编排</button></div>' +
      '<div class="wb-desc" id="orchTargetInfo" style="margin-top:8px">正在探测可用智能体…</div>' +
      '<div class="orch-targets" id="orchTargets"></div>' +
      '</div>' +
      '<div><div class="wb-cap-row"><div class="wb-cap">运行记录</div></div>' +
      '<div class="wb-card" id="orchRuns"><div class="orch-empty">暂无编排运行</div></div></div>' +
      '<div id="orchDetail"></div>' +
      '</div>';
  }

  function targetChipsHtml() {
    if (!state.targets.length) return '<span class="orch-target">未探测到可用目标</span>';
    return state.targets.map((target) =>
      '<span class="orch-target" title="' + esc(target.detail || '') + '" data-orch-target="' + esc(target.id) + '">' +
      '<b>' + esc(target.name) + '</b>' + (target.available ? '可用' : esc(target.status || '不可用')) + '</span>'
    ).join('');
  }

  function runsHtml() {
    if (!state.runs.length) return '<div class="orch-empty">暂无编排运行</div>';
    return state.runs.map((run) => {
      const active = state.current && state.current.id === run.id;
      return '<div class="orch-run-row" data-orch-run="' + run.id + '">' +
        '<div class="orch-run-main"><div class="orch-run-title">#' + run.id + ' ' + esc(run.goal) + '</div>' +
        '<div class="orch-run-meta">' + statusPill(run.state) + ' · 成功 ' + run.succeeded + ' / 失败 ' + run.failed +
        (run.running ? ' · 运行中 ' + run.running : '') + ' · ' + timeText(run.created_at_ms) + '</div></div>' +
        '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-orch-open="' + run.id + '">' + (active ? '刷新' : '查看') + '</button></div></div>';
    }).join('');
  }

  function taskActionsHtml(task) {
    const options = state.targets.filter((target) => target.available).map((target) =>
      '<option value="' + esc(target.id) + '">' + esc(target.name) + '</option>'
    ).join('');
    const reassign = task.status === 'failed' || task.status === 'blocked'
      ? '<select data-orch-target-select="' + esc(task.id) + '">' + (options || '<option value="">无可用目标</option>') + '</select>' +
        '<button class="orch-btn ghost btn btn-secondary" data-orch-reassign="' + esc(task.id) + '">改派</button>'
      : '';
    const retry = task.status === 'failed'
      ? '<button class="orch-btn danger" data-orch-retry="' + esc(task.id) + '">重试（同指派）</button>'
      : '';
    const kill = task.status === 'running' || task.status === 'dispatching'
      ? '<button class="orch-btn danger" data-orch-kill="' + esc(task.id) + '">终止进程</button>'
      : '';
    if (!retry && !reassign && !kill) return '';
    return '<div class="orch-task-actions">' + retry + reassign + kill + '</div>';
  }

  function taskHtml(task) {
    const expanded = state.expanded.has(task.id);
    const assignee = task.assignee || {};
    const meta = [];
    meta.push('智能体：' + esc(assignee.name || assignee.target_id || '未指派'));
    if (task.expert_name) meta.push('专家：' + esc(task.expert_name));
    if (task.attempts) meta.push('尝试 ' + task.attempts + ' 次');
    if (task.duration_ms != null) meta.push('耗时 ' + durationText(task.duration_ms));
    if (task.pid) meta.push('PID ' + task.pid);
    const logLines = (task.logs || []).slice(-300).map((entry) =>
      '<span class="log-time">[' + timeText(entry.at_ms) + ']</span> ' +
      (entry.attempt ? '<span class="log-attempt">#' + entry.attempt + '</span> ' : '') +
      esc(entry.text)
    ).join('\n');
    return '<div class="orch-task" data-orch-task="' + esc(task.id) + '" data-orch-task-status="' + esc(task.status) + '">' +
      '<div class="orch-task-head" data-orch-toggle="' + esc(task.id) + '">' + statusPill(task.status) +
      '<span class="orch-task-title">' + esc(task.id) + ' · ' + esc(task.title) + '</span>' +
      '<span class="wb-desc">' + (expanded ? '收起日志' : '查看日志') + '</span></div>' +
      '<div class="orch-task-meta">' + meta.map((part) => '<span>' + part + '</span>').join('') + '</div>' +
      (task.error ? '<div class="wb-desc" style="margin-top:6px;color:var(--danger)">错误：' + esc(task.error) + '</div>' : '') +
      taskActionsHtml(task) +
      (expanded ? '<pre class="orch-log" data-orch-log="' + esc(task.id) + '">' + (logLines || '（暂无日志）') + '</pre>' : '') +
      '</div>';
  }

  function detailHtml(run) {
    if (!run) return '';
    const summary = run.summary;
    const note = summary ? summary.report : (run.state === 'running' ? '编排运行中，尚在等待子任务完成…' : '');
    return '<div><div class="wb-cap-row"><div class="wb-cap">运行 #' + run.id + ' · ' + esc(RUN_LABELS[run.state] || run.state) + '</div>' +
      '<button class="wb-btn-outline btn btn-secondary" data-orch-refresh>刷新</button></div>' +
      '<div class="wb-card"><div class="wb-label">' + esc(run.goal) + '</div>' +
      '<div class="wb-desc">项目：' + esc(run.project_dir) + ' · ' + (run.is_git ? 'git worktree 隔离' : '非 git 独立子目录') +
      ' · 总控：' + esc((run.planner && run.planner.channel_id) || '') + ' / ' + esc((run.planner && run.planner.model) || '') +
      ' · 创建 ' + timeText(run.created_at_ms) + '</div>' +
      '<div style="margin-top:10px">' + (run.tasks || []).map(taskHtml).join('') + '</div>' +
      (summary ? '<div class="orch-summary" data-orch-summary><pre>' + esc(summary.report) + '</pre></div>' : '') +
      (!summary && note ? '<div class="wb-desc" style="margin-top:8px">' + esc(note) + '</div>' : '') +
      '</div></div>';
  }

  function render() {
    const runs = $('#orchRuns');
    if (runs) {
      runs.innerHTML = runsHtml();
      bindRunButtons();
    }
    const detail = $('#orchDetail');
    if (detail) {
      detail.innerHTML = detailHtml(state.current);
      bindDetailButtons();
    }
    const targetHost = $('#orchTargets');
    if (targetHost) targetHost.innerHTML = targetChipsHtml();
    const info = $('#orchTargetInfo');
    if (info) info.textContent = state.targets.length ? ('已探测 ' + state.targets.filter((t) => t.available).length + ' 个可用派发目标') : '未探测到可用派发目标';
  }

  function bindRunButtons() {
    $$('[data-orch-open]').forEach((button) => {
      button.onclick = () => openRun(Number(button.dataset.orchOpen));
    });
  }

  function bindDetailButtons() {
    $$('[data-orch-toggle]').forEach((head) => {
      head.onclick = () => {
        const id = head.dataset.orchToggle;
        if (state.expanded.has(id)) state.expanded.delete(id); else state.expanded.add(id);
        render();
      };
    });
    $$('[data-orch-refresh]').forEach((button) => { button.onclick = () => refreshCurrent(); });
    $$('[data-orch-retry]').forEach((button) => {
      button.onclick = async () => {
        if (!state.current) return;
        button.disabled = true;
        try {
          const retried = await invoke('orchestration_task_retry', { runId: state.current.id, taskId: button.dataset.orchRetry });
          state.viewSeq += 1;
          state.refreshSeq += 1;
          state.current = retried;
          await refreshRuns();
          render();
          toast('子任务已重试');
        } catch (error) {
          window.__task8.lastError = String(error);
          toast(String(error));
        } finally { button.disabled = false; }
      };
    });
    $$('[data-orch-reassign]').forEach((button) => {
      button.onclick = async () => {
        if (!state.current) return;
        const taskId = button.dataset.orchReassign;
        const select = $('[data-orch-target-select="' + taskId + '"]');
        const targetId = select ? select.value : '';
        if (!targetId) { toast('没有可用的改派目标'); return; }
        button.disabled = true;
        try {
          const reassigned = await invoke('orchestration_task_reassign', { runId: state.current.id, taskId, targetId });
          state.viewSeq += 1;
          state.refreshSeq += 1;
          state.current = reassigned;
          await refreshRuns();
          render();
          toast('子任务已改派');
        } catch (error) {
          window.__task8.lastError = String(error);
          toast(String(error));
        } finally { button.disabled = false; }
      };
    });
    $$('[data-orch-kill]').forEach((button) => {
      button.onclick = async () => {
        if (!state.current) return;
        button.disabled = true;
        try {
          await invoke('orchestration_task_kill', { runId: state.current.id, taskId: button.dataset.orchKill });
          await Promise.all([refreshRuns(), refreshCurrent()]);
          render();
          toast('已终止子任务进程');
        } catch (error) {
          window.__task8.lastError = String(error);
          toast(String(error));
        } finally { button.disabled = false; }
      };
    });
  }

  async function refreshTargets() {
    try {
      const result = await invoke('orchestration_agents');
      state.targets = result.targets || [];
    } catch (error) {
      state.targets = [];
      window.__task8.lastError = String(error);
    }
  }

  async function refreshRuns() {
    try {
      state.runs = await invoke('orchestration_run_list');
    } catch (error) {
      window.__task8.lastError = String(error);
    }
  }

  async function refreshCurrent() {
    if (!state.current) return;
    const runId = state.current.id;
    const view = state.viewSeq;
    const request = ++state.refreshSeq;
    try {
      const run = await invoke('orchestration_run_get', { runId });
      if (view === state.viewSeq && request === state.refreshSeq && state.current && state.current.id === runId) {
        state.current = run;
      }
    } catch (error) {
      window.__task8.lastError = String(error);
    }
  }

  async function refreshAll() {
    await Promise.all([refreshTargets(), refreshRuns()]);
    if (state.current) await refreshCurrent();
    render();
    syncPolling();
  }

  function syncPolling() {
    const should = state.current && state.current.state === 'running';
    if (should && !state.timer) {
      state.timer = setInterval(async () => {
        await Promise.all([refreshRuns(), refreshCurrent()]);
        render();
        syncPolling();
      }, 900);
    } else if (!should && state.timer) {
      clearInterval(state.timer);
      state.timer = null;
    }
  }

  async function openRun(id) {
    const seq = ++state.viewSeq;
    state.refreshSeq += 1;
    try {
      const run = await invoke('orchestration_run_get', { runId: id });
      if (seq !== state.viewSeq) return;
      state.current = run;
      state.expanded = new Set();
      render();
      syncPolling();
    } catch (error) {
      window.__task8.lastError = String(error);
      toast(String(error));
    }
  }

  async function startRun() {
    const goal = ($('#orchGoal') || {}).value || '';
    const project = ($('#orchProject') || {}).value || '';
    const button = $('#orchStart');
    if (!goal.trim()) { toast('请先填写编排目标'); return; }
    if (button) button.disabled = true;
    try {
      const run = await invoke('orchestration_run_create', { goal: goal.trim(), projectDir: project.trim() || null });
      state.viewSeq += 1;
      state.refreshSeq += 1;
      state.current = run;
      state.expanded = new Set();
      if (!project.trim()) {
        const projectInput = $('#orchProject');
        if (projectInput) projectInput.value = run.project_dir;
      }
      await refreshAll();
      await openRun(run.id);
      toast('编排运行已创建');
    } catch (error) {
      window.__task8.lastError = String(error);
      toast(String(error));
    } finally { if (button) button.disabled = false; }
  }

  function init(root) {
    const start = $('#orchStart', root);
    if (start) start.onclick = startRun;
    if (!window.__task8ProjectFilled) {
      window.__task8ProjectFilled = true;
      invoke('app_state').then((app) => {
        const input = $('#orchProject');
        if (input && !input.value && app && app.project_path) input.value = app.project_path;
      }).catch(() => {});
    }
    if (!state.listening) {
      state.listening = true;
      tauri.event.listen('yanban://orchestration/progress', () => {
        refreshRuns().then(() => { if (state.current) return refreshCurrent(); }).then(() => { render(); syncPolling(); }).catch(() => {});
      }).catch(() => {});
    }
    refreshAll();
  }

  window.smOrchestrateHtml = skeletonHtml;
  window.initOrchestrateUI = init;
  window.__task8 = {
    lastError: '',
    state,
    refresh: refreshAll,
    openRun,
    startRun,
    render,
    statusLabels: STATUS_LABELS
  };
})();
