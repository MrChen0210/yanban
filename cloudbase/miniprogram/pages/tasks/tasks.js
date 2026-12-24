const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');
const liststate = require('../../utils/liststate');

const GROUPS = [
  { key: 'need', title: '需要你' },
  { key: 'running', title: '运行中' },
  { key: 'active', title: '活跃' },
  { key: 'handled', title: '已处理' }
];

Page({
  data: {
    loggedIn: false, loading: true, error: '', filter: 'all',
    groups: [], tasks: [], all: [], approvals: [], expanded: {},
    editTask: null, editTitle: '', editContent: '', undo: null
  },
  onShow() { this.load(); this.startPolling(); },
  onHide() { this.stopPolling(); },
  onUnload() { this.stopPolling(); },
  onPullDownRefresh() { this.load().finally(() => wx.stopPullDownRefresh()); },
  startPolling() {
    this.stopPolling();
    this.timer = setInterval(() => { if (this.data.loggedIn) this.load(true); }, 10000);
  },
  stopPolling() { if (this.timer) { clearInterval(this.timer); this.timer = null; } },
  load(silent) {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) { this.setData({ loading: false, error: '', tasks: [], all: [], groups: [], approvals: [] }); return Promise.resolve(); }
    if (!silent) this.setData({ loading: true, error: '' });
    return Promise.all([
      api.callAuth('mtask_list', { limit: 100 }),
      api.callAuth('mapproval_list', {}).catch(() => ({ items: [] }))
    ]).then(([data, approvalData]) => {
      const expanded = this.data.expanded || {};
      const swipeMap = {};
      this.data.all.forEach((t) => { swipeMap[t.task_id] = t.swipeX || 0; });
      const all = liststate.sortTasks((data.items || []).map((task) => liststate.decorateTask(Object.assign({}, task, {
        status_label: fmt.taskStatusLabel(task.status),
        status_class: fmt.taskStatusClass(task.status),
        truncated_result: String(task.result || '').slice(0, 120),
        created_text: fmt.formatTime(task.created_at_ms),
        updated_text: fmt.relativeTime(task.updated_at_ms),
        expanded: Boolean(expanded[task.task_id]),
        swipeX: swipeMap[task.task_id] || 0,
        can_cancel: ['pending', 'claimed', 'running', 'waiting_approval'].includes(task.status),
        can_retry: task.status === 'failed' || task.status === 'cancelled',
        can_edit: task.status === 'pending',
        can_delete: !['running', 'claimed', 'waiting_approval'].includes(task.status)
      }))));
      this.setData({
        loading: false, error: '', all,
        approvals: (approvalData.items || []).filter((a) => a.status === 'pending')
      });
      this.applyFilter();
    }).catch((error) => { if (!silent) this.setData({ loading: false, error: error.message || '加载任务失败' }); });
  },
  setFilter(event) { this.setData({ filter: event.currentTarget.dataset.filter }); this.applyFilter(); },
  applyFilter() {
    const f = this.data.filter;
    let list = this.data.all;
    if (f === 'active') list = list.filter((t) => ['pending', 'claimed', 'running', 'waiting_approval'].includes(t.status));
    if (f === 'done') list = list.filter((t) => t.status === 'done');
    if (f === 'failed') list = list.filter((t) => t.status === 'failed' || t.status === 'cancelled');
    const groups = GROUPS.map((g) => ({
      key: g.key, title: g.title,
      items: list.filter((t) => t.group === g.key)
    })).filter((g) => g.items.length);
    this.setData({ tasks: list, groups });
  },
  goLogin() { wx.navigateTo({ url: '/pages/login/login' }); },
  newTask() { wx.navigateTo({ url: '/pages/task-new/task-new' }); },
  openTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.all.find((t) => t.task_id === taskId);
    if (task) local.markRead('task:' + taskId, task.updated_at_ms);
    wx.navigateTo({ url: '/pages/task/task?task_id=' + encodeURIComponent(taskId) });
  },
  toggleResult(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const expanded = Object.assign({}, this.data.expanded);
    expanded[taskId] = !expanded[taskId];
    const all = this.data.all.map((t) => t.task_id === taskId ? Object.assign({}, t, { expanded: !t.expanded }) : t);
    this.setData({ expanded, all });
    this.applyFilter();
  },
  cancelTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    wx.showModal({
      title: '取消任务', content: '确定取消这条任务吗？桌面研伴将不再执行。',
      success: (res) => {
        if (!res.confirm) return;
        api.callAuth('mtask_cancel', { task_id: taskId }).then(() => { wx.showToast({ title: '已取消', icon: 'success' }); this.load(true); })
          .catch((e) => wx.showToast({ title: e.message || '取消失败', icon: 'none' }));
      }
    });
  },
  retryTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    api.callAuth('mtask_retry', { task_id: taskId }).then(() => { wx.showToast({ title: '已重新派发', icon: 'success' }); this.load(true); })
      .catch((e) => wx.showToast({ title: e.message || '重试失败', icon: 'none' }));
  },
  onApprovalDecided() { this.load(true); },
  // 左滑已处理/删除、长按置顶/标未读
  onSwipeStart(event) { this.swipeStartX = event.touches[0].clientX; },
  onSwipeMove(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const all = this.data.all.map((t) => t.task_id === taskId
      ? Object.assign({}, t, { swipeX: liststate.swipeOffset(this.swipeStartX, event.touches[0].clientX, t.swipeX <= -300) }) : t);
    this.setData({ all }); this.applyFilter();
  },
  onSwipeEnd(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const all = this.data.all.map((t) => t.task_id === taskId
      ? Object.assign({}, t, { swipeX: t.swipeX < -150 ? -300 : 0 }) : t);
    this.setData({ all }); this.applyFilter();
  },
  onTaskLongPress(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.all.find((t) => t.task_id === taskId);
    if (!task) return;
    wx.showActionSheet({
      itemList: [task.pinned ? '取消置顶' : '置顶', '标为未读', task.handled ? '取消已处理' : '已处理'],
      success: (res) => {
        if (res.tapIndex === 0) local.setPinned('task:' + taskId, !task.pinned);
        if (res.tapIndex === 1) local.markUnread('task:' + taskId);
        if (res.tapIndex === 2) local.setHandled('task:' + taskId, !task.handled);
        this.load(true);
      }
    });
  },
  handleTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    local.setHandled('task:' + taskId, true);
    this.showUndo('已标为已处理', () => local.setHandled('task:' + taskId, false));
    this.load(true);
  },
  deleteTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.all.find((t) => t.task_id === taskId);
    api.callAuth('mtask_delete', { task_id: taskId }).then(() => {
      this.showUndo('任务已删除', () => {
        if (!task) return;
        api.callAuth('mtask_create', {
          title: task.title, content: task.content,
          project_sync_id: task.project_sync_id || '', model: task.model || '',
          thinking: task.thinking || '', permission: task.permission || ''
        }).then(() => this.load(true)).catch(() => {});
      });
      this.load(true);
    }).catch((e) => wx.showToast({ title: e.message || '删除失败', icon: 'none' }));
  },
  openEdit(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.all.find((t) => t.task_id === taskId);
    if (task) this.setData({ editTask: task, editTitle: task.title, editContent: task.content });
  },
  onEditInput(event) {
    const patch = {};
    patch[event.currentTarget.dataset.field] = event.detail.value;
    this.setData(patch);
  },
  closeEdit() { this.setData({ editTask: null }); },
  saveEdit() {
    const task = this.data.editTask;
    if (!task) return;
    api.callAuth('mtask_edit', {
      task_id: task.task_id,
      title: (this.data.editTitle || '').trim(),
      content: this.data.editContent || ''
    }).then(() => {
      this.closeEdit();
      wx.showToast({ title: '已修改', icon: 'success' });
      this.load(true);
    }).catch((e) => wx.showToast({ title: e.message || '修改失败', icon: 'none' }));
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
    this.load(true);
  }
});
