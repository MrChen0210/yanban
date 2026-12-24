const local = require('./local');

// 排序权重：待确认/待审批 > 运行中 > 活跃（排队/最近更新）> 已处理
function taskRank(task) {
  if (task.handled) return 4;
  if (task.status === 'waiting_approval') return 0;
  if (task.status === 'failed' && task.unread) return 0;
  if (task.status === 'running' || task.status === 'claimed') return 1;
  if (task.status === 'pending') return 2;
  if (task.unread) return 2;
  return 3;
}
function groupOf(task) {
  const rank = taskRank(task);
  if (rank === 0) return 'need';
  if (rank === 1) return 'running';
  if (rank === 4) return 'handled';
  if (task.status === 'done' || task.status === 'failed' || task.status === 'cancelled') return 'handled';
  return 'active';
}
function sortTasks(tasks) {
  return tasks.slice().sort((a, b) => {
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
    const rankDiff = taskRank(a) - taskRank(b);
    if (rankDiff) return rankDiff;
    return (b.updated_at_ms || 0) - (a.updated_at_ms || 0);
  });
}
// 行右侧只放一个状态标识，优先级：失败 > 待确认 > 运行转圈 > 未读绿点 > 排队 > 完成
function statusMark(item) {
  if (item.status === 'failed') return { kind: 'failed', text: '!' };
  if (item.status === 'waiting_approval') return { kind: 'wait', text: '?' };
  if (item.status === 'running' || item.status === 'claimed') return { kind: 'spinner', text: '' };
  if (item.unread) return { kind: 'unread', text: '' };
  if (item.status === 'pending') return { kind: 'queue', text: '◷' };
  if (item.status === 'done') return { kind: 'done', text: '✓' };
  if (item.status === 'cancelled') return { kind: 'done', text: '—' };
  return { kind: 'none', text: '' };
}
function decorateTask(task) {
  const id = 'task:' + task.task_id;
  const item = Object.assign({}, task, {
    unread: local.isUnread(id, task.updated_at_ms),
    pinned: local.isPinned(id),
    handled: local.isHandled(id)
  });
  item.mark = statusMark(item);
  item.group = groupOf(item);
  return item;
}
function decorateConversation(conv) {
  const id = 'conv:' + conv.sync_id;
  const item = Object.assign({}, conv, {
    unread: local.isUnread(id, conv.updated_at_ms),
    pinned: local.isPinned(id),
    handled: local.isHandled(id),
    hidden: local.isHidden(id)
  });
  item.mark = statusMark(item);
  return item;
}
function sortConversations(list) {
  return list.slice().sort((a, b) => {
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
    if (a.handled !== b.handled) return a.handled ? 1 : -1;
    if (a.unread !== b.unread) return a.unread ? -1 : 1;
    return (b.updated_at_ms || 0) - (a.updated_at_ms || 0);
  });
}
// 左滑手势：页面把 touch 事件转进来，返回新的 translateX（rpx 换算在页面做）
function swipeOffset(startX, currentX, opened) {
  const base = opened ? -300 : 0;
  const dx = (currentX - startX) * 2; // px -> rpx 近似（375pt 屏）
  return Math.max(-300, Math.min(0, base + dx));
}
module.exports = { taskRank, groupOf, sortTasks, statusMark, decorateTask, decorateConversation, sortConversations, swipeOffset };
