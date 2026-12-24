//! Task 17 local recommendations (B20 home cards, B21 follow-up prediction).
//! Everything here is pure local data: no cloud model calls, no network.
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct HomeRecommendation {
    pub id: String,
    pub kind: String,
    pub title: String,
    pub subtitle: String,
    pub prompt: String,
    pub icon: String,
}

#[derive(Clone, Debug, Default)]
pub struct HomeRecInput {
    /// (project_id, name, updated_at_ms)
    pub projects: Vec<(String, String, u64)>,
    pub task_titles: Vec<String>,
    /// (schedule_id, prompt, run_at_ms, last_status)
    pub schedules: Vec<(String, String, u64, Option<String>)>,
    /// (item_id, name, created_at_ms)
    pub knowledge_files: Vec<(String, String, u64)>,
    pub now_ms: u64,
}

fn short(text: &str, max: usize) -> String {
    let trimmed = text.trim();
    let count = trimmed.chars().count();
    if count <= max { trimmed.into() } else { format!("{}…", trimmed.chars().take(max.saturating_sub(1)).collect::<String>()) }
}

fn task_category(title: &str) -> Option<&'static str> {
    let lower = title.to_lowercase();
    let rules: [(&[&str], &'static str); 8] = [
        (&["代码", "编程", "程序", "bug", "接口", "函数", "脚本", "编译", "重构", "审查", "review", "code"], "代码"),
        (&["文档", "报告", "方案", "文章", "文案", "邮件", "写作", "总结", "翻译", "润色"], "文档"),
        (&["数据", "表格", "excel", "分析", "统计", "图表", "可视化"], "数据"),
        (&["调研", "研究", "资料", "文献", "论文", "research"], "调研"),
        (&["会议", "纪要", "meeting"], "会议"),
        (&["计划", "安排", "步骤", "流程", "清单", "日程"], "计划"),
        (&["设计", "海报", "视觉", "品牌", "ui", "ux"], "设计"),
        (&["测试", "用例", "qa", "test"], "测试"),
    ];
    rules.iter().find_map(|(words, category)| words.iter().any(|word| lower.contains(word)).then_some(*category))
}

fn category_prompt(category: &str) -> &'static str {
    match category {
        "代码" => "继续上次的代码任务：帮我检查现有实现并补齐测试",
        "文档" => "继续上次的文档任务：帮我先整理一份结构化提纲",
        "数据" => "继续上次的数据任务：帮我分析这批数据的异常与趋势",
        "调研" => "继续上次的调研任务：帮我补充资料来源并整理结论",
        "会议" => "继续上次的会议任务：把结论和待办整理成清单",
        "计划" => "继续上次的计划任务：把下一步拆成可执行步骤",
        "设计" => "继续上次的设计任务：给出两个可落地的视觉方向",
        "测试" => "继续上次的测试任务：补充异常与边界用例",
        _ => "继续上次的任务",
    }
}

/// B20: at most four cards, one per local data source, never padded. Empty
/// input (fresh install) returns an empty list.
pub fn home_recommendations(input: &HomeRecInput) -> Vec<HomeRecommendation> {
    let mut items = Vec::new();

    if let Some((id, name, updated)) = input.projects.iter().max_by_key(|(_, _, updated)| *updated) {
        items.push(HomeRecommendation {
            id: format!("project:{id}"),
            kind: "project".into(),
            title: format!("继续项目「{}」", short(name, 22)),
            subtitle: if *updated >= 1_577_836_800_000 { format!("最近项目 · 更新于 {}", crate::knowledge_store::format_ms(*updated)) } else { "最近项目".into() },
            prompt: format!("继续推进项目「{}」：帮我把下一步任务列出来", name),
            icon: "folder".into(),
        });
    }

    let mut counts: BTreeMap<&'static str, usize> = BTreeMap::new();
    for title in &input.task_titles {
        if let Some(category) = task_category(title) {
            *counts.entry(category).or_default() += 1;
        }
    }
    if let Some((category, count)) = counts.iter().max_by_key(|(_, count)| **count).filter(|(_, count)| **count >= 2) {
        items.push(HomeRecommendation {
            id: format!("task-type:{category}"),
            kind: "task_type".into(),
            title: format!("常用任务 · {category}"),
            subtitle: format!("最近出现 {count} 次"),
            prompt: category_prompt(category).into(),
            icon: "spark".into(),
        });
    }

    let unfinished = input
        .schedules
        .iter()
        .filter(|(_, _, _, status)| status.as_deref() != Some("done"))
        .min_by_key(|(_, _, run_at, _)| *run_at);
    if let Some((id, prompt, _, _)) = unfinished {
        items.push(HomeRecommendation {
            id: format!("schedule:{id}"),
            kind: "schedule".into(),
            title: format!("定时任务「{}」", short(prompt, 20)),
            subtitle: "未完成定时产物".into(),
            prompt: prompt.clone(),
            icon: "clock".into(),
        });
    }

    let recent_cutoff = input.now_ms.saturating_sub(7 * 24 * 60 * 60 * 1000);
    if let Some((id, name, created)) = input
        .knowledge_files
        .iter()
        .filter(|(_, _, created)| *created >= recent_cutoff)
        .max_by_key(|(_, _, created)| *created)
    {
        items.push(HomeRecommendation {
            id: format!("knowledge:{id}"),
            kind: "knowledge".into(),
            title: format!("查看「{}」", short(name, 22)),
            subtitle: if *created >= 1_577_836_800_000 { format!("知识库新文件 · {}", crate::knowledge_store::format_ms(*created)) } else { "知识库新文件".into() },
            prompt: format!("帮我总结知识库文件「{}」的要点", name),
            icon: "doc".into(),
        });
    }

    items.truncate(4);
    items
}

/// B21 prompt for the local prediction model. Only the most recent three
/// rounds are used; the prompt asks for a single ≤30-character sentence.
pub fn build_follow_prompt(rounds: &[(String, String)]) -> String {
    let mut transcript = String::new();
    for (role, text) in rounds.iter().rev().take(6).rev() {
        let label = if role == "assistant" { "研伴" } else { "用户" };
        transcript.push_str(label);
        transcript.push_str("：");
        transcript.push_str(&short(text, 40));
        transcript.push('\n');
    }
    format!(
        "根据对话预测用户下一句，只输出一句不超过30字的中文。\n{}\n用户会说：",
        transcript.trim()
    )
}

/// Take the model's first meaningful line, strip wrapping quotes and trailing
/// punctuation, and enforce the ≤30-character contract. `None` means the
/// prediction is unusable and must not be shown.
pub fn sanitize_follow_suggestion(raw: &str) -> Option<String> {
    let line = raw.lines().map(str::trim).find(|line| !line.is_empty())?;
    let cleaned = line
        .trim_matches(|ch: char| matches!(ch, '「' | '」' | '“' | '”' | '"' | '\'' | '『' | '』' | '（' | '）' | '《' | '》'))
        .trim()
        .trim_end_matches(|ch: char| matches!(ch, '。' | '！' | '!' | '；' | ';' | '，' | ','))
        .trim();
    if cleaned.is_empty() { return None; }
    let count = cleaned.chars().count();
    if count > 30 { return None; }
    Some(cleaned.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn fresh_install_has_no_cards() {
        assert!(home_recommendations(&HomeRecInput::default()).is_empty());
    }

    #[test]
    fn each_real_source_adds_one_card_at_most_four() {
        let input = HomeRecInput {
            projects: vec![("p1".into(), "网站改版".into(), 100)],
            task_titles: vec!["修复登录 bug".into(), "检查接口代码".into(), "写一份周报".into()],
            schedules: vec![("s1".into(), "每天早上汇总新闻".into(), 10, None)],
            knowledge_files: vec![("k1".into(), "产品需求.pdf".into(), 5_000)],
            now_ms: 10_000,
        };
        let items = home_recommendations(&input);
        assert_eq!(items.len(), 4);
        assert!(items.iter().any(|item| item.kind == "project"));
        assert!(items.iter().any(|item| item.kind == "task_type" && item.title.contains("代码")));
        assert!(items.iter().any(|item| item.kind == "schedule"));
        assert!(items.iter().any(|item| item.kind == "knowledge"));
    }

    #[test]
    fn follow_prompt_and_sanitizer_follow_contract() {
        let prompt = build_follow_prompt(&[
            ("user".into(), "帮我审一下这段代码".into()),
            ("assistant".into(), "这里有两个并发问题".into()),
        ]);
        assert!(prompt.contains("不超过30字"));
        assert_eq!(sanitize_follow_suggestion("「把刚才的结论整理成要点清单。」"), Some("把刚才的结论整理成要点清单".into()));
        assert_eq!(sanitize_follow_suggestion(""), None);
        assert_eq!(sanitize_follow_suggestion(&"长".repeat(31)), None);
    }
}
