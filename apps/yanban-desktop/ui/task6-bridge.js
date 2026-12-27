// Task 6 settings, memory, data-management and project-page bridge.
// All persistence and enforcement live in Rust; this file only binds the
// existing reference UI to the real Tauri commands.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  const wails = !tauri?.core && window.__yanbanWails;   if (!tauri?.core && !wails) return;
  const invoke = (cmd, args) => wails ? wails.invoke(cmd, args) : tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const status = (message) => { const node = $('#settings-save-status'); if (node) node.textContent = String(message); };

  let prefs = null;
  let saveChain = Promise.resolve();
  let realProjects = [];
  let taskSnapshot = null;
  let memoryRecords = [];
  let memoryEditing = -1;
  const queue = [];

  const ACCENT_NAMES = { dai:'黛蓝', lake:'湖蓝', pine:'松绿', crimson:'绛红', amber:'琥珀', violet:'紫藤' };
  const ACCENT_KEYS = Object.fromEntries(Object.entries(ACCENT_NAMES).map(([k,v])=>[v,k]));
  const SOUND_NAMES = { off:'关闭', crisp:'清脆', soft:'柔和', bell:'铃声' };
  const SOUND_KEYS = Object.fromEntries(Object.entries(SOUND_NAMES).map(([k,v])=>[v,k]));
  const STYLE_NAMES = { default:'默认', concise:'简洁', detailed:'详细', lively:'活泼', rigorous:'严谨' };
  const STYLE_KEYS = Object.fromEntries(Object.entries(STYLE_NAMES).map(([k,v])=>[v,k]));
  const QUEUE_NAMES = { queue:'排队', immediate:'立即发送' };
  const QUEUE_KEYS = Object.fromEntries(Object.entries(QUEUE_NAMES).map(([k,v])=>[v,k]));
  const DISPLAY_NAMES = { concise:'简洁', detailed:'详细' };
  const DISPLAY_KEYS = Object.fromEntries(Object.entries(DISPLAY_NAMES).map(([k,v])=>[v,k]));
  const LINK_KEYS = { '智能打开':'smart', '浏览器打开':'browser', '应用内打开':'in_app', '每次询问':'ask' };
  const LINK_NAMES = Object.fromEntries(Object.entries(LINK_KEYS).map(([k,v])=>[v,k]));
  const FILE_KEYS = { '已设置 1 类':'one_type', '全部文件类型':'all', '未设置':'none' };
  const FILE_NAMES = Object.fromEntries(Object.entries(FILE_KEYS).map(([k,v])=>[v,k]));
  const LOCK_KEYS = { '关闭':'off', '允许':'allow' };
  const LOCK_NAMES = Object.fromEntries(Object.entries(LOCK_KEYS).map(([k,v])=>[v,k]));
  const PROXY_KEYS = { '直接连接':'direct', '系统代理':'system', '手动代理':'manual' };
  const PROXY_NAMES = Object.fromEntries(Object.entries(PROXY_KEYS).map(([k,v])=>[v,k]));
  const CLOSE_KEYS = { '每次询问':'ask', '最小化到托盘':'tray', '直接关闭':'quit' };
  const CLOSE_NAMES = Object.fromEntries(Object.entries(CLOSE_KEYS).map(([k,v])=>[v,k]));
  const PERS_FIELDS = { persCall:'pers_call', persName:'pers_name', persInstrText:'pers_instruction', persPersonaText:'pers_persona', persMemoryText:'long_term_memory' };
  const BOOL_FIELDS = {
    preventSleep:'prevent_sleep', autoStart:'auto_start', autoInstall:'auto_install_skills', skillUpdate:'skill_auto_update',
    kitUpdate:'kit_auto_update', recommend:'recommend_experts', timedNotify:'timed_task_notify',
    persHomeRec:'pers_home_recommend', persFollowRec:'pers_follow_recommend', memCloud:'mem_cloud', memLocal:'mem_local',
    agentEconomy:'agent_economy', agentControl:'agent_control', flowWelcome:'flow_welcome', flowFileDiff:'flow_file_diff',
    browserPlugin:'browser_plugin', browserRestoreTabs:'browser_restore_tabs', deviceRemote:'device_remote', remotePlugin:'remote_plugin'
  };

  function setStatus(message) { status(message); }

  function applyPrefsToWb() {
    if (!prefs || typeof wbGeneral === 'undefined') return;
    wbGeneral.lang = prefs.language === 'en' ? 'English' : '简体中文';
    wbGeneral.theme = prefs.appearance === 'dark' ? '深色' : prefs.appearance === 'system' ? '跟随系统' : '浅色';
    wbGeneral.fontStep = Math.max(0, Math.min(5, (prefs.font_scale || 3) - 1));
    wbGeneral.link = LINK_NAMES[prefs.link_open] || '智能打开';
    wbGeneral.file = FILE_NAMES[prefs.file_open] || '已设置 1 类';
    wbGeneral.lock = LOCK_NAMES[prefs.lock_run] || '关闭';
    wbGeneral.proxy = PROXY_NAMES[prefs.proxy_mode] || '直接连接';
    wbGeneral.proxyUrl = prefs.proxy_url || '';
    const proxyInput = $('#proxyUrlInput');
    const proxySave = $('#proxyUrlSave');
    if (proxyInput) {
      if (document.activeElement !== proxyInput) proxyInput.value = wbGeneral.proxyUrl;
      proxyInput.hidden = prefs.proxy_mode !== 'manual';
    }
    if (proxySave) proxySave.hidden = prefs.proxy_mode !== 'manual';
    wbGeneral.sound = SOUND_NAMES[prefs.notification_sound] || '清脆';
    wbGeneral.persStyle = STYLE_NAMES[prefs.pers_style] || '默认';
    wbGeneral.persCall = prefs.pers_call || '';
    wbGeneral.persName = prefs.pers_name || '研伴';
    wbGeneral.persInstrText = prefs.pers_instruction || '';
    wbGeneral.persPersonaText = prefs.pers_persona || '';
    wbGeneral.persMemoryText = prefs.long_term_memory || '';
    wbGeneral.agentTeam = prefs.agent_team ? '开启' : '关闭';
    wbGeneral.agentSearch = prefs.agent_search ? '开启' : '关闭';
    wbGeneral.flowQueue = QUEUE_NAMES[prefs.flow_queue] || '排队';
    wbGeneral.flowDisplay = DISPLAY_NAMES[prefs.flow_display] || '简洁';
    wbGeneral.remoteVersion = prefs.remote_plugin_version || '1.1.0.98';
    wbGeneral.accent = ACCENT_NAMES[prefs.accent] || '黛蓝';
    wbGeneral.closeBehavior = CLOSE_NAMES[prefs.close_behavior] || '每次询问';
    for (const [key, field] of Object.entries(BOOL_FIELDS)) wbGeneral[key] = !!prefs[field];
    window.agentBlocked = (prefs.agent_blocked_apps || []).map((name) => ({ name, glyph: String(name).slice(0, 1), color: '#7C8DA6' }));
    applyVisualPreferences();
  }

  // 字体大小六档全局生效：根元素 zoom 同比缩放侧栏、设置与对话，
  // 对话不再单独乘一遍（否则第 5、6 档会被平方放大）。
  // 用根元素而不是 body：body zoom 会让 100dvh 的主区和 fixed 弹窗
  // 按倍数溢出视口，根 zoom 则是浏览器整页缩放语义、布局视口同步收缩。
  // 第 3 档为 1（后端默认档），对话有效字号与旧的对话区缩放逐档一致。
  function applyFontScale(step) {
    const clamped = Math.max(1, Math.min(6, Number(step) || 3));
    const scale = [0.87,0.94,1,1.07,1.16,1.29][clamped - 1];
    document.documentElement.dataset.fontStep = String(clamped);
    document.documentElement.style.setProperty('--font-scale', String(scale));
    document.documentElement.style.zoom = String(scale);
    return clamped;
  }

  function applyVisualPreferences() {
    if (typeof applyTheme === 'function') applyTheme();
    if (typeof applyAccent === 'function') applyAccent();
    applyFontScale(prefs.font_scale);
    window.__yanbanFlow = {
      welcome: !!prefs.flow_welcome,
      fileDiff: !!prefs.flow_file_diff,
      queue: prefs.flow_queue || 'queue',
      display: prefs.flow_display || 'concise'
    };
    syncNickname();
  }

  function syncNickname() {
    if (!prefs) return;
    const nickname = (prefs.nickname || '').trim();
    const display = nickname || '未登录';
    $$('.nickname').forEach((node) => { node.textContent = display; });
    const button = $('#settingsBtn');
    if (button) button.setAttribute('aria-label', display + '，打开菜单');
    const input = $('#accountNickname');
    if (input && document.activeElement !== input) input.value = nickname;
    const email = $('#accountEmail');
    if (email && document.activeElement !== email) email.value = prefs.email || '';
  }

  function persistPref(mutator, quiet) {
    if (!prefs) return Promise.resolve();
    saveChain = saveChain.catch(() => {}).then(async () => {
      let draft = JSON.parse(JSON.stringify(prefs));
      mutator(draft);
      try {
        try {
          prefs = await invoke('preferences_set', { value: draft });
        } catch (error) {
          if (!String(error).includes('修改')) throw error;
          prefs = await invoke('preferences_get');
          draft = JSON.parse(JSON.stringify(prefs));
          mutator(draft);
          prefs = await invoke('preferences_set', { value: draft });
        }
        applyPrefsToWb();
        if (!quiet) setStatus('已保存到本机 · 重启后保持');
      } catch (error) {
        toast(String(error));
        throw error;
      }
    });
    return saveChain;
  }

  function mappedMutation(key, value) {
    switch (key) {
      case 'lang': return { language: value === 'English' ? 'en' : 'zh-CN' };
      case 'theme': return { appearance: value === '深色' ? 'dark' : value === '跟随系统' ? 'system' : 'light' };
      case 'link': return { link_open: LINK_KEYS[value] || 'smart' };
      case 'file': return { file_open: FILE_KEYS[value] || 'one_type' };
      case 'lock': return { lock_run: LOCK_KEYS[value] || 'off' };
      case 'proxy': return { proxy_mode: PROXY_KEYS[value] || 'direct' };
      case 'proxyUrl': return { proxy_url: value || '' };
      case 'sound': return { notification_sound: SOUND_KEYS[value] || 'crisp' };
      case 'persStyle': return { pers_style: STYLE_KEYS[value] || 'default' };
      case 'flowQueue': return { flow_queue: QUEUE_KEYS[value] || 'queue' };
      case 'flowDisplay': return { flow_display: DISPLAY_KEYS[value] || 'concise' };
      case 'agentTeam': return { agent_team: value === '开启' };
      case 'agentSearch': return { agent_search: value === '开启' };
      case 'accent': return { accent: ACCENT_KEYS[value] || 'dai' };
      case 'closeBehavior': return { close_behavior: CLOSE_KEYS[value] || 'ask' };
      default: return null;
    }
  }

  function persistWbKey(key, forcedValue) {
    if (typeof wbGeneral === 'undefined') return;
    if (BOOL_FIELDS[key]) {
      const on = typeof forcedValue === 'boolean' ? forcedValue : !!wbGeneral[key];
      persistPref((draft) => { draft[BOOL_FIELDS[key]] = on; }).then(async () => {
        if (key === 'agentEconomy' && on) {
          try {
            const result = await invoke('economy_apply');
            prefs = await invoke('preferences_get');
            applyPrefsToWb();
            toast(result.message);
          } catch (error) { toast(String(error)); }
        }
      }).catch(() => {});
      return;
    }
    if (key === 'file' && typeof window.__task16SetFileAssociation === 'function') {
      window.__task16SetFileAssociation(wbGeneral.file);
      return;
    }
    if (key === 'proxy' && wbGeneral.proxy === '手动代理') {
      const input = $('#proxyUrlInput');
      if (input) { input.hidden = false; const save = $('#proxyUrlSave'); if (save) save.hidden = false; input.focus(); }
      toast('请填写代理地址后点「保存代理地址」，校验通过才会生效');
      return;
    }
    const mutation = mappedMutation(key, wbGeneral[key]);
    if (!mutation) return;
    persistPref((draft) => Object.assign(draft, mutation)).then(() => {
      if (key === 'memLocal') {
        toast(wbGeneral.memLocal ? '本地记忆已开启，后续任务会注入记忆' : '本地记忆已关闭，后续任务不再注入记忆');
      }
    }).catch(() => {
      // 写盘失败时回滚界面到已持久化的值，并保留中文错误提示。
      if (key === 'closeBehavior' && prefs) {
        applyPrefsToWb();
        toast('保存关闭偏好失败，已恢复原设置');
      }
    });
  }

  function persistField(key) {
    if (typeof wbGeneral === 'undefined' || !PERS_FIELDS[key]) return;
    const value = wbGeneral[key] || '';
    persistPref((draft) => { draft[PERS_FIELDS[key]] = value; }, true).then(() => toast('已保存')).catch(() => {});
  }

  async function loadPreferences() {
    prefs = await invoke('preferences_get');
    if (!wails) { applyPrefsToWb(); return; }
    // Wails 的 preferences 只含 appearance/font_scale，不能走 applyPrefsToWb
    // （会把其余设置冲成默认值）；但字号必须在启动时就全局生效，
    // 滑杆位置也要跟已存档位对齐。
    if (prefs) {
      if (typeof wbGeneral !== 'undefined') wbGeneral.fontStep = Math.max(0, Math.min(5, (prefs.font_scale || 3) - 1));
      applyFontScale(prefs.font_scale);
    }
  }

  /* ---------- generic settings persistence ---------- */
  document.addEventListener('click', (event) => {
    const main = event.target.closest('#settingsMain');
    if (!main) return;
    const option = event.target.closest('.wb-opt[data-wb-key]');
    if (option) { const key = option.dataset.wbKey; setTimeout(() => persistWbKey(key), 0); return; }
    const sw = event.target.closest('.wb-switch[data-wb-toggle]');
    if (sw) {
      const key = sw.dataset.wbToggle;
      const nextValue = typeof wbGeneral !== 'undefined' ? !wbGeneral[key] : undefined;
      setTimeout(() => persistWbKey(key, nextValue), 0);
      return;
    }
    const saveProxy = event.target.closest('#proxyUrlSave');
    if (saveProxy) {
      const input = $('#proxyUrlInput');
      const value = input ? input.value.trim() : '';
      if (typeof wbGeneral !== 'undefined') wbGeneral.proxyUrl = value;
      persistPref((draft) => { draft.proxy_mode = 'manual'; draft.proxy_url = value; }).then(() => {
        toast('代理地址已保存并应用');
      }).catch((error) => {
        if (input) input.value = (prefs && prefs.proxy_url) || '';
        toast(String(error));
      });
      return;
    }
    const themeButton = event.target.closest('[data-theme-val]');
    if (themeButton) { setTimeout(() => persistWbKey('theme'), 0); return; }
    const accentButton = event.target.closest('[data-accent]');
    if (accentButton) { setTimeout(() => persistWbKey('accent'), 0); return; }
    const edit = event.target.closest('[data-pers-edit]');
    if (edit) { const key = edit.dataset.persEdit; setTimeout(() => { if (edit.textContent.trim() === '编辑') persistField(key); }, 0); }
  }, true);

  document.addEventListener('change', (event) => {
    const main = event.target.closest('#settingsMain');
    if (!main) return;
    const field = event.target.closest('[data-pers-field]');
    if (field) { persistField(field.dataset.persField); return; }
    const textarea = event.target.closest('[data-pers-text]');
    if (textarea) { persistField(textarea.dataset.persText); return; }
    if (event.target.id === 'accountNickname') {
      const nickname = event.target.value.trim();
      const display = nickname || '未登录';
      $$('.nickname').forEach((node) => { node.textContent = display; });
      const settingsButton = $('#settingsBtn');
      if (settingsButton) settingsButton.setAttribute('aria-label', display + '，打开菜单');
      if (window.__t12 && window.__t12.setNickname) {
        window.__t12.setNickname(nickname).catch((error) => toast(String(error)));
      } else {
        persistPref((draft) => { draft.nickname = nickname; }).then(() => toast('昵称已保存')).catch(() => {});
      }
    }
    if (event.target.id === 'accountEmail') {
      // Email changes must go through the cloud verification flow; never cache raw email locally.
      if (window.__t12 && window.__t12.emailChange) window.__t12.emailChange();
    }
  }, false);

  document.addEventListener('input', (event) => {
    if (event.target.id === 'accountNickname') {
      const nickname = event.target.value.trim();
      const display = nickname || '未登录';
      $$('.nickname').forEach((node) => { node.textContent = display; });
      const button = $('#settingsBtn');
      if (button) button.setAttribute('aria-label', display + '，打开菜单');
    }
  }, false);

  function persistFontStep() {
    if (typeof wbGeneral === 'undefined') return;
    const step = Math.max(1, Math.min(6, (wbGeneral.fontStep || 0) + 1));
    applyFontScale(step);
    if (wails) {
      // Wails 没有 preferences_set 命令，走与外观设置页相同的保存接口，
      // 并保留当前主题，避免只改字号把 appearance 冲掉。
      const appearance = (prefs && prefs.appearance) || 'system';
      fetch('/migration/preferences', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ appearance, font_scale: step }) })
        .then((reply) => { if (!reply.ok) throw new Error('HTTP ' + reply.status); return reply.json(); })
        .then((saved) => { prefs = Object.assign({}, prefs, saved); setStatus('字体大小已保存'); })
        .catch((error) => toast('字体大小保存失败：' + String(error && error.message ? error.message : error)));
      return;
    }
    persistPref((draft) => { draft.font_scale = step; }, true).then(() => setStatus('字体大小已保存')).catch(() => {});
  }
  document.addEventListener('pointerup', (event) => {
    if (event.target.closest('#wbFontSlider') || event.target.closest('#settingsMain .wb-slider')) setTimeout(persistFontStep, 0);
  }, true);
  document.addEventListener('keyup', (event) => {
    if (event.target.id === 'wbFontSlider' && ['ArrowLeft','ArrowRight','ArrowUp','ArrowDown','Home','End'].includes(event.key)) setTimeout(persistFontStep, 0);
  }, true);

  /* ---------- account page ---------- */
  window.smAccountHtml = function () {
    // 登录态以 Go 后端会话为准（微信扫码/账号密码共用），本地 prefs
    // 昵称只作未登录时的兜底显示，不冒充已登录。
    const session = window.__t12 && window.__t12.getSession ? window.__t12.getSession() : null;
    const nickname = session ? (session.nickname || '') : (prefs ? (prefs.nickname || '') : '');
    const email = prefs ? (prefs.email || '') : '';
    const avatar = session && session.avatar
      ? '<img src="' + session.avatar + '" alt="头像" style="width:100%;height:100%;object-fit:cover">'
      : '研';
    return '<div class="sm-section"><h3>个人资料</h3>' +
      smRow('照片', session ? '与小程序共用同一份头像，保存后同步云端。' : '登录后可设置头像，并与小程序同步。',
        '<span class="avatar" style="display:inline-flex;width:40px;height:40px;border-radius:9px;background:var(--input);align-items:center;justify-content:center;margin-right:8px;overflow:hidden">' + avatar + '</span>' +
        '<button class="sm-btn btn btn-secondary" id="accountAvatarBtn">更换照片</button>' +
        '<input id="accountAvatarFile" type="file" accept="image/png,image/jpeg" hidden>') +
      smRow('昵称', session ? '保存后同步云端，桌面与小程序一致。' : '登录后可设置昵称，并与小程序同步。',
        '<input class="sm-input" id="accountNickname" maxlength="60" value="' + escHtml(nickname) + '" placeholder="未设置" aria-label="昵称">') +
      smRow('电子邮件', '', '<input class="sm-input" id="accountEmail" type="email" maxlength="120" value="' + escHtml(email) + '" placeholder="未设置" aria-label="电子邮件">') +
      '</div>' +
      '<div class="sm-section"><div class="wb-cap">绑定的账号</div><div class="wb-card">' +
      '<div class="wb-row"><div><div class="wb-label">手机号</div><div class="wb-desc">未绑定</div></div>' +
      '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" data-toast="手机号绑定即将推出">更换</button></div></div>' +
      '<div class="wb-row"><div><div class="wb-label">微信</div><div class="wb-desc">' +
      (session ? '已连接' + (nickname ? ' · ' + escHtml(nickname) : '') + '，无需重新登录' : '未登录') + '</div></div>' +
      '<div class="wb-ctrl">' +
      (session
        ? '<button class="wb-btn-outline btn btn-secondary" id="accountLogoutBtn">退出登录</button>'
        : '<button class="wb-btn-outline btn btn-secondary" id="accountLoginBtn">账号登录</button>') +
      '</div></div>' +
      '</div></div>';
  };

  /* ---------- memory page ---------- */
  window.smMemoryHtml = function () {
    return '<div class="mem-page">' +
      '<div class="wb-card">' +
      wbRowHtml('共享记忆' + memInfoHtml('共享长期记忆：保存在本机共享记忆库，研伴对话与已连接的助理读写同一份，记住的事实在后续任务中保持一致。'), '记住对话中的重要信息，让后续回答更贴合你；与已连接的助理共享同一份记忆。', wbSwitchHtml('memCloud', '共享记忆') + '<span class="wb-desc" style="margin-left:8px">已接通 · 本机与助理共享</span>') +
      wbRowHtml('本地记忆与技能' + memInfoHtml('本地记忆与技能：记录在本地的长期成果与约定，智能体在后续任务中遵循。'), '记录有长期价值的项目成果和约定，支持用户级和项目级，让智能体在后续任务中遵循。', wbSwitchHtml('memLocal', '本地记忆与技能')) +
      wbRowHtml('对话自动入库', '从新对话抽取明确的长期偏好、决定与项目事实，先与本机旧事实比对；冲突会标为待确认，不静默覆盖。', '<button class="wb-switch" id="task6KnAuto" role="switch" aria-checked="true" aria-label="对话自动入库"></button>') +
      '</div>' +
      '<div class="wb-card">' +
      wbRowHtml('管理本地记忆', '本机记忆库，可导入、编辑、删除。', '<button class="wb-btn-outline mem-import-btn btn btn-secondary" id="task6MemOpen">管理记忆</button>') +
      '</div>' +
      '<p class="wb-desc">记忆真保存在本机共享库，可在「管理记忆」里查看、导入、编辑、删除；已连接的助理读写的也是同一份。</p></div>';
  };

  function memoryListHtml() {
    if (!memoryRecords.length) return '<div class="mem-empty">暂无本地记忆</div>';
    return memoryRecords.map((record, index) => {
      if (index === memoryEditing) {
        return '<div class="mem-item"><div class="mem-item-edit">' +
          '<textarea data-mem-edit-text aria-label="编辑记忆">' + escHtml(record.content) + '</textarea></div>' +
          '<div class="mem-item-actions"><button data-mem-save="' + index + '">保存</button>' +
          '<button data-mem-cancel>取消</button></div></div>';
      }
      return '<div class="mem-item">' + (record.pending ? '<div class="mem-pending"><span class="mem-badge">待确认</span><span class="mem-pending-hint">同一记忆在本机与云端都被修改，请保留一个版本</span></div>' : '') +
        '<p>' + escHtml(record.content) + '</p>' +
        '<div class="mem-item-actions">' + (record.pending ? '<button class="mem-resolve" data-mem-resolve="' + index + '">保留此版本</button>' : '') +
        '<button data-mem-edit="' + index + '">编辑</button>' +
        '<button class="danger" data-mem-del="' + index + '">删除</button></div></div>';
    }).join('');
  }

  async function reloadMemories() {
    const raw = await invoke('memory_list');
    const list = Array.isArray(raw) ? raw : (raw && (raw.items || raw.memories || raw.records)) || [];
    memoryRecords = (Array.isArray(list) ? list : []).map((item) => (
      typeof item === 'string'
        ? { id: item, content: item }
        : { ...item, content: String(item.content ?? item.text ?? item.value ?? '') }
    )).filter((item) => item.content.trim());
    renderMemoryList();
  }

  function renderMemoryList() {
    const list = $('#memList');
    if (!list) return;
    list.innerHTML = memoryListHtml();
    const count = $('#memCount');
    if (count) count.textContent = '共 ' + memoryRecords.length + ' 条记忆';
    $$('[data-mem-edit]', list).forEach((button) => {
      button.onclick = () => { memoryEditing = +button.dataset.memEdit; renderMemoryList(); const area = $('[data-mem-edit-text]', list); if (area) { area.focus(); area.setSelectionRange(area.value.length, area.value.length); } };
    });
    $$('[data-mem-cancel]', list).forEach((button) => { button.onclick = () => { memoryEditing = -1; renderMemoryList(); }; });
    $$('[data-mem-del]', list).forEach((button) => {
      button.onclick = async () => {
        const record = memoryRecords[+button.dataset.memDel];
        if (!record) return;
        try { await invoke('memory_delete', { id: record.id }); await reloadMemories(); toast('已删除这条记忆'); } catch (error) { toast(String(error)); }
      };
    });
    $$('[data-mem-save]', list).forEach((button) => {
      button.onclick = async () => {
        const area = $('[data-mem-edit-text]', list);
        const value = area ? area.value.trim() : '';
        const record = memoryRecords[+button.dataset.memSave];
        if (!record) return;
        if (!value) { toast('记忆内容不能为空'); return; }
        try { await invoke('memory_update', { id: record.id, content: value }); memoryEditing = -1; await reloadMemories(); toast('已保存'); } catch (error) { toast(String(error)); }
      };
    });
    $$('[data-mem-resolve]', list).forEach((button) => {
      button.onclick = async () => {
        const record = memoryRecords[+button.dataset.memResolve];
        if (!record) return;
        try {
          await invoke('memory_conflict_resolve', { id: record.id });
          await reloadMemories();
          toast('已保留此版本，冲突已解决');
        } catch (error) { toast(String(error)); }
      };
    });
  }

  function openMemoryModal() {
    memoryEditing = -1;
    const overlay = $('#memOverlay');
    const title = $('#memModalTitle');
    if (title) title.textContent = '管理本地记忆';
    const subtitle = $('#memOverlay .mem-modal-head p');
    if (subtitle) subtitle.textContent = '本机记忆库；可导入、编辑、删除，每次新对话会按开关带上。';
    overlay.classList.add('open');
    overlay.setAttribute('aria-hidden', 'false');
    reloadMemories().catch((error) => toast(String(error)));
    $('#memClose').focus();
  }

  window.initMemoryUI = function (root) {
    const open = $('#task6MemOpen', root) || $('#task6MemOpen');
    if (open) open.onclick = openMemoryModal;
    const auto = $('#task6KnAuto', root) || $('#task6KnAuto');
    if (auto) {
      const paint = (enabled) => { auto.classList.toggle('on', !!enabled); auto.setAttribute('aria-checked', enabled ? 'true' : 'false'); };
      invoke('knowledge_status').then((status) => paint(status.auto_ingest)).catch(() => {});
      auto.onclick = async () => {
        try {
          const enabled = await invoke('knowledge_set_auto_ingest', { enabled: !auto.classList.contains('on') });
          paint(enabled);
          toast(enabled ? '对话自动入库已开启' : '对话自动入库已关闭');
        } catch (error) { toast(String(error)); }
      };
    }
    const overlay = $('#memOverlay');
    if (!overlay.dataset.task6Bound) {
      overlay.dataset.task6Bound = '1';
      $('#memClose').onclick = closeMemoryModal;
      $('#memDoneBtn').onclick = closeMemoryModal;
      overlay.addEventListener('click', (event) => { if (event.target === overlay) closeMemoryModal(); });
      $('#memImportBtn').onclick = async () => {
        const area = $('#memImportText');
        const lines = area.value.split('\n').map((line) => line.trim()).filter(Boolean);
        if (!lines.length) { toast('先粘贴要导入的记忆'); area.focus(); return; }
        try { const saved = await invoke('memory_import', { lines }); area.value = ''; await reloadMemories(); const n = Array.isArray(saved) ? saved.length : (saved && (saved.imported ?? saved.count)); toast(n == null ? '记忆已导入' : '已导入 ' + n + ' 条记忆'); } catch (error) { toast(String(error)); }
      };
    }
  };

  function closeMemoryModal() {
    const overlay = $('#memOverlay');
    if (!overlay || !overlay.classList.contains('open')) return;
    overlay.classList.remove('open');
    overlay.setAttribute('aria-hidden', 'true');
  }

  /* ---------- agent page ---------- */
  // ECC 内置规则开关：默认开启（与后端缺字段默认开一致），真实状态
  // 以 /migration/preferences 为准，initAgentUI 里回填并绑定保存。
  function eccSwitchHtml(field, label) {
    return '<button class="wb-switch on" role="switch" aria-checked="true" aria-label="' + label + '" data-ecc-field="' + field + '"></button>';
  }
  window.smAgentHtml = function () {
    const icons = AGENT_APP_ICONS.map((entry) => '<span class="agent-app-ico" title="' + entry[0] + '" role="img" aria-label="' + entry[0] + '">' + entry[1] + '</span>').join('');
    return '<div class="wb-pers agent-page">' +
      '<div class="agent-cap"><span>ECC 内置规则</span><span class="agent-beta">自动生效</span></div>' +
      '<div class="wb-card">' +
      wbRowHtml('安全审查', '内置常驻，不用召唤：涉及密钥、输入校验、注入、授权与敏感数据时，智能体先按安全清单自查再交付。', eccSwitchHtml('ecc_security_review', 'ECC 安全审查')) +
      wbRowHtml('持续学习', '内置常驻，不用召唤：从任务中提炼可复用经验（instinct），按项目/全局分开沉淀，被纠正就下调。', eccSwitchHtml('ecc_continuous_learning', 'ECC 持续学习')) +
      wbRowHtml('研究优先', '内置常驻，不用召唤：动手前先查本仓库、包注册表、技能/MCP 与开源实现，有现成的先采用或扩展。', eccSwitchHtml('ecc_research_first', 'ECC 研究优先')) +
      '<div class="agent-installed">来源：ECC（MrChen0210/ECC fork，MIT）安全审查 / 持续学习 / 研究优先规则，已内置为系统规则，每次任务自动注入；关掉哪条，哪条就不再注入。</div>' +
      '</div>' +
      '<div class="wb-card">' + wbRowHtml('智能体团队管理', '开启后，复杂任务会自动拆给多个智能体协作完成。专家团任务不受此设置影响。（自动编排依赖 6.1，本任务仅保存开关）', wbSelectHtml('agentTeam', ['开启','关闭'])) + '</div>' +
      '<div class="wb-card">' + wbRowHtml('经济模式', '开启后在模型选择时优先低价通道，并把默认模型切到实际可用的低价模型。', wbSwitchHtml('agentEconomy', '经济模式')) + '</div>' +
      '<div class="wb-card">' + wbRowHtml('Agent全应用搜索', '统一搜索本地知识库、资料库与已连接连接器（如腾讯文档）的资料内容，汇总相关信息并标注来源。 <span class="agent-learn" data-agent-learn role="button" tabindex="0">了解更多</span>', wbSelectHtml('agentSearch', ['开启','关闭'])) + '<div class="agent-apps">' + icons + '</div></div>' +
      '<div class="agent-cap"><span>电脑操控</span><span class="agent-beta">Beta</span></div>' +
      '<div class="wb-card">' +
      wbRowHtml('电脑应用操控', '安装成功后，研伴可使用电脑操控能力，你可以随时停止。使用过程中可能会截屏或读取窗口内容，相关权限可在系统设置中收回。', wbSwitchHtml('agentControl', '电脑应用操控')) +
      '<div class="agent-installed">电脑操控插件未接入 · 待接入（本任务提供禁止列表强制拦截层，不伪装已安装版本）</div>' +
      wbRowHtml('禁止研伴操作的应用', '执行层会强制拒绝列表内应用的操控请求。', '<button class="wb-btn-outline btn btn-secondary" data-agent-add>添加应用</button>') +
      '<div class="agent-blocked-add" id="agentBlockedAdd" hidden><input id="agentBlockedName" maxlength="80" placeholder="输入应用名称，例如：微信" aria-label="禁止操作的应用名称"><button class="wb-btn-outline btn btn-secondary" id="agentBlockedConfirm">添加</button></div>' +
      '<div data-agent-blocked>' + agentBlockedHtml() + '</div>' +
      '</div></div>';
  };

  window.initAgentUI = function (root) {
    const rerenderBlocked = () => {
      const box = $('[data-agent-blocked]', root);
      if (box) box.innerHTML = agentBlockedHtml();
      $$('[data-agent-remove]', root).forEach((button) => {
        button.onclick = async () => {
          const item = agentBlocked[+button.dataset.agentRemove];
          if (!item) return;
          try {
            await persistPref((draft) => { draft.agent_blocked_apps = (draft.agent_blocked_apps || []).filter((name) => name !== item.name); });
            toast('已移除「' + item.name + '」');
          } catch (error) { toast(String(error)); }
        };
      });
    };
    const add = $('[data-agent-add]', root);
    const form = $('#agentBlockedAdd', root);
    const input = $('#agentBlockedName', root);
    if (add) add.onclick = () => { form.hidden = !form.hidden; if (!form.hidden) input.focus(); };
    const confirm = $('#agentBlockedConfirm', root);
    if (confirm) confirm.onclick = async () => {
      const name = input.value.trim();
      if (!name) { toast('请输入应用名称'); return; }
      try {
        await persistPref((draft) => {
          const list = draft.agent_blocked_apps || [];
          if (!list.some((item) => item.toLowerCase() === name.toLowerCase())) list.push(name);
          draft.agent_blocked_apps = list;
        });
        input.value = ''; form.hidden = true; rerenderBlocked(); toast('已禁止研伴操作「' + name + '」');
      } catch (error) { toast(String(error)); }
    };
    const learn = $('[data-agent-learn]', root);
    if (learn) {
      const showLearn = () => {
        const dialog = document.createElement('dialog');
        dialog.className = 'agent-search-info';
        dialog.innerHTML = '<h2>Agent全应用搜索</h2>' +
          '<p><strong>搜索范围</strong>：本地知识库、资料库与已连接的连接器（例如腾讯文档）中的资料内容，结果会标注来源。</p>' +
          '<p><strong>隐私</strong>：本地索引只保存在本机、不出本机；连接器内容按该连接器的授权范围访问。未连接的来源会被跳过并标注原因。</p>' +
          '<p>关闭此开关后，统一搜索工具不可用。</p>' +
          '<div class="agent-search-info-foot"><button type="button">知道了</button></div>';
        document.body.appendChild(dialog);
        dialog.querySelector('button').onclick = () => { dialog.close(); dialog.remove(); };
        dialog.addEventListener('cancel', () => { dialog.remove(); });
        dialog.showModal();
      };
      learn.onclick = showLearn;
      learn.onkeydown = (event) => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); showLearn(); } };
    }
    rerenderBlocked();
    bindECCSwitches(root);
  };

  // ECC 开关真落盘：读当前 preferences 后整包 PUT（保留外观/字号与其余
  // 两条开关），失败回滚界面并报错，不假装已保存。
  function bindECCSwitches(root) {
    const switches = $$('[data-ecc-field]', root);
    if (!switches.length) return;
    const paint = (sw, on) => { sw.classList.toggle('on', !!on); sw.setAttribute('aria-checked', on ? 'true' : 'false'); };
    fetch('/migration/preferences', { cache: 'no-store' })
      .then((reply) => { if (!reply.ok) throw new Error('HTTP ' + reply.status); return reply.json(); })
      .then((saved) => {
        prefs = Object.assign({}, prefs, saved);
        switches.forEach((sw) => paint(sw, saved[sw.dataset.eccField] !== false));
      })
      .catch((error) => toast('ECC 规则状态读取失败：' + String(error && error.message ? error.message : error)));
    switches.forEach((sw) => {
      sw.onclick = async () => {
        const field = sw.dataset.eccField;
        const next = !sw.classList.contains('on');
        paint(sw, next);
        try {
          const current = await (await fetch('/migration/preferences', { cache: 'no-store' })).json();
          const body = Object.assign({}, current, { [field]: next });
          const reply = await fetch('/migration/preferences', {
            method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
          });
          if (!reply.ok) throw new Error('HTTP ' + reply.status);
          prefs = Object.assign({}, prefs, await reply.json());
          toast(next ? '已开启，下一条任务起自动生效' : '已关闭，下一条任务起不再注入');
        } catch (error) {
          paint(sw, !next);
          toast('保存失败，已恢复原设置：' + String(error && error.message ? error.message : error));
        }
      };
    });
  }

  /* ---------- data management ---------- */
  window.smDataHtml = function () {
    return '<div class="sm-section"><h3>数据管理</h3>' +
      smRow('备份数据', '将设置、个性化与全部对话导出为压缩包，可自行解压查看。', '<button class="sm-btn btn btn-secondary" id="task6DataExport">导出数据</button>') +
      smRow('清空全部数据', '删除全部对话、项目与本地记忆；设置、备份与审计日志写在本地。', '<button class="sm-btn danger btn btn-danger" id="task6DataClear">清空数据</button>') +
      '</div>' +
      '<div class="sm-section"><h3>隐私脱敏</h3>' +
      smRow('发送前脱敏', '所有出站模型请求强制在本机识别并替换密钥、密码、手机号、邮箱、身份证号、银行卡号、护照号、IBAN、出生日期、MAC 地址、序列号与自定义词；原文不出本机，没有关闭开关。', '<span class="sm-value">已强制开启</span>') +
      '<div class="wb-card"><div class="wb-cap">试一试脱敏</div><div class="wb-row"><div style="flex:1"><div class="wb-desc">粘贴一段文字，在本机预览发送前会替换成什么；不发送、不保存。</div>' +
      '<textarea id="redactTryInput" rows="3" style="width:100%;margin-top:8px" placeholder="例如：我的手机 13800138000，密钥 sk-…"></textarea>' +
      '<div style="margin-top:8px"><button class="sm-btn btn btn-secondary" id="redactTryBtn">预览脱敏结果</button></div>' +
      '<div id="redactTryOut" class="wb-desc" style="margin-top:8px;white-space:pre-wrap;word-break:break-all"></div></div></div></div>' +
      '<div class="wb-card"><div class="wb-cap">自定义脱敏词</div><div class="wb-row"><div style="flex:1"><div class="wb-desc">你自己的词（项目代号、内部名称等）一律替换，一行一个，只存本机。</div>' +
      '<textarea id="redactWordsInput" rows="3" style="width:100%;margin-top:8px" placeholder="一行一个词"></textarea>' +
      '<div style="margin-top:8px"><button class="sm-btn btn btn-secondary" id="redactWordsSave">保存自定义词</button></div></div></div></div>' +
      '<div class="wb-card" id="redactionLogCard"><div class="wb-cap">脱敏记录</div><div id="redactionLogList"><div class="wb-row"><div><div class="wb-label">读取中</div><div class="wb-desc">只显示类型、数量和时间。</div></div></div></div></div>' +
      '</div>' +
      '<div class="sm-section"><div class="wb-cap">归档任务</div>' +
      '<div class="wb-card" id="archList">' + archivedListHtml() + '</div></div>';
  };

  window.initDataUI = function (root) {
    const redactionList = $('#redactionLogList', root);
    if (redactionList) {
      invoke('redaction_log_list', { limit: 50 }).then((rows) => {
        if (!rows || !rows.length) {
          redactionList.innerHTML = '<div class="wb-row"><div><div class="wb-label">暂无脱敏记录</div><div class="wb-desc">发生脱敏后，这里只显示类型、数量和时间，不显示原文。</div></div></div>';
          return;
        }
        redactionList.innerHTML = rows.map((row) =>
          '<div class="wb-row"><div><div class="wb-label">' + escHtml(row.kind_label || '敏感信息') + '</div>' +
          '<div class="wb-desc">' + escHtml(new Date(row.at_ms).toLocaleString('zh-CN', { hour12: false })) + '</div></div>' +
          '<div class="wb-ctrl"><span class="sm-value">' + Number(row.count || 0) + ' 项</span></div></div>'
        ).join('');
      }).catch((error) => {
        redactionList.innerHTML = '<div class="wb-row"><div><div class="wb-label">读取失败</div><div class="wb-desc">' + escHtml(String(error)) + '</div></div></div>';
      });
    }
    const tryBtn = $('#redactTryBtn', root);
    if (tryBtn) tryBtn.onclick = async () => {
      const out = $('#redactTryOut', root);
      try {
        const r = await invoke('redaction_preview', { text: $('#redactTryInput', root).value || '' });
        out.textContent = (r.masked || '') + (r.counts && r.counts.length ? '\n（已替换：' + r.counts.map((c) => c[0] + ' ×' + c[1]).join('、') + '）' : '\n（未发现需要脱敏的内容）');
      } catch (error) { out.textContent = String(error); }
    };
    const wordsInput = $('#redactWordsInput', root);
    if (wordsInput) invoke('redaction_words_get').then((words) => { wordsInput.value = (words || []).join('\n'); }).catch(() => {});
    const wordsSave = $('#redactWordsSave', root);
    if (wordsSave) wordsSave.onclick = async () => {
      try {
        const saved = await invoke('redaction_words_set', { words: (wordsInput.value || '').split(/\r?\n/) });
        wordsInput.value = (saved || []).join('\n');
        toast('自定义脱敏词已保存（' + (saved || []).length + ' 个）');
      } catch (error) { toast(String(error)); }
    };
    const exportButton = $('#task6DataExport', root);
    if (exportButton) exportButton.onclick = async () => {
      exportButton.disabled = true;
      try {
        const now = new Date(); const pad = (n) => String(n).padStart(2, '0');
        const defaultFileName = '研伴备份-' + now.getFullYear() + pad(now.getMonth() + 1) + pad(now.getDate()) + '.zip';
        let path;
        try { path = await invoke('data_export_dialog', { defaultFileName }); }
        catch (error) {
          if (String(error).includes('未选择')) { toast('已取消导出'); return; }
          if (!/not found|unknown|未找到|不存在/i.test(String(error))) throw error;
          path = await invoke('data_export');
          toast('数据已导出到默认位置：' + path + '（自选位置需后端保存对话框命令）');
          return;
        }
        toast('数据已导出：' + path);
      }
      catch (error) { toast(String(error)); }
      finally { exportButton.disabled = false; }
    };
    const clearButton = $('#task6DataClear', root);
    if (clearButton) clearButton.onclick = () => {
      $('#confirmTitle').textContent = '清除全部数据？';
      $('#confirmText').textContent = '将删除全部对话、项目与本地记忆，设置会保留；本机将写入一条清理日志。此操作无法撤销。';
      $('#confirmOverlay').classList.add('open');
      $('#confirmCancel').focus();
      window.confirmCallback = async () => {
        try {
          const result = await invoke('data_clear', { confirm: true });
          toast('已清除 ' + result.removed_tasks + ' 个任务、' + result.removed_memories + ' 条记忆；日志：' + result.path);
          window.archivedTasks = [];
          refreshArchivedList(document);
          setTimeout(() => window.location.reload(), 800);
        } catch (error) { toast(String(error)); }
      };
    };
  };

  /* ---------- project page ---------- */
  async function refreshProjects() {
    const [projects, snapshot] = await Promise.all([invoke('project_list'), wails ? Promise.resolve(null) : invoke('session_state')]);
    realProjects = projects.filter((project) => project.id !== 'default-project');
    taskSnapshot = snapshot;
  }

  function projectSessions(projectId) {
    return (taskSnapshot && taskSnapshot.tasks ? taskSnapshot.tasks : []).filter((task) => task.project_id === projectId && !task.archived);
  }

  function projectDate(ms) {
    if (!ms) return '刚刚';
    return new Date(ms).toLocaleDateString('zh-CN');
  }

  window.renderProjects = function () {
    const body = $('#projBody');
    if (!body) return;
    if (!realProjects.length) {
      body.innerHTML = '<div class="proj-empty"><span class="proj-illus">' + PROJ_ILLUS + '</span>' +
        '<h2>想要创建项目吗？</h2>' +
        (wails ? '<p>创建项目并配置描述与项目指令。</p>' : '<p>在一个空间内上传素材、设置自定义指令并整理会话。</p>') +
        '<button class="proj-empty-btn btn btn-primary" data-proj-new>新建项目</button></div>';
      return;
    }
    const query = (projState.query || '').trim().toLowerCase();
    const list = realProjects.filter((project) => !query || (project.name + ' ' + project.description).toLowerCase().includes(query));
    list.sort((a, b) => projState.sort === 'name' ? a.name.localeCompare(b.name, 'zh-Hans-CN') : (b.updated_at_ms - a.updated_at_ms));
    if (!list.length) { body.innerHTML = '<div class="proj-no-result">没有找到匹配的项目</div>'; return; }
    body.innerHTML = '<div class="proj-grid">' + list.map((project) => {
      const sessions = projectSessions(project.id);
      const open = projState.openId === project.id;
      const sessionHtml = open ? '<div class="task6-proj-detail">' +
        '<div class="task6-proj-instructions"><strong>项目指令</strong><p>' + escHtml(project.instructions || '未设置自定义指令') + '</p></div>' +
        (wails ? '' : '<div class="task6-proj-session-head"><strong>项目会话（' + sessions.length + '）</strong><button class="wb-btn-outline btn btn-secondary" data-proj-new-chat="' + project.id + '">在项目中新建会话</button></div>' +
        (sessions.length ? sessions.map((task) => '<button class="task6-proj-session" data-proj-task="' + task.id + '" data-proj-task-title="' + escHtml(task.title) + '"><span>' + escHtml(task.title) + '</span><small>' + escHtml(task.state_label || task.state) + '</small></button>').join('') : '<div class="task6-proj-empty">暂无会话，点击右上角开始或在最近列表「添加到项目」。</div>')) +
        '</div>' : '';
      return '<article class="proj-card' + (open ? ' open' : '') + '" data-proj-card="' + project.id + '" tabindex="0">' +
        '<button class="proj-more' + (projState.menuId === project.id ? ' open' : '') + '" data-proj-more="' + project.id + '" title="更多选项" aria-label="「' + escHtml(project.name) + '」的更多选项" aria-haspopup="menu" aria-expanded="' + (projState.menuId === project.id ? 'true' : 'false') + '">' + ICONS.dots + '</button>' +
        '<div class="proj-menu' + (projState.menuId === project.id ? ' open' : '') + '" role="menu">' +
        (wails ? '' : '<button data-proj-roles="' + project.id + '" role="menuitem">项目分工</button>') +
        '<button data-proj-rename="' + project.id + '" role="menuitem">重命名</button>' +
        '<button class="danger" data-proj-delete="' + project.id + '" role="menuitem">删除</button></div>' +
        '<div class="proj-card-top"><span class="proj-folder">' + ICONS.folder + '</span><h3>' + escHtml(project.name) + '</h3></div>' +
        '<p class="proj-desc">' + escHtml(project.description || '暂无描述') + '</p>' +
        '<div class="proj-meta">更新于 ' + projectDate(project.updated_at_ms) + (wails ? '' : ' · ' + sessions.length + ' 个会话') + '</div>' + sessionHtml + '</article>';
    }).join('') + '</div>';
  };

  window.openProjects = async function () {
    setActiveNav('projects');
    try { await refreshProjects(); } catch (error) { toast(String(error)); if (wails) { showView("projects"); $("#projBody").textContent = String(error); return; } }
    renderProjects();
    showView('projects');
    $('#scroll').scrollTop = 0;
    if (window.innerWidth <= 760) $('#sidebar').classList.add('hidden');
  };

  window.openProjModal = function (editing) {
    projState.editingId = editing ? editing.id : null;
    $('#projModalTitle').textContent = editing ? '重命名项目' : '新建项目';
    $('#projCreate').textContent = editing ? '保存' : '创建';
    $('#projName').value = editing ? editing.name : '';
    $('#projDesc').value = editing ? editing.description : '';
    $('#projInstructions').value = editing ? editing.instructions : '';
    syncProjCreate();
    $('#projOverlay').classList.add('open');
    setTimeout(() => { $('#projName').focus(); $('#projName').select(); }, 30);
  };

  const projectBody = $('#projBody');
  if (projectBody) projectBody.addEventListener('click', async (event) => {
    if (event.target.closest('[data-proj-new]')) {
      event.preventDefault(); event.stopImmediatePropagation(); window.openProjModal(); return;
    }
    const more = event.target.closest('[data-proj-more]');
    if (more) {
      event.preventDefault(); event.stopImmediatePropagation();
      const id = more.dataset.projMore;
      projState.menuId = projState.menuId === id ? null : id;
      renderProjects(); return;
    }
    const roles = event.target.closest('[data-proj-roles]');
    if (roles) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === roles.dataset.projRoles);
      projState.menuId = null; renderProjects();
      if (project && window.__t20ProjectRoles) window.__t20ProjectRoles(project);
      return;
    }
    const rename = event.target.closest('[data-proj-rename]');
    if (rename) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === rename.dataset.projRename);
      projState.menuId = null;
      if (project) window.openProjModal(project);
      return;
    }
    const remove = event.target.closest('[data-proj-delete]');
    if (remove) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === remove.dataset.projDelete);
      projState.menuId = null;
      if (!project) return;
      $('#confirmTitle').textContent = '删除项目？';
      $('#confirmText').textContent = '将删除项目「' + project.name + '」，其下会话会回到未归项目，不会删除会话。';
      $('#confirmOverlay').classList.add('open');
      $('#confirmCancel').focus();
      window.confirmCallback = async () => {
        try {
          await invoke('project_delete', { id: project.id });
          if (window.activeProjectId === project.id) window.activeProjectId = null;
          await refreshProjects(); renderProjects(); toast('已删除项目「' + project.name + '」');
        } catch (error) { toast(String(error)); }
      };
      return;
    }
    const newChat = event.target.closest('[data-proj-new-chat]');
    if (newChat) {
      event.preventDefault(); event.stopImmediatePropagation();
      const projectId = newChat.dataset.projNewChat;
      const newNav = document.querySelector('.nav-item[data-id="new"]');
      if (newNav) newNav.click();
      window.activeProjectId = projectId;
      showView('home'); setActiveNav('new');
      if (typeof window.focusComposer === 'function') window.focusComposer();
      toast('已在项目内新建会话，发送的消息会归入该项目');
      return;
    }
    const session = event.target.closest('[data-proj-task]');
    if (session) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (typeof window.openRecent === 'function') window.openRecent(session.dataset.projTaskTitle);
      return;
    }
    const card = event.target.closest('[data-proj-card]');
    if (card) {
      event.preventDefault(); event.stopImmediatePropagation();
      const id = card.dataset.projCard;
      projState.openId = projState.openId === id ? null : id;
      window.activeProjectId = id;
      renderProjects();
    }
  }, true);

  const projectForm = $('#projForm');
  if (projectForm) projectForm.addEventListener('submit', async (event) => {
    event.preventDefault(); event.stopImmediatePropagation();
    const name = $('#projName').value.trim();
    const description = $('#projDesc').value.trim();
    const instructions = $('#projInstructions').value.trim();
    if (!name) return;
    try {
      if (projState.editingId) {
        await invoke('project_update', { id: projState.editingId, name, description, instructions });
        toast('已保存项目「' + name + '」');
      } else {
        const result = await invoke('project_create', { name, description, instructions });
        if (result.project) window.activeProjectId = result.project.id;
        toast('已创建项目「' + name + '」');
      }
      closeProjModal();
      await refreshProjects(); renderProjects();
      if (state.view !== 'projects') await window.openProjects();
    } catch (error) { toast(String(error)); }
  }, true);

  /* ---------- chat flow behaviors ---------- */
  const baseSend = window.sendMessage;
  if (typeof baseSend === 'function') {
    window.sendMessage = async function (text, chips) {
      const flow = window.__yanbanFlow || {};
      let snapshot = null;
      try { snapshot = await invoke('session_state'); } catch (error) { /* send below reports */ }
      const current = snapshot && snapshot.tasks ? snapshot.tasks.find((task) => task.id === snapshot.current_task_id) : null;
      const running = current && ['running','queued'].includes(current.state); // paused: baseSend starts a new task; queueing would never flush
      if (running && flow.queue === 'queue') {
        queue.push(String(text || ''));
        renderQueueNote();
        toast('已加入发送队列，当前任务完成后自动发送');
        return true;
      }
      if (running && flow.queue === 'immediate') {
        try { await invoke('cancel_task', { taskId: current.id }); } catch (error) { toast(String(error)); return false; }
        await new Promise((resolve) => setTimeout(resolve, 250));
      }
      return baseSend(text, chips);
    };
  }

  function renderQueueNote() {
    let note = $('#task6QueueNote');
    if (!note) {
      note = document.createElement('div');
      note.id = 'task6QueueNote';
      note.className = 'task6-queue-note';
      document.body.appendChild(note);
    }
    note.hidden = queue.length === 0;
    note.textContent = queue.length ? '排队中：' + queue.length + ' 条消息待发送' : '';
  }
  window.__task6Queue = queue;

  // Wails 下没有 Tauri 事件通道；不守卫会在这里抛错，后面的 boot
  // （含字号启动应用）就永远跑不到。
  if (tauri && tauri.event) tauri.event.listen('yanban://task/state', (event) => {
    const payload = event && event.payload;
    if (!payload || !['done','failed','interrupted','cancelled'].includes(payload.state)) return;
    if (!queue.length) return;
    const next = queue.shift();
    renderQueueNote();
    setTimeout(() => { if (typeof window.sendMessage === 'function') window.sendMessage(next); }, 300);
  }).catch(() => {});

  window.__yanbanOnTool = function (payload) {
    if (!payload || !payload.task_id) return;
    const flow = window.__yanbanFlow || {};
    const tool = String(payload.tool || '');
    const fileTool = /write|edit|delete|file|patch|move|rename/i.test(tool);
    if (flow.display !== 'detailed' && !(flow.fileDiff && fileTool)) return;
    const chat = $('#chat');
    if (!chat) return;
    const row = document.createElement('div');
    row.className = 'task6-tool-step' + (payload.status === 'error' ? ' error' : '');
    row.dataset.taskId = String(payload.task_id);
    const label = flow.fileDiff && fileTool ? '文件修改过程' : '工具调用';
    row.textContent = label + ' · ' + tool + ' · ' + (payload.status === 'done' ? '完成' : payload.status === 'error' ? '失败' : '执行中');
    if (payload.result) row.title = String(payload.result);
    chat.appendChild(row);
    if (typeof window.scrollBottom === 'function') window.scrollBottom();
  };

  /* ---------- boot ---------- */
  const style = document.createElement('style');
  style.textContent = `
    .msg-reasoning{margin:0 0 6px;font-size:12px;color:var(--sub)}
    .msg-reasoning summary{cursor:pointer;color:var(--sub)}
    .msg-reasoning>div{white-space:pre-wrap;margin-top:4px;max-height:180px;overflow:auto}
    .task6-tool-step{margin:6px 0;padding:6px 10px;border:1px solid var(--border);border-radius:8px;font-size:12px;color:var(--sub);background:var(--card)}
    .task6-tool-step.error{color:var(--danger)}
    .task6-queue-note{position:fixed;left:50%;bottom:96px;transform:translateX(-50%);z-index:90;background:var(--tooltip);color:var(--on-tooltip);padding:8px 14px;border-radius:999px;font-size:13px;box-shadow:0 6px 24px #0003}
    .agent-blocked-add{display:flex;gap:8px;padding:8px 0}
    .agent-blocked-add[hidden]{display:none}
    .agent-blocked-add input{flex:1;min-height:36px;border:1px solid var(--border);border-radius:8px;padding:0 10px;background:var(--card);color:var(--ink)}
    .task6-proj-detail{margin-top:12px;border-top:1px solid var(--border);padding-top:12px;display:flex;flex-direction:column;gap:8px}
    .task6-proj-instructions p{margin:4px 0 0;color:var(--sub);font-size:13px;white-space:pre-wrap}
    .task6-proj-session-head{display:flex;justify-content:space-between;align-items:center;gap:8px;margin-top:4px}
    .task6-proj-session{display:flex;justify-content:space-between;gap:10px;border:1px solid var(--border);background:var(--card);border-radius:8px;padding:8px 10px;text-align:left;color:var(--ink)}
    .task6-proj-session:hover{background:var(--hover)}
    .task6-proj-session small{color:var(--sub);flex:0 0 auto}
    .task6-proj-empty{color:var(--sub);font-size:13px;padding:6px 0}
    dialog.agent-search-info{width:min(460px,92vw);border:1px solid var(--border);border-radius:16px;padding:22px;background:var(--card);color:var(--ink);box-shadow:0 24px 64px rgba(10,25,60,.28)}
    dialog.agent-search-info::backdrop{background:rgba(15,23,42,.38)}
    dialog.agent-search-info h2{margin:0 0 10px;font-size:18px}
    dialog.agent-search-info p{margin:0 0 10px;font-size:13.5px;line-height:1.7;color:var(--sub)}
    dialog.agent-search-info strong{color:var(--ink)}
    dialog.agent-search-info-foot{display:flex;justify-content:flex-end;margin-top:6px}
    dialog.agent-search-info-foot button{height:34px;padding:0 16px;border-radius:9px;background:var(--primary);color:var(--on-primary);font-size:13.5px}
  `;
  document.head.appendChild(style);

  document.addEventListener('click', (event) => {
    if (event.target.closest('.nav-item[data-id="new"], #phone-new')) window.activeProjectId = null;
  }, true);

  (async () => {
    try {
      await loadPreferences();
      if (!wails && typeof window.selectSettings === 'function') window.selectSettings(window.smCurrent || 'general');
    } catch (error) {
      toast('读取设置失败：' + String(error));
    }
  })();

  window.__task6 = {
    prefs: () => prefs,
    reloadPreferences: loadPreferences,
    refreshProjects,
    projects: () => realProjects,
    queue,
    reloadMemories
  };
})();
