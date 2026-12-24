const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');
Page({
  data: {
    title: '', content: '',
    projectOptions: [{ sync_id: '', name: '不指定项目' }], projectIndex: 0, projectName: '不指定项目',
    modelOptions: [{ model_id: '', name: '桌面默认模型', favorite: false }], filteredModels: [{ model_id: '', name: '桌面默认模型', favorite: false }],
    modelId: '', modelName: '桌面默认模型', modelOpen: false, modelKeyword: '',
    thinking: 'medium',
    thinkingOptions: [
      { value: 'low', label: '低' }, { value: 'medium', label: '中' },
      { value: 'high', label: '高' }, { value: 'max', label: '最高' }
    ],
    deviceOnline: null,
    templates: [
      { label: '整理纪要', title: '整理会议纪要', content: '把最近一次会议记录整理成纪要：结论、待办、负责人和时间。' },
      { label: '写周报', title: '写本周周报', content: '根据本周的项目和对话，整理一份周报：完成事项、进行中、下周计划。' },
      { label: '查资料', title: '查资料并汇总', content: '围绕下面主题查资料并汇总要点，附来源：' },
      { label: '改文档', title: '润色文档', content: '润色下面这段文字，保持原意，语言更简洁专业：' }
    ],
    submitting: false, error: ''
  },
  onLoad(options) {
    if (options && options.project_sync_id) this.pendingProject = decodeURIComponent(options.project_sync_id);
    if (!api.isLoggedIn()) return;
    api.callAuth('msync_pull', { kinds: ['project', 'model', 'device'] }).then((data) => {
      const projects = [{ sync_id: '', name: '不指定项目' }];
      const models = [{ model_id: '', name: '桌面默认模型', favorite: false }];
      const favs = local.modelFavs();
      let deviceOnline = null;
      (data.items || []).forEach((item) => {
        const payload = fmt.parsePayload(item) || {};
        if (item.kind === 'project') projects.push({ sync_id: item.sync_id, name: payload.name || '未命名项目' });
        if (item.kind === 'model') {
          const modelId = payload.model_id || item.sync_id;
          models.push({ model_id: modelId, name: payload.name || modelId, favorite: Boolean(favs[modelId]) });
        }
        if (item.kind === 'device') deviceOnline = fmt.isOnline(Number(payload.last_seen_ms || item.updated_at_ms || 0));
      });
      let projectIndex = 0;
      if (this.pendingProject) {
        const idx = projects.findIndex((p) => p.sync_id === this.pendingProject);
        if (idx > 0) projectIndex = idx;
      }
      this.setData({
        projectOptions: projects, projectIndex, projectName: projects[projectIndex].name,
        modelOptions: models, filteredModels: this.sortModels(models, ''), deviceOnline
      });
    }).catch(() => {});
  },
  useTemplate(event) {
    const t = this.data.templates[event.currentTarget.dataset.index];
    if (t) this.setData({ title: t.title, content: t.content, error: '' });
  },
  onInput(event) {
    const patch = {};
    patch[event.currentTarget.dataset.field] = event.detail.value;
    this.setData(patch);
  },
  onProjectChange(event) {
    const index = Number(event.detail.value) || 0;
    this.setData({ projectIndex: index, projectName: this.data.projectOptions[index].name });
  },
  sortModels(models, keyword) {
    const kw = (keyword || '').trim().toLowerCase();
    return models
      .filter((m) => !kw || (m.name + m.model_id).toLowerCase().includes(kw))
      .slice()
      .sort((a, b) => (b.favorite ? 1 : 0) - (a.favorite ? 1 : 0));
  },
  openModel() { this.setData({ modelOpen: true, modelKeyword: '', filteredModels: this.sortModels(this.data.modelOptions, '') }); },
  closeModel() { this.setData({ modelOpen: false }); },
  onModelSearch(event) {
    const keyword = event.detail.value;
    this.setData({ modelKeyword: keyword, filteredModels: this.sortModels(this.data.modelOptions, keyword) });
  },
  chooseModel(event) {
    const modelId = event.currentTarget.dataset.modelId;
    const model = this.data.modelOptions.find((m) => m.model_id === modelId) || { model_id: '', name: '桌面默认模型' };
    this.setData({ modelId: model.model_id, modelName: model.name, modelOpen: false });
  },
  toggleModelFav(event) {
    const modelId = event.currentTarget.dataset.modelId;
    if (!modelId) return;
    const favorite = local.toggleModelFav(modelId);
    const modelOptions = this.data.modelOptions.map((m) => m.model_id === modelId ? Object.assign({}, m, { favorite }) : m);
    this.setData({ modelOptions, filteredModels: this.sortModels(modelOptions, this.data.modelKeyword) });
  },
  chooseThinking(event) { this.setData({ thinking: event.currentTarget.dataset.value }); },
  submit() {
    if (this.data.submitting) return;
    const title = (this.data.title || '').trim();
    const content = this.data.content || '';
    if (!title) { this.setData({ error: '请填写任务标题' }); return; }
    if (!content.trim()) { this.setData({ error: '请填写任务内容' }); return; }
    const project = this.data.projectOptions[this.data.projectIndex] || { sync_id: '' };
    const model = { model_id: this.data.modelId || '' };
    this.setData({ submitting: true, error: '' });
    api.callAuth('mtask_create', { title, content, project_sync_id: project.sync_id || '', model: model.model_id || '', thinking: this.data.thinking })
      .then(() => {
        this.setData({ submitting: false });
        wx.showToast({ title: this.data.deviceOnline === false ? '已排队，桌面上线后执行' : '任务已提交', icon: 'none' });
        setTimeout(() => wx.navigateBack({ delta: 1 }), 500);
      })
      .catch((error) => this.setData({ submitting: false, error: error.message || '提交任务失败' }));
  }
});
