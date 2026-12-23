const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    loggedIn: false,
    loading: true,
    error: '',
    tasks: [],
    expanded: {}
  },

  onShow() {
    this.load();
    this.startPolling();
  },

  onHide() {
    this.stopPolling();
  },

  onUnload() {
    this.stopPolling();
  },

  onPullDownRefresh() {
    this.load().finally(() => wx.stopPullDownRefresh());
  },

  startPolling() {
    this.stopPolling();
    this.timer = setInterval(() => {
      if (this.data.loggedIn) this.load(true);
    }, 10000);
  },

  stopPolling() {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  },

  load(silent) {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) {
      this.setData({ loading: false, error: '', tasks: [] });
      return Promise.resolve();
    }
    if (!silent) this.setData({ loading: true, error: '' });
    return api.callAuth('mtask_list', {})
      .then((data) => {
        const expanded = this.data.expanded || {};
        const tasks = (data.items || []).map((task) => ({
          task_id: task.task_id,
          title: task.title || '未命名任务',
          content: task.content || '',
          project_sync_id: task.project_sync_id || '',
          status: task.status || 'pending',
          status_label: fmt.taskStatusLabel(task.status),
          status_class: fmt.taskStatusClass(task.status),
          result: task.result || '',
          truncated_result: String(task.result || '').slice(0, 80),
          device: task.device || '',
          created_text: fmt.formatTime(task.created_at_ms),
          updated_text: fmt.formatTime(task.updated_at_ms),
          expanded: Boolean(expanded[task.task_id])
        }));
        this.setData({ loading: false, error: '', tasks });
      })
      .catch((error) => {
        if (!silent) this.setData({ loading: false, error: error.message || '加载任务失败' });
      });
  },

  goLogin() {
    wx.navigateTo({ url: '/pages/login/login' });
  },

  newTask() {
    wx.navigateTo({ url: '/pages/task-new/task-new' });
  },

  toggleResult(event) {
    const taskId = event.currentTarget.dataset.taskId;
    if (!taskId) return;
    const expanded = Object.assign({}, this.data.expanded || {});
    expanded[taskId] = !expanded[taskId];
    const tasks = this.data.tasks.map((task) => {
      if (task.task_id !== taskId) return task;
      return Object.assign({}, task, { expanded: !task.expanded });
    });
    this.setData({ expanded, tasks });
  }
});
