/* Task 23 local mock OpenAI-compatible model + skill market server.
 * Real HTTP requests only; logs every request for assertion. No secrets. */
'use strict';
const http = require('http');
const fs = require('fs');
const path = require('path');

const PORT = Number(process.env.MOCK23_PORT || 9461);
const LOG = process.env.MOCK23_LOG || path.join('D:\\Temp\\opencode', 'task23-mock.jsonl');
let marketRequests = 0;
let chatRequests = 0;

function log(entry) {
  try { fs.appendFileSync(LOG, JSON.stringify(entry) + '\n'); } catch (_) {}
}
function readBody(request) {
  return new Promise((resolve) => {
    let data = '';
    request.on('data', (chunk) => (data += chunk));
    request.on('end', () => {
      try { resolve(data ? JSON.parse(data) : {}); } catch (_) { resolve({ raw: data }); }
    });
  });
}
function json(response, value, status = 200) {
  const body = JSON.stringify(value);
  response.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'content-length': Buffer.byteLength(body) });
  response.end(body);
}
function completion(content) {
  return {
    id: 'mock-task23-' + Date.now(),
    object: 'chat.completion',
    created: Math.floor(Date.now() / 1000),
    model: 'mock-23',
    choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }],
    usage: { prompt_tokens: 100, completion_tokens: 20, total_tokens: 120 },
  };
}
function toolCompletion(toolName, args) {
  return {
    id: 'mock-task23-tool-' + Date.now(),
    object: 'chat.completion',
    created: Math.floor(Date.now() / 1000),
    model: 'mock-23',
    choices: [{
      index: 0,
      message: { role: 'assistant', content: null, tool_calls: [{ id: 'call_mock23_' + Date.now(), type: 'function', function: { name: toolName, arguments: JSON.stringify(args) } }] },
      finish_reason: 'tool_calls',
    }],
    usage: { prompt_tokens: 120, completion_tokens: 30, total_tokens: 150 },
  };
}

const server = http.createServer(async (request, response) => {
  const url = new URL(request.url, 'http://127.0.0.1:' + PORT);
  if (request.method === 'GET' && (url.pathname === '/v1/models' || url.pathname === '/models')) {
    return json(response, { object: 'list', data: [{ id: 'mock-23', object: 'model', owned_by: 'yanban-test' }] });
  }
  if (request.method === 'GET' && url.pathname === '/__state') {
    return json(response, { market_requests: marketRequests, chat_requests: chatRequests });
  }
  if (request.method === 'GET' && url.pathname === '/market') {
    marketRequests += 1;
    log({ kind: 'market', query: url.searchParams.get('q'), at: Date.now() });
    return json(response, { skills: [
      { id: 'yanban-test/pdf', source: 'yanban-test/skills', skillId: 'pdf', name: 'PDF 测试技能', installs: 321 },
      { id: 'yanban-test/excel', source: 'yanban-test/skills', skillId: 'excel', name: 'Excel 测试技能', installs: 123 },
    ] });
  }
  if (request.method === 'POST' && (url.pathname === '/v1/chat/completions' || url.pathname === '/chat/completions')) {
    const body = await readBody(request);
    chatRequests += 1;
    const messages = Array.isArray(body.messages) ? body.messages : [];
    const system = messages.filter((message) => message.role === 'system').map((message) => String(message.content || '')).join('\n');
    const user = messages.filter((message) => message.role === 'user').map((message) => String(message.content || '')).join('\n');
    const tools = Array.isArray(body.tools) ? body.tools : [];
    log({
      kind: 'chat', at: Date.now(), model: body.model, stream: !!body.stream,
      auth_present: !!request.headers.authorization,
      system_has_memory: system.includes('<yanban-memory>'),
      system_has_ecc: system.includes('ECC 持续学习抽取器'),
      system_has_project_role: system.includes('项目'),
      user,
      tools: tools.map((tool) => tool.function && tool.function.name),
      has_tool_result: messages.some((message) => message.role === 'tool'),
    });
    if (system.includes('ECC 持续学习抽取器')) {
      return json(response, completion('[{"content":"主人偏好回复先给结论，再展开细节。","layer":"preference","memory_key":"reply-style"}]'));
    }
    if (system.includes('总控规划器')) {
      return json(response, completion(JSON.stringify({ tasks: [{ id: 't1', title: '按分工写一句', instruction: '输出一句验收话', acceptance: '有文字输出', dependencies: [], assignee: 'role:写作', expert_hint: '写作' }] })));
    }
    if (system.includes('研伴内置编码智能体') || user.includes('请只输出严格 JSON')) {
      const mdPath = (user.match(/[A-Za-z0-9_\-\/]+\.md/) || [])[0];
      if (mdPath) {
        return json(response, completion(JSON.stringify({ files: [{ path: mdPath, content: '# 编排分工测试\n\n本文档用于验证项目角色分工派发是否生效。\n日期标记：2026-12-21\n' }], summary: '已创建 ' + mdPath })));
      }
      return json(response, completion(JSON.stringify({ files: [], summary: '已按项目角色分工完成，无文件改动。' })));
    }
    const lastIsTool = messages.length > 0 && messages[messages.length - 1] && messages[messages.length - 1].role === 'tool';
    if (!lastIsTool && /监督写文件测试/.test(user)) {
      const tool = tools.find((entry) => entry.function && String(entry.function.name || '').includes('write_file'));
      if (tool) return json(response, toolCompletion(tool.function.name, { path: 'permission-write.txt', content: 'permission-tested' }));
    }
    if (/项目分工派发测试/.test(user)) {
      return json(response, completion('项目分工按角色模型返回：规划完成。'));
    }
    return json(response, completion('已收到，先给结论：这是本地 mock 的真实回复。'));
  }
  return json(response, { error: { message: 'not found' } }, 404);
});
server.listen(PORT, '127.0.0.1', () => {
  log({ kind: 'start', port: PORT, at: Date.now() });
  console.log('mock-task23 listening on ' + PORT);
});