const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');
const liststate = require('../../utils/liststate');
Page({
  data: { loading: true, error: '', keyword: '', all: [], conversations: [], undo: null },
  onShow() { this.load(); },
  onPullDownRefresh() { this.load().finally(() => wx.stopPullDownRefresh()); },
  load() {
    if (!api.isLoggedIn()) { this.setData({ loading: false, error: '请先登录' }); return Promise.resolve(); }
    this.setData({ loading: true, error: '' });
    return api.callAuth('msync_pull', { kinds: ['conversation', 'project'] }).then((data) => {
      const projectNames = {};
      const conversations = [];
      (data.items || []).forEach((item) => {
        const payload = fmt.parsePayload(item) || {};
        if (item.kind === 'project') projectNames[item.sync_id] = payload.name || '';
        if (item.kind === 'conversation') {
          const messages = Array.isArray(payload.messages) ? payload.messages : [];
          const last = messages.length ? messages[messages.length - 1] : null;
          conversations.push(liststate.decorateConversation({
            sync_id: item.sync_id, title: payload.title || '未命名对话',
            project_sync_id: payload.project_sync_id || '',
            message_count: messages.length,
            preview: last ? String(last.content || '').slice(0, 90) : '暂无消息',
            updated_at_ms: item.updated_at_ms, updated_text: fmt.relativeTime(item.updated_at_ms),
            swipeX: 0
          }));
        }
      });
      conversations.forEach((c) => { c.project_name = projectNames[c.project_sync_id] || ''; });
      const visible = liststate.sortConversations(conversations.filter((c) => !c.hidden));
      this.setData({ loading: false, all: visible });
      this.applyFilter();
    }).catch((error) => this.setData({ loading: false, error: error.message || '加载失败' }));
  },
  onSearch(event) { this.setData({ keyword: event.detail.value }); this.applyFilter(); },
  clearSearch() { this.setData({ keyword: '' }); this.applyFilter(); },
  applyFilter() {
    const kw = (this.data.keyword || '').trim().toLowerCase();
    const list = kw ? this.data.all.filter((c) => (c.title + c.preview + c.project_name).toLowerCase().includes(kw)) : this.data.all;
    this.setData({ conversations: list });
  },
  openConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conv = this.data.all.find((c) => c.sync_id === syncId);
    if (conv) local.markRead('conv:' + syncId, conv.updated_at_ms);
    wx.navigateTo({ url: '/pages/conversation/conversation?sync_id=' + encodeURIComponent(syncId) });
  },
  onSwipeStart(event) { this.swipeStartX = event.touches[0].clientX; },
  onSwipeMove(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const all = this.data.all.map((c) => c.sync_id === syncId
      ? Object.assign({}, c, { swipeX: liststate.swipeOffset(this.swipeStartX, event.touches[0].clientX, c.swipeX <= -300) }) : c);
    this.setData({ all }); this.applyFilter();
  },
  onSwipeEnd(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const all = this.data.all.map((c) => c.sync_id === syncId
      ? Object.assign({}, c, { swipeX: c.swipeX < -150 ? -300 : 0 }) : c);
    this.setData({ all }); this.applyFilter();
  },
  onLongPress(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conv = this.data.all.find((c) => c.sync_id === syncId);
    if (!conv) return;
    wx.showActionSheet({
      itemList: [conv.pinned ? '取消置顶' : '置顶', '标为未读', conv.handled ? '取消已处理' : '已处理'],
      success: (res) => {
        if (res.tapIndex === 0) local.setPinned('conv:' + syncId, !conv.pinned);
        if (res.tapIndex === 1) local.markUnread('conv:' + syncId);
        if (res.tapIndex === 2) local.setHandled('conv:' + syncId, !conv.handled);
        this.load();
      }
    });
  },
  handleConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    local.setHandled('conv:' + syncId, true);
    this.showUndo('已标为已处理', () => local.setHandled('conv:' + syncId, false));
    this.load();
  },
  deleteConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    local.setHidden('conv:' + syncId, true);
    this.showUndo('已从手机列表删除', () => local.setHidden('conv:' + syncId, false));
    this.load();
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
    this.load();
  }
});
