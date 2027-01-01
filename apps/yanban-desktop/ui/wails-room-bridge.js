// Wails bridge for the assistant pages in index.html.
//
// The reference UI talks to the backend through invokeAsst(cmd). This
// Collaboration scheduling mechanisms (@ tags, default-to-last-speaker,
// relay cap, [PASS], reply routing, stop/resume) are adapted from
// Lenka0605/ClawChat under PolyForm Noncommercial License 1.0.0
// (https://github.com/Lenka0605/ClawChat); see THIRD_PARTY_NOTICES.md.
// Required Notice: Copyright (c) 2026 Lenka0605 (https://github.com/Lenka0605/ClawChat)
// Upstream version: tag win-v1.1.1 (commit ef55a4c83c4fbd71cb3c6477f923a3abcb5e7855)
// bridge implements those commands against the real Go endpoints
// (/migration/room-pair, /migration/collaboration, /migration/room-task,
// /migration/cli). Commands that are not migrated yet reject with an
// honest message instead of pretending to work.
(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const AGENTS = [
    { id: 'muse', name: 'Muse' },
    { id: 'dot', name: 'Dot' },
    { id: 'xiaodou', name: '小豆' },
    { id: 'custom', name: '自定义助理' },
  ];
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
    const displayName = (v) => {
      const raw = String(v == null ? '' : v);
      if (!raw) return '';
      if (raw === 'Owner' || raw === 'owner' || raw === 'desktop-owner') return '主人';
      return nameByID.get(raw) || raw;
    };
    const displayList = (arr) => (Array.isArray(arr) ? arr : []).map(displayName).filter(Boolean);
    // 后端 wire 的 to 可能是「Owner、小豆」这类拼接标签，逐段映射主人/成员显示名。
    const displayTo = (v) => {
      const raw = String(v == null ? '' : v);
      if (!raw) return '';
      return raw.split('、').map(displayName).filter(Boolean).join('、');
    };
    // 后端内部协议事件（[PASS] / wake 提示等）不进入聊天气泡，避免噪声泄漏到界面。
    const rawMessages = (data.messages || []).filter((m) => m && !m.hidden && m.kind !== 'pass' && m.kind !== 'wake');
    const bySeq = new Map(rawMessages.map((m) => [m.id != null ? m.id : m.seq, m]));
    const messages = rawMessages.map((m) => {
      const src = m.reply_to ? bySeq.get(m.reply_to) : null;
      const quoteFrom = m.quote_from || (src ? src.from : '');
      const quoteText = m.quote_text || (src ? src.text : '');
      const fromName = displayName(m.from || m.from_id || m.sender || m.name);
      return {
        id: m.id,
        from: fromName,
        to: displayTo(m.to || ''),
        ts_ms: Number(m.ts_ms != null ? m.ts_ms : (m.time || 0)) || 0,
        text: m.text || '',
        recipients: displayList(m.recipients),
        pending: displayList(m.pending),
        mentions: displayList(m.mentions),
        mode: m.mode || '',
        reply_to: m.reply_to || 0,
        ref_seq: m.ref_seq || 0,
        kind: m.kind || '',
        edited: !!m.edited,
        merged_into: m.merged_into || 0,
        relay_round: m.relay_round || 0,
        process: m.process || null,
        result: !!m.result,
        approval: m.approval || null,
        quote_from: displayName(quoteFrom),
        quote_text: quoteText || '',
      };
    }).reverse(); // UI expects newest first
    const stateMap = { queued: 'waiting', editing: 'running', review: 'review', changes_requested: 'running', approved: 'done', cancelled: 'failed' };
    const tasks = (data.tasks || []).map((t) => ({
      title: t.Title,
      owner: nameByID.get(t.Worker) || t.Worker,
      reviewer: nameByID.get(t.Reviewer) || t.Reviewer,
      status: stateMap[t.State] || t.State,
      wait_reason: t.State === 'queued' ? '等待负责修改的助理领取' : '',
      resources: t.Files || [],
    }));
    return {
      members, bound, messages, tasks,
      progress: data.progress || null,
      approvals: data.approvals || (data.progress && data.progress.approvals) || [],
      sharedMemory: data.shared_memory || [], stopped: !!data.stopped, collab: data.collab || null,
    };
  }

  function assistantList(view) {
    const boundNames = new Set(view.bound.map((m) => m.name.toLowerCase()));
    const memberOf = (name) => view.bound.find((m) => m.name.toLowerCase() === name.toLowerCase());
    const assistants = AGENTS.map((a) => {
      const member = a.id !== 'custom' ? memberOf(a.name) : null;
      const connected = !!member;
      return {
        id: a.id, name: a.name, connected,
        active: connected,
        paused: !!(member && member.paused),
        status: connected ? (member.paused ? '已暂停' : '已连接') : '未连接',
      };
    });
    for (const m of view.bound) {
      if (!AGENTS.some((a) => a.name.toLowerCase() === m.name.toLowerCase())) {
        assistants.push({ id: 'custom-' + m.name, name: m.name, connected: true, active: true, paused: !!m.paused, status: m.paused ? '已暂停' : '已连接' });
      }
    }
    const first = assistants.find((a) => a.connected);
    const gateBtn = document.getElementById('asstGateBtn');
    if (gateBtn) gateBtn.textContent = view.stopped ? '恢复全部助理' : '急停全部助理';
    const gateNote = document.getElementById('asstGateNote');
    if (gateNote && view.stopped) gateNote.textContent = '已急停：全部助理的工具调用已暂停（配对与状态查询不受影响），点「恢复全部助理」继续。';
    return {
      stopped: view.stopped,
      assistants,
      active_id: first ? first.id : null,
      any_connected: !!first,
      collaboration: {
        active: view.bound.length ? view.bound.map((m) => m.name).join('、') : '无',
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
      '连接地址（专属，请勿外传）：' + out.url,
      '接入后等我在研伴界面点「允许连接」，再确认连接成功。',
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
      return {
        members: view.bound.map((m) => m.name),
        memberProfiles: view.bound,
        messages: view.messages,
        tasks: view.tasks,
        progress: view.progress,
        approvals: view.approvals,
        collab: view.collab,
        stopped: view.stopped,
      };
    },
    async collab_approval_decide(args) {
      const approvalId = String((args && args.approval_id) || '');
      const allow = !!(args && args.allow);
      const result = await post('/migration/collaboration', {
        action: 'approval_decide', approval_id: approvalId, allow,
      });
      if (!result || result.ok !== true || (result.approval_id != null && result.approval_id !== approvalId) ||
          (result.allow != null && result.allow !== allow)) {
        throw new Error(result?.message || '未收到有效审批回执，请刷新核对');
      }
      return result;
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
      let targetId = args && args.id;
      if (!targetId) {
        const pending = await pendingMember();
        if (!pending) throw new Error('当前没有等待允许的连接请求，请让助理先调用 pair');
        targetId = pending.id;
      }
      await pair({ action: args && args.allow ? 'allow' : 'deny', id: targetId });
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
      throw new Error('已连接的助理都可以直接布置任务，不需要切换；如需收回某位助理的权限，请撤销它的连接');
    },
    async profile_avatar_data() { return ''; },
    async attachment_add(args) {
      // 真落盘 Go /migration/attachment-add：文本提取正文、图片给
      // 本机路径（发送时带给助理），同内容哈希去重。
      const data = await post('/migration/attachment-add', {
        name: String((args && args.name) || '附件'),
        base64: String((args && args.base64) || ''),
      });
      if (data && data.ok === false) throw new Error(data.error || '附件添加失败');
      return data;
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
      // 后端字段是 login（logged_in/not_logged_in/unknown/not_installed），
      // 之前读不存在的 logged_in 字段导致所有 CLI 永远显示「未登录」。
      return (rows || []).map((r) => {
        const login = r.login || (r.logged_in ? 'logged_in' : 'unknown');
        const installed = !!(r.detected || r.installed);
        return {
          kind: r.id, installed, login, version: r.version || '',
          detail: r.detail || (installed ? (login === 'logged_in' ? '已登录' : '已安装，未登录') : '未检测到'),
        };
      });
    },
    async cli_install(args) { return cliAction('install', args); },
    async cli_login(args) { return cliAction('login', args); },
    async cli_login_status(args) {
      const reply = await fetch('/migration/cli/login/status?id=' + encodeURIComponent((args && args.id) || ''), { cache: 'no-store' });
      const data = await reply.json().catch(() => ({}));
      if (!reply.ok) throw new Error(data.message || '登录状态读取失败');
      return data;
    },
    async cli_login_input(args) { return cliAction('login/input', { kind: args && args.id, text: args && args.text }); },
    async cli_login_cancel(args) { return cliAction('login/cancel', { kind: args && args.id }); },
    async cli_login_open(args) {
      const sid = String((args && (args.session_id || args.id)) || '');
      const reply = await fetch('/migration/cli/login/open', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: sid, session_id: sid, url: (args && args.url) || '' }),
      });
      const data = await reply.json().catch(() => ({}));
      if (!reply.ok || (data && data.ok === false)) throw new Error((data && data.message) || '打开系统浏览器失败');
      return data;
    },
    async magpie_detect() {
      // 与模型页同一口径：真读后端 /migration/magpie（零设置探测本机
      // 网关），可用且有真模型才算检测到，不再写死未检测到。
      const reply = await fetch('/migration/magpie', { cache: 'no-store' });
      if (!reply.ok) throw new Error('Magpie 检测失败');
      const data = await reply.json().catch(() => ({}));
      const models = Array.isArray(data.models) ? data.models : [];
      const found = !!data.available && models.length > 0;
      return {
        found,
        base_url: data.base_url || 'http://127.0.0.1:3425',
        models,
        accounts: data.accounts || [],
        message: found ? '本机运行中 · ' + models.length + ' 个模型可用' : (data.error || data.message || ''),
      };
    },
  };

  async function cliAction(action, args) {
    const reply = await fetch('/migration/cli/' + action, {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: (args && args.kind) || '', text: (args && args.text) || '' }),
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
    if (handler) return handler(args || {});
    // 本桥覆盖了 index.html 的 invokeAsst；插件页的生态命令
    // （skill_create / save_expert / import_expert / install_skill_* /
    // connector_create / expert_team_create 等）后端 /migration/ecosystem
    // 已注册，必须回落真后端，不能误报「尚未迁移」。
    return fetch('/migration/ecosystem', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(Object.assign({ action: cmd }, args || {})),
      cache: 'no-store',
    }).then(async (reply) => {
      const text = await reply.text();
      let data = null;
      try { data = JSON.parse(text); } catch (e) { /* 纯文本错误 */ }
      if (!reply.ok) {
        throw new Error((data && (data.error || data.reason || data.message)) ||
          text.trim() || ('请求失败 HTTP ' + reply.status));
      }
      if (data && data.ok === false && data.error) throw new Error(String(data.error));
      return data;
    });
  };
  document.documentElement.dataset.yanbanRoomBridge = 'ready';
})();

