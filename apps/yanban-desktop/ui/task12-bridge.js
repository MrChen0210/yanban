// Task 12 bridge: real account login, WeChat scene, profile/email/avatar,
// cloud memory sync status and pending-conflict resolution.
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args);
  const $ = (selector, root) => (root || document).querySelector(selector);
  const $$ = (selector, root) => Array.from((root || document).querySelectorAll(selector));
  const toast = (message) => { if (typeof window.toast === 'function') window.toast(String(message)); };
  const esc = (value) => String(value == null ? '' : value).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const call = async (cmd, args) => {
    try { return { ok: true, value: await invoke(cmd, args) }; }
    catch (error) { return { ok: false, error: String(error) }; }
  };

  let session = null;
  let avatarData = '';
  let syncStatus = { enabled: true, logged_in: false, syncing: false, last_sync_ms: 0, pending_conflicts: 0, last_error: '' };
  let mobileStatus = { logged_in: false, syncing: false, last_sync_ms: 0, last_error: '', synced_items: 0, last_poll_ms: 0, last_task_note: '' };
  let wechatActive = false;
  let profileNotice = '';

  function formatTime(ms) {
    if (!ms) return '尚未同步';
    const date = new Date(ms);
    return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
  }

  function pendingText() {
    const count = syncStatus.pending_conflicts || 0;
    return count > 0 ? '有 ' + count + ' 条记忆待确认' : '无待确认冲突';
  }

  function syncStateText() {
    if (!syncStatus.enabled) return '云端记忆已关闭（不会删除云端数据）';
    if (!syncStatus.logged_in) return '登录后同步';
    if (syncStatus.syncing) return '正在同步…';
    if (syncStatus.last_error) return '同步失败：' + syncStatus.last_error;
    return '已同步 · ' + formatTime(syncStatus.last_sync_ms) + ' · ' + pendingText();
  }

  function mobileSyncText() {
    if (!mobileStatus.logged_in) return '登录后自动同步到手机伴侣';
    if (mobileStatus.last_error) return '手机伴侣同步失败：' + mobileStatus.last_error;
    const base = '手机伴侣已同步 · ' + formatTime(mobileStatus.last_sync_ms) + '（' + (mobileStatus.synced_items || 0) + ' 项）';
    const taskNote = mobileStatus.last_task_note ? ' · ' + mobileStatus.last_task_note : '';
    return base + taskNote;
  }

  function avatarHtml(size) {
    const style = 'width:' + size + 'px;height:' + size + 'px;border-radius:' + Math.round(size * 0.23) + 'px;object-fit:cover;display:block';
    if (avatarData) return '<img data-task12-avatar src="' + avatarData + '" alt="头像" style="' + style + '">';
    return '<span class="task12-avatar-fallback" style="width:' + size + 'px;height:' + size + 'px;border-radius:' + Math.round(size * 0.23) + 'px;display:inline-flex;align-items:center;justify-content:center;background:var(--input);color:var(--sub);font-size:' + Math.round(size * 0.4) + 'px">研</span>';
  }

  function paintAvatars() {
    $$('.avatar').forEach((span) => {
      if (avatarData) {
        let img = span.querySelector('img');
        if (!img) { img = document.createElement('img'); span.innerHTML = ''; span.appendChild(img); }
        img.src = avatarData;
        img.alt = '头像';
        img.style.objectFit = 'cover';
      }
    });
    const preview = $('#task12AvatarPreview');
    if (preview) preview.innerHTML = avatarHtml(56);
  }

  async function loadAvatar() {
    const result = await call('profile_avatar_data');
    if (result.ok && result.value) { avatarData = result.value; }
    else { avatarData = ''; }
    paintAvatars();
  }

  function loginError(message) {
    const box = $('#loginError');
    if (box) box.textContent = message || '';
    if (message) toast(message);
  }

  function setLoginBusy(busy) {
    const button = $('#loginSubmit');
    if (!button) return;
    button.disabled = busy;
    button.textContent = busy ? '请稍候…' : (window.__loginMode === 'reg' ? '注册并登录' : '登录');
    if (!busy) button.textContent = $('#loginRegPanel') && !$('#loginRegPanel').hidden ? '注册并登录' : '登录';
  }

  function clearWechatQr(message, isError) {
    const qr = $('#loginQr');
    const status = $('#loginQrStatus');
    if (qr) qr.innerHTML = '';
    if (status) {
      status.textContent = message || '';
      status.className = 'login-qr-status' + (isError ? ' error' : '');
    }
    wechatActive = false;
  }

  async function startWechat() {
    if (wechatActive) return;
    wechatActive = true;
    clearWechatQr('正在向云端申请登录二维码…', false);
    const result = await call('auth_login_wechat_start');
    if (!result.ok) {
      clearWechatQr(result.error, true);
      return;
    }
    const data = result.value;
    const status = $('#loginQrStatus');
    const qr = $('#loginQr');
    if (data.qr_image && qr) {
      qr.innerHTML = '<img src="' + data.qr_image + '" alt="微信登录小程序码">';
      if (status) { status.textContent = '打开微信扫一扫，在小程序内点击「确认登录研伴」'; status.className = 'login-qr-status ok'; }
    } else if (qr) {
      qr.innerHTML = '';
      if (status) {
        status.textContent = data.message || '小程序码尚未生成：请先在 CloudBase 绑定小程序并配置 AppID/AppSecret';
        status.className = 'login-qr-status error';
      }
    }
    if (data.expires_at_ms) {
      const left = Math.max(0, Math.round((data.expires_at_ms - Date.now()) / 1000));
      if (status && data.qr_image) status.textContent += '（' + left + ' 秒内有效）';
    }
  }

  function otherSurfaceOpen() {
    return ['settingsOverlay', 'asstGuideOverlay', 'setupOverlay', 'memOverlay', 'searchOverlay', 'plugOverlay']
      .some((id) => { const node = document.getElementById(id); return node && node.classList.contains('open'); });
  }

  function showLogin() {
    const overlay = $('#loginOverlay');
    if (!overlay) return;
    // 登录入口就在设置页里：先关设置再开登录，不能因设置开着就静默返回
    const settings = $('#settingsOverlay');
    if (settings && settings.classList.contains('open')) {
      if (typeof window.closeSettingsModal === 'function') window.closeSettingsModal();
      else settings.classList.remove('open');
    }
    if (otherSurfaceOpen()) return;
    setLoginMode('pwd');
    loginError('');
    overlay.classList.add('open');
    $('#loginAccount').focus();
    startWechat();
  }

  async function submitLogin() {
    const mode = ($('#loginRegPanel') && !$('#loginRegPanel').hidden) ? 'reg' : 'pwd';
    const account = mode === 'reg' ? ($('#regAccount').value || '').trim() : ($('#loginAccount').value || '').trim();
    const pwd = mode === 'reg' ? ($('#regPassword').value || '') : ($('#loginPassword').value || '');
    if (!account) { loginError('请输入账号'); return; }
    if (!pwd) { loginError('请输入密码'); return; }
    if (mode === 'reg') {
      if (pwd.length < 8) { loginError('密码至少 8 位'); return; }
      if (pwd !== ($('#regConfirm').value || '')) { loginError('两次输入的密码不一致'); return; }
    }
    setLoginBusy(true);
    loginError('');
    const result = mode === 'reg'
      ? await call('auth_register', { account, "password": pwd, nickname: account })
      : await call('auth_login_password', { account, "password": pwd });
    setLoginBusy(false);
    if (!result.ok) { loginError(result.error); return; }
    session = result.value;
    await markOnboarding('login');
    closeLogin();
    toast(result.value.notice || (mode === 'reg' ? '注册成功，已自动登录' : '登录成功'));
    openAsstGuide();
    await refreshSession();
  }

  function closeLogin() {
    const overlay = $('#loginOverlay');
    if (overlay) overlay.classList.remove('open');
  }

  async function markOnboarding(stage) {
    const result = await call('onboarding_mark', { stage });
    return result.ok ? result.value : null;
  }

  async function refreshSession() {
    const result = await call('auth_session');
    if (result.ok) {
      session = result.value;
      profileNotice = result.value.notice || '';
      if (profileNotice) toast(profileNotice);
      if (window.__task6 && window.__task6.reloadPreferences) await window.__task6.reloadPreferences();
      const sync = await call('memory_sync_status');
      if (sync.ok) syncStatus = sync.value;
      const mobile = await call('mobile_sync_status');
      if (mobile.ok) mobileStatus = mobile.value;
      await loadAvatar();
      if (typeof window.selectSettings === 'function' && window.smCurrent) {
        const overlay = $('#settingsOverlay');
        if (overlay && overlay.classList.contains('open')) window.selectSettings(window.smCurrent);
      }
    }
    return session;
  }

  function accountLoggedIn() { return !!(session && session.logged_in); }

  window.smAccountHtml = function () {
    const user = (session && session.user) || {};
    const logged = accountLoggedIn();
    const nickname = (session && session.nickname) || (user && user.nickname) || (window.__task6 ? window.__task6.prefs()?.nickname : '') || '';
    const emailMasked = (session && session.email_masked) || '';
    const photo = '<span id="task12AvatarPreview">' + avatarHtml(56) + '</span>' +
      '<button class="sm-btn btn btn-secondary" id="task12AvatarPick">更换照片</button>' +
      '<input type="file" id="task12AvatarFile" accept="image/png,image/jpeg" style="display:none" aria-label="选择头像图片">';
    const accountState = logged
      ? '<span class="sm-value">' + esc(user.account || '未设置') + '</span>' +
        (user["password_set"] ? '<span class="task12-badge">已设密码</span>' : '<button class="wb-btn-outline btn btn-secondary" id="task12SetPassword">设置账号密码</button>')
      : '<span class="sm-value">未登录</span><button class="wb-btn-outline btn btn-secondary" id="task12OpenLogin">登录 / 注册</button>';
    const phone = logged
      ? '<span class="sm-value">' + esc(user.phone_masked || '未绑定') + '</span><button class="wb-btn-outline btn btn-secondary" id="task12ChangePhone"' + (user["password_set"] ? '' : ' disabled title="请先设置账号密码"') + '>更换</button>'
      : '<span class="sm-value">登录后管理</span>';
    const wechat = logged
      ? '<span class="sm-value">' + (user.wechat_bound ? '已绑定' : '未绑定') + '</span>' +
        (user.wechat_bound ? '<button class="wb-btn-outline btn btn-secondary" id="task12UnbindWechat">解绑</button>' : '')
      : '<span class="sm-value">登录后管理</span>';
    return '<div class="sm-section"><h3>个人资料</h3>' +
      smRow('照片', '选图后自动裁剪为方图并保存到本机；登录后同步云端。', photo) +
      smRow('昵称', '本地即时生效，登录后同步云端（冲突以云端较新者为准并提示）。', '<input class="sm-input" id="accountNickname" maxlength="60" value="' + esc(nickname) + '" placeholder="未设置" aria-label="昵称">') +
      smRow('电子邮件', '绑定邮箱后可接收新版本更新提示；发送 6 位验证码（5 分钟有效），输入后绑定生效。不强制绑定。', '<input class="sm-input" id="accountEmail" type="email" maxlength="254" value="' + esc(emailMasked) + '" placeholder="未设置" aria-label="电子邮件">' +
        '<button class="wb-btn-outline btn btn-secondary" id="task12EmailSend">发送验证码</button>' +
        (logged ? '' : '<span class="task12-hint">登录后可修改</span>')) +
      '</div>' +
      '<div class="sm-section"><div class="wb-cap">绑定的账号</div><div class="wb-card">' +
      wbRowHtml('账号', '用于账号密码登录；微信自动创建的账号可在此设置密码。', accountState) +
      wbRowHtml('手机号', '更换手机号需要登录后输入账号密码二次验证。微信一键获取手机号需企业主体认证，个人主体小程序不可用，故手动绑定。', phone) +
      wbRowHtml('微信', '解绑微信前必须先设置账号密码，避免无法登录。', wechat) +
      '<div class="wb-row"><div><div class="wb-label">登录状态</div><div class="wb-desc">' + (logged ? '已登录：' + esc(user.account || user.nickname || '') : '未登录：本地功能可用，云端数据不可见') + '</div></div><div class="wb-ctrl">' +
      (logged ? '<button class="wb-btn-outline btn btn-secondary" id="task12Logout">退出登录</button>' : '') + '</div></div>' +
      '</div></div>';
  };

  window.smMemoryHtml = function () {
    return '<div class="mem-page">' +
      '<div class="wb-card">' +
      wbRowHtml('云端记忆' + memInfoHtml('云端长期记忆：登录后与 CloudBase 同步，换电脑登录同一账号可下拉合并；关闭开关只停止同步，不删除云端。'),
        '<span id="task12SyncState" class="task12-sync-state">' + esc(syncStateText()) + '</span>',
        wbSwitchHtml('memCloud', '云端记忆')) +
      wbRowHtml('手机伴侣同步', '<span id="task12MobileSyncState" class="task12-sync-state">' + esc(mobileSyncText()) + '</span>', '') +
      wbRowHtml('本地记忆与技能' + memInfoHtml('本地记忆与技能：记录在本地的长期成果与约定，智能体在后续任务中遵循。'), '记录有长期价值的项目成果和约定，支持用户级和项目级。', wbSwitchHtml('memLocal', '本地记忆与技能')) +
      wbRowHtml('对话自动入库', '从新对话抽取明确的长期偏好、决定与项目事实；冲突会标为待确认，不静默覆盖。', '<button class="wb-switch" id="task6KnAuto" role="switch" aria-checked="true" aria-label="对话自动入库"></button>') +
      '</div>' +
      '<div class="wb-card">' +
      wbRowHtml('管理记忆', '本机记忆库与当前账号的云端记忆；可直接导入、编辑、删除，冲突条目在弹窗内标「待确认」。', '<button class="wb-btn-outline mem-import-btn btn btn-secondary" id="task6MemOpen">管理记忆</button>' +
        '<span class="task12-pending" id="task12PendingBadge">' + esc(pendingText()) + '</span>') +
      '<div class="task12-sync-actions"><button class="wb-btn-outline btn btn-secondary" id="task12SyncNow">立即同步</button><span class="task12-hint">同步字段仅限记忆内容/来源/层级/项目/时间；密码、令牌与密钥永不同步。</span></div>' +
      '</div></div>';
  };

  function bindAccountEvents(root) {
    const pick = $('#task12AvatarPick', root);
    const fileInput = $('#task12AvatarFile', root);
    if (pick && fileInput) {
      pick.onclick = () => fileInput.click();
      fileInput.onchange = async () => {
        const file = fileInput.files && fileInput.files[0];
        if (!file) return;
        if (file.size > 10 * 1024 * 1024) { toast('头像图片超过 10MB，请选择更小的图片'); return; }
        const buffer = await file.arrayBuffer();
        const bytes = Array.from(new Uint8Array(buffer));
        const result = await call('profile_set_avatar_bytes', { filename: file.name, bytes });
        if (!result.ok) { toast(result.error); return; }
        await loadAvatar();
        toast(result.value.message || '头像已保存');
        await refreshSession();
      };
    }
    const emailSend = $('#task12EmailSend', root);
    if (emailSend) emailSend.onclick = () => emailChange();
    const openLogin = $('#task12OpenLogin', root);
    if (openLogin) openLogin.onclick = showLogin;
    const logout = $('#task12Logout', root);
    if (logout) logout.onclick = async () => {
      const ok = typeof window.showModal === 'function'
        ? await window.showModal({ title: '退出登录', text: '退出后云端数据将从本机界面隐藏，本地记忆仍可用。', okText: '退出登录' })
        : false;
      if (!ok) return;
      const result = await call('auth_logout');
      if (!result.ok) { toast(result.error); return; }
      session = result.value;
      await refreshSession();
      toast('已退出登录');
    };
    const changePhone = $('#task12ChangePhone', root);
    if (changePhone) changePhone.onclick = () => promptAuth({
      title: '更换手机号',
      hint: '请输入新的手机号，并输入当前账号密码完成二次验证。',
      fields: [{ id: 'phone', label: '新手机号', type: 'tel' }, { id: 'accountPassword', label: '账号密码', type: 'password' }],
      submit: '保存',
      run: async (values) => {
        const result = await call('profile_phone_change', { phone: values.phone, "password": values.accountPassword });
        if (!result.ok) throw new Error(result.error);
        await refreshSession();
        toast('手机号已更新');
      }
    });
    const unbind = $('#task12UnbindWechat', root);
    if (unbind) unbind.onclick = () => promptAuth({
      title: '解绑微信',
      hint: '请输入账号与密码完成二次验证。解绑后仍可用账号密码登录。',
      fields: [{ id: 'account', label: '账号', type: 'text' }, { id: 'accountPassword', label: '账号密码', type: 'password' }],
      submit: '解绑',
      run: async (values) => {
        const result = await call('profile_wechat_unbind', { account: values.account, "password": values.accountPassword });
        if (!result.ok) throw new Error(result.error);
        await refreshSession();
        toast('微信已解绑');
      }
    });
    const setPassword = $('#task12SetPassword', root);
    if (setPassword) setPassword.onclick = () => promptAuth({
      title: '设置账号密码',
      hint: '设置后可用账号密码登录，也可以安全解绑微信。',
      fields: [{ id: 'account', label: '账号', type: 'text' }, { id: 'accountPassword', label: '新密码（至少 8 位）', type: 'password' }],
      submit: '保存',
      run: async (values) => {
        const result = await call('auth_account_bind_password', { account: values.account, "password": values.accountPassword });
        if (!result.ok) throw new Error(result.error);
        await refreshSession();
        toast('账号密码已设置');
      }
    });
  }

  function bindMemoryEvents(root) {
    const syncNow = $('#task12SyncNow', root);
    if (syncNow) syncNow.onclick = async () => {
      if (!syncStatus.enabled) { toast('云端记忆已关闭；开启后才能同步（关闭不会删除云端数据）'); return; }
      if (!syncStatus.logged_in) { toast('请先登录后再同步云端记忆'); return; }
      syncNow.disabled = true;
      const result = await call('memory_sync_now');
      syncNow.disabled = false;
      if (!result.ok) { toast(result.error); await refreshSyncStatus(); return; }
      syncStatus = result.value;
      toast(syncStatus.last_error ? syncStatus.last_error : '记忆同步完成 · ' + pendingText());
      paintMemoryStatus(root);
    };
    const overlay = $('#memOverlay');
    if (overlay && !overlay.dataset.task12Bound) {
      overlay.dataset.task12Bound = '1';
      const observer = new MutationObserver(() => {
        if (overlay.classList.contains('open')) refreshSyncStatus();
      });
      observer.observe(overlay, { attributes: true, attributeFilter: ['class'] });
    }
  }

  function paintMemoryStatus(root) {
    const state = $('#task12SyncState', root || document);
    if (state) state.textContent = syncStateText();
    const mobileState = $('#task12MobileSyncState', root || document);
    if (mobileState) mobileState.textContent = mobileSyncText();
    const badge = $('#task12PendingBadge', root || document);
    if (badge) badge.textContent = pendingText();
  }

  async function refreshSyncStatus() {
    const result = await call('memory_sync_status');
    if (result.ok) syncStatus = result.value;
    const mobile = await call('mobile_sync_status');
    if (mobile.ok) mobileStatus = mobile.value;
    paintMemoryStatus();
    return syncStatus;
  }

  async function emailChange() {
    if (!accountLoggedIn()) { toast('请先登录后再修改邮箱'); return; }
    const input = $('#accountEmail');
    const value = (input && input.value || '').trim();
    if (!value || value.indexOf('*') !== -1) { toast('请输入完整的新邮箱地址'); return; }
    const result = await call('profile_email_code_request', { email: value });
    if (!result.ok) { toast(result.error); return; }
    toast(result.value.message || '验证码已发送，5 分钟内有效');
    promptAuth({
      title: '输入邮箱验证码',
      hint: '验证码已发到 ' + value + '，5 分钟内有效。绑定后可接收新版本更新提示。',
      submit: '验证并绑定',
      fields: [{ id: 'code', label: '6 位验证码', type: 'text' }],
      run: async (values) => {
        const r = await call('profile_email_code_verify', { code: (values.code || '').trim() });
        if (!r.ok) throw new Error(r.error);
        toast('邮箱绑定成功');
        await refreshSession();
      }
    });
  }

  function promptAuth(options) {
    const overlay = document.createElement('div');
    overlay.className = 'task12-prompt-overlay open';
    overlay.innerHTML = '<div class="task12-prompt" role="dialog" aria-modal="true" style="position:relative"><button type="button" class="modal-x" data-task12-x aria-label="取消" title="取消"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button><h3 style="padding-right:32px">' + esc(options.title) + '</h3>' +
      '<p>' + esc(options.hint || '') + '</p>' +
      options.fields.map((field) => '<label class="task12-prompt-field"><span>' + esc(field.label) + '</span><input data-task12-field="' + esc(field.id) + '" type="' + (field.type || 'text') + '" autocomplete="off"></label>').join('') +
      '<div class="task12-prompt-error"></div><div class="task12-prompt-actions"><button class="wb-btn-outline btn btn-secondary" data-task12-cancel>取消</button><button class="asst-btn-primary btn btn-primary" data-task12-submit>' + esc(options.submit || '确定') + '</button></div></div>';
    document.body.appendChild(overlay);
    const close = () => overlay.remove();
    overlay.querySelector('[data-task12-cancel]').onclick = close;
    overlay.querySelector('[data-task12-x]').onclick = close;
    overlay.addEventListener('keydown', (event) => { if (event.key === 'Escape') close(); });
    overlay.addEventListener('click', (event) => { if (event.target === overlay) close(); });
    overlay.querySelector('[data-task12-submit]').onclick = async () => {
      const values = {};
      overlay.querySelectorAll('[data-task12-field]').forEach((input) => { values[input.dataset.task12Field] = input.value; });
      const errorBox = overlay.querySelector('.task12-prompt-error');
      try {
        await options.run(values);
        close();
      } catch (error) {
        errorBox.textContent = String(error.message || error);
      }
    };
    const first = overlay.querySelector('input');
    if (first) first.focus();
  }

  function bindLoginModal() {
    const overlay = $('#loginOverlay');
    if (!overlay) return;
    overlay.addEventListener('click', (event) => { if (event.target === overlay) closeLogin(); }, true);
    // Opening another app surface dismisses the first-run login instead of
    // leaving a full-screen dim layer above settings/pairing pages.
    ['settingsOverlay', 'asstGuideOverlay', 'setupOverlay', 'memOverlay', 'searchOverlay', 'plugOverlay'].forEach((id) => {
      const layer = document.getElementById(id);
      if (!layer || !window.MutationObserver) return;
      new MutationObserver(() => {
        if (layer.classList.contains('open') && overlay.classList.contains('open')) closeLogin();
      }).observe(layer, { attributes: true, attributeFilter: ['class'] });
    });
  }

  function bindOnboarding() {
    const skipStage = async (stage) => {
      const result = await call('onboarding_skip', { stage });
      return result.ok ? result.value : null;
    };
    const finishAssistant = async (event) => {
      if (event) event.preventDefault();
      const connected = !!(window.asstGuideData && window.asstGuideData.any_connected);
      if (connected) await markOnboarding('assistant'); else await skipStage('assistant');
      if (window.closeAsstGuide) window.closeAsstGuide();
      if (window.openSetupWizard) window.openSetupWizard();
    };
    ['asstGuideClose', 'asstGuideSkip', 'asstGuideNext'].forEach((id) => {
      const button = document.getElementById(id);
      if (button) button.onclick = finishAssistant;
    });
    const finishModel = async (event) => {
      if (event) event.preventDefault();
      await skipStage('model');
      if (window.skipSetupWizard) window.skipSetupWizard();
    };
    ['setupClose', 'setupSkip'].forEach((id) => {
      const button = document.getElementById(id);
      if (button) button.onclick = finishModel;
    });
    const finishButton = document.getElementById('setupFinish');
    if (finishButton) finishButton.onclick = async (event) => {
      if (event) event.preventDefault();
      if (window.finishSetupWizard) window.finishSetupWizard();
      const overlay = document.getElementById('setupOverlay');
      if (overlay && !overlay.classList.contains('open')) await markOnboarding('model');
    };
  }
  bindOnboarding();
  bindLoginModal();
  const settingsMain = document.getElementById('settingsMain');
  if (settingsMain && window.MutationObserver) {
    new MutationObserver(() => {
      bindAccountEvents(settingsMain);
      bindMemoryEvents(settingsMain);
    }).observe(settingsMain, { childList: true });
  }

  tauri.event.listen('yanban://auth/session', async (event) => {
    session = event && event.payload ? event.payload : await call('auth_session').then((r) => r.ok ? r.value : null);
    await loadAvatar();
  }).catch(() => {});

  tauri.event.listen('yanban://auth/wechat', async (event) => {
    const payload = (event && event.payload) || {};
    if (payload.status === 'confirmed') {
      await markOnboarding('login');
      closeLogin();
      toast('微信登录成功');
      await refreshSession();
      openAsstGuide();
      // 不强制绑邮箱/手机号：仅提示可自行到绑定账号页绑定邮箱接收更新提示。
      const u = session && session.user;
      if (u && !u.email_verified) {
        setTimeout(() => toast('可在「设置 → 个人主页」绑定邮箱，接收新版本更新提示（不强制）'), 1200);
      }
    } else if (payload.status === 'expired' || payload.status === 'used' || payload.status === 'error') {
      clearWechatQr(payload.message || '二维码不可用，请刷新重试', true);
    }
  }).catch(() => {});

  tauri.event.listen('yanban://memory/sync', (event) => {
    if (event && event.payload) {
      syncStatus = event.payload;
      paintMemoryStatus();
      if (window.__task6 && window.__task6.reloadMemories && $('#memOverlay') && $('#memOverlay').classList.contains('open')) {
        window.__task6.reloadMemories().catch(() => {});
      }
    }
  }).catch(() => {});

  tauri.event.listen('yanban://profile/changed', () => { loadAvatar(); }).catch(() => {});

  document.addEventListener('click', (event) => {
    const root = event.target.closest('#settingsMain');
    if (!root) return;
    if (event.target.closest('#task12AvatarPick') || event.target.closest('#task12EmailSend') || event.target.closest('#task12Logout') ||
        event.target.closest('#task12ChangePhone') || event.target.closest('#task12UnbindWechat') || event.target.closest('#task12SetPassword') ||
        event.target.closest('#task12OpenLogin') || event.target.closest('#task12SyncNow')) {
      setTimeout(() => {
        bindAccountEvents(root);
        bindMemoryEvents(root);
      }, 0);
    }
    const toggle = event.target.closest('.wb-switch[data-wb-toggle="memCloud"]');
    if (toggle) {
      setTimeout(async () => {
        await refreshSyncStatus();
        if (syncStatus.enabled) { const result = await call('memory_sync_kick'); }
        paintMemoryStatus();
        if (window.__task6 && window.__task6.reloadPreferences) await window.__task6.reloadPreferences();
      }, 300);
    }
  }, true);

  const style = document.createElement('style');
  style.textContent = `
    .task12-avatar-fallback{flex:0 0 auto}
    .task12-badge{display:inline-flex;align-items:center;height:22px;padding:0 8px;border-radius:999px;background:#E8F5EE;color:#12805C;font-size:12px;margin-right:6px}
    .task12-hint{display:inline-block;margin-left:8px;color:var(--sub);font-size:12px}
    .task12-sync-state{display:inline-block;margin-right:10px;color:var(--sub);font-size:12.5px;max-width:360px;text-align:right}
    .task12-pending{display:inline-block;margin-left:10px;color:var(--sub);font-size:12.5px}
    .task12-sync-actions{display:flex;align-items:center;gap:8px;padding:2px 0 8px}
    .task12-prompt-overlay{position:fixed;inset:0;background:rgba(15,23,42,.38);z-index:160;display:flex;align-items:center;justify-content:center;padding:20px}
    .task12-prompt{width:min(420px,100%);background:var(--card);color:var(--ink);border-radius:16px;box-shadow:0 24px 64px rgba(10,25,60,.28);padding:24px}
    .task12-prompt h3{margin:0 0 8px;font-size:18px}
    .task12-prompt p{margin:0 0 14px;color:var(--sub);font-size:13px;line-height:1.6}
    .task12-prompt-field{display:block;margin-bottom:12px}
    .task12-prompt-field span{display:block;font-size:12.5px;color:var(--sub);margin-bottom:6px}
    .task12-prompt-field input{width:100%;height:42px;border:1px solid var(--border);border-radius:10px;background:var(--input);padding:0 12px;font:inherit;color:var(--ink);box-sizing:border-box}
    .task12-prompt-error{min-height:18px;color:#E5484D;font-size:12.5px;margin-bottom:8px}
    .task12-prompt-actions{display:flex;justify-content:flex-end;gap:10px}
    .mem-item{flex-wrap:wrap}
    .mem-item .mem-pending{flex:1 1 100%;display:flex;align-items:center;gap:8px;margin-bottom:4px}
    .mem-item .mem-pending-hint{color:var(--sub);font-size:12px}
    .mem-item .mem-badge{display:inline-flex;height:20px;align-items:center;padding:0 8px;border-radius:999px;background:#FFF4E5;color:#B76E00;font-size:11.5px;margin-right:8px}
    .mem-item .mem-resolve{background:#2E6BE6;color:#fff;border:none;border-radius:8px;height:28px;padding:0 12px;font-size:12.5px;cursor:pointer}
  `;
  document.head.appendChild(style);

  (async () => {
    const result = await call('auth_session');
    if (result.ok) session = result.value;
    await loadAvatar();
    await refreshSyncStatus();
    const onboarding = await call('onboarding_get');
    const state = onboarding.ok ? onboarding.value : {};
    const skipped = Array.isArray(state.skipped) ? state.skipped : [];
    if (!(session && session.logged_in) && !state.login_done && !skipped.includes('login') && !otherSurfaceOpen()) {
      showLogin();
    } else if (!state.assistant_done && !skipped.includes('assistant') && !otherSurfaceOpen()) {
      window.openAsstGuide && window.openAsstGuide();
    } else if (!state.model_done && !skipped.includes('model') && !otherSurfaceOpen()) {
      window.openSetupWizard && window.openSetupWizard();
    }
  })();

  async function setNickname(nickname) {
    const result = await call('profile_set_nickname', { nickname });
    if (!result.ok) { toast(result.error); throw new Error(result.error); }
    if (result.value.cloud_synced) toast(result.value.message || '昵称已同步到云端');
    else toast(result.value.message || '昵称已在本机生效');
    await refreshSession();
  }

  window.__t12 = {
    setNickname,
    login: submitLogin,
    register: submitLogin,
    submitLogin,
    closeLogin,
    showLogin,
    openAccount: () => { window.openSettingsModal && window.openSettingsModal('account'); },
    openMemory: () => { window.openSettingsModal && window.openSettingsModal('memory'); },
    markOnboarding,
    skipOnboarding: async (stage) => {
      const result = await call('onboarding_skip', { stage });
      return result.ok ? result.value : null;
    },
    restartOnboarding: async () => {
      const result = await call('onboarding_restart');
      return result.ok ? result.value : null;
    },
    refreshSession,
    refreshSyncStatus,
    emailChange,
    startWechat,
    getSession: () => session,
    getSyncStatus: () => syncStatus,
    getAvatar: () => avatarData
  };
})();
