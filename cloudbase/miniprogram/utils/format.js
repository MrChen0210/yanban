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
  if (status === 'done') return '已完成';
  if (status === 'failed') return '失败';
  return status || '未知状态';
}

function taskStatusClass(status) {
  if (status === 'pending') return 'tag-pending';
  if (status === 'claimed' || status === 'running') return 'tag-running';
  if (status === 'done') return 'tag-done';
  if (status === 'failed') return 'tag-failed';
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

module.exports = { formatTime, parsePayload, roleLabel, taskStatusLabel, taskStatusClass, artifactTypeLabel, isOnline };
