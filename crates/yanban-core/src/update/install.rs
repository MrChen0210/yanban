//! In-place Windows update for both portable and registered copies.
use super::{gate::atomic_json, protocol::*};
use serde::{Deserialize, Serialize};
use std::{
    fs,
    path::{Path, PathBuf},
    process::Command,
    time::{Duration, Instant},
};

#[derive(Clone, Serialize, Deserialize)]
pub struct Transaction {
    pub previous_version: String,
    pub version: String,
    pub current: PathBuf,
    pub previous: PathBuf,
    pub staged: PathBuf,
    pub data_dir: PathBuf,
    pub backup: PathBuf,
    pub root: PathBuf,
    pub previous_sha256: String,
    pub release: Release,
    pub trust: Trust,
}
// Keep updater caches, WebView profiles and Muse pairing outside the snapshot.
const STORES: &[&str] = &[
    "session-v1",
    "ecosystem-v1",
    "channels-v1",
    "settings-v1",
    "p1-v1",
    "connectors-v1",
    "skill-library-v1",
    "references-v1.json",
];
fn reject_link(meta: &fs::Metadata) -> Result<()> {
    #[cfg(windows)]
    {
        use std::os::windows::fs::MetadataExt;
        if meta.file_attributes() & 0x400 != 0 {
            return Err("回滚拒绝重解析点".into());
        }
    }
    if meta.is_symlink() || !(meta.is_dir() || meta.is_file()) {
        return Err("回滚拒绝链接或特殊文件".into());
    }
    Ok(())
}
fn copy_store(src: &Path, dst: &Path) -> Result<()> {
    let meta = match fs::symlink_metadata(src) {
        Ok(m) => m,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(()),
        Err(_) => return Err("备份源不可读".into()),
    };
    reject_link(&meta)?;
    if meta.is_dir() {
        return copy_tree(src, dst);
    }
    fs::copy(src, dst).map_err(|_| "备份文件不可写")?;
    Ok(())
}
fn copy_tree(src: &Path, dst: &Path) -> Result<()> {
    fs::create_dir_all(dst).map_err(|_| "备份目录不可写")?;
    for entry in fs::read_dir(src).map_err(|_| "备份源不可读")? {
        let e = entry.map_err(|_| "备份枚举失败")?;
        let t = fs::symlink_metadata(e.path()).map_err(|_| "备份元数据失败")?;
        reject_link(&t)?;
        if t.is_dir() {
            copy_tree(&e.path(), &dst.join(e.file_name()))?;
        } else {
            fs::copy(e.path(), dst.join(e.file_name())).map_err(|_| "备份写入失败")?;
        }
    }
    Ok(())
}
// Record absence separately from an empty settings directory. Old snapshots with
// no coverage information must never authorize deleting the user's settings.
const SETTINGS: &str = "settings-v1";
const INDEX: &str = "settings-snapshot.json";
type SettingsIndex = std::collections::BTreeMap<PathBuf, Option<String>>;

fn settings_index(root: &Path) -> Result<SettingsIndex> {
    fn visit(root: &Path, rel: &Path, out: &mut SettingsIndex) -> Result<()> {
        let path = root.join(rel);
        let meta = fs::symlink_metadata(&path).map_err(|_| "设置快照元数据不可读")?;
        reject_link(&meta)?;
        if meta.is_dir() {
            out.insert(rel.to_owned(), None);
            for entry in fs::read_dir(path).map_err(|_| "设置目录不可读")? {
                let entry = entry.map_err(|_| "设置目录枚举失败")?;
                visit(root, &rel.join(entry.file_name()), out)?;
            }
        } else {
            out.insert(rel.to_owned(), Some(hash_file(&path)?));
        }
        Ok(())
    }
    let mut out = SettingsIndex::new();
    match fs::symlink_metadata(root.join(SETTINGS)) {
        Ok(m) if m.is_dir() => visit(root, Path::new(SETTINGS), &mut out)?,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => (),
        _ => return Err("设置目录无效".into()),
    }
    Ok(out)
}

pub fn backup_data(data: &Path, backup: &Path) -> Result<()> {
    let expected = settings_index(data)?;
    fs::create_dir_all(backup).map_err(|_| "无法建立回滚备份")?;
    reject_link(&fs::symlink_metadata(backup).map_err(|_| "回滚目录无效")?)?;
    // Repeated snapshots (including Android) must not merge obsolete settings.
    let prior = backup.join(SETTINGS);
    if let Ok(meta) = fs::symlink_metadata(&prior) {
        reject_link(&meta)?;
        fs::remove_dir_all(prior).map_err(|_| "旧设置备份不可替换")?;
    }
    for name in STORES {
        copy_store(&data.join(name), &backup.join(name))?;
    }
    if settings_index(backup)? != expected {
        return Err("设置备份不完整，取消更新".into());
    }
    atomic_json(&backup.join(INDEX), &expected)
}

fn restore_settings(tx: &Transaction) -> Result<()> {
    let expected: SettingsIndex = serde_json::from_slice(
        &fs::read(tx.backup.join(INDEX)).map_err(|_| "缺少设置快照清单，保留现有设置")?,
    )
    .map_err(|_| "设置快照清单损坏")?;
    if settings_index(&tx.backup)? != expected {
        return Err("设置备份散列不符，保留现有设置".into());
    }
    let id = crate::crypto::random_hex(8)?;
    let temp = tx.data_dir.join(format!(".settings-restore-{id}"));
    fs::create_dir(&temp).map_err(|_| "设置恢复暂存不可写")?;
    let staged = temp.join(SETTINGS);
    let live = tx.data_dir.join(SETTINGS);
    let saved = temp.join("displaced");
    copy_store(&tx.backup.join(SETTINGS), &staged)?;
    if settings_index(&temp)? != expected {
        return Err("设置恢复暂存不完整".into());
    }
    let existed = !settings_index(&tx.data_dir)?.is_empty();
    if existed {
        fs::rename(&live, &saved).map_err(|_| "无法暂存当前设置")?;
    }
    if !expected.is_empty() && fs::rename(&staged, &live).is_err() {
        if existed {
            fs::rename(&saved, &live).map_err(|_| "设置切换失败，保留恢复暂存")?;
        }
        return Err("设置还原失败".into());
    }
    if settings_index(&tx.data_dir)? != expected {
        return Err("还原后设置散列不一致，保留恢复暂存".into());
    }
    fs::remove_dir_all(temp).map_err(|_| "恢复暂存清理失败".into())
}
pub fn prepare(
    root: &Path,
    data: &Path,
    current: &Path,
    previous_version: &str,
    r: Release,
    trust: Trust,
    staged: PathBuf,
) -> Result<Transaction> {
    validate_release(&r, &trust, super::now_ms(), false)?;
    verify_artifact(&r.manifest.payload, "windows", &staged, &trust)?;
    for name in ["restart-ok.json", "installed.json", "rolled-back.json"] {
        let p = root.join(name);
        if p.exists() {
            fs::remove_file(p).map_err(|_| "旧安装状态不可清理")?;
        }
    }
    let previous_sha256 = hash_file(current)?;
    if previous_sha256 != r.manifest.payload.rollback_sha256 {
        return Err("回滚构件与 Muse 证明不一致".into());
    }
    let previous = root.join("previous.exe");
    fs::copy(current, &previous).map_err(|_| "上一版构件不可备份")?;
    let backup = root.join("data-backup");
    if backup.exists() {
        fs::remove_dir_all(&backup).map_err(|_| "旧备份不可替换")?;
    }
    backup_data(data, &backup)?;
    let tx = Transaction {
        previous_version: previous_version.into(),
        version: r.manifest.payload.version.clone(),
        current: current.to_owned(),
        previous,
        staged,
        data_dir: data.to_owned(),
        backup,
        root: root.to_owned(),
        previous_sha256,
        release: r,
        trust,
    };
    atomic_json(&root.join("transaction.json"), &tx)?;
    Ok(tx)
}
pub fn restore(tx: &Transaction) -> Result<()> {
    if hash_file(&tx.previous)? != tx.previous_sha256 {
        return Err("回滚构件校验失败，保留诊断等待修复".into());
    }
    restore_settings(tx)?;
    fs::copy(&tx.previous, &tx.current).map_err(|_| "恢复上一版失败")?;
    for name in STORES {
        if *name == SETTINGS {
            continue;
        }
        let dest = tx.data_dir.join(name);
        if dest.is_dir() {
            fs::remove_dir_all(&dest).map_err(|_| "恢复数据失败")?;
        } else if dest.exists() {
            fs::remove_file(&dest).map_err(|_| "恢复文件失败")?;
        }
        copy_store(&tx.backup.join(name), &dest)?;
    }
    Ok(())
}
/// Only the actual installation owns the matching Programs and Features entry.
#[cfg(windows)]
pub fn refresh_registration(exe: &Path, version: &str) -> Result<()> {
    use winreg::{enums::*, RegKey};
    for hive in [HKEY_CURRENT_USER, HKEY_LOCAL_MACHINE] {
        let base = RegKey::predef(hive);
        let path = r"Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app";
        let Ok(reg) = base.open_subkey(path) else {
            continue;
        };
        let Ok(folder): std::io::Result<String> = reg.get_value("InstallLocation") else {
            continue;
        };
        if Path::new(&folder).join("yanban-desktop.exe") != exe {
            continue;
        }
        base.open_subkey_with_flags(path, KEY_SET_VALUE)
            .and_then(|k| k.set_value("DisplayVersion", &version))
            .map_err(|_| "无法更新 Windows 卸载记录")?;
    }
    Ok(())
}
fn launch(tx: &Transaction) -> Result<std::process::Child> {
    let mut c = Command::new(&tx.current);
    c.env("YANBAN_DATA_DIR", &tx.data_dir)
        .env("YANBAN_UPDATE_ROOT", &tx.root);
    c.spawn().map_err(|_| "重启候选版本失败".into())
}
fn wait_marker(path: &Path, timeout: Duration) -> bool {
    let start = Instant::now();
    while start.elapsed() < timeout {
        if path.exists() {
            return true;
        }
        std::thread::sleep(Duration::from_millis(150));
    }
    false
}
pub fn helper(tx_path: &Path, parent_pid: u32) -> Result<()> {
    let tx: Transaction = serde_json::from_slice(&fs::read(tx_path).map_err(|_| "安装事务不可读")?)
        .map_err(|_| "安装事务无效")?;
    validate_release(&tx.release, &tx.trust, super::now_ms(), false)?;
    verify_artifact(
        &tx.release.manifest.payload,
        "windows",
        &tx.staged,
        &tx.trust,
    )?;
    #[cfg(windows)]
    {
        // OpenProcess/WaitForSingleObject uses an explicit 30 second limit.
        #[link(name = "kernel32")]
        unsafe extern "system" {
            fn OpenProcess(a: u32, b: i32, c: u32) -> *mut std::ffi::c_void;
            fn WaitForSingleObject(a: *mut std::ffi::c_void, b: u32) -> u32;
            fn CloseHandle(a: *mut std::ffi::c_void) -> i32;
        }
        unsafe {
            let p = OpenProcess(0x00100000, 0, parent_pid);
            if !p.is_null() {
                let result = WaitForSingleObject(p, 30000);
                CloseHandle(p);
                if result != 0 {
                    return Err("旧进程未在 30 秒内退出".into());
                }
            }
        }
    }
    let _ = parent_pid;
    // Recheck everything after the old process has flushed its final state.
    if hash_file(&tx.current)? != tx.previous_sha256 {
        return Err("当前安装在等待期间变化".into());
    }
    // Build a fresh snapshot so deleted settings cannot reappear after rollback.
    let fresh = tx
        .root
        .join(format!("data-{}", crate::crypto::random_hex(8)?));
    backup_data(&tx.data_dir, &fresh)?;
    if tx.backup.exists() {
        fs::remove_dir_all(&tx.backup).map_err(|_| "备份清理失败")?;
    }
    fs::rename(fresh, &tx.backup).map_err(|_| "备份提交失败")?;
    let ready = tx.root.join("restart-ok.json");
    let _ = fs::remove_file(&ready);
    let attempt = (|| {
        verify_artifact(
            &tx.release.manifest.payload,
            "windows",
            &tx.staged,
            &tx.trust,
        )?;
        let incoming = tx
            .current
            .with_extension(format!("{}.new", crate::crypto::random_hex(8)?));
        let replace = (|| -> Result<()> {
            fs::copy(&tx.staged, &incoming).map_err(|_| "安装目录不可写")?;
            verify_artifact(
                &tx.release.manifest.payload,
                "windows",
                &incoming,
                &tx.trust,
            )?;
            fs::rename(&incoming, &tx.current).map_err(|_| "安装替换失败，请关闭其他研伴窗口")?;
            Ok(())
        })();
        if let Err(e) = replace {
            let _ = fs::remove_file(incoming);
            return Err(e);
        }
        let mut child = launch(&tx)?;
        if wait_marker(&ready, Duration::from_secs(40)) {
            return Ok(());
        }
        let _ = child.kill();
        let start = Instant::now();
        while start.elapsed() < Duration::from_secs(5) {
            if child.try_wait().ok().flatten().is_some() {
                break;
            }
            std::thread::sleep(Duration::from_millis(100));
        }
        Err("重启后的版本 / 数据 / Muse 验证未通过".into())
    })();
    match attempt {
        Ok(()) => {
            atomic_json(
                &tx.root.join("installed.json"),
                &serde_json::json!({"version":tx.version,"sha256":hash_file(&tx.current)?,"at_ms":super::now_ms()}),
            )?;
            // Keep exactly one previous executable; discard obsolete download parts.
            for e in fs::read_dir(&tx.root).map_err(|_| "更新缓存枚举失败")? {
                let e = e.map_err(|_| "更新缓存枚举失败")?;
                if e.path().extension().is_some_and(|x| x == "part") {
                    let _ = fs::remove_file(e.path());
                }
            }
            Ok(())
        }
        Err(error) => {
            if hash_file(&tx.current).ok().as_ref() != Some(&tx.previous_sha256) {
                restore(&tx)?;
            }
            #[cfg(windows)]
            refresh_registration(&tx.current, &tx.previous_version)?;
            atomic_json(
                &tx.root.join("rolled-back.json"),
                &serde_json::json!({"version":tx.previous_version,"failed_version":tx.version,"failed_manifest_sha256":hash_bytes(&canonical(&tx.release.manifest.payload)?),"reason":error}),
            )?;
            let _ = fs::remove_file(tx_path);
            launch(&tx)?;
            Err(error)
        }
    }
}
