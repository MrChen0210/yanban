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
    error: ''
  },

  onLoad(options) {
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
        if (code === 'SCENE_EXPIRED') this.setData({ state: 'expired', submitting: false });
        else if (code === 'SCENE_USED') this.setData({ state: 'used', submitting: false });
        else this.setData({ state: 'invalid', error: (error && error.message) || '确认失败，请重试', submitting: false });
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
