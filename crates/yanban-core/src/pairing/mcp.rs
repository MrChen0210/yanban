//! 远程 MCP 工具定义（与云函数 lib/mcp.js 保持一致）。1.3.11 删除本机直连桥。
use super::*;

pub(super) fn tools() -> Vec<Value> {
    let tool = |name: &str, desc: &str, props: Value, required: Vec<&str>| json!({"name":name,"description":desc,"inputSchema":{"type":"object","properties":props,"required":required,"additionalProperties":false}});
    let id = json!({"type":"integer","minimum":1});
    let text = json!({"type":"string","minLength":1});
    let submit = json!({"prompt":text,"request_id":text,"channel_id":text,"model":text,"expert_id":text,"skill_ids":{"type":"array","items":text},"connector_ids":{"type":"array","items":text},"library_item_ids":{"type":"array","items":text}});
    let mut next = submit.clone();
    next["task_id"] = id.clone();
    vec![
        tool("pair","确认授予本助理研伴全部业务功能权限。仅在用户明确同意后输入研伴界面单独显示的 8 位配对码与助理名称，并把 confirm 设为 true。已通过专属远程 MCP URL 连接；首次调用会请用户在研伴界面点「允许」，点完后再次调用 pair 即完成配对。",json!({"code":text,"assistant":{"type":"string","maxLength":48},"confirm":{"type":"boolean","const":true}}),vec!["code","assistant","confirm"]),
        tool("status","验证当前配对并读取能力与版本",json!({}),vec![]),
        tool("list_windows","列出项目与任务窗口、状态、并发及排队数",json!({}),vec![]),
        tool("new_window","创建窗口并派发首条指令，返回 task_id。request_id 用于重复请求去重。",submit,vec!["prompt","request_id"]),
        tool("send_instruction","向指定窗口发送后续指令，沿用模型及选择，重试须用相同 request_id。",next,vec!["task_id","prompt","request_id"]),
        tool("read_result","读取指定窗口的消息、结果和验收状态",json!({"task_id":id}),vec!["task_id"]),
        tool("wait_complete","等待窗口结束或暂停。超时会返回当前状态，不取消任务。",json!({"task_id":id,"timeout_ms":{"type":"integer","minimum":1,"maximum":300000}}),vec!["task_id"]),
        tool("list_actions","列出研伴当前支持的业务操作、开关和参数",json!({}),vec![]),
        tool("action","调用 list_actions 返回的操作。参数名用 snake_case，遵循研伴本机权限及确认约束。",json!({"action":text,"params":{"type":"object"}}),vec!["action","params"]),
    ]
}
