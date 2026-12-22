//! One fresh Noise channel per operation. No application data before handshake completion.
use super::{Result, Tag};
use serde_json::Value;
use snow::{Builder, TransportState};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
const ERROR: &str = "配对码已过期或无效，或授权已撤销";
const LIMIT: usize = 16 * 1024 * 1024;
const BLOCK: usize = 60 * 1024;
const NOISE: &str = "Noise_NNpsk0_25519_ChaChaPoly_SHA256";

pub(super) fn tag(secret: &[u8; 32]) -> Tag {
    crate::crypto::hmac_sha256(secret, b"yanban/routing/v1")[..16]
        .try_into()
        .unwrap()
}
async fn write<W: AsyncWrite + Unpin>(s: &mut W, buf: &[u8]) -> Result<()> {
    s.write_u16(buf.len() as u16).await.map_err(|_| ERROR)?;
    s.write_all(buf).await.map_err(|_| ERROR.to_string())?;
    s.flush().await.map_err(|_| ERROR.into())
}
async fn read<R: AsyncRead + Unpin>(s: &mut R, limit: usize) -> Result<Vec<u8>> {
    let n = s.read_u16().await.map_err(|_| ERROR)? as usize;
    if n == 0 || n > limit {
        return Err(ERROR.into());
    }
    let mut buf = vec![0; n];
    s.read_exact(&mut buf).await.map_err(|_| ERROR)?;
    Ok(buf)
}
pub(super) struct Channel<S> {
    s: S,
    noise: TransportState,
}
impl<S: AsyncRead + AsyncWrite + Unpin + Send> Channel<S> {
    pub async fn open(mut s: S, secret: &[u8; 32], client: bool) -> Result<Self> {
        let key = crate::crypto::hmac_sha256(secret, b"yanban/noise/v1");
        let b = Builder::new(NOISE.parse().map_err(|_| ERROR)?)
            .psk(0, &key)
            .map_err(|_| ERROR)?;
        let mut state = if client {
            b.build_initiator()
        } else {
            b.build_responder()
        }
        .map_err(|_| ERROR)?;
        let mut buf = [0; 128];
        for send in [client, !client] {
            if send {
                let n = state.write_message(&[], &mut buf).map_err(|_| ERROR)?;
                write(&mut s, &buf[..n]).await?;
            } else if state
                .read_message(&read(&mut s, 128).await?, &mut buf)
                .map_err(|_| ERROR)?
                != 0
            {
                return Err(ERROR.into());
            }
        }
        Ok(Self {
            s,
            noise: state.into_transport_mode().map_err(|_| ERROR)?,
        })
    }
    pub fn get_ref(&self) -> &S {
        &self.s
    }
    pub fn into_inner(self) -> S {
        self.s
    }
    pub async fn send(&mut self, v: &Value) -> Result<()> {
        let buf = serde_json::to_vec(v).map_err(|_| ERROR)?;
        if buf.len() > LIMIT {
            return Err("结果超过 16 MiB，请分段读取".into());
        }
        let mut out = vec![0; BLOCK + 17];
        let mut plain = Vec::with_capacity(BLOCK + 1);
        let mut parts = buf.chunks(BLOCK).peekable();
        while let Some(part) = parts.next() {
            plain.clear();
            plain.push(u8::from(parts.peek().is_none()));
            plain.extend_from_slice(part);
            let n = self
                .noise
                .write_message(&plain, &mut out)
                .map_err(|_| ERROR)?;
            write(&mut self.s, &out[..n]).await?;
        }
        Ok(())
    }
    pub async fn receive(&mut self) -> Result<Value> {
        let mut full = Vec::new();
        let mut plain = vec![0; BLOCK + 1];
        loop {
            let encoded = read(&mut self.s, BLOCK + 17).await?;
            let n = self
                .noise
                .read_message(&encoded, &mut plain)
                .map_err(|_| ERROR)?;
            if n < 2
                || plain[0] > 1
                || full.len() + n - 1 > LIMIT
                || (plain[0] == 0 && n != BLOCK + 1)
            {
                return Err(ERROR.into());
            }
            full.extend_from_slice(&plain[1..n]);
            if plain[0] == 1 {
                break;
            }
        }
        serde_json::from_slice(&full).map_err(|_| ERROR.into())
    }
}
