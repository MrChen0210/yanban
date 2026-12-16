//! 中继 / 云端点连通性自检（第 9 项·微信前置）。
//!
//! 仅做「连通性」核查，**不生成配对码、不保存任何凭据、不部署、不伪造应用层连通**：
//! - `host:port`（原始 TCP 中继）：TCP 连接 + `YBP1` 握手，期望收到 `READY(0x01)`，判定中继在线可用。
//! - `https://…`：真 TLS + HTTP 请求，报状态码与耗时（验证端点证书与服务可达）。
//! - `wss://…`：仅 TCP:443 可达性检查，并如实说明 WSS 应用层（WebSocket 升级）需部署后由 Dot 侧验证。
//!
//! 用法：
//!   cargo run -p yanban-core --example relay_probe -- 127.0.0.1:3473
//!   cargo run -p yanban-core --example relay_probe -- https://example.com/health
//!   cargo run -p yanban-core --example relay_probe -- wss://relay.example.com/couple
//!
//! 退出码：0=可达；1=参数错误；2=不可达/失败。

use std::time::Instant;
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::TcpStream,
    time::{timeout, Duration},
};

const CONNECT_TIMEOUT: Duration = Duration::from_secs(8);

fn main() {
    let target = match std::env::args().nth(1) {
        Some(t) if !t.trim().is_empty() => t.trim().to_string(),
        _ => {
            eprintln!("用法: relay_probe <host:port | https://… | wss://…>");
            std::process::exit(1);
        }
    };
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("无法创建异步运行时");
    let outcome = rt.block_on(run(&target));
    match outcome {
        Ok(msg) => println!("可达：{msg}"),
        Err(msg) => {
            eprintln!("不可达：{msg}");
            std::process::exit(2);
        }
    }
}

async fn run(target: &str) -> Result<String, String> {
    if let Some(rest) = target.strip_prefix("wss://") {
        return probe_wss(rest).await;
    }
    if let Some(rest) = target.strip_prefix("https://") {
        return probe_https(rest, "https").await;
    }
    if let Some(rest) = target.strip_prefix("http://") {
        return probe_https(rest, "http").await;
    }
    probe_raw_relay(target).await
}

/// 原始 TCP 中继：完成一次 host 侧握手，中继应立刻回 `READY(0x01)`。
async fn probe_raw_relay(addr: &str) -> Result<String, String> {
    let start = Instant::now();
    let mut socket = timeout(CONNECT_TIMEOUT, TcpStream::connect(addr))
        .await
        .map_err(|_| format!("TCP 连接超时：{addr}"))?
        .map_err(|e| format!("无法连接 {addr}：{e}"))?;
    socket.set_nodelay(true).ok();
    // YBP1 探针头：4 字节魔数 + hosting=1 + 16 字节随机路由 tag（与 pairing/relay.rs 一致）。
    let tag = yanban_core::crypto::random_bytes(16)?;
    let mut header = [0u8; 21];
    header[..4].copy_from_slice(b"YBP1");
    header[4] = 1;
    header[5..].copy_from_slice(&tag);
    timeout(CONNECT_TIMEOUT, socket.write_all(&header))
        .await
        .map_err(|_| "发送 YBP1 握手超时".to_string())?
        .map_err(|e| format!("发送握手失败：{e}"))?;
    let mut reply = [0u8; 1];
    timeout(CONNECT_TIMEOUT, socket.read_exact(&mut reply))
        .await
        .map_err(|_| "等待中继响应超时（端口可连但非 YBP1 中继？）".to_string())?
        .map_err(|e| format!("读取中继响应失败：{e}"))?;
    let ms = start.elapsed().as_millis();
    if reply[0] == 1 {
        Ok(format!(
            "原始 TCP 中继在线（{addr}，YBP1 握手 READY，{ms}ms）"
        ))
    } else {
        Err(format!(
            "中继响应异常（{addr}，首字节 0x{:02x}，非 YBP1 READY；该端口可能不是研伴中继）",
            reply[0]
        ))
    }
}

/// https/http：真 TLS + HTTP 可达性（不解析 body，只看是否拿到 HTTP 响应）。
async fn probe_https(rest: &str, scheme: &str) -> Result<String, String> {
    let url = format!("{scheme}://{rest}");
    let start = Instant::now();
    let response = timeout(Duration::from_secs(12), reqwest::get(&url))
        .await
        .map_err(|_| format!("请求超时：{url}"))?
        .map_err(|e| format!("请求失败：{e}"))?;
    let ms = start.elapsed().as_millis();
    Ok(format!(
        "{url} HTTP {}（{ms}ms，TLS/HTTP 可达；若为 cloud 端点，WebSocket 升级仍需部署后由 Dot 验证）",
        response.status().as_u16()
    ))
}

/// wss：只验证 TCP:443（或指定端口）可达。WSS 应用层握手需部署后用 Dot/浏览器验证。
async fn probe_wss(rest: &str) -> Result<String, String> {
    let (host, port) = split_host_port(rest, 443);
    let start = Instant::now();
    let socket = timeout(CONNECT_TIMEOUT, TcpStream::connect((host.as_str(), port)))
        .await
        .map_err(|_| format!("TCP 连接超时：{host}:{port}"))?
        .map_err(|e| format!("无法连接 {host}:{port}：{e}"))?;
    drop(socket);
    let ms = start.elapsed().as_millis();
    Ok(format!(
        "WSS 端点 TCP:{} 可达（{host}:{port}，{ms}ms）。仅 TCP 层；WSS 应用层（WebSocket over TLS 升级）需部署后由 Dot 侧验证，本工具不伪造应用层连通",
        port
    ))
}

/// 从 `host[:port][/path]` 拆出主机与端口（默认端口由调用方给出）。
fn split_host_port(rest: &str, default_port: u16) -> (String, u16) {
    let authority = rest.split('/').next().unwrap_or(rest);
    match authority.rsplit_once(':') {
        Some((host, port)) => match port.parse::<u16>() {
            Ok(port) => (host.to_string(), port),
            Err(_) => (authority.to_string(), default_port),
        },
        None => (authority.to_string(), default_port),
    }
}
