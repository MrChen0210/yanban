'use strict';
// Local OpenAI-compatible model used by the Task 19 GUI acceptance harness.
// slow-model delays its first SSE token by >2s so the welcome placeholder can be
// observed; fast-model answers immediately so no welcome placeholder may appear.
const http = require('http');
const fs = require('fs');
const path = require('path');

const PORT = Number(process.env.MOCK19_PORT || 9455);
const LOG = process.env.MOCK19_LOG || path.join('D:\\Temp\\opencode', 'mock-task19-requests.jsonl');

function textOf(message) {
  if (!message) return '';
  if (typeof message.content === 'string') return message.content;
  if (Array.isArray(message.content)) return message.content.map((part) => part.text || '').join('');
  return '';
}

function answer(body) {
  const messages = Array.isArray(body.messages) ? body.messages : [];
  const user = messages.filter((message) => message.role === 'user').map(textOf).join('\n');
  const model = body.model || '';
  if (model === 'slow-model') return '慢模型真实回复：' + (user.slice(0, 30) || '收到');
  if (model === 'fast-model') return '快模型真实回复：' + (user.slice(0, 30) || '收到');
  return 'Task19 测试回复：' + (user.slice(0, 30) || '收到');
}

function chunk(model, text, finish) {
  return 'data: ' + JSON.stringify({
    id: 'chatcmpl-task19-' + Date.now(),
    object: 'chat.completion.chunk',
    created: Math.floor(Date.now() / 1000),
    model,
    choices: [{ index: 0, delta: finish ? {} : { role: 'assistant', content: text }, finish_reason: finish ? 'stop' : null }],
  }) + '\n\n';
}

const server = http.createServer((req, res) => {
  let raw = '';
  req.on('data', (chunk) => (raw += chunk));
  req.on('end', () => {
    let body = {};
    try { body = raw ? JSON.parse(raw) : {}; } catch (_) { body = {}; }
    try {
      fs.mkdirSync(path.dirname(LOG), { recursive: true });
      fs.appendFileSync(LOG, JSON.stringify({ at: new Date().toISOString(), url: req.url, body }) + '\n');
    } catch (_) { }
    if (req.url.endsWith('/models')) {
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ object: 'list', data: [
        { id: 'slow-model', object: 'model', owned_by: 'task19-test', context_window: 32768, max_output: 4096 },
        { id: 'fast-model', object: 'model', owned_by: 'task19-test', context_window: 32768, max_output: 4096 },
      ] }));
      return;
    }
    const text = answer(body);
    const model = body.model || 'slow-model';
    const delay = model === 'slow-model' ? 3200 : 120;
    if (body.stream === true) {
      res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
      res.write(': task19-stream\n\n');
      setTimeout(() => {
        res.write(chunk(model, text, false));
        res.write(chunk(model, '', true));
        res.write('data: [DONE]\n\n');
        res.end();
      }, delay);
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({
      id: 'chatcmpl-task19-' + Date.now(),
      object: 'chat.completion',
      created: Math.floor(Date.now() / 1000),
      model,
      choices: [{ index: 0, message: { role: 'assistant', content: text }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 12, completion_tokens: 8, total_tokens: 20 },
    }));
  });
});
server.listen(PORT, '127.0.0.1', () => console.log('task19 mock model listening on ' + PORT));
