const api = require('../../utils/api');

function wxLoginCode() {
  return new Promise((resolve, reject) => {
    wx.login({
      success(res) {
        if (res && res.code) resolve(res.code);
        else reject(new Error('微信登录未返回 code，请重试'));
      },
      fail() {
        reject(new Error('微信登录失败，请重试'));
      }
    });
  });
}

Page({
  data: {
    state: 'loading',
    submitting: false,
    error: '',
    avatarText: '微',
    displayName: '当前微信账号',
    accountHint: '微信扫码登录 · 首次确认自动创建账号',
    failTitle: '',
    failDesc: '',
    retryText: '再试一次',
    retryMode: 'confirm'
  },

  onLoad(options) {
    const session = api.getSession();
    const user = (session && session.user) || {};
    const nickname = String(user.nickname || '').trim();
    const account = String(user.account || '').trim();
    this.setData({
      avatarText: nickname ? nickname.slice(0, 1) : '微',
      displayName: nickname || '当前微信账号',
      accountHint: account ? '研伴账号 ' + account : '微信扫码登录 · 首次确认自动创建账号'
    });
    const scene = decodeURIComponent((options && options.scene) || '');
    if (!scene) {
      this.setData({ state: 'guide', error: '' });
      return;
    }
    this.scene = scene;
    this.setData({ state: 'confirm' });
  },

  confirmLogin() {
    if (this.data.submitting) return;
    this.setData({ submitting: true, error: '' });
    wxLoginCode()
      .then((code) => api.callPublic('wechat_confirm', { qr_scene: this.scene, login_code: code }))
      .then(() => {
        this.setData({ state: 'success', submitting: false });
      })
      .catch((error) => {
        const code = error && error.code;
        if (code === 'SCENE_EXPIRED') {
          this.setData({
            state: 'expired',
            submitting: false,
            failTitle: '二维码已过期',
            failDesc: '桌面端显示的二维码超过了有效时间。请在电脑上刷新二维码，再点下方按钮重新扫码。',
            retryText: '重新扫码',
            retryMode: 'rescan'
          });
        } else if (code === 'SCENE_USED') {
          this.setData({
            state: 'used',
            submitting: false,
            failTitle: '二维码已使用',
            failDesc: '这次登录确认已经完成或失效。请在电脑上重新生成二维码后再扫码。',
            retryText: '重新扫码',
            retryMode: 'rescan'
          });
        } else {
          this.setData({
            state: 'invalid',
            submitting: false,
            error: (error && error.message) || '确认失败，请重试',
            failTitle: '确认没有完成',
            failDesc: (error && error.message) || '网络或登录请求出了点问题，请再试一次。',
            retryText: '再试一次',
            retryMode: 'confirm'
          });
        }
      });
  },

  retry() {
    if (this.data.submitting) return;
    if (this.data.retryMode === 'rescan') this.rescan();
    else this.confirmLogin();
  },

  rescan() {
    wx.scanCode({
      onlyFromCamera: false,
      success: (res) => {
        const text = String((res && res.result) || '');
        const match = text.match(/scene=([^&]+)/);
        if (!match) {
          wx.showToast({ title: '未识别到研伴登录二维码', icon: 'none' });
          return;
        }
        this.scene = decodeURIComponent(match[1]);
        this.setData({ state: 'confirm', submitting: false, error: '', retryMode: 'confirm' });
      },
      fail: () => {
        wx.showToast({ title: '已取消扫码', icon: 'none' });
      }
    });
  },

  cancel() {
    wx.navigateBack({
      delta: 1,
      fail() {
        wx.switchTab({ url: '/pages/home/home' });
      }
    });
  },

  goHome() {
    wx.switchTab({ url: '/pages/home/home' });
  }
});
