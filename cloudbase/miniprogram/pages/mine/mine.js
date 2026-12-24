const api = require('../../utils/api');
const fmt = require('../../utils/format');
Page({
  data: {
    loggedIn: false, loading: false, error: '', user: null,
    devices: [], settings: { notify: true, sync: true },
    stats: { projects: 0, conversations: 0, artifacts: 0, tasks: 0 },
    submitting: false, nicknameDraft: '', avatarUrl: '', profileSaving: false
  },
  onShow() { this.refresh(); },
  onPullDownRefresh() { this.refresh().finally(() => wx.stopPullDownRefresh()); },
  refresh() {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) { this.setData({ loading: false, error: '', user: null, devices: [] }); return Promise.resolve(); }
    const stored = api.getSession();
    this.setData({ loading: true, error: '', user: this.decorateUser(stored && stored.user) });
    return Promise.all([
      api.callAuth('session', {}).then((user) => { api.updateUser(user); this.setData({ user: this.decorateUser(user), nicknameDraft: user.nickname || '' }); this.loadAvatar(user); }),
      api.callAuth('mdevice_list', {}).then((data) => {
        this.setData({
          devices: (data.items || []).map((d) => Object.assign({}, d, {
            status_text: d.online ? '在线' : '离线',
            last_seen_text: fmt.relativeTime(d.last_seen_ms)
          }))
        });
      }).catch(() => {}),
      api.callAuth('msettings_get', {}).then((data) => this.setData({ settings: data.settings })).catch(() => {}),
      api.callAuth('msync_pull', { kinds: ['project', 'conversation', 'artifact'] }).then((data) => {
        const stats = { projects: 0, conversations: 0, artifacts: 0, tasks: this.data.stats.tasks };
        (data.items || []).forEach((item) => {
          if (item.kind === 'project') stats.projects += 1;
          if (item.kind === 'conversation') stats.conversations += 1;
          if (item.kind === 'artifact') stats.artifacts += 1;
        });
        this.setData({ stats });
      }).catch(() => {}),
      api.callAuth('mtask_list', { limit: 100 }).then((data) => {
        this.setData({ stats: Object.assign({}, this.data.stats, { tasks: (data.items || []).length }) });
      }).catch(() => {})
    ]).then(() => this.setData({ loading: false }))
      .catch((error) => this.setData({ loading: false, error: error.message || '加载账号信息失败' }));
  },
  decorateUser(user) {
    const value = user || {};
    const nickname = value.nickname || '未设置昵称';
    return {
      nickname, avatar_text: String(nickname).slice(0, 1),
      account: value.account || '未设置账号（微信登录）',
      email_masked: value.email_masked || '',
      wechat_bound: Boolean(value.wechat_bound),
      wechat_text: value.wechat_bound ? '已绑定' : '未绑定'
    };
  },
  loadAvatar(user) {
    if (!user || !user.avatar_ref) { this.setData({ avatarUrl: '' }); return; }
    api.callAuth('avatar_download', {}).then((data) => {
      if (data && data.bytes_base64) {
        this.setData({ avatarUrl: 'data:image/' + (data.extension === 'png' ? 'png' : 'jpeg') + ';base64,' + data.bytes_base64 });
      }
    }).catch(() => {});
  },
  onNicknameInput(event) { this.setData({ nicknameDraft: event.detail.value }); },
  onNicknameBlur(event) { if (event.detail && event.detail.value) this.setData({ nicknameDraft: event.detail.value }); },
  saveProfile() {
    const nickname = String(this.data.nicknameDraft || '').trim();
    if (!nickname) { wx.showToast({ title: '请填写昵称', icon: 'none' }); return; }
    this.setData({ profileSaving: true });
    api.callAuth('profile_update', { nickname }).then((user) => {
      api.updateUser(user);
      this.setData({ user: this.decorateUser(user), nicknameDraft: user.nickname || nickname, profileSaving: false });
      wx.showToast({ title: '昵称已同步到桌面', icon: 'success' });
    }).catch((e) => {
      this.setData({ profileSaving: false });
      wx.showToast({ title: e.message || '保存失败', icon: 'none' });
    });
  },
  onChooseAvatar(event) {
    const tempPath = event.detail && event.detail.avatarUrl;
    if (!tempPath) return;
    this.setData({ avatarUrl: tempPath, profileSaving: true });
    const fs = wx.getFileSystemManager();
    fs.readFile({
      filePath: tempPath, encoding: 'base64',
      success: (res) => {
        const ext = /\.png(\?|$)/i.test(tempPath) ? 'png' : 'jpg';
        api.callAuth('avatar_upload', { extension: ext, bytes_base64: res.data }).then((user) => {
          api.updateUser(user);
          this.setData({ profileSaving: false });
          wx.showToast({ title: '头像已同步到桌面', icon: 'success' });
        }).catch((e) => {
          this.setData({ profileSaving: false });
          wx.showToast({ title: e.message || '头像保存失败', icon: 'none' });
        });
      },
      fail: () => {
        this.setData({ profileSaving: false });
        wx.showToast({ title: '读取头像失败，请重试', icon: 'none' });
      }
    });
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  goHelp() { wx.navigateTo({ url: '/pages/help/help' }); },
  goConversations() { wx.navigateTo({ url: '/pages/conversations/conversations' }); },
  scanDesktop() {
    wx.scanCode({
      onlyFromCamera: false,
      success(res) {
        const match = String((res && res.result) || '').match(/scene=([^&]+)/);
        if (match) wx.navigateTo({ url: '/pages/confirm/confirm?scene=' + encodeURIComponent(decodeURIComponent(match[1])) });
        else wx.showToast({ title: '未识别到研伴登录二维码', icon: 'none' });
      },
      fail() { wx.showToast({ title: '已取消扫码', icon: 'none' }); }
    });
  },
  onSettingChange(event) {
    const field = event.currentTarget.dataset.field;
    const settings = Object.assign({}, this.data.settings);
    settings[field] = event.detail.value;
    this.setData({ settings });
    api.callAuth('msettings_save', settings).catch((e) => {
      wx.showToast({ title: e.message || '设置保存失败', icon: 'none' });
      this.refresh();
    });
  },
  logout() {
    if (this.data.submitting) return;
    wx.showModal({
      title: '退出登录', content: '确定退出当前研伴账号吗？',
      success: (res) => {
        if (!res.confirm) return;
        this.setData({ submitting: true });
        api.callAuth('logout', {}).catch(() => {}).then(() => {
          api.clearSession();
          this.setData({ submitting: false, loggedIn: false, user: null, devices: [] });
          wx.showToast({ title: '已退出登录', icon: 'success' });
          setTimeout(() => wx.switchTab({ url: '/pages/home/home' }), 400);
        });
      }
    });
  }
});
