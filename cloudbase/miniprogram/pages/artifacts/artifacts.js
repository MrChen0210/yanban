const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    loggedIn: false,
    loading: false,
    error: '',
    artifacts: []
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
      this.setData({ loading: false, error: '', artifacts: [] });
      return Promise.resolve();
    }
    this.setData({ loading: true, error: '' });
    return api.callAuth('msync_pull', { kinds: ['artifact'] })
      .then((data) => {
        const artifacts = (data.items || []).map((item) => {
          const payload = fmt.parsePayload(item) || {};
          return {
            sync_id: item.sync_id,
            title: payload.title || '未命名产物',
            type_label: fmt.artifactTypeLabel(payload.type),
            version: payload.version || 0,
            truncated: Boolean(payload.truncated),
            updated_text: fmt.formatTime(payload.updated_at_ms || item.updated_at_ms)
          };
        });
        this.setData({ loading: false, artifacts });
      })
      .catch((error) => {
        this.setData({ loading: false, error: error.message || '加载产物失败' });
      });
  },

  goLogin() {
    wx.navigateTo({ url: '/pages/login/login' });
  },

  openArtifact(event) {
    const syncId = event.currentTarget.dataset.syncId;
    if (!syncId) return;
    wx.navigateTo({ url: '/pages/artifact/artifact?sync_id=' + encodeURIComponent(syncId) });
  }
});
