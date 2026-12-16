//! 最小 WSS（WebSocket over TLS）客户端/服务端帧编解码。
//!
//! 目标：让配对通道具备 `wss://` 传输能力，并用**真实的本机自签 TLS + HTTP
//! Upgrade + RFC6455 帧**回环测试证明可用。真实的云托管部署（WSS 443 证书、
//! 备案域名、对端中继服务）属于「待接入」，此模块只落地可离线验证的传输层。
//!
//! 说明：客户端帧按 RFC6455 强制加掩码；服务端帧不加掩码。本实现只承载二进制
//! 数据帧（字节流语义），文本/控制帧一并处理 ping/pong/close。

use super::Result;
use base64::{engine::general_purpose::STANDARD as B64, Engine};
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer, ServerName};
use rustls::{ClientConfig, RootCertStore, ServerConfig};
use sha1::{Digest, Sha1};
use std::pin::Pin;
use std::sync::Arc;
use std::task::{Context, Poll};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf};
use tokio::net::TcpStream;
use tokio_rustls::{
    client::TlsStream as ClientTls, server::TlsStream as ServerTls, TlsAcceptor, TlsConnector,
};

/// 单帧负载上限（防止畸形帧撑爆内存）。
const MAX_FRAME: usize = 16 * 1024 * 1024;
const WS_GUID: &str = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";

fn valid_host(host: &str) -> bool {
    host.len() <= 253
        && host.split('.').all(|s| {
            !s.is_empty()
                && s.len() <= 63
                && s.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'-')
        })
}

/// 解析后的 WSS 地址。默认端口 443，默认路径 `/`。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct WssUrl {
    pub host: String,
    pub port: u16,
    pub path: String,
}

impl WssUrl {
    /// 解析 `wss://host[:port][/path]`。不支持的写法直接拒绝。
    pub fn parse(value: &str) -> Result<Self> {
        let value = value.trim();
        let rest = value.strip_prefix("wss://").ok_or("WSS 地址必须以 wss:// 开头")?;
        if rest.is_empty() {
            return Err("WSS 地址缺少主机名".into());
        }
        let (authority, path) = match rest.find('/') {
            Some(i) => (&rest[..i], &rest[i..]),
            None => (rest, ""),
        };
        if authority.is_empty() {
            return Err("WSS 地址缺少主机名".into());
        }
        let (host, port) = match authority.rsplit_once(':') {
            Some((h, p)) => {
                if p.is_empty() || !p.bytes().all(|c| c.is_ascii_digit()) {
                    return Err("WSS 端口无效".into());
                }
                let port = p.parse::<u16>().map_err(|_| "WSS 端口无效".to_string())?;
                (h, port)
            }
            None => (authority, 443u16),
        };
        if host.is_empty() || !valid_host(host) {
            return Err("WSS 主机名无效".into());
        }
        if port == 0 {
            return Err("WSS 端口无效".into());
        }
        let path = if path.is_empty() { "/".to_string() } else { path.to_string() };
        if path.len() > 1024 || path.chars().any(|c| c.is_control() || c == ' ') {
            return Err("WSS 路径无效".into());
        }
        Ok(Self { host: host.to_string(), port, path })
    }

    pub fn authority(&self) -> String {
        if self.port == 443 {
            self.host.clone()
        } else {
            format!("{}:{}", self.host, self.port)
        }
    }

    /// 规范化后重新拼回 `wss://host[:port]/path`。
    pub fn canonical(&self) -> String {
        format!("wss://{}{}", self.authority(), self.path)
    }
}

// ---------------------------------------------------------------------------
// 流：在任意 AsyncRead+AsyncWrite 之上做 RFC6455 帧编解码，对外表现为字节流
// ---------------------------------------------------------------------------

pub type ClientWss = WssStream<ClientTls<TcpStream>>;
pub type ServerWss = WssStream<ServerTls<TcpStream>>;

/// WSS 字节流。对上层是透明的字节流：写入的字节被封装为二进制帧，读到的帧负载
/// 被拼接为连续字节。
pub struct WssStream<S> {
    inner: S,
    client: bool,
    raw: Vec<u8>,     // 来自 inner、尚未成帧的原始字节
    rbuf: Vec<u8>,    // 已解码、等待上层读取的负载字节
    rpos: usize,
    wbuf: Vec<u8>,    // 已编码、等待写出的帧字节
    enc_len: Option<usize>, // 已被编码进 wbuf 的“上游 buf 长度”，用于正确的 poll_write 语义
    closed: bool,
}

impl<S> WssStream<S> {
    fn new(inner: S, client: bool) -> Self {
        Self { inner, client, raw: Vec::new(), rbuf: Vec::new(), rpos: 0, wbuf: Vec::new(), enc_len: None, closed: false }
    }
}

fn random_mask() -> Result<[u8; 4]> {
    let bytes = crate::crypto::random_bytes(4)?;
    Ok([bytes[0], bytes[1], bytes[2], bytes[3]])
}

fn encode_frame(opcode: u8, payload: &[u8], mask: bool, out: &mut Vec<u8>) -> Result<()> {
    out.push(0x80 | (opcode & 0x0f)); // FIN + opcode
    let len = payload.len();
    let mask_bit = if mask { 0x80u8 } else { 0 };
    if len < 126 {
        out.push(mask_bit | len as u8);
    } else if len <= 0xFFFF {
        out.push(mask_bit | 126);
        out.extend_from_slice(&(len as u16).to_be_bytes());
    } else {
        out.push(mask_bit | 127);
        out.extend_from_slice(&(len as u64).to_be_bytes());
    }
    if mask {
        let key = random_mask()?;
        out.extend_from_slice(&key);
        let start = out.len();
        out.extend_from_slice(payload);
        for (i, byte) in out[start..].iter_mut().enumerate() {
            *byte ^= key[i & 3];
        }
    } else {
        out.extend_from_slice(payload);
    }
    Ok(())
}

/// 返回完整帧头字节数（含扩展长度与掩码键）。
fn header_len(buf: &[u8]) -> Option<usize> {
    if buf.len() < 2 {
        return None;
    }
    let len7 = buf[1] & 0x7f;
    let mut h = 2usize;
    if len7 == 126 {
        h += 2;
    } else if len7 == 127 {
        h += 8;
    }
    if buf[1] & 0x80 != 0 {
        h += 4;
    }
    if buf.len() < h {
        None
    } else {
        Some(h)
    }
}

fn frame_payload_len(header: &[u8]) -> usize {
    let len7 = header[1] & 0x7f;
    match len7 {
        126 => u16::from_be_bytes([header[2], header[3]]) as usize,
        127 => {
            let mut a = [0u8; 8];
            a.copy_from_slice(&header[2..10]);
            u64::from_be_bytes(a) as usize
        }
        n => n as usize,
    }
}

/// 尝试从 `buf` 解析一整帧，返回 (opcode, payload, consumed)。
fn parse_frame(buf: &[u8]) -> Option<(u8, Vec<u8>, usize)> {
    let hlen = header_len(buf)?;
    let masked = buf[1] & 0x80 != 0;
    let plen = frame_payload_len(buf);
    let mut idx = hlen;
    let mask = if masked {
        let m = [buf[idx - 4], buf[idx - 3], buf[idx - 2], buf[idx - 1]];
        Some(m)
    } else {
        None
    };
    let _ = &mut idx;
    let total = hlen + plen;
    if buf.len() < total {
        return None;
    }
    let mut payload = buf[hlen..total].to_vec();
    if let Some(m) = mask {
        for (i, byte) in payload.iter_mut().enumerate() {
            *byte ^= m[i & 3];
        }
    }
    Some((buf[0] & 0x0f, payload, total))
}

impl<S: AsyncRead + AsyncWrite + Unpin> WssStream<S> {
    /// 尝试从 raw 中弹出完整帧并处理，返回是否消费了帧。
    fn pop_frame(&mut self) -> std::io::Result<bool> {
        let Some(hlen) = header_len(&self.raw) else { return Ok(false) };
        let plen = frame_payload_len(&self.raw[..hlen.max(2)]);
        if plen > MAX_FRAME {
            self.closed = true;
            return Err(std::io::Error::new(std::io::ErrorKind::InvalidData, "WSS 帧超过大小上限"));
        }
        let Some((opcode, payload, consumed)) = parse_frame(&self.raw) else { return Ok(false) };
        self.raw.drain(..consumed);
        match opcode {
            0x0 | 0x1 | 0x2 => self.rbuf.extend_from_slice(&payload),
            0x8 => self.closed = true,
            0x9 => {
                // ping → 回 pong（沿用对端负载）
                let mut frame = Vec::new();
                if encode_frame(0xA, &payload, self.client, &mut frame).is_ok() {
                    self.wbuf.extend_from_slice(&frame);
                }
            }
            0xA => {}
            _ => self.closed = true,
        }
        Ok(true)
    }

    /// 尝试把 wbuf 全部写到底层。
    fn drain_wbuf(&mut self, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        while !self.wbuf.is_empty() {
            match Pin::new(&mut self.inner).poll_write(cx, &self.wbuf) {
                Poll::Pending => return Poll::Pending,
                Poll::Ready(Ok(0)) => {
                    return Poll::Ready(Err(std::io::Error::new(std::io::ErrorKind::WriteZero, "WSS 写出中断")))
                }
                Poll::Ready(Ok(n)) => {
                    self.wbuf.drain(..n);
                }
                Poll::Ready(Err(e)) => return Poll::Ready(Err(e)),
            }
        }
        Poll::Ready(Ok(()))
    }
}

impl<S: AsyncRead + AsyncWrite + Unpin> AsyncRead for WssStream<S> {
    fn poll_read(mut self: Pin<&mut Self>, cx: &mut Context<'_>, buf: &mut ReadBuf<'_>) -> Poll<std::io::Result<()>> {
        let this = self.as_mut().get_mut();
        loop {
            if this.rpos < this.rbuf.len() {
                let n = (this.rbuf.len() - this.rpos).min(buf.remaining());
                buf.put_slice(&this.rbuf[this.rpos..this.rpos + n]);
                this.rpos += n;
                if this.rpos == this.rbuf.len() {
                    this.rbuf.clear();
                    this.rpos = 0;
                }
                return Poll::Ready(Ok(()));
            }
            // 尝试解析已有原始字节
            match this.pop_frame() {
                Ok(true) => continue,
                Ok(false) => {}
                Err(e) => return Poll::Ready(Err(e)),
            }
            if this.closed {
                return Poll::Ready(Ok(()));
            }
            // 需要更多原始字节
            let mut tmp = [0u8; 8192];
            let mut rb = ReadBuf::new(&mut tmp);
            match Pin::new(&mut this.inner).poll_read(cx, &mut rb) {
                Poll::Pending => return Poll::Pending,
                Poll::Ready(Err(e)) => return Poll::Ready(Err(e)),
                Poll::Ready(Ok(())) => {
                    let filled = rb.filled();
                    if filled.is_empty() {
                        this.closed = true;
                        continue;
                    }
                    this.raw.extend_from_slice(filled);
                }
            }
        }
    }
}

impl<S: AsyncRead + AsyncWrite + Unpin> AsyncWrite for WssStream<S> {
    fn poll_write(mut self: Pin<&mut Self>, cx: &mut Context<'_>, buf: &[u8]) -> Poll<std::io::Result<usize>> {
        let this = self.as_mut().get_mut();
        // 若有上一帧尚未写完，先把与本次等价的负载继续刷出去。
        if let Some(len) = this.enc_len {
            match this.drain_wbuf(cx) {
                Poll::Pending => return Poll::Pending,
                Poll::Ready(Err(e)) => return Poll::Ready(Err(e)),
                Poll::Ready(Ok(())) => {
                    this.enc_len = None;
                    return Poll::Ready(Ok(len));
                }
            }
        }
        // 编码这一批字节为一个二进制帧
        let mut frame = Vec::new();
        encode_frame(0x2, buf, this.client, &mut frame)
            .map_err(|e| std::io::Error::new(std::io::ErrorKind::Other, e))?;
        this.wbuf.extend_from_slice(&frame);
        this.enc_len = Some(buf.len());
        match this.drain_wbuf(cx) {
            Poll::Pending => Poll::Pending,
            Poll::Ready(Err(e)) => Poll::Ready(Err(e)),
            Poll::Ready(Ok(())) => {
                this.enc_len = None;
                Poll::Ready(Ok(buf.len()))
            }
        }
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        let this = self.as_mut().get_mut();
        match this.drain_wbuf(cx) {
            Poll::Ready(Ok(())) => Pin::new(&mut this.inner).poll_flush(cx),
            other => other,
        }
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        let this = self.as_mut().get_mut();
        // 发一个 close 帧再关底层
        let mut frame = Vec::new();
        let _ = encode_frame(0x8, &[], this.client, &mut frame);
        this.wbuf.extend_from_slice(&frame);
        match this.drain_wbuf(cx) {
            Poll::Ready(Ok(())) => Pin::new(&mut this.inner).poll_shutdown(cx),
            other => other,
        }
    }
}

// ---------------------------------------------------------------------------
// 握手
// ---------------------------------------------------------------------------

fn accept_key(key: &str) -> String {
    let mut hasher = Sha1::new();
    hasher.update(key.as_bytes());
    hasher.update(WS_GUID.as_bytes());
    B64.encode(hasher.finalize())
}

async fn read_until_headers<S: AsyncRead + Unpin>(stream: &mut S) -> Result<String> {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 1024];
    loop {
        if buf.windows(4).any(|w| w == b"\r\n\r\n") || buf.len() > 16 * 1024 {
            break;
        }
        let n = stream.read(&mut chunk).await.map_err(|_| "WSS 握手读取失败".to_string())?;
        if n == 0 {
            break;
        }
        buf.extend_from_slice(&chunk[..n]);
    }
    String::from_utf8(buf).map_err(|_| "WSS 握手响应非 UTF-8".into())
}

fn header_value<'a>(headers: &'a str, name: &str) -> Option<&'a str> {
    for line in headers.lines() {
        if let Some((k, v)) = line.split_once(':') {
            if k.trim().eq_ignore_ascii_case(name) {
                return Some(v.trim());
            }
        }
    }
    None
}

#[allow(deprecated)]
fn client_config_with_roots(roots: RootCertStore) -> Result<Arc<ClientConfig>> {
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let config = ClientConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .map_err(|_| "初始化 TLS 客户端失败".to_string())?
        .with_root_certificates(roots)
        .with_no_client_auth();
    Ok(Arc::new(config))
}

fn default_roots() -> RootCertStore {
    RootCertStore { roots: webpki_roots::TLS_SERVER_ROOTS.to_vec() }
}

impl WssStream<ClientTls<TcpStream>> {
    /// 连接公网/受信任证书的 WSS（用系统内置根证书校验）。
    pub async fn connect(value: &str) -> Result<ClientWss> {
        Self::connect_with_roots(value, default_roots()).await
    }

    /// 连接并信任指定的自签证书（测试/内网）。`cert_der` 为服务端证书 DER。
    pub async fn connect_pinned(value: &str, cert_der: Vec<u8>) -> Result<ClientWss> {
        let mut roots = RootCertStore::empty();
        roots.add(CertificateDer::from(cert_der)).map_err(|_| "添加信任证书失败".to_string())?;
        Self::connect_with_roots(value, roots).await
    }

    async fn connect_with_roots(value: &str, roots: RootCertStore) -> Result<ClientWss> {
        let url = WssUrl::parse(value)?;
        let tcp = TcpStream::connect((url.host.as_str(), url.port))
            .await
            .map_err(|_| "无法连接 WSS 服务器".to_string())?;
        tcp.set_nodelay(true).ok();
        let connector = TlsConnector::from(client_config_with_roots(roots)?);
        let server_name = ServerName::try_from(url.host.as_str())
            .map_err(|_| "WSS 主机名无效".to_string())?
            .to_owned();
        let mut tls = connector.connect(server_name, tcp).await.map_err(|_| "WSS TLS 握手失败".to_string())?;

        // HTTP Upgrade
        let key_bytes = crate::crypto::random_bytes(16)?;
        let key = B64.encode(&key_bytes);
        let request = format!(
            "GET {} HTTP/1.1\r\nHost: {}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {}\r\nSec-WebSocket-Version: 13\r\n\r\n",
            url.path,
            url.authority(),
            key
        );
        tls.write_all(request.as_bytes()).await.map_err(|_| "WSS 握手发送失败".to_string())?;
        tls.flush().await.ok();
        let response = read_until_headers(&mut tls).await?;
        let status_ok = response.lines().next().map(|l| l.contains("101")).unwrap_or(false);
        if !status_ok {
            return Err("WSS 服务端未接受 Upgrade（非 101）".into());
        }
        let accept = header_value(&response, "Sec-WebSocket-Accept").unwrap_or_default();
        if accept != accept_key(&key) {
            return Err("WSS Sec-WebSocket-Accept 校验失败".into());
        }
        Ok(WssStream::new(tls, true))
    }
}

impl WssStream<ServerTls<TcpStream>> {
    /// 服务端 TLS accept 后完成 HTTP Upgrade（测试/自建中继用）。
    pub async fn accept(tls: ServerTls<TcpStream>) -> Result<ServerWss> {
        let mut tls = tls;
        let request = read_until_headers(&mut tls).await?;
        let key = header_value(&request, "Sec-WebSocket-Key").ok_or("WSS 请求缺少 Sec-WebSocket-Key")?;
        let response = format!(
            "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: {}\r\n\r\n",
            accept_key(key)
        );
        tls.write_all(response.as_bytes()).await.map_err(|_| "WSS 握手响应发送失败".to_string())?;
        tls.flush().await.ok();
        Ok(WssStream::new(tls, false))
    }
}

/// 为一个 `wss://` 服务端构造 acceptor（测试/自建中继用），信任给定证书与私钥。
#[allow(deprecated)]
pub fn server_acceptor(cert_der: Vec<u8>, key_pkcs8_der: Vec<u8>) -> Result<TlsAcceptor> {
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let config = ServerConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .map_err(|_| "初始化 TLS 服务端失败".to_string())?
        .with_no_client_auth()
        .with_single_cert(
            vec![CertificateDer::from(cert_der)],
            PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(key_pkcs8_der)),
        )
        .map_err(|_| "加载 TLS 证书/私钥失败".to_string())?;
    Ok(TlsAcceptor::from(Arc::new(config)))
}
