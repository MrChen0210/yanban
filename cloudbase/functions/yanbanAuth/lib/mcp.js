'use strict';
// MCP Streamable HTTP tool definitions shared by tools/list and tests.
// Keep in sync with crates/yanban-core/src/pairing/mcp.rs.
const SERVER_NAME = 'yanban-assistant';
const SERVER_VERSION = '1.3.12';
const PROTOCOL_VERSIONS = ['2024-11-05', '2025-03-26', '2025-06-18', '2025-11-25'];

function tools() {
  const text = { type: 'string', minLength: 1 };
  const textArray = { type: 'array', items: text };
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
      '确认授予本助理研伴全部业务功能权限。仅在用户明确同意后提供助理名称并把 confirm 设为 true，不需要配对码、研伴没有邀请码。已通过专属远程 MCP URL 连接；首次调用会请用户在研伴界面点「允许」，点完后再次调用 pair 即完成配对。',
      {
        assistant: { type: 'string', maxLength: 48 },
        confirm: { type: 'boolean', const: true }
      },
      ['assistant', 'confirm']
    ),
    tool('status', '验证当前配对并读取能力与版本', {}, []),
    tool('list_windows', '列出项目与任务窗口、状态、并发及排队数', {}, []),
    tool('new_window', '创建窗口并派发首条指令，返回 task_id。request_id 用于重复请求去重。', submit, ['prompt', 'request_id']),
    tool('send_instruction', '向指定窗口发送后续指令，沿用模型及选择，重试须用相同 request_id。', next, ['task_id', 'prompt', 'request_id']),
    tool('read_result', '读取指定窗口的消息、结果和验收状态', { task_id: id }, ['task_id']),
    tool('wait_complete', '短轮询等待窗口结束或暂停：单次最多等约 12 秒，超时返回仍在运行的当前状态（不是失败、不取消任务），重复调用续等。', { task_id: id, timeout_ms: { type: 'integer', minimum: 1, maximum: 12000 } }, ['task_id']),
    tool('collab_message_send', '助理小房间群聊：接入研伴的助理自动进房间。无 mentions 时全体可见；mentions 传成员名或 Owner/主人 只发给被点名者；只在你收到 @ 或处于当前工作轮次时回复，不要替未点名成员作答。最终结果只由 lead 发一条：result=true 且正文以 @主人 开头，不再刷屏汇报；内部讨论直接说问题/方案，不写客套开场与状态提示；写文件/改配置/执行有副作用命令/连接器写操作走挂起审批工具，不口头请示也不绕过。', { text, to: { type: 'string', maxLength: 48 }, mentions: textArray, result: { type: 'boolean' }, operation_id: { type: 'string', maxLength: 96 }, reply_to: { type: 'integer', minimum: 0 } }, ['text']),
    tool('collab_message_list', '读取助理小房间消息流、成员名单与协作规则 rules。since_id 传上次 latest_id 只读新消息。', { since_id: { type: 'integer', minimum: 0 }, limit: { type: 'integer', minimum: 1, maximum: 200 } }, []),
    tool('collab_status', '查询多助理协作状态：成员、生效助理、协作任务、共享记忆、任务进度 progress、待审批 approvals 与协作规则 rules（含 @ 回复范围与 result 汇报约定）。', {}, []),
    tool('list_actions', '列出研伴当前支持的业务操作、开关和参数', {}, []),
    tool('action', '调用 list_actions 返回的操作。参数名用 snake_case，遵循研伴本机权限及确认约束。', { action: text, params: { type: 'object' } }, ['action', 'params'])
  ];
}

function toolNames() {
  return tools().map((tool) => tool.name);
}

module.exports = { SERVER_NAME, SERVER_VERSION, PROTOCOL_VERSIONS, tools, toolNames };
