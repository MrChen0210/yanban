use std::{fs, path::PathBuf, sync::Mutex, time::{SystemTime, UNIX_EPOCH}};
use crate::ecosystem::{EcosystemSnapshot, EcosystemStore, LibraryItem, ScheduledTask, Selection};

static SNAPSHOT_SEQUENCE: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(1);

/// Platform-neutral name used by Android and future shells.
pub type EcosystemStorage = DesktopEcosystem;

pub struct DesktopEcosystem {
    store: Mutex<EcosystemStore>,
    directory: PathBuf,
    pub skills: crate::skill_store::SkillLibrary,
    pub local_reviews: crate::local_experts::ScriptReviews,
    pub permissions: std::sync::Arc<crate::permission::PermissionGate>,
    pub connectors: std::sync::Arc<crate::connector_store::ConnectorHub>,
    pub catalog: crate::catalog::CatalogStore,
}

impl DesktopEcosystem {
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        fs::create_dir_all(&directory).map_err(|error| format!("创建生态数据目录失败：{}", error.kind()))?;
        let mut paths = fs::read_dir(&directory).map_err(|error| format!("读取生态数据目录失败：{}", error.kind()))?
            .filter_map(Result::ok).map(|entry| entry.path())
            .filter(|path| path.extension().is_some_and(|extension| extension == "json"))
            .collect::<Vec<_>>();
        paths.sort();
        let mut loaded = None;
        for path in paths.iter().rev().take(4) {
            if let Ok(bytes) = fs::read(path) {
                if let Ok(snapshot) = serde_json::from_slice::<EcosystemSnapshot>(&bytes) {
                    if !(1..=crate::ecosystem::ECOSYSTEM_SCHEMA_VERSION).contains(&snapshot.schema_version) {
                        return Err(format!("生态数据版本 {} 暂不支持；原始快照已保留。", snapshot.schema_version));
                    }
                    if let Ok(store) = EcosystemStore::from_snapshot(snapshot) { loaded = Some(store); break; }
                }
            }
        }
        let needs_initial_snapshot = loaded.is_none();
        let skill_root = directory.parent().unwrap_or(&directory).join("skill-library-v1");
        let permissions=std::sync::Arc::new(crate::permission::PermissionGate::open(directory.parent().unwrap_or(&directory).join("permission-v1"), crate::permission::PermissionMode::FullAccess)?);
        let connectors=std::sync::Arc::new(crate::connector_store::ConnectorHub::open_with_permissions(directory.parent().unwrap_or(&directory).join("connectors-v1"), permissions.clone())?);
        let catalog=crate::catalog::CatalogStore::open(directory.parent().unwrap_or(&directory).join("catalog-cache-v1"))?;
        let this = Self { store: Mutex::new(loaded.unwrap_or_default()), skills:crate::skill_store::SkillLibrary::open(skill_root)?, local_reviews:Default::default(), permissions, connectors, catalog, directory };
        if needs_initial_snapshot { this.persist(&this.store.lock().map_err(|_| "生态状态不可用")?.snapshot())?; }
        Ok(this)
    }

    pub fn snapshot(&self) -> Result<EcosystemSnapshot, String> {
        Ok(self.store.lock().map_err(|_| "生态状态不可用")?.snapshot())
    }

    /// 生态数据目录（任务23：记忆/定时运行记录等与核心共享同一数据根）。
    pub fn directory(&self) -> &std::path::Path {
        &self.directory
    }

    pub fn store_library_search(&self, query: &str) -> Result<Vec<LibraryItem>, String> {
        Ok(self.store.lock().map_err(|_| "生态状态不可用")?.search_library(query))
    }

    pub fn update<T>(&self, mutate: impl FnOnce(&mut EcosystemStore) -> Result<T, String>) -> Result<T, String> {
        let mut current = self.store.lock().map_err(|_| "生态状态不可用")?;
        let mut next = current.clone();
        let result = mutate(&mut next)?;
        let snapshot = next.snapshot();
        self.persist(&snapshot)?;
        *current = next;
        Ok(result)
    }

    pub fn skill_directives(&self, selection: &Selection, scopes: &[String], prompt: &str) -> Result<String, String> {
        let store = self.store.lock().map_err(|_| "生态状态不可用")?;
        store.skill_directives(selection, scopes, prompt)
    }

    pub fn task_context(&self, selection: &Selection, library_ids: &[String]) -> Result<String, String> {
        let store = self.store.lock().map_err(|_| "生态状态不可用")?;
        let directives = store.directives(selection)?;
        let library = store.context_for(library_ids)?;
        let view=self.connectors.view("default-project", "")?;
        let mut text=directives+library.as_str();
        for id in &selection.connector_ids {
            let card=view.cards.iter().find(|c|c.entry.id==*id).ok_or("所选连接器已删除，请重新选择")?;
            text.push_str(&format!("\n连接器「{}」实时状态：{}。工具权限在请求时重新检查。",card.entry.name,card.status.label()));
        }
        Ok(text)
    }

    pub fn add_library(&self, name: String, text: String, path: Option<String>, project_id: Option<String>, now_ms: u64) -> Result<LibraryItem, String> {
        let path = path.unwrap_or_default();
        let project = project_id
            .filter(|p| !p.trim().is_empty())
            .unwrap_or_else(|| "default-project".into());
        let source = if path.trim().is_empty() { "imported-text-file".to_string() } else { "imported-folder".to_string() };
        self.update(|store| store.add_library_document(project, name, source, path, String::new(), text, now_ms))
    }

    /// Provenance-tagged full-text/vector hits for the library panel search box.
    pub fn library_search_hits(&self, query: &str, limit: usize) -> Result<Vec<crate::knowledge::LibraryHit>, String> {
        let items = self.store.lock().map_err(|_| "生态状态不可用")?.snapshot().library;
        crate::knowledge::search_hits(&items, query, limit)
    }

    /// Base task context (explicitly selected items + directives + connector
    /// state) plus auto-retrieved, source-tagged snippets relevant to this
    /// conversation turn. This is how the assistant cites local material it was
    /// not explicitly handed.
    pub fn auto_context(&self, selection: &Selection, library_ids: &[String], message: &str) -> Result<String, String> {
        let base = self.task_context(selection, library_ids)?;
        let items = self.store.lock().map_err(|_| "生态状态不可用")?.snapshot().library;
        let extra = crate::knowledge::library_context(&items, message, 5)?;
        Ok(base + extra.as_str())
    }

    pub fn add_schedule(&self, prompt: String, timezone: String, run_at_ms: u64, selection: Selection, library_ids: Vec<String>) -> Result<ScheduledTask, String> {
        self.update(|store| store.add_schedule("default-project".into(), prompt, timezone, run_at_ms, selection, library_ids))
    }

    pub fn claim_due(&self, now_ms: u64) -> Result<Vec<ScheduledTask>, String> {
        let mut current = self.store.lock().map_err(|_| "生态状态不可用")?;
        let mut next = current.clone();
        let due = next.claim_due(now_ms);
        if due.is_empty() { return Ok(due); }
        self.persist(&next.snapshot())?;
        *current = next;
        Ok(due)
    }

    pub fn complete_schedule(&self, id: &str, result: &Result<String, String>) -> Result<(), String> {
        self.update(|store| store.complete_schedule(id, result))
    }

    fn persist(&self, snapshot: &EcosystemSnapshot) -> Result<(), String> {
        let bytes = serde_json::to_vec(snapshot).map_err(|_| "序列化生态数据失败")?;
        if bytes.len() > 16 * 1024 * 1024 { return Err("生态数据超过 16 MiB 限额".into()); }
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        let sequence = SNAPSHOT_SEQUENCE.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let stem = format!("state-{stamp:032x}-{}-{sequence:016x}", std::process::id());
        let temp = self.directory.join(format!("{stem}.tmp"));
        let final_path = self.directory.join(format!("{stem}.json"));
        let result = (|| {
            use std::io::Write;
            let mut file = fs::OpenOptions::new().write(true).create_new(true).open(&temp).map_err(|error| format!("创建生态快照失败：{}", error.kind()))?;
            file.write_all(&bytes).map_err(|error| format!("写入生态快照失败：{}", error.kind()))?;
            file.sync_all().map_err(|error| format!("同步生态快照失败：{}", error.kind()))?;
            fs::rename(&temp, &final_path).map_err(|error| format!("提交生态快照失败：{}", error.kind()))?;
            Ok(())
        })();
        if result.is_err() { let _ = fs::remove_file(&temp); return result; }
        let mut snapshots = fs::read_dir(&self.directory).map_err(|error| format!("读取生态快照列表失败：{}", error.kind()))?
            .filter_map(Result::ok).map(|entry| entry.path())
            .filter(|path| path.extension().is_some_and(|extension| extension == "json"))
            .collect::<Vec<_>>();
        snapshots.sort();
        for old in snapshots.iter().take(snapshots.len().saturating_sub(4)) { let _ = fs::remove_file(old); }
        Ok(())
    }
}

pub fn now_ms() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis().min(u64::MAX as u128) as u64
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::ecosystem::ConnectorStatus;

    fn temp_dir() -> PathBuf {
        let stamp = SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_nanos();
        std::env::temp_dir().join(format!("yanban-eco-test-{stamp:x}"))
    }

    #[test]
    fn desktop_snapshot_roundtrip_keeps_selection_library_and_local_probe() {
        let directory=temp_dir();
        let store=DesktopEcosystem::open(directory.clone()).unwrap();
        store.update(|state| state.set_selection(Selection{expert_id:"coder".into(),skill_ids:vec!["deep-research".into()],connector_ids:vec![]})).unwrap();
        store.add_library("notes.md".into(),"可供任务检索的本地资料".into(),None,None,100).unwrap();
        store.update(|state| { assert_eq!(state.probe_filesystem(".",101).status,ConnectorStatus::Connected); Ok(()) }).unwrap();
        drop(store);
        let reopened=DesktopEcosystem::open(directory.clone()).unwrap();
        let snapshot=reopened.snapshot().unwrap();
        assert_eq!(snapshot.selection.expert_id,"coder");
        assert_eq!(snapshot.library.len(),1);
        assert_eq!(snapshot.connectors.iter().find(|c|c.connector_id=="filesystem").unwrap().status,ConnectorStatus::Connected);
        std::fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn portable_sync_snapshot_does_not_include_a_local_directory_path() {
        let directory=temp_dir();
        let store=DesktopEcosystem::open(directory.clone()).unwrap();
        store.update(|state| { state.probe_filesystem(".",101); Ok(()) }).unwrap();
        let serialized=serde_json::to_string(&store.snapshot().unwrap().connectors).unwrap();
        assert!(serialized.contains("local_path")); // Local app storage retains its device mapping.
        let portable=store.update(|state| Ok(state.portable_snapshot())).unwrap();
        let serialized=serde_json::to_string(&portable.connectors).unwrap();
        assert!(!serialized.contains("local_path"));
        assert!(serialized.contains("unconfigured"));
        std::fs::remove_dir_all(directory).unwrap();
    }

    #[test]
    fn folder_import_keeps_structure_across_reopen_and_auto_context_cites_source() {
        let directory = temp_dir();
        let store = DesktopEcosystem::open(directory.clone()).unwrap();
        // A folder maps to ONE project; inner paths are preserved.
        store.add_library("README.md".into(), "项目说明，包含部署步骤。".into(), Some("docs/README.md".into()), Some("myproj".into()), 10).unwrap();
        let item = store.add_library("network.md".into(), "网络失败排查：检查 DNS 与代理；检索性能依赖索引分块。".into(), Some("notes/network.md".into()), Some("myproj".into()), 11).unwrap();
        assert_eq!(item.project_id, "myproj");
        assert_eq!(item.path, "notes/network.md");
        assert_eq!(item.source, "imported-folder");
        // Search returns provenance.
        let hits = store.library_search_hits("网络失败 检索性能", 5).unwrap();
        assert!(hits.iter().any(|h| h.source == "imported-folder" && h.item_id == item.item_id));
        // Auto context attaches a source-tagged block for a real question.
        let ctx = store.auto_context(&Selection::default(), &[], "如何排查网络失败与检索性能问题").unwrap();
        assert!(ctx.contains("<yanban-资料库自动检索>"));
        assert!(ctx.contains("《network.md》"));
        assert!(ctx.contains("来源：imported-folder"));
        drop(store);
        // Cross-restart retention: the folder project + inner path survive.
        let reopened = DesktopEcosystem::open(directory.clone()).unwrap();
        let lib = reopened.snapshot().unwrap().library;
        assert_eq!(lib.len(), 2);
        assert!(lib.iter().any(|i| i.project_id == "myproj" && i.path == "notes/network.md"));
        std::fs::remove_dir_all(directory).unwrap();
    }
}

