/* 研伴 v1.1 · 智能体选择页（设计文档 §8.2 / §9.4 / §11.2 / §13.3）
 * 三段渲染：智能体提供方 / 模型通道 / 配对总控。单一事实源 = window.ModelUI.registry()，
 * 写入统一走 ModelUI.setEnabled/setDefault（复用 preferences.js 的串行队列）。
 * 页面不持状态：只按快照派生视图；未知一律原样显示，绝不编造状态。回滚 = 删除本文件并移除引用。 */
(() => {
  const $ = id => document.getElementById(id);
  const invoke = (c, p) => (window.__TAURI__ && window.__TAURI__.core)
    ? window.__TAURI__.core.invoke(c, p)
    : Promise.reject(new Error('桌面核心未连接'));

  /* ---------------- 工具 ---------------- */
  const el = (tag, cls, text) => { const n = document.createElement(tag); if (cls) n.className = cls; if (text !== undefined) n.textContent = text; return n; };
  const clear = node => { while (node && node.firstChild) node.removeChild(node.firstChild); };
  const openSettings = id => { try { if (window.ModelUI && typeof window.ModelUI.openSettings === 'function') { window.ModelUI.openSettings(id); return true; } } catch (_) {} try { if (window.PairingPage && typeof window.PairingPage.open === 'function') window.PairingPage.open(); } catch (_) {} return false; };

  /* ---------------- 图标记号（优先使用 ModelUI 的 LobeHub 品牌图标） ---------------- */
  const paths = { star: 'M12 2l2.8 6.2L22 11l-7.2 2.8L12 21l-2.8-7.2L2 11l7.2-2.8Z', gateway: 'M4 5h16v5H4zM4 14h16v5H4zM8 8h.1M8 17h.1', codex: 'M8 6L2 12l6 6M16 6l6 6-6 6M14 3l-4 18', orbit: 'M20 4C9-1-1 14 5 20S26 10 20 4ZM5 4c-4 5 8 18 14 16M9 9l6 6', spark: 'M12 2v20M2 12h20M5 5l14 14M5 19L19 5', grid: 'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z', cloud: 'M7 18h11a4 4 0 0 0 1-8 7 7 0 0 0-13-1 4.5 4.5 0 0 0 1 9Z', local: 'M3 4h18v13H3zM8 21h8M12 17v4' };
  function iconNode(c) {
    const span = el('span', 'tp-row-icon'); span.setAttribute('aria-hidden', 'true');
    try {
      if (window.ModelUI && typeof window.ModelUI.mark === 'function') {
        const branded = window.ModelUI.mark(c);
        if (branded) { span.append(branded); return span; }
      }
    } catch (_) {}
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    const p = document.createElementNS(svg.namespaceURI, 'path');
    p.setAttribute('d', paths[c && c.icon] || paths.cloud);
    svg.append(p); span.append(svg); return span;
  }

  /* ---------------- 纯函数：状态标签（表 A，复用 preferences.js 既有 labels） ---------------- */
  const labels = { unconfigured: '未配置', available: '可用', unavailable: '不可达', not_installed: '未安装', not_logged_in: '未登录', error: '异常', unsupported: '缺少接缝', platform_blocked: '平台限制', blocked: '阻塞' };
  function statusLabel(status) {
    if (status === undefined || status === null) return '';
    return labels[status] || String(status); // 未知串原样，不猜
  }
  const BLOCKING = ['unsupported', 'platform_blocked', 'blocked'];
  const isBlockingStatus = s => BLOCKING.includes(s);

  /* ---------------- 纯函数：分组（cli → 提供方；其余 → 通道） ---------------- */
  function groupChannels(snapshot) {
    const list = (snapshot && Array.isArray(snapshot.channels)) ? snapshot.channels : [];
    const providers = [], channels = [];
    for (const c of list) { if (!c) continue; if (c.kind === 'cli') providers.push(c); else channels.push(c); }
    return { providers, channels };
  }

  /* ---------------- 纯函数：配对错误分类（§13.3，顺序敏感） ---------------- */
  const ERR = {
    RELAY_UNREACHABLE: { label: '中继不可达', hint: '中继地址不可访问：核对地址与端口、确认中继服务已启动、网络可达。', action: 'refresh' },
    PEER_OFFLINE: { label: '对端离线', hint: '助理未上线或未连到同一中继。保持当前配对码，让助理端重新发起。', action: 'refresh' },
    CODE_EXPIRED: { label: '配对码已失效', hint: '一次性码已过期，重新生成即可（旧码自动作废）。', action: 'begin' },
    CODE_INVALID: { label: '配对码无效或被换绑', hint: '该码已被使用、被换绑或不属于本机。请重新生成。', action: 'begin' },
    CODE_MALFORMED: { label: '配对码格式不正确', hint: '手输漏字符或含空格：完整 24 位，或直接扫码。', action: null },
    LOCAL_PORT_UNAVAILABLE: { label: '本机配对端口不可用', hint: '端口被占用：关闭占用程序，或改用跨设备中继。', action: 'refresh' },
    HOST_BOOTING: { label: '配对服务启动中', hint: '启动后约 1 秒完成监听，稍后重试。', action: 'refresh' },
    CONNECT_TIMEOUT: { label: '连接超时', hint: '确认研伴正在运行；跨设备时确认中继可达。', action: 'refresh' },
    WAIT_TIMEOUT: { label: '等待超时', hint: '请求已下发但结果未回：先查询状态，不要重复下发（可能已执行）。', action: 'refresh' },
    CONSENT_REQUIRED: { label: '助理侧未确认授权', hint: '需在助理端勾选全功能访问并填写助理名称（≤48 字）。', action: null },
    UNBIND_FAILED: { label: '撤销失败', hint: '存储写入失败：重试；持续失败请检查数据目录权限。', action: 'refresh' },
    UNKNOWN: { label: '配对异常', hint: '显示原始错误句（截断 200 字），不做解释性猜测。', action: 'refresh' }
  };
  const ACTION_LABEL = { begin: '重新生成', refresh: '刷新状态', open: '打开配对总控' };
  function errView(code, raw) {
    const base = ERR[code] || ERR.UNKNOWN;
    return { code, label: base.label, hint: base.hint, action: base.action, actionLabel: base.action ? ACTION_LABEL[base.action] : null, raw: raw === undefined ? '' : String(raw).slice(0, 200) };
  }
  function classifyPairingError(message, ctx) {
    const m = String(message || ''); const has = s => m.includes(s);
    ctx = ctx || {};
    if (ctx.pending && typeof ctx.now === 'number' && ctx.now > ctx.pending.expires_ms) return errView('CODE_EXPIRED', m);
    if (ctx.relaySignal === 'unreachable') return errView('RELAY_UNREACHABLE', m);
    if (ctx.relaySignal === 'peer_offline') return errView('PEER_OFFLINE', m);
    if (has('无法连接中继') || has('中继连接已过期') || has('中继监听中断')) return errView('RELAY_UNREACHABLE', m);
    if (has('不在线')) return errView('PEER_OFFLINE', m);
    if (has('端口')) return errView('LOCAL_PORT_UNAVAILABLE', m);
    if (has('启动中')) return errView('HOST_BOOTING', m);
    if (has('连接中断') || has('连接研伴超时')) return errView('CONNECT_TIMEOUT', m);
    if (has('等待研伴超时') || has('操作超时')) return errView('WAIT_TIMEOUT', m);
    if (has('授权') || has('确认')) return errView('CONSENT_REQUIRED', m);
    if (has('24 位配对码')) return errView('CODE_MALFORMED', m);
    if (has('请重新配对') || has('无效绑定')) return errView('CODE_INVALID', m);
    if (has('撤销') || has('配对存储')) return errView('UNBIND_FAILED', m);
    return errView('UNKNOWN', m);
  }

  /* ---------------- 视图状态 ---------------- */
  const SEL_KEY = 'yanban.agents.sel';
  let sel = { provider: null, channel: null };
  try { const raw = sessionStorage.getItem(SEL_KEY); if (raw) { const o = JSON.parse(raw); sel = { provider: (o && o.provider) || null, channel: (o && o.channel) || null }; } } catch (_) {}
  function writeSel() { try { sessionStorage.setItem(SEL_KEY, JSON.stringify(sel)); } catch (_) {} }

  const snap = { registry: null, prefs: null, pairing: null, app: null };
  const ui = { busy: false, version: '', timer: null };
  const rowMaps = { provider: new Map(), channel: new Map() };

  function registry() { try { const r = window.ModelUI && window.ModelUI.registry && window.ModelUI.registry(); return r || snap.registry || { channels: [] }; } catch (_) { return snap.registry || { channels: [] }; } }
  function prefs() { try { const p = window.ModelUI && window.ModelUI.preferences && window.ModelUI.preferences(); return p || snap.prefs || null; } catch (_) { return snap.prefs || null; } }

  function checkedAgo(ms) { if (!ms) return '尚未探测'; const s = Math.max(0, Math.round((Date.now() - ms) / 1000)); return s < 60 ? `已检查 ${s} 秒前` : s < 3600 ? `已检查 ${Math.round(s / 60)} 分钟前` : `已检查 ${Math.round(s / 3600)} 小时前`; }

  function deriveView(c) {
    const p = prefs() || {}; const chPref = (p.channels && p.channels[c.id]) || {};
    const enabled = c.enabled !== undefined ? !!c.enabled : !!chPref.enabled;
    const status = c.status || 'unconfigured';
    const usable = enabled && status === 'available';
    const isDefault = p.default_channel === c.id;
    let executableShown = '自动发现';
    if (c.kind === 'cli' && chPref.executable) { executableShown = String(chPref.executable).split(/[\\/]/).pop() || chPref.executable; }
    return {
      id: c.id, name: c.name || c.id, provider: c.provider || '', kind: c.kind || '', icon: c.icon || 'cloud',
      status, statusLabel: statusLabel(status), enabled, usable, isDefault,
      version: c.version || '', models: Array.isArray(c.models) ? c.models : [],
      detail: c.detail || '', guidance: c.guidance || '', pathSource: c.path_source || '', catalogueSource: c.catalogue_source || '',
      checkedAt: c.checked_at_ms || 0, executableShown
    };
  }

  function setStateMsg(kind, text) { const n = $(kind === 'provider' ? 'agents-provider-state' : 'agents-channel-state'); if (n) n.textContent = text; }

  /* ---------------- 行构建与 patch（keyed 复用） ---------------- */
  function buildRow(key, view) {
    const row = el('div', 'tp-row'); row.dataset.channel = view.id; row.setAttribute('role', 'listitem');
    const main = el('button', 'tp-row-main'); main.type = 'button'; main.setAttribute('aria-expanded', 'false');
    main.setAttribute('aria-controls', key === 'provider' ? 'agents-provider-detail' : 'agents-channel-detail');
    main.append(iconNode(view));
    const text = el('span', 'tp-row-text');
    const title = el('span', 'tp-row-title');
    const name = el('span', 'tp-row-name', view.name);
    const ver = el('code', 'tp-row-version', view.version || '');
    title.append(name); title.append(ver);
    const sub = el('span', 'tp-row-sub');
    const status = el('span', 'provider-status'); status.dataset.status = view.status || 'unknown';
    const dot = el('i', 'status-dot'); dot.setAttribute('aria-hidden', 'true');
    const statusText = el('span', null, view.statusLabel);
    status.append(dot, statusText);
    const count = el('span', 'tp-row-count');
    const dflt = el('span', 'tp-row-default', '· 当前默认');
    sub.append(status, count, dflt);
    text.append(title, sub); main.append(text);
    const sw = el('input', 'tp-switch'); sw.type = 'checkbox'; sw.setAttribute('role', 'switch');
    row.append(main, sw);
    const rec = { id: view.id, row, main, name, ver, status, dot, statusText, count, dflt, sw, view };
    main.addEventListener('click', () => toggleDetail(key, rec.view.id));
    sw.addEventListener('change', () => onToggle(key, rec));
    return rec;
  }

  function patchRow(rec, view, key) {
    rec.view = view;
    rec.name.textContent = view.name;
    rec.ver.textContent = view.version || ''; rec.ver.style.display = view.version ? '' : 'none';
    rec.status.dataset.status = view.status || 'unknown';
    rec.statusText.textContent = !view.enabled ? '已停用' : view.statusLabel;
    rec.count.textContent = '· ' + view.models.length + ' 模型';
    rec.dflt.style.display = view.isDefault ? '' : 'none';
    rec.sw.checked = !!view.enabled;
    rec.sw.disabled = isBlockingStatus(view.status);
    rec.sw.setAttribute('aria-label', '启用 ' + view.name);
    const selected = sel[key] === view.id;
    rec.row.classList.toggle('selected', selected);
    rec.row.classList.toggle('disabled', isBlockingStatus(view.status));
    rec.row.dataset.usable = String(view.usable);
    rec.main.setAttribute('aria-expanded', String(selected));
  }

  function renderBlock(key, list, listEl, detailEl, stateEl) {
    if (!listEl) return;
    const map = rowMaps[key];
    const views = list.map(deriveView);
    if (stateEl) { const usableN = views.filter(v => v.usable).length; stateEl.textContent = views.length ? `共 ${views.length} 项 · ${usableN} 可用` : '未发现通道'; }
    for (const [id, rec] of map) { if (!views.some(v => v.id === id)) { rec.row.remove(); map.delete(id); if (sel[key] === id) { sel[key] = null; writeSel(); } } }
    let empty = listEl.querySelector('.tp-empty');
    if (!empty) { empty = el('div', 'tp-empty'); listEl.append(empty); }
    empty.hidden = views.length > 0;
    empty.textContent = key === 'provider' ? '未发现本机 CLI 提供方（由核心自动发现）' : '尚无模型通道';
    for (const view of views) {
      let rec = map.get(view.id);
      if (!rec) { rec = buildRow(key, view); map.set(view.id, rec); }
      patchRow(rec, view, key);
      listEl.append(rec.row);
    }
    if (key === 'channel') {
      let add = listEl.querySelector('.tp-addrow');
      if (!add) { add = el('button', 'tp-addrow', '＋ 添加自定义通道 →'); add.type = 'button'; add.addEventListener('click', () => openSettings('channels')); }
      listEl.append(add);
    }
    renderDetail(key, views, detailEl);
  }

  function buildDetail(key, view) {
    const frag = document.createDocumentFragment();
    frag.append(el('h3', null, view.name));
    frag.append(el('p', 'tp-detail-state', view.statusLabel + ' · ' + checkedAgo(view.checkedAt)));
    const dl = el('dl', 'tp-meta');
    const add = (k, v) => { dl.append(el('dt', null, k), el('dd', null, v)); };
    if (view.kind === 'cli') { add('可执行文件', view.executableShown || '自动发现'); add('路径来源', view.pathSource || '自动发现'); }
    add('版本', view.version || '未知');
    add('目录来源', view.catalogueSource || '内置目录');
    frag.append(dl);
    if (view.detail) frag.append(el('p', 'tp-detail-guidance', view.detail));
    if (view.guidance) frag.append(el('p', 'tp-detail-guidance', view.guidance));
    if (view.models.length) {
      const ol = el('ol', 'tp-models');
      for (const m of view.models) {
        const li = el('li');
        li.append(el('span', null, m.name || m.id));
        const lv = (m.efforts && m.efforts.length) ? m.efforts.map(e => e.value).join(' / ') : '未提供等级';
        li.append(el('small', null, lv));
        ol.append(li);
      }
      frag.append(ol);
    } else { frag.append(el('p', 'tp-detail-guidance', '尚无模型目录；配置或登录后重新探测即可读取真实等级。')); }
    const actions = el('div', 'tp-detail-actions');
    if (view.usable) { const b = el('button', 'tp-primary', '设为默认'); b.type = 'button'; b.dataset.act = 'default'; b.addEventListener('click', () => onSetDefault(view)); actions.append(b); }
    const cfg = el('button', 'tp-secondary', '前往配置'); cfg.type = 'button'; cfg.addEventListener('click', () => openSettings(view.kind === 'cli' ? 'cli' : 'channels'));
    const re = el('button', 'tp-secondary', '重新探测'); re.type = 'button'; re.addEventListener('click', () => rediscover());
    actions.append(cfg, re);
    frag.append(actions);
    return frag;
  }

  function renderDetail(key, views, detailEl) {
    if (!detailEl) return;
    const id = sel[key];
    const view = id ? views.find(v => v.id === id) : null;
    if (!view) { detailEl.hidden = true; clear(detailEl); return; }
    detailEl.hidden = false; clear(detailEl); detailEl.append(buildDetail(key, view));
  }

  function toggleDetail(key, id) { sel[key] = (sel[key] === id ? null : id); writeSel(); render(true); }

  /* ---------------- 交互：开关 / 设为默认 / 重新探测 ---------------- */
  async function onToggle(key, rec) {
    const want = rec.sw.checked;
    if (ui.busy || isBlockingStatus(rec.view.status)) { rec.sw.checked = !want; return; }
    ui.busy = true;
    try {
      if (!(window.ModelUI && typeof window.ModelUI.setEnabled === 'function')) throw new Error('ModelUI 未就绪');
      await window.ModelUI.setEnabled(rec.view.id, want);
      setStateMsg(key, (want ? '已启用 ' : '已停用 ') + rec.view.name);
    } catch (e) {
      rec.sw.checked = !want; // 回滚 UI 到上一状态
      setStateMsg(key, '保存失败：' + String(e));
    } finally { ui.busy = false; render(true); }
  }

  async function onSetDefault(view) {
    if (!view.usable) return;
    const m = view.models[0];
    if (!m) { setStateMsg(view.kind === 'cli' ? 'provider' : 'channel', '该通道暂无模型可设为默认'); return; }
    const effort = ((m.efforts || []).find(e => e.value === 'persistent') || {}).value || m.default_effort || ((m.efforts || [])[0] && m.efforts[0].value) || null;
    if (ui.busy) return; ui.busy = true;
    try {
      if (!(window.ModelUI && typeof window.ModelUI.setDefault === 'function')) throw new Error('ModelUI 未就绪');
      await window.ModelUI.setDefault(view.id, m.id, effort);
      setStateMsg(view.kind === 'cli' ? 'provider' : 'channel', '已设为默认：' + view.name + ' · ' + (m.name || m.id));
    } catch (e) { setStateMsg(view.kind === 'cli' ? 'provider' : 'channel', '设为默认失败：' + String(e)); }
    finally { ui.busy = false; render(true); }
  }

  async function rediscover() {
    if (ui.busy) return; ui.busy = true;
    setStateMsg('provider', '正在重新探测…'); setStateMsg('channel', '正在重新探测…');
    try {
      if (window.ModelUI && typeof window.ModelUI.discover === 'function') await window.ModelUI.discover();
      else { snap.registry = await invoke('model_registry'); }
      render(true);
    } catch (e) { setStateMsg('provider', '探测失败：' + String(e)); setStateMsg('channel', '探测失败：' + String(e)); }
    finally { ui.busy = false; }
  }

  /* ---------------- 配对总控（表 C） ---------------- */
  function relaySignal() { const p = snap.pairing; return (p && p.relay && p.relay.state) || 'none'; }
  function fmtTime(ms) { if (!ms) return ''; try { return new Date(ms).toLocaleTimeString(); } catch (_) { return ''; } }
  function relayText(sig) { return ({ connecting: '正在连接中继…', ready: '中继已连接', unreachable: '中继不可达', peer_offline: '对端离线' })[sig] || ''; }
  function hideErr(errEl) { if (errEl) { errEl.hidden = true; clear(errEl); } }
  function showErr(errEl, v) {
    if (!errEl || !v) return;
    clear(errEl);
    errEl.append(el('strong', null, v.label), document.createTextNode(v.hint));
    if (v.action) {
      const box = el('div', 'tp-error-action');
      const btn = el('button', 'tp-secondary', v.actionLabel || '重试'); btn.type = 'button';
      btn.addEventListener('click', () => { if (v.action === 'refresh') refreshPairing(); else openSettings('pairing'); });
      box.append(btn); errEl.append(box);
    }
    errEl.hidden = false;
  }

  function renderPairing() {
    const badge = $('agents-pairing-badge'); if (!badge) return;
    const nameEl = $('agents-pair-name'), linkEl = $('agents-pair-link'), hintEl = $('agents-pair-hint'), errEl = $('agents-pair-error');
    const p = snap.pairing;
    if (!p) {
      badge.dataset.state = 'unpaired'; badge.textContent = '未配对';
      nameEl.textContent = '尚未配对'; linkEl.textContent = '无法读取配对状态';
      hintEl.textContent = '请点“刷新状态”重试，或检查配对服务是否已启动。';
      hideErr(errEl); return;
    }
    let state = 'unpaired', name = '尚未配对', link = '每台研伴可绑定一位助理', hint = '「Muse 等总控需先配对才能调用研伴接口」';
    const b = p.bound, i = p.pending, sig = relaySignal();
    if (i) {
      const remain = Math.max(0, Math.ceil((i.expires_ms - Date.now()) / 1000));
      state = 'pending'; badge.textContent = '配对中'; name = '等待助理确认';
      const where = i.relay ? ('云中继 · ' + i.relay) : '本机直连';
      const extra = relayText(sig);
      link = `剩余 ${remain} 秒 · ${where}${extra ? (' · ' + extra) : ''}`;
      if (sig === 'unreachable') hint = '中继不可达，请核对中继地址与服务';
      else if (sig === 'peer_offline') hint = '对端离线，保持配对码等待助理加入';
      else if (!p.relay && i.relay) { const sec = Math.max(0, Math.ceil((Date.now() - (i.expires_ms - 180000)) / 1000)); hint = '中继已连接，等待助理加入（第 ' + sec + ' 秒）'; }
      else hint = '打开配对总控（查看配对码）';
    } else if (b) {
      const where = b.relay ? ('云中继 · ' + b.relay) : '本机直连';
      if (b.ready) { state = 'paired'; badge.textContent = '已配对 · 在线'; name = '已配对 · ' + b.assistant; link = where + ' · 最近通信 ' + (fmtTime(p.last_seen_ms) || '—'); hint = ''; }
      else { state = 'paired'; badge.textContent = '已配对 · 离线'; name = '已配对 · ' + b.assistant; link = '等待连接 · 最近通信 ' + (fmtTime(p.last_seen_ms) || '—'); hint = '助理未连接：确认助理已启动、或中继可达。'; }
    }
    badge.dataset.state = state; nameEl.textContent = name; linkEl.textContent = link; hintEl.textContent = hint;

    const ctx = { pending: i || null, bound: b || null, relaySignal: sig, now: Date.now() };
    const bad = (i && ctx.now > i.expires_ms) || sig === 'unreachable' || sig === 'peer_offline';
    if (bad) { const msg = (p.relay && p.relay.last_error) || ''; showErr(errEl, classifyPairingError(msg, ctx)); }
    else hideErr(errEl);
  }

  function renderScope() {
    const note = $('agents-scope-note'); if (note) note.textContent = (snap.app && snap.app.project_path) ? snap.app.project_path : '';
    const dev = $('agents-scope-device'); if (dev) dev.title = '暂不支持跨设备设置';
  }

  async function refreshPairing() {
    try { snap.pairing = await invoke('pairing_status'); } catch (_) { snap.pairing = null; }
    try { snap.app = await invoke('app_state'); } catch (_) {}
    renderPairing(); renderScope();
  }

  /* ---------------- 主渲染 ---------------- */
  function computeVersion() { const r = registry(); const p = prefs() || {}; return String(r.checked_at_ms || 0) + ':' + JSON.stringify(p.channels || {}); }
  function render(force) {
    const v = computeVersion();
    if (!force && v === ui.version) return;
    ui.version = v;
    const g = groupChannels(registry());
    renderBlock('provider', g.providers, $('agents-provider-list'), $('agents-provider-detail'), $('agents-provider-state'));
    renderBlock('channel', g.channels, $('agents-channel-list'), $('agents-channel-detail'), $('agents-channel-state'));
    renderPairing(); renderScope();
  }

  /* ---------------- 生命周期 ---------------- */
  function startPolling() {
    stopPolling();
    ui.timer = setInterval(async () => {
      const panel = $('panel-agents');
      if (!panel || !panel.getClientRects().length) { stopPolling(); return; }
      await refreshPairing();
    }, 1000);
  }
  function stopPolling() { if (ui.timer) { clearInterval(ui.timer); ui.timer = null; } }

  async function enter() {
    startPolling();
    render(true); // 先用已知快照渲染骨架（首帧不阻塞 IO）
    setStateMsg('provider', '正在刷新提供方'); setStateMsg('channel', '正在刷新通道');
    try {
      if (window.ModelUI && typeof window.ModelUI.syncRegistry === 'function') await window.ModelUI.syncRegistry();
      else { snap.registry = await invoke('model_registry'); snap.prefs = await invoke('preferences'); }
      render(true);
    } catch (e) { setStateMsg('provider', '刷新失败：' + String(e)); setStateMsg('channel', '刷新失败：' + String(e)); }
    await refreshPairing();
  }
  function leave() { stopPolling(); }

  window.AgentHub = { enter, render, leave, classifyPairingError, groupChannels, statusLabel, pure: { classifyPairingError, groupChannels, statusLabel } };

  /* ---------------- 接线（DOM 已就绪：本脚本在 body 末尾加载） ---------------- */
  const pairOpen = $('agents-pair-open'); if (pairOpen) pairOpen.addEventListener('click', () => { openSettings('pairing'); setTimeout(refreshPairing, 400); });
  const pairRefresh = $('agents-pair-refresh'); if (pairRefresh) pairRefresh.addEventListener('click', () => refreshPairing());
  const addProvider = $('agents-add-provider'); if (addProvider) addProvider.addEventListener('click', () => openSettings('channels'));
  const navAgents = $('nav-agents'); if (navAgents) navAgents.addEventListener('click', () => { enter(); });

  if (window.ModelUI && typeof window.ModelUI.on === 'function') { window.ModelUI.on(() => render(false)); }
  else { document.addEventListener('yanban-registry-updated', () => render(false)); }
})();
