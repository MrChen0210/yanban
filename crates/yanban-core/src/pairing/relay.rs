//! Only online sockets and opaque 128-bit routing tags live in memory.
use super::{Result, Tag};
use std::{collections::HashMap, sync::Arc, time::Duration};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::{TcpListener, TcpStream},
    sync::{oneshot, Mutex, Semaphore},
    time::timeout,
};
const READY: u8 = 1;
const MATCHED: u8 = 2;
type Waiters = Arc<Mutex<HashMap<Tag, oneshot::Sender<TcpStream>>>>;

pub(super) async fn join(address: &str, tag: Tag, hosting: bool) -> Result<TcpStream> {
    let mut socket = TcpStream::connect(address)
        .await
        .map_err(|_| "中继不可达：无法连接中继服务")?;
    socket.set_nodelay(true).ok();
    header(&mut socket, hosting, tag).await?;
    let expected = if hosting { READY } else { MATCHED };
    if socket.read_u8().await.ok() != Some(expected) {
        return Err(if hosting {
            // 主机侧没收到 READY：配对码失效 / 已被占用，需重新生成。
            "配对码失效或已被使用，请重新生成配对码".into()
        } else {
            // 助理侧没收到 MATCHED：目标不在线（可能配对码已失效）。
            "目标不在线或配对码失效".into()
        });
    }
    Ok(socket)
}
pub(super) async fn matched(s: &mut TcpStream) -> Result<()> {
    if s.read_u8().await.ok() != Some(MATCHED) {
        return Err("中继连接已过期".into());
    }
    Ok(())
}
pub(super) async fn header(s: &mut TcpStream, hosting: bool, tag: Tag) -> Result<()> {
    let mut b = [0u8; 21];
    b[..4].copy_from_slice(b"YBP1");
    b[4] = u8::from(hosting);
    b[5..].copy_from_slice(&tag);
    s.write_all(&b).await.map_err(|_| "连接中断".into())
}
pub(super) async fn parse(s: &mut TcpStream) -> Result<(bool, Tag)> {
    let mut b = [0u8; 21];
    s.read_exact(&mut b).await.map_err(|_| "连接中断")?;
    if &b[..4] != b"YBP1" || b[4] > 1 {
        return Err("协议无效".into());
    }
    Ok((b[4] == 1, b[5..].try_into().unwrap()))
}
async fn rendezvous(mut s: TcpStream, waiting: Waiters) -> Option<()> {
    s.set_nodelay(true).ok();
    let (host, tag) = timeout(Duration::from_secs(4), parse(&mut s))
        .await
        .ok()?
        .ok()?;
    if !host {
        let tx = waiting.lock().await.remove(&tag)?;
        return tx.send(s).ok();
    }
    let (tx, mut rx) = oneshot::channel();
    {
        let mut map = waiting.lock().await;
        if map.contains_key(&tag) || map.len() >= 512 {
            return None;
        }
        map.insert(tag, tx);
    }
    let peer = if s.write_u8(READY).await.is_ok() {
        tokio::select! {biased;
            p=&mut rx=>p.ok(),
            _=s.read_u8()=>None,
            _=tokio::time::sleep(Duration::from_secs(24))=>None,
        }
    } else {
        None
    };
    let Some(mut peer) = peer else {
        rx.close();
        let mut map = waiting.lock().await;
        if map.get(&tag).is_some_and(|v| v.is_closed()) {
            map.remove(&tag);
        }
        return None;
    };
    s.write_u8(MATCHED).await.ok()?;
    peer.write_u8(MATCHED).await.ok()?;
    timeout(
        Duration::from_secs(340),
        tokio::io::copy_bidirectional(&mut s, &mut peer),
    )
    .await
    .ok()?
    .ok()?;
    Some(())
}
pub async fn serve(listener: TcpListener) -> Result<()> {
    let waiters = Waiters::default();
    let slots = Arc::new(Semaphore::new(1024));
    loop {
        let (s, _) = listener.accept().await.map_err(|_| "中继监听中断")?;
        let Ok(permit) = slots.clone().try_acquire_owned() else {
            continue;
        };
        let waiters = waiters.clone();
        tokio::spawn(async move {
            let _slot = permit;
            rendezvous(s, waiters).await;
        });
    }
}
