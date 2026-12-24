// Shared model brand badge helper: bundled lobehub brand icon first, then a
// deterministic coloured initial tile. Used by provider model rows, Magpie
// preview, and the custom provider model checklist so every model list matches.
(() => {
  'use strict';
  const COLORS = ['#3D5A80', '#2F7A63', '#7A5AA6', '#B45F3C', '#2E6F9E', '#8A6D1F', '#A64D6B', '#4B6B8A', '#3C7A89', '#6A5ACD', '#2F855A', '#9B4F96'];
  const RULES = [
    ['claude', /claude|anthropic|opus|sonnet|haiku|fable/],
    ['gemini', /gemini|google|palm/],
    ['deepseek', /deepseek|深度求索/],
    ['kimi', /kimi|moonshot|月之暗面/],
    ['qwen', /qwen|通义|alibaba|dashscope|bailian|百炼/],
    ['grok', /grok|xai/],
    ['doubao', /doubao|豆包|volcengine|火山|bytedance/],
    ['codearts', /codearts|huawei|华为/],
    ['workbuddy', /workbuddy/],
    ['opencode', /opencode/],
    ['antigravity', /antigravity|\bagy\b/],
    ['muse', /muse/],
    ['minimax', /minimax/],
    ['zhipu', /zhipu|glm|智谱/],
    ['hunyuan', /hunyuan|混元|tencent/],
    ['baidu', /baidu|qianfan|千帆|ernie|百度/],
    ['ollama', /ollama/],
    ['lmstudio', /lm studio|lmstudio/],
    ['magpie', /magpie/],
    ['openai', /openai|chatgpt|\bgpt|codex|\bo1\b|\bo3\b|\bo4\b/],
  ];
  function esc(text) {
    return String(text === undefined || text === null ? '' : text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  }
  function hashColor(seed) {
    let hash = 0x811c9dc5;
    const text = String(seed || 'yanban').trim().toLowerCase();
    for (let index = 0; index < text.length; index += 1) {
      hash ^= text.charCodeAt(index);
      hash = Math.imul(hash, 0x01000193) >>> 0;
    }
    return COLORS[hash % COLORS.length];
  }
  function brandKey(modelLike) {
    const model = modelLike || {};
    const explicit = model.brand_icon || model.brandIcon || model.icon || '';
    if (explicit && window.LOBE_ICONS && window.LOBE_ICONS[explicit]) return explicit;
    const text = [explicit, model.id || model.model_id || model.slug || '', model.name || model.display_name || '', model.provider || ''].filter(Boolean).join(' ').toLowerCase();
    for (const [key, pattern] of RULES) {
      if (pattern.test(text) && window.LOBE_ICONS && window.LOBE_ICONS[key]) return key;
    }
    return '';
  }
  function letterFor(modelLike) {
    const model = modelLike || {};
    const seed = String(model.id || model.model_id || model.slug || model.name || model.display_name || '?').trim();
    return (seed.slice(0, 1) || '?').toUpperCase();
  }
  function iconHtml(modelLike) {
    const key = brandKey(modelLike);
    if (key && typeof window.lobeIcon === 'function') return window.lobeIcon(key);
    const model = modelLike || {};
    const seed = model.id || model.model_id || model.slug || model.name || model.display_name || '?';
    return '<span class="ybm-tile" style="background:' + hashColor(seed) + '" aria-hidden="true">' + esc(letterFor(model)) + '</span>';
  }
  window.YanbanModelBadge = { brandKey, iconHtml, hashColor, letterFor, colors: COLORS.slice() };
})();
