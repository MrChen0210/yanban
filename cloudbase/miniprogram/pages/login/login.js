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
    mode: 'password',
    account: '',
    password: '',
    nickname: '',
    agreed: false,
    submitting: false,
    error: ''
  },

  onLoad(options) {
    const mode = (options && options.mode) || 'password';
    this.setData({ mode: mode === 'register' ? 'register' : 'password' });
  },

  onInput(event) {
    const field = event.currentTarget.dataset.field;
    if (!field) return;
    const patch = {};
    patch[field] = event.detail.value;
    this.setData(patch);
  },

  switchMode(event) {
    this.setData({ mode: event.currentTarget.dataset.mode, error: '' });
  },

  toggleAgree() {
    this.setData({ agreed: !this.data.agreed });
  },

  showAgreement(event) {
    const kind = (event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.kind) || '';
    const title = kind === 'privacy' ? '隐私政策' : '用户协议';
    const content = kind === 'privacy'
      ? '研伴小程序仅在获得你同意后使用微信身份完成登录，用于同步你在桌面研伴中的项目、对话、产物和任务；不会读取或上传你的其他个人信息。'
      : '研伴小程序用于配合桌面研伴同步内容与派发任务。登录即表示你同意使用同一研伴账号；所有 AI 内容均在你自己电脑上的桌面研伴中运行。';
    wx.showModal({ title, content, showCancel: false, confirmText: '我知道了' });
  },

  ensureAgreed() {
    if (this.data.agreed) return true;
    wx.showToast({ title: '请先阅读并同意用户协议和隐私政策', icon: 'none' });
    return false;
  },

  wechatLogin() {
    if (this.data.submitting) return;
    if (!this.ensureAgreed()) return;
    this.setData({ submitting: true, error: '' });
    wxLoginCode()
      .then((code) => api.callPublic('wechat_login', { login_code: code }))
      .then((session) => {
        api.saveSession(session);
        this.setData({ submitting: false });
        wx.switchTab({ url: '/pages/home/home' });
      })
      .catch((error) => {
        this.setData({ submitting: false, error: error.message || '微信登录失败，请重试' });
      });
  },

  submitPassword() {
    if (this.data.submitting) return;
    if (!this.ensureAgreed()) return;
    const account = (this.data.account || '').trim();
    const password = this.data.password || '';
    if (!account) {
      this.setData({ error: '请输入账号' });
      return;
    }
    if (password.length < 8) {
      this.setData({ error: '密码至少 8 位' });
      return;
    }
    this.setData({ submitting: true, error: '' });
    api.callPublic('login_password', { account, password })
      .then((session) => {
        api.saveSession(session);
        this.setData({ submitting: false });
        wx.switchTab({ url: '/pages/home/home' });
      })
      .catch((error) => {
        this.setData({ submitting: false, error: error.message || '登录失败，请检查账号密码' });
      });
  },

  submitRegister() {
    if (this.data.submitting) return;
    if (!this.ensureAgreed()) return;
    const account = (this.data.account || '').trim();
    const password = this.data.password || '';
    const nickname = (this.data.nickname || '').trim();
    if (!account) {
      this.setData({ error: '请输入账号（4–64 个字符）' });
      return;
    }
    if (password.length < 8) {
      this.setData({ error: '密码至少 8 位' });
      return;
    }
    this.setData({ submitting: true, error: '' });
    api.callPublic('register', { account, password, nickname })
      .then((session) => {
        api.saveSession(session);
        this.setData({ submitting: false });
        wx.switchTab({ url: '/pages/home/home' });
      })
      .catch((error) => {
        this.setData({ submitting: false, error: error.message || '注册失败，请稍后重试' });
      });
  },

  backHome() {
    wx.switchTab({ url: '/pages/home/home' });
  }
});
