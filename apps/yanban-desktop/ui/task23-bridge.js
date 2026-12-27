/* 任务23：项目分工设置、定时任务真实运行记录与 Toast、记忆维护状态。
 * 只调用 Rust IPC；不写死状态、不伪造数据。 */
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  const isWails = !tauri && new URLSearchParams(location.search).get('runtime') === 'wails';
  if ((!tauri || !tauri.core || !tauri.core.invoke) && !isWails) return;
  const invoke = (tauri && tauri.core && tauri.core.invoke)
    ? (cmd, args) => tauri.core.invoke(cmd, args)
    : (cmd, args) => window.__yanbanInvoke(cmd, args);
  const esc = window.escHtml || ((t) => String(t).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])));
  const fmtTime = (ms) => { if (!ms) return '—'; try { return new Date(ms).toLocaleString('zh-CN', { hour12: false }); } catch (_) { return String(ms); } };
  const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text !== undefined) n.textContent = text; return n; };

  /* ---------- B45 项目分工设置 ---------- */
  let rolesOverlay = null;
  window.__t20ProjectRoles = async function (project) {
    if (rolesOverlay) rolesOverlay.remove();
    const projectId = String(project.id);
    const roles = ['规划', '写作', '审阅', '执行'];
    let saved = [];
    let registry = { channels: [] };
    try { saved = await invoke('project_role_list', { projectId }); } catch (_) {}
    try { registry = await invoke('model_registry'); } catch (_) {}
    const options = [];
    for (const channel of registry.channels || []) {
      if (!channel.models || !channel.models.length) continue;
      for (const model of channel.models) {
        options.push({ value: channel.id + '|' + model.id, label: (channel.name || channel.id) + ' / ' + (model.name || model.id), disabled: channel.enabled === false || (channel.status && channel.status !== 'available' && channel.status !== 'Available') });
      }
    }
    const overlay = el('div');
    overlay.id = 'projectRolesOverlay';
    overlay.style.cssText = 'position:fixed;inset:0;background:rgba(15,23,42,.45);display:flex;align-items:center;justify-content:center;z-index:95;padding:24px';
    overlay.innerHTML = '<div role="dialog" aria-modal="true" aria-label="项目分工" style="width:min(680px,92vw);max-height:86vh;overflow:auto;background:#fff;border-radius:16px;box-shadow:0 24px 70px rgba(15,35,70,.24);padding:22px 24px">' +
      '<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:6px"><div><h2 id="projectRolesTitle" style="margin:0;font-size:19px">项目分工 · ' + esc(project.name) + '</h2><p class="t11-muted" style="margin:6px 0 0">为不同角色选择模型；保存在本机，重启后保持。编排派发按角色选模型。</p></div><button id="projectRolesClose" class="modal-x" type="button" aria-label="取消" title="取消" style="position:static;flex:0 0 auto"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button></div>' +
      '<div id="projectRolesRows" style="display:flex;flex-direction:column;gap:10px;margin-top:16px"></div>' +
      '<div style="display:flex;gap:10px;align-items:center;flex-wrap:wrap;margin-top:16px"><button id="projectRolesSave" class="asst-btn-primary btn btn-primary" type="button">保存分工</button><span id="projectRolesStatus" role="status" class="t11-muted"></span></div>' +
      '<div style="margin-top:18px;border-top:1px solid #eef1f5;padding-top:14px"><h3 style="font-size:14px;margin:0 0 8px">按分工试派发</h3><textarea id="projectRolesTask" style="width:100%;min-height:70px;border:1px solid #dde3ec;border-radius:10px;padding:9px 11px;font:inherit" placeholder="输入一个任务，用所选角色的模型真实调用一次"></textarea><div style="display:flex;gap:10px;align-items:center;margin-top:8px"><select id="projectRolesDispatchRole" class="sm-input" style="max-width:140px"></select><button id="projectRolesDispatch" class="sm-btn btn btn-secondary" type="button">按分工派发</button><span id="projectRolesDispatchResult" class="t11-muted" role="status"></span></div></div>' +
      '</div>';
    document.body.appendChild(overlay);
    rolesOverlay = overlay;
    const close = () => { overlay.remove(); rolesOverlay = null; };
    overlay.querySelector('#projectRolesClose').onclick = close;
    overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });
    overlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') close(); });
    const rows = overlay.querySelector('#projectRolesRows');
    const roleSelect = overlay.querySelector('#projectRolesDispatchRole');
    const makeRow = (role) => {
      const savedRole = saved.find((item) => item.role === role);
      const row = el('div', 'sm-row');
      row.dataset.role = role;
      row.style.cssText = 'display:flex;align-items:center;gap:12px;padding:9px 0;border-bottom:1px solid #f2f4f8';
      const label = el('div', '', role);
      label.style.cssText = 'width:82px;font-weight:600;color:#1f2937';
      const select = el('select');
      select.className = 'sm-input';
      select.dataset.roleSelect = role;
      select.style.cssText = 'flex:1;min-width:0;border:1px solid #dde3ec;border-radius:9px;padding:7px 10px;background:#fff';
      const blank = el('option', '', '不分工（用当前模型）'); blank.value = ''; select.append(blank);
      for (const option of options) {
        const o = el('option', '', option.label + (option.disabled ? '（不可用）' : ''));
        o.value = option.value; o.disabled = option.disabled; select.append(o);
      }
      if (savedRole) select.value = savedRole.provider + '|' + savedRole.model_id;
      row.append(label, select);
      rows.append(row);
      const dispatchOption = el('option', '', role); dispatchOption.value = role; roleSelect.append(dispatchOption);
      return select;
    };
    roles.forEach(makeRow);
    overlay.querySelector('#projectRolesSave').onclick = async () => {
      const status = overlay.querySelector('#projectRolesStatus');
      status.textContent = '正在保存…';
      try {
        for (const select of rows.querySelectorAll('[data-role-select]')) {
          const role = select.dataset.roleSelect;
          const value = select.value;
          if (!value) { await invoke('project_role_delete', { projectId, role }); continue; }
          const [provider, modelId] = value.split('|');
          await invoke('project_role_set', { projectId, role, provider, modelId, expertId: null });
        }
        saved = await invoke('project_role_list', { projectId });
        status.dataset.saved = '1';
        status.textContent = '已保存（' + saved.length + ' 个角色），重启后保持';
      } catch (error) { status.textContent = '保存失败：' + String(error); }
    };
    overlay.querySelector('#projectRolesDispatch').onclick = async () => {
      const resultNode = overlay.querySelector('#projectRolesDispatchResult');
      const task = overlay.querySelector('#projectRolesTask').value.trim();
      if (!task) { resultNode.textContent = '请先输入任务'; return; }
      resultNode.textContent = '正在按分工调用模型…';
      try {
        const result = await invoke('project_role_dispatch', { projectId, role: roleSelect.value, task });
        resultNode.dataset.provider = result.provider;
        resultNode.dataset.model = result.model;
        resultNode.textContent = '已由 ' + result.provider + ' / ' + result.model + ' 返回：' + String(result.result || '').slice(0, 120);
      } catch (error) { resultNode.textContent = '派发失败：' + String(error); }
    };
  };

  /* ---------- B12 定时任务设置与运行记录 ---------- */
  function schedulePage() {
    const page = el('section', 'preferences-page');
    page.id = 'preferences-schedule23';
    page.innerHTML = '<p class="preferences-description">定时任务到点会自动运行：结果写入工作文件夹，运行记录保存在本机；开启「定时任务完成通知」时会同步弹出提醒。</p>' +
      '<div class="sm-section"><h3>新建定时任务</h3>' +
      '<div class="sm-row"><div><div class="sm-label">名称</div></div><input id="t23ScheduleName" class="sm-input" placeholder="例如：每日资料摘要" aria-label="定时任务名称"></div>' +
      '<div class="sm-row"><div><div class="sm-label">任务内容</div></div><textarea id="t23SchedulePrompt" class="sm-input" style="min-height:76px;width:100%" placeholder="到点后真实发送给模型的任务" aria-label="定时任务内容"></textarea></div>' +
      '<div class="sm-row"><div><div class="sm-label">计划</div><div class="sm-desc">cron 5 段（分 时 日 月 周）；也可用间隔或单次</div></div><select id="t23ScheduleKind" class="sm-input"><option value="cron">cron</option><option value="interval">间隔</option><option value="once">单次</option></select></div>' +
      '<div class="sm-row"><div><div class="sm-label">cron</div><div class="sm-desc">默认 30 8 * * *（每天 08:30）</div></div><input id="t23ScheduleCron" class="sm-input" value="30 8 * * *" aria-label="cron 表达式"></div>' +
      '<div class="sm-row"><div><div class="sm-label">间隔（分钟）</div></div><input id="t23ScheduleInterval" class="sm-input" type="number" min="1" value="30" aria-label="间隔分钟"></div>' +
      '<div class="sm-row"><div><div class="sm-label">单次时间</div></div><input id="t23ScheduleOnce" class="sm-input" type="datetime-local" aria-label="单次运行时间"></div>' +
      '<div class="sm-row"><div><div class="sm-label">时区</div><div class="sm-desc">能解析按此时区计算，不能解析回退系统本地并标注</div></div><input id="t23ScheduleTimezone" class="sm-input" aria-label="时区"></div>' +
      '<div style="display:flex;gap:10px;align-items:center;margin-top:12px"><button id="t23ScheduleCreate" class="asst-btn-primary btn btn-primary">创建定时任务</button><span id="t23ScheduleStatus" class="t11-muted" role="status"></span></div></div>' +
      '<div class="sm-section"><h3>任务与下次运行</h3><div id="t23ScheduleList"></div></div>' +
      '<div class="sm-section"><h3>运行记录（schedule_runs）</h3><div id="t23ScheduleRuns" class="t11-muted">选择任务的「运行记录」查看。</div></div>';
    return page;
  }
  function ensureScheduleNav() {
    const nav = document.getElementById('settingsNav');
    if (!nav || document.getElementById('settings-nav-schedule23')) return;
    const button = el('button', 'sm-item', '定时任务');
    button.id = 'settings-nav-schedule23';
    button.dataset.id = 'schedule23';
    button.dataset.label = '定时任务';
    button.innerHTML = '<span class="sm-group-icon" aria-hidden="true">◷</span><span>定时任务</span>';
    button.onclick = () => showSchedulePage();
    nav.append(button);
  }
  async function showSchedulePage() {
    const nav = document.getElementById('settingsNav');
    nav.querySelectorAll('.sm-item').forEach((item) => {
      item.classList.toggle('active', item.id === 'settings-nav-schedule23');
    });
    const main = document.getElementById('settingsMain');
    main.replaceChildren(schedulePage());
    const titleEl=document.getElementById('settings-title'); if(titleEl)titleEl.textContent='定时任务';
    const tz = document.getElementById('t23ScheduleTimezone');
    tz.value = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
    const kind = document.getElementById('t23ScheduleKind');
    const syncFields = () => {
      document.getElementById('t23ScheduleCron').closest('.sm-row').style.display = kind.value === 'cron' ? '' : 'none';
      document.getElementById('t23ScheduleInterval').closest('.sm-row').style.display = kind.value === 'interval' ? '' : 'none';
      document.getElementById('t23ScheduleOnce').closest('.sm-row').style.display = kind.value === 'once' ? '' : 'none';
    };
    kind.onchange = syncFields; syncFields();
    document.getElementById('t23ScheduleCreate').onclick = async () => {
      const status = document.getElementById('t23ScheduleStatus');
      const prompt = document.getElementById('t23SchedulePrompt').value.trim();
      if (!prompt) { status.textContent = '请填写任务内容'; return; }
      const args = {
        name: document.getElementById('t23ScheduleName').value.trim() || prompt.slice(0, 30),
        prompt,
        timezone: tz.value.trim() || 'Asia/Shanghai',
        cron: kind.value === 'cron' ? document.getElementById('t23ScheduleCron').value.trim() : '',
        intervalMs: kind.value === 'interval' ? Math.max(1, Number(document.getElementById('t23ScheduleInterval').value || 30)) * 60000 : null,
        runAtMs: kind.value === 'once' ? new Date(document.getElementById('t23ScheduleOnce').value).getTime() : null,
        modelRef: '',
      };
      if (kind.value === 'once' && (!Number.isFinite(args.runAtMs) || args.runAtMs <= Date.now())) { status.textContent = '请选择未来的单次时间'; return; }
      status.textContent = '正在保存…';
      try {
        const job = await invoke('schedule_create_v2', args);
        status.dataset.created = job.schedule_id;
        status.textContent = '已创建 ' + job.name + ' · 下次运行 ' + fmtTime(job.next_run_ms) + (job.tz_fallback_note ? ' · ' + job.tz_fallback_note : '');
        await loadScheduleList();
      } catch (error) { status.textContent = '创建失败：' + String(error); }
    };
    await loadScheduleList();
  }
  async function loadScheduleList() {
    const root = document.getElementById('t23ScheduleList');
    if (!root) return;
    root.replaceChildren();
    try {
      const jobs = await invoke('list_scheduled_tasks');
      if (!jobs.length) { root.append(el('p', 't11-muted', '还没有定时任务')); return; }
      for (const job of jobs) {
        const row = el('div');
        row.className = 'record-row';
        row.id = 't23-schedule-' + job.schedule_id;
        row.style.cssText = 'padding:10px 0;border-bottom:1px solid #f2f4f8';
        const main = el('div');
        const title = el('strong', '', job.name || job.prompt.slice(0, 40));
        const meta = el('small');
        meta.textContent = '计划：' + (job.cron ? 'cron ' + job.cron : job.interval_ms ? '每 ' + Math.round(job.interval_ms / 60000) + ' 分钟' : '单次') + ' · 时区 ' + job.timezone + ' · 下次 ' + fmtTime(job.next_run_ms) + (job.last_status ? ' · 上次 ' + job.last_status : '') + (job.tz_fallback_note ? ' · ' + job.tz_fallback_note : '');
        meta.style.cssText = 'display:block;color:#667085;margin-top:3px';
        main.append(title, meta);
        const actions = el('div');
        actions.style.cssText = 'display:flex;gap:8px;flex-wrap:wrap;margin-top:7px';
        const records = el('button', 'sm-btn btn btn-secondary', '运行记录'); records.type = 'button';
        records.id = 't23-runs-' + job.schedule_id;
        records.onclick = () => showScheduleRuns(job.schedule_id);
        const toggle = el('button', 'sm-btn btn btn-secondary', job.enabled ? '暂停' : '启用'); toggle.type = 'button';
        toggle.onclick = async () => { try { await invoke('set_scheduled_task_enabled', { scheduleId: job.schedule_id, enabled: !job.enabled }); await loadScheduleList(); } catch (error) { window.toast && window.toast(String(error)); } };
        const remove = el('button', 'sm-btn danger btn btn-danger', '删除'); remove.type = 'button';
        remove.onclick = async () => { try { await invoke('delete_scheduled_task', { scheduleId: job.schedule_id }); await loadScheduleList(); } catch (error) { window.toast && window.toast(String(error)); } };
        actions.append(records, toggle, remove);
        row.append(main, actions);
        root.append(row);
      }
    } catch (error) { root.append(el('p', 't11-muted', '读取定时任务失败：' + String(error))); }
  }
  async function showScheduleRuns(scheduleId) {
    const root = document.getElementById('t23ScheduleRuns');
    if (!root) return;
    root.replaceChildren(el('p', 't11-muted', '读取中…'));
    try {
      const rows = await invoke('schedule_runs_list', { scheduleId });
      root.replaceChildren();
      if (!rows.length) { root.append(el('p', 't11-muted', '还没有运行记录')); return; }
      for (const row of rows) {
        const line = el('div', '', '开始 ' + fmtTime(row.started_at_ms) + ' · 结束 ' + fmtTime(row.finished_at_ms) + ' · ' + row.status + (row.note ? ' · ' + row.note : ''));
        line.dataset.status = row.status;
        line.style.cssText = 'padding:6px 0;border-bottom:1px dashed #eef1f5';
        root.append(line);
      }
    } catch (error) { root.replaceChildren(el('p', 't11-muted', '读取运行记录失败：' + String(error))); }
  }

  /* 定时任务完成：notify=true 时才弹应用内 Toast；关闭时不弹。 */
  if (tauri && tauri.event && tauri.event.listen) {
    tauri.event.listen('yanban://schedule/run-finished', (event) => {
      const payload = event.payload || {};
      if (!payload.notify) return;
      const text = '定时任务「' + (payload.title || payload.schedule_id || '') + '」' + (payload.status === 'success' ? '已完成' : '执行失败') + (payload.artifact_path ? '，结果已落盘' : '');
      const toast = document.getElementById('toast');
      if (toast) { toast.dataset.scheduleId = payload.schedule_id || ''; toast.dataset.scheduleStatus = payload.status || ''; }
      window.__t23LastScheduleToast = { schedule_id: payload.schedule_id || '', status: payload.status || '', text, at: Date.now() };
      if (typeof window.toast === 'function') window.toast(text);
    }).catch(() => {});
    tauri.event.listen('yanban://memory/maintenance', (event) => {
      const payload = event.payload || {};
      window.__t23Maintenance = payload;
      const status = document.getElementById('t23MemoryMaintenanceStatus');
      if (status) status.textContent = '上次维护 ' + fmtTime(payload.last_run_ms) + ' · 去重 ' + (payload.removed || 0) + ' · 过期清理 ' + (payload.expired_purged || 0);
    }).catch(() => {});
    tauri.event.listen('yanban://memory/ecc-extracted', (event) => {
      const payload = event.payload || {};
      const toast = document.getElementById('toast');
      if (toast) { toast.dataset.eccAdded = String(payload.added || 0); }
      if (typeof window.toast === 'function') window.toast('ECC 持续学习：已抽取 ' + (payload.added || 0) + ' 条经验记忆（来源已标注）');
    }).catch(() => {});
    tauri.event.listen('yanban://memory/recalled', (event) => {
      const payload = event.payload || {};
      const hits = payload.hits || [];
      let panel = document.getElementById('t23RecallPanel');
      if (!panel) {
        panel = el('div');
        panel.id = 't23RecallPanel';
        panel.style.cssText = 'position:fixed;right:16px;top:72px;z-index:92;width:360px;max-height:50vh;overflow:auto;background:#fff;border:1px solid #e5e7eb;border-radius:14px;box-shadow:0 16px 44px rgba(15,35,70,.16);padding:13px;font-size:13px;color:#111';
        document.body.appendChild(panel);
      }
      panel.dataset.taskId = String(payload.task_id || '');
      panel.dataset.hits = String(hits.length);
      panel.innerHTML = '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px"><strong>本次召回 ' + hits.length + ' 条记忆</strong><button id="t23RecallClose" class="sm-btn btn btn-secondary" type="button">关闭</button></div>' +
        hits.map((hit) => '<div style="padding:7px 0;border-top:1px solid #eef1f5"><div>' + esc(hit.content) + '</div><small style="color:#667085">' + esc(hit.layer) + ' · 来源 ' + esc(hit.source) + ' · ' + esc(hit.reason || '') + '</small></div>').join('');
      panel.querySelector('#t23RecallClose').onclick = () => panel.remove();
      setTimeout(() => { if (panel) panel.dataset.visibleMs = String(Date.now()); }, 50);
    }).catch(() => {});
  }

  // 在记忆设置页追加每日维护状态（只读真实 IPC）。
  async function decorateMemoryPage() {
    const main = document.getElementById('settingsMain');
    if (!main || !main.querySelector('#preferences-memory') && !main.querySelector('[aria-label="记忆与进化"]')) return;
    if (document.getElementById('t23MemoryMaintenanceStatus')) return;
    const card = el('div', 'sm-section');
    card.innerHTML = '<h3>每日记忆维护</h3><p class="preferences-description">去重与临时层过期清理每天自动运行；启动时若逾期补跑，last-run 落盘可查。</p><p id="t23MemoryMaintenanceStatus" class="t11-muted">读取中…</p><button id="t23MemoryRunNow" class="sm-btn btn btn-secondary" type="button">立即运行一次</button>';
    main.append(card);
    try {
      const status = await invoke('memory_maintenance_status');
      const node = document.getElementById('t23MemoryMaintenanceStatus');
      if (node) node.textContent = status.last_run_ms ? ('上次维护 ' + fmtTime(status.last_run_ms) + ' · ' + JSON.stringify(status.last_result || {})) : '尚未运行';
    } catch (_) {}
    const run = document.getElementById('t23MemoryRunNow');
    if (run) run.onclick = async () => { try { const report = await invoke('memory_maintenance_run'); const node = document.getElementById('t23MemoryMaintenanceStatus'); if (node) node.textContent = '已运行 ' + fmtTime(report.last_run_ms) + ' · 去重 ' + report.removed + ' · 过期清理 ' + report.expired_purged; } catch (error) { window.toast && window.toast(String(error)); } };
  }
  const observer = new MutationObserver(() => { ensureScheduleNav(); decorateMemoryPage(); });
  observer.observe(document.body, { childList: true, subtree: true });
  window.addEventListener('DOMContentLoaded', () => { ensureScheduleNav(); });
  window.__t23 = { showSchedulePage, loadScheduleList, showScheduleRuns };
})();
