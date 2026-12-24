function pad(value) {
  return value < 10 ? '0' + value : String(value);
}

function formatTime(ms) {
  const value = Number(ms) || 0;
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate()) + ' ' + pad(date.getHours()) + ':' + pad(date.getMinutes());
}

function parsePayload(item) {
  if (!item) return null;
  try {
    return JSON.parse(item.payload || '{}');
  } catch (error) {
    return null;
  }
}

function roleLabel(role) {
  if (role === 'user') return '我';
  if (role === 'assistant') return '研伴';
  if (role === 'system') return '系统';
  if (role === 'error') return '错误';
  return role || '消息';
}

function taskStatusLabel(status) {
  if (status === 'pending') return '等待桌面执行';
  if (status === 'claimed' || status === 'running') return '执行中';
  if (status === 'waiting_approval') return '待你确认';
  if (status === 'done') return '已完成';
  if (status === 'failed') return '失败';
  if (status === 'cancelled') return '已取消';
  return status || '未知状态';
}

function taskStatusClass(status) {
  if (status === 'pending') return 'tag-pending';
  if (status === 'claimed' || status === 'running') return 'tag-running';
  if (status === 'waiting_approval') return 'tag-pending';
  if (status === 'done') return 'tag-done';
  if (status === 'failed') return 'tag-failed';
  if (status === 'cancelled') return 'tag-cancelled';
  return '';
}

function artifactTypeLabel(type) {
  const map = { doc: '文档', sheet: '表格', chart: '图表', web: '网页', code: '代码', slides: '幻灯片' };
  return map[type] || type || '产物';
}

function isOnline(lastSeenMs) {
  const value = Number(lastSeenMs) || 0;
  return value > 0 && Date.now() - value <= 5 * 60 * 1000;
}

function relativeTime(ms) {
  const value = Number(ms) || 0;
  if (!value) return '';
  const diff = Date.now() - value;
  if (diff < 60 * 1000) return '刚刚';
  if (diff < 60 * 60 * 1000) return Math.floor(diff / 60000) + ' 分钟前';
  if (diff < 24 * 60 * 60 * 1000) return Math.floor(diff / 3600000) + ' 小时前';
  if (diff < 7 * 24 * 60 * 60 * 1000) return Math.floor(diff / 86400000) + ' 天前';
  return formatTime(value);
}

function greeting() {
  const hour = new Date().getHours();
  if (hour < 6) return '夜深了';
  if (hour < 12) return '上午好';
  if (hour < 14) return '中午好';
  if (hour < 18) return '下午好';
  return '晚上好';
}

module.exports = { formatTime, parsePayload, roleLabel, taskStatusLabel, taskStatusClass, artifactTypeLabel, isOnline, relativeTime, greeting };
