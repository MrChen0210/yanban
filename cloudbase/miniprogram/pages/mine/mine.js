const api = require('../../utils/api');
const fmt = require('../../utils/format');
Page({
  data: {
    loggedIn: false, loading: false, error: '', user: null,
    devices: [], settings: { notify: true, sync: true },
    stats: { projects: 0, conversations: 0, artifacts: 0, tasks: 0 },
    submitting: false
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
      api.callAuth('session', {}).then((user) => { api.updateUser(user); this.setData({ user: this.decorateUser(user) }); }),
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
