const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');
const liststate = require('../../utils/liststate');

Page({
  data: {
    loggedIn: false, loading: false, error: '',
    greeting: '', userName: '',
    device: null, deviceOnline: false,
    approvals: [], needTasks: [], runningTasks: [], conversations: [], projects: [],
    runningCount: 0, pendingCount: 0, needCount: 0, artifactCount: 0, handledCount: 0,
    sending: false, undo: null,
    scenes: [
      { label: '文献调研', text: '帮我调研这个主题的最新文献，汇总主要结论和来源：' },
      { label: '数据分析', text: '分析这份数据，找出关键趋势和异常，并说明依据：' },
      { label: '绘图', text: '根据数据画一张科研图，要求坐标轴、图例和配色规范：' },
      { label: '周报', text: '根据本周的项目和对话，整理一份周报：完成事项、进行中、下周计划。' }
    ],
    exampleProjects: [{ id: 'demo', name: '示例项目：周报整理', description: '示例数据，仅用于展示界面' }],
    exampleConversations: [{ sync_id: 'demo', title: '示例对话：整理会议纪要', preview: '登录后显示你的真实项目、对话和任务。' }]
  },
  onShow() { this.refresh(); },
  onPullDownRefresh() { this.refresh().finally(() => wx.stopPullDownRefresh()); },
  refresh() {
    const loggedIn = api.isLoggedIn();
    const session = api.getSession();
    this.setData({
      loggedIn, greeting: fmt.greeting(),
      userName: (session && session.user && session.user.nickname) || ''
    });
    if (!loggedIn) { this.setData({ loading: false, error: '' }); return Promise.resolve(); }
    this.setData({ loading: true, error: '' });
    return Promise.all([
      api.callAuth('msync_pull', { kinds: ['project', 'conversation', 'device', 'artifact'] }),
      api.callAuth('mtask_list', { limit: 50 }).catch(() => ({ items: [] })),
      api.callAuth('mapproval_list', {}).catch(() => ({ items: [] }))
    ]).then(([data, taskData, approvalData]) => {
      const projects = [], conversations = [], devices = [];
      let artifactCount = 0;
      (data.items || []).forEach((item) => {
        const payload = fmt.parsePayload(item);
        if (!payload) return;
        if (item.kind === 'project') {
          projects.push({ sync_id: item.sync_id, name: payload.name || '未命名项目', updated_at_ms: item.updated_at_ms });
        } else if (item.kind === 'conversation') {
          const messages = Array.isArray(payload.messages) ? payload.messages : [];
          const last = messages.length ? messages[messages.length - 1] : null;
          conversations.push(liststate.decorateConversation({
            sync_id: item.sync_id, title: payload.title || '未命名对话',
            preview: last ? String(last.content || '').slice(0, 80) : '暂无消息',
            updated_at_ms: item.updated_at_ms, updated_text: fmt.relativeTime(item.updated_at_ms),
            swipeX: 0
          }));
        } else if (item.kind === 'device') {
          const lastSeen = Number(payload.last_seen_ms || item.updated_at_ms || 0);
          devices.push({ sync_id: item.sync_id, name: payload.name || '桌面电脑', last_seen_ms: lastSeen, online: fmt.isOnline(lastSeen) });
        } else if (item.kind === 'artifact') artifactCount += 1;
      });
      devices.sort((a, b) => b.last_seen_ms - a.last_seen_ms);
      const device = devices.length ? devices[0] : null;
      const tasks = liststate.sortTasks((taskData.items || []).map((task) => liststate.decorateTask(Object.assign({}, task, {
        status_label: fmt.taskStatusLabel(task.status),
        updated_text: fmt.relativeTime(task.updated_at_ms), swipeX: 0
      }))));
      const approvals = (approvalData.items || []).filter((a) => a.status === 'pending');
      const needTasks = tasks.filter((t) => t.group === 'need');
      const runningTasks = tasks.filter((t) => t.group === 'running' || t.group === 'active').slice(0, 5);
      this.setData({
        loading: false, device, deviceOnline: Boolean(device && device.online),
        approvals, needTasks, runningTasks,
        conversations: liststate.sortConversations(conversations.filter((c) => !c.hidden && !c.handled)).slice(0, 6),
        projects: projects.sort((a, b) => b.updated_at_ms - a.updated_at_ms).slice(0, 8),
        artifactCount,
        runningCount: tasks.filter((t) => t.status === 'running' || t.status === 'claimed').length,
        pendingCount: tasks.filter((t) => t.status === 'pending').length,
        needCount: approvals.length + needTasks.length,
        handledCount: tasks.filter((t) => t.group === 'handled').length
      });
    }).catch((error) => {
      this.setData({ loading: false, error: error.message || '加载失败，请稍后重试' });
    });
  },
  onScene(event) {
    const scene = this.data.scenes[event.currentTarget.dataset.index];
    const composer = this.selectComponent('#homeComposer');
    if (scene && composer) composer.setText(scene.text);
  },
  onComposerSend(event) {
    const detail = event.detail || {};
    if (!detail.content || this.data.sending) return;
    this.setData({ sending: true });
    const title = (detail.raw || detail.content).trim().slice(0, 40) || '手机派发的任务';
    api.callAuth('mtask_create', {
      title, content: detail.content, model: detail.model || '',
      thinking: detail.thinking || '', permission: detail.permission || ''
    }).then(() => {
      this.setData({ sending: false });
      const composer = this.selectComponent('#homeComposer');
      if (composer) composer.clearInput();
      wx.showToast({ title: this.data.deviceOnline ? '已派发，桌面执行中' : '已排队，桌面上线后执行', icon: 'none' });
      this.refresh();
    }).catch((error) => {
      this.setData({ sending: false });
      wx.showToast({ title: error.message || '派发失败，草稿已保留', icon: 'none' });
    });
  },
  onApprovalDecided() { this.refresh(); },
  goLogin(event) {
    const mode = (event && event.currentTarget.dataset.mode) || 'password';
    wx.navigateTo({ url: '/pages/login/login?mode=' + encodeURIComponent(mode) });
  },
  newProject() { wx.navigateTo({ url: '/pages/project/project' }); },
  openProject(event) {
    wx.navigateTo({ url: '/pages/project/project?sync_id=' + encodeURIComponent(event.currentTarget.dataset.syncId) });
  },
  openConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conv = this.data.conversations.find((c) => c.sync_id === syncId);
    if (conv) local.markRead('conv:' + syncId, conv.updated_at_ms);
    wx.navigateTo({ url: '/pages/conversation/conversation?sync_id=' + encodeURIComponent(syncId) });
  },
  openTask(event) {
    const taskId = event.currentTarget.dataset.taskId;
    const task = this.data.needTasks.concat(this.data.runningTasks).find((t) => t.task_id === taskId);
    if (task) local.markRead('task:' + taskId, task.updated_at_ms);
    wx.navigateTo({ url: '/pages/task/task?task_id=' + encodeURIComponent(taskId) });
  },
  goConversations() { wx.navigateTo({ url: '/pages/conversations/conversations' }); },
  goTasks() { wx.switchTab({ url: '/pages/tasks/tasks' }); },
  goArtifacts() { wx.switchTab({ url: '/pages/artifacts/artifacts' }); },
  // 左滑 / 长按（对话行）
  onSwipeStart(event) { this.swipeStartX = event.touches[0].clientX; this.swipeId = event.currentTarget.dataset.syncId; },
  onSwipeMove(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conversations = this.data.conversations.map((c) => c.sync_id === syncId
      ? Object.assign({}, c, { swipeX: liststate.swipeOffset(this.swipeStartX, event.touches[0].clientX, c.swipeX <= -300) }) : c);
    this.setData({ conversations });
  },
  onSwipeEnd(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conversations = this.data.conversations.map((c) => c.sync_id === syncId
      ? Object.assign({}, c, { swipeX: c.swipeX < -150 ? -300 : 0 }) : c);
    this.setData({ conversations });
  },
  onConvLongPress(event) {
    const syncId = event.currentTarget.dataset.syncId;
    const conv = this.data.conversations.find((c) => c.sync_id === syncId);
    if (!conv) return;
    wx.showActionSheet({
      itemList: [conv.pinned ? '取消置顶' : '置顶', '标为未读', '已处理'],
      success: (res) => {
        if (res.tapIndex === 0) local.setPinned('conv:' + syncId, !conv.pinned);
        if (res.tapIndex === 1) local.markUnread('conv:' + syncId);
        if (res.tapIndex === 2) local.setHandled('conv:' + syncId, true);
        this.refresh();
      }
    });
  },
  handleConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    local.setHandled('conv:' + syncId, true);
    this.showUndo('已标为已处理', () => local.setHandled('conv:' + syncId, false));
    this.refresh();
  },
  deleteConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    local.setHidden('conv:' + syncId, true);
    this.showUndo('已从手机列表删除', () => local.setHidden('conv:' + syncId, false));
    this.refresh();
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
  scanDesktop() {
    wx.scanCode({
      onlyFromCamera: false,
      success(res) {
        const match = String((res && res.result) || '').match(/scene=([^&]+)/);
        if (match) wx.navigateTo({ url: '/pages/confirm/confirm?scene=' + encodeURIComponent(decodeURIComponent(match[1])) });
        else wx.showToast({ title: '未识别到研伴登录二维码', icon: 'none' });
      },
      fail() { wx.showToast({ title: '已取消扫码', icon: 'none' }); }
    });
  }
});
