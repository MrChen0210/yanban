const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');
Page({
  data: { loggedIn: false, loading: false, error: '', all: [], artifacts: [], keyword: '', filter: 'all', batchMode: false, selected: {}, selectedCount: 0, undo: null },
  onShow() { this.refresh(); },
  onPullDownRefresh() { this.refresh().finally(() => wx.stopPullDownRefresh()); },
  refresh() {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) { this.setData({ loading: false, error: '', all: [], artifacts: [] }); return Promise.resolve(); }
    this.setData({ loading: true, error: '' });
    return api.callAuth('msync_pull', { kinds: ['artifact'] }).then((data) => {
      const all = (data.items || []).map((item) => {
        const payload = fmt.parsePayload(item) || {};
        return {
          sync_id: item.sync_id, title: payload.title || '未命名产物',
          type: payload.type || '', type_label: fmt.artifactTypeLabel(payload.type),
          tile: String(payload.title || '物').slice(0, 1),
          version: payload.version || 0, truncated: Boolean(payload.truncated),
          favorite: Boolean(payload.favorite),
          preview: String(payload.content || '').slice(0, 90),
          content: String(payload.content || ''),
          updated_at_ms: payload.updated_at_ms || item.updated_at_ms,
          updated_text: fmt.relativeTime(payload.updated_at_ms || item.updated_at_ms)
        };
      }).filter((a) => !local.isHidden('artifact:' + a.sync_id))
        .sort((a, b) => b.updated_at_ms - a.updated_at_ms);
      this.setData({ loading: false, all });
      this.applyFilter();
    }).catch((error) => this.setData({ loading: false, error: error.message || '加载产物失败' }));
  },
  onSearch(event) { this.setData({ keyword: event.detail.value }); this.applyFilter(); },
  clearSearch() { this.setData({ keyword: '' }); this.applyFilter(); },
  setFilter(event) { this.setData({ filter: event.currentTarget.dataset.filter }); this.applyFilter(); },
  applyFilter() {
    const kw = (this.data.keyword || '').trim().toLowerCase();
    let list = this.data.all;
    if (this.data.filter === 'favorite') list = list.filter((a) => a.favorite);
    if (kw) list = list.filter((a) => (a.title + a.preview + a.type_label).toLowerCase().includes(kw));
    this.setData({ artifacts: list });
  },
  toggleFavorite(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const target = this.data.all.find((a) => a.sync_id === syncId);
    if (!target) return;
    const favorite = !target.favorite;
    const all = this.data.all.map((a) => a.sync_id === syncId ? Object.assign({}, a, { favorite }) : a);
    this.setData({ all });
    this.applyFilter();
    api.callAuth('martifact_favorite', { sync_id: syncId, favorite }).catch((e) => {
      wx.showToast({ title: e.message || '收藏同步失败', icon: 'none' });
      this.refresh();
    });
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  toggleBatch() {
    this.setData({ batchMode: !this.data.batchMode, selected: {}, selectedCount: 0 });
  },
  toggleSelect(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const selected = Object.assign({}, this.data.selected);
    if (selected[syncId]) delete selected[syncId]; else selected[syncId] = true;
    this.setData({ selected, selectedCount: Object.keys(selected).length });
  },
  selectedItems() {
    return this.data.all.filter((a) => this.data.selected[a.sync_id]);
  },
  batchFavorite() {
    const items = this.selectedItems();
    if (!items.length) return;
    Promise.all(items.map((a) => api.callAuth('martifact_favorite', { sync_id: a.sync_id, favorite: true }).catch(() => null)))
      .then(() => { wx.showToast({ title: '已收藏 ' + items.length + ' 个', icon: 'success' }); this.toggleBatch(); this.refresh(); });
  },
  batchSave() {
    const items = this.selectedItems();
    if (!items.length) return;
    const text = items.map((a) => '【' + a.title + '】\n' + (a.content || a.preview)).join('\n\n---\n\n');
    wx.setClipboardData({
      data: text,
      success: () => wx.showModal({
        title: '已复制到剪贴板',
        content: '小程序不能把任意文件直接保存到手机，已把所选产物文本复制，粘贴到文档或笔记即可保存。完整文件请在桌面研伴导出。',
        showCancel: false
      })
    });
  },
  batchDelete() {
    const items = this.selectedItems();
    if (!items.length) return;
    items.forEach((a) => local.setHidden('artifact:' + a.sync_id, true));
    this.toggleBatch();
    this.showUndo('已从手机列表删除 ' + items.length + ' 个产物', () => {
      items.forEach((a) => local.setHidden('artifact:' + a.sync_id, false));
    });
    this.refresh();
  },
  onShareAppMessage() {
    const items = this.selectedItems();
    const title = items.length
      ? '研伴产物：' + items.map((a) => a.title).slice(0, 3).join('、') + (items.length > 3 ? ' 等 ' + items.length + ' 个' : '')
      : '研伴AI助手 · 桌面研伴的移动端';
    return { title, path: '/pages/artifacts/artifacts' };
  },
  showUndo(text, undoFn) {
    if (this.undoTimer) clearTimeout(this.undoTimer);
    this.undoFn = undoFn;
    this.setData({ undo: { text } });
    this.undoTimer = setTimeout(() => this.setData({ undo: null }), 5000);
  },
  onUndoTap() {
    if (this.undoFn) this.undoFn();
    if (this.undoTimer) clearTimeout(this.undoTimer);
    this.setData({ undo: null });
    this.refresh();
  },
  openArtifact(event) {
    if (this.data.batchMode) { this.toggleSelect(event); return; }
    wx.navigateTo({ url: '/pages/artifact/artifact?sync_id=' + encodeURIComponent(event.currentTarget.dataset.syncId) });
  }
});
