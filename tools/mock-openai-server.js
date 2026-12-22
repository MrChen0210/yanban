'use strict';
// Deterministic local OpenAI-compatible model used by the task18C acceptance
// harness. It is a real HTTP model endpoint (the app performs real HTTP, real
// streaming/accounting and real compaction through its normal code path); the
// deterministic answers make B23/B24 assertions reproducible offline.
const http = require('http');
const fs = require('fs');
const path = require('path');

const PORT = Number(process.env.MOCK_PORT || 9390);
const LOG = process.env.MOCK_LOG || path.join('D:\\Temp\\opencode', 'mock-openai-requests.jsonl');

function textOf(message) {
  if (!message) return '';
  if (typeof message.content === 'string') return message.content;
  if (Array.isArray(message.content)) return message.content.map((part) => part.text || '').join('');
  return '';
}

function answer(body) {
  const messages = Array.isArray(body.messages) ? body.messages : [];
  const system = messages.filter((message) => message.role === 'system').map(textOf).join('\n');
  const user = messages.filter((message) => message.role === 'user').map(textOf).join('\n');
  if (system.includes('总控规划器')) {
    return JSON.stringify({
      tasks: [
        { id: 't1', title: '编写 team-a.md', instruction: '在项目目录创建 team-a.md，写产品说明，必须包含产品定位、目标用户和三个核心能力。', acceptance: 'team-a.md 存在且包含完整产品说明', dependencies: [], assignee: 'model:mock-4k:mock-4k', expert_hint: '产品' },
        { id: 't2', title: '编写 team-b.md', instruction: '在项目目录创建 team-b.md，写测试计划，必须包含功能测试、回归测试和验收标准。', acceptance: 'team-b.md 存在且包含完整测试计划', dependencies: [], assignee: 'model:mock-4k:mock-4k', expert_hint: '测试' },
        { id: 't3', title: '对比与总结', instruction: '对比 team-a.md 与 team-b.md 的内容差异并给出总结。', acceptance: '给出差异与总结', dependencies: ['t1', 't2'], assignee: 'model:mock-4k:mock-4k', expert_hint: '文档' },
      ],
    });
  }
  if (system.includes('研伴内置编码智能体')) {
    if (user.includes('对比与总结') || user.includes('对比 team-a.md')) {
      return JSON.stringify({ files: [], summary: '已完成 team-a.md 与 team-b.md 的对比核对，无需改动文件。' });
    }
    const titleLine = user.split('\n').find((line) => line.includes('【子任务】') && /team-[ab]\.md/.test(line)) || '';
    const file = titleLine.includes('team-b.md')
      ? 'team-b.md'
      : titleLine.includes('team-a.md')
        ? 'team-a.md'
        : (user.includes('创建') || user.includes('文件') ? 'deliverable.md' : '');
    if (file) {
      const content = file.includes('team-b')
        ? '# 测试计划\n\n## 功能测试\n- 打开记事本并输入文字\n- 保存文件并校验落盘\n\n## 回归测试\n- 设置项重启保持\n\n## 验收标准\n- 所有检查有日志与截图证据\n'
        : '# 产品说明\n\n## 产品定位\n研伴是本地优先的办公助手。\n\n## 目标用户\nWindows 与手机用户。\n\n## 核心能力\n1. 智能体编排\n2. 电脑操控\n3. 离线语音\n';
      return JSON.stringify({ files: [{ path: file, content }], summary: '已创建 ' + file });
    }
    return JSON.stringify({ files: [], summary: '已完成对比核对，无需改动文件。' });
  }
  if (system.includes('上下文压缩器')) {
    const hasNebula = (user + system).includes('NEBULA');
    return '早期结论：项目代号是 NEBULA' + (hasNebula ? '。' : '。') + '项目背景与验收清单已保留：任务可取消、设置真实落盘、选项逐个点击验证、危险操作先确认且 Esc 全停、语音默认生活静姐。原文仍保留在对话中。';
  }
  if (/代号|总结|NEBULA/.test(user)) return '项目代号是 NEBULA。此前的项目背景与验收清单已保留。';
  if (/记录|背景|验收/.test(user)) return '收到，已按原文记录。';
  return '收到。';
}

const server = http.createServer((req, res) => {
  let body = '';
  req.on('data', (chunk) => (body += chunk));
  req.on('end', () => {
    try {
      fs.mkdirSync(path.dirname(LOG), { recursive: true });
      fs.appendFileSync(LOG, JSON.stringify({ at: new Date().toISOString(), url: req.url, body: body ? JSON.parse(body) : null }) + '\n');
    } catch (error) { /* ignore */ }
    if (req.url.endsWith('/models')) {
      const payload = { object: 'list', data: [{ id: 'mock-4k', object: 'model', owned_by: 'yanban-test', context_window: 16384, max_output: 1024 }] };
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(payload));
      return;
    }
    let parsed = {};
    try { parsed = body ? JSON.parse(body) : {}; } catch (error) { parsed = {}; }
    const content = answer(parsed);
    const payload = {
      id: 'mock-' + Date.now(),
      object: 'chat.completion',
      created: Math.floor(Date.now() / 1000),
      model: parsed.model || 'mock-4k',
      choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 },
    };
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(payload));
  });
});
server.listen(PORT, '127.0.0.1', () => console.log('mock-openai listening on ' + PORT));