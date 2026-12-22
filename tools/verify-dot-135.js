#!/usr/bin/env node
/* Dot v1.3.4 复验回归：草稿可见重试 / 解析中等待 / 粘贴去重 / 零缓存 / 设备连接徽标。
   从正式 UI 源码断言关键路径，避免测试与代码漂移。用法：node tools/verify-dot-135.js */
'use strict';
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const ui = path.join(__dirname, '..', 'apps', 'yanban-desktop', 'ui');
const read = (name) => fs.readFileSync(path.join(ui, name), 'utf8');
const index = read('index.html');
const task20 = read('task20-bridge.js');
const chat = read('chat-bridge.js');
const usage = read('usage-panel.js');

/* 1 首页提交失败草稿搬到可见输入框 */
assert(index.includes("var visible=(state.view==='chat'&&window.__dockTa)?window.__dockTa:ta;"),
  '失败时定位当前可见输入框');
assert(index.includes('visible.value=raw;') && index.includes("ta.value='';"),
  '原文字搬到可见框、隐藏框清空');
assert(index.includes('window.__homeTa=homeTa;window.__dockTa=dockTa;'), '两输入框可达');
assert(chat.includes('userNode.remove();'), '提交失败撤乐观气泡，重试不重复显示');

/* 2 解析中显示并等待，失败可见 */
assert(task20.includes("'正在解析：' + ref.name"), '解析中 chip 显示正在解析');
assert(task20.includes("'解析失败：' + ref.name"), '解析失败 chip 可见');
assert(task20.includes('window.__t20WaitIdle = waitAttachmentsIdle;'), '暴露等待解析完成');
assert(index.includes('await window.__t20WaitIdle();'), 'submit 等解析结束再组装');
assert(index.indexOf('await window.__t20WaitIdle();') < index.indexOf('window.__t20Compose?window.__t20Compose(v)'),
  '先等解析、后组装，附件不漏');
assert(index.includes("toast('附件正在解析，解析完成后自动发送')"), '等待时有提示');

/* 3 粘贴只处理一次 */
assert(!index.includes("ta.addEventListener('paste'"), '输入框级粘贴监听已移除');
assert.strictEqual((task20.match(/addEventListener\('paste'/g) || []).length, 1,
  '文档级粘贴监听只有一个');
assert(task20.includes('if (!files.length)'), 'files 为空才从 items 取图片，不重复');

/* 4 零缓存 vs 未报告 */
assert(usage.includes("cacheRead === 0 ? '零命中'"), '明确 0 显示零命中');
assert(usage.includes("cacheRead === null ? '来源未报告缓存'"), 'null 才标未报告');
assert(usage.includes('detail.cache_read_tokens != null'), '缺失值按未报告处理');

/* 5 设备连接行徽标化 */
assert(index.includes("{id:'devices',label:'设备连接',icon:'devices',badge:'即将推出'}"),
  '设备连接标题干净、即将推出走徽标');
assert(!index.includes('设备连接（即将推出）'), '括号文字不再塞进标题');
assert(index.includes('.sm-beta{margin-left:auto;'), '徽标右侧对齐，与 Beta 行统一');

/* 6 图片附件真实视觉载荷 */
assert(task20.includes("kind: att.kind || ''"), 'ref 记录附件类型');
assert(task20.includes('window.__t20ImageAttachments = imageAttachments;'), '图片走结构化附件');
assert(chat.includes('window.__t20ImageAttachments()'), 'submit_task 带图片载荷');
assert(!task20.includes('随消息发送给支持视觉的模型】'), '旧描述文案不在前端组装');

console.log('verify-dot-135: all passed');
