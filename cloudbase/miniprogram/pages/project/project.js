const api = require('../../utils/api');
const fmt = require('../../utils/format');
Page({
  data: {
    syncId: '', isNew: true, loading: false, error: '',
    name: '', description: '', saving: false, conversations: []
  },
  onLoad(options) {
    const syncId = decodeURIComponent((options && options.sync_id) || '');
    this.setData({ syncId, isNew: !syncId });
    wx.setNavigationBarTitle({ title: syncId ? '项目详情' : '新建项目' });
    if (syncId) this.load();
  },
  onPullDownRefresh() { this.load().finally(() => wx.stopPullDownRefresh()); },
  load() {
    if (!this.data.syncId) return Promise.resolve();
    this.setData({ loading: true, error: '' });
    return api.callAuth('msync_pull', { kinds: ['project', 'conversation'] }).then((data) => {
      const item = (data.items || []).find((e) => e.kind === 'project' && e.sync_id === this.data.syncId);
      if (!item) { this.setData({ loading: false, error: '没有找到这个项目' }); return; }
      const payload = fmt.parsePayload(item) || {};
      const conversations = (data.items || [])
        .filter((e) => e.kind === 'conversation')
        .map((e) => ({ item: e, payload: fmt.parsePayload(e) || {} }))
        .filter((e) => (e.payload.project_sync_id || '') === this.data.syncId)
        .map((e) => {
          const messages = Array.isArray(e.payload.messages) ? e.payload.messages : [];
          const last = messages.length ? messages[messages.length - 1] : null;
          return {
            sync_id: e.item.sync_id, title: e.payload.title || '未命名对话',
            preview: last ? String(last.content || '').slice(0, 80) : '暂无消息',
            updated_text: fmt.relativeTime(e.item.updated_at_ms), updated_at_ms: e.item.updated_at_ms
          };
        })
        .sort((a, b) => b.updated_at_ms - a.updated_at_ms);
      this.setData({
        loading: false, name: payload.name || '', description: payload.description || '', conversations
      });
    }).catch((e) => this.setData({ loading: false, error: e.message || '加载失败' }));
  },
  onInput(event) {
    const patch = {};
    patch[event.currentTarget.dataset.field] = event.detail.value;
    this.setData(patch);
  },
  save() {
    const name = (this.data.name || '').trim();
    if (!name) { this.setData({ error: '请填写项目名称' }); return; }
    if (this.data.saving) return;
    this.setData({ saving: true, error: '' });
    api.callAuth('mproject_save', { sync_id: this.data.syncId, name, description: this.data.description })
      .then((data) => {
        this.setData({ saving: false, syncId: data.project.sync_id, isNew: false });
        wx.showToast({ title: '项目已保存', icon: 'success' });
        wx.setNavigationBarTitle({ title: '项目详情' });
        this.load();
      })
      .catch((e) => this.setData({ saving: false, error: e.message || '保存失败' }));
  },
  deleteProject() {
    wx.showModal({
      title: '删除项目', content: '确定删除这个项目吗？项目下的对话不会被删除。',
      confirmColor: '#e40014',
      success: (res) => {
        if (!res.confirm) return;
        api.callAuth('mproject_delete', { sync_id: this.data.syncId }).then(() => {
          wx.showToast({ title: '已删除', icon: 'success' });
          setTimeout(() => wx.navigateBack({ delta: 1 }), 500);
        }).catch((e) => wx.showToast({ title: e.message || '删除失败', icon: 'none' }));
      }
    });
  },
  newTaskInProject() {
    wx.navigateTo({ url: '/pages/task-new/task-new?project_sync_id=' + encodeURIComponent(this.data.syncId) });
  },
  openConversation(event) {
    wx.navigateTo({ url: '/pages/conversation/conversation?sync_id=' + encodeURIComponent(event.currentTarget.dataset.syncId) });
  }
});
