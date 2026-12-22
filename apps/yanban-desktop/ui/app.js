// 桌面界面保留轻量渲染层；任务调度、持久化、请求与安全校验全部在 Rust。
const invoke = window.__TAURI__?.core.invoke;
const perfStart = performance.now();
function perfMeasure(name, start) {
  try { performance.measure(name, { start, end: performance.now() }); } catch (_) { /* older WebView2 */ }
}
const $ = id => document.getElementById(id);
let app = null;
let current = null;
let sending = false;
let pendingFiles = [];
window.__yanbanAddAttachment = function (item) {
  if (!item) return;
  pendingFiles.push({ name: String(item.name || '页面引用'), text: String(item.text || '') });
  renderAttachments();
  notice('已添加到对话附件，发送后模型可引用页面内容');
};
let selectedLibraryIds = new Set();
let modelChoice = null;
let switchChoice = null;
let modalResolve = null;
let refreshTimer = null;
// 增量渲染缓存：按 message.index 复用 DOM 节点，避免每次整表重建（长对话时整表重建会重复解析 RichText）。
let streamCache = new Map();   // index -> {el, sig}
let pendingEl = null;          // 当前“生成中”占位节点
let pendingSig = '';           // 占位节点指纹
let streamTaskId = null;       // 缓存归属的任务，切换任务时清空

const STATE_LABEL = {
  idle: '尚未开始', queued: '排队中', running: '运行中', paused: '已暂停',
  done: '已完成', failed: '失败', interrupted: '已中断',
};
const stateLabel = state => STATE_LABEL[state] || state || '尚未开始';
const isActive = state => state === 'queued' || state === 'running' || state === 'paused';
const activeTask = () => Boolean(current?.current_task_id) && isActive(current.state);

function notice(text = '') { $('composer-notice').textContent = text; }
function syncComposerSend(){ $('send').classList.toggle('hidden',!$('input').value.trim()); }
$('input').addEventListener('input',syncComposerSend);
syncComposerSend();

function countsText(counts) {
  if (!counts) return '';
  const parts = [`运行 ${counts.running}`];
  if (counts.paused) parts.push(`暂停 ${counts.paused}`);
  return parts.join(' · ');
}

function badge(state, label) {
  const span = document.createElement('span');
  span.className = 'state-badge';
  span.dataset.state = state || 'idle';
  span.textContent = label || stateLabel(state);
  return span;
}

function renderStatus() {
  const counts = current?.counts || { running: 0, queued: 0, paused: 0 };
  $('status-counts').replaceChildren();
  const add = (label, value) => {
    const span = document.createElement('span');
    const strong = document.createElement('strong');
    strong.textContent = String(value);
    span.append(`${label} `, strong);
    $('status-counts').append(span);
  };
  add('运行', counts.running);
  if (counts.paused) add('暂停', counts.paused);
  $('recent-counts').textContent = countsText(counts);
  const state = current?.state || 'idle';
  $('current-state').dataset.state = current?.team_run?.phase === 'members' ? 'queued' : state;
  $('current-state').textContent = current?.team_run?.phase === 'members' ? '等待成员完成' : stateLabel(state);
  $('statusbar').classList.toggle('hidden', !(current?.tasks?.length));
}

function renderTasks() { window.RecentUI?.render(current); }

async function copyText(text) {
  try { await navigator.clipboard.writeText(text); }
  catch (_) {
    const area = document.createElement('textarea');
    area.value = text; area.style.position = 'fixed'; area.style.opacity = '0';
    document.body.appendChild(area); area.select();
    try { document.execCommand('copy'); } catch (_) { notice('复制失败'); area.remove(); return; }
    area.remove();
  }
  notice('已复制');
}

function buildMessage(message, taskId) {
  const row = document.createElement('article');
  row.className = 'message ' + message.role;
  row.dataset.index = message.index;
  if (message.role === 'assistant') {
    const label = document.createElement('div');
    label.className = 'assistant-label'; label.textContent = '研伴'; label.insertAdjacentHTML('afterbegin','<svg class="leaf" viewBox="0 0 52 52" aria-hidden="true"><use href="#yanban-leaf"></use></svg>'); row.appendChild(label);
  }
  if (message.role === 'system') {
    const label = document.createElement('div');
    label.className = 'assistant-label'; label.textContent = '任务系统消息'; row.appendChild(label);
  }
  const body = document.createElement('div');
  body.className = 'message-body'; if(message.role==='assistant'&&window.RichText)window.RichText.render(body,message.text);else body.textContent = message.text; row.appendChild(body);
  const generation=current?.generation;
  const reasoning=message.reasoning||(generation?.message_index===message.index?generation.reasoning:'');
  if(reasoning)row.insertBefore(reasoningDetails(reasoning),body);
  if(generation?.message_index===message.index&&['stopped','failed'].includes(generation.status)){
    const part=document.createElement('p');part.className='generation-note';part.textContent='部分回复已保留';row.append(part);
  }
  if (message.attachments?.length) {
    const files = document.createElement('div');
    files.className = 'message-attachments'; files.textContent = '附件：' + message.attachments.join('、');
    row.appendChild(files);
  }
  const actions = document.createElement('div');
  actions.className = 'message-actions';
  const copy = document.createElement('button');
  copy.type = 'button'; copy.textContent = '复制';
  copy.onclick = () => copyText(message.text);
  actions.appendChild(copy);
  const rollback = document.createElement('button');
  rollback.type = 'button'; rollback.textContent = message.role === 'user' ? '编辑' : '回退';
  rollback.onclick = () => rollbackMessage(message, taskId);
  actions.appendChild(rollback);
  const back = document.createElement('button');
  back.type = 'button'; back.textContent = '回退';
  back.onclick = () => rollbackMessage(message, taskId);
  if (message.role === 'user') actions.appendChild(back);
  row.appendChild(actions);
  return row;
}

function messageSig(m) { return m.role + '\u0001' + m.text.length + '\u0001' + (m.reasoning ? m.reasoning.length : 0) + '\u0001' + ((m.attachments || []).join(',')) + (current?.generation?.message_index === m.index ? ('\u0001g:' + (current.generation.status || '')) : ''); }

function buildPendingNode() {
  const pending = document.createElement('article');
  pending.className = 'message pending';
  const generation = current.generation;
  if (generation?.status === 'streaming') {
    pending.id = 'live-generation';
    const label = document.createElement('div'); label.className = 'assistant-label'; label.textContent = '研伴 · 生成中'; pending.append(label);
    if (generation.reasoning) pending.append(reasoningDetails(generation.reasoning));
  }
  const body = document.createElement('div');
  body.className = 'message-body';
  body.textContent = current.state === 'running' ? generation?.text || '研伴正在思考…' : current.state === 'queued' ? '排队中，等待运行名额…' : '已停止，部分回复已保存，可继续生成';
  pending.appendChild(body);
  return pending;
}

function renderStream() {
  const stream = $('stream');
  const taskId = current?.current_task_id;
  // 切换任务：清空复用缓存，避免把上个任务的节点错挪过来。
  if (taskId !== streamTaskId) { streamCache = new Map(); pendingEl = null; pendingSig = ''; streamTaskId = taskId; }
  const msgs = current?.messages || [];
  const desired = new Array(msgs.length);
  const nextCache = new Map();
  for (let i = 0; i < msgs.length; i++) {
    const message = msgs[i];
    const sig = messageSig(message);
    const cached = streamCache.get(message.index);
    let el = cached && cached.sig === sig ? cached.el : null;
    if (!el) el = buildMessage(message, taskId); // 仅新建/变化的节点才重建（避免整表重建）
    desired[i] = el;
    nextCache.set(message.index, { el, sig });
  }
  streamCache = nextCache;
  // 生成中占位节点（状态/结构不变则复用，文本增量由 task-stream 事件就地更新）
  let pending = null;
  if (current?.current_task_id && isActive(current.state)) {
    const generation = current.generation;
    const psig = 'p|' + current.state + '|' + (generation?.status || '') + '|' + (generation?.text?.length || 0) + '|' + (generation?.reasoning?.length || 0);
    if (pendingEl && pendingSig === psig) pending = pendingEl;
    else { pending = buildPendingNode(); pendingEl = pending; pendingSig = psig; }
  } else { pendingEl = null; pendingSig = ''; }
  const target = pending ? desired.concat([pending]) : desired;
  // 快速路径：所需节点序列与现有子节点完全一致则不触碰 DOM。
  let same = stream.childNodes.length === target.length;
  if (same) { for (let i = 0; i < target.length; i++) { if (stream.childNodes[i] !== target[i]) { same = false; break; } } }
  if (!same) stream.replaceChildren(...target); // 复用节点时仅重新挂载，不重新构建子树
  renderGenerationControls();
}

function reasoningDetails(text){
  const details=document.createElement('details');details.className='reasoning';const summary=document.createElement('summary');summary.textContent='思考内容（来源提供）';
  const body=document.createElement('div');body.className='reasoning-body';body.textContent=text;details.append(summary,body);return details;
}
function renderGenerationControls(){
  syncComposerSend();
  const state=current?.state,hasTask=Boolean(current?.current_task_id);
  $('stop-generation').classList.toggle('hidden',!['running','queued'].includes(state));
  $('continue-generation').classList.toggle('hidden',!hasTask||!['paused','interrupted'].includes(state));
  $('compress-context').disabled=!hasTask||['running','queued'].includes(state);
  const error=$('generation-error');error.replaceChildren();error.classList.toggle('hidden',!current?.failure);
  if(current?.failure){const f=current.failure;error.dataset.category=f.category;
    const title=document.createElement('strong');title.textContent=f.title;
    const text=document.createElement('p');text.textContent=f.message+' '+f.suggestion+(f.retry_after_seconds?' 建议等待 '+f.retry_after_seconds+' 秒。':'');
    const retry=document.createElement('button');retry.type='button';retry.id='retry-generation';retry.className='text-button';retry.textContent='一键重试';retry.onclick=()=>retryGeneration(false);
    const choose=document.createElement('button');choose.type='button';choose.id='retry-other-channel';choose.className='text-button';choose.textContent='切换通道';choose.onclick=()=>{setView(null);$('picker-trigger')?.click();notice('选择可用通道后，点击“使用所选通道重试”。');};
    const other=document.createElement('button');other.type='button';other.id='retry-selected-channel';other.className='text-button';other.textContent='使用所选通道重试';other.onclick=()=>retryGeneration(true);
    const settings=document.createElement('button');settings.type='button';settings.id='generation-settings';settings.className='text-button';settings.textContent='检查配置';settings.onclick=()=>window.ModelUI?.openSettings('channels');
    error.append(title,text,retry,choose,other,settings);
  }
}
async function retryGeneration(useSelection){
  if(!current?.current_task_id)return;
  const choice=useSelection?window.ModelUI?.selected():null;
  try{const s=await invoke('retry_generation',{taskId:current.current_task_id,channelId:choice?.channel||null,model:choice?.model||null,reasoningEffort:choice?.effort||null});renderSession(s,true);notice('已进入队列；部分回复保留，继续完成本轮。');}catch(error){notice(String(error));}
}
async function compressGenerationContext(){
  if(!current?.current_task_id)return;
  const accepted=await showModal({title:'压缩上下文',text:'将较早消息转为本地有损摘录，只影响后续模型输入。完整记录保留，最近4条、最新问题、专家与技能规则继续发送；细节可能省略。',okText:'压缩较早消息'});
  if(!accepted)return;
  try{renderSession(await invoke('compress_context',{taskId:current.current_task_id}),true);notice('已压缩后续输入；完整对话保留。');}catch(error){notice(String(error));}
}

function renderContext() {
  const state = current?.state || 'idle';
  $('context-state').dataset.state = current?.team_run?.phase === 'members' ? 'queued' : state;
  $('context-state').textContent = current?.team_run?.phase === 'members' ? '等待成员完成' : stateLabel(state);
  $('progress-state').textContent = current?.status || '尚未开始';
  $('context-counts').textContent = countsText(current?.counts || {});
  $('pause-task').disabled = !(state === 'running' || state === 'queued');
  $('resume-task').disabled = state !== 'paused';
  $('cancel-task').disabled = !isActive(state);
  $('action-note').textContent = state === 'running'
    ? '停止会中止本轮请求并保存已收到的部分回复；可继续生成。'
    : state === 'paused' ? '部分回复已保留；继续生成后重新进入队列。' : '';
  renderSwitchSelect();
  renderDispatchForm();
  const verdict = current?.verdict;
  $('verdict-card').classList.toggle('hidden', !verdict);
  if (verdict) {
    $('verdict-card').dataset.passed = String(verdict.passed);
    $('verdict-result').textContent = verdict.passed ? '通过' : '不通过';
    $('verdict-reason').textContent = verdict.reason || '';
    $('verdict-meta').textContent = `验收方式：${verdict.by} · ${new Date(verdict.at_ms).toLocaleString()}`;
  }
  const channel = current?.channel_id || 'xingchi';
  const model = current?.model || app?.default_xingchi_model || 'gpt-6.3-astra';
  $('context-channel').textContent = `通道：${window.ModelUI?.registry().channels.find(c=>c.id===channel)?.name||channel} · ${model}`;
  const activeSelection=current?.current_task_id?current:app?.ecosystem?.selection;
  const expertId=activeSelection?.expert_id||'general';
  const expert = app?.experts?.find(item => item.id === expertId);
  const skillNames = (activeSelection?.skill_ids || []).map(id => app?.skills?.find(item => item.id === id)?.name || id);
  const connectorNames = (activeSelection?.connector_ids || []).map(id => app?.connectors?.find(item => item.id === id)?.name || id);
  $('context-expert').textContent = '专家：' + (expert?.name || (expertId !== 'general' ? `${expertId}（已删除，使用任务提示快照）` : '通用助理'));
  $('context-skills').textContent = '技能：' + (skillNames.length ? skillNames.join('、') : '未选择');
  $('context-connectors').textContent = '连接器：' + (connectorNames.length ? connectorNames.join('、') : '未选择');
  $('context-count').textContent = current?.messages?.length ? `本任务共 ${current.messages.length} 条消息` : '尚无对话';
}

function modelOptions() { return window.ModelUI?.options() || []; }
function fillModelSelect(select, preferred) {
  if (!select) return;
  const options=modelOptions();select.replaceChildren();const groups=new Map();
  for(const x of options){if(!groups.has(x.channel)){const group=document.createElement('optgroup');group.label=window.ModelUI?.registry().channels.find(c=>c.id===x.channel)?.name||x.channel;groups.set(x.channel,group);select.append(group);}
    const o=document.createElement('option');o.value=x.model?window.ModelUI.value(x):'';o.textContent=x.label;o.disabled=Boolean(x.disabled);groups.get(x.channel).append(o);}
  const wanted=preferred||modelChoice;select.value=[...select.options].some(o=>o.value===wanted)?wanted:options.find(x=>!x.disabled)?window.ModelUI.value(options.find(x=>!x.disabled)):'';
}

function renderSwitchSelect() {
  const select = $('switch-model');
  const preferred = current?.pending_model
    ? `${current.pending_channel_id}|${current.pending_model}|${current.pending_effort||''}`
    : current?.current_task_id ? `${current.channel_id}|${current.model}|${current.reasoning_effort||''}` : null;
  fillModelSelect(select, preferred);
  select.disabled = !isActive(current?.state);
  $('switch-note').textContent = current?.pending_model
    ? `已排队切换为 ${current.pending_model}，下一轮生效。`
    : '切换对下一轮生效，当前已发出的请求不会被替换。';
}

function renderDispatchForm() {
  const expertSelect = $('dispatch-expert');
  const previous = expertSelect.value;
  // The expert array changes on catalogue refresh, not on every task event.
  const experts = app?.experts || [];
  if (expertSelect.catalogue !== experts) {
    const items = document.createDocumentFragment();
    experts.forEach(expert => {
    const option = document.createElement('option');
    option.value = expert.id; option.textContent = expert.name;
      items.appendChild(option);
    });
    expertSelect.replaceChildren(items);
    expertSelect.catalogue = experts;
    if (previous) expertSelect.value = previous;
  }
  fillModelSelect($('dispatch-model'), $('dispatch-model').value || null);
  const blocked = !current?.current_task_id || Boolean(current?.team_run) || isActive(current.state) || (current?.depth || 0) >= (current?.max_depth || 2);
  $('dispatch-prompt').disabled = blocked;
  $('dispatch-button').disabled = blocked;
  $('dispatch-note').textContent = !current?.current_task_id ? '先选择一个已完成的主任务，再派发子任务。'
    : current?.team_run ? '专家团成员已固定；请新建普通任务派发手动子任务。'
    : isActive(current.state) ? '主任务本轮完成后才能派发子任务。'
    : (current?.depth || 0) >= (current?.max_depth || 2) ? `已达到最大派发深度 ${current.max_depth} 层，不能继续派发。`
    : '子任务在列表中可见；完成后主任务会自动做验收并记录通过/不通过与理由。';
}

function setView(panel = null) {
  if(panel !== "usage") window.UsagePage?.leave();
  const hasChat = Boolean(current?.current_task_id);
  $('workspace').className = panel ? 'is-panel' : hasChat ? 'is-chat' : 'is-home';
  $('page-panel').classList.toggle('hidden', !panel);
  document.querySelectorAll('.panel-content').forEach(item => item.classList.toggle('hidden', item.id !== 'panel-' + panel));
  document.querySelectorAll('nav .nav-item').forEach(item => {
    const active = panel ? item.dataset.panel === panel : item.id === 'nav-tasks';
    item.classList.toggle('active', active);
    if (active) item.setAttribute('aria-current', 'page'); else item.removeAttribute('aria-current');
  });
  if (panel) setContext(false);
  window.CompactUI?.syncView();
}

function activePanel() {
  const open = document.querySelector('.panel-content:not(.hidden)');
  return open ? open.id.replace('panel-', '') : null;
}

function renderSession(snapshot, preserveView = false) {
  const renderStart = performance.now();
  // 渲染前记录是否贴近底部与当前任务，用于“近底部才跟随滚动”。
  const wasNearBottom = (() => { const s = $('stream'); return (s.scrollHeight - s.scrollTop - s.clientHeight) < 200; })();
  const prevTask = current?.current_task_id;
  current = snapshot;
  window.UsagePage?.task(snapshot.current_task_id);
  window.ExpertHub?.session(snapshot);
  sending = activeTask();
  selectedLibraryIds = new Set(snapshot.library_item_ids || []);
  $('task-title').textContent = snapshot.title || '新任务';
  if (!activePanel()) $('phone-title').textContent = snapshot.title || '研伴';
  const channel = window.ModelUI?.registry().channels.find(c=>c.id===snapshot.channel_id)?.name || snapshot.channel_id;
  const model = snapshot.model || app?.default_xingchi_model || 'gpt-6.3-astra';
  const hm = $('header-model'); hm.replaceChildren();
  const hmMark = window.ModelUI?.mark?.(snapshot.channel_id); if (hmMark) hm.append(hmMark);
  hm.append(document.createTextNode(`${channel} · ${model}${snapshot.reasoning_effort ? ' · '+snapshot.reasoning_effort : ''}${snapshot.pending_model ? ` → ${snapshot.pending_model}（下一轮）` : ''}`));
  renderStatus();
  renderTasks();
  renderStream();
  renderContext();
  if(!snapshot.current_task_id)updateContext();
  window.ModelUI?.session(snapshot);
  $('send').disabled = false;
  $('new-task').disabled = false;
  $('settings-model').textContent = `${model}${snapshot.reasoning_effort ? ' · '+snapshot.reasoning_effort : ''}（${channel}）`;
  if (!preserveView) setView(activePanel());
  // 仅当切换了任务或原本已贴近底部时才跟随到底；用户上翻阅读时保持阅读位置。
  const taskChanged = prevTask !== snapshot.current_task_id;
  if (taskChanged || wasNearBottom) $('stream').scrollTop = $('stream').scrollHeight;
  perfMeasure('render-session', renderStart);
}

function selectedExpertId() { return app?.ecosystem?.selection?.expert_id || 'general'; }
function selectedSkillIds() { return app?.ecosystem?.selection?.skill_ids || []; }
function selectedConnectorIds() { return app?.ecosystem?.selection?.connector_ids || []; }

function renderEco() {
  if (!app) return;
  window.ExpertHub?.data(app);
  const expertId = selectedExpertId();
  const skills = new Set(selectedSkillIds());
  const connectors = new Set(selectedConnectorIds());
  const renderChips = (rootId, items, kind) => {
    const root = $(rootId);
    if (!root) return;
    root.replaceChildren();
    items.forEach(item => {
      const chip = document.createElement('button');
      chip.type = 'button'; chip.dataset.id = item.id;
      const selected = kind === 'expert' ? item.id === expertId : kind === 'skill' ? skills.has(item.id) : connectors.has(item.id);
      chip.className = 'chip' + (selected ? ' on' : '');
      chip.textContent = item.name;
      chip.title = item.description || item.status || '';
      if (kind === 'connector') {
        const sub = document.createElement('span');
        sub.className = 'sub'; sub.textContent = item.status; chip.appendChild(sub);
        chip.setAttribute('aria-pressed', String(selected));
        chip.setAttribute('aria-label', `${item.name}：${item.status}${selected ? '，已选择' : ''}`);
        if (item.last_error) chip.title = `${item.status}：${item.last_error}`;
      } else {
        chip.setAttribute(kind === 'skill' ? 'aria-pressed' : 'aria-checked', String(selected));
        if (kind === 'expert') chip.setAttribute('role', 'radio');
      }
      if(kind==='skill' && app.ecosystem.skill_policy?.disabled_global.includes(item.id)){chip.title += ' · 全局已停用';chip.textContent += '（已停用）';}
      chip.onclick = () => toggleSelection(kind, item.id);
      root.appendChild(chip);
    });
  };
  const connectorsView = app.connectors || [];
  const recentExperts=[...(app.experts||[])].sort((a,b)=>(b.last_used_at_ms||0)-(a.last_used_at_ms||0));
  const quickExperts=[app.experts.find(e=>e.id===expertId),...recentExperts.filter(e=>e.id!==expertId)].filter(Boolean).slice(0,6);
  renderChips('experts', quickExperts, 'expert');
  renderChips('menu-experts', quickExperts, 'expert');
  for(const id of ['experts','menu-experts']){const b=document.createElement('button');b.type='button';b.className='chip';b.textContent='浏览全部专家';b.onclick=()=>{setView('ecosystem');$('composer-menu').classList.add('hidden');window.ExpertHub.show();};$(id).append(b);}
  renderChips('skills', app.skills || [], 'skill');
  renderChips('menu-skills', app.skills || [], 'skill');
  renderChips('connectors', connectorsView, 'connector');
  renderChips('menu-connectors', connectorsView, 'connector');
  updateContext();
}

function updateContext() {
  if (!app) return;
  const activeSelection=current?.current_task_id?current:app.ecosystem.selection;
  const expert = app.experts?.find(item => item.id === activeSelection.expert_id);
  $('context-expert').textContent = '专家：' + (expert?.name || (activeSelection.expert_id==='general'?'通用助理':`${activeSelection.expert_id}（已删除）`));
  const skillNames = activeSelection.skill_ids.map(id => app.skills?.find(item => item.id === id)?.name || id);
  $('context-skills').textContent = '技能：' + (skillNames.length ? skillNames.join('、') : '未选择');
  const connectorNames = activeSelection.connector_ids.map(id => app.connectors?.find(item => item.id === id)?.name || id);
  $('context-connectors').textContent = '连接器：' + (connectorNames.length ? connectorNames.join('、') : '未选择');
}

async function toggleSelection(kind, id) {
  const selection = app.ecosystem.selection;
  if (kind === 'expert') { try { app.ecosystem = await invoke('select_expert', {expertId:id}); renderEco(); } catch(error) { notice(String(error)); } return; }
  if (kind === 'skill') {
    const set = new Set(selection.skill_ids || []);
    set.has(id) ? set.delete(id) : set.add(id);
    selection.skill_ids = [...set];
  }
  if (kind === 'connector') {
    const set = new Set(selection.connector_ids || []);
    set.has(id) ? set.delete(id) : set.add(id);
    selection.connector_ids = [...set];
  }
  renderEco();
  await persistSelection();
}

async function persistSelection() {
  try {
    app.ecosystem = await invoke('set_ecosystem_selection', {
      expertId: selectedExpertId(), skillIds: selectedSkillIds(), connectorIds: selectedConnectorIds(),
    });
    renderEco();
  } catch (error) { notice(String(error)); }
}

function renderAttachments() {
  $('attachments').replaceChildren();
  pendingFiles.forEach((file, index) => {
    const item = document.createElement('div'); item.className = 'attachment';
    const name = document.createElement('span'); name.textContent = file.name;
    const remove = document.createElement('button'); remove.textContent = '×'; remove.setAttribute('aria-label', '移除附件 ' + file.name);
    remove.onclick = () => { pendingFiles.splice(index, 1); renderAttachments(); };
    item.append(name, remove); $('attachments').appendChild(item);
  });
}

let modalPreviousFocus = null;
function showModal({ title, text = '', input = false, value = '', okText = '确定', danger = false }) {
  return new Promise(resolve => {
    modalResolve = resolve;
    modalPreviousFocus = document.activeElement;
    $('modal-ok').classList.toggle('danger', danger);
    $('app').inert = true;
    $('modal-title').textContent = title;
    $('modal-text').textContent = text;
    $('modal-input').classList.toggle('hidden', !input);
    $('modal-input').value = value;
    $('modal-ok').textContent = okText;
    $('modal').classList.remove('hidden');
    (input ? $('modal-input') : $('modal-cancel')).focus();
  });
}

function closeModal(result) {
  const resolve = modalResolve;
  modalResolve = null;
  $('modal').classList.add('hidden');
  $('app').inert = false;
  if (modalPreviousFocus?.isConnected) modalPreviousFocus.focus();
  if (resolve) resolve(result);
}

async function rollbackMessage(message, taskId) {
  if (!taskId) return;
  if (isActive(current.state)) { notice('任务运行、排队或暂停时不能回退，请先取消或等待完成'); return; }
  const remaining = (current.messages?.length || 0) - message.index;
  const ok = await showModal({
    title: message.role === 'user' ? '编辑这条消息' : '回退对话',
    text: `将删除第 ${message.index + 1} 条及其后的 ${remaining} 条消息，此操作会立即保存。`,
    okText: message.role === 'user' ? '回退并编辑' : '回退',
  });
  if (!ok) return;
  try {
    const result = await invoke('rollback_task', { taskId, messageIndex: message.index });
    renderSession(result.snapshot, true);
    if (message.role === 'user') {
      $('input').value = result.removed_text; syncComposerSend();
      $('input').focus();
      notice('已回退到该消息之前，原文已放入输入框');
    } else {
      notice('已回退到该消息之前');
    }
  } catch (error) { notice(String(error)); }
}

function openTaskMenu(event, task) { window.RecentUI?.openTaskMenu(event, task); }

async function send() {
  const text = $('input').value.trim();
  if (!text || !invoke) return;

  const value = $('model').value;
  if (!value) { notice('请先在设置中导入 Magpie，或选择星驰直连'); return; }
  const {channel,model,effort}=window.ModelUI.parse(value);
  // Sending while the current task is active starts a parallel task; the
  // scheduler enforces the 3-running limit and queues the rest.
  const startNew = !current?.current_task_id || isActive(current.state);
  notice();
  try {
    const snapshot = await invoke('submit_task', {
      message: text,
      channelId: channel,
      model,
      reasoningEffort: effort,
      attachments: pendingFiles,
      expertId: selectedExpertId(),
      skillIds: selectedSkillIds(),
      connectorIds: selectedConnectorIds(),
      libraryItemIds: [...selectedLibraryIds],
      startNew,
    });
    $('input').value = ''; syncComposerSend(); pendingFiles = []; renderAttachments();
    renderSession(snapshot);
    setView(null);
    $('input').focus();
  } catch (error) { notice(String(error)); }
}

async function dispatchSubtask(event) {
  event.preventDefault();
  if (!current?.current_task_id) { notice('先选择一个主任务'); return; }
  const prompt = $('dispatch-prompt').value.trim();
  if (!prompt) { notice('请填写子任务内容'); return; }
  const value = $('dispatch-model').value;
  if (!value) { notice('请选择子任务模型通道'); return; }
  const {channel,model,effort}=window.ModelUI.parse(value);
  try {
    const snapshot = await invoke('dispatch_subtask', {
      parentTaskId: current.current_task_id,
      prompt,
      channelId: channel,
      model,
      reasoningEffort: effort,
      expertId: $('dispatch-expert').value || 'general',
      skillIds: [], connectorIds: [], libraryItemIds: [],
    });
    $('dispatch-prompt').value = '';
    renderSession(snapshot, true);
    notice('子任务已派发；完成后主任务会自动验收');
  } catch (error) { notice(String(error)); }
}

async function taskAction(action) {
  if (!current?.current_task_id) return;
  const command = { pause: 'pause_task', resume: 'resume_task', cancel: 'cancel_task' }[action];
  try {
    const snapshot = await invoke(command, { taskId: current.current_task_id });
    renderSession(snapshot, true);
    notice(action === 'pause' ? '已暂停，本轮请求已中止' : action === 'resume' ? '已恢复，等待运行名额' : '已取消并释放名额');
  } catch (error) { notice(String(error)); }
}

async function startNew() {
  try {
    renderSession(await invoke('new_task'));
    setView(null);
    $('input').value = ''; syncComposerSend(); pendingFiles = []; renderAttachments(); notice(''); setContext(false); $('input').focus();
  } catch (error) { notice(String(error)); }
}

function setContext(open) {
  $('context-panel').classList.toggle('hidden', !open);
  $('toggle-context').setAttribute('aria-expanded', String(open));
  $('toggle-context').setAttribute('aria-label', open ? '收起任务详情' : '展开任务详情');
  if (open) renderContext();
}

async function openPanel(panel) {
  if(panel==='settings'&&window.ModelUI){await window.ModelUI.openSettings();return;}
  const start = performance.now();
  setView(panel);
  if (panel === 'usage') await window.UsagePage?.enter();
  if (panel === 'library') await loadLibrary($('library-search').value);
  if (panel === 'schedule') await loadSchedules();
  if (panel === 'settings' || panel === 'account') {
    await refreshApp();
    renderMuse();
    renderMagpie();
  }
  perfMeasure('panel-open-' + panel, start);
}

async function loadLibrary(query = '') {
  const hitsRoot = $('library-hits'), listRoot = $('library-list');
  try {
    if (query.trim()) {
      // Search mode: show provenance-tagged snippets (标出处).
      listRoot.classList.add('hidden'); hitsRoot.classList.remove('hidden');
      const hits = await invoke('search_library_hits', { query, limit: 20 });
      hitsRoot.replaceChildren();
      if (!hits.length) {
        const empty = document.createElement('p'); empty.className = 'empty-tasks';
        empty.textContent = '没有匹配的资料'; hitsRoot.appendChild(empty); return;
      }
      hits.forEach(hit => {
        const row = document.createElement('div'); row.className = 'record-row';
        const include = document.createElement('input'); include.type = 'checkbox';
        include.checked = selectedLibraryIds.has(hit.item_id);
        include.setAttribute('aria-label', '将资料加入任务上下文：' + hit.name);
        include.onchange = () => { if (include.checked) selectedLibraryIds.add(hit.item_id); else selectedLibraryIds.delete(hit.item_id); };
        const main = document.createElement('div'); main.className = 'record-main';
        const title = document.createElement('strong'); title.textContent = hit.name;
        const meta = document.createElement('small');
        meta.textContent = `出处：${hit.source || '未知来源'} · ${hit.category || '未分类'} · 相关度 ${Number(hit.score || 0).toFixed(2)}`;
        const snip = document.createElement('small'); snip.className = 'library-snippet'; snip.textContent = hit.snippet;
        main.append(title, meta, snip);
        row.append(include, main); hitsRoot.appendChild(row);
      });
      return;
    }
    // Browse mode: full list.
    hitsRoot.classList.add('hidden'); listRoot.classList.remove('hidden');
    const items = await invoke('list_library', { query: '' });
    listRoot.replaceChildren();
    if (!items.length) {
      const empty = document.createElement('p'); empty.className = 'empty-tasks';
      empty.textContent = '还没有资料'; listRoot.appendChild(empty); return;
    }
    items.forEach(item => {
      const row = document.createElement('div'); row.className = 'record-row';
      const include = document.createElement('input'); include.type = 'checkbox';
      include.checked = selectedLibraryIds.has(item.item_id);
      include.setAttribute('aria-label', '将资料加入任务上下文：' + item.name);
      include.onchange = () => { if (include.checked) selectedLibraryIds.add(item.item_id); else selectedLibraryIds.delete(item.item_id); };
      const main = document.createElement('div'); main.className = 'record-main';
      const title = document.createElement('strong'); title.textContent = item.name;
      const details = document.createElement('small');
      const bits = [item.project_id, item.category || '未分类'];
      if (item.path) bits.push(item.path);
      bits.push(new Date(item.updated_at_ms).toLocaleString());
      details.textContent = bits.join(' · ');
      main.append(title, details);
      const remove = document.createElement('button'); remove.className = 'record-action'; remove.textContent = '删除';
      remove.onclick = async () => {
        try { await invoke('delete_library_item', { itemId: item.item_id }); selectedLibraryIds.delete(item.item_id); await loadLibrary($('library-search').value); }
        catch (error) { notice(String(error)); }
      };
      row.append(include, main, remove); listRoot.appendChild(row);
    });
  } catch (error) { notice(String(error)); }
}

async function loadSchedules() {
  try {
    const schedules = await invoke('list_scheduled_tasks');
    const root = $('schedule-list'); root.replaceChildren();
    if (!schedules.length) {
      const empty = document.createElement('p'); empty.className = 'empty-tasks';
      empty.textContent = '还没有定时任务'; root.appendChild(empty); return;
    }
    schedules.forEach(job => {
      const row = document.createElement('div'); row.className = 'record-row';
      const main = document.createElement('div'); main.className = 'record-main';
      const title = document.createElement('strong'); title.textContent = job.prompt;
      const date = document.createElement('small');
      try { date.textContent = `${new Date(job.run_at_ms).toLocaleString('zh-CN', { timeZone: job.timezone })} · ${job.timezone} · ${job.last_status || (job.enabled ? '已启用' : '已暂停')}`; }
      catch (_) { date.textContent = `${new Date(job.run_at_ms).toLocaleString()} · ${job.timezone}`; }
      if (job.last_result) date.textContent += ` · ${job.last_result.slice(0, 100)}`;
      main.append(title, date);
      const action = document.createElement('button'); action.className = 'record-action';
      action.textContent = job.last_run_at_ms ? '已触发' : job.enabled ? '暂停' : '启用';
      action.disabled = Boolean(job.last_run_at_ms);
      action.onclick = async () => {
        try { await invoke('set_scheduled_task_enabled', { scheduleId: job.schedule_id, enabled: !job.enabled }); await loadSchedules(); }
        catch (error) { notice(String(error)); }
      };
      const remove = document.createElement('button'); remove.className = 'record-action'; remove.textContent = '删除';
      remove.onclick = async () => {
        try { await invoke('delete_scheduled_task', { scheduleId: job.schedule_id }); await loadSchedules(); }
        catch (error) { notice(String(error)); }
      };
      row.append(main, action, remove); root.appendChild(row);
    });
  } catch (error) { notice(String(error)); }
}

function renderMuse() {
  const muse = app?.muse;
  if (!muse) return;
  const badgeState = !muse.listening ? 'failed' : muse.connected ? 'done' : 'running';
  $('muse-badge').dataset.state = badgeState;
  $('muse-badge').textContent = !muse.listening ? '未监听' : muse.connected ? '已连接' : '等待连接';
  $('muse-status').textContent = `监听：127.0.0.1:${muse.port}（${muse.listening ? '已启动' : '未启动'}） · 协议 ${muse.protocol} · ${muse.connected ? '近期有已签名请求' : '尚无通过签名的请求'}`;
  if (muse.last_error) $('muse-status').textContent += ` · 错误：${muse.last_error}`;
  $('muse-status').textContent += ` · 配对方式：${muse.pairing}`;
  $('account-muse').textContent = `Muse 接入：${muse.listening ? '已监听' : '未监听'} · 127.0.0.1:${muse.port} · ${muse.connected ? '已连接' : '等待连接'}`;
  const audit = $('muse-audit'); audit.replaceChildren();
  (muse.recent || []).slice(0, 10).forEach(entry => {
    const row = document.createElement('div'); row.className = 'audit-row';
    const time = document.createElement('span'); time.textContent = new Date(entry.at_ms).toLocaleTimeString();
    const operation = document.createElement('span'); operation.textContent = `${entry.method} ${entry.path} · ${entry.operation}`;
    const status = document.createElement('span'); status.className = entry.ok ? 'ok' : 'denied';
    status.textContent = entry.ok ? `200` : `拒绝(${entry.status})`;
    row.append(time, operation, status); audit.appendChild(row);
  });
}

function renderMagpie() {
  const magpie = app?.magpie;
  if (!magpie) return;
  const badgeState = { unconfigured: 'idle', unverified: 'paused', available: 'done', unavailable: 'failed' }[magpie.status] || 'idle';
  $('magpie-badge').dataset.state = badgeState;
  $('magpie-badge').textContent = magpie.status_label;
  const probe = magpie.last_probe;
  $('magpie-status').textContent = [
    `状态：${magpie.status_label}`,
    magpie.name ? `通道：${magpie.name}` : '',
    magpie.base_url ? `地址：${magpie.base_url}` : '',
    magpie.models?.length ? `模型：${magpie.models.length} 个` : '',
    probe ? `最近探测：${probe.ok ? '成功' : '失败'} · ${probe.message} · ${new Date(probe.at_ms).toLocaleString()}` : '尚未验证',
  ].filter(Boolean).join(' · ');
  $('magpie-note').textContent = [
    magpie.api_key_env ? `密钥环境变量：${magpie.api_key_env}（值${magpie.api_key_env_set ? '已设置' : '未设置'}，不写入日志/截图/报告）` : '未配置密钥环境变量（本机 Magpie 通常无需密钥）',
    magpie.loopback ? '回环地址' : '非回环地址：请确认可信来源',
    '与星驰直连独立并存；Magpie 不使用星驰的思考等级。',
  ].join(' · ');
  const config = $('magpie-config');
  if (!config.value.trim()) {
    config.value = JSON.stringify({ name: '本机 Magpie', base_url: 'http://127.0.0.1:3425/v1' }, null, 2);
  }
  const models = $('magpie-models'); models.replaceChildren();
  (magpie.models || []).forEach(model => {
    const chip = document.createElement('span'); chip.className = 'chip'; chip.textContent = model; models.appendChild(chip);
  });
}

async function refreshApp() {
  try {
    app = await invoke('app_state');
    document.querySelectorAll('.project-path').forEach(item => { item.textContent = app.project_path; item.title = app.project_path; });
    $('conn-state').textContent = app.xingchi_configured ? '已配置' : '未配置';
    renderEco();
    renderModelSelects();
    renderMuse();
    renderMagpie();
  } catch (error) { notice(String(error)); }
}

function renderModelSelects() {
  fillModelSelect($('model'), modelChoice);
  modelChoice = $('model').value;
  fillModelSelect($('dispatch-model'), $('dispatch-model').value || null);
  renderSwitchSelect();
}

async function importMagpie() {
  const json = $('magpie-config').value;
  try {
    app.magpie = await invoke('import_magpie', { configJson: json });
    renderMagpie();
    await verifyMagpie();
    // Pull the refreshed registry (now including the gateway's models + levels) and
    // the adopted CodeArts-max default so the picker reflects them immediately.
    await window.ModelUI?.syncRegistry();
  } catch (error) { $('magpie-note').textContent = String(error); notice(String(error)); }
}

async function detectMagpie() {
  const note = $('magpie-note');
  note.textContent = '正在检测本机 Magpie 网关…';
  try {
    const suggestion = await invoke('discover_magpie');
    if (!suggestion || !suggestion.found) {
      note.textContent = suggestion?.message || '未检测到本机 Magpie 网关';
      notice('未检测到本机 Magpie 网关');
      return;
    }
    $('magpie-config').value = JSON.stringify({ name: '本机 Magpie', base_url: suggestion.base_url, models: suggestion.models }, null, 2);
    note.textContent = `检测成功：${suggestion.source} · ${suggestion.models.length} 个模型 · ${suggestion.message}`;
    // Import immediately so the channel becomes available and adopts the default.
    await importMagpie();
  } catch (error) { note.textContent = String(error); notice(String(error)); }
}

async function verifyMagpie() {
  try {
    app.magpie = await invoke('verify_magpie');
    renderMagpie();
    renderModelSelects();
    const probe = app.magpie.last_probe;
    notice(app.magpie.status === 'available' ? 'Magpie 通道验证可用' : `Magpie 验证未通过：${probe?.message || '未知错误'}`);
  } catch (error) { $('magpie-note').textContent = String(error); notice(String(error)); }
}

async function copyMuseToken() {
  try {
    const token = await invoke('muse_pairing_token');
    await copyText(token);
    $('settings-notice').textContent = '配对令牌已复制到剪贴板，未在界面显示。';
  } catch (error) { notice(String(error)); }
}

function applyEcosystem(snapshot) {
  app.ecosystem = snapshot;
  const names = { github: 'GitHub', filesystem: '本地文件' };
  const statuses = { unconfigured: '未配置', configured: '已配置', connected: '已连接', error: '异常' };
  app.connectors = snapshot.connectors.map(item => ({
    id: item.connector_id,
    name: names[item.connector_id] || item.connector_id,
    kind: item.connector_id === 'filesystem' ? 'local-directory' : 'mcp-http',
    status: statuses[item.status] || item.status,
    last_error: item.last_error,
  }));
  renderEco();
}

function scheduleSessionRefresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(async () => {
    try { renderSession(await invoke('session_state'), true); } catch (_) { /* 保持当前视图 */ }
  }, 120);
}

function listenBackendEvents() {
  const listen = window.__TAURI__?.event?.listen;
  if (!listen) return;
  listen('task-updated', () => scheduleSessionRefresh());
  listen('task-stream',event=>{
    const v=event.payload;
    if(!v||!current||v.task_id!==current.current_task_id||current.state!=='running')return;
    const cur=current.generation||(current.generation={attempt:v.attempt||0,status:'streaming',text:'',reasoning:'',message_index:null,sequence:0});
    const attempt=v.attempt||0;
    if(attempt<(cur.attempt||0))return;                        // 旧轮次
    if(attempt>(cur.attempt||0)){cur.attempt=attempt;cur.text='';cur.reasoning='';cur.sequence=0;} // 新一轮清空
    if(typeof v.seq==='number'){ if(v.seq<=(cur.sequence||0))return; cur.sequence=v.seq; } // 过期/重复丢弃
    cur.status='streaming';
    cur.text=(cur.text||'')+(v.text||'');                       // 增量追加，而非整段替换
    if(v.reasoning)cur.reasoning=(cur.reasoning||'')+v.reasoning;
    if(!document.getElementById('live-generation'))renderStream();
    const live=document.getElementById('live-generation');if(!live)return;
    live.querySelector('.message-body').textContent=cur.text||'研伴正在思考…';
    if(cur.reasoning){let details=live.querySelector('.reasoning');if(!details){details=reasoningDetails(cur.reasoning);live.insertBefore(details,live.querySelector('.message-body'));}else details.querySelector('.reasoning-body').textContent=cur.reasoning;}
    const stream=$('stream');if(stream.scrollHeight-stream.scrollTop-stream.clientHeight<200)stream.scrollTop=stream.scrollHeight;
  });
  listen('magpie-updated', async () => { await refreshApp(); });
  listen('schedule-updated', () => {
    if (!$('panel-schedule').classList.contains('hidden')) loadSchedules();
  });
}

$('send').onclick = send;
$('stop-generation').onclick=async()=>{try{renderSession(await invoke('stop_generation',{taskId:current.current_task_id}),true);notice('已停止，部分回复已保留。');}catch(error){notice(String(error));}};
$('continue-generation').onclick=()=>retryGeneration(false);
$('compress-context').onclick=compressGenerationContext;
$('new-task').onclick = startNew;
$('nav-tasks').onclick = () => setView();
$('back-to-task').onclick = () => setView();
$('open-project').onclick = () => { setView(); $('input').focus(); };
$('toggle-context').onclick = () => setContext($('context-panel').classList.contains('hidden'));
$('close-context').onclick = () => setContext(false);

$('pause-task').onclick = () => taskAction('pause');
$('resume-task').onclick = () => taskAction('resume');
$('cancel-task').onclick = () => taskAction('cancel');
$('dispatch-form').onsubmit = dispatchSubtask;
$('muse-refresh').onclick = async () => { await refreshApp(); $('settings-notice').textContent = 'Muse 状态已刷新'; };
$('muse-copy').onclick = copyMuseToken;
$('magpie-detect').onclick = detectMagpie;
$('magpie-import').onclick = importMagpie;
$('magpie-verify').onclick = verifyMagpie;
$('modal-ok').onclick = () => closeModal($('modal-input').classList.contains('hidden') ? true : $('modal-input').value);
$('modal-cancel').onclick = () => closeModal($('modal-input').classList.contains('hidden') ? false : null);
$('modal').onclick = event => { if (event.target === $('modal')) closeModal($('modal-input').classList.contains('hidden') ? false : null); };


$('switch-model').onchange = async () => {
  if (!current?.current_task_id) return;
  const value = $('switch-model').value;
  if (!value) return;
  const {channel,model,effort}=window.ModelUI.parse(value);
  try {
    const snapshot = await invoke('switch_task_model', { taskId: current.current_task_id, channelId: channel, model, reasoningEffort:effort });
    renderSession(snapshot, true);
    notice(snapshot.pending_model ? `已切换到 ${snapshot.pending_model}，下一轮生效` : '模型已切换，下一轮生效');
  } catch (error) { notice(String(error)); }
};
$('model').onchange = () => { modelChoice = $('model').value; };

document.querySelectorAll('[data-panel]').forEach(button => { button.onclick = () => openPanel(button.dataset.panel); });
$('probe-filesystem').onclick = async () => {
  try { applyEcosystem(await invoke('probe_filesystem', { path: app.project_path })); }
  catch (error) { notice(String(error)); }
};
$('library-search').oninput = () => loadLibrary($('library-search').value);

const LIBRARY_MAX_BYTES = 2 * 1024 * 1024;
const LIBRARY_TEXT_EXT = ['txt', 'md', 'rs', 'toml', 'json', 'csv', 'log'];
function isLibraryTextFile(file) {
  const ext = file.name.split('.').pop().toLowerCase();
  return LIBRARY_TEXT_EXT.includes(ext);
}

$('library-file-input').onchange = async () => {
  const input = $('library-file-input');
  try {
    for (const file of [...input.files]) {
      if (file.size > LIBRARY_MAX_BYTES || !isLibraryTextFile(file)) throw new Error('资料库只接收 txt、md、rs、toml、json、csv 或 log 文本文件，每份不超过 2 MiB。');
      const text = await file.text();
      if (text.indexOf(String.fromCharCode(0)) !== -1) throw new Error('请选择文本文件。');
      await invoke('import_library_item', { name: file.name, text, path: null, projectId: null });
    }
    await loadLibrary($('library-search').value);
  } catch (error) { notice(String(error)); }
  input.value = '';
};

// 导入整个文件夹：一个文件夹=一个项目，保留内部相对路径，按类型自动分类（后端完成）。
$('library-folder-input').onchange = async () => {
  const input = $('library-folder-input');
  try {
    const files = [...input.files];
    let ok = 0, skipped = 0;
    for (const file of files) {
      const rel = (file.webkitRelativePath || file.name).split(String.fromCharCode(92)).join('/');
      const project = rel.includes('/') ? rel.split('/')[0] : 'default-project';
      if (file.size > LIBRARY_MAX_BYTES || !isLibraryTextFile(file)) { skipped++; continue; }
      const text = await file.text();
      if (text.indexOf(String.fromCharCode(0)) !== -1) { skipped++; continue; }
      try { await invoke('import_library_item', { name: file.name, text, path: rel, projectId: project }); ok++; }
      catch (error) { notice(file.name + '：' + error); }
    }
    notice('已导入 ' + ok + ' 份资料' + (skipped ? ('，跳过 ' + skipped + ' 份不支持/非文本文件') : ''));
    await loadLibrary($('library-search').value);
  } catch (error) { notice(String(error)); }
  input.value = '';
};

// --- @ 引用本地资料 ---
let libraryMention = null;
function ensureLibraryMention() {
  if (libraryMention) return libraryMention;
  const composer = document.querySelector('.composer');
  if (composer) composer.style.position = 'relative';
  libraryMention = document.createElement('div');
  libraryMention.id = 'library-mention';
  libraryMention.className = 'library-mention hidden';
  libraryMention.setAttribute('role', 'listbox');
  libraryMention.setAttribute('aria-label', '引用本地资料');
  Object.assign(libraryMention.style, { position: 'absolute', left: '10px', right: '10px', bottom: '100%', marginBottom: '8px', maxHeight: '240px', overflowY: 'auto', background: '#fff', border: '1px solid #cdd9ee', borderRadius: '12px', boxShadow: '0 10px 30px rgba(30,64,120,.18)', zIndex: '60', padding: '6px' });
  (composer || document.body).appendChild(libraryMention);
  return libraryMention;
}
function closeLibraryMention() { if (libraryMention) libraryMention.classList.add('hidden'); }
async function openLibraryMention() {
  const root = ensureLibraryMention();
  root.replaceChildren();
  let items = [];
  try { items = await invoke('list_library', { query: '' }); } catch (_) {}
  if (!items.length) { const e = document.createElement('p'); e.className = 'empty-tasks'; e.style.margin = '8px'; e.textContent = '资料库为空，请先在资料库导入资料'; root.appendChild(e); }
  items.slice(0, 40).forEach(item => {
    const opt = document.createElement('button'); opt.type = 'button'; opt.setAttribute('role', 'option');
    Object.assign(opt.style, { display: 'block', width: '100%', textAlign: 'left', padding: '8px 10px', border: 'none', background: 'transparent', borderRadius: '8px', cursor: 'pointer' });
    opt.onmouseenter = () => { opt.style.background = '#eef4ff'; };
    opt.onmouseleave = () => { opt.style.background = 'transparent'; };
    const t = document.createElement('strong'); t.textContent = item.name; t.style.display = 'block';
    const s = document.createElement('small'); s.textContent = (item.category || '未分类') + (item.path ? (' · ' + item.path) : '') + ' · ' + item.project_id;
    opt.append(t, s);
    opt.onclick = () => {
      selectedLibraryIds.add(item.item_id);
      const ta = $('input');
      ta.value = ta.value.replace(/@[^@]*$/, '');
      closeLibraryMention(); ta.focus();
      notice('已引用本地资料《' + item.name + '》，发送时自动带上并标注出处');
    };
    root.appendChild(opt);
  });
  root.classList.remove('hidden');
}
$('input').addEventListener('input', () => {
  const ta = $('input');
  const before = ta.value.slice(0, ta.selectionStart);
  if (before.endsWith('@')) openLibraryMention();
});
$('input').addEventListener('keydown', event => { if (event.key === 'Escape') closeLibraryMention(); });
document.addEventListener('click', event => {
  if (libraryMention && !libraryMention.classList.contains('hidden') && !libraryMention.contains(event.target) && event.target.id !== 'input') closeLibraryMention();
});

$('schedule-timezone').textContent = `时区：${Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'}`;
$('schedule-form').onsubmit = async event => {
  event.preventDefault();
  const runAtMs = new Date($('schedule-at').value).getTime();
  if (!Number.isFinite(runAtMs) || runAtMs <= Date.now()) { notice('请选择未来的执行时间'); return; }
  try {
    await invoke('add_scheduled_task', {
      prompt: $('schedule-prompt').value,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      runAtMs,
      selection: { expert_id: selectedExpertId(), skill_ids: selectedSkillIds(), connector_ids: selectedConnectorIds() },
      libraryItemIds: [...selectedLibraryIds],
    });
    $('schedule-prompt').value = ''; $('schedule-at').value = ''; await loadSchedules();
  } catch (error) { notice(String(error)); }
};
$('input').addEventListener('keydown', event => {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && event.keyCode !== 229 && (window.ModelUI?.sendOn(event)??true)) { event.preventDefault(); send(); }
});
const composerFileType=/\.(txt|md|rs|toml|json|csv|log|docx|xlsx|xls|xlsb|ods|pptx|pdf|png|jpe?g|webp)$/i;
async function addComposerFiles(input,fromFolder=false){
  try{
    const selected=[...input.files];
    const files=fromFolder?selected.filter(file=>composerFileType.test(file.name)):selected;
    if(!files.length)throw Error(fromFolder?'所选文件夹没有支持的文件':'请选择附件');
    if(pendingFiles.length+files.length>3)throw Error('最多3个附件');
    const next=[];
    for(const file of files){
      const base64=await window.Workbench.binary(file),isImage=/\.(png|jpe?g|webp)$/i.test(file.name);
      const text=isImage?await invoke('prepare_image',{name:file.name,base64}):window.Workbench.textOf(await invoke('read_document',{name:file.name,base64}));
      if(!isImage&&new TextEncoder().encode(text).length>256*1024)throw Error('单份解析文本超过256KiB，请精简');
      const name=fromFolder?(file.webkitRelativePath||file.name).replace(/\\/g,'/'):file.name;
      next.push({name,text});
    }
    pendingFiles.push(...next);renderAttachments();notice(fromFolder?'文件夹中的文件已由Rust解析/校验':'附件已由Rust解析/校验');
  }catch(error){notice(error.message);}
  input.value='';
}
$('file-input').onchange=()=>addComposerFiles($('file-input'));
$('folder-input').onchange=()=>addComposerFiles($('folder-input'),true);
function closeAddMenu(){const m=$('composer-menu');if(m)m.classList.add('hidden');const p=$('menu-toggle');if(p)p.setAttribute('aria-expanded','false');}
$('menu-add-file').onclick=()=>{closeAddMenu();$('file-input').click();};
$('menu-add-folder').onclick=()=>{closeAddMenu();$('folder-input').click();};
$('appearance').onchange = async () => {
  try {
    await invoke('set_appearance', { appearance: $('appearance').value });
    document.documentElement.dataset.theme = $('appearance').value;
    $('settings-notice').textContent = '';
  } catch (error) { $('settings-notice').textContent = String(error); }
};

async function init() {
  if (!invoke) { notice('请在研伴桌面应用中打开。'); window.YanbanStartup?.ready(); return; }
  try {
    if (/Android/i.test(navigator.userAgent)) {
      try { await invoke('restore_credentials'); }
      catch { notice('无法恢复本机凭据，请检查安全存储。'); }
    }
    let initTimeout;
    const starch = { scriptStart: Math.round(perfStart), stages: {} };
    window.__YANBAN_STARCH = starch;
    const tA = performance.now();
    const pApp = invoke('app_state').then(v => { starch.stages.appStateMs = Math.round(performance.now() - tA); return v; });
    const tS = performance.now();
    const pSess = invoke('session_state').then(v => { starch.stages.sessionStateMs = Math.round(performance.now() - tS); return v; });
    const [appState, snapshot] = await Promise.race([
      Promise.all([pApp, pSess]).finally(() => clearTimeout(initTimeout)),
      new Promise((_, reject) => { initTimeout = setTimeout(() => reject(new Error('初始化超时，请重新打开工作区')), 10000); }),
    ]);
    starch.stages.dataReadyMs = Math.round(performance.now() - perfStart);
    app = appState;
    document.querySelectorAll('.project-path').forEach(item => { item.textContent = app.project_path; item.title = app.project_path; });
    $('conn-state').textContent = app.xingchi_configured ? '已配置' : '未配置';
    const tRender = performance.now();
    renderEco();
    renderModelSelects();
    renderSession(snapshot);
    starch.stages.renderMs = Math.round(performance.now() - tRender);
    window.YanbanStartup?.ready();
    renderMuse();
    renderMagpie();
    starch.stages.interactiveMs = Math.round(performance.now() - perfStart);
    try { console.log('[yanban] 冷启动分段(ms)：', JSON.stringify(starch.stages)); } catch (_) {}
    if (!matchMedia('(pointer: coarse)').matches) $('input').focus();
    listenBackendEvents();
    if (/Android/i.test(navigator.userAgent) && app.xingchi_configured) window.ModelUI?.discover();
    setInterval(() => {
      const counts = current?.counts;
      if (counts && (counts.running + counts.queued + counts.paused) > 0) scheduleSessionRefresh();
      if (!$('panel-settings').classList.contains('hidden') && app) {
        invoke('muse_status').then(status => { app.muse = status; renderMuse(); }).catch(() => {});
      }
    }, 2500);
    perfMeasure('app-ready', perfStart);
  } catch (error) { window.YanbanStartup?.ready(); notice('打开工作区失败：' + error); }
}
init();

// Each subsystem mounts in isolation: a single failing panel must not abort the
// remaining initialisation and leave a blank (white) window.
function safeMount(label, fn) {
  try { fn(); } catch (error) { try { console.error('[yanban] ' + label + ' 初始化失败：', error); } catch (_) {} }
}
safeMount('技能', () => {
  window.SkillHub.mount(document.getElementById('panel-ecosystem').parentElement);
  document.getElementById('nav-skills').addEventListener('click', () => window.SkillHub.show());
  window.addEventListener('skill-data', e => { app = e.detail; renderEco(); renderDispatchForm(); });
});
safeMount('专家', () => {
  window.ExpertHub.mount($('panel-ecosystem'));
  window.addEventListener('expert-data', e => { app = e.detail; renderEco(); renderDispatchForm(); });
  window.addEventListener('expert-session', e => { renderSession(e.detail); setView(null); });
  window.addEventListener('expert-question', e => { setView(null); $('input').value = e.detail; syncComposerSend(); $('input').focus(); });
});
safeMount('连接器', () => {
  window.ConnectorHub.mount(document.getElementById('panel-ecosystem').parentElement);
  document.getElementById('nav-connectors').addEventListener('click', () => window.ConnectorHub.show());
  window.addEventListener('connector-data', e => { app = e.detail; renderEco(); renderDispatchForm(); });
  window.addEventListener('connector-chat', () => { setView(null); $('input').focus(); });
});
safeMount('用量入口', () => { $('settings-usage').onclick = () => window.ModelUI?.openSettings('usage'); });
