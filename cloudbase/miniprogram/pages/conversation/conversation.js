const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');

function deriveSteps(task) {
  if (Array.isArray(task.steps) && task.steps.length) return task.steps;
  // 桌面未上报步骤时，按任务状态如实推导，不编造执行细节。
  const steps = [{ label: '已派发，等待桌面领取', status: 'done', detail: '' }];
  if (task.status === 'pending') steps.push({ label: '排队中', status: 'waiting', detail: '桌面离线或忙碌时在这里等待' });
  if (task.status === 'claimed' || task.status === 'running') steps.push({ label: '桌面执行中', status: 'running', detail: '' });
  if (task.status === 'waiting_approval') steps.push({ label: '等待你确认', status: 'waiting', detail: '确认后桌面继续执行' });
  if (task.status === 'done') steps.push({ label: '执行完成', status: 'done', detail: '' });
  if (task.status === 'failed') steps.push({ label: '执行失败', status: 'failed', detail: '' });
  if (task.status === 'cancelled') steps.push({ label: '已取消', status: 'failed', detail: '' });
  return steps;
}

Page({
  data: {
    syncId: '', loading: true, error: '', title: '', updatedText: '',
    projectSyncId: '', messages: [], followups: [], artifacts: [], approvals: [],
    sending: false, deviceOnline: null, runningTaskId: '',
    editTask: null, editContent: '', undo: null
  },
  onLoad(options) {
    const syncId = decodeURIComponent((options && options.sync_id) || '');
    if (!syncId) { this.setData({ loading: false, error: '缺少对话标识，请返回重新打开。' }); return; }
    this.setData({ syncId });
    this.load();
  },
  onShow() { if (this.data.syncId && !this.data.loading) { this.loadFollowups(); this.loadApprovals(); } this.startPolling(); },
  onHide() { this.stopPolling(); },
  onUnload() { this.stopPolling(); },
  startPolling() {
    this.stopPolling();
    this.timer = setInterval(() => {
      const active = this.data.followups.some((f) => ['pending', 'claimed', 'running', 'waiting_approval'].includes(f.status));
      if (active) { this.loadFollowups(true); this.loadApprovals(); }
    }, 8000);
  },
  stopPolling() { if (this.timer) { clearInterval(this.timer); this.timer = null; } },
  load() {
    if (!api.isLoggedIn()) { this.setData({ loading: false, error: '请先登录后查看对话。' }); return; }
    this.setData({ loading: true, error: '' });
    api.callAuth('msync_pull', { kinds: ['conversation', 'device', 'artifact'] }).then((data) => {
      const item = (data.items || []).find((e) => e.kind === 'conversation' && e.sync_id === this.data.syncId);
      const deviceItem = (data.items || []).find((e) => e.kind === 'device');
      let deviceOnline = null;
      if (deviceItem) {
        const dp = fmt.parsePayload(deviceItem) || {};
        deviceOnline = fmt.isOnline(Number(dp.last_seen_ms || deviceItem.updated_at_ms || 0));
      }
      const artifacts = (data.items || [])
        .filter((e) => e.kind === 'artifact')
        .map((e) => ({ item: e, payload: fmt.parsePayload(e) || {} }))
        .filter((e) => e.payload.conversation_sync_id === this.data.syncId)
        .map((e) => ({
          sync_id: e.item.sync_id, title: e.payload.title || '未命名产物',
          type_label: fmt.artifactTypeLabel(e.payload.type),
          tile: String(e.payload.title || '物').slice(0, 1),
          version: e.payload.version || 0
        }));
      if (!item) { this.setData({ loading: false, error: '没有找到这个对话，可能尚未同步或已被删除。', deviceOnline, artifacts }); return; }
      const payload = fmt.parsePayload(item) || {};
      const messages = (Array.isArray(payload.messages) ? payload.messages : []).map((m, i) => ({
        key: 'm' + i, role_label: fmt.roleLabel(m.role), role_class: m.role || 'other',
        content: String(m.content || ''), truncated: Boolean(m.truncated),
        time_text: fmt.formatTime(m.created_at_ms)
      }));
      local.markRead('conv:' + this.data.syncId, item.updated_at_ms);
      this.setData({
        loading: false, title: payload.title || '对话详情',
        projectSyncId: payload.project_sync_id || '',
        updatedText: fmt.formatTime(payload.updated_at_ms || item.updated_at_ms),
        messages, deviceOnline, artifacts
      });
      wx.setNavigationBarTitle({ title: payload.title || '对话详情' });
      this.loadFollowups();
      this.loadApprovals();
    }).catch((error) => this.setData({ loading: false, error: error.message || '加载对话失败' }));
  },
  loadFollowups(silent) {
    return api.callAuth('mtask_list', { conversation_sync_id: this.data.syncId, limit: 50 }).then((data) => {
      const followups = (data.items || [])
        .filter((t) => t.task_kind === 'followup')
        .sort((a, b) => a.created_at_ms - b.created_at_ms)
        .map((t) => ({
          task_id: t.task_id, content: t.content || '', status: t.status,
          status_label: fmt.taskStatusLabel(t.status), status_class: fmt.taskStatusClass(t.status),
          result: t.result || '', time_text: fmt.formatTime(t.created_at_ms),
          steps: deriveSteps(t), approval_id: t.approval_id || ''
        }));
      const running = followups.find((f) => f.status === 'running' || f.status === 'claimed');
      this.setData({ followups, runningTaskId: running ? running.task_id : '' });
    }).catch(() => { if (!silent) wx.showToast({ title: '追问记录加载失败', icon: 'none' }); });
  },
  loadApprovals() {
    return api.callAuth('mapproval_list', { conversation_sync_id: this.data.syncId }).then((data) => {
      this.setData({ approvals: (data.items || []).filter((a) => a.status === 'pending') });
    }).catch(() => {});
  },
  onComposerSend(event) {
    const detail = event.detail || {};
    if (!detail.content || this.data.sending) return;
    this.setData({ sending: true });
    api.callAuth('mconversation_followup', {
      conversation_sync_id: this.data.syncId, title: this.data.title,
      content: detail.content, project_sync_id: this.data.projectSyncId,
      model: detail.model || '', thinking: detail.thinking || '', permission: detail.permission || ''
    }).then(() => {
      this.setData({ sending: false });
      const composer = this.selectComponent('#convComposer');
      if (composer) composer.clearInput();
      wx.showToast({ title: this.data.deviceOnline ? '已发送，桌面执行中' : '已排队，桌面上线后执行', icon: 'none' });
      this.loadFollowups();
    }).catch((error) => {
      this.setData({ sending: false });
      wx.showToast({ title: error.message || '发送失败，草稿已保留', icon: 'none' });
    });
  },
  onComposerStop() {
    if (!this.data.runningTaskId) return;
    api.callAuth('mtask_cancel', { task_id: this.data.runningTaskId }).then(() => {
      wx.showToast({ title: '已停止', icon: 'none' });
      this.loadFollowups();
    }).catch((error) => wx.showToast({ title: error.message || '停止失败', icon: 'none' }));
  },
  onApprovalDecided() { this.loadApprovals(); this.loadFollowups(true); },
  retryFollowup(event) {
    const taskId = event.currentTarget.dataset.taskId;
    api.callAuth('mtask_retry', { task_id: taskId }).then(() => {
      wx.showToast({ title: '已重新发送', icon: 'success' });
      this.loadFollowups();
    }).catch((error) => wx.showToast({ title: error.message || '重试失败', icon: 'none' }));
  },
  cancelFollowup(event) {
    const taskId = event.currentTarget.dataset.taskId;
    api.callAuth('mtask_cancel', { task_id: taskId }).then(() => this.loadFollowups())
      .catch((error) => wx.showToast({ title: error.message || '取消失败', icon: 'none' }));
  },
  // 排队消息编辑 / 删除（删除可撤销：撤销即重新派发同一条）
  openEdit(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.followups.find((f) => f.task_id === taskId);
    if (task) this.setData({ editTask: task, editContent: task.content });
  },
  onEditInput(event) { this.setData({ editContent: event.detail.value }); },
  closeEdit() { this.setData({ editTask: null, editContent: '' }); },
  saveEdit() {
    const task = this.data.editTask;
    const content = (this.data.editContent || '').trim();
    if (!task || !content) return;
    api.callAuth('mtask_edit', { task_id: task.task_id, content }).then(() => {
      this.closeEdit();
      wx.showToast({ title: '已修改', icon: 'success' });
      this.loadFollowups();
    }).catch((error) => wx.showToast({ title: error.message || '修改失败', icon: 'none' }));
  },
  deleteFollowup(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.followups.find((f) => f.task_id === taskId);
    api.callAuth('mtask_delete', { task_id: taskId }).then(() => {
      this.showUndo('排队消息已删除', () => {
        if (!task) return;
        api.callAuth('mconversation_followup', {
          conversation_sync_id: this.data.syncId, title: this.data.title,
          content: task.content, project_sync_id: this.data.projectSyncId
        }).then(() => this.loadFollowups()).catch(() => {});
      });
      this.loadFollowups();
    }).catch((error) => wx.showToast({ title: error.message || '删除失败', icon: 'none' }));
  },
  openArtifact(event) {
    wx.navigateTo({ url: '/pages/artifact/artifact?sync_id=' + encodeURIComponent(event.currentTarget.dataset.syncId) });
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
  }
});
