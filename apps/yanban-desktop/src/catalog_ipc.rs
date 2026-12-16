//! 第 4 项：云端目录 IPC —— 目录获取 / 按需下载 / 移除缓存 / 注入（专家·技能·连接器）。
//!
//! 这里只做「注入编排」：真正的解析复用 `core::catalog` 与现有 store
//! （专家 `experts::import_markdown` + `save_expert`；技能 `SkillLibrary::import_bytes`；
//! 连接器 `connectors::Config` + `ConnectorHub::save`），不重写。
//! 个人包在未接入微信账号前一律门控（个人包需登录（待接入微信账号）），不伪造可用。
use super::*;
use serde::Serialize;
use yanban_core::catalog::{CatalogEntry, CatalogStore, DEFAULT_CATALOG_URL};

#[derive(Serialize)]
pub struct CatalogItemView {
    pub id: String,
    pub kind: String,
    pub name: String,
    pub description: String,
    pub category: String,
    pub version: String,
    pub license: String,
    pub size: u64,
    pub visibility: String,
    /// absent | partial | downloaded
    pub state: String,
    /// 个人包门控：未接入账号时无法下载/使用。
    pub personal_gated: bool,
    /// 门控/受限原因（可空）。
    pub reason: String,
}

#[derive(Serialize)]
pub struct CatalogView {
    pub url: String,
    /// remote | cache | none
    pub source: String,
    pub message: String,
    pub personal_available: bool,
    pub item_count: usize,
    pub items: Vec<CatalogItemView>,
}

#[derive(Serialize)]
pub struct CatalogUseResult {
    pub kind: String,
    pub message: String,
}

fn gate_reason() -> &'static str {
    "个人包需登录（待接入微信账号）"
}

fn build_view(store: &CatalogStore, url: &str, source: &str, message: String) -> CatalogView {
    let personal_available = false; // 微信账号登录待接入：个人包一律门控。
    let mut items = Vec::new();
    if let Some(manifest) = store.cached_manifest() {
        for entry in &manifest.entries {
            // 公开且许可白名单，或 personal（门控展示）。许可不合规的伪公开条目客户端也过滤。
            if !(entry.is_public() || entry.is_personal()) {
                continue;
            }
            let state = match store.state(entry) {
                yanban_core::catalog::DownloadState::Absent => "absent",
                yanban_core::catalog::DownloadState::Partial => "partial",
                yanban_core::catalog::DownloadState::Downloaded => "downloaded",
            };
            let gated = entry.is_personal() && !personal_available;
            items.push(CatalogItemView {
                id: entry.id.clone(),
                kind: entry.kind.clone(),
                name: entry.name.clone(),
                description: entry.description.clone(),
                category: entry.category.clone(),
                version: entry.version.clone(),
                license: entry.license.clone(),
                size: entry.size,
                visibility: entry.visibility.clone(),
                state: state.to_string(),
                personal_gated: gated,
                reason: if gated { gate_reason().to_string() } else { String::new() },
            });
        }
    }
    CatalogView {
        url: url.to_string(),
        source: source.to_string(),
        message,
        personal_available,
        item_count: items.len(),
        items,
    }
}

#[tauri::command]
pub fn catalog_settings() -> CatalogView {
    CatalogView {
        url: DEFAULT_CATALOG_URL.to_string(),
        source: "none".into(),
        message: "配置云端目录地址后获取；目录不可达时仍可从本地导入专家/技能/连接器。".into(),
        personal_available: false,
        item_count: 0,
        items: Vec::new(),
    }
}

#[tauri::command]
pub fn catalog_default_url() -> String {
    DEFAULT_CATALOG_URL.to_string()
}

/// 从当前内存/磁盘缓存的清单构建视图（不发网络请求）。
#[tauri::command]
pub fn catalog_view(services: tauri::State<'_, Services>) -> Result<CatalogView, String> {
    let store = &services.eco.catalog;
    let cached = store.cached_manifest().is_some();
    Ok(build_view(
        store,
        DEFAULT_CATALOG_URL,
        if cached { "cache" } else { "none" },
        if cached {
            "已载入本地缓存目录".to_string()
        } else {
            "尚无目录，请点击「获取目录」".to_string()
        },
    ))
}

/// 获取目录（网络 + 重试）；不可达时回退到上次缓存并如实标注。
#[tauri::command]
pub async fn catalog_fetch(
    url: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<CatalogView, String> {
    let target = url.unwrap_or_else(|| DEFAULT_CATALOG_URL.to_string());
    let eco = services.eco.clone();
    let url_for_task = target.clone();
    let result = tauri::async_runtime::spawn_blocking(move || {
        eco.catalog.fetch_manifest(&url_for_task)
    })
    .await
    .map_err(|_| "目录获取任务中断")?;
    match result {
        Ok(manifest) => {
            let store = &services.eco.catalog;
            let view = build_view(
                store,
                &target,
                "remote",
                format!("目录获取成功，共 {} 条", manifest.entries.len()),
            );
            let _ = services.app.emit("catalog-updated", ());
            Ok(view)
        }
        Err(err) => {
            // 如实报错；若存在缓存则回退展示并标注。
            let store = &services.eco.catalog;
            if store.cached_manifest().is_some() {
                let mut view = build_view(
                    store,
                    &target,
                    "cache",
                    format!("目录不可达，展示上次缓存；可本地导入。原因：{err}"),
                );
                view.url = target;
                Ok(view)
            } else {
                Err(format!("目录不可达，请检查网络或改用本地导入：{err}"))
            }
        }
    }
}

fn find_entry(store: &CatalogStore, id: &str) -> Result<CatalogEntry, String> {
    store
        .cached_manifest()
        .ok_or_else(|| "请先获取云端目录".to_string())?
        .find(id)
        .cloned()
        .ok_or_else(|| format!("找不到条目：{id}"))
}

/// 按需下载一条 entry（流式 + SHA256 + Range 断点 + 重试 + 缓存命中）。
#[tauri::command]
pub async fn catalog_download(
    entry_id: String,
    services: tauri::State<'_, Services>,
) -> Result<CatalogView, String> {
    let eco = services.eco.clone();
    let id = entry_id.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let entry = find_entry(&eco.catalog, &id)?;
        if entry.is_personal() {
            return Err(gate_reason().to_string());
        }
        eco.catalog.download(&entry).map(|_| ())
    })
    .await
    .map_err(|_| "下载任务中断")??;
    let _ = services.app.emit("catalog-updated", ());
    Ok(build_view(
        &services.eco.catalog,
        DEFAULT_CATALOG_URL,
        "cache",
        "下载完成".to_string(),
    ))
}

/// 移除缓存（载荷与断点文件）。
#[tauri::command]
pub async fn catalog_remove(
    entry_id: String,
    services: tauri::State<'_, Services>,
) -> Result<CatalogView, String> {
    let eco = services.eco.clone();
    let id = entry_id.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let entry = find_entry(&eco.catalog, &id)?;
        eco.catalog.remove(&entry)
    })
    .await
    .map_err(|_| "移除任务中断")??;
    Ok(build_view(
        &services.eco.catalog,
        DEFAULT_CATALOG_URL,
        "cache",
        "已移除缓存".to_string(),
    ))
}

/// 注入一条已下载（或需现场下载）的 entry 到现有 store。
#[tauri::command]
pub async fn catalog_use(
    entry_id: String,
    services: tauri::State<'_, Services>,
) -> Result<CatalogUseResult, String> {
    let eco = services.eco.clone();
    let id = entry_id.clone();
    // 需要在阻塞线程里完成下载/读取，再回到主流程做注入（注入涉及 eco.update / connectors.save）。
    let (entry, bytes) = tauri::async_runtime::spawn_blocking(move || {
        let entry = find_entry(&eco.catalog, &id)?;
        if entry.is_personal() {
            return Err(gate_reason().to_string());
        }
        if !eco.catalog.is_cached(&entry) {
            eco.catalog.download(&entry)?;
        }
        let bytes = eco.catalog.read_cached(&entry)?;
        Ok::<(CatalogEntry, Vec<u8>), String>((entry, bytes))
    })
    .await
    .map_err(|_| "注入任务中断")??;

    match entry.kind() {
        Some(yanban_core::catalog::CatalogKind::Expert) => {
            let expert = core::catalog::expert_from_bytes(&entry.entry, &bytes)?;
            let exists = services
                .eco
                .snapshot()?
                .custom_experts
                .iter()
                .any(|e| e.id == expert.id);
            let name = expert.name.clone();
            services
                .eco
                .update(|store| store.save_expert(expert.clone(), exists))?;
            let _ = services.app.emit("ecosystem-updated", ());
            Ok(CatalogUseResult {
                kind: "expert".into(),
                message: format!("已注入专家「{name}」，可在专家库「我的专家」中使用"),
            })
        }
        Some(yanban_core::catalog::CatalogKind::Skill) => {
            let item = services
                .eco
                .skills
                .import_bytes(&entry.entry, &bytes, ecosystem::now_ms())?;
            let install = services.eco.update(|store| store.install_skill(item.clone(), false));
            if let Err(e) = install {
                let _ = services.eco.skills.remove_package(&item);
                return Err(e);
            }
            let _ = services.app.emit("ecosystem-updated", ());
            Ok(CatalogUseResult {
                kind: "skill".into(),
                message: format!("已注入技能「{}」", item.skill.name),
            })
        }
        Some(yanban_core::catalog::CatalogKind::Connector) => {
            let config = core::catalog::connector_config(&entry)?;
            let name = config.name.clone();
            services.eco.connectors.save(config).await?;
            let _ = services.app.emit("connector-updated", ());
            Ok(CatalogUseResult {
                kind: "connector".into(),
                message: format!("已写入连接器「{name}」配置，请测试连接验证真实状态"),
            })
        }
        None => Err("条目类型待接入".into()),
    }
}
