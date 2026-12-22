/* Final-2 mock OpenAI-compatible model. Logs request system/user/tool names
* for assertion (mock only, never presented as a real model). */
'use strict';
const http = require('http');
const fs = require('fs');
const PORT = Number(process.env.MOCK2_PORT || 9490);
const LOG = process.env.MOCK2_LOG || 'D:\\Temp\\opencode\\final2-mock.jsonl';
function log(e) { try { fs.appendFileSync(LOG, JSON.stringify(e) + '\n');} catch (_) {}}
function readBody(req) {
return new Promise((resolve) => {
let d = '';
req.on('data', (c) => (d += c));
req.on('end', () => { try { resolve(d? JSON.parse(d): {});} catch (_) { resolve({});}});
});
}
function json(res, v, status = 200) {
const b = JSON.stringify(v);
res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'content-length': Buffer.byteLength(b)});
res.end(b);
}
function completion(content) {
return { id: 'mock2-' + Date.now(), object: 'chat.completion', created: Math.floor(Date.now() / 1000), model: 'mock-23',
choices: [{ index: 0, message: { role: 'assistant', content}, finish_reason: 'stop'}],
usage: { prompt_tokens: 100, completion_tokens: 20, total_tokens: 120}};
}
function toolCompletion(name, args) {
return { id: 'mock2-tool-' + Date.now(), object: 'chat.completion', created: Math.floor(Date.now() / 1000), model: 'mock-23',
choices: [{ index: 0, message: { role: 'assistant', content: null,
tool_calls: [{ id: 'call_mock2_' + Date.now(), type: 'function', function: { name, arguments: JSON.stringify(args)}}]},
finish_reason: 'tool_calls'}],
usage: { prompt_tokens: 120, completion_tokens: 30, total_tokens: 150}};
}
const server = http.createServer(async (req, res) => {
const url = new URL(req.url, 'http://127.0.0.1:' + PORT);
if (req.method === 'GET' && /\/models$/.test(url.pathname)) {
return json(res, { object: 'list', data: [{ id: 'mock-23', object: 'model', owned_by: 'yanban-test'}]});
}
if (req.method === 'POST' && /\/chat\/completions$/.test(url.pathname)) {
const body = await readBody(req);
const messages = Array.isArray(body.messages)? body.messages: [];
const system = messages.filter((m) => m.role === 'system').map((m) => String(m.content || '')).join('\n');
const userAll = messages.filter((m) => m.role === 'user').map((m) => String(m.content || '')).join('\n');
const lastUser = [...messages].reverse().find((m) => m.role === 'user');
const user = lastUser? String(lastUser.content || ''): '';
const tools = Array.isArray(body.tools)? body.tools: [];
const toolNames = tools.map((t) => t.function && t.function.name).filter(Boolean);
log({ kind: 'chat', at: Date.now(), model: body.model, user: user.slice(0, 400),
system_len: system.length,
system_superpowers: /superpowers/i.test(system),
system_brainstorming: /brainstorming/i.test(system),
system_ponytail: /ponytail/i.test(system),
system_plugin_marker: system.includes('PLUGIN2_MARKER_XYZ'),
system_skill_names: (system.match(/superpowers-[a-z-]+/g) || []).slice(0, 8),
      system_excerpt: (() => { const i = system.toLowerCase().indexOf('superpowers'); return i >= 0 ? system.slice(Math.max(0, i - 120), i + 220) : null; })(),
      system_has_skill_body: /TDD|test-driven|红绿|先写测试/.test(system),
tools: toolNames,
has_tool_result: messages.some((m) => m.role === 'tool')});
if (system.includes('ECC 持续学习抽取器')) return json(res, completion('[]'));
if (system.includes('总控规划器')) {
return json(res, completion(JSON.stringify({ tasks: [{ id: 't1', title: '补验子任务', instruction: '输出一句补验话', acceptance: '有文字输出', dependencies: [], assignee: 'role:写作', expert_hint: '写作'}]})));
}
const lastIsTool = messages.length && messages[messages.length - 1].role === 'tool';
if (!lastIsTool && user.includes('')) {
const tool = tools.find((t) => /artifact_save/.test(String(t.function && t.function.name || '')));
if (tool) return json(res, toolCompletion(tool.function.name,
{ title: '回退补验产物', kind: 'doc', content: '# 回退补验产物\n第一版内容，地下水氟。'}));
log({ kind: 'no-artifact-tool', tools: toolNames});
}
if (!lastIsTool && user.includes('')) {
const tool = tools.find((t) => /artifact_save/.test(String(t.function && t.function.name || '')));
if (tool) return json(res, toolCompletion(tool.function.name,
{ title: '回退补验产物', kind: 'doc', content: '# 回退补验产物\n第二版内容，应随回退消失。'}));
}
return json(res, completion('mock回复：已收到。' + (user.includes('PLUGIN2')? '插件标记已见。': '')));
}
return json(res, { error: { message: 'not found'}}, 404);
});
server.listen(PORT, '127.0.0.1', () => { log({ kind: 'start', port: PORT, at: Date.now()}); console.log('mock-final2 listening ' + PORT);});
