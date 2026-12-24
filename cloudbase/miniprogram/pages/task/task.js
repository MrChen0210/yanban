const api = require('../../utils/api');
const fmt = require('../../utils/format');
Page({
  data: { taskId: '', loading: true, error: '', task: null, approvals: [], editOpen: false, editTitle: '', editContent: '' },
  onLoad(options) {
    this.setData({ taskId: decodeURIComponent((options && options.task_id) || '') });
    this.load();
  },
  onShow() { this.startPolling(); },
  onHide() { this.stopPolling(); },
  onUnload() { this.stopPolling(); },
  onPullDownRefresh() { this.load(true).finally(() => wx.stopPullDownRefresh()); },
  startPolling() {
    this.stopPolling();
    this.timer = setInterval(() => {
      const t = this.data.task;
      if (t && ['pending', 'claimed', 'running', 'waiting_approval'].includes(t.status)) this.load(true);
    }, 8000);
  },
  stopPolling() { if (this.timer) { clearInterval(this.timer); this.timer = null; } },
  load(silent) {
    if (!this.data.taskId) { this.setData({ loading: false, error: '缺少任务标识' }); return Promise.resolve(); }
    if (!silent) this.setData({ loading: true, error: '' });
    return api.callAuth('mtask_list', { limit: 100 }).then((data) => {
      const found = (data.items || []).find((t) => t.task_id === this.data.taskId);
      if (!found) { this.setData({ loading: false, error: '没有找到这个任务' }); return; }
      this.setData({
        loading: false, error: '',
        task: Object.assign({}, found, {
          status_label: fmt.taskStatusLabel(found.status), status_class: fmt.taskStatusClass(found.status),
          created_text: fmt.formatTime(found.created_at_ms), updated_text: fmt.formatTime(found.updated_at_ms),
          can_cancel: ['pending', 'claimed', 'running', 'waiting_approval'].includes(found.status),
          can_retry: found.status === 'failed' || found.status === 'cancelled',
          can_edit: found.status === 'pending',
          can_delete: !['running', 'claimed', 'waiting_approval'].includes(found.status),
          steps: Array.isArray(found.steps) ? found.steps : []
        })
      });
      this.loadApprovals();
    }).catch((e) => { if (!silent) this.setData({ loading: false, error: e.message || '加载失败' }); });
  },
  loadApprovals() {
    api.callAuth('mapproval_list', {}).then((data) => {
      this.setData({ approvals: (data.items || []).filter((a) => a.status === 'pending' && a.task_id === this.data.taskId) });
    }).catch(() => {});
  },
  onApprovalDecided() { this.loadApprovals(); this.load(true); },
  openEdit() {
    if (this.data.task) this.setData({ editOpen: true, editTitle: this.data.task.title, editContent: this.data.task.content });
  },
  onEditInput(event) {
    const patch = {};
    patch[event.currentTarget.dataset.field] = event.detail.value;
    this.setData(patch);
  },
  closeEdit() { this.setData({ editOpen: false }); },
  saveEdit() {
    api.callAuth('mtask_edit', {
      task_id: this.data.taskId,
      title: (this.data.editTitle || '').trim(),
      content: this.data.editContent || ''
    }).then(() => { this.closeEdit(); wx.showToast({ title: '已修改', icon: 'success' }); this.load(true); })
      .catch((e) => wx.showToast({ title: e.message || '修改失败', icon: 'none' }));
  },
  deleteTask() {
    wx.showModal({
      title: '删除任务', content: '确定删除这条任务吗？',
      confirmColor: '#e40014',
      success: (res) => {
        if (!res.confirm) return;
        api.callAuth('mtask_delete', { task_id: this.data.taskId }).then(() => {
          wx.showToast({ title: '已删除', icon: 'success' });
          setTimeout(() => wx.navigateBack({ delta: 1 }), 500);
        }).catch((e) => wx.showToast({ title: e.message || '删除失败', icon: 'none' }));
      }
    });
  },
  copyResult() {
    if (!this.data.task || !this.data.task.result) return;
    wx.setClipboardData({ data: this.data.task.result, success: () => wx.showToast({ title: '结果已复制', icon: 'success' }) });
  },
  cancelTask() {
    wx.showModal({
      title: '取消任务', content: '确定取消这条任务吗？',
      success: (res) => {
        if (!res.confirm) return;
        api.callAuth('mtask_cancel', { task_id: this.data.taskId }).then(() => this.load(true))
          .catch((e) => wx.showToast({ title: e.message || '取消失败', icon: 'none' }));
      }
    });
  },
  retryTask() {
    api.callAuth('mtask_retry', { task_id: this.data.taskId }).then((data) => {
      wx.showToast({ title: '已重新派发', icon: 'success' });
      if (data.task && data.task.task_id) this.setData({ taskId: data.task.task_id });
      this.load(true);
    }).catch((e) => wx.showToast({ title: e.message || '重试失败', icon: 'none' }));
  }
});
