use super::{now_ms, protocol::*};
use fs2::FileExt;
use std::{
    fs::{self, File, OpenOptions},
    io::Write,
    path::Path,
};

pub fn atomic_json<T: serde::Serialize>(path: &Path, value: &T) -> Result<()> {
    let parent = path.parent().ok_or("路径无父目录")?;
    fs::create_dir_all(parent).map_err(|_| "无法创建目录")?;
    let tmp = parent.join(format!(".update-{}.tmp", crate::crypto::random_hex(12)?));
    let mut file = OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(&tmp)
        .map_err(|_| "无法写入临时文件")?;
    file.write_all(&canonical(value)?)
        .and_then(|_| file.sync_all())
        .map_err(|_| "无法持久化文件")?;
    drop(file);
    fs::rename(&tmp, path).map_err(|_| "原子替换失败".into())
}

/// The sole channel mutation entry. The root is private to the server, never a client argument.
pub fn publish(root: &Path, release: &Release, trust: &Trust) -> Result<String> {
    fs::create_dir_all(root).map_err(|_| "通道目录不可用")?;
    let lock = OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(root.join("publish.lock"))
        .map_err(|_| "通道锁不可用")?;
    lock.try_lock_exclusive()
        .map_err(|_| "另一发布进行中，请重试")?;
    validate_release(release, trust, now_ms(), true)?;
    let path = root.join("stable.json");
    if path.exists() {
        let current: Release =
            serde_json::from_reader(File::open(&path).map_err(|_| "通道读取失败")?)
                .map_err(|_| "现有通道损坏")?;
        if canonical(&current)? == canonical(release)? {
            return Ok("已发布（幂等）".into());
        }
        if !newer(
            &release.manifest.payload.version,
            &current.manifest.payload.version,
        )? {
            return Err("拒绝通道降级或同版本替换".into());
        }
    }
    atomic_json(&path, release)?;
    Ok("本地测试通道发布成功".into())
}
