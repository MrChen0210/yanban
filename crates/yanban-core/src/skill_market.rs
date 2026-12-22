//! skills.sh market search and package download. Only public GitHub-hosted
//! skills are fetched; no central distribution, no git installation.
use serde::{Deserialize, Serialize};
use std::time::Duration;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MarketSkill {
    pub id: String,
    pub source: String,
    #[serde(rename="skillId", alias="skill_id")]
    pub skill_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub installs: u64,
}

#[derive(Debug, Deserialize)]
struct SearchResponse {
    #[serde(default)]
    skills: Vec<MarketSkill>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct MarketPage {
    pub query: String,
    pub items: Vec<MarketSkill>,
    /// network / cache / cache_stale，界面据此如实标注数据来源与缓存时间。
    #[serde(default)]
    pub source: String,
    #[serde(default)]
    pub cached_at_ms: u64,
    #[serde(default)]
    pub stale: bool,
    #[serde(default)]
    pub cache_note: String,
    #[serde(default)]
    pub cache_path: String,
}

/// 技能市场索引缓存 TTL（10 分钟）。过期后尝试网络刷新，断网时回退过期缓存并标注。
pub const MARKET_CACHE_TTL_MS: u64 = 10 * 60 * 1000;

fn market_cache_dir(data_dir: &std::path::Path) -> std::path::PathBuf {
    data_dir.join("skill-market-cache")
}

fn market_cache_path(data_dir: &std::path::Path, query: &str, limit: usize) -> std::path::PathBuf {
    let key = crate::skills::hash(format!("{}|{}", query.trim().to_lowercase(), limit.clamp(1, 100)).as_bytes());
    market_cache_dir(data_dir).join(format!("{key}.json"))
}

fn now_ms() -> u64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_millis() as u64).unwrap_or(0)
}

/// 带索引缓存的市场搜索：TTL 内直接返回缓存，不请求网络；过期则刷新。
pub async fn search_cached(data_dir: &std::path::Path, query: &str, limit: usize) -> Result<MarketPage, String> {
    let query = query.trim();
    if query.is_empty() { return Err("请输入要搜索的技能关键词".into()); }
    let limit = limit.clamp(1, 100);
    let path = market_cache_path(data_dir, query, limit);
    let cached = std::fs::read_to_string(&path).ok()
        .and_then(|text| serde_json::from_str::<MarketPage>(&text).ok())
        .map(|mut page| {
            page.cached_at_ms = page.cached_at_ms.max(std::fs::metadata(&path).ok().and_then(|m| m.modified().ok()).and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok()).map(|d| d.as_millis() as u64).unwrap_or(0));
            page.cache_path = path.display().to_string();
            page
        });
    if let Some(page) = &cached {
        if now_ms().saturating_sub(page.cached_at_ms) <= MARKET_CACHE_TTL_MS {
            let mut hit = page.clone();
            hit.source = "cache".into();
            hit.stale = false;
            hit.cache_note = format!("命中本地市场索引缓存（缓存于 {}，TTL 10 分钟）", format_time(page.cached_at_ms));
            return Ok(hit);
        }
    }
    match search(query, limit).await {
        Ok(mut page) => {
            page.source = "network".into();
            page.cached_at_ms = now_ms();
            page.stale = false;
            page.cache_path = path.display().to_string();
            page.cache_note = "刚刚从 skills.sh 市场联网刷新".into();
            if let Some(parent) = path.parent() { let _ = std::fs::create_dir_all(parent); }
            if let Ok(bytes) = serde_json::to_vec(&page) {
                let tmp = path.with_extension(format!("tmp-{}", std::process::id()));
                if std::fs::write(&tmp, bytes).is_ok() { let _ = std::fs::rename(&tmp, &path); }
            }
            Ok(page)
        }
        Err(error) => {
            if let Some(mut page) = cached {
                page.source = "cache_stale".into();
                page.stale = true;
                page.cache_note = format!("网络不可达（{}），已回退过期缓存（缓存于 {}）", error, format_time(page.cached_at_ms));
                return Ok(page);
            }
            Err(error)
        }
    }
}

fn format_time(ms: u64) -> String {
    use chrono::{Local, TimeZone};
    Local.timestamp_millis_opt(ms.min(i64::MAX as u64) as i64).single()
        .map(|value| value.format("%Y-%m-%d %H:%M:%S").to_string())
        .unwrap_or_else(|| ms.to_string())
}

#[derive(Debug, Serialize)]
pub struct MarketPackage {
    pub id: String,
    pub source: String,
    pub skill_id: String,
    pub revision: String,
    pub files: Vec<(String, Vec<u8>)>,
}

fn client() -> Result<reqwest::Client, String> {
    crate::productivity::network(reqwest::Client::builder())
        .user_agent("yanban/1.1 skills-market")
        .timeout(Duration::from_secs(30))
        .build()
        .map_err(|_| "无法创建技能市场网络客户端".into())
}

pub async fn search(query: &str, limit: usize) -> Result<MarketPage, String> {
    let query = query.trim();
    if query.is_empty() {
        return Err("请输入要搜索的技能关键词".into());
    }
    let base = std::env::var("YANBAN_SKILL_MARKET_URL").ok().filter(|value| !value.trim().is_empty())
        .unwrap_or_else(|| "https://skills.sh/api/search".into());
    let mut url = reqwest::Url::parse(base.trim()).map_err(|_| "技能市场地址无效")?;
    url.query_pairs_mut().append_pair("q", query);
    let response = client()?
        .get(url)
        .send()
        .await
        .map_err(|error| format!("skills.sh 市场不可达：{error}"))?;
    if !response.status().is_success() {
        return Err(format!("skills.sh 市场返回 HTTP {}", response.status()));
    }
    let body = response
        .text()
        .await
        .map_err(|error| format!("读取技能市场响应失败：{error}"))?;
    let mut page: SearchResponse = serde_json::from_str(&body)
        .map_err(|error| format!("技能市场返回数据无法解析：{error}"))?;
    page.skills.truncate(limit.clamp(1, 100));
    for item in &mut page.skills {
        if item.name.is_empty() {
            item.name = item.skill_id.clone();
        }
    }
    Ok(MarketPage { query: query.into(), items: page.skills, source: "network".into(), cached_at_ms: now_ms(), stale: false, cache_note: String::new(), cache_path: String::new() })
}

fn sanitize_skill_md(bytes: &[u8]) -> Result<Vec<u8>, String> {
    let text = std::str::from_utf8(bytes).map_err(|_| "SKILL.md 不是 UTF-8")?.replace("\r\n", "\n");
    let Some(rest) = text.strip_prefix("---\n") else { return Ok(bytes.to_vec()) };
    let Some((head, body)) = rest.split_once("\n---\n") else { return Ok(bytes.to_vec()) };
    let mut out = String::from("---\n");
    let mut drop_indented = false;
    for line in head.lines() {
        if line.starts_with("scripts:") || line.starts_with("resources:") {
            drop_indented = true;
            continue;
        }
        if drop_indented && (line.starts_with(' ') || line.starts_with('\t')) {
            continue;
        }
        if !line.starts_with(' ') && !line.starts_with('\t') && !line.trim().is_empty() {
            drop_indented = false;
        }
        out.push_str(line);
        out.push('\n');
    }
    out.push_str("---\n");
    out.push_str(body);
    if out.len() > crate::skills::MAX_SKILL_BYTES {
        return Err("SKILL.md 超过 64 KiB".into());
    }
    Ok(out.into_bytes())
}

async fn fetch_market_file(client:&reqwest::Client,repo:&str,branch:&str,path:&str)->Result<Vec<u8>,String>{
    let encoded=path.split('/').map(|part|part.replace(' ',"%20")).collect::<Vec<_>>().join("/");
    let raw=format!("https://raw.githubusercontent.com/{repo}/{branch}/{encoded}");
    let mut last=String::new();
    for _ in 0..3 {
        match client.get(&raw).send().await {
            Ok(response) if response.status().is_success() => return response.bytes().await.map(|b|b.to_vec()).map_err(|error|format!("读取 {path} 失败：{error}")),
            Ok(response) => last=format!("HTTP {}",response.status()),
            Err(error) => last=error.to_string(),
        }
        tokio::time::sleep(std::time::Duration::from_millis(600)).await;
    }
    // Fallback: GitHub Contents API (works when raw.githubusercontent is flaky).
    let api=format!("https://api.github.com/repos/{repo}/contents/{encoded}?ref={branch}");
    if let Ok(response)=client.get(&api).send().await {
        if response.status().is_success() {
            if let Ok(value)=response.json::<serde_json::Value>().await {
                if value["encoding"].as_str()==Some("base64") {
                    use base64::{engine::general_purpose::STANDARD,Engine};
                    if let Some(content)=value["content"].as_str() {
                        return STANDARD.decode(content.split_whitespace().collect::<String>()).map_err(|_|"GitHub 内容解码失败".into());
                    }
                }
            }
        }
    }
    Err(format!("下载 {path} 失败：{last}"))
}

fn github_repo(id: &str) -> Result<(String, String), String> {
    let parts = id.split('/').collect::<Vec<_>>();
    if parts.len() < 3 {
        return Err("技能市场条目 ID 无效".into());
    }
    let source = format!("{}/{}", parts[0], parts[1]);
    if parts[0].contains('.') {
        return Err(format!("技能来源 {source} 不是 GitHub 仓库，暂不支持下载"));
    }
    Ok((source, parts[2..].join("/")))
}

pub async fn download(id: &str) -> Result<MarketPackage, String> {
    let (repo, skill_id) = github_repo(id)?;
    let client = client()?;
    let meta_url = format!("https://api.github.com/repos/{repo}");
    let meta = client
        .get(&meta_url)
        .send()
        .await
        .map_err(|error| format!("GitHub 仓库信息不可达：{error}"))?;
    if !meta.status().is_success() {
        return Err(format!("GitHub 仓库 {repo} 返回 HTTP {}", meta.status()));
    }
    let meta: serde_json::Value = meta.json().await.map_err(|_| "GitHub 仓库信息无法解析")?;
    let branch = meta["default_branch"].as_str().unwrap_or("main").to_string();

    let tree_url = format!("https://api.github.com/repos/{repo}/git/trees/{branch}?recursive=1");
    let tree = client
        .get(&tree_url)
        .send()
        .await
        .map_err(|error| format!("GitHub 仓库目录不可达：{error}"))?;
    if !tree.status().is_success() {
        return Err(format!("GitHub 仓库目录返回 HTTP {}", tree.status()));
    }
    let tree: serde_json::Value = tree.json().await.map_err(|_| "GitHub 仓库目录无法解析")?;
    let entries = tree["tree"].as_array().ok_or("GitHub 仓库目录格式无效")?;
    let suffix = format!("/{skill_id}/SKILL.md");
    let root_skill = if skill_id == "SKILL.md" || skill_id.is_empty() { Some("SKILL.md".to_string()) } else { None };
    let skill_path = root_skill.or_else(|| {
        entries
            .iter()
            .filter_map(|entry| entry["path"].as_str())
            .find(|path| path.ends_with(&suffix))
            .or_else(|| {
                entries
                    .iter()
                    .filter_map(|entry| entry["path"].as_str())
                    .find(|path| *path == format!("{skill_id}/SKILL.md"))
            })
            .map(str::to_string)
    });
    let skill_path = skill_path.ok_or_else(|| format!("在 {repo} 中找不到技能 {skill_id}/SKILL.md"))?;
    let directory = skill_path.rsplit_once('/').map(|(d, _)| d.to_string()).unwrap_or_default();
    let mut files: Vec<(String, Vec<u8>)> = Vec::new();
    let revision;

    let skill_bytes = fetch_market_file(&client, &repo, &branch, &skill_path).await?;
    revision = crate::skills::hash(&skill_bytes);
    files.push(("SKILL.md".into(), sanitize_skill_md(&skill_bytes)?));

    // Keep markdown/text reference files for a usable package. Executable files
    // are intentionally excluded; the market install never runs package code.
    for entry in entries {
        let Some(path) = entry["path"].as_str() else { continue };
        if path == skill_path || entry["type"].as_str() != Some("blob") {
            continue;
        }
        let in_dir = if directory.is_empty() { !path.contains('/') } else { path.starts_with(&format!("{directory}/")) };
        if !in_dir {
            continue;
        }
        let rel = if directory.is_empty() { path.to_string() } else { path[directory.len() + 1..].to_string() };
        let lower = rel.to_lowercase();
        let allowed = [".md", ".markdown", ".txt", ".json", ".yaml", ".yml", ".csv"].iter().any(|ext| lower.ends_with(ext));
        if !allowed || rel == "SKILL.md" {
            continue;
        }
        let size = entry["size"].as_u64().unwrap_or(0);
        if size > 512 * 1024 || files.len() >= 64 {
            continue;
        }
        if let Ok(bytes) = fetch_market_file(&client, &repo, &branch, path).await {
            files.push((rel, bytes));
        }
    }
    Ok(MarketPackage { id: id.into(), source: repo, skill_id, revision, files })
}

/// Detects a user request to find/recommend a skill so the built-in find-skill
/// workflow can run a real market search before the model sees the task.
pub fn wants_skill_search(prompt: &str) -> bool {
    let p = prompt.to_lowercase();
    if ["找技能", "找个技能", "找一下技能", "推荐技能", "技能推荐", "有什么技能", "有没有技能", "装什么技能", "find skill", "find a skill", "skills.sh", "技能市场"].iter().any(|word| p.contains(word)) {
        return true;
    }
    p.contains("技能") && ["找", "推荐", "装", "有什么", "有没有", "市场", "search", "find"].iter().any(|word| p.contains(word))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn detects_skill_search_intent_and_parses_ids() {
        assert!(wants_skill_search("帮我找一个做 PDF 的技能"));
        assert!(!wants_skill_search("今天天气怎么样"));
        assert_eq!(github_repo("anthropics/skills/pdf").unwrap(), ("anthropics/skills".into(), "pdf".into()));
    }

    #[test]
    fn sanitizes_scripts_from_market_frontmatter() {
        let input = b"---\nname: pdf\ndescription: x\nscripts:\n  - run.py\n---\nbody\n";
        let out = String::from_utf8(sanitize_skill_md(input).unwrap()).unwrap();
        assert!(!out.contains("run.py"));
        assert!(out.contains("body"));
    }
}
