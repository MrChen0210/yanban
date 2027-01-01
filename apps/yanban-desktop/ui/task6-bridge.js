// Task 6 settings, memory, data-management and project-page bridge.
// All persistence and enforcement live in Go; this file only binds the
// reference UI to the real backend commands (via __yanbanWails).
(() => {
  'use strict';
  const wails = window.__yanbanWails;
  if (!wails) return;
  const invoke = (cmd, args) => wails.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const status = (message) => { const node = $('#settings-save-status'); if (node) node.textContent = String(message); };

  let prefs = null;
  let importFileState = null; // 已选备份文件存模块级: 设置页重渲染/重初始化不丢
  let saveChain = Promise.resolve();
  let realProjects = [];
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
    wbGeneral.theme = prefs.appearance === 'dark' ? 'ZCode 暗色' : '淡蓝浅色';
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
        window.dispatchEvent(new CustomEvent('yanban:prefs-changed', { detail: { prefs } }));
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
      case 'theme': return { appearance: (value === 'ZCode 暗色' || value === '深色') ? 'dark' : 'light' };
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
      if (key === 'agentControl') {
        // 电脑操控开关接 Go /migration/computer-control 真授权：
        // 开启前确认，失败回滚界面，不只存偏好冒充已授权。
        const apply = async () => {
          try {
            const st = await window.__yanbanInvoke('agent_control_authorize', { enabled: on });
            await persistPref((draft) => { draft.agent_control = on; });
            toast(on
              ? (st && st.driver_available ? '电脑操控已授权（待命，未开始捕获）' : '电脑操控已授权，但当前驱动不可用：' + ((st && st.driver_reason) || '后端未报告原因'))
              : '电脑操控已取消授权');
            refreshAgentControlStatus();
          } catch (error) {
            wbGeneral.agentControl = !on;
            applyPrefsToWb();
            toast('电脑操控授权失败，已恢复原设置：' + String(error && error.message || error));
          }
        };
        if (on && typeof window.showModal === 'function') {
          window.showModal({
            title: '开启电脑操控？',
            text: '开启后研伴获得电脑操控授权：任务执行时可能会截屏或读取窗口内容，危险动作会先请你确认，你可以随时在这里关闭。',
            okText: '开启授权',
          }).then((ok) => { if (ok) apply(); else { wbGeneral.agentControl = false; applyPrefsToWb(); } });
        } else apply();
        return;
      }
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
    if (key === 'file') {
      // 保存偏好后 Go 写 HKCU 注册表注册可选打开方式；设为默认
      // 须在 Windows 默认应用设置里确认，文案如实给下一步。
      const mutation = mappedMutation('file', wbGeneral.file);
      persistPref((draft) => Object.assign(draft, mutation))
        .then(() => toast(mutation.file_open === 'none'
          ? '已移除研伴的文件打开方式注册'
          : '已注册为可选打开方式；设为默认请到 Windows 设置 · 应用 · 默认应用里选研伴'))
        .catch(() => {});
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
    // Go 版 preferences 已含设置页全部字段（旧存档由后端补默认值），
    // 整包回填，开关/选项重启后保持。
    applyPrefsToWb();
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
    // 字号走与外观设置页相同的保存接口，并保留当前主题，
    // 避免只改字号把 appearance 冲掉。
    const appearance = prefs && prefs.appearance === 'dark' ? 'dark' : 'light';
    fetch('/migration/preferences', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ appearance, font_scale: step }) })
      .then((reply) => { if (!reply.ok) throw new Error('HTTP ' + reply.status); return reply.json(); })
      .then((saved) => { prefs = Object.assign({}, prefs, saved); setStatus('字体大小已保存'); })
      .catch((error) => toast('字体大小保存失败：' + String(error && error.message ? error.message : error)));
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
      (window.__YANBAN_PREVIEW_DEMO__
        ? '<div class="wb-row"><div><div class="wb-label">手机号</div><div class="wb-desc">未绑定 · 可绑定手机号用于登录与安全验证</div></div>' +
          '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" type="button" data-preview-act="绑定手机号">绑定</button></div></div>'
        : '<div class="wb-row"><div><div class="wb-label">手机号</div><div class="wb-desc">未绑定 · 手机号绑定即将推出，当前可用微信或邮箱登录</div></div>' +
          '<div class="wb-ctrl"><button class="wb-btn-outline btn btn-secondary" disabled title="手机号绑定即将推出">绑定即将推出</button></div></div>') +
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
          await invoke('memory_conflict_resolve', { id: record.id, content: record.content });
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
      '<div class="wb-card">' + wbRowHtml('经济模式', '开启后在模型选择时优先低价通道，并把默认模型切到实际可用的低价模型。', wbSwitchHtml('agentEconomy', '经济模式')) + '</div>' +
      '<div class="agent-cap"><span>电脑操控</span><span class="agent-beta">Beta</span></div>' +
      '<div class="wb-card">' +
      wbRowHtml('电脑应用操控', '开启即向 Go 后端授权电脑操控（待命不捕获，危险动作先确认）。使用过程中可能会截屏或读取窗口内容，可随时关闭收回授权。', wbSwitchHtml('agentControl', '电脑应用操控')) +
      '<div class="agent-installed" data-agent-control-status>正在读取电脑操控后端状态…</div>' +
      wbRowHtml('禁止研伴操作的应用', '电脑操控截屏或操作前会核对前台应用，命中列表直接拒绝。', '<button class="wb-btn-outline btn btn-secondary" data-agent-add>添加应用</button>') +
      '<div class="agent-blocked-add" id="agentBlockedAdd" hidden><input id="agentBlockedName" maxlength="80" placeholder="输入应用名称，例如：微信" aria-label="禁止操作的应用名称"><button class="wb-btn-outline btn btn-secondary" id="agentBlockedConfirm">添加</button></div>' +
      '<div data-agent-blocked>' + agentBlockedHtml() + '</div>' +
      '</div></div>';
  };

  // 智能体页电脑操控状态行：读 Go 真状态（授权/阶段/驱动），
  // 读不到如实显示，不写「插件未接入」旧文案。
  function refreshAgentControlStatus() {
    const node = document.querySelector('[data-agent-control-status]');
    if (!node) return;
    window.__yanbanInvoke('agent_control_status').then((st) => {
      node.textContent = '后端状态：' + (st.authorized ? '已授权' : '未授权') +
        ' · 阶段 ' + (st.phase || '未知') +
        ' · 驱动' + (st.driver_available ? '可用' : '不可用' + (st.driver_reason ? '（' + st.driver_reason + '）' : '')) +
        ' · ' + (st.capturing ? '正在捕获' : '未捕获') +
        ' · 模式 ' + ({plan:'只规划',background:'后台',foreground:'真鼠标键盘',explain:'只讲解'}[st.mode] || st.mode || '真鼠标键盘') +
        (st.paused ? ' · 已暂停接管' : '') + '。';
      if (typeof wbGeneral !== 'undefined' && wbGeneral.agentControl !== !!st.authorized) {
        wbGeneral.agentControl = !!st.authorized;
      }
    }).catch((error) => {
      node.textContent = '电脑操控状态读取失败：' + String(error && error.message || error);
    });
  }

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
          '<p>搜索范围以已连接来源为准。</p>' +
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
    refreshAgentControlStatus();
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
      smRow('清除对话历史', '删除全部对话；清除前自动备份，项目、设置、记忆与知识库保留。', '<button class="sm-btn danger btn btn-danger" id="task6HistoryClear">清除</button>') +
      '<div class="wb-card"><div class="wb-cap">导入数据</div><div class="wb-row"><div style="flex:1">' +
      '<div class="wb-desc">选择导出的备份压缩包（.zip）；先校验预览，确认后恢复，恢复前自动备份当前数据。</div>' +
      '<div style="margin-top:8px;display:flex;gap:8px;align-items:center;flex-wrap:wrap"><button class="sm-btn btn btn-secondary" id="task6ImportPick">选择备份文件</button>' +
      '<span id="task6ImportName" class="wb-desc">还没选择文件</span>' +
      '<input type="file" id="task6ImportFile" accept=".zip,application/zip" hidden aria-label="选择备份文件"></div>' +
      '<details style="margin-top:8px"><summary class="wb-desc">也可以填本机路径</summary>' +
      '<input id="task6ImportPath" style="width:100%;margin-top:8px" placeholder="例如 D:\\备份\\研伴数据-20261228.zip" aria-label="备份文件路径"></details>' +
      '<div style="margin-top:8px"><button class="sm-btn btn btn-secondary" id="task6ImportBtn">校验并导入</button></div>' +
      '<div id="task6ImportOut" class="wb-desc" style="margin-top:8px;white-space:pre-wrap;word-break:break-all"></div></div></div></div>' +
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
    const historyClear = $('#task6HistoryClear', root);
    if (historyClear) historyClear.onclick = async () => {
      const answer = typeof window.showModal === 'function'
        ? await window.showModal({ title: '清除对话历史？', text: '将删除全部对话，并先自动备份。请输入「清除」确认。', input: true, placeholder: '输入「清除」确认', okText: '确认清除', danger: true })
        : null;
      if (answer === null || answer === undefined) return;
      if (String(answer).trim() !== '清除') { toast('未输入「清除」，已取消'); return; }
      historyClear.disabled = true;
      try {
        const result = await window.__yanbanInvoke('history_clear', { scope: 'all', confirm: '清除' });
        toast('已清除 ' + result.removed_tasks + ' 个对话；备份：' + result.backup_path);
        window.archivedTasks = [];
        refreshArchivedList(document);
        setTimeout(() => window.location.reload(), 800);
      } catch (error) { toast(String(error && error.message || error)); historyClear.disabled = false; }
    };
    const pickBtn = $('#task6ImportPick', root), fileInput = $('#task6ImportFile', root);
    const paintImportName = () => {
      const nameEl = $('#task6ImportName', root);
      if (nameEl) nameEl.textContent = importFileState ? ('已选择：' + importFileState.name) : '还没选择文件';
    };
    if (pickBtn && fileInput) {
      pickBtn.onclick = () => fileInput.click();
      fileInput.onchange = () => {
        importFileState = (fileInput.files && fileInput.files[0]) || null;
        paintImportName();
      };
      paintImportName();
    }
    const fileToBase64 = async (file) => {
      const buf = new Uint8Array(await file.arrayBuffer());
      let bin = '';
      for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode.apply(null, buf.subarray(i, i + 0x8000));
      return btoa(bin);
    };
    const importBtn = $('#task6ImportBtn', root);
    if (importBtn) importBtn.onclick = async () => {
      const path = ($('#task6ImportPath', root).value || '').trim();
      const out = $('#task6ImportOut', root);
      const importFile = importFileState || (fileInput && fileInput.files && fileInput.files[0]) || null;
      if (!importFile && !path) { toast('请先点「选择备份文件」选一个 .zip 备份'); return; }
      importBtn.disabled = true;
      try {
        const bytesArgs = importFile ? { name: importFile.name, base64: await fileToBase64(importFile) } : null;
        const preview = bytesArgs
          ? await window.__yanbanInvoke('data_import_preview_bytes', bytesArgs)
          : await window.__yanbanInvoke('data_import_validate', { path });
        const detail = preview && typeof preview === 'object'
          ? Object.entries(preview).filter(([, v]) => ['string', 'number', 'boolean'].includes(typeof v))
              .map(([k, v]) => k + '：' + v).join('\n')
          : String(preview || '');
        out.textContent = '校验结果：\n' + (detail || '后端未返回明细');
        const ok = typeof window.showModal === 'function'
          ? await window.showModal({ title: '导入并恢复？', text: '将按该备份恢复数据并覆盖当前数据，恢复前自动备份。', okText: '导入恢复', danger: true })
          : false;
        if (!ok) { out.textContent += '\n已取消导入。'; return; }
        const result = bytesArgs ? await window.__yanbanInvoke('data_import_apply', bytesArgs) : await window.__yanbanInvoke('data_import_restore', { path });
        toast('导入恢复完成：恢复 ' + ((result && result.restored_count) || 0) + ' 个文件（失败会自动回滚）');
        setTimeout(() => window.location.reload(), 800);
      } catch (error) {
        out.textContent = '导入失败：' + String(error && error.message || error);
      } finally { importBtn.disabled = false; }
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
    const projects = await invoke('project_list');
    realProjects = (Array.isArray(projects) ? projects : (projects && (projects.projects || projects.items)) || []).filter((project) => project && project.id !== 'default-project');
  }

  function projectDate(ms) {
    if (!ms) return '刚刚';
    return new Date(ms).toLocaleDateString('zh-CN');
  }

  window.renderProjects = function () {
    const body = $('#projBody');
    if (!body) return;
    // 已整体归档的项目不在项目卡片列表显示，在「已归档 → 项目归档」集中管理
    const visibleProjects = realProjects.filter((project) => !(window.YanbanArchive && window.YanbanArchive.isProjectArchived(project.id)));
    if (!visibleProjects.length) {
      const archCount = realProjects.length;
      body.innerHTML = '<div class="proj-empty"><span class="proj-illus">' + PROJ_ILLUS + '</span>' +
        '<h2>' + (archCount ? '当前项目均已归档' : '想要创建项目吗？') + '</h2>' +
        '<p>' + (archCount ? '共 ' + archCount + ' 个已归档项目，可在归档中心取消归档恢复。' : '创建项目并配置描述与项目指令。') + '</p>' +
        (archCount ? '<button class="proj-empty-btn btn btn-secondary" type="button" data-open-archive-center="projects" style="margin-right:8px">查看已归档</button>' : '') +
        '<button class="proj-empty-btn btn btn-primary" data-proj-new>新建项目</button></div>';
      return;
    }
    const query = (projState.query || '').trim().toLowerCase();
    const list = visibleProjects.filter((project) => !query || (project.name + ' ' + project.description).toLowerCase().includes(query));
    list.sort((a, b) => projState.sort === 'name' ? a.name.localeCompare(b.name, 'zh-Hans-CN') : (b.updated_at_ms - a.updated_at_ms));
    if (!list.length) { body.innerHTML = '<div class="proj-no-result">没有找到匹配的项目</div>'; return; }
    body.innerHTML = '<div class="proj-grid">' + list.map((project) => {
      const open = projState.openId === project.id;
      const sessionHtml = open ? '<div class="task6-proj-detail">' +
        '<div class="task6-proj-instructions"><strong>项目指令</strong><p>' + escHtml(project.instructions || '未设置自定义指令') + '</p></div>' +
        '</div>' : '';
      return '<article class="proj-card' + (open ? ' open' : '') + '" data-proj-card="' + project.id + '" tabindex="0">' +
        '<button class="proj-more' + (projState.menuId === project.id ? ' open' : '') + '" data-proj-more="' + project.id + '" title="更多选项" aria-label="「' + escHtml(project.name) + '」的更多选项" aria-haspopup="menu" aria-expanded="' + (projState.menuId === project.id ? 'true' : 'false') + '">' + ICONS.dots + '</button>' +
        '<div class="proj-menu' + (projState.menuId === project.id ? ' open' : '') + '" role="menu">' +
        '<button data-proj-orch="' + project.id + '" role="menuitem">项目窗口与群聊</button>' +
        '<button data-proj-rename="' + project.id + '" role="menuitem">重命名</button>' +
        '<button data-proj-archive="' + project.id + '" role="menuitem">归档</button>' +
        '<button class="danger" data-proj-delete="' + project.id + '" role="menuitem">删除</button></div>' +
        '<div class="proj-card-top"><span class="proj-folder">' + ICONS.folder + '</span><h3>' + escHtml(project.name) + '</h3></div>' +
        '<p class="proj-desc">' + escHtml(project.description || '暂无描述') + '</p>' +
        '<div class="proj-meta">更新于 ' + projectDate(project.updated_at_ms) + '</div>' + sessionHtml + '</article>';
    }).join('') + '</div>';
  };

  window.__projCloseMenu = function () { projState.menuId = null; };

  window.openProjects = async function () {
    setActiveNav('projects');
    try { await refreshProjects(); } catch (error) { toast(String(error)); showView("projects"); $("#projBody").textContent = String(error); return; }
    renderProjects();
    showView('projects');
    $('#scroll').scrollTop = 0;
    if (window.innerWidth <= 760) $('#sidebar').classList.add('hidden');
  };

  window.openProjModal = function (editing) {
    if (window.__pjwOpenModal && window.__pjwOpenModal !== window.openProjModal) return window.__pjwOpenModal(editing);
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
    const orch = event.target.closest('[data-proj-orch]');
    if (orch) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === orch.dataset.projOrch);
      projState.menuId = null;
      if (window.hydrateProjectMeta && project) window.hydrateProjectMeta(project);
      window.__orchProjects = realProjects;
      renderProjects();
      if (project && window.__orchOpen) {
        window.__orchRenderProjects = renderProjects;
        window.__orchOpen(project);
      } else {
        toast('项目群模块未加载');
      }
      return;
    }
    const roles = event.target.closest('[data-proj-roles]');
    if (roles) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === roles.dataset.projRoles);
      projState.menuId = null; renderProjects();
      if (project && window.__yanbanProjectRoles) window.__yanbanProjectRoles(project);
      return;
    }
    const rename = event.target.closest('[data-proj-rename]');
    if (rename) {
      event.preventDefault(); event.stopImmediatePropagation();
      const project = realProjects.find((item) => item.id === rename.dataset.projRename);
      projState.menuId = null;
      if (project && window.hydrateProjectMeta) window.hydrateProjectMeta(project);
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
      const project = realProjects.find((item) => item.id === card.dataset.projCard);
      window.activeProjectId = card.dataset.projCard;
      if (project && window.__orchOpen) {
        if (window.hydrateProjectMeta) window.hydrateProjectMeta(project);
        window.__orchProjects = realProjects;
        window.__orchOpen(project);
      }
    }
  }, true);

  const projectForm = $('#projForm');
  if (projectForm) projectForm.addEventListener('submit', async (event) => {
    if (window.__projWizardSubmit) { event.preventDefault(); event.stopImmediatePropagation(); await window.__projWizardSubmit(event); return; }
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
    window.sendMessage = async function (text, chips, attachments) {
      const flow = window.__yanbanFlow || {};
      let snapshot = null;
      try { snapshot = await invoke('session_state'); } catch (error) { /* send below reports */ }
      const current = snapshot && snapshot.tasks ? snapshot.tasks.find((task) => task.id === snapshot.current_task_id) : null;
      const running = current && ['running','queued'].includes(current.state); // paused: baseSend starts a new task; queueing would never flush
      if (running && flow.queue === 'queue') {
        queue.push({ text: String(text || ''), chips, attachments });
        renderQueueNote();
        toast('已加入发送队列，当前任务完成后自动发送');
        return true;
      }
      if (running && flow.queue === 'immediate') {
        try { await invoke('cancel_task', { taskId: current.id }); } catch (error) { toast(String(error)); return false; }
        await new Promise((resolve) => setTimeout(resolve, 250));
      }
      return baseSend(text, chips, attachments);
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

  // 排队消息在当前对话结束（index 派发 yanban:task-done）后逐条发出。
  window.addEventListener('yanban:task-done', () => {
    if (!queue.length) return;
    const next = queue.shift();
    renderQueueNote();
    setTimeout(() => { if (typeof window.sendMessage === 'function') window.sendMessage(next.text, next.chips, next.attachments); }, 300);
  });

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
