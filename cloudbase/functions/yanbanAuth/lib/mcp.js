'use strict';
// MCP Streamable HTTP tool definitions shared by tools/list and tests.
// Keep in sync with crates/yanban-core/src/pairing/mcp.rs.
const SERVER_NAME = 'yanban-assistant';
const SERVER_VERSION = '1.3.10';
const PROTOCOL_VERSIONS = ['2024-11-05', '2025-03-26', '2025-06-18', '2025-11-25'];

function tools() {
  const text = { type: 'string', minLength: 1 };
  const id = { type: 'integer', minimum: 1 };
  const submit = {
    prompt: text,
    request_id: text,
    channel_id: text,
    model: text,
    expert_id: text,
    skill_ids: { type: 'array', items: text },
    connector_ids: { type: 'array', items: text },
    library_item_ids: { type: 'array', items: text }
  };
  const next = { ...submit, task_id: id };
  const tool = (name, description, properties, required) => ({
    name,
    description,
    inputSchema: { type: 'object', properties, required, additionalProperties: false }
  });
  return [
    tool(
      'pair',
      '确认授予本助理研伴全部业务功能权限。仅在用户明确同意后输入研伴界面单独显示的 8 位配对码与助理名称，并把 confirm 设为 true；远程 MCP 连接（如 ChatGPT 连接器）已通过专属远程地址连接，无需填写 relay，本地 stdio 接入时把接入指令里的连接地址填到 relay 参数。研伴界面点「允许」后生效。',
      {
        code: text,
        assistant: { type: 'string', maxLength: 48 },
        confirm: { type: 'boolean', const: true },
        port: { type: 'integer' },
        relay: text
      },
      ['code', 'assistant', 'confirm']
    ),
    tool('status', '验证当前配对并读取能力与版本', {}, []),
    tool('list_windows', '列出项目与任务窗口、状态、并发及排队数', {}, []),
    tool('new_window', '创建窗口并派发首条指令，返回 task_id。request_id 用于重复请求去重。', submit, ['prompt', 'request_id']),
    tool('send_instruction', '向指定窗口发送后续指令，沿用模型及选择，重试须用相同 request_id。', next, ['task_id', 'prompt', 'request_id']),
    tool('read_result', '读取指定窗口的消息、结果和验收状态', { task_id: id }, ['task_id']),
    tool('wait_complete', '等待窗口结束或暂停。超时会返回当前状态，不取消任务。', { task_id: id, timeout_ms: { type: 'integer', minimum: 1, maximum: 300000 } }, ['task_id']),
    tool('list_actions', '列出研伴当前支持的业务操作、开关和参数', {}, []),
    tool('action', '调用 list_actions 返回的操作。参数名用 snake_case，遵循研伴本机权限及确认约束。', { action: text, params: { type: 'object' } }, ['action', 'params'])
  ];
}

function toolNames() {
  return tools().map((tool) => tool.name);
}

module.exports = { SERVER_NAME, SERVER_VERSION, PROTOCOL_VERSIONS, tools, toolNames };
