//! Minimal RFC 6455 WebSocket transport used by two strictly local channels:
//! the built-in browser CDP client and the external-extension heartbeat bridge.
//! Both peers run on the loopback interface; no public listener is created.

use base64::{engine::general_purpose::STANDARD, Engine};
use sha1::{Digest, Sha1};
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;

const MAX_FRAME: usize = 32 * 1024 * 1024;
const MAX_HEADER: usize = 16 * 1024;
const GUID: &str = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";

#[derive(Clone, Debug)]
pub struct HttpRequest {
    pub method: String,
    pub path: String,
    pub headers: Vec<(String, String)>,
}

impl HttpRequest {
    pub fn header(&self, name: &str) -> Option<&str> {
        self.headers
            .iter()
            .find(|(key, _)| key.eq_ignore_ascii_case(name))
            .map(|(_, value)| value.as_str())
    }

    pub fn query_param(&self, name: &str) -> Option<String> {
        let query = self.path.split_once('?')?.1;
        for pair in query.split('&') {
            let (key, value) = pair.split_once('=').unwrap_or((pair, ""));
            if key == name {
                return Some(percent_decode(value));
            }
        }
        None
    }
}

fn percent_decode(value: &str) -> String {
    let bytes = value.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut index = 0;
    while index < bytes.len() {
        match bytes[index] {
            b'%' if index + 2 < bytes.len() => {
                let hex = std::str::from_utf8(&bytes[index + 1..index + 3]).unwrap_or("");
                if let Ok(byte) = u8::from_str_radix(hex, 16) {
                    out.push(byte);
                    index += 3;
                    continue;
                }
                out.push(bytes[index]);
                index += 1;
            }
            b'+' => {
                out.push(b' ');
                index += 1;
            }
            byte => {
                out.push(byte);
                index += 1;
            }
        }
    }
    String::from_utf8_lossy(&out).to_string()
}

fn accept_key(key: &str) -> String {
    let mut hasher = Sha1::new();
    hasher.update(key.as_bytes());
    hasher.update(GUID.as_bytes());
    STANDARD.encode(hasher.finalize())
}

async fn read_headers(stream: &mut TcpStream, timeout: Duration) -> Result<String, String> {
    let mut buffer = Vec::new();
    loop {
        if buffer.len() > MAX_HEADER {
            return Err("WebSocket 握手头超过上限".into());
        }
        let mut byte = [0u8; 1];
        let read = tokio::time::timeout(timeout, stream.read_exact(&mut byte))
            .await
            .map_err(|_| "WebSocket 握手超时".to_string())?
            .map_err(|_| "WebSocket 连接中断".to_string())?;
        let _ = read;
        buffer.push(byte[0]);
        if buffer.ends_with(b"\r\n\r\n") {
            break;
        }
    }
    String::from_utf8(buffer).map_err(|_| "WebSocket 握手不是 UTF-8".into())
}

pub async fn read_http_request(stream: &mut TcpStream, timeout_ms: u64) -> Result<HttpRequest, String> {
    let text = read_headers(stream, Duration::from_millis(timeout_ms)).await?;
    let mut lines = text.split("\r\n");
    let request_line = lines.next().unwrap_or("");
    let mut parts = request_line.split_whitespace();
    let method = parts.next().unwrap_or("").to_string();
    let path = parts.next().unwrap_or("").to_string();
    if method.is_empty() || path.is_empty() {
        return Err("HTTP 请求行无效".into());
    }
    let mut headers = Vec::new();
    for line in lines {
        if line.is_empty() {
            break;
        }
        if let Some((key, value)) = line.split_once(':') {
            headers.push((key.trim().to_string(), value.trim().to_string()));
        }
    }
    Ok(HttpRequest { method, path, headers })
}

pub async fn respond_http(stream: &mut TcpStream, status: &str, body: &str) -> Result<(), String> {
    let response = format!(
        "HTTP/1.1 {status}\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.as_bytes().len()
    );
    stream
        .write_all(response.as_bytes())
        .await
        .map_err(|_| "写入 HTTP 响应失败".to_string())?;
    stream.flush().await.ok();
    Ok(())
}

pub struct WsStream {
    stream: TcpStream,
    client: bool,
    buffered: Vec<u8>,
}

fn parse_ws_url(url: &str) -> Result<(String, u16, String), String> {
    let rest = url.strip_prefix("ws://").ok_or("只支持 ws:// 本地地址")?;
    let (authority, path) = match rest.find('/') {
        Some(index) => (&rest[..index], &rest[index..]),
        None => (rest, "/"),
    };
    let (host, port) = match authority.rsplit_once(':') {
        Some((host, port)) => {
            let port = port.parse::<u16>().map_err(|_| "WebSocket 端口无效")?;
            (host.to_string(), port)
        }
        None => (authority.to_string(), 80),
    };
    if !matches!(host.as_str(), "127.0.0.1" | "localhost" | "::1") {
        return Err("WebSocket 只允许连接本机回环地址".into());
    }
    Ok((host, port, path.to_string()))
}

impl WsStream {
    pub async fn connect(url: &str) -> Result<Self, String> {
        let (host, port, path) = parse_ws_url(url)?;
        let mut stream = tokio::time::timeout(Duration::from_secs(8), TcpStream::connect((host.as_str(), port)))
            .await
            .map_err(|_| "连接本机 WebSocket 超时".to_string())?
            .map_err(|_| "连接本机 WebSocket 失败".to_string())?;
        stream.set_nodelay(true).ok();
        let mut key_bytes = [0u8; 16];
        getrandom::fill(&mut key_bytes).map_err(|_| "WebSocket 随机数失败")?;
        let key = STANDARD.encode(key_bytes);
        let request = format!(
            "GET {path} HTTP/1.1\r\nHost: {host}:{port}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n"
        );
        stream
            .write_all(request.as_bytes())
            .await
            .map_err(|_| "WebSocket 握手发送失败")?;
        stream.flush().await.ok();
        let response = read_headers(&mut stream, Duration::from_secs(8)).await?;
        let status_ok = response.lines().next().map(|line| line.contains(" 101 ")).unwrap_or(false);
        if !status_ok {
            return Err("WebSocket 服务端未接受 Upgrade".into());
        }
        let presented = response
            .lines()
            .find_map(|line| line.split_once(':').filter(|(name, _)| name.trim().eq_ignore_ascii_case("sec-websocket-accept")))
            .map(|(_, value)| value.trim().to_string())
            .unwrap_or_default();
        if presented != accept_key(&key) {
            return Err("WebSocket 握手校验失败".into());
        }
        Ok(Self { stream, client: true, buffered: Vec::new() })
    }

    pub async fn accept(mut stream: TcpStream, request: &HttpRequest) -> Result<Self, String> {
        let key = request
            .header("sec-websocket-key")
            .ok_or("WebSocket 握手缺少 Sec-WebSocket-Key")?;
        let upgrade = request.header("upgrade").unwrap_or("");
        if !upgrade.eq_ignore_ascii_case("websocket") {
            return Err("不是 WebSocket Upgrade 请求".into());
        }
        let response = format!(
            "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: {}\r\n\r\n",
            accept_key(key)
        );
        stream
            .write_all(response.as_bytes())
            .await
            .map_err(|_| "WebSocket 握手响应失败")?;
        stream.flush().await.ok();
        stream.set_nodelay(true).ok();
        Ok(Self { stream, client: false, buffered: Vec::new() })
    }

    async fn read_exact_buffered(&mut self, length: usize) -> Result<Vec<u8>, String> {
        let mut out = Vec::with_capacity(length);
        if !self.buffered.is_empty() {
            let take = self.buffered.len().min(length);
            out.extend_from_slice(&self.buffered[..take]);
            self.buffered.drain(..take);
        }
        while out.len() < length {
            let mut chunk = vec![0u8; length - out.len()];
            let read = tokio::time::timeout(Duration::from_secs(10), self.stream.read(&mut chunk))
                .await
                .map_err(|_| "WebSocket 读取超时".to_string())?
                .map_err(|_| "WebSocket 读取失败".to_string())?;
            if read == 0 {
                return Err("WebSocket 连接已关闭".into());
            }
            out.extend_from_slice(&chunk[..read]);
        }
        Ok(out)
    }

    pub async fn read_frame(&mut self) -> Result<(u8, Vec<u8>), String> {
        loop {
            let header = self.read_exact_buffered(2).await?;
            let opcode = header[0] & 0x0f;
            let masked = header[1] & 0x80 != 0;
            let mut length = (header[1] & 0x7f) as usize;
            if length == 126 {
                let extended = self.read_exact_buffered(2).await?;
                length = u16::from_be_bytes([extended[0], extended[1]]) as usize;
            } else if length == 127 {
                let extended = self.read_exact_buffered(8).await?;
                let mut bytes = [0u8; 8];
                bytes.copy_from_slice(&extended);
                length = u64::from_be_bytes(bytes) as usize;
            }
            if length > MAX_FRAME {
                return Err("WebSocket 帧超过大小上限".into());
            }
            let mask = if masked {
                let bytes = self.read_exact_buffered(4).await?;
                Some([bytes[0], bytes[1], bytes[2], bytes[3]])
            } else {
                None
            };
            let mut payload = self.read_exact_buffered(length).await?;
            if let Some(key) = mask {
                for (index, byte) in payload.iter_mut().enumerate() {
                    *byte ^= key[index & 3];
                }
            }
            match opcode {
                0x8 => return Err("WebSocket 对端已关闭".into()),
                0x9 => {
                    self.write_frame(0xA, &payload).await?;
                    continue;
                }
                0xA => continue,
                _ => return Ok((opcode, payload)),
            }
        }
    }

    pub async fn read_text(&mut self) -> Result<String, String> {
        let (_, payload) = self.read_frame().await?;
        String::from_utf8(payload).map_err(|_| "WebSocket 文本帧不是 UTF-8".into())
    }

    pub async fn write_text(&mut self, text: &str) -> Result<(), String> {
        self.write_frame(0x1, text.as_bytes()).await
    }

    pub async fn write_binary(&mut self, bytes: &[u8]) -> Result<(), String> {
        self.write_frame(0x2, bytes).await
    }

    async fn write_frame(&mut self, opcode: u8, payload: &[u8]) -> Result<(), String> {
        if payload.len() > MAX_FRAME {
            return Err("WebSocket 帧超过上限".into());
        }
        let mut header = Vec::with_capacity(14);
        header.push(0x80 | (opcode & 0x0f));
        let mask_bit = if self.client { 0x80u8 } else { 0 };
        if payload.len() < 126 {
            header.push(mask_bit | payload.len() as u8);
        } else if payload.len() <= u16::MAX as usize {
            header.push(mask_bit | 126);
            header.extend_from_slice(&(payload.len() as u16).to_be_bytes());
        } else {
            header.push(mask_bit | 127);
            header.extend_from_slice(&(payload.len() as u64).to_be_bytes());
        }
        let mut body = payload.to_vec();
        if self.client {
            let mut key = [0u8; 4];
            getrandom::fill(&mut key).map_err(|_| "WebSocket 随机掩码失败")?;
            header.extend_from_slice(&key);
            for (index, byte) in body.iter_mut().enumerate() {
                *byte ^= key[index & 3];
            }
        }
        self.stream
            .write_all(&header)
            .await
            .map_err(|_| "WebSocket 写入失败".to_string())?;
        self.stream
            .write_all(&body)
            .await
            .map_err(|_| "WebSocket 写入失败".to_string())?;
        self.stream.flush().await.map_err(|_| "WebSocket 写入失败".to_string())?;
        Ok(())
    }

    pub async fn close(mut self) {
        let _ = self.write_frame(0x8, &[]).await;
        let _ = self.stream.shutdown().await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::net::TcpListener;

    #[tokio::test]
    async fn loopback_text_roundtrip_and_rejects_bad_token() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut socket, _) = listener.accept().await.unwrap();
            let request = read_http_request(&mut socket, 3000).await.unwrap();
            assert_eq!(request.query_param("token").as_deref(), Some("good"));
            let mut ws = WsStream::accept(socket, &request).await.unwrap();
            let text = ws.read_text().await.unwrap();
            ws.write_text(&format!("echo:{text}")).await.unwrap();
            ws.close().await;
        });
        let mut client = WsStream::connect(&format!("ws://127.0.0.1:{}/bridge?token=good", address.port()))
            .await
            .unwrap();
        client.write_text("hello").await.unwrap();
        assert_eq!(client.read_text().await.unwrap(), "echo:hello");
        client.close().await;
        server.await.unwrap();

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut socket, _) = listener.accept().await.unwrap();
            let request = read_http_request(&mut socket, 3000).await.unwrap();
            assert_ne!(request.query_param("token").as_deref(), Some("good"));
            respond_http(&mut socket, "401 Unauthorized", "{\"error\":\"invalid token\"}").await.unwrap();
        });
        let error = match WsStream::connect(&format!("ws://127.0.0.1:{}/bridge?token=bad", address.port())).await {
            Ok(_) => panic!("错误 token 不应完成握手"),
            Err(error) => error,
        };
        assert!(error.contains("未接受"), "{error}");
        server.await.unwrap();
    }
}
