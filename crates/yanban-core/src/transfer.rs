//! B33/B34 full data backup, export and staged import.
//!
//! The package deliberately excludes credential material (DPAPI vaults, tokens,
//! webhook keys) and sanitizes the SQLite provider environment rows. Restoring is
//! staged into `imports/<token>` and applied on the next process start, before
//! any store opens a database handle.
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::fs;
use std::io::Write;
use std::path::{Component, Path, PathBuf};

pub const TRANSFER_SCHEMA: u32 = 2;
const MAX_IMPORT_BYTES: u64 = 2 * 1024 * 1024 * 1024;
const MAX_IMPORT_FILES: usize = 20000;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TransferManifest {
    pub app: String,
    pub schema: u32,
    pub exported_at_ms: u64,
    pub source_version: String,
    pub contains: Vec<String>,
    pub files: BTreeMap<String, TransferFile>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TransferFile {
    pub sha256: String,
    pub size: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ImportPreview {
    pub token: String,
    pub schema: u32,
    pub source_version: String,
    pub exported_at_ms: u64,
    pub contains: Vec<String>,
    pub file_count: usize,
    pub total_bytes: u64,
    pub overwrite: Vec<String>,
    pub warnings: Vec<String>,
}

fn hash(bytes: &[u8]) -> String {
    format!("{:x}", Sha256::digest(bytes))
}

fn safe_rel(path: &str) -> Result<(), String> {
    if path.is_empty() || path.len() > 240 || path.contains('\\') || path.starts_with('/') {
        return Err(format!("导出包内路径无效：{path}"));
    }
    for part in path.split('/') {
        if part.is_empty() || part == "." || part == ".." || part.contains(':') {
            return Err(format!("导出包内路径越界：{path}"));
        }
    }
    Ok(())
}

fn add_bytes(
    zip: &mut zip::ZipWriter<fs::File>,
    manifest: &mut TransferManifest,
    name: &str,
    bytes: &[u8],
    options: zip::write::SimpleFileOptions,
) -> Result<(), String> {
    safe_rel(name)?;
    zip.start_file(name, options).map_err(|_| "写入导出文件失败")?;
    zip.write_all(bytes).map_err(|_| "写入导出文件失败")?;
    manifest.files.insert(name.into(), TransferFile { sha256: hash(bytes), size: bytes.len() as u64 });
    Ok(())
}

fn add_file(
    zip: &mut zip::ZipWriter<fs::File>,
    manifest: &mut TransferManifest,
    root: &Path,
    path: &Path,
    options: zip::write::SimpleFileOptions,
) -> Result<(), String> {
    let relative = path
        .strip_prefix(root)
        .map_err(|_| "导出路径越界")?
        .to_string_lossy()
        .replace('\\', "/");
    let bytes = fs::read(path).map_err(|_| format!("读取导出文件失败：{relative}"))?;
    add_bytes(zip, manifest, &relative, &bytes, options)
}

fn add_tree(
    zip: &mut zip::ZipWriter<fs::File>,
    manifest: &mut TransferManifest,
    root: &Path,
    directory: &Path,
    options: zip::write::SimpleFileOptions,
) -> Result<(), String> {
    let mut entries = fs::read_dir(directory)
        .map_err(|_| "读取导出目录失败")?
        .filter_map(Result::ok)
        .collect::<Vec<_>>();
    entries.sort_by_key(|entry| entry.file_name());
    for entry in entries {
        let path = entry.path();
        let Ok(metadata) = entry.metadata() else { continue };
        if metadata.is_dir() {
            let relative = path.strip_prefix(root).map_err(|_| "导出路径越界")?.to_string_lossy().replace('\\', "/");
            if relative == "skill-library-v1/repos" {
                continue;
            }
            add_tree(zip, manifest, root, &path, options)?;
        } else if metadata.is_file() {
            if metadata.len() > 512 * 1024 * 1024 {
                continue;
            }
            add_file(zip, manifest, root, &path, options)?;
        }
    }
    Ok(())
}

/// Flush WAL and produce a sanitized standalone database copy at `destination`.
pub fn sanitize_database(source: &Path, destination: &Path) -> Result<(), String> {
    if !source.exists() {
        return Ok(());
    }
    let _ = fs::remove_file(destination);
    let source_text = source.to_string_lossy().replace('\'', "''");
    let destination_text = destination.to_string_lossy().replace('\'', "''");
    let connection = rusqlite::Connection::open(source).map_err(|_| "打开数据库导出失败")?;
    connection
        .execute_batch(&format!("PRAGMA wal_checkpoint(TRUNCATE); VACUUM INTO '{destination_text}';"))
        .map_err(|_| "生成数据库导出副本失败")?;
    let _ = source_text;
    drop(connection);
    // Credential material never leaves the machine: blank every provider env
    // value while keeping the key name for easier re-authorization on import.
    let destination = rusqlite::Connection::open(destination).map_err(|_| "打开导出副本失败")?;
    let has_providers: bool = destination
        .query_row("SELECT 1 FROM sqlite_master WHERE type='table' AND name='providers'", [], |_| Ok(true))
        .unwrap_or(false);
    if !has_providers {
        return Ok(());
    }
    let rows = {
        let mut statement = destination.prepare("SELECT instance_id, env FROM providers").map_err(|_| "读取导出通道配置失败")?;
        let mapped = statement
            .query_map([], |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?)))
            .map_err(|_| "读取导出通道配置失败")?
            .filter_map(Result::ok)
            .collect::<Vec<_>>();
        mapped
    };
    for (id, env) in rows {
        let mut entries = serde_json::from_str::<Vec<serde_json::Value>>(&env).unwrap_or_default();
        for entry in &mut entries {
            if let Some(object) = entry.as_object_mut() {
                object.insert("value".into(), serde_json::Value::String(String::new()));
                object.insert("secret".into(), serde_json::Value::Bool(true));
            }
        }
        let scrubbed = serde_json::to_string(&entries).unwrap_or_else(|_| "[]".into());
        destination
            .execute("UPDATE providers SET env=?1 WHERE instance_id=?2", rusqlite::params![scrubbed, id])
            .map_err(|_| "清理导出通道配置失败")?;
    }
    let _ = destination.execute("PRAGMA wal_checkpoint(TRUNCATE);", []);
    Ok(())
}

fn write_settings_export(zip: &mut zip::ZipWriter<fs::File>, manifest: &mut TransferManifest, data_dir: &Path, options: zip::write::SimpleFileOptions) -> Result<(), String> {
    let path = data_dir.join("settings-v1").join("settings-v1.json");
    if !path.exists() {
        return Ok(());
    }
    let bytes = fs::read(&path).map_err(|_| "读取设置失败")?;
    let settings: crate::settings::Settings = serde_json::from_slice(&bytes).map_err(|_| "设置文件无法导出")?;
    let mut exported = settings.clone();
    // Keep real endpoint/model configuration (useful on the target machine) but
    // never ship executable bindings or credential environment references.
    for channel in exported.channels.values_mut() { channel.executable.clear(); channel.key_env.clear(); }
    for custom in exported.custom_channels.iter_mut() { custom.key_env.clear(); }
    let portable = serde_json::to_vec_pretty(&exported).map_err(|_| "设置序列化失败")?;
    add_bytes(zip, manifest, "settings-v1/settings-v1.json", &portable, options)?;
    Ok(())
}

fn write_ecosystem_export(zip: &mut zip::ZipWriter<fs::File>, manifest: &mut TransferManifest, data_dir: &Path, options: zip::write::SimpleFileOptions) -> Result<(), String> {
    let dir = data_dir.join("ecosystem-v1");
    if !dir.exists() {
        return Ok(());
    }
    let mut paths = fs::read_dir(&dir)
        .map_err(|_| "读取生态数据失败")?
        .filter_map(Result::ok)
        .map(|entry| entry.path())
        .filter(|path| path.extension().is_some_and(|ext| ext == "json"))
        .collect::<Vec<_>>();
    paths.sort();
    let mut snapshot = None;
    for path in paths.iter().rev().take(4) {
        if let Ok(bytes) = fs::read(path) {
            if let Ok(value) = serde_json::from_slice::<crate::ecosystem::EcosystemSnapshot>(&bytes) {
                snapshot = Some(value);
                break;
            }
        }
    }
    if let Some(snapshot) = snapshot {
        let store = crate::ecosystem::EcosystemStore::from_snapshot(snapshot)?;
        let portable = store.portable_snapshot();
        let bytes = serde_json::to_vec_pretty(&portable).map_err(|_| "生态数据序列化失败")?;
        // A fixed portable filename lets the importer merge connector switches
        // and installed skill metadata without depending on local rolling names.
        add_bytes(zip, manifest, "ecosystem-v1/portable-state.json", &bytes, options)?;
    }
    Ok(())
}

/// B34 export: preferences/personalization/memories/projects/sessions/schedules/
/// skills/connectors/knowledge metadata in one zip. Never contains secrets.
pub fn export_package(data_dir: &Path, destination_dir: &Path) -> Result<PathBuf, String> {
    fs::create_dir_all(destination_dir).map_err(|_| "无法创建导出目录")?;
    let stamp = chrono::Local::now().format("%Y%m%d-%H%M%S-%3f").to_string();
    let destination = destination_dir.join(format!("yanban-export-{stamp}.zip"));
    let file = fs::File::create(&destination).map_err(|_| "无法创建导出文件")?;
    let mut zip = zip::ZipWriter::new(file);
    let options = zip::write::SimpleFileOptions::default().compression_method(zip::CompressionMethod::Deflated);
    let mut manifest = TransferManifest {
        app: "研伴".into(),
        schema: TRANSFER_SCHEMA,
        exported_at_ms: crate::task6::now_ms(),
        source_version: crate::VERSION.to_string(),
        contains: vec![
            "preferences".into(), "personalization".into(), "memories".into(),
            "projects".into(), "sessions".into(), "schedules".into(),
            "installed_skills".into(), "connector_switches".into(),
            "knowledge_metadata".into(), "attachments".into(),
        ],
        files: BTreeMap::new(),
    };
    write_settings_export(&mut zip, &mut manifest, data_dir, options)?;
    let preferences_mirror = data_dir.join("preferences.json");
    if preferences_mirror.is_file() {
        add_file(&mut zip, &mut manifest, data_dir, &preferences_mirror, options)?;
    }
    write_ecosystem_export(&mut zip, &mut manifest, data_dir, options)?;
    for name in ["session-v1", "knowledge-v1", "skill-library-v1", "attachments", "library"] {
        let path = data_dir.join(name);
        if path.is_dir() {
            add_tree(&mut zip, &mut manifest, data_dir, &path, options)?;
        }
    }
    for name in ["long-term-memory.md", "onboarding-v1.json"] {
        let path = data_dir.join(name);
        if path.is_file() {
            add_file(&mut zip, &mut manifest, data_dir, &path, options)?;
        }
    }
    // Sanitized database copy: projects, memories, skill install log, schedules,
    // usage history and provider key names; provider secret values are blanked.
    let temp = data_dir.join("exports").join("yanban.db.tmp");
    if let Err(error) = sanitize_database(&data_dir.join("yanban.db"), &temp) {
        let _ = fs::remove_file(&temp);
        return Err(error);
    }
    if temp.is_file() {
        let bytes = fs::read(&temp).map_err(|_| "读取数据库导出副本失败")?;
        let result = add_bytes(&mut zip, &mut manifest, "yanban.db", &bytes, options);
        let _ = fs::remove_file(&temp);
        result?;
    }
    let manifest_bytes = serde_json::to_vec_pretty(&manifest).map_err(|_| "导出清单序列化失败")?;
    zip.start_file("manifest.json", options).map_err(|_| "写入导出清单失败")?;
    zip.write_all(&manifest_bytes).map_err(|_| "写入导出清单失败")?;
    zip.finish().map_err(|_| "完成导出文件失败")?;
    Ok(destination)
}

/// B33 pre-clear backup (same package format, stored under `backups/`).
pub fn backup_before_clear(data_dir: &Path) -> Result<PathBuf, String> {
    export_package(data_dir, &data_dir.join("backups"))
}

fn entry_is_allowed(name: &str) -> bool {
    matches!(
        name,
        "manifest.json" | "yanban.db" | "long-term-memory.md" | "onboarding-v1.json" | "preferences.json"
            | "settings-v1" | "ecosystem-v1" | "session-v1" | "knowledge-v1"
            | "skill-library-v1" | "attachments" | "library"
    )
}

/// Validate and stage an import package without touching live data.
pub fn stage_import(data_dir: &Path, bytes: &[u8]) -> Result<ImportPreview, String> {
    if bytes.len() as u64 > MAX_IMPORT_BYTES {
        return Err("导入包超过 2 GiB，已拒绝".into());
    }
    let reader = std::io::Cursor::new(bytes);
    let mut archive = zip::ZipArchive::new(reader).map_err(|_| "导入文件不是有效的 ZIP")?;
    if archive.len() > MAX_IMPORT_FILES {
        return Err("导入包文件数超过上限".into());
    }
    let manifest: TransferManifest = {
        let mut file = archive.by_name("manifest.json").map_err(|_| "导入包缺少 manifest.json")?;
        let mut text = Vec::new();
        std::io::Read::read_to_end(&mut file, &mut text).map_err(|_| "读取导入清单失败")?;
        serde_json::from_slice(&text).map_err(|_| "导入清单格式无效")?
    };
    if manifest.app != "研伴" || manifest.schema == 0 || manifest.schema > TRANSFER_SCHEMA {
        return Err("导入包版本不受支持".into());
    }
    let token = format!("{}-{}", crate::task6::now_ms(), crate::crypto::random_hex(8)?);
    let stage = data_dir.join("imports").join(&token);
    fs::create_dir_all(&stage).map_err(|_| "无法创建导入暂存目录")?;
    let mut total = 0u64;
    let mut overwrite = Vec::new();
    let mut warnings = Vec::new();
    let mut extracted = 0usize;
    let mut result = (|| -> Result<(), String> {
        for index in 0..archive.len() {
            let mut entry = archive.by_index(index).map_err(|_| "读取导入条目失败")?;
            let raw_name = entry.name().to_string();
            if raw_name.ends_with('/') {
                continue;
            }
            if raw_name == "manifest.json" {
                continue;
            }
            safe_rel(&raw_name)?;
            let top = raw_name.split('/').next().unwrap_or("");
            if !entry_is_allowed(top) {
                warnings.push(format!("已跳过非必要条目：{raw_name}"));
                continue;
            }
            total = total.saturating_add(entry.size());
            if total > MAX_IMPORT_BYTES {
                return Err("导入包解压后超过 2 GiB".into());
            }
            let target = stage.join(raw_name.replace('/', std::path::MAIN_SEPARATOR_STR));
            if let Some(parent) = target.parent() {
                fs::create_dir_all(parent).map_err(|_| "创建导入暂存子目录失败")?;
            }
            let mut output = fs::File::create(&target).map_err(|_| "写入导入暂存文件失败")?;
            std::io::copy(&mut entry, &mut output).map_err(|_| "写入导入暂存文件失败")?;
            extracted += 1;
            if let Some(info) = manifest.files.get(raw_name.as_str()) {
                let content = fs::read(&target).map_err(|_| "校验导入文件失败")?;
                if content.len() as u64 != info.size || hash(&content) != info.sha256 {
                    return Err(format!("导入包完整性校验失败：{raw_name}"));
                }
            }
        }
        for item in ["settings-v1", "ecosystem-v1", "session-v1", "knowledge-v1", "skill-library-v1", "yanban.db", "long-term-memory.md"] {
            if data_dir.join(item).exists() {
                overwrite.push(item.into());
            }
        }
        Ok(())
    })();
    if let Err(error) = &result {
        let _ = fs::remove_dir_all(&stage);
        result = Err(error.clone());
    }
    result?;
    if manifest.schema < TRANSFER_SCHEMA {
        warnings.push("旧版导出包：仅恢复可识别字段".into());
    }
    Ok(ImportPreview {
        token,
        schema: manifest.schema,
        source_version: manifest.source_version,
        exported_at_ms: manifest.exported_at_ms,
        contains: manifest.contains,
        file_count: extracted,
        total_bytes: total,
        overwrite,
        warnings,
    })
}

pub fn stage_import_path(data_dir: &Path, path: &Path) -> Result<ImportPreview, String> {
    let metadata = fs::metadata(path).map_err(|_| "读取导入文件失败")?;
    if metadata.len() as u64 > MAX_IMPORT_BYTES {
        return Err("导入包超过 2 GiB，已拒绝".into());
    }
    let bytes = fs::read(path).map_err(|_| "读取导入文件失败")?;
    stage_import(data_dir, &bytes)
}

/// Mark a staged package for restore on next start, after backing up current data.
pub fn prepare_import_apply(data_dir: &Path, token: &str) -> Result<(PathBuf, PathBuf), String> {
    if token.is_empty() || token.len() > 80 || !token.chars().all(|c| c.is_ascii_alphanumeric() || c == '-') {
        return Err("导入令牌无效".into());
    }
    let stage = data_dir.join("imports").join(token);
    if !stage.is_dir() {
        return Err("导入暂存已过期，请重新选择文件".into());
    }
    let backup = backup_before_clear(data_dir)?;
    let marker = data_dir.join("restore-pending.json");
    let payload = serde_json::json!({ "staging": stage.to_string_lossy(), "token": token, "created_at_ms": crate::task6::now_ms() });
    fs::write(&marker, serde_json::to_vec_pretty(&payload).map_err(|_| "写入恢复标记失败")?).map_err(|_| "写入恢复标记失败")?;
    Ok((backup, marker))
}

fn copy_dir_contents(source: &Path, destination: &Path) -> Result<(), String> {
    fs::create_dir_all(destination).map_err(|_| "创建恢复目标目录失败")?;
    for entry in fs::read_dir(source).map_err(|_| "读取恢复暂存目录失败")?.filter_map(Result::ok) {
        let path = entry.path();
        let target = destination.join(entry.file_name());
        if path.is_dir() {
            copy_dir_contents(&path, &target)?;
        } else if path.is_file() {
            fs::copy(&path, &target).map_err(|_| "恢复文件失败")?;
        }
    }
    Ok(())
}

/// Applies a pending import before any live store is opened.
pub fn apply_pending_restore(data_dir: &Path) -> Result<Option<PathBuf>, String> {
    let marker = data_dir.join("restore-pending.json");
    if !marker.exists() {
        return Ok(None);
    }
    let bytes = fs::read(&marker).map_err(|_| "读取恢复标记失败")?;
    let value: serde_json::Value = serde_json::from_slice(&bytes).map_err(|_| "恢复标记格式无效")?;
    let staging = PathBuf::from(value["staging"].as_str().ok_or("恢复标记缺少暂存路径")?);
    let imports = data_dir.join("imports").canonicalize().unwrap_or_else(|_| data_dir.join("imports"));
    let canonical = staging.canonicalize().map_err(|_| "恢复暂存目录已不存在")?;
    if !canonical.starts_with(&imports) {
        return Err("恢复暂存路径越界，已拒绝".into());
    }
    let entries = fs::read_dir(&canonical).map_err(|_| "读取恢复暂存目录失败")?.filter_map(Result::ok).collect::<Vec<_>>();
    for entry in entries {
        let name = entry.file_name().to_string_lossy().to_string();
        if !entry_is_allowed(&name) || name == "manifest.json" {
            continue;
        }
        let source = entry.path();
        let target = data_dir.join(&name);
        if target.exists() {
            if target.is_dir() {
                fs::remove_dir_all(&target).map_err(|_| format!("清理旧数据失败：{name}"))?;
            } else {
                fs::remove_file(&target).map_err(|_| format!("清理旧数据失败：{name}"))?;
            }
        }
        if name == "yanban.db" {
            for suffix in ["-wal", "-shm"] {
                let _ = fs::remove_file(data_dir.join(format!("yanban.db{suffix}")));
            }
            fs::copy(&source, &target).map_err(|_| "恢复数据库失败")?;
        } else if source.is_dir() {
            copy_dir_contents(&source, &target)?;
        } else {
            fs::copy(&source, &target).map_err(|_| "恢复文件失败")?;
        }
    }
    let _ = fs::remove_dir_all(&canonical);
    let _ = fs::remove_file(&marker);
    let logs = data_dir.join("logs");
    let _ = fs::create_dir_all(&logs);
    let _ = fs::OpenOptions::new().create(true).append(true).open(logs.join("restore.log")).and_then(|mut file| {
        writeln!(file, "{} restored {}", crate::task6::now_ms(), value["token"].as_str().unwrap_or(""))
    });
    Ok(Some(canonical))
}

/// Utility used by tests to verify path checks.
pub fn portable_relative_ok(path: &str) -> bool {
    Path::new(path).components().all(|part| matches!(part, Component::Normal(_)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn export_import_roundtrip_and_secrets_are_excluded() {
        let root = std::env::temp_dir().join(format!("yanban-transfer-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(root.join("settings-v1")).unwrap();
        fs::create_dir_all(root.join("session-v1")).unwrap();
        fs::create_dir_all(root.join("knowledge-v1")).unwrap();
        let mut settings = crate::settings::Settings::default();
        settings.language = "en".into();
        settings.proxy_mode = "manual".into();
        settings.proxy_url = "http://127.0.0.1:7890".into();
        settings.channels.insert("x".into(), crate::settings::ChannelPreference { key_env: "SECRET_NAME".into(), ..Default::default() });
        fs::write(root.join("settings-v1/settings-v1.json"), serde_json::to_vec(&settings).unwrap()).unwrap();
        fs::write(root.join("session-v1/session-1.json"), b"{\"tasks\":[]}").unwrap();
        let store = crate::task6::Task6Store::open(root.join("yanban.db")).unwrap();
        store.add_memory("hello", "manual", "user", "").unwrap();
        drop(store);
        let exported = export_package(&root, &root.join("exports")).unwrap();
        let bytes = fs::read(&exported).unwrap();
        let mut archive = zip::ZipArchive::new(std::io::Cursor::new(bytes.clone())).unwrap();
        let manifest: TransferManifest = serde_json::from_reader(archive.by_name("manifest.json").unwrap()).unwrap();
        assert_eq!(manifest.schema, TRANSFER_SCHEMA);
        assert!(archive.by_name("settings-v1/settings-v1.json").is_ok());
        let settings_bytes = {
            let mut file = archive.by_name("settings-v1/settings-v1.json").unwrap();
            let mut out = Vec::new();
            std::io::Read::read_to_end(&mut file, &mut out).unwrap();
            out
        };
        let exported_settings: crate::settings::Settings = serde_json::from_slice(&settings_bytes).unwrap();
        assert!(exported_settings.channels["x"].key_env.is_empty());
        assert!(!String::from_utf8_lossy(&bytes).contains("SECRET_NAME"));
        let preview = stage_import(&root, &bytes).unwrap();
        assert_eq!(preview.file_count, manifest.files.len());
        let marker = prepare_import_apply(&root, &preview.token).unwrap();
        assert!(marker.0.exists());
        let restored = apply_pending_restore(&root).unwrap();
        assert!(restored.is_some());
        let reopened = crate::task6::Task6Store::open(root.join("yanban.db")).unwrap();
        assert!(reopened.list_memories().unwrap().iter().any(|m| m.content == "hello"));
        drop(reopened);
        let _ = fs::remove_dir_all(root);
    }
}
