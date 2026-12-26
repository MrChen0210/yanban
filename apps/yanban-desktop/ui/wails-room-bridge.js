// Wails bridge for the assistant pages in index.html.
//
// The reference UI talks to the old Tauri backend through invokeAsst(cmd).
// In the Wails build there is no __TAURI__, so every assistant command used
// to throw and the 助理协作 page / pairing settings were dead ends. This
// Collaboration scheduling mechanisms (@ tags, default-to-last-speaker,
// relay cap, [PASS], reply routing, stop/resume) are adapted from
// Lenka0605/ClawChat under PolyForm Noncommercial License 1.0.0
// (https://github.com/Lenka0605/ClawChat); see THIRD_PARTY_NOTICES.md.
// bridge implements those commands against the real Go endpoints
// (/migration/room-pair, /migration/collaboration, /migration/room-task,
// /migration/cli). Commands that are not migrated yet reject with an
// honest message instead of pretending to work.
(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const AGENTS = [
    { id: 'muse', name: 'Muse' },
    { id: 'dot', name: 'Dot' },
    { id: 'xiaodou', name: '小豆' },
    { id: 'custom', name: '自定义助理（MCP）' },
  ];
  const PERM_KEYS = ['view', 'dispatch', 'model', 'tools', 'library', 'schedule'];
  const TOOLS = ['pair', 'status', 'list_windows', 'new_window', 'send_instruction',
    'read_result', 'wait_complete', 'collab_message_send', 'collab_message_list',
    'collab_status', 'list_actions', 'action'];

  async function post(path, body) {
    const reply = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}), cache: 'no-store',
    });
    if (!reply.ok) {
      const detail = (await reply.text().catch(() => '')).trim();
      throw new Error(detail || ('操作未确认（HTTP ' + reply.status + '），请检查连接后重试'));
    }
    return reply.json();
  }
  const pair = (body) => post('/migration/room-pair', body);
  const operationID = () =>
    Array.from(crypto.getRandomValues(new Uint8Array(16)), (x) => x.toString(16).padStart(2, '0')).join('');

  async function overview() {
    const data = await pair({ action: 'overview' });
    const members = data.members || [];
    const bound = members.filter((m) => m.state === 'bound');
    const nameByID = new Map(members.map((m) => [m.id, m.name]));
    const messages = (data.messages || []).map((m) => ({
      id: m.id,
      from: m.from === 'Owner' ? '主人' : m.from,
      to: m.to === 'Owner' ? '主人' : (m.to || ''),
      ts_ms: m.ts_ms,
      text: m.text,
      recipients: m.recipients || [],
      pending: m.pending || [],
      mentions: m.mentions || [],
      mode: m.mode || '',
      reply_to: m.reply_to || 0,
      ref_seq: m.ref_seq || 0,
      kind: m.kind || '',
      edited: !!m.edited,
      merged_into: m.merged_into || 0,
      relay_round: m.relay_round || 0,
      process: m.process || null,
      quote_from: m.quote_from || '',
      quote_text: m.quote_text || '',
    })).reverse(); // UI expects newest first
    const stateMap = { queued: 'waiting', editing: 'running', review: 'review', changes_requested: 'running', approved: 'done', cancelled: 'failed' };
    const tasks = (data.tasks || []).map((t) => ({
      title: t.Title,
      owner: nameByID.get(t.Worker) || t.Worker,
      reviewer: nameByID.get(t.Reviewer) || t.Reviewer,
      status: stateMap[t.State] || t.State,
      wait_reason: t.State === 'queued' ? '等待负责修改的助理领取' : '',
      resources: t.Files || [],
    }));
    return { members, bound, messages, tasks, sharedMemory: data.shared_memory || [], stopped: !!data.stopped, collab: data.collab || null };
  }

  function assistantList(view) {
    const boundNames = new Set(view.bound.map((m) => m.name.toLowerCase()));
    const stats = (name) => {
      const msgs = view.messages.filter((m) => m.from === name).length;
      const doing = view.tasks.filter((t) => t.owner === name).length;
      const reviewing = view.tasks.filter((t) => t.reviewer === name).length;
      return '已发 ' + msgs + ' 条 · 执行任务 ' + doing + ' · 验收任务 ' + reviewing;
    };
    const memberOf = (name) => view.bound.find((m) => m.name.toLowerCase() === name.toLowerCase());
    const assistants = AGENTS.map((a) => {
      const member = a.id !== 'custom' ? memberOf(a.name) : null;
      const connected = !!member;
      return {
        id: a.id, name: a.name, connected,
        active: connected,
        paused: !!(member && member.paused),
        status: connected
          ? (member.paused ? '已暂停 · ' : '已连接 · 同时生效 · ') + stats(a.name)
          : '未连接',
      };
    });
    for (const m of view.bound) {
      if (!AGENTS.some((a) => a.name.toLowerCase() === m.name.toLowerCase())) {
        assistants.push({ id: 'custom-' + m.name, name: m.name, connected: true, active: true, paused: !!m.paused, status: (m.paused ? '已暂停 · ' : '已连接 · 同时生效 · ') + stats(m.name) });
      }
    }
    const first = assistants.find((a) => a.connected);
    const permissions = {};
    for (const key of PERM_KEYS) permissions[key] = { enabled: true };
    const gateBtn = document.getElementById('asstGateBtn');
    if (gateBtn) gateBtn.textContent = view.stopped ? '恢复全部助理' : '急停全部助理';
    const gateNote = document.getElementById('asstGateNote');
    if (gateNote && view.stopped) gateNote.textContent = '已急停：全部助理的工具调用已暂停（配对与状态查询不受影响），点「恢复全部助理」继续。';
    return {
      stopped: view.stopped,
      assistants,
      active_id: first ? first.id : null,
      any_connected: !!first,
      permissions,
      collaboration: {
        active: view.bound.length ? view.bound.map((m) => m.name).join('、') + '（同时生效）' : '无',
        members: view.bound.map((m) => m.name),
        tasks: view.tasks,
        events: [],
        shared_memory: view.sharedMemory,
        messages: view.messages,
        collab: view.collab,
      },
    };
  }

  async function pairingBegin(name) {
    name = String(name || '').trim() || '助理';
    // 重新生成时先撤掉同名的未绑定邀请（旧链接随之失效），避免重名报错卡住。
    const { members } = await pair({ action: 'list' });
    for (const m of members || []) {
      if (m.name.toLowerCase() === name.toLowerCase() && m.state !== 'bound' && m.state !== 'approved') {
        await pair({ action: 'remove', id: m.id }).catch(() => {});
      }
    }
    const out = await pair({ action: 'invite', name });
    const instruction = [
      '助理名称：' + name,
      '远程 MCP URL（专属连接地址，请勿外传）：' + out.url,
      '把 URL 加到连接器的远程 MCP 服务器，认证方式选 No authentication（无需认证）；',
      '再调用 pair，assistant 填「' + name + '」，confirm 设为 true；',
      '等我在研伴界面点「允许连接」后，再次调用 pair 完成配对。',
    ].join('\n');
    return {
      code: String(out.id || '').slice(-8) || '已生成',
      instruction,
      remote_url: out.url,
      connect_link: out.url,
      qr: '',
      expires_ms: Date.now() + 100 * 365 * 24 * 3600 * 1000,
    };
  }

  async function pendingMember() {
    const { members } = await pair({ action: 'list' });
    return (members || []).find((m) => m.state === 'pending') || null;
  }

  const commands = {
    async collaboration_state() {
      const view = await overview();
      return { members: view.bound.map((m) => m.name), messages: view.messages, collab: view.collab, stopped: view.stopped };
    },
    async collab_room_send(args) {
      return post('/migration/collaboration', {
        action: 'send', operation: operationID(),
        text: String((args && args.text) || ''), to: (args && args.to) || '',
        mentions: (args && args.mentions) || [],
        mention_all: !!(args && args.mention_all),
        mode: (args && args.mode) || '',
        reply_to: (args && args.reply_to) || 0,
      });
    },
    async collab_edit(args) {
      return post('/migration/collaboration', {
        action: 'edit', seq: (args && args.seq) || 0,
        text: String((args && args.text) || ''),
        mentions: (args && args.mentions) || [],
        mention_all: !!(args && args.mention_all),
      });
    },
    async collab_set_settings(args) {
      return post('/migration/collaboration', { action: 'set_settings', settings: (args && args.settings) || {} });
    },
    async collab_turn_action(args) {
      // stop / stop_all / resume / resume_all / continue / retry
      return post('/migration/collaboration', {
        action: String((args && args.action) || ''), member: (args && args.member) || '',
      });
    },
    async assistant_list() {
      return assistantList(await overview());
    },
    async pairing_status() {
      const pending = await pendingMember();
      return { approval: pending ? { assistant: pending.name, id: pending.id } : null, locked: false };
    },
    async pairing_begin(args) {
      return pairingBegin(args && args.assistant);
    },
    async pairing_approve(args) {
      const pending = await pendingMember();
      if (!pending) throw new Error('当前没有等待允许的连接请求，请让助理先调用 pair');
      await pair({ action: args && args.allow ? 'allow' : 'deny', id: pending.id });
      return { ok: true };
    },
    async pairing_clear() {
      const { members } = await pair({ action: 'list' });
      for (const m of members || []) {
        if (m.state !== 'bound' && m.state !== 'approved') {
          await pair({ action: 'remove', id: m.id }).catch(() => {});
        }
      }
      return { ok: true };
    },
    async assistant_connect(args) {
      if (args && args.id === 'custom') {
        const name = String((args.config && args.config.name) || '').trim();
        if (!name) throw new Error('请先填写自定义助理名称');
        const invite = await pairingBegin(name);
        return { tools: TOOLS, invite };
      }
      const agent = AGENTS.find((a) => a.id === (args && args.id));
      const invite = await pairingBegin((args && args.assistant) || (agent && agent.name));
      return { invite };
    },
    async assistant_revoke(args) {
      const view = await overview();
      const agent = AGENTS.find((a) => a.id === (args && args.id));
      const wanted = agent && agent.id !== 'custom' ? agent.name
        : String((args && args.id) || '').replace(/^custom-/, '');
      const member = view.bound.find((m) => m.name.toLowerCase() === wanted.toLowerCase())
        || (args && args.id === 'custom'
          ? view.bound.find((m) => !AGENTS.some((a) => a.name.toLowerCase() === m.name.toLowerCase()))
          : null);
      if (!member) throw new Error('没有找到已连接的「' + wanted + '」');
      await pair({ action: 'remove', id: member.id });
      return assistantList(await overview());
    },
    async assistant_gate(args) {
      return pair({ action: args && args.stopped ? 'stop' : 'resume' });
    },
    async assistant_pause(args) {
      const view = await overview();
      const agent = AGENTS.find((a) => a.id === (args && args.id));
      const wanted = agent && agent.id !== 'custom' ? agent.name
        : String((args && args.id) || '').replace(/^custom-/, '');
      const member = view.bound.find((m) => m.name.toLowerCase() === wanted.toLowerCase());
      if (!member) throw new Error('没有找到已连接的「' + wanted + '」');
      await pair({ action: member.paused ? 'unpause' : 'pause', id: member.id });
      return assistantList(await overview());
    },
    async assistant_activate() {
      throw new Error('当前版本已连接的助理同时生效，不需要切换；如需收回某位助理的权限，请撤销它的连接');
    },
    async assistant_permissions_set() {
      // 开关还没有后端执法，拨动后把视觉状态拨回去，不装假生效。
      setTimeout(() => {
        document.querySelectorAll('[data-asst-perm]').forEach((sw) => {
          sw.classList.add('on');
          sw.setAttribute('aria-checked', 'true');
        });
      }, 0);
      throw new Error('接口权限开关尚未实现：已连接助理可调用全部 12 个工具；如需收回权限，请撤销连接');
    },
    async profile_avatar_data() { return ''; },
    async attachment_add() {
      throw new Error('协作附件尚未迁移到 Go 版，请把内容粘贴到消息里发送');
    },
    // 语音已迁移：走 /migration/voice 系统语音引擎（voice-bridge.js 驱动界面）。
    async voice_status() {
      const data = await post('/migration/voice', { action: 'call-status' });
      return data.call || { recognition_available: false };
    },
    async voice_stt_start() { const d = await post('/migration/voice', { action: 'stt-start' }); if (d && d.ok === false) throw new Error(d.error || '语音识别启动失败'); return d; },
    async voice_stt_stop() { return post('/migration/voice', { action: 'stt-stop' }); },
    async cli_probe_all() {
      const reply = await fetch('/migration/cli', { cache: 'no-store' });
      if (!reply.ok) throw new Error('CLI 检测失败');
      const rows = await reply.json();
      return (rows || []).map((r) => ({
        kind: r.id, installed: !!r.detected, login: 'unknown', version: '',
        detail: r.detected ? '已检测到（登录状态未检测）' : '未检测到',
      }));
    },
    async cli_install(args) { return cliAction('install', args); },
    async cli_login(args) { return cliAction('login', args); },
    async magpie_detect() {
      return { found: false, message: '本机 Magpie 检测尚未迁移到 Go 版' };
    },
  };

  async function cliAction(action, args) {
    const reply = await fetch('/migration/cli/' + action, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: (args && args.kind) || '' }),
    });
    const data = await reply.json().catch(() => ({}));
    if (!reply.ok) throw new Error(data.message || '操作失败，请重试');
    return data;
  }

  document.addEventListener('click', async (event) => {
    const gate = event.target.closest('[data-room-gate]');
    const pause = event.target.closest('[data-asst-pause]');
    try {
      if (gate) {
        const view = await overview();
        await pair({ action: view.stopped ? 'resume' : 'stop' });
        gate.textContent = view.stopped ? '急停全部助理' : '恢复全部助理';
        if (window.toast) window.toast(view.stopped ? '已恢复全部助理' : '已急停全部助理的工具调用');
      } else if (pause) {
        await commands.assistant_pause({ id: pause.dataset.asstPause });
        if (window.toast) window.toast('已更新该助理的暂停状态');
        pause.textContent = pause.textContent === '暂停' ? '恢复' : '暂停';
      }
    } catch (e) {
      if (window.toast) window.toast(String(e && e.message || e));
    }
  });

  window.invokeAsst = function invokeAsst(cmd, args) {
    const handler = commands[cmd];
    if (!handler) {
      return Promise.reject(new Error('「' + cmd + '」尚未迁移到 Go 版'));
    }
    return handler(args || {});
  };
  document.documentElement.dataset.yanbanRoomBridge = 'ready';
})();

// 助理导入对话 + 本地 MCP 卡片：注入助理设置页（急停卡下方）。
// 主人定：不显示助理原本窗口。API 直聊走官方兼容接口，Key 本机加密
// 保存不云同步；协作群聊四模式在协作窗口。Muse 主路线是远程 MCP。
(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  async function post(path, body) {
    const reply = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}), cache: 'no-store' });
    const text = await reply.text();
    let data = null;
    try { data = JSON.parse(text); } catch (e) { /* plain error */ }
    if (!reply.ok) throw new Error((data && data.error) || text || ('HTTP ' + reply.status));
    return data;
  }
  const accounts = (body) => post('/migration/assistant-accounts', body);
  const localMCP = (body) => post('/migration/local-mcp', body);
  let chatHistory = [];

  async function renderAccounts(card) {
    const list = card.querySelector('#acctList');
    try {
      const data = await accounts({ action: 'list' });
      const sel = card.querySelector('#acctPlatform');
      if (sel && !sel.options.length) {
        for (const p of data.platforms) sel.add(new Option(p.label, p.id));
      }
      if (!data.accounts.length) {
        list.innerHTML = '<div class="asst-note">还没有导入助理。选平台、起个名字，填官方 API 即可在研伴里直接对话；也可在协作群聊里一起派活。</div>';
        return;
      }
      list.innerHTML = data.accounts.map((a) =>
        '<div class="asst-status"><b>' + esc(a.name) + '</b> · ' + esc(a.platform) +
        (a.has_key ? ' · API 直聊已配置（' + esc(a.model) + '）' : ' · 未配置 API 直聊') +
        '<br>' + '<button class="wb-btn-outline btn btn-secondary" data-acct-chat="' + esc(a.id) + '" data-acct-name="' + esc(a.name) + '">API 直聊</button> ' +
        '<button class="wb-btn-outline btn btn-secondary" data-acct-remove="' + esc(a.id) + '">删除账号</button></div>'
      ).join('');
    } catch (e) {
      list.innerHTML = '<div class="asst-note">账号列表读取失败：' + esc(e.message) + '</div>';
    }
  }

  async function renderLocalMCP(card) {
    const note = card.querySelector('#localMcpNote');
    try {
      const s = await localMCP({ action: 'status' });
      card.querySelector('#localMcpTier').value = s.tier;
      note.textContent = s.enabled
        ? '已开启：http://127.0.0.1:' + s.port + '/mcp · ' + (s.tier === 'dispatch' ? '派活档' : '只读档') + '。token 只在开启/重置时显示一次。'
        : '未开启。本机 Agent（Claude Code / Codex 等）可经它调用研伴小房间与共享记忆；只听 127.0.0.1，不含任何平台凭据。';
      card.querySelector('#localMcpToggle').textContent = s.enabled ? '关闭本地 MCP' : '开启本地 MCP';
    } catch (e) {
      note.textContent = '本地 MCP 状态读取失败：' + e.message;
    }
  }

  function inject() {
    const gate = document.getElementById('asstGateCard');
    if (!gate || document.getElementById('asstAccountsCard')) return;
    const card = document.createElement('div');
    card.className = 'wb-card';
    card.id = 'asstAccountsCard';
    card.innerHTML =
      '<div class="wb-row"><div><div class="wb-label">助理导入对话</div>' +
      '<div class="wb-desc">把 Muse / Dot / 小豆等助理导入研伴直接对话，不显示各助理原本窗口：API 直聊走官方兼容接口，Key 只存本机加密文件、不云同步；Muse 主路线是上方远程 MCP 连接器，导入后在协作群聊四模式里一起干活。</div></div></div>' +
      '<div id="acctList"></div>' +
      '<div class="asst-tools"><label>平台<select id="acctPlatform"></select></label>' +
      '<label>账号名称<input id="acctName" maxlength="48" placeholder="例如：我的 Muse"></label></div>' +
      '<div class="asst-tools"><label>API 接口地址（可选）<input id="acctEndpoint" placeholder="https://…/v1/chat/completions"></label>' +
      '<label>模型名<input id="acctModel" placeholder="模型 ID"></label>' +
      '<label>API Key<input id="acctKey" type="password" autocomplete="off" placeholder="只存本机加密文件"></label></div>' +
      '<button class="asst-btn-primary btn btn-primary" id="acctAdd">导入账号</button> ' +
      '<span class="asst-note" id="acctNote"></span>' +
      '<div id="acctChatBox" hidden><div class="wb-label" id="acctChatTitle"></div>' +
      '<div id="acctChatLog" style="white-space:pre-wrap;max-height:240px;overflow:auto"></div>' +
      '<textarea id="acctChatInput" rows="2" style="width:100%" placeholder="直接和该账号对话（发送前强制脱敏）"></textarea>' +
      '<button class="asst-btn-primary btn btn-primary" id="acctChatSend">发送</button></div>' +
      '<div class="wb-row"><div><div class="wb-label">本地 MCP（本机 Agent 接入）</div>' +
      '<div class="wb-desc">默认关闭。开启后本机 Agent 可调用研伴状态、小房间与共享记忆；只读档不能派活/写入，派活档才可以。急停同样管它。</div></div>' +
      '<label>权限档位<select id="localMcpTier"><option value="read">只读</option><option value="dispatch">派活</option></select></label> ' +
      '<button class="wb-btn-outline btn btn-secondary" id="localMcpToggle">开启本地 MCP</button></div>' +
      '<div class="asst-note" id="localMcpNote"></div>' +
      '<input id="localMcpConfig" hidden readonly style="width:100%" aria-label="本地 MCP 配置">';
    gate.after(card);
    renderAccounts(card);
    renderLocalMCP(card);

    card.addEventListener('click', async (event) => {
      const note = card.querySelector('#acctNote');
      try {
        if (event.target.id === 'acctAdd') {
          const name = card.querySelector('#acctName').value.trim();
          await accounts({
            action: 'add', platform: card.querySelector('#acctPlatform').value, name,
            endpoint: card.querySelector('#acctEndpoint').value.trim(),
            model: card.querySelector('#acctModel').value.trim(),
            key: card.querySelector('#acctKey').value,
          });
          card.querySelector('#acctKey').value = '';
          note.textContent = '已导入「' + name + '」，点「API 直聊」直接对话，或去协作群聊派活。';
          await renderAccounts(card);
        } else if (event.target.dataset.acctRemove) {
          await accounts({ action: 'remove', id: event.target.dataset.acctRemove });
          note.textContent = '已删除助理及其本机 Key';
          await renderAccounts(card);
        } else if (event.target.dataset.acctChat) {
          const box = card.querySelector('#acctChatBox');
          box.hidden = false;
          box.dataset.accountId = event.target.dataset.acctChat;
          card.querySelector('#acctChatTitle').textContent = '与「' + event.target.dataset.acctName + '」直接对话';
          chatHistory = [];
          card.querySelector('#acctChatLog').textContent = '';
          card.querySelector('#acctChatInput').focus();
        } else if (event.target.id === 'acctChatSend') {
          const box = card.querySelector('#acctChatBox');
          const input = card.querySelector('#acctChatInput');
          const text = input.value.trim();
          if (!text) return;
          const log = card.querySelector('#acctChatLog');
          log.textContent += '\n你：' + text + '\n助理：…';
          input.value = '';
          const out = await accounts({ action: 'chat', id: box.dataset.accountId, text, history: chatHistory });
          chatHistory.push({ role: 'user', content: text }, { role: 'assistant', content: out.reply });
          log.textContent = log.textContent.replace(/助理：…$/, '助理：' + out.reply);
        } else if (event.target.id === 'localMcpToggle') {
          const s = await localMCP({ action: 'status' });
          if (s.enabled) {
            await localMCP({ action: 'disable' });
          } else {
            const out = await localMCP({ action: 'enable', tier: card.querySelector('#localMcpTier').value });
            const cfg = card.querySelector('#localMcpConfig');
            cfg.hidden = false;
            cfg.value = JSON.stringify({ mcpServers: { yanban: { type: 'http', url: out.url, headers: { Authorization: 'Bearer ' + out.token } } } });
            cfg.select();
          }
          await renderLocalMCP(card);
        }
      } catch (e) {
        note.textContent = String(e && e.message || e);
      }
    });
    card.querySelector('#localMcpTier').addEventListener('change', async (event) => {
      try { await localMCP({ action: 'tier', tier: event.target.value }); await renderLocalMCP(card); } catch (e) { /* note shows on next render */ }
    });
  }
  new MutationObserver(inject).observe(document.documentElement, { childList: true, subtree: true });
  inject();
})();
