App({
  onLaunch() {
    if (!wx.cloud) {
      console.error('当前基础库不支持云开发，请升级微信客户端');
      return;
    }
    wx.cloud.init({
      // 绑定时替换为 CloudBase 环境 ID（当前方案：horizontal-louse）
      env: 'YOUR_CLOUD_ENV_ID',
      traceUser: true
    });
  }
});
