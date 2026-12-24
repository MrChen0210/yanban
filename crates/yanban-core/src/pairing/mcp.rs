//! Stdio JSON-RPC 2.0 bridge. Each named assistant profile has its own protected binding.
use super::*;
use std::io::{BufRead, Read, Write};
use std::path::PathBuf;

fn parse_invite(v: &Value) -> Result<Link> {
    let raw = v["code"]
        .as_str()
        .ok_or("需要一次性码或完整扫码内容")?
        .trim();
    let mut port = v["port"].as_u64().unwrap_or(LOCAL_PORT.into());
    let mut relay = v["relay"]
        .as_str()
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(address)
        .transpose()?;
    let code = if let Some(uri) = raw.strip_prefix("yanban://pair/v1?") {
        let (query, code) = uri.split_once('#').ok_or("扫码内容不完整")?;
        relay = None;
        for item in query.split('&') {
            match item.split_once('=') {
                Some(("port", value)) => port = value.parse().map_err(|_| "配对端口无效")?,
                Some(("relay", value)) => relay = Some(address(value)?),
                _ => return Err("未知扫码参数".into()),
            }
        }
        code
    } else if let Some(code) = raw.strip_prefix("YANBAN:").or_else(|| raw.strip_prefix("yanban:")) {
        code.trim()
    } else {
        raw
    };
    if !(1024..=65535).contains(&port) {
        return Err("本机端口无效".into());
    }
    Ok(Link {
        key: code_key(code)?,
        port: port as u16,
        relay,
        remote: None,
    })
}
/// Open one fresh encrypted channel to the peer, keeping the three failure
/// causes distinguishable: relay unreachable, peer offline, invalid/expired
/// code or revoked authorization. No code details are echoed to the caller.
async fn connect_channel(l: &Link) -> Result<Channel<TcpStream>> {
    let id = tag(&l.key);
    if let Some(address) = &l.relay {
        let mut last = "中继已连接，但对端不在线".to_string();
        // Retry only relay registration races, never replay a dispatched operation.
        for _ in 0..12 {
            match relay::join(address, id, false).await {
                Ok(s) => {
                    return Channel::open(s, &l.key, true)
                        .await
                        .map_err(|_| "配对码已过期或无效，或授权已撤销".into())
                }
                Err(error) if error.starts_with("中继不可达") => {
                    return Err(format!("无法连接中继：{error}"))
                }
                Err(error) => last = error,
            }
            sleep(Duration::from_millis(180)).await;
        }
        return Err(last);
    }
    let mut s = TcpStream::connect(("127.0.0.1", l.port))
        .await
        .map_err(|_| "研伴未运行或本机配对端口不可用（对端不在线）")?;
    s.set_nodelay(true).ok();
    relay::header(&mut s, false, id).await?;
    Channel::open(s, &l.key, true)
        .await
        .map_err(|_| "配对码已过期或无效，或授权已撤销".into())
}
async fn exchange(l: &Link, name: &str, args: Value) -> Result<Value> {
    if let Some(address) = l.relay.as_deref().filter(|a| cloud::is_cloud(a)) {
        let id = tag(&l.key);
        let mut ch = timeout(Duration::from_secs(10), cloud::connect(address, &id, &l.key))
            .await
            .map_err(|_| "连接研伴超时")??;
        return exchange_on(&mut ch, name, args).await;
    }
    let mut ch = timeout(Duration::from_secs(10), connect_channel(l))
        .await
        .map_err(|_| "连接研伴超时")??;
    exchange_on(&mut ch, name, args).await
}
async fn exchange_on<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin + Send>(
    ch: &mut Channel<S>,
    name: &str,
    args: Value,
) -> Result<Value> {
    ch.send(&json!({"name":name,"arguments":args})).await?;
    let reply = timeout(Duration::from_secs(325), ch.receive())
        .await
        .map_err(|_| "等待研伴超时，请核对执行状态")??;
    if let Some(err) = reply["error"].as_str() {
        return Err(err.into());
    }
    reply.get("result").cloned().ok_or("响应无效".into())
}
pub(super) fn tools() -> Vec<Value> {
    let tool = |name: &str, desc: &str, props: Value, required: Vec<&str>| json!({"name":name,"description":desc,"inputSchema":{"type":"object","properties":props,"required":required,"additionalProperties":false}});
    let id = json!({"type":"integer","minimum":1});
    let text = json!({"type":"string","minLength":1});
    let submit = json!({"prompt":text,"request_id":text,"channel_id":text,"model":text,"expert_id":text,"skill_ids":{"type":"array","items":text},"connector_ids":{"type":"array","items":text},"library_item_ids":{"type":"array","items":text}});
    let mut next = submit.clone();
    next["task_id"] = id.clone();
    vec![
        tool("pair","确认授予本助理研伴全部业务功能权限。仅在用户明确同意后输入研伴界面单独显示的 8 位配对码与助理名称，并把 confirm 设为 true；远程 MCP 连接（如 ChatGPT 连接器）已通过专属远程地址连接，无需填写 relay，本地 stdio 接入时把接入指令里的连接地址填到 relay 参数。研伴界面点「允许」后生效。",json!({"code":text,"assistant":{"type":"string","maxLength":48},"confirm":{"type":"boolean","const":true},"port":{"type":"integer"},"relay":text}),vec!["code","assistant","confirm"]),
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
fn vault() -> Result<vault::FileVault> {
    let profile = std::env::var("YANBAN_MCP_PROFILE").unwrap_or_else(|_| "default".into());
    if profile.is_empty()
        || profile.len() > 60
        || !profile
            .bytes()
            .all(|c| c.is_ascii_alphanumeric() || c == b'-' || c == b'_')
    {
        return Err("助理配置名称无效".into());
    }
    let base = std::env::var_os("YANBAN_MCP_HOME")
        .map(PathBuf::from)
        .or_else(|| {
            std::env::var_os(if cfg!(windows) {
                "LOCALAPPDATA"
            } else {
                "HOME"
            })
            .map(|v| PathBuf::from(v).join(".yanban-mcp"))
        })
        .ok_or("用户目录不可用")?;
    Ok(vault::FileVault(
        base.join(format!("assistant-{profile}.v1")),
    ))
}
async fn call(vault: &dyn Vault, name: &str, mut args: Value) -> Result<Value> {
    if !args.is_object() {
        return Err("工具参数必须是对象".into());
    }
    if name == "pair" {
        if args["confirm"] != true {
            return Err("必须先确认研伴全功能访问授权".into());
        }
        let mut link = parse_invite(&args)?;
        let response = exchange(
            &link,
            name,
            json!({"assistant":args["assistant"],"confirm":true}),
        )
        .await?;
        link.key = serde_json::from_value(response["key"].clone()).map_err(|_| "无效绑定")?;
        vault.write(&serde_json::to_vec(&link).map_err(|_| "保存绑定失败")?)?;
        let live = exchange(&link, "status", json!({})).await?;
        return Ok(json!({"paired":true,"assistant":response["assistant"],"status":live}));
    }
    if !tools().iter().any(|v| v["name"] == name) {
        return Err("未知工具".into());
    }
    let link: Link = serde_json::from_slice(&vault.read()?.ok_or("尚未配对，请先使用 pair")?)
        .map_err(|_| "请重新配对")?;
    if name == "wait_complete" && args["timeout_ms"].is_null() {
        args["timeout_ms"] = json!(30000);
    }
    exchange(&link, name, args).await
}
fn error(id: Value, code: i32, message: &str) -> Value {
    json!({"jsonrpc":"2.0","id":id,"error":{"code":code,"message":message}})
}
async fn rpc(vault: &dyn Vault, v: Value, init: &mut bool) -> Option<Value> {
    let id = v["id"].clone();
    let method = v["method"].as_str().unwrap_or_default();
    if v["jsonrpc"] != "2.0" || method.is_empty() {
        return Some(error(id, -32600, "Invalid Request"));
    }
    if v.get("id").is_none() {
        return None;
    }
    let p = &v["params"];
    let result = match method {
        "initialize" => {
            *init = true;
            let version = match p["protocolVersion"].as_str() {
                Some(x @ ("2024-11-05" | "2025-03-26" | "2025-06-18" | "2025-11-25")) => x,
                _ => "2025-11-25",
            };
            json!({"protocolVersion":version,"capabilities":{"tools":{"listChanged":false}},"serverInfo":{"name":"yanban-assistant","version":crate::VERSION}})
        }
        "ping" => json!({}),
        _ if !*init => return Some(error(id, -32600, "Initialize first")),
        "tools/list" => json!({"tools":tools()}),
        "tools/call" => {
            let name = p["name"].as_str().unwrap_or_default();
            let args = p.get("arguments").cloned().unwrap_or(json!({}));
            match call(vault, name, args).await {
                Ok(r) => json!({"content":[{"type":"text","text":r.to_string()}],"isError":false}),
                Err(e) => json!({"content":[{"type":"text","text":e}],"isError":true}),
            }
        }
        _ => return Some(error(id, -32601, "Method not found")),
    };
    Some(json!({"jsonrpc":"2.0","id":id,"result":result}))
}
pub fn stdio() -> Result<()> {
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|_| "MCP 启动失败")?;
    let vault = vault()?;
    let mut init = false;
    let mut input = std::io::stdin().lock();
    let mut output = std::io::stdout().lock();
    loop {
        let mut line = Vec::new();
        let n = input
            .by_ref()
            .take(16777217)
            .read_until(10, &mut line)
            .map_err(|_| "MCP 输入失败")?;
        if n == 0 {
            return Ok(());
        }
        if n > 16777216 {
            return Err("MCP 消息过大".into());
        }
        let r = match serde_json::from_slice(&line) {
            Ok(v) => rt.block_on(rpc(&vault, v, &mut init)),
            Err(_) => Some(error(Value::Null, -32700, "Parse error")),
        };
        if let Some(r) = r {
            writeln!(output, "{r}")
                .and_then(|_| output.flush())
                .map_err(|_| "MCP 输出失败")?;
        }
    }
}
