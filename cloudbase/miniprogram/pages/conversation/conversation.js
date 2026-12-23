const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    syncId: '',
    loading: true,
    error: '',
    title: '',
    updatedText: '',
    messages: []
  },

  onLoad(options) {
    const syncId = decodeURIComponent((options && options.sync_id) || '');
    if (!syncId) {
      this.setData({ loading: false, error: '缺少对话标识，请返回首页重新打开。' });
      return;
    }
    this.setData({ syncId });
    this.load();
  },

  load() {
    if (!api.isLoggedIn()) {
      this.setData({ loading: false, error: '请先登录后查看对话。' });
      return;
    }
    this.setData({ loading: true, error: '' });
    api.callAuth('msync_pull', { kinds: ['conversation'] })
      .then((data) => {
        const item = (data.items || []).find((entry) => entry.sync_id === this.data.syncId);
        if (!item) {
          this.setData({ loading: false, error: '没有找到这个对话，可能尚未同步或已被删除。' });
          return;
        }
        const payload = fmt.parsePayload(item) || {};
        const messages = (Array.isArray(payload.messages) ? payload.messages : []).map((message, index) => ({
          key: index,
          role_label: fmt.roleLabel(message.role),
          role_class: message.role || 'other',
          content: String(message.content || ''),
          truncated: Boolean(message.truncated),
          time_text: fmt.formatTime(message.created_at_ms)
        }));
        this.setData({
          loading: false,
          title: payload.title || '对话详情',
          updatedText: fmt.formatTime(payload.updated_at_ms || item.updated_at_ms),
          messages
        });
      })
      .catch((error) => {
        this.setData({ loading: false, error: error.message || '加载对话失败' });
      });
  }
});
