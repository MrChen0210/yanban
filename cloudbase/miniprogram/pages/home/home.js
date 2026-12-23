const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    loggedIn: false,
    loading: false,
    error: '',
    projects: [],
    conversations: [],
    exampleProjects: [
      { id: 'demo-project', name: '示例项目：周报整理', description: '把本周工作记录整理成一份周报（示例数据，仅用于展示界面）', task_count: 3 }
    ],
    exampleConversations: [
      { sync_id: 'demo-conversation', title: '示例对话：整理会议纪要', preview: '这是示例数据。登录后与桌面研伴同步同一账号，这里会显示真实项目和最近对话。', updated_text: '示例' }
    ]
  },

  onShow() {
    this.refresh();
  },

  onPullDownRefresh() {
    this.refresh().finally(() => wx.stopPullDownRefresh());
  },

  refresh() {
    const loggedIn = api.isLoggedIn();
    this.setData({ loggedIn });
    if (!loggedIn) {
      this.setData({ loading: false, error: '', projects: [], conversations: [] });
      return Promise.resolve();
    }
    this.setData({ loading: true, error: '' });
    return api.callAuth('msync_pull', { kinds: ['project', 'conversation'] })
      .then((data) => {
        const items = data.items || [];
        const projects = [];
        const conversations = [];
        items.forEach((item) => {
          const payload = fmt.parsePayload(item);
          if (!payload) return;
          if (item.kind === 'project') {
            projects.push({
              sync_id: item.sync_id,
              name: payload.name || '未命名项目',
              description: payload.description || '',
              task_count: payload.task_count || 0,
              updated_at_ms: item.updated_at_ms,
              updated_text: fmt.formatTime(item.updated_at_ms)
            });
          } else if (item.kind === 'conversation') {
            const messages = Array.isArray(payload.messages) ? payload.messages : [];
            const last = messages.length ? messages[messages.length - 1] : null;
            conversations.push({
              sync_id: item.sync_id,
              title: payload.title || '未命名对话',
              project_sync_id: payload.project_sync_id || '',
              message_count: messages.length,
              preview: last ? String(last.content || '').slice(0, 80) : '暂无消息',
              updated_at_ms: item.updated_at_ms,
              updated_text: fmt.formatTime(item.updated_at_ms)
            });
          }
        });
        projects.sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
        conversations.sort((a, b) => b.updated_at_ms - a.updated_at_ms);
        this.setData({ loading: false, projects, conversations });
      })
      .catch((error) => {
        this.setData({ loading: false, error: error.message || '加载失败，请稍后重试' });
      });
  },

  goLogin(event) {
    const mode = (event && event.currentTarget && event.currentTarget.dataset && event.currentTarget.dataset.mode) || 'password';
    wx.navigateTo({ url: '/pages/login/login?mode=' + encodeURIComponent(mode) });
  },

  openConversation(event) {
    const syncId = event.currentTarget.dataset.syncId;
    if (!syncId) return;
    wx.navigateTo({ url: '/pages/conversation/conversation?sync_id=' + encodeURIComponent(syncId) });
  }
});
