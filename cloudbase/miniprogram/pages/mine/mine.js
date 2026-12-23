const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    loggedIn: false,
    loading: false,
    error: '',
    user: null,
    device: null,
    submitting: false
  },

  onShow() {
    this.refresh();
  },

  onPullDownRefresh() {
    this.refresh().finally(() => wx.stopPullDownRefresh());
  },

  refresh() {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) {
      this.setData({ loading: false, error: '', user: null, device: null });
      return Promise.resolve();
    }
    const stored = api.getSession();
    this.setData({ loading: true, error: '', user: this.decorateUser(stored && stored.user) });
    return Promise.all([
      api.callAuth('session', {}).then((user) => {
        api.updateUser(user);
        this.setData({ user: this.decorateUser(user) });
      }),
      api.callAuth('msync_pull', { kinds: ['device'] }).then((data) => {
        const devices = (data.items || []).map((item) => {
          const payload = fmt.parsePayload(item) || {};
          return {
            sync_id: item.sync_id,
            name: payload.name || '桌面电脑',
            platform: payload.platform || '',
            app_version: payload.app_version || '',
            last_seen_ms: Number(payload.last_seen_ms || item.updated_at_ms || 0)
          };
        });
        devices.sort((a, b) => b.last_seen_ms - a.last_seen_ms);
        const latest = devices.length ? devices[0] : null;
        this.setData({
          device: latest ? Object.assign({}, latest, {
            online: fmt.isOnline(latest.last_seen_ms),
            last_seen_text: fmt.formatTime(latest.last_seen_ms),
            status_text: fmt.isOnline(latest.last_seen_ms) ? '在线' : '离线'
          }) : null
        });
      })
    ])
      .then(() => this.setData({ loading: false }))
      .catch((error) => {
        this.setData({ loading: false, error: error.message || '加载账号信息失败' });
      });
  },

  decorateUser(user) {
    const value = user || {};
    return {
      nickname: value.nickname || '未设置昵称',
      account: value.account || '未设置账号（微信登录）',
      wechat_bound: Boolean(value.wechat_bound),
      wechat_text: value.wechat_bound ? '已绑定' : '未绑定'
    };
  },

  goLogin() {
    wx.navigateTo({ url: '/pages/login/login' });
  },

  scanDesktop() {
    wx.scanCode({
      onlyFromCamera: false,
      success(res) {
        const text = String((res && res.result) || '');
        const match = text.match(/scene=([^&]+)/);
        if (match) {
          const scene = decodeURIComponent(match[1]);
          wx.navigateTo({ url: '/pages/confirm/confirm?scene=' + encodeURIComponent(scene) });
        } else {
          wx.showToast({ title: '未识别到研伴登录二维码', icon: 'none' });
        }
      },
      fail() {
        wx.showToast({ title: '已取消扫码', icon: 'none' });
      }
    });
  },

  logout() {
    if (this.data.submitting) return;
    this.setData({ submitting: true });
    api.callAuth('logout', {})
      .catch(() => {})
      .then(() => {
        api.clearSession();
        this.setData({ submitting: false, loggedIn: false, user: null, device: null });
        wx.showToast({ title: '已退出登录', icon: 'success' });
        setTimeout(() => wx.switchTab({ url: '/pages/home/home' }), 400);
      });
  }
});
