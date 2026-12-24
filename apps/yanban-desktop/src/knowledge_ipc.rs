//! Task 10 knowledge-base Tauri commands: local SQLite FTS5 index, watched
//! folders, conversation ingestion with conflict confirmation, daily reports
//! and honest embedding/OCR status.

use crate::Services;
use serde::Serialize;
use serde_json::json;
use std::path::Path;
use std::time::Duration;
use tauri::{Emitter, Manager};
use yanban_core::knowledge_store::{
    extract_fact_candidates, facts_conflict, text_similarity, ConflictView, EmbeddingModelView,
    IngestLogView, KnowledgeItemView, KnowledgeSearchResult, KnowledgeStatusView,
    OrganizeReportView, WatchedFileView, WatchFolderView,
};

#[derive(Serialize)]
pub struct ScanSummary {
    pub folders: usize,
    pub indexed: usize,
    pub errors: Vec<String>,
}

#[tauri::command]
pub fn knowledge_status(services: tauri::State<'_, Services>) -> Result<KnowledgeStatusView, String> {
    services.knowledge.status()
}

#[tauri::command]
pub fn knowledge_extraction_status(services: tauri::State<'_, Services>) -> Result<serde_json::Value, String> {
    let preferences = services.executor.models.settings.get().unwrap_or_default();
    let snapshot = services.executor.models.snapshot()?;
    let preferred = snapshot
        .channels
        .iter()
        .find(|channel| channel.id == preferences.default_channel && channel.usable() && channel.models.iter().any(|model| model.id == preferences.default_model));
    let fallback = snapshot.channels.iter().find(|channel| channel.usable() && !channel.models.is_empty());
    let (available, channel, model, reason) = if let Some(found) = preferred {
        (true, found.id.clone(), preferences.default_model.clone(), "当前已配置模型可用于对话抽取".to_string())
    } else if let Some(found) = fallback {
        (true, found.id.clone(), found.models[0].id.clone(), "已保存通道不可用，将使用当前可用模型".to_string())
    } else {
        (false, preferences.default_channel.clone(), preferences.default_model.clone(), "抽取不可用：当前没有可用模型通道".to_string())
    };
    Ok(json!({ "available": available, "channel": channel, "model": model, "reason": reason }))
}

#[tauri::command]
pub fn knowledge_list(query: Option<String>, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<KnowledgeItemView>, String> {
    services.knowledge.list_items(query.as_deref().unwrap_or(""), limit.unwrap_or(200))
}

#[tauri::command]
pub fn knowledge_search(query: String, limit: Option<usize>, project_id: Option<String>, include_conversation: Option<bool>, services: tauri::State<'_, Services>) -> Result<KnowledgeSearchResult, String> {
    services.knowledge.search(&query, limit.unwrap_or(20), project_id.as_deref(), include_conversation.unwrap_or(true))
}

#[tauri::command]
pub async fn knowledge_pick_folder() -> Result<Option<String>, String> {
    tauri::async_runtime::spawn_blocking(|| crate::artifacts_ipc::pick_folder_dialog("选择要关注的文件夹"))
        .await
        .map_err(|_| "文件夹选择器不可用".to_string())?
}

#[tauri::command]
pub fn knowledge_add_folder(path: String, services: tauri::State<'_, Services>) -> Result<WatchFolderView, String> {
    let view = services.knowledge.add_folder(&path)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(view)
}

#[tauri::command]
pub fn knowledge_remove_folder(folder_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.knowledge.remove_folder(&folder_id)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(())
}

#[tauri::command]
pub fn knowledge_folders(services: tauri::State<'_, Services>) -> Result<Vec<WatchFolderView>, String> {
    services.knowledge.folders()
}

#[tauri::command]
pub fn knowledge_files(folder_id: Option<String>, services: tauri::State<'_, Services>) -> Result<Vec<WatchedFileView>, String> {
    services.knowledge.watched_files(folder_id.as_deref())
}

#[tauri::command]
pub fn knowledge_scan_now(services: tauri::State<'_, Services>) -> Result<ScanSummary, String> {
    let folders = services.knowledge.folders()?;
    let mut indexed = 0usize;
    let mut errors = Vec::new();
    for folder in &folders {
        match services.knowledge.scan_folder(&folder.id) {
            Ok(count) => indexed += count,
            Err(error) => errors.push(format!("{}：{error}", folder.path)),
        }
    }
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(ScanSummary { folders: folders.len(), indexed, errors })
}

/// Upload a real document into the shared library/knowledge index. The text is
/// extracted by the existing Rust document pipeline (PDF/DOCX/XLSX/PPTX/...)
/// and the original file is not modified.
#[tauri::command]
pub fn knowledge_import_document(name: String, base64: String, project_id: Option<String>, services: tauri::State<'_, Services>) -> Result<KnowledgeItemView, String> {
    let bytes = yanban_core::documents::decode(&base64)?;
    let document = yanban_core::documents::read(&name, &bytes)?;
    let text = document.text();
    if text.trim().is_empty() {
        return Err("该文档未提取到文本（扫描件需OCR），未建立索引".into());
    }
    let item = services.eco.add_library(name, text, None, project_id, yanban_core::knowledge_store::now_ms())?;
    services
        .knowledge
        .add_library_item(&item.item_id, &item.name, &item.source, &item.path, &item.category, &item.text, item.updated_at_ms)
}

#[tauri::command]
pub fn knowledge_add_item(name: String, content: String, level: Option<String>, project_id: Option<String>, services: tauri::State<'_, Services>) -> Result<KnowledgeItemView, String> {
    let item = services.knowledge.add_manual_item(&name, &content, level.as_deref().unwrap_or("user"), project_id.as_deref().unwrap_or(""))?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(item)
}

#[tauri::command]
pub fn knowledge_delete_item(item_id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.knowledge.delete_item(&item_id)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(())
}

#[tauri::command]
pub fn knowledge_conflicts(include_resolved: Option<bool>, services: tauri::State<'_, Services>) -> Result<Vec<ConflictView>, String> {
    services.knowledge.conflicts(include_resolved.unwrap_or(false))
}

#[tauri::command]
pub fn knowledge_resolve_conflict(id: i64, keep_new: bool, services: tauri::State<'_, Services>) -> Result<(), String> {
    let conflict = services.knowledge.conflict(id)?.ok_or("找不到待确认冲突")?;
    if conflict.status != "pending" {
        return Err("该冲突已处理".into());
    }
    if keep_new {
        if conflict.old_memory_id > 0 {
            let _ = services.task6.update_memory(conflict.old_memory_id, &conflict.new_content);
        } else if !conflict.old_item_id.is_empty() {
            let _ = services.knowledge.delete_item(&conflict.old_item_id);
        }
        let level = if conflict.level == "project" { "project" } else { "user" };
        let project = if level == "project" { conflict.project_id.as_str() } else { "" };
        let source = if conflict.source.trim().is_empty() { "冲突处理：保留新" } else { conflict.source.as_str() };
        services.task6.add_memory(&conflict.new_content, source, level, project)?;
        services.knowledge.add_memory_item(&conflict.new_content, level, project, source, 0, 1.0)?;
    }
    services.knowledge.resolve_conflict(id, keep_new)?;
    crate::auth_ipc::kick_sync_for(&services);
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(())
}

#[tauri::command]
pub fn knowledge_organize_now(services: tauri::State<'_, Services>) -> Result<OrganizeReportView, String> {
    let memories_merged = services.task6.dedupe_memories().unwrap_or(0);
    let mut report = services.knowledge.organize("手动触发")?;
    if memories_merged > 0 {
        report.stats.memories_merged = memories_merged;
        report.summary.push_str(&format!(" 本地记忆去重 {memories_merged} 条。"));
    }
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(report)
}

#[tauri::command]
pub fn knowledge_reports(limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<OrganizeReportView>, String> {
    services.knowledge.reports(limit.unwrap_or(30))
}

#[tauri::command]
pub fn knowledge_schedule_get(services: tauri::State<'_, Services>) -> Result<String, String> {
    Ok(services.knowledge.organize_time())
}

#[tauri::command]
pub fn knowledge_schedule_set(time: String, services: tauri::State<'_, Services>) -> Result<String, String> {
    services.knowledge.set_organize_time(&time)?;
    Ok(services.knowledge.organize_time())
}

#[tauri::command]
pub fn knowledge_set_auto_ingest(enabled: bool, services: tauri::State<'_, Services>) -> Result<bool, String> {
    services.knowledge.set_auto_ingest(enabled)?;
    Ok(services.knowledge.auto_ingest())
}

#[tauri::command]
pub fn knowledge_ingest_logs(limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Vec<IngestLogView>, String> {
    services.knowledge.ingest_logs(limit.unwrap_or(50))
}

/// 任务24 ONNX 下载修复：此前只走 huggingface.co 直连（应用按代理设置直连时
/// 该域名连接超时，GUI 内下载被阻断），且整包进内存、无续传、非原子写。
/// 现在：hf-mirror 镜像优先、官方源兜底，.part + HTTP Range 断点续传，
/// 流式写盘并同步算 SHA256，校验后原子 rename。
fn mirror_first(url: &str) -> Vec<String> {
    let mut urls = Vec::new();
    if let Some(rest) = url.strip_prefix("https://huggingface.co/") {
        urls.push(format!("https://hf-mirror.com/{rest}"));
    }
    urls.push(url.to_string());
    urls
}

async fn download_resumable(
    client: &reqwest::Client,
    url: &str,
    destination: &Path,
    max_bytes: u64,
) -> Result<String, String> {
    use sha2::Digest as _;
    let part = destination.with_extension("part");
    let mut last_error = String::from("下载源不可用");
    // 每源重试两次：镜像偶发 429/连接超时，断点文件保留，重试即续传。
    for source in mirror_first(url).iter().flat_map(|u| [u.clone(), u.clone()]) {
        let existing = std::fs::metadata(&part).map(|meta| meta.len()).unwrap_or(0);
        let mut request = client.get(&source);
        if existing > 0 {
            request = request.header(reqwest::header::RANGE, format!("bytes={existing}-"));
        }
        let mut response = match request.send().await {
            Ok(response) => response,
            Err(error) => {
                let mut causes = String::new();
                let mut source = std::error::Error::source(&error);
                while let Some(cause) = source {
                    causes.push_str(" / ");
                    causes.push_str(&cause.to_string());
                    source = cause.source();
                }
                let detail = format!("{}{}", error.without_url(), causes);
                last_error = format!("下载失败：{detail}");
                continue;
            }
        };
        if response.status() == reqwest::StatusCode::RANGE_NOT_SATISFIABLE && existing > 0 {
            // .part 已是完整文件或已失效：清掉后从镜像源重下一次。
            let _ = std::fs::remove_file(&part);
            last_error = "断点续传范围无效，已清除残包请重试".into();
            continue;
        }
        if !response.status().is_success() {
            last_error = format!("下载失败：HTTP {}", response.status());
            continue;
        }
        let append = existing > 0 && response.status() == reqwest::StatusCode::PARTIAL_CONTENT;
        if append {
            if let Some(range) = response
                .headers()
                .get(reqwest::header::CONTENT_RANGE)
                .and_then(|value| value.to_str().ok())
            {
                let expected_prefix = format!("bytes {existing}-");
                if !range.starts_with(&expected_prefix) {
                    let _ = std::fs::remove_file(&part);
                    last_error = "断点续传范围不匹配，已清除残包请重试".into();
                    continue;
                }
            }
        }
        let expected_total = response
            .content_length()
            .map(|length| if append { existing.saturating_add(length) } else { length });
        let mut written = if append { existing } else { 0 };
        if written > max_bytes {
            let _ = std::fs::remove_file(&part);
            return Err(format!("文件超过 {}MiB 上限，已拒绝下载", max_bytes / 1024 / 1024));
        }
        let mut hasher = sha2::Sha256::new();
        if append {
            // 续传时先把已有 .part 内容喂给哈希，保证最终 SHA256 完整。
            match std::fs::read(&part) {
                Ok(bytes) => hasher.update(&bytes),
                Err(_) => {
                    last_error = "读取断点文件失败".into();
                    continue;
                }
            }
        }
        let mut file = match std::fs::OpenOptions::new().create(true).write(true).append(append).truncate(!append).open(&part) {
            Ok(file) => file,
            Err(_) => return Err("无法创建下载临时文件".into()),
        };
        let mut failed: Option<String> = None;
        loop {
            match response.chunk().await {
                Ok(Some(chunk)) => {
                    written += chunk.len() as u64;
                    if written > max_bytes {
                        failed = Some(format!("文件超过 {}MiB 上限，已停止下载", max_bytes / 1024 / 1024));
                        break;
                    }
                    hasher.update(&chunk);
                    use std::io::Write as _;
                    if file.write_all(&chunk).is_err() {
                        failed = Some("写入下载文件失败".into());
                        break;
                    }
                }
                Ok(None) => break,
                Err(error) => {
                    failed = Some(format!("读取下载内容失败：{}（已保留断点，可重试续传）", error.without_url()));
                    break;
                }
            }
        }
        drop(file);
        if let Some(error) = failed {
            last_error = error;
            continue;
        }
        if let Some(expected_total) = expected_total {
            if written != expected_total {
                last_error = format!(
                    "下载没完成（已收到 {written} / {expected_total} 字节），已保留断点，点重试继续"
                );
                continue;
            }
        }
        let sha256 = format!("{:x}", hasher.finalize());
        std::fs::rename(&part, destination).map_err(|_| "提交下载文件失败")?;
        return Ok(sha256);
    }
    Err(last_error)
}

#[tauri::command]
pub async fn knowledge_embedding_download(id: String, services: tauri::State<'_, Services>) -> Result<EmbeddingModelView, String> {
    let (name, url, _approx_size, _relative) = yanban_core::knowledge_store::embedding_definition(&id).ok_or("未知的本地嵌入模型")?;
    let directory = services.knowledge.directory().join("models").join(&id);
    std::fs::create_dir_all(&directory).map_err(|_| "无法创建嵌入模型目录")?;
    let destination = directory.join("model.onnx");
    let client = yanban_core::productivity::network(reqwest::Client::builder())
        .connect_timeout(Duration::from_secs(10))
        .timeout(Duration::from_secs(900))
        .build()
        .map_err(|error| format!("创建下载客户端失败：{error}"))?;
    // 已有完整模型文件时不重复下载（例如上次词表下载失败后重试）。
    let sha256 = if std::fs::metadata(&destination).map(|m| m.len()).unwrap_or(0) > 10 * 1024 * 1024 {
        use sha2::Digest as _;
        let bytes = std::fs::read(&destination).map_err(|_| "读取已有模型文件失败")?;
        format!("{:x}", sha2::Sha256::digest(&bytes))
    } else {
        download_resumable(&client, &url, &destination, 512 * 1024 * 1024).await?
    };
    if let Ok(expected) = std::env::var("YANBAN_EMBEDDING_EXPECTED_SHA256") {
        if !expected.trim().is_empty() && !expected.eq_ignore_ascii_case(&sha256) {
            let _ = std::fs::remove_file(&destination);
            return Err("嵌入模型 SHA256 校验失败，文件已丢弃".into());
        }
    }
    // ONNX 推理使用模型仓库自己的 tokenizer（vocab.txt），与模型一起按需下载。
    if let Some(vocab_url) = yanban_core::knowledge_store::embedding_vocab_url(&id) {
        download_resumable(&client, &vocab_url, &directory.join("vocab.txt"), 4 * 1024 * 1024).await?;
    }
    services.knowledge.set_embedding_downloaded(&id, &destination, &sha256)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    let view = services
        .knowledge
        .embedding_models()
        .into_iter()
        .find(|model| model.id == id)
        .ok_or("模型记录读取失败")?;
    let _ = name;
    Ok(view)
}

#[tauri::command]
pub fn knowledge_embedding_delete(id: String, services: tauri::State<'_, Services>) -> Result<(), String> {
    services.knowledge.clear_embedding(&id)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    Ok(())
}

/// Background folder watcher. Polling is intentional: it notices creations,
/// modifications and deletions without touching the original files. Reads are
/// still gated by the existing permission gate and contained to the watched
/// root.
pub fn spawn_folder_watcher(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(Duration::from_secs(3)).await;
            let folders = {
                let services = app.state::<Services>();
                match services.knowledge.folders() {
                    Ok(folders) => folders,
                    Err(_) => continue,
                }
            };
            for folder in folders {
                let services = app.state::<Services>();
                let args = json!({ "path": folder.path, "operation": "index_folder" });
                let allowed = services
                    .eco
                    .permissions
                    .authorize("knowledge-watcher", "knowledge", "index_folder", &args, "read", Some(Path::new(&folder.path)))
                    .await
                    .is_ok();
                if !allowed {
                    let _ = services.knowledge.set_folder_error(&folder.id, "权限闸门拒绝读取该文件夹");
                    continue;
                }
                let folder_id = folder.id.clone();
                if let Err(error) = services.knowledge.scan_folder(&folder_id) {
                    let _ = services.knowledge.set_folder_error(&folder_id, &error);
                }
            }
        }
    });
}

/// Background daily organiser: default 03:00 local, configurable and persisted
/// in SQLite. It only reorganises index rows and summaries.
pub fn spawn_organizer(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(Duration::from_secs(20)).await;
            let services = app.state::<Services>();
            let now = yanban_core::knowledge_store::local_hhmm();
            let date = yanban_core::knowledge_store::local_date_key();
            if services.knowledge.auto_organize_due(&now, &date) {
                let _ = services.task6.dedupe_memories();
                let _ = services.knowledge.organize("每日自动整理");
                let _ = services.knowledge.mark_auto_organize(&date);
                let _ = services.app.emit("yanban://knowledge/changed", ());
            }
        }
    });
}

/// Watch one task until it reaches a terminal state, then ingest the explicit
/// long-term facts into local memory + knowledge. Runs asynchronously so the
/// conversation response is never blocked.
pub fn watch_task_for_ingest(app: tauri::AppHandle, task_id: u64) {
    tauri::async_runtime::spawn(async move {
        let start = std::time::Instant::now();
        loop {
            tokio::time::sleep(Duration::from_millis(700)).await;
            if start.elapsed() > Duration::from_secs(60 * 60 * 4) {
                let services = app.state::<Services>();
                let _ = services.knowledge.log_ingest(task_id, "skipped", "等待任务完成超时，未抽取", 0);
                return;
            }
            let services = app.state::<Services>();
            let thread = match services.session.thread(task_id) {
                Ok(thread) => thread,
                Err(_) => {
                    let _ = services.knowledge.log_ingest(task_id, "skipped", "任务不存在或已删除，未抽取", 0);
                    return;
                }
            };
            let state = thread.task.state.as_str();
            if !matches!(state, "done" | "failed" | "interrupted" | "cancelled" | "已完成" | "失败" | "已中断" | "已取消") {
                continue;
            }
            if state != "done" && !state.contains("完成") {
                let _ = services.knowledge.log_ingest(task_id, "skipped", &format!("任务状态为 {state}，未抽取"), 0);
                return;
            }
            let preferences = services.executor.models.settings.get().unwrap_or_default();
            if !preferences.mem_local {
                let _ = services.knowledge.log_ingest(task_id, "skipped", "本地记忆开关已关闭，未抽取", 0);
                return;
            }
            if !services.knowledge.auto_ingest() {
                let _ = services.knowledge.log_ingest(task_id, "skipped", "对话自动入库开关已关闭，未抽取", 0);
                return;
            }
            let messages = thread.messages.clone();
            let last_user_index = messages.iter().rposition(|message| message.role == "user");
            let Some(user_index) = last_user_index else {
                let _ = services.knowledge.log_ingest(task_id, "skipped", "最近一轮没有用户消息，未抽取", 0);
                return;
            };
            let user_text = messages[user_index].text.clone();
            let assistant_text = messages
                .iter()
                .skip(user_index + 1)
                .filter(|message| message.role == "assistant" || message.role == "error")
                .map(|message| message.text.clone())
                .collect::<Vec<_>>()
                .join("\n");
            let title = thread.task.title.clone();
            let project_id = thread.task.project_id.clone();
            let source_label = format!("对话 #{task_id}");
            let conversation = format!("用户：{}\n助手：{}", user_text, assistant_text);
            let _ = services.knowledge.upsert_conversation_item(task_id, &title, &project_id, &conversation, yanban_core::knowledge_store::now_ms());

            let rule_facts = extract_fact_candidates(&user_text, "");
            if rule_facts.is_empty() {
                let _ = services.knowledge.log_ingest(task_id, "skipped", "未发现明确的长期价值语句，跳过模型抽取", 0);
                return;
            }
            let system = "你是研伴的本地知识抽取器。只从用户消息中抽取用户明确表达的长期偏好、决定、结论或项目事实；助手回复不作为事实来源。只输出 JSON 数组，元素为字符串；没有则输出 []。不得编造。";
            let prompt = format!("用户消息：\n{}\n", user_text.chars().take(6000).collect::<String>());
            let model_result = services.executor.complete_prompt(system, &prompt).await;
            let (facts, status, reason) = match model_result {
                Ok(text) => match parse_model_facts(&text) {
                    Ok(facts) if !facts.is_empty() => (facts, "ok", "模型抽取完成".to_string()),
                    Ok(_) if !rule_facts.is_empty() => (rule_facts, "fallback", "模型未抽取到内容；本地规则补充用户明确语句，未编造".to_string()),
                    Ok(_) => (Vec::new(), "ok", "模型判断本轮无长期价值内容".to_string()),
                    Err(error) if !rule_facts.is_empty() => (rule_facts, "fallback", format!("模型输出无法解析（{error}）；仅使用本地规则抽取用户明确语句，未编造")),
                    Err(error) => (Vec::new(), "fallback", format!("模型输出无法解析（{error}）；未发现明确语句，跳过")),
                },
                Err(error) if !rule_facts.is_empty() => (rule_facts, "fallback", format!("当前模型不可用（{error}）；仅使用本地规则抽取用户明确语句，未编造")),
                Err(error) => (Vec::new(), "skipped", format!("当前模型不可用（{error}）；未发现明确语句，跳过")),
            };
            let mut added = 0usize;
            let mut conflict_count = 0usize;
            for fact in facts {
                let content = fact.trim();
                if content.chars().count() < 4 || content.chars().count() > 400 {
                    continue;
                }
                if ["未在用户消息", "未提供", "没有找到", "无法确定", "不确定", "无法回答"].iter().any(|marker| content.contains(marker)) {
                    continue;
                }
                let level = if project_id.trim().is_empty() { "user" } else { "project" };
                let project = if level == "project" { project_id.as_str() } else { "" };
                let existing = services.task6.list_memories().unwrap_or_default();
                let duplicate = existing.iter().any(|memory| {
                    let same_scope = memory.level == level && (level != "project" || memory.project_id == project);
                    same_scope && text_similarity(&memory.content, content) >= 0.9
                });
                if duplicate {
                    continue;
                }
                if let Some(old) = existing.iter().find(|memory| {
                    let same_scope = memory.level == level && (level != "project" || memory.project_id == project);
                    same_scope && facts_conflict(&memory.content, content)
                }) {
                    let _ = services.knowledge.add_conflict("memory", "", old.id, &old.content, content, &source_label, level, project);
                    conflict_count += 1;
                    continue;
                }
                if services.task6.add_memory(content, &source_label, level, project).is_ok() {
                    let _ = services.knowledge.add_memory_item(content, level, project, &source_label, task_id, 0.9);
                    added += 1;
                }
            }
            let status = if added == 0 && conflict_count == 0 && status == "ok" { "skipped" } else { status };
            let reason = if conflict_count > 0 { format!("{reason}；{conflict_count} 条与旧事实冲突，已标记待确认") } else { reason };
            let _ = services.knowledge.log_ingest(task_id, status, &reason, added);
            if added > 0 || conflict_count > 0 {
                crate::auth_ipc::kick_sync_for(&services);
                let _ = app.emit("yanban://knowledge/changed", ());
            }
            return;
        }
    });
}

fn parse_model_facts(text: &str) -> Result<Vec<String>, String> {
    let trimmed = text.trim();
    let start = trimmed.find('[').ok_or("缺少 JSON 数组")?;
    let end = trimmed.rfind(']').ok_or("缺少 JSON 数组结尾")?;
    if end <= start {
        return Err("JSON 数组不完整".into());
    }
    let value: serde_json::Value = serde_json::from_str(&trimmed[start..=end]).map_err(|_| "JSON 解析失败")?;
    let Some(items) = value.as_array() else { return Err("不是数组".into()) };
    let mut out = Vec::new();
    for item in items {
        if let Some(text) = item.as_str() {
            let text = text.trim();
            if text.chars().count() >= 4 && text.chars().count() <= 400 {
                out.push(text.to_string());
            }
        }
    }
    Ok(out)
}

/// Bootstrap knowledge entries from the existing ecosystem library so the two
/// surfaces truly share one index instead of keeping two separate stores.
pub fn bootstrap_library(eco: &crate::ecosystem::DesktopEcosystem, knowledge: &yanban_core::knowledge_store::KnowledgeStore) -> Result<(), String> {
    let snapshot = eco.snapshot()?;
    for item in snapshot.library.iter().filter(|item| item.deleted_at_ms.is_none()) {
        knowledge
            .add_library_item(&item.item_id, &item.name, &item.source, &item.path, &item.category, &item.text, item.updated_at_ms)
            .ok();
    }
    Ok(())
}

pub fn library_search_hits(services: &Services, query: &str, limit: usize) -> Result<Vec<yanban_core::knowledge::LibraryHit>, String> {
    match services.knowledge.search(query, limit, None, true) {
        Ok(result) => {
            let method = result.method.clone();
            Ok(result
                .hits
                .into_iter()
                .map(|hit| yanban_core::knowledge::LibraryHit {
                    item_id: hit.item_id,
                    name: hit.name,
                    source: hit.source,
                    category: hit.category,
                    snippet: hit.snippet,
                    score: hit.score,
                    method: method.clone(),
                })
                .collect())
        }
        Err(error) => {
            let snapshot = services.eco.snapshot()?;
            yanban_core::knowledge::search_hits(&snapshot.library, query, limit).or(Err(error))
        }
    }
}



