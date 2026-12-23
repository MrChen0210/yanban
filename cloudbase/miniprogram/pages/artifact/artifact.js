const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    syncId: '',
    loading: true,
    error: '',
    title: '',
    typeLabel: '',
    version: 0,
    updatedText: '',
    truncated: false,
    content: ''
  },

  onLoad(options) {
    const syncId = decodeURIComponent((options && options.sync_id) || '');
    if (!syncId) {
      this.setData({ loading: false, error: '缺少产物标识，请返回产物列表重新打开。' });
      return;
    }
    this.setData({ syncId });
    this.load();
  },

  load() {
    if (!api.isLoggedIn()) {
      this.setData({ loading: false, error: '请先登录后查看产物。' });
      return;
    }
    this.setData({ loading: true, error: '' });
    api.callAuth('msync_pull', { kinds: ['artifact'] })
      .then((data) => {
        const item = (data.items || []).find((entry) => entry.sync_id === this.data.syncId);
        if (!item) {
          this.setData({ loading: false, error: '没有找到这个产物，可能尚未同步或已被删除。' });
          return;
        }
        const payload = fmt.parsePayload(item) || {};
        this.setData({
          loading: false,
          title: payload.title || '产物详情',
          typeLabel: fmt.artifactTypeLabel(payload.type),
          version: payload.version || 0,
          updatedText: fmt.formatTime(payload.updated_at_ms || item.updated_at_ms),
          truncated: Boolean(payload.truncated),
          content: String(payload.content || '')
        });
      })
      .catch((error) => {
        this.setData({ loading: false, error: error.message || '加载产物失败' });
      });
  }
});
