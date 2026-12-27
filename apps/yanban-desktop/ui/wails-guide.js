/* Go/Wails 版新手引导 + 账号登录桥（登录 → 连接助理 → 设置模型）。
 *
 * 旧 Tauri 版由 task12-bridge.js 提供 __t12；Go 版没有 __TAURI__，
 * 这里按同一契约补上，并接真登录后端 /migration/wechat/qr：
 *   - 微信扫码：向云端申请小程序码（JPEG）、轮询确认、会话由 Go
 *     后端加密落盘并自动刷新续期，前端永远拿不到令牌；
 *   - 账号密码登录/注册走同一会话；
 *   - 微信扫码确认后、进连接助理前，先填邮箱+6 位验证码+密码
 *     绑定（后端契约 email_code_request/email_bind，见
 *     acceptance/FRONTEND-BACKEND-CONTRACT-20261227.md）；已绑邮箱
 *     （email_masked/needs_email_binding=false）不重复填；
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
  let viaWechat = false; // 本次登录刚走微信扫码确认
  let codeTimer = null;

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

  function stopQrPolling() {
    qrGeneration += 1;
    if (qrTimer) { clearTimeout(qrTimer); qrTimer = null; }
  }

  function loginOverlayOpen() {
    const overlay = $('#loginOverlay');
    return !!(overlay && overlay.classList.contains('open'));
  }

  /* 微信登录后是否还要绑邮箱：后端 needs_email_binding 为准；
     后端未回该字段时，刚扫码确认且无 email_masked、未设密码的
     按未绑处理。账号密码登录/注册本身就是邮箱+密码，不重复填。 */
  function needsEmailBinding(view) {
    if (!view || view.state !== 'confirmed') return false;
    if (typeof view.needs_email_binding === 'boolean') return view.needs_email_binding;
    return viaWechat && !view.email_masked && view.password_set !== true;
  }

  /* 登录成功：微信未绑邮箱先绑邮箱；再标记引导、同步侧栏；
     资料不全就地设头像昵称，齐全（或跳过）后进入连接助理段。 */
  function onLoggedIn(view) {
    stopQrPolling();
    renderSidebar(view);
    if (needsEmailBinding(view)) {
      showEmailBind(view);
      return;
    }
    proceedAfterLogin(view);
  }

  function proceedAfterLogin(view) {
    hideEmailBind();
    post('mark', 'login').catch(() => {});
    if (view.needs_profile) {
      showProfileSetup(view);
      return;
    }
    if (typeof window.toast === 'function') {
      window.toast('已连接' + (view.nickname || view.account ? ' · ' + (view.nickname || view.account) : '') +
        (view.persisted ? '' : '（本机没能保存登录，重启后需重新登录）'));
    }
    setTimeout(() => {
      if (loginOverlayOpen() && typeof window.closeLoginAndGuide === 'function') window.closeLoginAndGuide();
    }, 900);
  }

  /* ---------- 微信登录后绑定邮箱（邮箱+验证码+密码） ---------- */
  function setLoginPanels(emailStep) {
    const heading = $('.login-heading');
    if (heading) heading.textContent = emailStep ? '绑定邮箱' : '账号密码登录';
    ['#loginPwdPanel', '#loginRegPanel', '#loginSubmit', '#loginAgree', '.login-switch']
      .forEach((sel) => { const n = $(sel); if (n) n.hidden = emailStep; });
    const panel = $('#loginEmailPanel');
    if (panel) panel.hidden = !emailStep;
    const modal = $('.login-modal');
    if (modal) {
      modal.classList.toggle('bind-only', !!emailStep);
      const wrap = modal.closest('.login-wrap');
      if (wrap) wrap.classList.toggle('bind-only', !!emailStep);
    }
    if (!emailStep && typeof window.setLoginMode === 'function') {
      window.setLoginMode(window.loginMode === 'reg' ? 'reg' : 'pwd');
    }
  }
  function showEmailBind(view) {
    const overlay = $('#loginOverlay');
    if (overlay) overlay.classList.add('open');
    setLoginPanels(true);
    const status = $('#loginQrStatus');
    if (status) { status.textContent = '微信已登录，请在左边绑定邮箱'; status.className = 'login-qr-status ok'; }
    const email = $('#bindEmail');
    if (email) email.focus();
  }
  function hideEmailBind() {
    const panel = $('#loginEmailPanel');
    if (panel && !panel.hidden) setLoginPanels(false);
    if (codeTimer) { clearInterval(codeTimer); codeTimer = null; }
  }
  function bindError(message) {
    const box = $('#bindError');
    if (box) box.textContent = message || '';
  }
  function validEmail(value) { return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value); }

  async function sendEmailCode() {
    const email = (($('#bindEmail') || {}).value || '').trim();
    const btn = $('#bindCodeBtn');
    if (!validEmail(email)) { bindError('请先填写正确的邮箱'); const n = $('#bindEmail'); if (n) n.focus(); return; }
    if (btn) btn.disabled = true;
    bindError('');
    try {
      await auth('email_code_request', { email });
      bindError('');
      if (typeof window.toast === 'function') window.toast('验证码已发送到 ' + email + '，5 分钟内有效');
      let left = 60;
      if (btn) btn.textContent = left + ' 秒后重发';
      if (codeTimer) clearInterval(codeTimer);
      codeTimer = setInterval(() => {
        left -= 1;
        if (left <= 0) {
          clearInterval(codeTimer); codeTimer = null;
          if (btn) { btn.disabled = false; btn.textContent = '发送验证码'; }
        } else if (btn) btn.textContent = left + ' 秒后重发';
      }, 1000);
      const code = $('#bindCode');
      if (code) code.focus();
    } catch (e) {
      // 后端/发信没接通就如实显错，不假装已发送；绑定步不跳过。
      bindError(String(e.message || e));
      if (btn) btn.disabled = false;
    }
  }

  async function submitEmailBind() {
    const email = (($('#bindEmail') || {}).value || '').trim();
    const code = (($('#bindCode') || {}).value || '').trim();
    const password = ($('#bindPassword') || {}).value || '';
    const confirm = ($('#bindConfirm') || {}).value || '';
    const submit = $('#bindSubmit');
    if (!validEmail(email)) { bindError('请填写正确的邮箱'); return; }
    if (!/^\d{6}$/.test(code)) { bindError('请输入邮箱收到的 6 位验证码'); return; }
    if (password.length < 8 || !/[A-Za-z]/.test(password) || !/\d/.test(password)) {
      bindError('密码至少 8 位，并包含字母和数字'); return;
    }
    if (password !== confirm) { bindError('两次输入的密码不一致'); return; }
    if (submit) submit.disabled = true;
    bindError('');
    try {
      const view = await auth('email_bind', { email, code, password });
      viaWechat = false;
      if (typeof window.toast === 'function') window.toast('邮箱已绑定，下次可用邮箱登录');
      onLoggedIn(view);
    } catch (e) {
      bindError(String(e.message || e));
    } finally {
      if (submit) submit.disabled = false;
    }
  }

  /* ---------- 原版引导右栏：微信扫码 ---------- */
  function renderQr(view) {
    const qr = $('#loginQr');
    const status = $('#loginQrStatus');
    if (!qr || !status) return;
    if (view.state === 'pending' && /^data:image\/(png|jpeg);base64,[A-Za-z0-9+/=]+$/.test(view.image || '')) {
      let img = qr.querySelector('img');
      if (!img) { img = document.createElement('img'); img.alt = '微信登录小程序码'; qr.replaceChildren(img); }
      if (img.getAttribute('src') !== view.image) img.src = view.image;
      const left = view.expires ? Math.max(0, Math.round((view.expires - Date.now()) / 1000)) : 0;
      status.textContent = '打开微信扫一扫，在小程序内点击「确认登录研伴」' + (left ? '（' + left + ' 秒内有效）' : '');
      status.className = 'login-qr-status ok';
    } else if (view.state === 'confirmed') {
      status.textContent = '微信已登录';
      status.className = 'login-qr-status ok';
    } else if (view.state === 'unconfigured') {
      qr.replaceChildren();
      status.textContent = '微信登录还没开通：登录服务未配置，暂时不能扫码登录，可先用账号密码登录。';
      status.className = 'login-qr-status error';
    } else if (view.state === 'expired') {
      qr.replaceChildren();
      status.textContent = '二维码已过期或已使用，点二维码框刷新后重扫。';
      status.className = 'login-qr-status error';
    } else {
      status.textContent = view.message || '正在向云端申请登录二维码…';
      status.className = 'login-qr-status';
    }
  }

  async function startWechat() {
    const generation = ++qrGeneration;
    try {
      const view = await auth('start');
      if (generation !== qrGeneration) return;
      renderQr(view);
      if (view.state === 'pending') scheduleQrPoll(generation);
      else if (view.state === 'confirmed') { viaWechat = true; onLoggedIn(view); }
    } catch (e) {
      if (generation !== qrGeneration) return;
      const status = $('#loginQrStatus');
      if (status) { status.textContent = String(e.message || e) + ' 点二维码框可重试。'; status.className = 'login-qr-status error'; }
    }
  }
  function scheduleQrPoll(generation) {
    if (qrTimer) clearTimeout(qrTimer);
    qrTimer = setTimeout(async () => {
      if (generation !== qrGeneration || !loginOverlayOpen()) return;
      try {
        const view = await auth('poll');
        if (generation !== qrGeneration) return;
        renderQr(view);
        if (view.state === 'confirmed') { viaWechat = true; onLoggedIn(view); }
        else if (view.state === 'pending') scheduleQrPoll(generation);
      } catch (e) {
        if (generation !== qrGeneration) return;
        const status = $('#loginQrStatus');
        if (status) { status.textContent = String(e.message || e); status.className = 'login-qr-status error'; }
        scheduleQrPoll(generation);
      }
    }, 1400);
  }

  function showProfileSetup(view) {
    const right = $('.login-left');
    if (!right) return;
    let form = $('#loginProfileForm');
    if (!form) {
      form = document.createElement('div');
      form.id = 'loginProfileForm';
      form.style.cssText = 'margin-top:14px;display:grid;gap:10px;justify-items:center;width:min(360px,100%)';
      form.innerHTML =
        '<label style="display:flex;align-items:center;gap:10px;cursor:pointer">' +
        '<span id="loginProfileAvatar" style="width:52px;height:52px;border-radius:0;background:var(--input);display:inline-flex;align-items:center;justify-content:center;overflow:hidden;color:var(--sub)">头像</span>' +
        '<span style="font-size:13px;color:var(--sub)">点这里选头像图片（PNG/JPG，2MB 内）</span>' +
        '<input id="loginProfileFile" type="file" accept="image/png,image/jpeg" hidden></label>' +
        '<input id="loginProfileNickname" maxlength="60" placeholder="填写昵称" aria-label="昵称" ' +
        'style="width:220px;padding:9px 12px;border:1px solid var(--border);border-radius:0;background:var(--card);color:var(--ink)">' +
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
    // 已微信/账号登录：显示已连接，不重复弹登录框、不出扫码。
    try {
      const view = await authState();
      if (view.state === 'confirmed' && needsEmailBinding(view)) {
        overlay.classList.add('open');
        showEmailBind(view);
        return;
      }
      if (view.state === 'confirmed' && !view.needs_profile) {
        if (typeof window.toast === 'function') {
          window.toast('已连接' + (view.nickname || view.account ? ' · ' + (view.nickname || view.account) : '') + '，无需重新登录');
        }
        return;
      }
      if (view.state === 'confirmed' && view.needs_profile) {
        overlay.classList.add('open');
        showProfileSetup(view);
        return;
      }
    } catch (e) { /* 状态读不到就照常开账号密码登录框 */ }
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
    hideEmailBind();
    overlay.classList.add('open');
    const account = $('#loginAccount');
    if (account) account.focus();
    // 原版引导：左账号密码、右微信扫码；设备页仍不重复扫码。
    void startWechat();
  }

  // 点二维码手动刷新（过期/失败后）；关弹窗停轮询，不白烧云端额度。
  document.addEventListener('click', (event) => {
    if (event.target.closest && event.target.closest('#loginClose')) stopQrPolling();
    // 设置·账号页：头像/登录/退出走同一登录后端。
    const target = event.target.closest ? event.target : null;
    if (target && target.closest('#accountAvatarBtn')) {
      const file = $('#accountAvatarFile');
      if (file) file.click();
    }
    if (target && target.closest('#accountLoginBtn, #devicesLoginBtn')) void showLogin();
    if (target && target.closest('#bindCodeBtn')) void sendEmailCode();
    if (target && target.closest('#bindSubmit')) void submitEmailBind();
    if (target && target.closest('#loginQr') && loginOverlayOpen() &&
        !(sessionView && sessionView.state === 'confirmed')) void startWechat();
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
      viaWechat = false;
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
      ? { logged_in: true, nickname: sessionView.nickname || '', avatar: sessionView.avatar || '', needs_profile: !!sessionView.needs_profile, email_masked: sessionView.email_masked || '', needs_email_binding: needsEmailBinding(sessionView), password_set: sessionView.password_set === true }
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
      if (needsEmailBinding(view)) { void showLogin(); return; }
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
