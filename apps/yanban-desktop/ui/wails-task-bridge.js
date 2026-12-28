// task16/17/21 命令桥（Go/Wails）：英文界面/链接打开/专家技能推荐/
// 首页推荐/记忆整理/可靠性续跑/记忆召回/token 明细靠本桥把它们
// 调用的命令逐个映射到现有 Go /migration 真后端或本机真实数据
// 计算；后端确实没有的能力（操控模式/流式状态等）如实抛错或标未接通，
// 不编造成功状态。task18 不整包启用（会覆盖智能体页 ECC 卡、
// 与 voice-bridge 重复绑语音）；其 Wails 等价件见报告。
(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const prevInvoke = window.__yanbanInvoke;
  const store = {
    get(k, d) { try { const v = localStorage.getItem('yanban-' + k); return v ? JSON.parse(v) : d; } catch { return d; } },
    set(k, v) { try { localStorage.setItem('yanban-' + k, JSON.stringify(v)); } catch {} },
  };

  async function req(path, body) {
    let r;
    try {
      r = await fetch(path, body === undefined ? { cache: 'no-store' } : {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body), cache: 'no-store',
      });
    } catch (e) {
      throw new Error('连不上研伴桌面核心，请确认应用正在运行后重试');
    }
    const text = await r.text().catch(() => '');
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = {}; }
    if (!r.ok) {
      const msg = (data && (data.error || data.message)) || (text && !text.trim().startsWith('<') ? text.trim().slice(0, 300) : '');
      throw new Error(msg || ('请求失败（HTTP ' + r.status + '）'));
    }
    if (data && data.ok === false && data.error) throw new Error(String(data.error));
    if (data && (data.pending_authorization || data.status === 'waiting_approval')) {
      throw new Error('该操作需要授权/审批，尚未执行完成' + (data.next_step ? '：' + data.next_step : ''));
    }
    return data;
  }
  const eco = (action, args) => req('/migration/ecosystem', Object.assign({ action }, args || {}));
  const chat = (action, args) => req('/migration/chat', Object.assign({ action }, args || {}));
  const prefs = () => req('/migration/preferences');
  async function prefsPut(patch) {
    const r = await fetch('/migration/preferences', {
      method: 'PUT', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch), cache: 'no-store',
    });
    const text = await r.text().catch(() => '');
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = {}; }
    if (!r.ok || (data && data.ok === false)) {
      throw new Error((data && (data.error || data.message)) || ('保存设置失败（HTTP ' + r.status + '）'));
    }
    return data;
  }
  const memoryList = async () => {
    const raw = await req('/migration/memory', { action: 'list' });
    const list = Array.isArray(raw) ? raw : (raw && (raw.memories || raw.items || raw.records)) || [];
    return list.map((m) => (typeof m === 'string'
      ? { id: m, content: m, from: '', at: '' }
      : { id: m.id, content: String(m.content ?? m.text ?? ''), from: m.from || '', at: m.at || '' }))
      .filter((m) => m.content.trim());
  };

  /* ---------- 纯计算（可测）：推荐打分 / 整理计划 / 用量明细 / token 估算 ---------- */

  // 中文按字、拉丁按词切分做关键词重叠打分；只用目录里真实存在的
  // 专家/技能，没命中就返回空，不硬凑推荐。
  function tokensOf(text) {
    const s = String(text || '').toLowerCase();
    const out = new Set();
    for (const w of s.match(/[a-z0-9][a-z0-9_-]{1,}/g) || []) out.add(w);
    const han = s.replace(/[^一-鿿]/g, '');
    for (let i = 0; i + 1 < han.length; i += 1) out.add(han.slice(i, i + 2));
    return out;
  }
  function scoreRecommendations(prompt, experts, skills, limit) {
    const want = tokensOf(prompt);
    if (!want.size) return [];
    const score = (fields) => {
      const have = tokensOf(fields.join(' '));
      let n = 0;
      for (const t of want) if (have.has(t)) n += 1;
      return n;
    };
    const items = [];
    for (const e of experts || []) {
      const n = score([e.name, e.description, e.department, (e.tags || []).join(' ')]);
      if (n > 0) items.push({ kind: 'expert', id: e.id, name: e.name, subtitle: e.department || '专家', description: e.description || '', emoji: (e.name || '专').slice(0, 1), score: n + (e.pinned ? 0.5 : 0) });
    }
    for (const s of skills || []) {
      if (s.enabled === false) continue;
      const n = score([s.name, s.id, s.description]);
      if (n > 0) items.push({ kind: 'skill', id: s.id, name: s.name || s.id, subtitle: '技能', description: s.description || '', emoji: (s.name || s.id || '技').slice(0, 1), score: n });
    }
    return items.sort((a, b) => b.score - a.score).slice(0, limit || 4)
      .map(({ score: _score, ...rest }) => rest);
  }

  // 记忆整理计划：只合并归一化后完全相同的条目（保留第一条），
  // 不做语义合并猜测，避免误删不同事实。
  function tidyPlan(memories) {
    const seen = new Map();
    const duplicates = [];
    for (const m of memories || []) {
      const key = String(m.content || '').replace(/\s+/g, ' ').trim().toLowerCase();
      if (!key) continue;
      if (seen.has(key)) duplicates.push(m);
      else seen.set(key, m);
    }
    return { total: (memories || []).length, duplicates };
  }

  // 首页个性化推荐：从真实对话标题生成「继续推进」，没有对话就空。
  function homePersonalItems(conversations) {
    return (conversations || [])
      .map((c) => String((c && c.title) || '').trim())
      .filter((t) => t && t !== 'New conversation')
      .slice(0, 4)
      .map((title) => ({
        kind: 'continue', title,
        prompt: '继续推进「' + title.slice(0, 40) + '」：先回顾上次的结论和未完成项，再给出下一步并开始执行',
      }));
  }

  // token 粗估：中文约 1 字 1 token、拉丁约 4 字符 1 token。
  // 只作上下文环估算并在界面标注「估算」，不冒充上游回报。
  function estimateTokens(text) {
    const s = String(text || '');
    const han = (s.match(/[一-鿿぀-ヿ가-힯]/g) || []).length;
    const rest = s.length - han;
    return han + Math.ceil(rest / 4);
  }

  // token 明细：从用量账本事件聚合每模型/每任务/每智能体。
  // 缓存/推理/首字延迟账本没有记录，一律 null（界面标未报告）。
  function usageDetailFromEvents(events, range, nowMs) {
    const now = nowMs || Date.now();
    const startOfDay = new Date(now); startOfDay.setHours(0, 0, 0, 0);
    const from = range === 'today' ? startOfDay.getTime()
      : range === '24h' ? now - 86400000
      : range === '7d' ? now - 7 * 86400000
      : range === '30d' ? now - 30 * 86400000 : 0;
    const rows = (events || []).filter((e) => e && Number(e.at_ms || 0) >= from);
    const bucket = () => ({
      requests: 0, input_tokens: 0, output_tokens: 0, total_tokens: 0,
      cache_read_tokens: null, cache_write_tokens: null,
      reasoning_tokens: null, avg_first_token_ms: null, failed: 0,
    });
    const add = (map, key, extra, e) => {
      const b = map.get(key) || Object.assign(bucket(), extra);
      b.requests += 1;
      b.input_tokens += Number(e.input_tokens || 0);
      b.output_tokens += Number(e.output_tokens || 0);
      b.total_tokens = b.input_tokens + b.output_tokens;
      if (e.success === false) b.failed += 1;
      map.set(key, b);
    };
    const byModel = new Map(); const byTask = new Map(); const byAgent = new Map();
    for (const e of rows) {
      add(byModel, (e.channel || '') + '|' + (e.model || '未标注'),
        { channel_id: e.channel || '未标注通道', model: e.model || '未标注' }, e);
      if (e.task) add(byTask, e.task, { task_key: e.task }, e);
      if (e.agent) add(byAgent, e.agent, { key: e.agent, model: e.model || '' }, e);
    }
    const sorted = (map) => [...map.values()].sort((a, b) => b.total_tokens - a.total_tokens);
    const total = rows.reduce((acc, e) => {
      acc.requests += 1;
      acc.input_tokens += Number(e.input_tokens || 0);
      acc.output_tokens += Number(e.output_tokens || 0);
      return acc;
    }, { requests: 0, input_tokens: 0, output_tokens: 0 });
    return {
      range: range || 'today',
      requests: total.requests,
      input_tokens: total.input_tokens,
      output_tokens: total.output_tokens,
      total_tokens: total.input_tokens + total.output_tokens,
      cache_read_tokens: null, cache_write_tokens: null, reasoning_tokens: null,
      by_model: sorted(byModel), by_task: sorted(byTask), by_subtask: sorted(byAgent),
      source: '本机用量账本真实事件聚合（最近 1000 条内）；缓存/推理/首字延迟账本未记录，标未报告',
    };
  }

  /* ---------- 看门狗：发送开始/结束由 index 派发 DOM 事件 ---------- */
  const running = new Map(); // convId -> {startedAt, title, warned}
  window.addEventListener('yanban:task-start', (e) => {
    const d = (e && e.detail) || {};
    running.set(String(d.convId || d.title || 'current'), { startedAt: Date.now(), title: d.title || '', warned: false });
  });
  window.addEventListener('yanban:task-done', (e) => {
    const d = (e && e.detail) || {};
    running.delete(String(d.convId || d.title || 'current'));
    running.delete('current');
  });

  /* ---------- 命令实现 ---------- */
  // 本地预测模型真后端（Go wails_local_model*.go）：状态/下载/取消/删除/
  // 档位/引擎均走 /migration/local-model，进度由 listen 轮询真实状态合成。
  const localModel = (action, args) => req('/migration/local-model', Object.assign({ action }, args || {}));

  async function openSystemBrowser(url) {
    // Go 后端没有系统浏览器打开端点；window.open 在 Wails WebView
    // 里的实际落点未真机验证。被拦截（返回 null）就如实报错，
    // 不假装已打开。真机验收时须确认这一项。
    const win = window.open(url, '_blank', 'noopener,noreferrer');
    if (!win) throw new Error('系统浏览器打开未接通（被 WebView 拦截），链接未打开；可在设置里把链接打开方式改成「应用内打开」');
    return { action: 'browser', url };
  }

  const commands = {
    session_state: async () => ({
      current_task_id: window.__yanbanConvId || null,
      tasks: [...running.entries()].map(([key, run]) => ({
        id: window.__yanbanConvId || key,
        state: 'running', title: run.title || '',
      })),
      messages: [],
    }),
    // 发送队列「立即发送」：真停当前对话流（Go chat stop 按会话取消），
    // 已结束则视为已取消、继续发送，不报错卡住。
    cancel_task: async (args) => {
      const id = String((args && (args.taskId || args.task_id)) || window.__yanbanConvId || '');
      if (!id) return { ok: true, already_done: true };
      try {
        await chat('stop', { id });
        return { ok: true, stopped: true };
      } catch (error) {
        if (/no active response/i.test(String(error && error.message || error))) {
          return { ok: true, already_done: true };
        }
        throw error;
      }
    },
    preferences_get: () => prefs(),

    /* task16 B04 链接打开 */
    link_open: async (args) => {
      const url = String(args.url || '');
      if (!/^https?:\/\//i.test(url)) throw new Error('只打开 http/https 链接：' + url.slice(0, 80));
      const p = await prefs().catch(() => ({}));
      const mode = p.link_open || 'smart';
      if (mode === 'in_app' || mode === 'smart') return { action: 'inapp', url };
      if (mode === 'ask') return { action: 'ask', url };
      return openSystemBrowser(url);
    },
    link_open_browser: (args) => openSystemBrowser(String(args.url || '')),

    /* task16 B05 文件关联：偏好保存后 Go 写 HKCU Classes 真关联；
       双击文件启动的路径经 startup_files 取回，内容经 file_open_chat
       读作附件（类型/大小上限与附件一致）。 */
    file_assoc_status: async () => {
      const p = await prefs().catch(() => ({}));
      return { ok: true, mode: p.file_open || 'one_type' };
    },
    file_assoc_set: async (args) => prefsPut({ file_open: String(args.mode || args.value || 'one_type') }),
    file_assoc_open_chat: async (args) => req('/migration/platform-settings', { action: 'file_open_chat', path: String(args.path || '') }),
    notification_open_system_settings: async () => req('/migration/platform-settings', { action: 'open_notification_settings' }),
    startup_open_files_command: async () => {
      const r = await req('/migration/platform-settings', { action: 'startup_files' });
      return (r && r.paths) || [];
    },

    /* task16 B11 专家/技能推荐（本机目录真实打分） */
    recommend_for_prompt: async (args) => ({
      items: scoreRecommendations(args.prompt, window.__YANBAN_EXPERTS__, window.__YANBAN_SKILLS__, 4),
    }),
    recommendation_apply: async (args) => {
      const pool = args.kind === 'expert' ? window.__YANBAN_EXPERTS__ : window.__YANBAN_SKILLS__;
      const hit = (pool || []).find((x) => x.id === args.id);
      if (!hit) throw new Error('推荐项已不在目录中，未选择');
      return { ok: true, kind: args.kind, id: args.id, name: hit.name || hit.id };
    },
    skill_update_check: async () => {
      const r = await eco('update_all_skills', {});
      const rows = (r && (r.results || r.rows)) || [];
      if (window.__reloadSkillLibrary) window.__reloadSkillLibrary();
      return rows;
    },

    /* task16 B33/B34 数据管理 */
    history_clear: async (args) => {
      if (String(args.confirm || '') !== '清除') throw new Error('未输入「清除」，已取消');
      const backup = await eco('export_user_data', {});
      const backupPath = backup.path || backup.out_path || (backup.manifest && backup.manifest.path) || '';
      const all = await chat('list');
      let removed = 0;
      const failed = [];
      for (const c of all || []) {
        try { await chat('delete', { id: c.id }); removed += 1; }
        catch (e) { failed.push((c.title || c.id) + '：' + String(e && e.message || e)); }
      }
      window.__yanbanConvId = null;
      if (failed.length) {
        throw new Error('已清除 ' + removed + ' 个对话，' + failed.length + ' 个删除失败（' +
          failed.slice(0, 3).join('；') + '）。清除前备份：' + (backupPath || '后端未返回路径'));
      }
      return { removed_tasks: removed, backup_path: backupPath || '（后端未返回备份路径）' };
    },
    data_export_full: async () => {
      const r = await eco('export_user_data', {});
      const path = r.path || r.out_path || (r.manifest && r.manifest.path) || '';
      if (!path) throw new Error('导出完成但后端未返回路径');
      return path;
    },
    data_export_full_dialog: async (args) => {
      // 自选保存位置：填完整路径后真导出到该路径（后端 out_path）。
      const name = String((args && args.defaultFileName) || '研伴备份.zip');
      if (typeof window.showModal !== 'function') {
        throw new Error('自选位置输入框未就绪；可先用默认位置导出，再移动备份文件');
      }
      const answer = await window.showModal({
        title: '导出到自选位置',
        text: '填写备份压缩包的完整保存路径（.zip 结尾），例如 D:\\备份\\' + name,
        input: true, placeholder: 'D:\\备份\\' + name, okText: '导出到这里',
      });
      if (answer === null || answer === undefined || !String(answer).trim()) {
        throw new Error('未选择保存位置，已取消导出');
      }
      const outPath = String(answer).trim();
      if (!/\.zip$/i.test(outPath)) throw new Error('保存路径须以 .zip 结尾：' + outPath);
      const r = await eco('export_user_data', { out_path: outPath });
      return r.path || r.out_path || (r.manifest && r.manifest.path) || outPath;
    },
    data_import_validate: async (args) => eco('validate_user_backup', { path: String(args.path || '') }),
    data_import_restore: async (args) => eco('restore_user_backup', { path: String(args.path || '') }),
    data_import_preview_bytes: async (args) => eco('validate_user_backup_bytes', { name: String(args.name || ''), base64: String(args.base64 || '') }),
    data_import_apply: async (args) => eco('restore_user_backup_bytes', { name: String(args.name || ''), base64: String(args.base64 || '') }),

    /* task17 B19 记忆整理（精确重复合并 + 本机报告） */
    memory_tidy_latest: async () => {
      const reports = store.get('memory-tidy-reports', []);
      return reports[0] || null;
    },
    memory_tidy_reports: async (args) => store.get('memory-tidy-reports', []).slice(0, Number(args.limit) || 10),
    memory_tidy_run: async () => {
      const memories = await memoryList();
      const plan = tidyPlan(memories);
      let removed = 0;
      for (const dup of plan.duplicates) {
        await req('/migration/memory', { action: 'delete', id: dup.id });
        removed += 1;
      }
      const report = {
        at_ms: Date.now(), status: 'done', added: 0, merged: removed, removed,
        summary: '检查 ' + plan.total + ' 条共享记忆，合并精确重复 ' + removed + ' 条，保留 ' + (plan.total - removed) + ' 条。语义相近但不完全相同的条目未自动合并。',
      };
      const reports = [report, ...store.get('memory-tidy-reports', [])].slice(0, 20);
      store.set('memory-tidy-reports', reports);
      return report;
    },

    /* task17 B20 首页推荐（真实对话标题） */
    home_recommendations: async () => {
      const p = await prefs().catch(() => ({}));
      if (p.pers_home_recommend === false) return { enabled: false, items: [] };
      const all = await chat('list').catch(() => []);
      return { enabled: true, items: homePersonalItems(all) };
    },

    /* task17 B22 本地预测模型：真后端（下载/引擎/推理生命周期） */
    local_model_status: async () => localModel('local_model_status'),
    local_model_download: async (args) => localModel('local_model_download', { tier: args.tier }),
    local_model_cancel: async () => localModel('local_model_cancel'),
    local_model_delete: async (args) => localModel('local_model_delete', { tier: args.tier }),
    local_model_set_tier: async (args) => localModel('local_model_set_tier', { tier: args.tier, deleteOld: !!args.deleteOld }),
    local_engine_download: async () => localModel('local_engine_download'),
    local_engine_cancel: async () => localModel('local_engine_cancel'),
    /* task17 B21 续写生成：真后端（本地模型 predict + prompt 组装/
       清洗/忽略抑制，wails_rustgo_follow.go）；模型未就绪后端如实
       返回 available=false + reason，不伪造建议。 */
    follow_recommend_generate: async (args) => eco('follow_recommend_generate', {
      task_id: String((args && (args.taskId ?? args.task_id)) || ''),
    }),
    follow_recommend_feedback: async (args) => {
      const r = await eco('follow_recommend_feedback', {
        task_id: 0, suggestion: String((args && args.suggestion) || ''),
        adopted: !!(args && args.adopted), tier: '',
      });
      return (r && r.stats) || r;
    },

    /* task21 可靠性：中断对话扫描 + 续跑 + 看门狗 */
    list_cache_warm: async () => {
      const [experts, skills, connectors] = await Promise.all([
        req('/migration/experts', { action: 'list' }).catch(() => null),
        eco('skill_library', {}).catch(() => null),
        req('/migration/connectors', { action: 'list' }).catch(() => null),
      ]);
      if (experts && Array.isArray(experts.experts)) window.__YANBAN_EXPERTS__ = experts.experts;
      const installed = skills && (skills.installed || skills.skills);
      if (Array.isArray(installed)) window.__YANBAN_SKILLS__ = installed;
      if (window.__refreshPlusMenus) window.__refreshPlusMenus();
      return {
        warmed_at_ms: Date.now(),
        experts: experts && experts.experts ? experts.experts.length : 0,
        skills: Array.isArray(installed) ? installed.length : 0,
        connectors: connectors && connectors.connectors ? connectors.connectors.length : 0,
      };
    },
    reliability_status: async () => {
      const all = await chat('list').catch(() => []);
      const interrupted = [];
      // list 不带 partial 标记，只能逐条 get；对话上限 80 条，分批并行。
      const ids = (all || []).map((c) => c.id).filter(Boolean);
      for (let i = 0; i < ids.length; i += 10) {
        const batch = await Promise.all(ids.slice(i, i + 10).map((id) =>
          chat('get', { id }).catch(() => null)));
        for (const conv of batch) {
          if (!conv || !conv.partial) continue;
          for (const [idx, state] of Object.entries(conv.partial)) {
            if (state === 'interrupted') {
              interrupted.push({
                task_key: conv.id, title: conv.title || '',
                step_index: Number(idx), step_name: '回复中断',
              });
            }
          }
        }
      }
      return { interrupted, checked_at_ms: Date.now() };
    },
    checkpoint_resume: async (args) => {
      const conv = await chat('get', { id: String(args.taskKey || '') });
      if (!conv) throw new Error('中断的对话不存在，可能已被删除');
      if (typeof window.openRecent !== 'function') throw new Error('对话界面未就绪，无法续跑');
      window.__yanbanOpenConvId = conv.id; // 同名对话按 ID 打开，不靠标题猜
      window.openRecent(conv.title);
      const deadline = Date.now() + 6000;
      while (window.__yanbanConvId !== conv.id && Date.now() < deadline) {
        await new Promise((resolve) => setTimeout(resolve, 150));
      }
      window.__yanbanOpenConvId = null;
      if (window.__yanbanConvId !== conv.id) throw new Error('对话还没打开完成，请打开该对话后手动发送「继续」');
      const ok = await window.sendMessage('请继续上次中断的回复：从中断处接着完成，不要重复已经完成的部分；如果上次其实已完成，直接给出结论。');
      if (!ok) throw new Error('续跑消息没有发出去（模型未接通或发送失败），对话已打开，可手动重发');
      return { ok: true, task_key: conv.id };
    },
    watchdog_check: async () => {
      const triggered = [];
      for (const [key, run] of running) {
        const waited = Date.now() - run.startedAt;
        if (waited > 120000 && !run.warned) {
          run.warned = true;
          triggered.push({
            task_key: key,
            note: '「' + (run.title || '当前任务') + '」已运行 ' + Math.round(waited / 1000) + ' 秒还没结束，可能卡在模型或工具调用上；可以等它完成，或停止后重发。',
          });
        }
      }
      return { triggered };
    },

    /* task21 记忆召回可见：Go 版每轮注入前 80 条共享记忆，无相关性召回 */
    memory_recall: async (args) => {
      const memories = (await memoryList()).slice(0, 80);
      const query = String(args.query || '');
      const want = tokensOf(query);
      const hits = memories.map((m) => {
        let hitsCount = 0;
        if (want.size) {
          const have = tokensOf(m.content);
          for (const t of want) if (have.has(t)) hitsCount += 1;
        }
        return {
          memory: {
            id: m.id, content: m.content,
            layer_label: '共享记忆 · 每轮注入',
            source: m.from || '本机',
            updated_at_ms: m.at ? Date.parse(m.at) || 0 : 0,
          },
          reason: query
            ? (hitsCount ? '与问题关键词重合 ' + hitsCount + ' 处；每轮对话都会注入' : '每轮对话都会注入（与问题无关键词重合）')
            : '每轮对话都会注入（Go 版不做相关性筛选）',
          _score: hitsCount,
        };
      }).sort((a, b) => b._score - a._score)
        .slice(0, Number(args.limit) || 8)
        .map(({ _score, ...rest }) => rest);
      return hits;
    },
    memory_layered_delete: async (args) => req('/migration/memory', { action: 'delete', id: Number(args.id) }),

    /* task21 token 明细 */
    usage_detail: async (args) => {
      const events = await req('/migration/usage', { action: 'list', limit: 1000 });
      return usageDetailFromEvents(Array.isArray(events) ? events : [], args.range || 'today');
    },

    /* task18 智能体页等价件：电脑操控真状态/授权，模式与流式未接通 */
    agent_control_status: async () => {
      const r = await req('/migration/computer-control', { action: 'state' });
      const st = (r && r.state) || {};
      return {
        enabled: !!st.authorized, authorized: !!st.authorized, phase: st.phase || 'off',
        driver_available: !!st.driver_available, driver_reason: st.driver_reason || '',
        capturing: !!st.capturing, component_version: null, screen_width: null, screen_height: null,
        blocklist_count: ((await prefs().catch(() => ({}))).agent_blocked_apps || []).length,
        paused: !!st.paused, mode: st.mode || 'foreground',
      };
    },
    agent_control_authorize: async (args) => {
      const r = await req('/migration/computer-control', { action: 'authorize', enabled: !!args.enabled });
      return (r && r.state) || r;
    },
    agent_control_set_mode: async (args) => {
      const r = await req('/migration/computer-control', { action: 'set_mode', mode: String((args && args.mode) || '') });
      return (r && r.state) || r;
    },
    control_blocklist_list: async () => {
      const p = await prefs().catch(() => ({}));
      return (p.agent_blocked_apps || []).map((name, i) => ({ id: i + 1, app_name: name, exe_path: '' }));
    },
    control_blocklist_add: async (args) => {
      const p = await prefs();
      const list = p.agent_blocked_apps || [];
      const name = String(args.appName || '').trim();
      if (name && !list.some((x) => x.toLowerCase() === name.toLowerCase())) list.push(name);
      await prefsPut({ agent_blocked_apps: list });
      return { ok: true, enforced: true, note: '已保存到禁止列表；电脑操控截屏/操作前核对前台应用并拒绝命中项' };
    },
    control_blocklist_remove: async (args) => {
      const p = await prefs();
      const list = (p.agent_blocked_apps || []).filter((_, i) => i + 1 !== Number(args.id));
      await prefsPut({ agent_blocked_apps: list });
      return { ok: true };
    },
    control_stream_status: async () => req('/migration/computer-control', { action: 'stream_status' }),
    control_windows: async () => {
      const r = await req('/migration/computer-control', { action: 'windows' });
      return (r && r.windows) || [];
    },
    control_pick_exe: async () => {
      // 无原生文件选择对话框桥：从运行窗口里选，或手动填应用名称。
      const r = await req('/migration/computer-control', { action: 'windows' }).catch(() => null);
      const windows = (r && r.windows) || [];
      if (!windows.length) throw new Error('没有可选择的运行窗口；请手动填写应用名称添加到禁止列表');
      return windows;
    },
    control_pause: async () => {
      const r = await req('/migration/computer-control', { action: 'pause' });
      return (r && r.state) || r;
    },
    control_resume: async () => {
      const r = await req('/migration/computer-control', { action: 'resume' });
      return (r && r.state) || r;
    },
    agent_search_scope: async () => {
      const data = await req('/migration/connectors', { action: 'list' }).catch(() => null);
      const connected = ((data && data.connectors) || [])
        .filter((c) => c.enabled && c.authorized).map((c) => c.name);
      return {
        scope: '本地知识库、资料库、产物、专家与技能（统一搜索）',
        connected,
        privacy: '本地索引只保存在本机、不出本机；连接器内容按该连接器的授权范围访问。',
        skipped_rule: '未连接的来源会被跳过并标注原因。',
      };
    },
    context_detail: async (args) => {
      const convId = String(args.taskId || window.__yanbanConvId || '');
      let conversationTokens = 0;
      if (convId) {
        const conv = await chat('get', { id: convId }).catch(() => null);
        if (conv) conversationTokens = (conv.messages || [])
          .reduce((n, m) => n + estimateTokens(m.content) + 4, 0);
      }
      const memories = await memoryList().catch(() => []);
      const systemTokens = memories.slice(0, 80)
        .reduce((n, m) => n + estimateTokens(m.content), 0);
      let windowTokens = 0;
      try {
        const magpie = await req('/migration/magpie');
        const models = (magpie && (magpie.models || magpie.items)) || [];
        const current = String((window.state && (window.state.modelId || window.state.model)) || '');
        const hit = models.find((m) => m && (m.id === current || m.name === current ||
          ('magpie:' + m.id) === current));
        if (hit && hit.context_window) windowTokens = Number(hit.context_window);
      } catch (e) { /* 窗口未知就如实 0 */ }
      return {
        total_tokens: conversationTokens + systemTokens,
        window_tokens: windowTokens,
        system_tokens: systemTokens, tools_tokens: null,
        conversation_tokens: conversationTokens,
        connectors_tokens: null, skills_tokens: null,
        compacted_count: null, estimated: true,
      };
    },
  };

  async function invoke(cmd, args) {
    const fn = commands[cmd];
    if (fn) return fn(args || {});
    if (prevInvoke) return prevInvoke(cmd, args || {});
    throw new Error('「' + cmd + '」尚未迁移到 Go 版');
  }
  window.__yanbanInvoke = invoke;

  // 事件等价层：有真实来源的才转发，没有的返回空订阅
  // （不伪造事件）。来源：系统主题 matchMedia、index 派发的
  // yanban:task-done / yanban:prefs-changed。
  function listen(name, cb) {
    if (name === 'yanban://theme/changed' && window.matchMedia) {
      const mq = window.matchMedia('(prefers-color-scheme: dark)');
      const handler = (e) => cb({ payload: { dark: !!e.matches } });
      if (mq.addEventListener) mq.addEventListener('change', handler);
      return Promise.resolve(() => { if (mq.removeEventListener) mq.removeEventListener('change', handler); });
    }
    if (name === 'yanban://task/state') {
      const handler = (e) => cb({ payload: { state: 'done', task_id: (e.detail || {}).convId || null } });
      window.addEventListener('yanban:task-done', handler);
      return Promise.resolve(() => window.removeEventListener('yanban:task-done', handler));
    }
    if (name === 'yanban://local-model/progress') {
      // 轮询真实状态合成进度事件：忙时 800ms、闲时 5s；只在状态/百分比
      // 变化时派发，payload 形状与 Rust LocalModelProgress 一致。
      let stopped = false;
      let timer = null;
      let lastKey = '';
      const poll = async () => {
        if (stopped) return;
        let busy = false;
        try {
          const st = await localModel('local_model_status');
          const events = [
            { target: 'model', tier: st.tier, state: st.state, percent: st.percent,
              received_bytes: st.downloaded_bytes, total_bytes: st.total_bytes, error: st.error || '' },
            { target: 'engine', tier: 'engine',
              state: st.engine_state === 'installed' ? 'downloaded' : st.engine_state,
              percent: st.engine_percent, received_bytes: st.engine_downloaded_bytes,
              total_bytes: st.engine_total_bytes, error: st.engine_error || '' },
          ];
          busy = ['downloading', 'verifying'].includes(st.state) ||
            ['downloading', 'verifying', 'extracting'].includes(st.engine_state);
          for (const payload of events) {
            const key = [payload.target, payload.state, payload.percent, payload.error].join('|');
            if (!lastKey.includes(key)) cb({ payload });
          }
          lastKey = events.map((e) => [e.target, e.state, e.percent, e.error].join('|')).join(';');
        } catch (e) { /* 状态读取失败不伪造进度，下一轮再试 */ }
        if (!stopped) timer = setTimeout(poll, busy ? 800 : 5000);
      };
      timer = setTimeout(poll, 800);
      return Promise.resolve(() => { stopped = true; if (timer) clearTimeout(timer); });
    }
    if (name === 'yanban://preferences/changed') {
      const handler = () => cb({ payload: {} });
      window.addEventListener('yanban:prefs-changed', handler);
      return Promise.resolve(() => window.removeEventListener('yanban:prefs-changed', handler));
    }
    return Promise.resolve(() => {});
  }

  window.__yanbanTaskBridge = {
    invoke, listen,
    _test: { scoreRecommendations, tidyPlan, homePersonalItems, estimateTokens, usageDetailFromEvents, tokensOf },
  };
})();
