//! Bounded MCP JSON-RPC client and original built-in filesystem server.
use crate::connectors::{self, Config, Tool, PROTOCOL};
use serde_json::{json, Value};
use std::{
    io::Read,
    path::{Component, Path, PathBuf},
    time::Duration,
};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
const LIMIT: usize = 1024 * 1024;
pub enum Client {
    Stdio {
        child: tokio::process::Child,
        input: tokio::process::ChildStdin,
        output: BufReader<tokio::process::ChildStdout>,
        seq: u64,
    },
    Http {
        client: reqwest::Client,
        url: String,
        token: Option<String>,
        session: Option<String>,
        seq: u64,
    },
}
impl Client {
    pub async fn connect(
        c: &Config,
        env: &[(String, String)],
        token: Option<String>,
    ) -> Result<(Self, Vec<Tool>), String> {
        let mut this = if c.transport == "stdio" {
            #[cfg(target_os = "android")]
            {
                return Err("Android 不支持任意 stdio 子进程；请使用 HTTP MCP".into());
            }
            #[cfg(not(target_os = "android"))]
            {
                let mut cmd = tokio::process::Command::new(&c.command);
                cmd.args(&c.args).env_clear();
                for k in [
                    "PATH",
                    "SystemRoot",
                    "WINDIR",
                    "TEMP",
                    "TMP",
                    "HOME",
                    "USERPROFILE",
                ] {
                    if let Some(v) = std::env::var_os(k) {
                        cmd.env(k, v);
                    }
                }
                for (k, v) in env {
                    cmd.env(k, v);
                }
                cmd.stdin(std::process::Stdio::piped())
                    .stdout(std::process::Stdio::piped())
                    .stderr(std::process::Stdio::null())
                    .kill_on_drop(true);
                #[cfg(windows)]
                {
                    cmd.creation_flags(0x08000000);
                }
                let mut child = cmd
                    .spawn()
                    .map_err(|_| "无法启动 MCP 命令；检查路径和执行权限")?;
                let input = child.stdin.take().ok_or("MCP stdin 不可用")?;
                let output = BufReader::new(child.stdout.take().ok_or("MCP stdout 不可用")?);
                Self::Stdio {
                    child,
                    input,
                    output,
                    seq: 0,
                }
            }
        } else {
            Self::Http {
                client: if crate::magpie::is_loopback_url(&c.url) {
                    reqwest::Client::builder().no_proxy()
                } else {
                    crate::productivity::network(reqwest::Client::builder())
                }
                    .redirect(reqwest::redirect::Policy::none())
                    .timeout(Duration::from_millis(c.timeout_ms))
                    .build()
                    .map_err(|_| "HTTP 客户端创建失败")?,
                url: c.url.clone(),
                token,
                session: None,
                seq: 0,
            }
        };
        let init=this.request("initialize",json!({"protocolVersion":PROTOCOL,"capabilities":{},"clientInfo":{"name":"yanban","version":crate::VERSION}})).await?;
        if ![PROTOCOL, "2025-06-18", "2025-03-26"]
            .contains(&init["protocolVersion"].as_str().unwrap_or(""))
        {
            return Err("MCP 协议版本不兼容".into());
        }
        this.notify("notifications/initialized").await?;
        let mut tools = vec![];
        let mut cursor = None;
        for _ in 0..8 {
            let p = cursor
                .as_ref()
                .map(|c: &String| json!({"cursor":c}))
                .unwrap_or(json!({}));
            let list = this.request("tools/list", p).await?;
            let page: Vec<Tool> = serde_json::from_value(list["tools"].clone())
                .map_err(|_| "MCP 工具清单格式无效")?;
            tools.extend(page);
            if tools.len() > 128 {
                return Err("MCP 工具超过128个".into());
            }
            cursor = list["nextCursor"].as_str().map(str::to_owned);
            if cursor.is_none() {
                validate_tools(&tools)?;
                return Ok((this, tools));
            }
        }
        Err("MCP 工具分页超过8页".into())
    }
    pub async fn request(&mut self, method: &str, params: Value) -> Result<Value, String> {
        let seq = match self {
            Self::Stdio { seq, .. } | Self::Http { seq, .. } => seq,
        };
        *seq += 1;
        let id = *seq;
        let message = json!({"jsonrpc":"2.0","id":id,"method":method,"params":params});
        let result = match self {
            Self::Stdio { input, output, .. } => {
                input
                    .write_all(format!("{message}\n").as_bytes())
                    .await
                    .map_err(|_| "MCP 写入失败")?;
                input.flush().await.map_err(|_| "MCP 刷新失败")?;
                loop {
                    let bytes = read_line(output).await?;
                    let v: Value =
                        serde_json::from_slice(&bytes).map_err(|_| "MCP 返回非 JSON 消息")?;
                    if v.get("id") == Some(&json!(id)) {
                        break v;
                    }
                    if v.get("method").is_none() {
                        return Err("MCP 响应 ID 不匹配".into());
                    }
                }
            }
            Self::Http {
                client,
                url,
                token,
                session,
                ..
            } => http(client, url, token.as_deref(), session, message, Some(id)).await?,
        };
        rpc_result(result, id)
    }
    async fn notify(&mut self, method: &str) -> Result<(), String> {
        let msg = json!({"jsonrpc":"2.0","method":method});
        match self {
            Self::Stdio { input, .. } => {
                input
                    .write_all(format!("{msg}\n").as_bytes())
                    .await
                    .map_err(|_| "MCP 通知写入失败")?;
                input.flush().await.map_err(|_| "MCP 通知刷新失败")?;
            }
            Self::Http {
                client,
                url,
                token,
                session,
                ..
            } => {
                http(client, url, token.as_deref(), session, msg, None).await?;
            }
        }
        Ok(())
    }
}
async fn read_line(reader: &mut BufReader<tokio::process::ChildStdout>) -> Result<Vec<u8>, String> {
    let mut out = vec![];
    loop {
        let buf = reader.fill_buf().await.map_err(|_| "MCP 读取失败")?;
        if buf.is_empty() {
            return Err("MCP 子进程提前退出".into());
        }
        let end = buf.iter().position(|b| *b == b'\n').map(|n| n + 1);
        let n = end.unwrap_or(buf.len());
        if out.len() + n > LIMIT {
            return Err("MCP 单条消息超过1MiB".into());
        }
        out.extend_from_slice(&buf[..n]);
        reader.consume(n);
        if end.is_some() {
            return Ok(out);
        }
    }
}
async fn http(
    client: &reqwest::Client,
    url: &str,
    token: Option<&str>,
    session: &mut Option<String>,
    msg: Value,
    id: Option<u64>,
) -> Result<Value, String> {
    let mut req = client
        .post(url)
        .header("accept", "application/json, text/event-stream")
        .header("MCP-Protocol-Version", PROTOCOL)
        .json(&msg);
    if let Some(t) = token {
        req = req.bearer_auth(t);
    }
    if let Some(s) = session.as_ref() {
        req = req.header("Mcp-Session-Id", s);
    }
    let mut resp = req.send().await.map_err(|e| {
        if e.is_timeout() {
            "MCP HTTP 超时"
        } else {
            "MCP HTTP 连接失败"
        }
    })?;
    if !resp.status().is_success() {
        return Err(format!(
            "MCP HTTP {}（响应正文已隐藏）",
            resp.status().as_u16()
        ));
    }
    if let Some(s) = resp
        .headers()
        .get("Mcp-Session-Id")
        .and_then(|s| s.to_str().ok())
    {
        if s.len() > 512 {
            return Err("MCP 会话标识过长".into());
        }
        *session = Some(s.into());
    }
    if id.is_none() {
        return Ok(Value::Null);
    }
    let sse = resp
        .headers()
        .get("content-type")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|s| s.starts_with("text/event-stream"));
    let mut bytes = vec![];
    while let Some(chunk) = resp.chunk().await.map_err(|_| "MCP 响应读取失败")? {
        if bytes.len() + chunk.len() > LIMIT {
            return Err("MCP 响应超过1MiB".into());
        }
        bytes.extend_from_slice(&chunk);
        if sse {
            if let Ok(t) = std::str::from_utf8(&bytes) {
                for block in t.replace("\r\n", "\n").split("\n\n") {
                    let data = block
                        .lines()
                        .filter_map(|l| l.strip_prefix("data:"))
                        .map(str::trim_start)
                        .collect::<Vec<_>>()
                        .join("\n");
                    if let Ok(v) = serde_json::from_str::<Value>(&data) {
                        if v.get("id") == Some(&json!(id.unwrap())) {
                            return Ok(v);
                        }
                    }
                }
            }
        }
    }
    serde_json::from_slice(&bytes).map_err(|_| "MCP 响应不是有效 JSON/SSE".into())
}
pub fn rpc_result(v: Value, id: u64) -> Result<Value, String> {
    if v["jsonrpc"] != "2.0" || v.get("id") != Some(&json!(id)) {
        return Err("MCP 响应版本或 ID 不匹配".into());
    }
    if v.get("error").is_some() {
        return Err(format!(
            "MCP 协议错误 {}（服务端正文隐藏）",
            v["error"]["code"]
        ));
    }
    v.get("result").cloned().ok_or("MCP 缺少 result".into())
}
pub fn validate_tools(tools: &[Tool]) -> Result<(), String> {
    let mut seen = std::collections::BTreeSet::new();
    for t in tools {
        if !connectors::valid_id(&t.name)
            || !seen.insert(&t.name)
            || t.description.len() > 4096
            || t.input_schema["type"] != "object"
            || t.input_schema.to_string().len() > 32768
        {
            return Err("MCP 工具名称、schema、描述或重复项无效".into());
        }
    }
    Ok(())
}
pub fn safe_path(root: &Path, path: &str, create: bool) -> Result<PathBuf, String> {
    if path.len() > 4096 || path.contains([':', '\0']) || path.starts_with(['/', '\\']) {
        return Err("路径必须在工作文件夹内，使用相对路径".into());
    }
    let rel = Path::new(path);
    if rel
        .components()
        .any(|c| !matches!(c, Component::Normal(_) | Component::CurDir))
    {
        return Err("拒绝路径越界".into());
    }
    for part in rel.components() {
        if matches!(part, Component::CurDir) {
            continue;
        }
        let n = part.as_os_str().to_string_lossy().to_lowercase();
        if n.starts_with('.') && !matches!(part, Component::CurDir)
            || n.trim_end_matches([' ', '.']) != n
            || ["config.toml", "auth.json", "credentials.json"].contains(&n.as_str())
            || n.ends_with(".pem")
            || n.ends_with(".key")
            || n.contains("secret")
            || n.contains("credential")
        {
            return Err("拒绝访问敏感或隐藏路径".into());
        }
    }
    let root = root.canonicalize().map_err(|_| "工作文件夹不可用")?;
    let p = root.join(rel);
    let target = if create && !p.exists() {
        p.parent()
            .ok_or("无效目标")?
            .canonicalize()
            .map_err(|_| "父目录不可用")?
            .join(p.file_name().ok_or("缺少文件名")?)
    } else {
        p.canonicalize().map_err(|_| "文件或目录不存在")?
    };
    if !target.starts_with(&root) {
        return Err("链接指向工作文件夹外，已拒绝".into());
    }
    let mut check = root.clone();
    for c in rel.components() {
        check.push(c);
        if let Ok(m) = std::fs::symlink_metadata(&check) {
            #[cfg(windows)]
            {
                use std::os::windows::fs::MetadataExt;
                if m.file_attributes() & 0x400 != 0 {
                    return Err("拒绝重解析点/链接".into());
                }
            }
            if m.file_type().is_symlink() {
                return Err("拒绝符号链接".into());
            }
        }
    }
    Ok(target)
}
const COMMAND_TIMEOUT: Duration = Duration::from_secs(10);
const COMMAND_OUTPUT_LIMIT: usize = 64 * 1024;

fn validate_command(command: &str) -> Result<(), String> {
    if command.trim().is_empty() {
        return Err("command 不能为空".into());
    }
    if command.len() > 8192 {
        return Err("command 超过 8KiB 上限".into());
    }
    if command.contains('\0') {
        return Err("command 不能包含 NUL 字符".into());
    }
    Ok(())
}

fn command_dir(root: &Path, cwd: Option<&str>) -> Result<PathBuf, String> {
    let dir = safe_path(root, cwd.filter(|value| !value.trim().is_empty()).unwrap_or("."), false)?;
    if !dir.is_dir() {
        return Err("命令工作目录不是文件夹".into());
    }
    Ok(dir)
}

fn command_payload(exit_code: Option<i32>, stdout: &[u8], stderr: &[u8], cwd: &Path) -> Value {
    let out_truncated = stdout.len() > COMMAND_OUTPUT_LIMIT;
    let err_truncated = stderr.len() > COMMAND_OUTPUT_LIMIT;
    let stdout_text = String::from_utf8_lossy(&stdout[..stdout.len().min(COMMAND_OUTPUT_LIMIT)]).to_string();
    let stderr_text = String::from_utf8_lossy(&stderr[..stderr.len().min(COMMAND_OUTPUT_LIMIT)]).to_string();
    json!({"content":[{"type":"text","text":json!({
        "exit_code": exit_code,
        "stdout": stdout_text,
        "stderr": stderr_text,
        "truncated": out_truncated || err_truncated,
        "cwd": cwd.to_string_lossy()
    }).to_string()}],"isError":false})
}

/// Synchronous command runner used by the built-in `--mcp-filesystem` server.
pub fn local_run_command(root: &Path, command: &str, cwd: Option<&str>) -> Result<Value, String> {
    validate_command(command)?;
    let dir = command_dir(root, cwd)?;
    let mut cmd = if cfg!(windows) {
        let mut cmd = std::process::Command::new("cmd.exe");
        cmd.args(["/D", "/S", "/C", command]);
        cmd
    } else {
        let mut cmd = std::process::Command::new("sh");
        cmd.args(["-c", command]);
        cmd
    };
    cmd.current_dir(&dir)
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x08000000);
    }
    let mut child = cmd.spawn().map_err(|_| "命令启动失败")?;
    let stdout_handle = child.stdout.take();
    let stderr_handle = child.stderr.take();
    let out_thread = std::thread::spawn(move || {
        let mut buf = Vec::new();
        if let Some(reader) = stdout_handle {
            let _ = reader.take((COMMAND_OUTPUT_LIMIT + 1) as u64).read_to_end(&mut buf);
        }
        buf
    });
    let err_thread = std::thread::spawn(move || {
        let mut buf = Vec::new();
        if let Some(reader) = stderr_handle {
            let _ = reader.take((COMMAND_OUTPUT_LIMIT + 1) as u64).read_to_end(&mut buf);
        }
        buf
    });
    let started = std::time::Instant::now();
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {
                if started.elapsed() > COMMAND_TIMEOUT {
                    let _ = child.kill();
                    let _ = child.wait();
                    let _ = out_thread.join();
                    let _ = err_thread.join();
                    return Err("命令执行超过10秒，已终止".into());
                }
                std::thread::sleep(Duration::from_millis(20));
            }
            Err(_) => {
                let _ = child.kill();
                let _ = out_thread.join();
                let _ = err_thread.join();
                return Err("命令执行状态不可用".into());
            }
        }
    };
    let stdout = out_thread.join().unwrap_or_default();
    let stderr = err_thread.join().unwrap_or_default();
    Ok(command_payload(status.code(), &stdout, &stderr, &dir))
}

/// Async command runner with drop-kill semantics so stopping a task also stops
/// the child process instead of leaving it behind.
pub async fn run_command_async(root: &Path, command: &str, cwd: Option<&str>) -> Result<Value, String> {
    validate_command(command)?;
    let dir = command_dir(root, cwd)?;
    let mut cmd = if cfg!(windows) {
        let mut cmd = tokio::process::Command::new("cmd.exe");
        cmd.args(["/D", "/S", "/C", command]);
        cmd
    } else {
        let mut cmd = tokio::process::Command::new("sh");
        cmd.args(["-c", command]);
        cmd
    };
    cmd.current_dir(&dir)
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped())
        .kill_on_drop(true);
    #[cfg(windows)]
    {
        cmd.creation_flags(0x08000000);
    }
    let mut child = cmd.spawn().map_err(|_| "命令启动失败")?;
    let stdout = child.stdout.take().ok_or("命令 stdout 不可用")?;
    let stderr = child.stderr.take().ok_or("命令 stderr 不可用")?;
    let combined = async {
        let read_out = async {
            let mut buf = Vec::new();
            stdout.take((COMMAND_OUTPUT_LIMIT + 1) as u64).read_to_end(&mut buf).await.map(|_| buf)
        };
        let read_err = async {
            let mut buf = Vec::new();
            stderr.take((COMMAND_OUTPUT_LIMIT + 1) as u64).read_to_end(&mut buf).await.map(|_| buf)
        };
        let (out, err, status) = tokio::join!(read_out, read_err, child.wait());
        Ok::<_, String>((out.map_err(|_| "读取命令输出失败")?, err.map_err(|_| "读取命令输出失败")?, status.map_err(|_| "命令等待失败")?))
    };
    let (stdout, stderr, status) = tokio::time::timeout(COMMAND_TIMEOUT, combined)
        .await
        .map_err(|_| "命令执行超过10秒，已终止".to_string())??;
    Ok(command_payload(status.code(), &stdout, &stderr, &dir))
}

pub fn local_call(root: &Path, name: &str, args: &Value) -> Result<Value, String> {
    if name == "run_command" {
        let command = args["command"].as_str().ok_or("command 必须是字符串")?;
        let cwd = args["cwd"].as_str();
        return local_run_command(root, command, cwd);
    }
    let path = args["path"].as_str().ok_or("path 必须是字符串")?;
    let p = safe_path(root, path, name == "write_file")?;
    let data = match name {
        "list_directory" => {
            let mut entries = vec![];
            for e in std::fs::read_dir(p).map_err(|_| "目录不可读")?.take(201) {
                let e = e.map_err(|_| "目录项不可读")?;
                let n = e.file_name().to_string_lossy().to_string();
                if safe_path(
                    root,
                    &if path == "." {
                        n.clone()
                    } else {
                        format!("{path}/{n}")
                    },
                    false,
                )
                .is_err()
                {
                    continue;
                }
                let m = e.metadata().map_err(|_| "目录项信息不可读")?;
                entries.push(json!({"name":n,"directory":m.is_dir(),"bytes":m.len()}));
            }
            entries.sort_by_key(|e| e["name"].as_str().unwrap_or("").to_string());
            json!({"entries":entries.iter().take(200).collect::<Vec<_>>(),"truncated":entries.len()>200})
        }
        "read_file" => {
            use std::io::Read;
            let mut b = vec![];
            std::fs::File::open(p)
                .map_err(|_| "文件不可读")?
                .take(131073)
                .read_to_end(&mut b)
                .map_err(|_| "读取文件失败")?;
            if b.len() > 131072 {
                return Err("文件超过128KiB".into());
            }
            json!({"path":path,"text":std::str::from_utf8(&b).map_err(|_|"仅支持UTF-8文本")?})
        }
        "write_file" => {
            let text = args["content"].as_str().ok_or("content 必须是字符串")?;
            if text.len() > 131072 {
                return Err("写入超过128KiB".into());
            }
            std::fs::write(p, text).map_err(|_| "写入失败")?;
            json!({"path":path,"bytes":text.len()})
        }
        "delete_file" => {
            std::fs::remove_file(p).map_err(|_| "删除失败（仅允许文件）")?;
            json!({"path":path,"deleted":true})
        }
        _ => return Err("未知本地工具".into()),
    };
    Ok(json!({"content":[{"type":"text","text":data.to_string()}],"isError":false}))
}
pub fn local_rpc(root: &Path, msg: &Value) -> Option<Value> {
    let id = msg.get("id")?.clone();
    let result = match msg["method"].as_str().unwrap_or("") {
        "initialize" => Ok(
            json!({"protocolVersion":PROTOCOL,"capabilities":{"tools":{}},"serverInfo":{"name":"yanban-filesystem","version":crate::VERSION}}),
        ),
        "tools/list" => Ok(json!({"tools":connectors::local_tools()})),
        "tools/call" => local_call(
            root,
            msg["params"]["name"].as_str().unwrap_or(""),
            &msg["params"]["arguments"],
        ),
        _ => Err("不支持的MCP方法".into()),
    };
    Some(match result {
        Ok(v) => json!({"jsonrpc":"2.0","id":id,"result":v}),
        Err(e) => {
            json!({"jsonrpc":"2.0","id":id,"result":{"content":[{"type":"text","text":e}],"isError":true}})
        }
    })
}
pub fn serve_filesystem(root: &Path) -> Result<(), String> {
    use std::io::{BufRead, Write};
    let mut input = std::io::stdin().lock();
    loop {
        let mut b = vec![];
        let n = input
            .by_ref()
            .take((LIMIT + 1) as u64)
            .read_until(b'\n', &mut b)
            .map_err(|_| "stdin")?;
        if n == 0 {
            return Ok(());
        }
        if n > LIMIT {
            return Err("message limit".into());
        }
        let v: Value = serde_json::from_slice(&b).map_err(|_| "json")?;
        if let Some(out) = local_rpc(root, &v) {
            let mut stdout = std::io::stdout().lock();
            writeln!(stdout, "{out}").map_err(|_| "stdout")?;
            stdout.flush().map_err(|_| "flush")?;
        }
    }
}
fn github_route(name: &str, args: &Value) -> Result<String, String> {
    let segment = |k: &str| -> Result<&str, String> {
        let s = args[k].as_str().ok_or("owner/repo 必须是字符串")?;
        if s.is_empty()
            || s.len() > 100
            || s == "."
            || s == ".."
            || !s
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"-_.".contains(&b))
        {
            return Err("GitHub 仓库名无效".into());
        }
        Ok(s)
    };
    let owner = segment("owner")?;
    let repo = segment("repo")?;
    let base = format!("repos/{owner}/{repo}");
    let n = || {
        args["number"]
            .as_u64()
            .filter(|n| *n > 0)
            .ok_or("number 必须是正整数".to_string())
    };
    let route = match name {
        "get_repository" => base,
        "list_issues" => format!("{base}/issues?per_page=10&state=open"),
        "get_issue" => format!("{base}/issues/{}", n()?),
        "list_pull_requests" => format!("{base}/pulls?per_page=10&state=open"),
        "get_pull_request" => format!("{base}/pulls/{}", n()?),
        "list_branches" => {
            let per_page=args["per_page"].as_u64().filter(|n|*n>0).unwrap_or(100).min(100);
            let page=args["page"].as_u64().filter(|n|*n>0).unwrap_or(1).min(10_000);
            format!("{base}/branches?per_page={per_page}&page={page}")
        }
        _ => return Err("GitHub 仅允许仓库/Issue/PR只读工具".into()),
    };
    Ok(route)
}
pub async fn github_call(name: &str, args: &Value, token: Option<&str>) -> Result<Value, String> {
    let route=github_route(name,args)?;
    let body = github_get(&route, token).await?;
    let project = |v: &Value| {
        let mut out = serde_json::Map::new();
        for k in [
            "full_name",
            "name",
            "description",
            "html_url",
            "private",
            "number",
            "title",
            "state",
            "body",
            "updated_at",
            "default_branch",
            "protected",
        ] {
            if let Some(val) = v.get(k) {
                let mut val = val.clone();
                if let Some(s) = val.as_str() {
                    val = s.chars().take(6000).collect::<String>().into();
                }
                out.insert(k.into(), val);
            }
        }
        Value::Object(out)
    };
    let data = if name == "list_branches" {
        Value::Array(body.as_array().map(|items|items.iter().map(|v|json!({"name":v["name"],"protected":v["protected"],"sha":v["commit"]["sha"]})).collect()).unwrap_or_default())
    } else if let Some(items) = body.as_array() {
        Value::Array(items.iter().map(project).collect())
    } else {
        project(&body)
    };
    Ok(json!({"content":[{"type":"text","text":data.to_string()}],"isError":false}))
}
pub async fn github_get(route: &str, token: Option<&str>) -> Result<Value, String> {
    let client = crate::productivity::network(reqwest::Client::builder())
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(15))
        .build()
        .map_err(|_| "GitHub客户端失败")?;
    let mut r = client
        .get(format!("https://api.github.com/{route}"))
        .header("user-agent", "yanban/1.0")
        .header("accept", "application/vnd.github+json")
        .header("X-GitHub-Api-Version", "2022-11-28");
    if let Some(t) = token {
        r = r.bearer_auth(t);
    }
    let mut resp = r.send().await.map_err(|e| {
        if e.is_timeout() {
            "GitHub超时"
        } else {
            "GitHub网络失败"
        }
    })?;
    if !resp.status().is_success() {
        return Err(github_error(resp.status().as_u16(),resp.headers(),token.is_some()));
    }
    let mut b = vec![];
    while let Some(c) = resp.chunk().await.map_err(|_| "GitHub读取失败")? {
        if b.len() + c.len() > LIMIT {
            return Err("GitHub响应超限".into());
        }
        b.extend_from_slice(&c);
    }
    serde_json::from_slice(&b).map_err(|_| "GitHub JSON无效".into())
}
pub fn github_error(status:u16,headers:&reqwest::header::HeaderMap,authenticated:bool)->String{
    let header=|name:&str|headers.get(name).and_then(|v|v.to_str().ok()).unwrap_or("").to_string();
    let remaining=header("x-ratelimit-remaining");let reset=header("x-ratelimit-reset");let retry=header("retry-after");
    if (status==403||status==429)&&(remaining=="0"||status==429||!retry.is_empty()){
        let reset=reset.parse::<i64>().ok().and_then(|s|chrono::DateTime::from_timestamp(s,0)).map(|d|d.format("%Y-%m-%d %H:%M:%S UTC").to_string()).unwrap_or_else(||"来源未报告重置时间".into());
        format!("GitHub {}限流（HTTP {status}，剩余{}）；重置：{reset}{}。请等待重置后测试连接，或打开 GitHub → 管理 → 修改配置，以系统安全存储保存只读细粒度Token/填写安全引用，再测试。凭据不会回显。",if authenticated{"授权请求"}else{"匿名"},if remaining.is_empty(){"未知"}else{&remaining},if retry.is_empty(){String::new()}else{format!("；建议等待{retry}秒")})
    }else if status==401||status==403{format!("GitHub HTTP {status}：授权失效或权限不足。打开管理 → 重新授权，检查仓库只读权限后测试连接（正文隐藏）。")}
    else{format!("GitHub HTTP {status}；检查网络、仓库名称及访问权限（正文隐藏）。")}
}
async fn git_output(root: &Path, args: &[&str]) -> Result<String, String> {
    use std::process::Stdio;
    use tokio::io::AsyncReadExt;
    let mut command = tokio::process::Command::new("git");
    command
        .current_dir(root)
        .env_remove("GIT_DIR")
        .env_remove("GIT_WORK_TREE")
        .env_remove("GIT_INDEX_FILE")
        .env("GIT_TERMINAL_PROMPT", "0")
        .args(["--no-optional-locks", "-c", "core.fsmonitor=false"])
        .args(args)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .kill_on_drop(true);
    #[cfg(windows)]
    command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    tokio::time::timeout(Duration::from_secs(5), async {
        let mut child = command.spawn().map_err(|_| "Git 命令不可用，请检查本机 Git 安装")?;
        let mut bytes = Vec::new();
        let stdout = child.stdout.take().ok_or("Git 输出不可用")?;
        const MAX: u64 = 64 * 1024;
        stdout.take(MAX + 1).read_to_end(&mut bytes).await.map_err(|_| "读取 Git 输出失败")?;
        if bytes.len() > MAX as usize {
            return Err("Git 输出超过 64 KiB".into());
        }
        if !child.wait().await.map_err(|_| "Git 命令执行失败")?.success() {
            return Err("Git 只读命令失败，请检查所选目录是否为可访问的 Git 工作树".into());
        }
        String::from_utf8(bytes).map_err(|_| "Git 输出编码无效".into())
    })
    .await
    .map_err(|_| "Git 命令超时")?
}

// Re-check the chosen root on each call so Git cannot fall back to a parent repository.
async fn git_root(path: &Path) -> Result<PathBuf, String> {
    let root = path.canonicalize().map_err(|_| "Git 工作树路径不可用")?;
    let actual = git_output(&root, &["rev-parse", "--show-toplevel"]).await?;
    let canonical = Path::new(actual.trim_end_matches(['\r', '\n']))
        .canonicalize().map_err(|_| "Git 工作树根目录不可用")?;
    if canonical != root {
        return Err("请选择 Git 工作树根目录，不能选择子目录".into());
    }
    Ok(root)
}

pub async fn git_probe(root: &Path) -> Result<String, String> {
    let root = git_root(root).await?;
    let branches = git_output(&root, &["for-each-ref", "--format=%(refname)", "refs/heads/"]).await?;
    Ok(format!("Git 工作树已探测，本地分支 {} 个，读操作已就绪", branches.lines().count()))
}

pub async fn git_call(root: &Path, name: &str, args: &Value) -> Result<Value, String> {
    let root = git_root(root).await?;
    let text = match name {
        "list_branches" => {
            let mut cmd = vec!["for-each-ref", "--count=200", "--format=%(refname:strip=2)", "refs/heads/"];
            if args["include_remote"].as_bool().unwrap_or(true) {
                cmd.push("refs/remotes/");
            }
            let names = git_output(&root, &cmd).await?;
            format!("本机只读分支列表（最多200个）\n{}", names.trim_end())
        }
        "current_branch" => {
            let branch = git_output(&root, &["branch", "--show-current"]).await?;
            if branch.trim().is_empty() { "HEAD 已分离".into() } else { branch.trim_end().into() }
        }
        "repository_status" => git_output(&root, &["status", "--porcelain=v1", "--branch"]).await?,
        _ => return Err("Git 仅允许目录中声明的只读工具".into()),
    };
    Ok(json!({"content":[{"type":"text","text":text.chars().take(8192).collect::<String>()}],"isError":false}))
}
#[cfg(test)]
mod github_branch_tests {
    use super::*;
    #[test]
    fn branch_listing_is_bounded_and_paginated() {
        let args=json!({"owner":"rust-lang","repo":"rust"});
        assert_eq!(github_route("list_branches",&args).unwrap(),"repos/rust-lang/rust/branches?per_page=100&page=1");
        let args=json!({"owner":"rust-lang","repo":"rust","per_page":1000,"page":2});
        assert_eq!(github_route("list_branches",&args).unwrap(),"repos/rust-lang/rust/branches?per_page=100&page=2");
        let tools=crate::connectors::github_tools();
        let branches=tools.iter().find(|t|t.name=="list_branches").unwrap();
        assert_eq!(branches.input_schema["properties"]["per_page"]["maximum"],100);
        assert_eq!(branches.annotations["readOnlyHint"],true);
    }
}
