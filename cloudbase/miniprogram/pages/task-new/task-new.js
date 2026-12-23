const api = require('../../utils/api');
const fmt = require('../../utils/format');

Page({
  data: {
    title: '',
    content: '',
    projectOptions: [{ sync_id: '', name: '不指定项目' }],
    projectIndex: 0,
    projectName: '不指定项目',
    submitting: false,
    error: ''
  },

  onLoad() {
    if (!api.isLoggedIn()) return;
    api.callAuth('msync_pull', { kinds: ['project'] })
      .then((data) => {
        const options = [{ sync_id: '', name: '不指定项目' }];
        (data.items || []).forEach((item) => {
          const payload = fmt.parsePayload(item) || {};
          options.push({ sync_id: item.sync_id, name: payload.name || '未命名项目' });
        });
        this.setData({ projectOptions: options });
      })
      .catch(() => {});
  },

  onInput(event) {
    const field = event.currentTarget.dataset.field;
    if (!field) return;
    const patch = {};
    patch[field] = event.detail.value;
    this.setData(patch);
  },

  onProjectChange(event) {
    const index = Number(event.detail.value) || 0;
    const selected = this.data.projectOptions[index] || this.data.projectOptions[0];
    this.setData({ projectIndex: index, projectName: selected.name });
  },

  submit() {
    if (this.data.submitting) return;
    const title = (this.data.title || '').trim();
    const content = this.data.content || '';
    if (!title) {
      this.setData({ error: '请填写任务标题' });
      return;
    }
    if (title.length > 120) {
      this.setData({ error: '任务标题最多 120 个字符' });
      return;
    }
    if (!content.trim()) {
      this.setData({ error: '请填写任务内容' });
      return;
    }
    if (content.length > 8000) {
      this.setData({ error: '任务内容最多 8000 字' });
      return;
    }
    const selected = this.data.projectOptions[this.data.projectIndex] || { sync_id: '' };
    this.setData({ submitting: true, error: '' });
    api.callAuth('mtask_create', { title, content, project_sync_id: selected.sync_id || '' })
      .then(() => {
        this.setData({ submitting: false });
        wx.showToast({ title: '任务已提交', icon: 'success' });
        setTimeout(() => wx.navigateBack({ delta: 1 }), 500);
      })
      .catch((error) => {
        this.setData({ submitting: false, error: error.message || '提交任务失败' });
      });
  }
});
