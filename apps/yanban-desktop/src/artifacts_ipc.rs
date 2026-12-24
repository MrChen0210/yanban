//! 产物（Artifacts）IPC：产物库、版本、回收站、分享、导出与助理接口共用。
//! 所有内容真实落盘到可配置工作文件夹；分享未开通时如实报错，不生成假链接。

use crate::Services;
use base64::Engine;
use serde_json::{json, Value};
use std::path::{Path, PathBuf};
use std::time::Duration;
use tauri::Emitter;
use yanban_core::artifacts::ArtifactView;

fn conversation_titles(services: &Services) -> std::collections::HashMap<String, String> {
    services
        .session
        .snapshot()
        .map(|snapshot| {
            snapshot
                .tasks
                .into_iter()
                .map(|task| (task.id.to_string(), task.title))
                .collect::<std::collections::HashMap<_, _>>()
        })
        .unwrap_or_default()
}

fn decorate(services: &Services, view: ArtifactView) -> Value {
    let mut value = serde_json::to_value(view).unwrap_or_else(|_| json!({}));
    let source = value["source"].as_str().unwrap_or("").to_string();
    let label = if source.trim().is_empty() || source == "手动新建" || source == "助理" {
        if source == "助理" { "助理新建".to_string() } else { "手动新建".to_string() }
    } else if let Some(title) = conversation_titles(services).get(&source) {
        title.clone()
    } else {
        "对话已删除".to_string()
    };
    value["source_conversation_id"] = json!(source);
    value["source"] = json!(label);
    value
}

fn list_payload(services: &Services) -> Result<Value, String> {
    let items = services
        .artifacts
        .list()?
        .into_iter()
        .map(|view| decorate(services, view))
        .collect::<Vec<_>>();
    let root = services.artifacts.root_view()?;
    let trash = items.iter().filter(|item| item["trashed"].as_bool() == Some(true)).count();
    let favorite = items
        .iter()
        .filter(|item| item["trashed"].as_bool() != Some(true) && item["star"].as_bool() == Some(true))
        .count();
    let alive = items.iter().filter(|item| item["trashed"].as_bool() != Some(true)).count();
    Ok(json!({
        "items": items,
        "root": root,
        "counts": { "all": alive, "favorite": favorite, "trash": trash },
        "total": items.len()
    }))
}

async fn gate(services: &Services, tool: &str, args: &Value, risk: &str) -> Result<(), String> {
    services
        .eco
        .permissions
        .authorize("artifact-ui", "artifact", tool, args, risk, None)
        .await
        .map(|_| ())
        .map_err(|denied| denied.message)
}

#[tauri::command]
pub fn artifact_root_get(services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(serde_json::to_value(services.artifacts.root_view()?).unwrap_or_else(|_| json!({})))
}

#[tauri::command]
pub async fn artifact_root_set(path: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "set_root", &json!({"path": path}), "write").await?;
    let view = services.artifacts.set_root(&path)?;
    Ok(serde_json::to_value(view).unwrap_or_else(|_| json!({})))
}

#[tauri::command]
pub fn artifact_list(services: tauri::State<'_, Services>) -> Result<Value, String> {
    list_payload(&services)
}

#[tauri::command]
pub fn artifact_get(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(decorate(&services, services.artifacts.get(&artifact_id)?))
}

#[tauri::command]
pub async fn artifact_create(
    kind: String,
    title: String,
    content: Option<String>,
    source_conversation_id: Option<String>,
    source_message_seq: Option<i64>,
    note: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "create", &json!({"title": title, "kind": kind}), "write").await?;
    // 产物只能由对话产生：无来源对话的手动新建入口已下线
    if source_conversation_id.as_deref().unwrap_or("").trim().is_empty() {
        return Err("产物只能由对话产生，请在对话里让研伴生成".into());
    }
    let content = content.unwrap_or_else(|| blank_template(&kind));
    let origin = "对话生成";
    let view = services.artifacts.create(
        &kind,
        &title,
        source_conversation_id.as_deref().unwrap_or("手动新建"),
        source_message_seq,
        &content,
        note.as_deref().unwrap_or("初版"),
        origin,
    )?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/created", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_save_version(
    artifact_id: String,
    content: String,
    note: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "save_version", &json!({"artifact_id": artifact_id, "content": content}), "write").await?;
    let view = services
        .artifacts
        .save_version(&artifact_id, &content, note.as_deref().unwrap_or("手动编辑"), "手动编辑", None)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_restore_version(artifact_id: String, version: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "restore_version", &json!({"artifact_id": artifact_id, "version": version}), "write").await?;
    let view = services.artifacts.restore_version(&artifact_id, version)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_rename(artifact_id: String, title: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "rename", &json!({"artifact_id": artifact_id, "title": title}), "write").await?;
    let view = services.artifacts.rename(&artifact_id, &title)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_favorite(artifact_id: String, favorite: bool, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let view = services.artifacts.favorite(&artifact_id, favorite)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_delete(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "delete", &json!({"artifact_id": artifact_id}), "write").await?;
    let view = services.artifacts.delete(&artifact_id)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_restore(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "restore", &json!({"artifact_id": artifact_id}), "write").await?;
    let view = services.artifacts.restore(&artifact_id)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_purge(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "purge", &json!({"artifact_id": artifact_id}), "write").await?;
    services.artifacts.purge(&artifact_id)?;
    let _ = services.app.emit("yanban://artifact/updated", json!({"deleted": artifact_id}));
    Ok(json!({"purged": artifact_id}))
}

#[tauri::command]
pub async fn artifact_empty_trash(services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "empty_trash", &json!({}), "write").await?;
    let count = services.artifacts.empty_trash()?;
    let _ = services.app.emit("yanban://artifact/updated", json!({"emptied": count}));
    Ok(json!({"count": count}))
}

#[tauri::command]
pub async fn artifact_duplicate(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "duplicate", &json!({"artifact_id": artifact_id}), "write").await?;
    let view = services.artifacts.duplicate(&artifact_id)?;
    let payload = decorate(&services, view);
    let _ = services.app.emit("yanban://artifact/updated", payload.clone());
    Ok(payload)
}

#[tauri::command]
pub async fn artifact_add_to_kb(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "add_to_kb", &json!({"artifact_id": artifact_id}), "write").await?;
    let artifact = services.artifacts.get(&artifact_id)?;
    let view = artifact.versions.last().ok_or("产物没有可存入知识库的版本")?;
    services.knowledge.add_manual_item(&artifact.title, &view.content, "user", "")?;
    let updated = services.artifacts.set_in_kb(&artifact_id, true)?;
    let _ = services.app.emit("yanban://knowledge/changed", ());
    let _ = services.app.emit("yanban://artifact/updated", decorate(&services, updated.clone()));
    Ok(decorate(&services, updated))
}

#[tauri::command]
pub async fn artifact_reveal(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let path = services.artifacts.current_file(&artifact_id, None)?;
    #[cfg(windows)]
    {
        std::process::Command::new("explorer.exe")
            .arg(format!("/select,{}", path.display()))
            .spawn()
            .map_err(|_| "无法打开文件管理器")?;
    }
    #[cfg(not(windows))]
    {
        std::process::Command::new("xdg-open")
            .arg(path.parent().unwrap_or(Path::new(".")))
            .spawn()
            .map_err(|_| "无法打开文件管理器")?;
    }
    Ok(json!({"path": path.display().to_string()}))
}

fn sanitize_filename(title: &str) -> String {
    let cleaned = title
        .chars()
        .map(|ch| match ch {
            '\\' | '/' | ':' | '*' | '?' | '"' | '<' | '>' | '|' => ' ',
            ch if ch.is_control() => ' ',
            ch => ch,
        })
        .collect::<String>()
        .trim()
        .to_string();
    let cleaned = cleaned.trim_matches('.').trim();
    if cleaned.is_empty() { "产物".to_string() } else { cleaned.chars().take(80).collect() }
}

fn date_stamp() -> String {
    chrono::Local::now().format("%Y-%m-%d").to_string()
}

fn export_filename(title: &str, ext: &str) -> String {
    format!("{}_{}.{}", sanitize_filename(title), date_stamp(), ext)
}

fn sheet_rows(content: &str) -> Vec<Vec<String>> {
    content
        .lines()
        .filter(|line| !line.trim().is_empty())
        .map(|line| {
            if line.contains('\t') {
                line.split('\t').map(str::to_string).collect()
            } else {
                yanban_core::analysis::parse_csv(line.as_bytes()).unwrap_or_default().into_iter().next().unwrap_or_default()
            }
        })
        .collect()
}

fn markdown_lines(content: &str) -> Vec<String> {
    content
        .lines()
        .map(|line| {
            line.trim_start_matches('#')
                .trim_start_matches('>')
                .trim()
                .trim_start_matches("- ")
                .to_string()
        })
        .filter(|line| !line.is_empty())
        .collect()
}

fn chart_json(content: &str) -> Value {
    serde_json::from_str(content).unwrap_or_else(|_| json!({"title": "图表", "data": []}))
}

fn export_bytes(artifact: &ArtifactView, format: &str, content: &str) -> Result<Vec<u8>, String> {
    let draft = |title: &str| yanban_core::documents::Draft {
        title: title.to_string(),
        paragraphs: markdown_lines(content),
        rows: Vec::new(),
        formulas: Default::default(),
    };
    match (artifact.kind.as_str(), format) {
        ("doc", "docx") => yanban_core::documents::generate("docx", &draft(&artifact.title)),
        ("doc", "pdf") => yanban_core::documents::generate("pdf", &draft(&artifact.title)),
        ("doc", "md") => Ok(content.as_bytes().to_vec()),
        ("sheet", "xlsx") => {
            let rows = sheet_rows(content);
            let mut formulas = std::collections::BTreeMap::new();
            for (row_index, row) in rows.iter().enumerate() {
                for (col_index, cell) in row.iter().enumerate() {
                    if cell.trim_start().starts_with('=') {
                        let address = format!("{}{}", yanban_core::documents::column(col_index), row_index + 1);
                        formulas.insert(address, cell.clone());
                    }
                }
            }
            yanban_core::documents::generate("xlsx", &yanban_core::documents::Draft {
                title: artifact.title.clone(),
                paragraphs: Vec::new(),
                rows,
                formulas,
            })
        }
        ("sheet", "csv") => Ok(content.replace('\t', ",").into_bytes()),
        ("sheet", "pdf") => {
            let draft = yanban_core::documents::Draft {
                title: artifact.title.clone(),
                paragraphs: sheet_rows(content).iter().map(|row| row.join(" | ")).collect(),
                rows: Vec::new(),
                formulas: Default::default(),
            };
            yanban_core::documents::generate("pdf", &draft)
        }
        ("chart", "png") => chart_png(content),
        ("chart", "xlsx") => {
            let data = chart_json(content);
            let mut rows = vec![vec!["类别".to_string(), "数值".to_string()]];
            if let Some(items) = data["data"].as_array() {
                for item in items {
                    if let Some(pair) = item.as_array() {
                        rows.push(vec![
                            pair.first().and_then(Value::as_str).unwrap_or("").to_string(),
                            pair.get(1).map(value_text).unwrap_or_default(),
                        ]);
                    }
                }
            }
            yanban_core::documents::generate("xlsx", &yanban_core::documents::Draft {
                title: artifact.title.clone(),
                paragraphs: Vec::new(),
                rows,
                formulas: Default::default(),
            })
        }
        ("chart", "json") => Ok(content.as_bytes().to_vec()),
        ("web", "html") => Ok(content.as_bytes().to_vec()),
        ("web", "pdf") => {
            let text = content
                .replace(['<', '>'], " ")
                .split_whitespace()
                .collect::<Vec<_>>()
                .join(" ");
            let draft = yanban_core::documents::Draft {
                title: artifact.title.clone(),
                paragraphs: vec![text],
                rows: Vec::new(),
                formulas: Default::default(),
            };
            yanban_core::documents::generate("pdf", &draft)
        }
        ("code", "py") => Ok(content.as_bytes().to_vec()),
        ("code", "txt") => Ok(content.as_bytes().to_vec()),
        ("slides", "pptx") => {
            let slides = content.split("\n---\n").flat_map(|slide| {
                slide.lines().map(|line| {
                    line.trim_start_matches(|ch| ch == '#' || ch == ' ')
                        .trim_start_matches("- ")
                        .to_string()
                })
            }).filter(|line| !line.is_empty()).collect::<Vec<_>>();
            yanban_core::documents::generate("pptx", &yanban_core::documents::Draft {
                title: artifact.title.clone(),
                paragraphs: slides,
                rows: Vec::new(),
                formulas: Default::default(),
            })
        }
        ("slides", "pdf") => yanban_core::documents::generate("pdf", &draft(&artifact.title)),
        ("slides", "md") => Ok(content.as_bytes().to_vec()),
        _ => Err("该产物类型不支持这个导出格式".into()),
    }
}

fn value_text(value: &Value) -> String {
    match value {
        Value::String(text) => text.clone(),
        Value::Number(number) => number.to_string(),
        _ => String::new(),
    }
}

/// Minimal high-resolution chart rasteriser. Text uses a compact 5×7 bitmap
/// font so the exported PNG contains real values without any foreign font/CDN.
fn chart_png(content: &str) -> Result<Vec<u8>, String> {
    use image::{ImageBuffer, Rgb};
    let data = chart_json(content);
    let title = data["title"].as_str().unwrap_or("图表");
    let threshold = data["threshold"].as_f64();
    let items = data["data"].as_array().cloned().unwrap_or_default();
    let width = 1440u32;
    let height = 840u32;
    let mut image = ImageBuffer::from_pixel(width, height, Rgb([255u8, 255u8, 255u8]));
    let left = 110i32;
    let right = width as i32 - 50;
    let top = 90i32;
    let bottom = height as i32 - 90;
    let values = items
        .iter()
        .filter_map(|item| item.as_array().and_then(|pair| pair.get(1)).and_then(Value::as_f64))
        .collect::<Vec<_>>();
    let mut max = values.iter().cloned().fold(0.0f64, f64::max);
    if let Some(limit) = threshold { max = max.max(limit * 1.15); }
    if max <= 0.0 { max = 1.0; }
    max *= 1.12;
    let text_color = Rgb([61u8, 61u8, 61u8]);
    let muted = Rgb([156u8, 156u8, 156u8]);
    draw_text(&mut image, 40, 34, title, 3, text_color);
    for step in 0..=4 {
        let y = bottom - (bottom - top) * step / 4;
        draw_line(&mut image, left, y, right, y, Rgb([236u8, 236u8, 234u8]));
        draw_text(&mut image, 20, y - 8, &format!("{:.2}", max * step as f64 / 4.0), 2, muted);
    }
    if let Some(limit) = threshold {
        let y = bottom - ((limit / max) * (bottom - top) as f64) as i32;
        draw_dashed_line(&mut image, left, y, right, y, Rgb([217u8, 119u8, 87u8]));
        draw_text(&mut image, left + 8, y - 24, &format!("限值 {limit}"), 2, Rgb([194u8, 94u8, 58u8]));
    }
    let slot = (right - left) / items.len().max(1) as i32;
    let bar_width = (slot as f64 * 0.56).clamp(12.0, 80.0) as i32;
    for (index, item) in items.iter().enumerate() {
        let pair = match item.as_array() { Some(pair) => pair, None => continue };
        let label = pair.first().and_then(Value::as_str).unwrap_or("");
        let value = pair.get(1).and_then(Value::as_f64).unwrap_or(0.0);
        let bar_height = ((value / max) * (bottom - top) as f64) as i32;
        let x = left + slot * index as i32 + (slot - bar_width) / 2;
        let y = bottom - bar_height;
        let color = if threshold.is_some_and(|limit| value > limit) { Rgb([217u8, 119u8, 87u8]) } else { Rgb([47u8, 127u8, 224u8]) };
        fill_rect(&mut image, x, y, bar_width, bar_height, color);
        draw_text(&mut image, x, y - 28, &format!("{value}"), 2, text_color);
        draw_text(&mut image, x, bottom + 14, label, 2, muted);
    }
    draw_line(&mut image, left, bottom, right, bottom, Rgb([212u8, 212u8, 209u8]));
    let mut bytes = Vec::new();
    image.write_to(&mut std::io::Cursor::new(&mut bytes), image::ImageFormat::Png)
        .map_err(|_| "图表 PNG 编码失败")?;
    Ok(bytes)
}

fn fill_rect(image: &mut image::RgbImage, x: i32, y: i32, w: i32, h: i32, color: image::Rgb<u8>) {
    for py in y.max(0)..(y + h).min(image.height() as i32) {
        for px in x.max(0)..(x + w).min(image.width() as i32) {
            image.put_pixel(px as u32, py as u32, color);
        }
    }
}

fn draw_line(image: &mut image::RgbImage, x1: i32, y1: i32, x2: i32, y2: i32, color: image::Rgb<u8>) {
    if y1 == y2 {
        for x in x1.min(x2)..=x1.max(x2) {
            if x >= 0 && x < image.width() as i32 && y1 >= 0 && y1 < image.height() as i32 {
                image.put_pixel(x as u32, y1 as u32, color);
            }
        }
    }
}

fn draw_dashed_line(image: &mut image::RgbImage, x1: i32, y1: i32, x2: i32, _y2: i32, color: image::Rgb<u8>) {
    let mut x = x1;
    while x < x2 {
        for offset in 0..10 {
            let px = x + offset;
            if px < x2 && px >= 0 && px < image.width() as i32 && y1 >= 0 && y1 < image.height() as i32 {
                image.put_pixel(px as u32, y1 as u32, color);
            }
        }
        x += 18;
    }
}

fn glyph(ch: char) -> [u8; 7] {
    match ch {
        '0' => [0b01110,0b10001,0b10011,0b10101,0b11001,0b10001,0b01110],
        '1' => [0b00100,0b01100,0b00100,0b00100,0b00100,0b00100,0b01110],
        '2' => [0b01110,0b10001,0b00001,0b00010,0b00100,0b01000,0b11111],
        '3' => [0b11111,0b00010,0b00100,0b00010,0b00001,0b10001,0b01110],
        '4' => [0b00010,0b00110,0b01010,0b10010,0b11111,0b00010,0b00010],
        '5' => [0b11111,0b10000,0b11110,0b00001,0b00001,0b10001,0b01110],
        '6' => [0b00110,0b01000,0b10000,0b11110,0b10001,0b10001,0b01110],
        '7' => [0b11111,0b00001,0b00010,0b00100,0b01000,0b01000,0b01000],
        '8' => [0b01110,0b10001,0b10001,0b01110,0b10001,0b10001,0b01110],
        '9' => [0b01110,0b10001,0b10001,0b01111,0b00001,0b00010,0b01100],
        '.' => [0,0,0,0,0,0b00110,0b00110],
        '-' => [0,0,0,0b11111,0,0,0],
        ' ' => [0;7],
        _ => [0b11111,0b10001,0b10001,0b10001,0b10001,0b10001,0b11111],
    }
}

fn draw_text(image: &mut image::RgbImage, x: i32, y: i32, text: &str, scale: i32, color: image::Rgb<u8>) {
    let mut cursor = x;
    for ch in text.chars() {
        let pattern = glyph(ch);
        for (row, bits) in pattern.iter().enumerate() {
            for col in 0..5 {
                if bits & (1 << (4 - col)) != 0 {
                    fill_rect(image, cursor + col * scale, y + row as i32 * scale, scale, scale, color);
                }
            }
        }
        cursor += 6 * scale;
    }
}

fn export_payload(artifact_id: &str, format: &str, version: Option<i64>, services: &Services) -> Result<Value, String> {
    let artifact = services.artifacts.get(artifact_id)?;
    let (content, chosen_version) = services.artifacts.current_content(artifact_id, version)?;
    let bytes = export_bytes(&artifact, format, &content)?;
    let ext = match (artifact.kind.as_str(), format) {
        ("code", "py") => "py",
        (_, other) => other,
    };
    let filename = export_filename(&artifact.title, ext);
    Ok(json!({
        "artifact_id": artifact.id,
        "version": chosen_version,
        "format": format,
        "filename": filename,
        "size_bytes": bytes.len(),
        "base64": base64::engine::general_purpose::STANDARD.encode(bytes)
    }))
}

#[tauri::command]
pub async fn artifact_export_bytes(
    artifact_id: String,
    format: String,
    version: Option<i64>,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "export", &json!({"artifact_id": artifact_id, "format": format}), "read").await?;
    export_payload(&artifact_id, &format, version, &services)
}

#[tauri::command]
pub async fn artifact_export_to(
    artifact_id: String,
    format: String,
    version: Option<i64>,
    path: String,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "export", &json!({"artifact_id": artifact_id, "format": format}), "write").await?;
    let payload = export_payload(&artifact_id, &format, version, &services)?;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(payload["base64"].as_str().unwrap_or(""))
        .map_err(|_| "导出内容编码失败")?;
    std::fs::write(&path, bytes).map_err(|_| "写入导出文件失败")?;
    Ok(json!({"path": path, "filename": payload["filename"], "size_bytes": payload["size_bytes"]}))
}

#[tauri::command]
pub async fn artifact_export_dialog(
    artifact_id: String,
    format: String,
    version: Option<i64>,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "export", &json!({"artifact_id": artifact_id, "format": format}), "write").await?;
    let payload = export_payload(&artifact_id, &format, version, &services)?;
    let filename = payload["filename"].as_str().unwrap_or("产物").to_string();
    let ext = filename.rsplit('.').next().unwrap_or("txt").to_string();
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(payload["base64"].as_str().unwrap_or(""))
        .map_err(|_| "导出内容编码失败")?;
    let dialog_name = filename.clone();
    let chosen = tauri::async_runtime::spawn_blocking(move || save_file_dialog(&dialog_name, &ext))
        .await
        .map_err(|_| "保存对话框不可用")??;
    std::fs::write(&chosen, bytes).map_err(|_| "写入导出文件失败")?;
    Ok(json!({"path": chosen, "filename": filename, "size_bytes": payload["size_bytes"]}))
}

#[cfg(windows)]
pub(crate) fn save_file_dialog(filename: &str, ext: &str) -> Result<String, String> {
    use windows_sys::Win32::UI::Controls::Dialogs::{
        GetSaveFileNameW, OFN_EXPLORER, OFN_NOCHANGEDIR, OFN_OVERWRITEPROMPT, OFN_PATHMUSTEXIST, OPENFILENAMEW,
    };
    let mut buffer = [0u16; 260];
    let initial: Vec<u16> = filename.encode_utf16().collect();
    for (index, unit) in initial.iter().take(buffer.len() - 1).enumerate() {
        buffer[index] = *unit;
    }
    let filter: Vec<u16> = format!("{} 文件 (*.{ext})\0*.{ext}\0所有文件 (*.*)\0*.*\0\0", ext.to_uppercase()).encode_utf16().collect();
    let title: Vec<u16> = "选择保存位置\0".encode_utf16().collect();
    let def_ext: Vec<u16> = format!("{ext}\0").encode_utf16().collect();
    let mut dialog: OPENFILENAMEW = unsafe { std::mem::zeroed() };
    dialog.lStructSize = std::mem::size_of::<OPENFILENAMEW>() as u32;
    dialog.lpstrFilter = filter.as_ptr();
    dialog.lpstrFile = buffer.as_mut_ptr();
    dialog.nMaxFile = buffer.len() as u32;
    dialog.lpstrTitle = title.as_ptr();
    dialog.lpstrDefExt = def_ext.as_ptr();
    dialog.Flags = OFN_PATHMUSTEXIST | OFN_OVERWRITEPROMPT | OFN_EXPLORER | OFN_NOCHANGEDIR;
    let accepted = unsafe { GetSaveFileNameW(&mut dialog) };
    if accepted == 0 {
        return Err("未选择导出位置".into());
    }
    let length = buffer.iter().position(|&unit| unit == 0).unwrap_or(buffer.len());
    let path = String::from_utf16_lossy(&buffer[..length]);
    if path.trim().is_empty() { Err("未选择导出位置".into()) } else { Ok(path) }
}

#[cfg(not(windows))]
pub(crate) fn save_file_dialog(filename: &str, _ext: &str) -> Result<String, String> {
    Err(format!("当前平台暂不支持保存对话框：{filename}"))
}

#[cfg(windows)]
pub(crate) fn pick_folder_dialog(title: &str) -> Result<Option<String>, String> {
    use windows::core::{PCWSTR, PWSTR};
    use windows::Win32::System::Com::CoTaskMemFree;
    use windows::Win32::UI::Shell::{
        SHBrowseForFolderW, SHGetPathFromIDListW, BIF_NEWDIALOGSTYLE, BIF_RETURNONLYFSDIRS,
        BROWSEINFOW,
    };
    let mut title_w: Vec<u16> = format!("{title}\0").encode_utf16().collect();
    let mut display = vec![0u16; 260];
    let mut info = BROWSEINFOW {
        lpszTitle: PCWSTR(title_w.as_ptr()),
        pszDisplayName: PWSTR(display.as_mut_ptr()),
        ulFlags: BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE,
        ..Default::default()
    };
    let pidl = unsafe { SHBrowseForFolderW(&mut info) };
    if pidl.is_null() {
        return Ok(None);
    }
    let mut buffer = [0u16; 260];
    let ok = unsafe { SHGetPathFromIDListW(pidl, &mut buffer) };
    unsafe { CoTaskMemFree(Some(pidl as *const std::ffi::c_void)) };
    if !ok.as_bool() {
        return Err("无法读取所选文件夹路径".into());
    }
    let length = buffer.iter().position(|&unit| unit == 0).unwrap_or(buffer.len());
    Ok(Some(String::from_utf16_lossy(&buffer[..length])))
}

#[cfg(not(windows))]
pub(crate) fn pick_folder_dialog(_title: &str) -> Result<Option<String>, String> {
    Err("当前平台暂不支持文件夹选择器".into())
}

fn new_share_code() -> Result<String, String> {
    let alphabet = b"ABCDEFGHJKMNPQRSTUVWXYZ23456789";
    let bytes = yanban_core::crypto::random_bytes(4)?;
    Ok(bytes.iter().map(|byte| alphabet[(*byte as usize) % alphabet.len()] as char).collect())
}

async fn share_request(services: &Services, action: &str, body: Value) -> Result<Value, String> {
    let (auth_endpoint, token) = services.auth.share_credentials().await?;
    let endpoint = std::env::var("YANBAN_SHARE_ENDPOINT")
        .ok()
        .filter(|value| !value.trim().is_empty())
        .unwrap_or(auth_endpoint);
    let client = yanban_core::productivity::network(reqwest::Client::builder())
        .timeout(Duration::from_secs(15))
        .build()
        .map_err(|_| "创建分享请求失败")?;
    let mut payload = body;
    payload["action"] = json!(action);
    // 网关不透传 Authorization 头：share_create/share_revoke 令牌放 body，
    // access_token 为云端统一字段，token 保留兼容旧云函数。
    payload["access_token"] = json!(token.clone());
    payload["token"] = json!(token);
    let response = client
        .post(&endpoint)
        .json(&payload)
        .send()
        .await
        .map_err(|error| format!("CloudBase 分享中继连接失败：{}", error.without_url()))?;
    let status = response.status();
    let value: Value = response.json().await.map_err(|_| "CloudBase 分享中继返回格式无效")?;
    if !status.is_success() || value["ok"].as_bool() == Some(false) {
        let message = value["error"]["message"].as_str().or_else(|| value["message"].as_str()).unwrap_or("CloudBase 分享中继拒绝了本次请求");
        return Err(message.to_string());
    }
    Ok(value["data"].clone())
}

#[tauri::command]
pub async fn artifact_share_get(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let state = services.artifacts.get(&artifact_id)?.clone();
    let (configured, logged_in) = (services.auth.endpoint_configured(), services.auth.is_logged_in());
    let qr = if state.shared && !state.shareUrl.is_empty() {
        let target = format!("{}{}", state.shareUrl, if state.shareCodeOn { format!("?code={}", state.shareCode) } else { String::new() });
        yanban_core::pairing::qr_data_uri(&target).ok()
    } else {
        None
    };
    Ok(json!({
        "configured": configured,
        "logged_in": logged_in,
        "enabled": state.shared,
        "days": state.shareDays,
        "code_on": state.shareCodeOn,
        "code": state.shareCode,
        "url": state.shareUrl,
        "expires_at": state.shareExpiresAt,
        "qr_data": qr
    }))
}

#[tauri::command]
pub async fn artifact_share_enable(
    artifact_id: String,
    days: u32,
    code_on: bool,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    gate(&services, "share", &json!({"artifact_id": artifact_id, "days": days}), "write").await?;
    if !matches!(days, 0 | 7 | 30) {
        return Err("分享有效期仅支持 7 天、30 天或长期".into());
    }
    let artifact = services.artifacts.get(&artifact_id)?;
    let latest = artifact.versions.last().ok_or("产物没有可分享的版本")?;
    let redacted = yanban_core::permission::redact_text(&latest.content);
    if redacted != latest.content {
        return Err("分享内容含有密钥、密码等敏感信息，已拦下；请先清理后再分享".into());
    }
    let previous = services.artifacts.get(&artifact_id)?;
    let code = if code_on {
        if previous.shareCodeOn && previous.shareCode.chars().count() == 4 {
            previous.shareCode
        } else {
            new_share_code()?
        }
    } else {
        String::new()
    };
    let data = share_request(
        &services,
        "share_create",
        json!({
            "artifact": {
                "id": artifact.id,
                "title": artifact.title,
                "kind": artifact.kind,
                "version": latest.version,
                "content": latest.content
            },
            "days": days,
            "code": code
        }),
    )
    .await?;
    let url = data["url"].as_str().unwrap_or("").trim().to_string();
    let share_token = data["token"].as_str().unwrap_or("").trim().to_string();
    if url.is_empty() || share_token.is_empty() {
        return Err("CloudBase 未返回有效分享链接，本次未开启分享".into());
    }
    let expires_at = data["expires_at_ms"].as_u64().unwrap_or_else(|| {
        if days == 0 { 0 } else { yanban_core::task6::now_ms() + (days as u64) * 24 * 60 * 60 * 1000 }
    });
    let updated = services.artifacts.share_apply(&artifact_id, days, code_on, &code, &url, &share_token, expires_at)?;
    let _ = services.app.emit("yanban://artifact/updated", decorate(&services, updated.clone()));
    let qr_target = format!("{}{}", url, if code_on { format!("?code={code}") } else { String::new() });
    Ok(json!({
        "artifact": decorate(&services, updated),
        "enabled": true,
        "days": days,
        "code_on": code_on,
        "code": code,
        "url": url,
        "expires_at": expires_at,
        "qr_data": yanban_core::pairing::qr_data_uri(&qr_target).ok()
    }))
}

#[tauri::command]
pub async fn artifact_share_disable(artifact_id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    gate(&services, "share", &json!({"artifact_id": artifact_id}), "write").await?;
    let artifact = services.artifacts.get(&artifact_id)?;
    if artifact.shared && !artifact.shareUrl.is_empty() {
        let result = share_request(&services, "share_revoke", json!({"artifact_id": artifact_id})).await;
        if let Err(error) = result {
            return Err(format!("无法关闭 CloudBase 上的分享链接：{error}"));
        }
    }
    services.artifacts.share_disable(&artifact_id)?;
    let updated = services.artifacts.get(&artifact_id)?;
    let _ = services.app.emit("yanban://artifact/updated", decorate(&services, updated.clone()));
    Ok(json!({"artifact": decorate(&services, updated), "enabled": false}))
}

fn blank_template(kind: &str) -> String {
    match kind {
        "doc" => "# 未命名文档\n\n在这里写正文。支持标题、列表、引用和表格，切到「预览」看排版效果。\n\n## 第一节\n\n- 要点一\n- 要点二\n".into(),
        "sheet" => "项目\t内容\t备注\n示例行\t在这里填\t可增删行列\n第二行\t\t".into(),
        "chart" => serde_json::to_string_pretty(&json!({
            "title": "未命名图表", "unit": "", "threshold": Value::Null, "thresholdLabel": "",
            "data": [["类别一", 12], ["类别二", 26], ["类别三", 18], ["类别四", 31]]
        })).unwrap_or_default(),
        "web" => "<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\">\n<title>未命名网页</title>\n<style>body{font-family:\"Microsoft YaHei\",sans-serif;margin:40px auto;max-width:560px;padding:0 20px;color:#1F1F1F}button{height:38px;padding:0 18px;border:none;border-radius:10px;background:#274B73;color:#fff;font-size:14px;cursor:pointer}</style>\n</head><body>\n<h1>未命名网页</h1>\n<p>切到「源码」改这里，预览会实时更新。</p>\n<button onclick=\"this.textContent='点过了'\">点我试试</button>\n</body></html>".into(),
        "code" => "# 未命名脚本\n# 切到「编辑」写代码，保存后生成新版本\n\ndef main():\n    print(\"你好，研伴\")\n\nif __name__ == \"__main__\":\n    main()\n".into(),
        "slides" => "演示文稿\n# 未命名演示\n副标题写在这里\n---\n第一部分\n## 这一页讲什么\n- 要点一\n- 要点二\n---\n总结\n## 结论\n- 结论一\n- 下一步".into(),
        _ => String::new(),
    }
}
