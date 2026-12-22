//! On-demand online download for the full agency-agents-zh expert library.
//! Only a summon triggers a download; the parsed expert is persisted in the
//! local ecosystem snapshot and reused until the user removes the cache.
use crate::Expert;
use std::time::Duration;

fn client() -> Result<reqwest::Client, String> {
    crate::productivity::network(reqwest::Client::builder())
        .user_agent("yanban/1.1 expert-download")
        .timeout(Duration::from_secs(60))
        .build()
        .map_err(|_| "无法创建专家下载网络客户端".into())
}

fn raw_url(expert: &Expert) -> Result<String, String> {
    let source = expert.source.as_ref().ok_or("该专家没有在线来源")?;
    if source.package != "agency-agents-zh" {
        return Err("该专家不是 agency-agents-zh 在线专家".into());
    }
    let repo = source
        .url
        .trim_end_matches('/')
        .strip_prefix("https://github.com/")
        .ok_or("专家来源地址不是 GitHub")?;
    let revision = if source.revision.trim().is_empty() { "main" } else { source.revision.trim() };
    let path = source.path.trim_start_matches('/');
    if path.split('/').any(|part| part == ".." || part.is_empty()) {
        return Err("专家来源路径无效".into());
    }
    Ok(format!("https://raw.githubusercontent.com/{repo}/{revision}/{path}"))
}

pub async fn download(expert: &Expert) -> Result<Expert, String> {
    let url = raw_url(expert)?;
    let source = expert.source.as_ref().unwrap();
    let client = client()?;
    let mut bytes = None;
    let mut last = String::new();
    for _ in 0..3 {
        match client.get(&url).send().await {
            Ok(response) if response.status().is_success() => {
                if response.content_length().is_some_and(|size| size > 512 * 1024) {
                    return Err("专家文件超过 512 KiB，已拒绝".into());
                }
                bytes = Some(response.bytes().await.map_err(|error| format!("读取专家文件失败：{error}"))?.to_vec());
                break;
            }
            Ok(response) => last = format!("HTTP {}", response.status()),
            Err(error) => last = error.to_string(),
        }
        tokio::time::sleep(std::time::Duration::from_millis(700)).await;
    }
    let bytes = match bytes {
        Some(bytes) => bytes,
        None => {
            // Fallback to the GitHub Contents API when raw.githubusercontent is flaky.
            let repo = source.url.trim_end_matches('/').strip_prefix("https://github.com/").ok_or("专家来源地址不是 GitHub")?;
            let revision = if source.revision.trim().is_empty() { "main" } else { source.revision.trim() };
            let encoded = source.path.split('/').map(|part| part.replace(' ', "%20")).collect::<Vec<_>>().join("/");
            let api = format!("https://api.github.com/repos/{repo}/contents/{encoded}?ref={revision}");
            let response = client.get(&api).send().await.map_err(|error| format!("在线下载专家失败：{error}"))?;
            if !response.status().is_success() {
                return Err(format!("在线下载专家失败：{last}；GitHub API HTTP {}", response.status()));
            }
            let value = response.json::<serde_json::Value>().await.map_err(|_| "专家文件 JSON 无效")?;
            use base64::{engine::general_purpose::STANDARD, Engine};
            let content = value["content"].as_str().ok_or("专家文件内容缺失")?;
            STANDARD.decode(content.split_whitespace().collect::<String>()).map_err(|_| "专家文件解码失败")?
        }
    };
    if bytes.len() > 512 * 1024 {
        return Err("专家文件超过 512 KiB，已拒绝".into());
    }
    let parsed = crate::expert_catalog::convert_agency_markdown(&source.path, &bytes, &source.revision)?;
    if parsed.id != expert.id {
        return Err("下载的专家与原条目不一致，已拒绝缓存".into());
    }
    Ok(parsed)
}

/// True when an expert must be downloaded before use (agency package only).
pub fn requires_download(expert: &Expert) -> bool {
    expert.source.as_ref().is_some_and(|source| source.package == "agency-agents-zh")
}
