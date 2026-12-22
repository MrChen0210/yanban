#!/usr/bin/env node
/* Dot v1.3.3 复验回归（YB-02..06）：从正式 UI 源码抽取纯函数验证，
   不复制实现，避免测试与代码漂移。用法：node tools/verify-dot-134.js */
'use strict';
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const ui = path.join(__dirname, '..', 'apps', 'yanban-desktop', 'ui');
const read = (name) => fs.readFileSync(path.join(ui, name), 'utf8');

function extract(src, marker) {
  const start = src.indexOf(marker);
  assert(start >= 0, '未找到 ' + marker);
  let i = src.indexOf('{', start);
  let depth = 0;
  for (let j = i; j < src.length; j += 1) {
    if (src[j] === '{') depth += 1;
    else if (src[j] === '}') { depth -= 1; if (depth === 0) return src.slice(start, j + 1); }
  }
  throw new Error('函数未闭合 ' + marker);
}

/* YB-06 CSV RFC4180 */
const artifacts = read('artifacts.js');
const csvCode = extract(artifacts, 'function parseCsvRows') + '\n' + extract(artifacts, 'function parseSheet');
const parseSheet = eval(csvCode + '\nparseSheet');
assert.deepStrictEqual(
  parseSheet('井号,备注,氟\nGW01,"有,逗号",0.87'),
  [['井号', '备注', '氟'], ['GW01', '有,逗号', '0.87']],
  '引号字段不得拆列，数值列保留');
assert.deepStrictEqual(
  parseSheet('a,b\n"x""y","多\n行"'),
  [['a', 'b'], ['x"y', '多\n行']],
  '双引号转义与引号内换行');
assert.deepStrictEqual(parseSheet('a\tb\n1\t2'), [['a', 'b'], ['1', '2']], 'TSV 不回退');

/* YB-02/03 附件组装与提交成功才清空 */
const task20 = read('task20-bridge.js');
const refs = [{ name: 'a.txt', text: '附件正文' }];
const renderChips = () => {};
const composeCode = extract(task20, 'function composeMessage') + '\n' + extract(task20, 'function commitRefs');
const { composeMessage, commitRefs } = eval(composeCode + '\n({composeMessage, commitRefs})');
const composed = composeMessage('问题');
assert(composed.text.includes('附件正文') && composed.text.endsWith('问题'), '组装带上附件');
assert.strictEqual(refs.length, 1, '组装不清空队列（失败可重试）');
commitRefs(composed.refs);
assert.strictEqual(refs.length, 0, '提交成功后移除本次附件，下一条不误带');
assert.strictEqual(composeMessage('下一条').text, '下一条', '下一条不带旧附件');
const index = read('index.html');
assert(index.includes('window.__t20AddFiles(files)'), '文件选择器走附件解析');
assert(index.includes('await onSend(composed.text)'), '按钮/Enter 共用 submit 组装');
assert(!task20.includes("addEventListener('click'") || !task20.includes('refs.length = 0; renderChips();\n    }\n  }, true)'),
  '不再靠点击捕获拼接（Enter 不漏发）');

/* YB-04 同卡重开走未保存保护 */
assert(artifacts.includes("if($('#artPanel').classList.contains('open')&&artIsDirty()){"),
  '重开同一卡片也先问保存/放弃');

/* YB-05 分享失败不报成功、0 天长期 */
assert(artifacts.includes("if(await applyArtShare({quiet:true}))toast('提取码已更换"),
  '更换提取码失败不提示成功');
assert(artifacts.includes('days:(state.enabled?(state.days==null?30:state.days):30)'),
  '服务端 0 天按长期有效展示，不映射成 30');
assert(artifacts.includes('artShareState=Object.assign({},confirmed,opts.rollback||{});'),
  '分享失败回滚到最后确认状态');

/* 低优先级：状态/限制/协议不进修复栏 */
const manifestTool = fs.readFileSync(path.join(__dirname, 'build-update-manifest.js'), 'utf8');
assert(manifestTool.includes('状态说明|已知限制|安装说明|协议'), '清单生成排除非修复章节');

/* 追加：设置内登录入口 + 回复头品牌图标 */
const task12 = read('task12-bridge.js');
assert(task12.includes('closeSettingsModal') && task12.indexOf('closeSettingsModal') < task12.indexOf('if (otherSurfaceOpen()) return;', task12.indexOf('function showLogin')),
  '设置页点登录先关设置再开登录弹窗');
const chatBridge = read('chat-bridge.js');
assert(!chatBridge.includes('M16 2v28') && !index.includes('M16 2v28'), '回复头不再写死 Claude 星芒');
assert(chatBridge.includes("modelIcon(channel || selected.channel, model)"), '回复头图标按实际模型品牌');
const brandCode = extract(chatBridge, 'function brandKey');
const brandKey = eval('var window={LOBE_ICONS:{deepseek:1,codearts:1,claude:1}};\n' + brandCode + '\nbrandKey');
assert.strictEqual(brandKey('magpie:codearts', 'DeepSeek V4.1 Flash 1017'), 'deepseek', 'Codarts 通道 DeepSeek 显示 DeepSeek 图标');

console.log('verify-dot-134: 全部通过');
