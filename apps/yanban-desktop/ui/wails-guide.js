/* Go/Wails 版新手引导 + 账号登录桥（登录 → 连接助理 → 设置模型）。
 *
 * 旧 Tauri 版由 task12-bridge.js 提供 __t12；Go 版没有 __TAURI__，
 * 这里按同一契约补上，并接真登录后端 /migration/wechat/qr：
 *   - 微信扫码：向云端申请小程序码（JPEG）、轮询确认、会话由 Go
 *     后端加密落盘并自动刷新续期，前端永远拿不到令牌；
 *   - 账号密码登录/注册走同一会话；
 *   - 登录后昵称还是云端默认「微信用户xxxx」或没头像时，就地
 *     引导设头像昵称（桌面直接上传云端，与小程序同一份资料，
 *     不依赖小程序新版是否已发布），可跳过、之后在设置里改；
 *   - 侧栏昵称/头像随登录态同步；已登录时启动不再弹登录段。
 */
(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;

  const $ = (selector) => document.querySelector(selector);
  const $$ = (selector) => Array.from(document.querySelectorAll(selector));

  async function onboarding(options) {
    const reply = await fetch('/migration/onboarding', { cache: 'no-store', ...options });
    if (!reply.ok) throw new Error('引导状态读写失败（HTTP ' + reply.status + '）');
    return reply.json();
  }
  const getState = () => onboarding({ method: 'GET' });
  const post = (action, stage) => onboarding({
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(stage ? { action, stage } : { action }),
  });

  /* ---------- 登录后端 ---------- */
  let sessionView = null; // 最近一次 /migration/wechat/qr 的视图（无令牌）
  let qrTimer = null;
  let qrGeneration = 0;

  async function auth(action, extra) {
    const reply = await fetch('/migration/wechat/qr', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ Action: action, ...(extra || {}) }),
      cache: 'no-store',
    });
    const data = await reply.json().catch(() => ({}));
    if (!reply.ok) throw new Error(data.error || ('登录服务暂时不可用（HTTP ' + reply.status + '）'));
    sessionView = data;
    renderSidebar(data);
    return data;
  }
  async function authState() {
    const reply = await fetch('/migration/wechat/qr', { cache: 'no-store' });
    if (!reply.ok) throw new Error('登录状态读取失败');
    sessionView = await reply.json();
    renderSidebar(sessionView);
    return sessionView;
  }

  function renderSidebar(view) {
    const logged = view && view.state === 'confirmed';
    const name = logged ? (view.nickname || view.account || '已登录') : '未登录';
    $$('.nickname').forEach((node) => { node.textContent = name; });
    const button = $('#settingsBtn');
    if (button) button.setAttribute('aria-label', name + '，打开菜单');
    $$('.settings-btn .avatar').forEach((span) => {
      if (logged && view.avatar) {
        let img = span.querySelector('img');
        if (!img) { img = document.createElement('img'); img.alt = '头像'; span.replaceChildren(img); }
        if (img.getAttribute('src') !== view.avatar) img.src = view.avatar;
      } else if (span.querySelector('img')) {
        span.innerHTML = '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="8" r="4"/><path d="M4 21c1.5-4 5-6 8-6s6.5 2 8 6"/></svg>';
      }
    });
    const input = $('#accountNickname');
    if (input && logged && document.activeElement !== input) input.value = view.nickname || '';
  }

  function qrStatus(text, kind) {
    const node = $('#loginQrStatus');
    if (!node) return;
    node.textContent = text;
    node.className = 'login-qr-status' + (kind ? ' ' + kind : '');
  }

  function stopQrPolling() {
    qrGeneration += 1;
    if (qrTimer) { clearTimeout(qrTimer); qrTimer = null; }
  }

  function loginOverlayOpen() {
    const overlay = $('#loginOverlay');
    return !!(overlay && overlay.classList.contains('open'));
  }

  async function startQr() {
    const generation = ++qrGeneration;
    qrStatus('正在向云端申请登录二维码…');
    let view;
    try {
      view = await auth('start');
    } catch (error) {
      if (generation === qrGeneration && loginOverlayOpen()) {
        qrStatus(String(error.message || error) + '。点二维码重试，或先关闭跳过。', 'error');
      }
      return;
    }
    if (generation !== qrGeneration || !loginOverlayOpen()) return;
    renderQr(view, generation);
  }

  function renderQr(view, generation) {
    const box = $('#loginQr');
    if (view.state === 'pending' && /^data:image\/(png|jpeg);base64,[A-Za-z0-9+/=]+$/.test(view.image || '')) {
      if (box) box.innerHTML = '<img src="' + view.image + '" alt="微信扫码登录二维码">';
      qrStatus('打开微信扫一扫，进入「研伴AI助手」小程序确认登录');
      qrTimer = setTimeout(() => pollQr(generation), 1400);
    } else if (view.state === 'confirmed') {
      onLoggedIn(view);
    } else if (view.state === 'unconfigured') {
      qrStatus('微信登录还没开通：登录服务未配置。可先关闭跳过。', 'error');
    } else {
      qrStatus('二维码已过期，点二维码刷新后重扫', 'error');
      if (box) box.innerHTML = '';
    }
  }

  async function pollQr(generation) {
    if (generation !== qrGeneration || !loginOverlayOpen()) return;
    let view;
    try {
      view = await auth('poll');
    } catch (error) {
      if (generation === qrGeneration && loginOverlayOpen()) {
        qrStatus('暂时连不上登录服务，正在重试…', 'error');
        qrTimer = setTimeout(() => pollQr(generation), 2500);
      }
      return;
    }
    if (generation !== qrGeneration || !loginOverlayOpen()) return;
    renderQr(view, generation);
  }

  /* 登录成功：标记引导、同步侧栏；资料不全就地设头像昵称，
     齐全（或跳过）后进入连接助理段。 */
  function onLoggedIn(view) {
    stopQrPolling();
    renderSidebar(view);
    post('mark', 'login').catch(() => {});
    const box = $('#loginQr');
    if (box && view.avatar) box.innerHTML = '<img src="' + view.avatar + '" alt="头像">';
    if (view.needs_profile) {
      showProfileSetup(view);
      return;
    }
    qrStatus('已登录：' + (view.nickname || view.account || '') +
      (view.persisted ? '' : '（本机没能保存登录，重启后需重新登录）'), 'ok');
    setTimeout(() => {
      if (loginOverlayOpen() && typeof window.closeLoginAndGuide === 'function') window.closeLoginAndGuide();
    }, 900);
  }

  function showProfileSetup(view) {
    const right = $('.login-right');
    if (!right) return;
    qrStatus('登录成功。设一下头像和昵称，桌面与小程序共用同一份资料。', 'ok');
    let form = $('#loginProfileForm');
    if (!form) {
      form = document.createElement('div');
      form.id = 'loginProfileForm';
      form.style.cssText = 'margin-top:14px;display:grid;gap:10px;justify-items:center;width:100%';
      form.innerHTML =
        '<label style="display:flex;align-items:center;gap:10px;cursor:pointer">' +
        '<span id="loginProfileAvatar" style="width:52px;height:52px;border-radius:50%;background:var(--input);display:inline-flex;align-items:center;justify-content:center;overflow:hidden;color:var(--sub)">头像</span>' +
        '<span style="font-size:13px;color:var(--sub)">点这里选头像图片（PNG/JPG，2MB 内）</span>' +
        '<input id="loginProfileFile" type="file" accept="image/png,image/jpeg" hidden></label>' +
        '<input id="loginProfileNickname" maxlength="60" placeholder="填写昵称" aria-label="昵称" ' +
        'style="width:220px;padding:9px 12px;border:1px solid var(--border);border-radius:10px;background:var(--card);color:var(--ink)">' +
        '<div style="display:flex;gap:10px"><button type="button" id="loginProfileSave" class="btn btn-primary">保存并继续</button>' +
        '<button type="button" id="loginProfileSkip" class="btn btn-ghost btn-sm">先跳过</button></div>' +
        '<div id="loginProfileError" role="alert" style="font-size:12.5px;color:#E5484D"></div>';
      right.appendChild(form);
      $('#loginProfileFile').addEventListener('change', onPickAvatar);
      $('#loginProfileSave').addEventListener('click', onSaveProfile);
      $('#loginProfileSkip').addEventListener('click', () => {
        form.remove();
        if (typeof window.closeLoginAndGuide === 'function') window.closeLoginAndGuide();
      });
    }
    const nickname = $('#loginProfileNickname');
    if (nickname && view.nickname && !/^微信用户....$/.test(view.nickname)) nickname.value = view.nickname;
    if (view.avatar) renderProfileAvatar(view.avatar);
    if (nickname) nickname.focus();
  }

  function renderProfileAvatar(dataUrl) {
    const span = $('#loginProfileAvatar');
    if (span) span.innerHTML = '<img src="' + dataUrl + '" alt="头像" style="width:100%;height:100%;object-fit:cover">';
  }

  let pendingAvatar = null; // {extension, bytes_base64, dataUrl}
  function onPickAvatar(event) {
    const file = event.target.files && event.target.files[0];
    const error = $('#loginProfileError');
    if (!file) return;
    if (file.size > 2 * 1024 * 1024) {
      if (error) error.textContent = '头像超过 2MB，请换一张较小的图片';
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const dataUrl = String(reader.result || '');
      const match = dataUrl.match(/^data:image\/(png|jpeg);base64,(.+)$/);
      if (!match) {
        if (error) error.textContent = '头像仅支持 PNG/JPG 图片';
        return;
      }
      pendingAvatar = { extension: match[1] === 'jpeg' ? 'jpg' : 'png', bytes_base64: match[2], dataUrl };
      renderProfileAvatar(dataUrl);
      if (error) error.textContent = '';
    };
    reader.readAsDataURL(file);
  }

  async function onSaveProfile() {
    const error = $('#loginProfileError');
    const save = $('#loginProfileSave');
    const nickname = ($('#loginProfileNickname') || {}).value || '';
    if (save) save.disabled = true;
    try {
      let view = sessionView;
      if (pendingAvatar) {
        view = await auth('set_avatar', { extension: pendingAvatar.extension, bytes_base64: pendingAvatar.bytes_base64 });
        pendingAvatar = null;
      }
      if (nickname.trim()) view = await auth('set_nickname', { nickname: nickname.trim() });
      const form = $('#loginProfileForm');
      if (form) form.remove();
      onLoggedIn(view);
    } catch (e) {
      if (error) error.textContent = String(e.message || e);
    } finally {
      if (save) save.disabled = false;
    }
  }

  function otherSurfaceOpen() {
    return ['settingsOverlay', 'asstGuideOverlay', 'setupOverlay', 'memOverlay', 'searchOverlay', 'plugOverlay']
      .some((id) => { const node = document.getElementById(id); return node && node.classList.contains('open'); });
  }

  async function showLogin() {
    const overlay = $('#loginOverlay');
    if (!overlay) return;
    const settings = $('#settingsOverlay');
    if (settings && settings.classList.contains('open')) {
      if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
      else settings.classList.remove('open');
    }
    if (typeof window.setLoginMode === 'function') window.setLoginMode('pwd');
    const error = $('#loginError');
    if (error) error.textContent = '';
    const form = $('#loginProfileForm');
    if (form) form.remove();
    overlay.classList.add('open');
    const account = $('#loginAccount');
    if (account) account.focus();
    // 已登录就别再出二维码：直接确认/补资料；未登录申请新码轮询。
    try {
      const view = await authState();
      if (!loginOverlayOpen()) return;
      if (view.state === 'confirmed') { onLoggedIn(view); return; }
    } catch (e) { /* 状态读不到就走申请二维码，失败会在状态区如实显示 */ }
    if (loginOverlayOpen()) void startQr();
  }

  // 点二维码手动刷新（过期/失败后）；关弹窗停轮询，不白烧云端额度。
  document.addEventListener('click', (event) => {
    if (event.target.closest && event.target.closest('#loginQr') && loginOverlayOpen()) {
      if (!sessionView || sessionView.state !== 'confirmed') void startQr();
    }
    if (event.target.closest && event.target.closest('#loginClose')) stopQrPolling();
    // 设置·账号页：头像/登录/退出走同一登录后端。
    const target = event.target.closest ? event.target : null;
    if (target && target.closest('#accountAvatarBtn')) {
      const file = $('#accountAvatarFile');
      if (file) file.click();
    }
    if (target && target.closest('#accountLoginBtn, #devicesLoginBtn')) void showLogin();
    if (target && target.closest('#accountLogoutBtn')) {
      void window.__t12.logout().then(() => {
        const main = $('#settingsMain');
        if (main && typeof window.smAccountHtml === 'function') main.innerHTML = window.smAccountHtml();
      }).catch((e) => { if (typeof window.toast === 'function') window.toast(String(e.message || e)); });
    }
  }, true);
  document.addEventListener('change', (event) => {
    if (event.target.id !== 'accountAvatarFile') return;
    const file = event.target.files && event.target.files[0];
    if (!file) return;
    void window.__t12.setAvatarFile(file).then(() => {
      if (typeof window.toast === 'function') window.toast('头像已保存并同步云端');
      const main = $('#settingsMain');
      if (main && typeof window.smAccountHtml === 'function') main.innerHTML = window.smAccountHtml();
    }).catch((e) => { if (typeof window.toast === 'function') window.toast(String(e.message || e)); });
  }, true);
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') stopQrPolling();
  }, true);

  async function submitLogin() {
    const mode = window.loginMode === 'reg' ? 'register' : 'password_login';
    const account = mode === 'register'
      ? (($('#regAccount') || {}).value || '')
      : (($('#loginAccount') || {}).value || '');
    const password = mode === 'register'
      ? (($('#regPassword') || {}).value || '')
      : (($('#loginPassword') || {}).value || '');
    const error = $('#loginError');
    const submit = $('#loginSubmit');
    if (mode === 'register') {
      const confirm = ($('#regConfirm') || {}).value || '';
      if (password !== confirm) {
        if (error) error.textContent = '两次输入的密码不一致';
        return;
      }
    }
    if (submit) submit.disabled = true;
    try {
      const view = await auth(mode, { account: account.trim(), password });
      if (error) error.textContent = '';
      onLoggedIn(view);
    } catch (e) {
      if (error) error.textContent = String(e.message || e);
    } finally {
      if (submit) submit.disabled = false;
    }
  }

  window.__t12 = {
    markOnboarding: (stage) => post('mark', stage),
    skipOnboarding: (stage) => post('skip', stage),
    restartOnboarding: async () => {
      try {
        return await post('restart');
      } catch (error) {
        if (typeof window.toast === 'function') window.toast(String(error && error.message || error));
        return null;
      }
    },
    getSession: () => (sessionView && sessionView.state === 'confirmed'
      ? { logged_in: true, nickname: sessionView.nickname || '', avatar: sessionView.avatar || '', needs_profile: !!sessionView.needs_profile }
      : null),
    showLogin,
    submitLogin,
    // 设置·账号页改昵称：登录后同步云端；未登录如实提示，不假装保存。
    setNickname: async (nickname) => {
      const view = await auth('set_nickname', { nickname });
      if (typeof window.toast === 'function') window.toast('昵称已保存并同步云端');
      return view;
    },
    setAvatarFile: async (file) => {
      if (!file || file.size > 2 * 1024 * 1024) throw new Error('头像仅支持 2MB 以内的 PNG/JPG 图片');
      const dataUrl = await new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result || ''));
        reader.onerror = () => reject(new Error('头像读取失败'));
        reader.readAsDataURL(file);
      });
      const match = dataUrl.match(/^data:image\/(png|jpeg);base64,(.+)$/);
      if (!match) throw new Error('头像仅支持 PNG/JPG 图片');
      return auth('set_avatar', { extension: match[1] === 'jpeg' ? 'jpg' : 'png', bytes_base64: match[2] });
    },
    logout: async () => {
      const view = await auth('forget');
      if (typeof window.toast === 'function') window.toast('已退出登录');
      return view;
    },
    refreshSession: () => authState(),
  };

  /* 启动：先同步登录态到侧栏；已登录则登录段视为完成，
     否则按引导状态打开未完成的第一段。 */
  (async () => {
    let view = null;
    try { view = await authState(); } catch (e) { view = null; }
    let state = null;
    try { state = await getState(); } catch (e) { state = null; }
    if (otherSurfaceOpen()) return;
    const skipped = state && Array.isArray(state.skipped) ? state.skipped : [];
    if (view && view.state === 'confirmed') {
      if (state && !state.login_done) post('mark', 'login').catch(() => {});
      if (state && !state.assistant_done && !skipped.includes('assistant')) {
        if (typeof window.openAsstGuide === 'function') window.openAsstGuide();
      } else if (state && !state.model_done && !skipped.includes('model')) {
        if (typeof window.openSetupWizard === 'function') window.openSetupWizard();
      }
      return;
    }
    if (!state) { void showLogin(); return; }
    if (!state.login_done && !skipped.includes('login')) void showLogin();
    else if (!state.assistant_done && !skipped.includes('assistant')) {
      if (typeof window.openAsstGuide === 'function') window.openAsstGuide();
    } else if (!state.model_done && !skipped.includes('model')) {
      if (typeof window.openSetupWizard === 'function') window.openSetupWizard();
    }
  })();
})();
