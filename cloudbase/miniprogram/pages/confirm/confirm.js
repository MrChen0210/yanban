Page({
  data: {
    state: 'loading',
    submitting: false,
    error: ''
  },

  onLoad(options) {
    const scene = decodeURIComponent(options.scene || '');
    if (!scene) {
      this.setData({ state: 'invalid', error: '缺少登录 scene，请回到电脑端重新扫码。' });
      return;
    }
    this.scene = scene;
    this.setData({ state: 'confirm' });
  },

  async confirmLogin() {
    if (this.data.submitting) return;
    this.setData({ submitting: true });
    try {
      const result = await wx.cloud.callFunction({
        name: 'yanbanAuth',
        data: { action: 'wechat_confirm', qr_scene: this.scene }
      });
      const body = result && result.result;
      if (body && body.ok) {
        this.setData({ state: 'success', submitting: false });
        return;
      }
      const code = body && body.error && body.error.code;
      if (code === 'SCENE_EXPIRED') this.setData({ state: 'expired', submitting: false });
      else if (code === 'SCENE_USED') this.setData({ state: 'used', submitting: false });
      else this.setData({ state: 'invalid', error: (body && body.error && body.error.message) || '确认失败，请重试', submitting: false });
    } catch (error) {
      this.setData({ state: 'invalid', error: String(error && error.errMsg || error), submitting: false });
    }
  },

  cancel() {
    wx.navigateBack({ delta: 1 });
  }
});
