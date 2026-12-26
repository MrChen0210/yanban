/* 外观设置页的微信登录区：与主界面登录页共用 /migration/wechat/qr。
 * 二维码是微信小程序码（现网 JPEG），扫码在「研伴AI助手」小程序确认；
 * 登录后可在这里设头像昵称，与小程序同一份云端资料。 */
(() => {
  const by = (id) => document.getElementById(id);
  const image = by('miniQRImage'), status = by('miniQRStatus');
  const start = by('miniQRStart'), cancel = by('miniQRCancel'), forget = by('miniQRForget');
  const tasks = by('miniTasks'), taskList = by('miniTaskList'), load = by('miniTaskLoad'), taskStatus = by('miniTaskStatus');
  const profile = by('miniProfile'), nickname = by('miniNickname'), avatarImg = by('miniAvatarImg');
  const avatarFile = by('miniAvatarFile'), profileSave = by('miniProfileSave'), profileError = by('miniProfileError');

  load.onclick = async () => {
    load.disabled = true;
    taskStatus.textContent = '正在读取小程序任务';
    try {
      const result = await fetch('/migration/wechat/tasks', { cache: 'no-store' });
      if (!result.ok) throw Error();
      const { items } = await result.json();
      const state = { pending: '待处理', running: '运行中', completed: '已完成', failed: '失败', cancelled: '已取消' };
      taskList.replaceChildren();
      for (const item of items) {
        const row = document.createElement('li'), title = document.createElement('strong'), detail = document.createElement('p');
        title.textContent = (item.title || '未命名任务') + '  ' + (state[item.status] || item.status);
        detail.textContent = (item.result || '') + (item.result_truncated ? '（结果摘要）' : '');
        row.append(title);
        if (detail.textContent) row.append(detail);
        taskList.append(row);
      }
      taskStatus.textContent = items.length ? '只读显示当前账号的任务。' : '暂无小程序任务。';
    } catch {
      taskStatus.textContent = '暂时读不到任务，请重试。';
    } finally {
      load.disabled = false;
    }
  };

  let timer, generation = 0, pendingAvatar = null;

  async function request(action, extra) {
    const settings = action
      ? { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ Action: action, ...(extra || {}) }) }
      : {};
    const res = await fetch('/migration/wechat/qr', { ...settings, cache: 'no-store' });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || '登录服务暂时不可用');
    return data;
  }

  function render(view) {
    clearTimeout(timer);
    const state = view.state;
    tasks.hidden = state !== 'confirmed';
    profile.hidden = state !== 'confirmed';
    forget.hidden = state !== 'confirmed';
    start.hidden = state === 'confirmed' || state === 'unconfigured';
    start.disabled = false;
    start.textContent = state === 'pending' || state === 'expired' ? '刷新二维码' : '生成登录二维码';
    cancel.hidden = state !== 'pending';
    cancel.disabled = false;
    image.hidden = state !== 'pending' || !/^data:image\/(png|jpeg);base64,[A-Za-z0-9+/=]+$/.test(view.image || '');
    if (image.hidden) image.removeAttribute('src');
    else if (image.getAttribute('src') !== view.image) image.src = view.image;
    if (state === 'confirmed') {
      if (document.activeElement !== nickname) nickname.value = view.nickname || '';
      avatarImg.hidden = !view.avatar;
      if (view.avatar && avatarImg.getAttribute('src') !== view.avatar) avatarImg.src = view.avatar;
      status.textContent = '已登录' + (view.nickname ? '：' + view.nickname : '') + '。' +
        (view.needs_profile ? '还没设好头像昵称，在下面补一下，桌面与小程序同步。' : '头像昵称已同步云端。') +
        (view.persisted ? '本机加密保存登录，重启无需再扫码。' : '本机没能保存登录，重启后需重新扫码。');
    } else {
      status.textContent = ({
        unconfigured: '微信登录还没开通：登录服务未配置，暂时不能扫码登录。',
        idle: '生成二维码后，用微信扫码并在研伴小程序确认。',
        pending: '等待手机确认…',
        expired: '二维码已过期或已使用，请刷新后重扫。',
      })[state] || '登录状态不可用。';
    }
    if (state === 'pending') timer = setTimeout(() => run('poll'), 1400);
  }

  async function run(action, extra) {
    clearTimeout(timer);
    const id = ++generation;
    if (action === 'start' || action === 'cancel') { start.disabled = true; cancel.disabled = true; }
    try {
      const view = await request(action, extra);
      if (id === generation) render(view);
      return view;
    } catch (error) {
      if (id !== generation) return null;
      status.textContent = String(error.message || error);
      start.disabled = false;
      cancel.disabled = false;
      if (action === 'poll' && !cancel.hidden) timer = setTimeout(() => run('poll'), 2500);
      return null;
    }
  }

  avatarFile.onchange = () => {
    const file = avatarFile.files && avatarFile.files[0];
    profileError.textContent = '';
    if (!file) return;
    if (file.size > 2 * 1024 * 1024) {
      profileError.textContent = '头像超过 2MB，请换一张较小的图片';
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const match = String(reader.result || '').match(/^data:image\/(png|jpeg);base64,(.+)$/);
      if (!match) {
        profileError.textContent = '头像仅支持 PNG/JPG 图片';
        return;
      }
      pendingAvatar = { extension: match[1] === 'jpeg' ? 'jpg' : 'png', bytes_base64: match[2] };
      avatarImg.hidden = false;
      avatarImg.src = String(reader.result);
    };
    reader.readAsDataURL(file);
  };

  profileSave.onclick = async () => {
    profileSave.disabled = true;
    profileError.textContent = '';
    try {
      if (pendingAvatar) {
        await request('set_avatar', pendingAvatar);
        pendingAvatar = null;
      }
      const name = nickname.value.trim();
      const view = name ? await request('set_nickname', { nickname: name }) : await request('refresh_profile');
      render(view);
      status.textContent = '头像昵称已保存并同步云端。';
    } catch (error) {
      profileError.textContent = String(error.message || error);
    } finally {
      profileSave.disabled = false;
    }
  };

  start.onclick = () => run('start');
  cancel.onclick = () => run('cancel');
  forget.onclick = () => run('forget');
  void run();
})();
