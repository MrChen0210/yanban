const api = require('../../utils/api');
const fmt = require('../../utils/format');

// 审批卡：数据来自桌面研伴上报（mapproval_list），决定写回云端供桌面读回。
Component({
  options: { styleIsolation: 'apply-shared' },
  properties: {
    approval: { type: Object, value: null }
  },
  data: { feedback: '', deciding: false, timeText: '' },
  observers: {
    approval(value) {
      this.setData({ timeText: value ? fmt.relativeTime(value.created_at_ms) : '' });
    }
  },
  methods: {
    onFeedback(event) { this.setData({ feedback: event.detail.value }); },
    decide(event) {
      const decision = event.currentTarget.dataset.decision;
      if (this.data.deciding || !this.data.approval) return;
      this.setData({ deciding: true });
      api.callAuth('mapproval_decide', {
        approval_id: this.data.approval.approval_id,
        decision,
        feedback: (this.data.feedback || '').trim()
      }).then((data) => {
        this.setData({ deciding: false });
        wx.showToast({ title: decision === 'reject' ? '已拒绝' : '已允许', icon: 'success' });
        this.triggerEvent('decided', { approval: data.approval });
      }).catch((error) => {
        this.setData({ deciding: false });
        wx.showToast({ title: error.message || '审批提交失败', icon: 'none' });
        this.triggerEvent('decided', { approval: null });
      });
    }
  }
});
