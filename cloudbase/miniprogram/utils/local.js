// 本机状态：已读 / 置顶 / 已处理 / 本机隐藏 / 草稿 / 模型收藏。
// 云端没有真未读数据，未读一律按本机已读记录算，不造假。
function read(key, fallback) {
  try {
    const value = wx.getStorageSync(key);
    return value === '' || value == null ? fallback : value;
  } catch (error) { return fallback; }
}
function write(key, value) {
  try { wx.setStorageSync(key, value); } catch (error) {}
}
function mapOf(key) {
  const value = read(key, {});
  return value && typeof value === 'object' && !Array.isArray(value) ? value : {};
}

const READ_KEY = 'yanban107_read';
const PIN_KEY = 'yanban107_pin';
const HANDLED_KEY = 'yanban107_handled';
const HIDDEN_KEY = 'yanban107_hidden';
const DRAFT_KEY = 'yanban107_drafts';
const MODEL_FAV_KEY = 'yanban107_model_fav';
const BASELINE_KEY = 'yanban107_read_baseline';

// 首次使用以当前时间为已读基线：之前的旧内容不算未读，之后有更新才未读。
function baseline() {
  let value = Number(read(BASELINE_KEY, 0)) || 0;
  if (!value) { value = Date.now(); write(BASELINE_KEY, value); }
  return value;
}
function isUnread(id, updatedAtMs) {
  if (!id || !updatedAtMs) return false;
  const seen = Number(mapOf(READ_KEY)[id]) || 0;
  return Number(updatedAtMs) > Math.max(seen, seen ? 0 : baseline());
}
function markRead(id, updatedAtMs) {
  if (!id) return;
  const map = mapOf(READ_KEY);
  map[id] = Math.max(Number(map[id]) || 0, Number(updatedAtMs) || Date.now());
  write(READ_KEY, map);
}
function markUnread(id) {
  if (!id) return;
  const map = mapOf(READ_KEY);
  map[id] = 1; // 早于任何真实更新时间，且非 0 不走基线
  write(READ_KEY, map);
}
function isPinned(id) { return Boolean(mapOf(PIN_KEY)[id]); }
function setPinned(id, pinned) {
  const map = mapOf(PIN_KEY);
  if (pinned) map[id] = Date.now(); else delete map[id];
  write(PIN_KEY, map);
}
function isHandled(id) { return Boolean(mapOf(HANDLED_KEY)[id]); }
function setHandled(id, handled) {
  const map = mapOf(HANDLED_KEY);
  if (handled) map[id] = Date.now(); else delete map[id];
  write(HANDLED_KEY, map);
}
function isHidden(id) { return Boolean(mapOf(HIDDEN_KEY)[id]); }
function setHidden(id, hidden) {
  const map = mapOf(HIDDEN_KEY);
  if (hidden) map[id] = Date.now(); else delete map[id];
  write(HIDDEN_KEY, map);
}
function getDraft(key) { return String(mapOf(DRAFT_KEY)[key] || ''); }
function setDraft(key, text) {
  const map = mapOf(DRAFT_KEY);
  if (text) map[key] = String(text).slice(0, 8000); else delete map[key];
  write(DRAFT_KEY, map);
}
function modelFavs() { return mapOf(MODEL_FAV_KEY); }
function toggleModelFav(modelId) {
  const map = mapOf(MODEL_FAV_KEY);
  if (map[modelId]) delete map[modelId]; else map[modelId] = Date.now();
  write(MODEL_FAV_KEY, map);
  return Boolean(map[modelId]);
}
module.exports = {
  isUnread, markRead, markUnread, isPinned, setPinned,
  isHandled, setHandled, isHidden, setHidden,
  getDraft, setDraft, modelFavs, toggleModelFav
};
