const api = require('../../utils/api');
const fmt = require('../../utils/format');
const local = require('../../utils/local');

const PERMISSIONS = [
  { value: 'ask', label: '每次询问', desc: '桌面执行敏感操作前先等你确认' },
  { value: 'session', label: '本会话允许', desc: '本次任务内同类操作不再重复问' },
  { value: 'auto', label: '自动执行', desc: '桌面按任务指令直接执行' },
  { value: 'readonly', label: '只读', desc: '只查看和分析，不修改文件' }
];
const THINKING = [
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
  { value: 'max', label: '最高' }
];
const SCHEDULE_PRESETS = [
  { name: '明天 09:00 执行', description: '桌面到点自动执行' },
  { name: '今天 20:00 执行', description: '桌面到点自动执行' },
  { name: '每周一 09:00 执行', description: '桌面每周定时执行' }
];
const TAB_LABELS = { skill: '技能', expert: '专家', connector: '连接器', file: '文件', schedule: '定时' };

Component({
  options: { styleIsolation: 'apply-shared' },
  properties: {
    placeholder: { type: String, value: '把任务派给桌面研伴…' },
    offline: { type: Boolean, value: false },
    running: { type: Boolean, value: false },
    sending: { type: Boolean, value: false },
    draftKey: { type: String, value: '' },
    showModel: { type: Boolean, value: true },
    scenes: { type: Array, value: [] }
  },
  data: {
    input: '', tags: [],
    panelOpen: false, panelTab: 'skill', catalog: { skill: [], expert: [], connector: [], schedule: [] },
    catalogLoaded: false, manualText: '',
    permOpen: false, permission: 'ask', permissionLabel: '每次询问', permissions: PERMISSIONS,
    modelOpen: false, models: [], filteredModels: [], modelKeyword: '', thinking: 'medium', thinkingOptions: THINKING,
    selectedModel: { model_id: '', name: '桌面默认模型' }
  },
  lifetimes: {
    attached() {
      let permission = 'ask'; let thinking = 'medium';
      try {
        permission = wx.getStorageSync('yanban107_permission') || 'ask';
        thinking = wx.getStorageSync('yanban107_thinking') || 'medium';
      } catch (error) {}
      const perm = PERMISSIONS.find((p) => p.value === permission) || PERMISSIONS[0];
      this.setData({ permission: perm.value, permissionLabel: perm.label, thinking });
      if (this.data.draftKey) {
        const draft = local.getDraft(this.data.draftKey);
        if (draft) this.setData({ input: draft });
      }
      this.loadCatalog();
    }
  },
  methods: {
    loadCatalog() {
      if (!api.isLoggedIn()) return;
      api.callAuth('msync_pull', { kinds: ['skill', 'expert', 'connector', 'schedule', 'model'] }).then((data) => {
        const catalog = { skill: [], expert: [], connector: [], schedule: SCHEDULE_PRESETS.slice() };
        const models = [{ model_id: '', name: '桌面默认模型', favorite: false }];
        const favs = local.modelFavs();
        (data.items || []).forEach((item) => {
          const payload = fmt.parsePayload(item) || {};
          if (item.kind === 'model') {
            const modelId = payload.model_id || item.sync_id;
            models.push({ model_id: modelId, name: payload.name || modelId, favorite: Boolean(favs[modelId]) });
          } else if (catalog[item.kind]) {
            catalog[item.kind].push({
              name: payload.name || item.sync_id,
              description: payload.description || ''
            });
          }
        });
        this.setData({ catalog, models, filteredModels: this.sortModels(models, ''), catalogLoaded: true });
      }).catch(() => { this.setData({ catalogLoaded: true }); });
    },
    onScene(event) {
      const scene = this.data.scenes[event.currentTarget.dataset.index];
      if (scene) this.setText(scene.text);
    },
    setText(text) {
      this.setData({ input: text });
      if (this.data.draftKey) local.setDraft(this.data.draftKey, text);
    },
    clearInput() {
      this.setData({ input: '', tags: [], catalog: this.refreshCatalogSelected([]) });
      if (this.data.draftKey) local.setDraft(this.data.draftKey, '');
    },
    onInput(event) {
      const value = event.detail.value;
      this.setData({ input: value });
      if (this.data.draftKey) local.setDraft(this.data.draftKey, value);
    },
    openPanel() { this.setData({ panelOpen: true }); if (!this.data.catalogLoaded) this.loadCatalog(); },
    closePanel() { this.setData({ panelOpen: false, manualText: '' }); },
    setTab(event) { this.setData({ panelTab: event.currentTarget.dataset.tab, manualText: '' }); },
    isTagged(kind, name) { return this.data.tags.some((t) => t.kind === kind && t.name === name); },
    refreshCatalogSelected(tags) {
      const catalog = {};
      Object.keys(this.data.catalog).forEach((kind) => {
        catalog[kind] = this.data.catalog[kind].map((item) => Object.assign({}, item, {
          selected: tags.some((t) => t.kind === kind && t.name === item.name)
        }));
      });
      return catalog;
    },
    toggleTag(event) {
      const kind = event.currentTarget.dataset.kind;
      const name = event.currentTarget.dataset.name;
      let tags = this.data.tags.slice();
      if (this.isTagged(kind, name)) tags = tags.filter((t) => !(t.kind === kind && t.name === name));
      else tags.push({ kind, name, label: TAB_LABELS[kind] + ' · ' + name });
      this.setData({ tags, catalog: this.refreshCatalogSelected(tags) });
    },
    removeTag(event) {
      const index = Number(event.currentTarget.dataset.index);
      const tags = this.data.tags.slice();
      tags.splice(index, 1);
      this.setData({ tags, catalog: this.refreshCatalogSelected(tags) });
    },
    onManualInput(event) { this.setData({ manualText: event.detail.value }); },
    addManual() {
      const name = (this.data.manualText || '').trim();
      if (!name) return;
      const kind = this.data.panelTab;
      if (!this.isTagged(kind, name)) {
        const tags = this.data.tags.concat([{ kind, name, label: TAB_LABELS[kind] + ' · ' + name }]);
        this.setData({ tags, catalog: this.refreshCatalogSelected(tags) });
      }
      this.setData({ manualText: '' });
    },
    openPerm() { this.setData({ permOpen: true }); },
    closePerm() { this.setData({ permOpen: false }); },
    choosePerm(event) {
      const value = event.currentTarget.dataset.value;
      const perm = PERMISSIONS.find((p) => p.value === value) || PERMISSIONS[0];
      try { wx.setStorageSync('yanban107_permission', perm.value); } catch (error) {}
      this.setData({ permission: perm.value, permissionLabel: perm.label, permOpen: false });
    },
    openModel() { this.setData({ modelOpen: true, modelKeyword: '' }); if (!this.data.catalogLoaded) this.loadCatalog(); },
    closeModel() { this.setData({ modelOpen: false }); },
    sortModels(models, keyword) {
      const kw = (keyword || '').trim().toLowerCase();
      return models
        .filter((m) => !kw || (m.name + m.model_id).toLowerCase().includes(kw))
        .slice()
        .sort((a, b) => (b.favorite ? 1 : 0) - (a.favorite ? 1 : 0));
    },
    onModelSearch(event) {
      const keyword = event.detail.value;
      this.setData({ modelKeyword: keyword, filteredModels: this.sortModels(this.data.models, keyword) });
    },
    chooseModel(event) {
      const modelId = event.currentTarget.dataset.modelId;
      const model = this.data.models.find((m) => m.model_id === modelId) || { model_id: '', name: '桌面默认模型' };
      this.setData({ selectedModel: model, modelOpen: false });
    },
    toggleModelFav(event) {
      const modelId = event.currentTarget.dataset.modelId;
      if (!modelId) return;
      const favorite = local.toggleModelFav(modelId);
      const models = this.data.models.map((m) => m.model_id === modelId ? Object.assign({}, m, { favorite }) : m);
      this.setData({ models, filteredModels: this.sortModels(models, this.data.modelKeyword) });
    },
    chooseThinking(event) {
      const value = event.currentTarget.dataset.value;
      try { wx.setStorageSync('yanban107_thinking', value); } catch (error) {}
      this.setData({ thinking: value });
    },
    thinkingLabel() {
      const found = THINKING.find((t) => t.value === this.data.thinking);
      return found ? found.label : '中';
    },
    onSendTap() {
      if (this.data.running) { this.triggerEvent('stop'); return; }
      const raw = (this.data.input || '').trim();
      if (!raw || this.data.sending) return;
      const lines = this.data.tags.map((t) => '【' + TAB_LABELS[t.kind] + '】' + t.name);
      const content = (lines.length ? lines.join('\n') + '\n' : '') + raw;
      this.triggerEvent('send', {
        content, raw,
        model: this.data.selectedModel.model_id || '',
        modelName: this.data.selectedModel.name,
        thinking: this.data.thinking,
        permission: this.data.permission,
        tags: this.data.tags
      });
    }
  }
});
