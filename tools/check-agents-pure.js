#!/usr/bin/env node
/*
 * 纯函数门禁（测试角色独立编写，不使用 jsdom，不修改产品代码）
 * 从 apps/yanban-desktop/ui/agents.js 的 IIFE 中取得真实的
 * groupChannels / statusLabel / classifyPairingError，断言其行为。
 *
 * 做法：给 IIFE 提供最小 stub（window / document / sessionStorage），
 * 让它在沙箱里真实执行一遍，然后读取 window.AgentHub.pure —— 测的是产品真实代码，
 * 不是复制粘贴的副本。
 *
 * 用法： node tools/check-agents-pure.js     期望： PASS n/n（n≥14）且退出码 0
 */
'use strict';
const fs = require('fs');
const path = require('path');

const AGENTS_JS = path.resolve(__dirname, '..', 'apps/yanban-desktop/ui/agents.js');
const src = fs.readFileSync(AGENTS_JS, 'utf8');

// —— 最小 stub：足以让 agents.js IIFE 在加载期不报错（加载期只用到 getElementById / addEventListener / sessionStorage）——
function loadPure() {
  const win = {};
  const doc = {
    getElementById: () => null,
    addEventListener: () => {},
    removeEventListener: () => {},
    querySelectorAll: () => [],
    createElement: () => ({ setAttribute() {}, append() {}, addEventListener() {}, classList: { add() {}, remove() {}, toggle() {} }, style: {}, dataset: {} }),
    createElementNS: () => ({ setAttribute() {}, append() {}, namespaceURI: '' }),
    documentElement: {},
  };
  const ss = { getItem: () => null, setItem: () => {}, removeItem: () => {} };
  // 载入真实源码（含 IIFE），再取 window.AgentHub.pure
  const factory = new Function('window', 'document', 'sessionStorage', 'setInterval', 'clearInterval',
    src + '\n;return (window.AgentHub && window.AgentHub.pure) || (window.AgentHub);');
  const pure = factory(win, doc, ss, () => 0, () => {});
  if (!pure || typeof pure.groupChannels !== 'function' || typeof pure.statusLabel !== 'function' || typeof pure.classifyPairingError !== 'function') {
    throw new Error('未能从 agents.js 提取到 pure 函数（groupChannels/statusLabel/classifyPairingError）');
  }
  return pure;
}

const results = [];
function check(name, cond, detail) {
  results.push({ name, ok: !!cond, detail: detail === undefined ? '' : String(detail) });
  const tag = cond ? 'PASS' : 'FAIL';
  console.log(`${tag}  ${name}${detail ? '  [' + detail + ']' : ''}`);
}

function run() {
  const { groupChannels, statusLabel, classifyPairingError } = loadPure();
  let idx = 0;

  /* ---------------- 分组 groupChannels：4 例 ---------------- */
  // 1) cli → 提供方块
  {
    const g = groupChannels({ channels: [{ id: 'codex-cli', kind: 'cli' }] });
    check(`[group ${++idx}] kind=cli 进入提供方块`, g.providers.length === 1 && g.channels.length === 0 && g.providers[0].id === 'codex-cli');
  }
  // 2) chat/responses/gateway/ollama → 通道块
  {
    const g = groupChannels({ channels: [
      { id: 'deepseek', kind: 'chat' }, { id: 'xingchi', kind: 'responses' },
      { id: 'magpie', kind: 'gateway' }, { id: 'ollama', kind: 'ollama' },
    ] });
    check(`[group ${++idx}] chat/responses/gateway/ollama 进入通道块`, g.providers.length === 0 && g.channels.length === 4);
  }
  // 3) 自定义通道(kind=chat) → 通道块
  {
    const g = groupChannels({ channels: [{ id: 'my-endpoint', kind: 'chat', name: '我的端点' }] });
    check(`[group ${++idx}] 自定义通道(kind=chat)进入通道块`, g.channels.length === 1 && g.channels[0].id === 'my-endpoint' && g.providers.length === 0);
  }
  // 4) 空快照不抛错
  {
    let ok = true, r1, r2;
    try { r1 = groupChannels(null); r2 = groupChannels({}); } catch (_) { ok = false; }
    check(`[group ${++idx}] 空快照(null/{})不抛错且返回空数组`,
      ok && r1 && r2 && r1.providers.length === 0 && r1.channels.length === 0 && r2.providers.length === 0 && r2.channels.length === 0);
  }

  /* ---------------- 状态标签 statusLabel：9 类 + 未知 = 10 例 ---------------- */
  const statusMap = {
    unconfigured: '未配置', available: '可用', unavailable: '不可达',
    not_installed: '未安装', not_logged_in: '未登录', error: '异常',
    unsupported: '缺少接缝', platform_blocked: '平台限制', blocked: '阻塞',
  };
  for (const [st, label] of Object.entries(statusMap)) {
    check(`[status ${++idx - 4}] ${st} → “${label}”`, statusLabel(st) === label, statusLabel(st));
  }
  // 未知串原样
  check(`[status ${++idx - 4}] 未知串原样返回`, statusLabel('weird_status_xyz') === 'weird_status_xyz', statusLabel('weird_status_xyz'));

  /* ---------------- 配对错误分类 classifyPairingError：5 类 ---------------- */
  // a) 中继不可达（文案）
  {
    const v = classifyPairingError('中继不可达：无法连接中继服务', {});
    check(`[pair ${++idx - 14}] 无法连接中继 → RELAY_UNREACHABLE`, v && v.code === 'RELAY_UNREACHABLE', v && v.code);
  }
  // b) 对端离线（文案“不在线”）
  {
    const v = classifyPairingError('目标不在线或配对码失效', {});
    check(`[pair ${++idx - 14}] “不在线” → PEER_OFFLINE`, v && v.code === 'PEER_OFFLINE', v && v.code);
  }
  // c) 配对码过期（pending 过期）
  {
    const v = classifyPairingError('', { pending: { expires_ms: 1000 }, now: 2000 });
    check(`[pair ${++idx - 14}] pending 过期 → CODE_EXPIRED`, v && v.code === 'CODE_EXPIRED', v && v.code);
  }
  // d) 配对码无效（“请重新配对”）
  {
    const v = classifyPairingError('请重新配对后重试', {});
    check(`[pair ${++idx - 14}] “请重新配对” → CODE_INVALID`, v && v.code === 'CODE_INVALID', v && v.code);
  }
  // e) 未知 → UNKNOWN，raw 原文保留
  {
    const v = classifyPairingError('某种未知错误 xyz', {});
    check(`[pair ${++idx - 14}] 未知文案 → UNKNOWN 且保留 raw`, v && v.code === 'UNKNOWN' && v.raw === '某种未知错误 xyz', v && v.code);
  }

  /* ---------------- 附加对抗用例（不改变 19 主体计数） ---------------- */
  const extra = [];
  // relaySignal 优先级高于文案
  extra.push(['relaySignal=unreachable 覆盖文案', classifyPairingError('不在线', { relaySignal: 'unreachable' }).code === 'RELAY_UNREACHABLE']);
  extra.push(['relaySignal=peer_offline 覆盖文案', classifyPairingError('', { relaySignal: 'peer_offline' }).code === 'PEER_OFFLINE']);
  extra.push(['24 位配对码 → CODE_MALFORMED', classifyPairingError('请提供完整的 24 位配对码', {}).code === 'CODE_MALFORMED']);
  extra.push(['撤销 → UNBIND_FAILED', classifyPairingError('无法撤销配对，请重试', {}).code === 'UNBIND_FAILED']);
  extra.push(['pending 未过期不误判为过期', classifyPairingError('', { pending: { expires_ms: 5000 }, now: 1000 }).code === 'UNKNOWN']);
  extra.push(['statusLabel(null) 返回空串', statusLabel(null) === '']);
  for (const [n, ok] of extra) check(`[adversarial] ${n}`, ok);

  const pass = results.filter(r => r.ok).length;
  const total = results.length;
  console.log(`\nPASS ${pass}/${total}`);
  if (pass !== total) {
    console.error('存在失败用例：');
    results.filter(r => !r.ok).forEach(r => console.error('  FAIL ' + r.name));
    process.exit(1);
  }
}

try { run(); } catch (e) {
  console.error('check-agents-pure 运行失败：', e && e.message ? e.message : e);
  process.exit(2);
}
