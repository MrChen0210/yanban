const api = require('../../utils/api');
const fmt = require('../../utils/format');
Page({
  data: { syncId: '', loading: true, error: '', title: '', typeLabel: '', version: 0, updatedText: '', truncated: false, content: '', favorite: false },
  onLoad(options) {
    const syncId = decodeURIComponent((options && options.sync_id) || '');
    if (!syncId) { this.setData({ loading: false, error: '缺少产物标识，请返回重新打开。' }); return; }
    this.setData({ syncId });
    this.load();
  },
  load() {
    if (!api.isLoggedIn()) { this.setData({ loading: false, error: '请先登录后查看产物。' }); return; }
    this.setData({ loading: true, error: '' });
    api.callAuth('msync_pull', { kinds: ['artifact'] }).then((data) => {
      const item = (data.items || []).find((e) => e.sync_id === this.data.syncId);
      if (!item) { this.setData({ loading: false, error: '没有找到这个产物，可能尚未同步或已被删除。' }); return; }
      const payload = fmt.parsePayload(item) || {};
      this.setData({
        loading: false, title: payload.title || '产物详情',
        typeLabel: fmt.artifactTypeLabel(payload.type), version: payload.version || 0,
        updatedText: fmt.formatTime(payload.updated_at_ms || item.updated_at_ms),
        truncated: Boolean(payload.truncated), content: String(payload.content || ''),
        favorite: Boolean(payload.favorite)
      });
    }).catch((error) => this.setData({ loading: false, error: error.message || '加载产物失败' }));
  },
  toggleFavorite() {
    const favorite = !this.data.favorite;
    this.setData({ favorite });
    api.callAuth('martifact_favorite', { sync_id: this.data.syncId, favorite })
      .then(() => wx.showToast({ title: favorite ? '已收藏' : '已取消收藏', icon: 'success' }))
      .catch((e) => { this.setData({ favorite: !favorite }); wx.showToast({ title: e.message || '同步失败', icon: 'none' }); });
  },
  onShareAppMessage() {
    return { title: '研伴产物：' + (this.data.title || '产物'), path: '/pages/artifact/artifact?sync_id=' + encodeURIComponent(this.data.syncId) };
  },
  saveContent() {
    if (!this.data.content) return;
    wx.setClipboardData({
      data: this.data.content,
      success: () => wx.showModal({
        title: '已复制到剪贴板',
        content: '小程序不能把任意文件直接保存到手机，已复制产物文本，粘贴到文档或笔记即可保存。完整文件请在桌面研伴导出。',
        showCancel: false
      })
    });
  },
  copyContent() {
    if (!this.data.content) return;
    wx.setClipboardData({ data: this.data.content, success: () => wx.showToast({ title: '内容已复制', icon: 'success' }) });
  }
});
