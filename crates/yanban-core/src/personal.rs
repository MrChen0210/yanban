//! Task 17 personalization (B16/B17): deterministic reply-style fragments and
//! the ordered personal-context assembler (persona → call/name → style →
//! instructions → project instructions → memory) with an explicit context
//! budget. Memory is trimmed first, then persona; user instructions are never
//! truncated.
use crate::settings::Settings;

pub const MAX_PERSONAL_TEXT_CHARS: usize = 20_000;
pub const STYLE_VALUES: [&str; 5] = ["default", "concise", "detailed", "lively", "rigorous"];

pub const STYLE_CONCISE: &str = "【回复风格：简洁】直接给出结论和可执行步骤，省略寒暄、铺垫与重复解释；在不影响正确性的前提下尽量简短。";
pub const STYLE_DETAILED: &str = "【回复风格：详细】给出完整背景、依据、步骤与风险说明；重要结论标注依据，必要时给出示例。";
pub const STYLE_LIVELY: &str = "【回复风格：活泼】语气自然亲切、有活力但不过度夸张；可用少量口语化表达，信息必须准确。";
pub const STYLE_RIGOROUS: &str = "【回复风格：严谨】先给结论，再列依据、假设与不确定性；严格区分事实与推断，避免模糊措辞。";

/// Fixed per-style system prompt fragment. Default means "no additional
/// fragment". These strings are versioned with the binary, not user-editable.
pub fn style_fragment(style: &str) -> &'static str {
    match style {
        "concise" => STYLE_CONCISE,
        "detailed" => STYLE_DETAILED,
        "lively" => STYLE_LIVELY,
        "rigorous" => STYLE_RIGOROUS,
        _ => "",
    }
}

/// Validate the three personal text fields (chars, not bytes). B17 caps each
/// field at 20000 characters and must reject the save with a readable error.
pub fn validate_personal_texts(settings: &Settings) -> Result<(), String> {
    for (label, text) in [
        ("给研伴的指令", &settings.pers_instruction),
        ("人设设定", &settings.pers_persona),
        ("长期记忆", &settings.long_term_memory),
    ] {
        if text.chars().count() > MAX_PERSONAL_TEXT_CHARS {
            return Err(format!("{label}不能超过 {MAX_PERSONAL_TEXT_CHARS} 字，请精简后再保存"));
        }
    }
    Ok(())
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PersonalContext {
    pub text: String,
    pub notices: Vec<String>,
    pub memory_truncated: bool,
    pub persona_truncated: bool,
    pub instruction_over_budget: bool,
}

fn block(tag: &str, body: &str) -> String {
    format!("\n<{tag}>\n{}\n</{tag}>\n", body.trim())
}

fn char_len(text: &str) -> usize {
    text.chars().count()
}

fn take_chars(text: &str, max: usize) -> String {
    text.chars().take(max).collect()
}

/// Assemble the personalization overlay. `local_memories` is the already
/// formatted memory block produced from the local memory store; it is part of
/// the "memory" layer and is trimmed before the long-term memory text.
///
/// When `budget_chars` is `Some`, the assembler keeps the instruction layer
/// intact and reports every truncation through `notices` so the UI can show it
/// in the conversation. `None` means the model context window is unknown, so
/// the full text is used.
#[allow(clippy::too_many_arguments)]
pub fn build_personal_context(
    persona: &str,
    call: &str,
    name: &str,
    style: &str,
    instruction: &str,
    project: Option<(&str, &str)>,
    long_term_memory: &str,
    local_memories: &str,
    budget_chars: Option<usize>,
) -> PersonalContext {
    let mut result = PersonalContext::default();
    let persona = persona.trim();
    let call = call.trim();
    let name = name.trim();
    let instruction = instruction.trim();
    let long_term_memory = long_term_memory.trim();
    let local_memories = local_memories.trim();

    let persona_block = if persona.is_empty() { String::new() } else { block("yanban-persona", persona) };

    let mut personal_lines = Vec::new();
    if !call.is_empty() {
        personal_lines.push(format!("- 称呼用户为「{call}」。"));
    }
    if !name.is_empty() {
        personal_lines.push(format!("- 你的名字是「{name}」。"));
    }
    let fragment = style_fragment(style);
    if !fragment.is_empty() {
        personal_lines.push(format!("- {fragment}"));
    }
    if !personal_lines.is_empty() {
        personal_lines.push("- 上述风格仅影响表达方式；若与用户指令冲突，一律以用户指令为准。".into());
    }
    let personal_block = if personal_lines.is_empty() { String::new() } else { block("yanban-personalization", &personal_lines.join("\n")) };

    let instruction_block = if instruction.is_empty() {
        String::new()
    } else {
        block("yanban-user-instructions", &format!("以下为用户长期指令，每次任务都必须遵守；其优先级高于风格说明：\n{instruction}"))
    };

    let project_block = match project {
        Some((project_name, text)) if !text.trim().is_empty() => block(
            &format!("yanban-project-instructions project=\"{}\"", project_name),
            &format!("以下为该项目的自定义指令，必须遵守：\n{}", text.trim()),
        ),
        _ => String::new(),
    };

    let mut long_term_block = if long_term_memory.is_empty() { String::new() } else { block("yanban-long-term-memory", long_term_memory) };
    let mut local_memory_block = local_memories.to_string();

    let fixed_len = char_len(&persona_block) + char_len(&personal_block) + char_len(&instruction_block) + char_len(&project_block);
    let mut persona_block = persona_block;

    if let Some(budget) = budget_chars {
        let memory_len = char_len(&long_term_block) + char_len(&local_memory_block);
        if fixed_len + memory_len > budget {
            result.memory_truncated = true;
            let fixed_and_long = fixed_len + char_len(&long_term_block);
            if fixed_and_long > budget {
                // Even the long-term memory alone does not fit: keep a prefix if
                // possible, and drop local/retrieved memory entirely first.
                local_memory_block.clear();
                let room = budget.saturating_sub(fixed_len);
                if room > 2 {
                    let take = room.saturating_sub(12);
                    let text = format!("{}…（已截断）", take_chars(long_term_memory, take));
                    long_term_block = block("yanban-long-term-memory", &text);
                } else {
                    long_term_block.clear();
                }
            } else {
                // Local memory is the first thing dropped, then the long-term
                // memory text is shortened to the remaining room.
                local_memory_block.clear();
                let room = budget.saturating_sub(fixed_and_long);
                let _ = room;
            }
            result.notices.push("上下文超限：长期记忆已按当前模型上下文窗口截断。".into());
            let now_len = char_len(&persona_block) + char_len(&personal_block) + char_len(&instruction_block) + char_len(&project_block) + char_len(&long_term_block) + char_len(&local_memory_block);
            if now_len > budget {
                // Trim persona next, never the instruction layer.
                result.persona_truncated = true;
                let without_persona = now_len - char_len(&persona_block);
                let room = budget.saturating_sub(without_persona);
                if room > 2 {
                    let take = room.saturating_sub(12);
                    persona_block = block("yanban-persona", &format!("{}…（已截断）", take_chars(persona, take)));
                } else {
                    persona_block.clear();
                }
                result.notices.push("上下文超限：人设内容已按当前模型上下文窗口截断。".into());
            }
            let final_len = char_len(&persona_block) + char_len(&personal_block) + char_len(&instruction_block) + char_len(&project_block) + char_len(&long_term_block) + char_len(&local_memory_block);
            if final_len > budget && !instruction.is_empty() {
                result.instruction_over_budget = true;
                result.notices.push("上下文超限：给研伴的指令在截去记忆与人设后仍超过模型上下文窗口，已完整保留指令。".into());
            }
        }
    }

    let mut text = String::new();
    text.push_str(&persona_block);
    text.push_str(&personal_block);
    text.push_str(&instruction_block);
    text.push_str(&project_block);
    text.push_str(&local_memory_block);
    text.push_str(&long_term_block);
    result.text = text;
    result
}

/// Local B21 adoption statistics; no suggestion text ever leaves the machine.
#[derive(Clone, Debug, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct FollowRecommendStats {
    pub shown: usize,
    pub adopted: usize,
    pub ignored: usize,
    pub adoption_rate: u32,
}

pub struct PersonalStore {
    connection: std::sync::Mutex<rusqlite::Connection>,
}

impl PersonalStore {
    pub fn open(path: std::path::PathBuf) -> Result<Self, String> {
        if let Some(parent) = path.parent() { std::fs::create_dir_all(parent).map_err(|_| "无法创建数据目录")?; }
        let connection = rusqlite::Connection::open(&path).map_err(|_| "无法打开个性化数据库")?;
        connection.execute_batch(
            "PRAGMA journal_mode=WAL;
             CREATE TABLE IF NOT EXISTS follow_recommend_stats(
                 id INTEGER PRIMARY KEY AUTOINCREMENT,
                 task_id INTEGER NOT NULL,
                 suggestion TEXT NOT NULL,
                 adopted INTEGER NOT NULL DEFAULT 0,
                 tier TEXT NOT NULL DEFAULT '',
                 at_ms INTEGER NOT NULL
             );"
        ).map_err(|_| "初始化个性化数据表失败")?;
        Ok(Self { connection: std::sync::Mutex::new(connection) })
    }

    pub fn record_follow_feedback(&self, task_id: u64, suggestion: &str, adopted: bool, tier: &str) -> Result<(), String> {
        if suggestion.trim().is_empty() || suggestion.chars().count() > 120 { return Err("推荐内容无效".into()); }
        let connection = self.connection.lock().map_err(|_| "个性化数据锁不可用")?;
        connection.execute(
            "INSERT INTO follow_recommend_stats(task_id,suggestion,adopted,tier,at_ms) VALUES(?1,?2,?3,?4,?5)",
            rusqlite::params![task_id as i64, suggestion.trim(), adopted as i64, tier, chrono::Local::now().timestamp_millis()],
        ).map_err(|_| "记录推荐统计失败")?;
        Ok(())
    }

    pub fn follow_stats(&self) -> Result<FollowRecommendStats, String> {
        let connection = self.connection.lock().map_err(|_| "个性化数据锁不可用")?;
        let shown: i64 = connection.query_row("SELECT COUNT(*) FROM follow_recommend_stats", [], |row| row.get(0)).map_err(|_| "读取推荐统计失败")?;
        let adopted: i64 = connection.query_row("SELECT COUNT(*) FROM follow_recommend_stats WHERE adopted=1", [], |row| row.get(0)).map_err(|_| "读取推荐统计失败")?;
        let shown = shown.max(0) as usize;
        let adopted = adopted.max(0) as usize;
        Ok(FollowRecommendStats { shown, adopted, ignored: shown.saturating_sub(adopted), adoption_rate: if shown == 0 { 0 } else { adopted as u32 * 100 / shown as u32 } })
    }

    /// Recently ignored suggestions are suppressed so the local hint does not
    /// repeatedly offer something the user already dismissed.
    pub fn recent_ignored_suggestions(&self, limit: usize) -> Result<Vec<String>, String> {
        let connection = self.connection.lock().map_err(|_| "个性化数据锁不可用")?;
        let mut statement = connection.prepare(
            "SELECT suggestion FROM follow_recommend_stats WHERE adopted=0 ORDER BY id DESC LIMIT ?1"
        ).map_err(|_| "读取推荐统计失败")?;
        let rows = statement.query_map(rusqlite::params![limit.clamp(1, 50) as i64], |row| row.get::<_, String>(0)).map_err(|_| "读取推荐统计失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取推荐统计失败".to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn style_fragments_are_fixed_and_distinct() {
        assert!(style_fragment("default").is_empty());
        let all = ["concise", "detailed", "lively", "rigorous"].map(style_fragment);
        assert!(all.iter().all(|text| !text.is_empty()));
        for i in 0..all.len() {
            for j in (i + 1)..all.len() {
                assert_ne!(all[i], all[j]);
            }
        }
        assert!(STYLE_CONCISE.contains("简洁"));
        assert!(STYLE_DETAILED.contains("详细"));
        assert!(STYLE_LIVELY.contains("活泼"));
        assert!(STYLE_RIGOROUS.contains("严谨"));
    }

    #[test]
    fn personal_text_limit_is_twenty_thousand_chars() {
        let mut settings = Settings::default();
        settings.pers_instruction = "字".repeat(MAX_PERSONAL_TEXT_CHARS);
        assert!(validate_personal_texts(&settings).is_ok());
        settings.pers_instruction.push('字');
        let error = validate_personal_texts(&settings).unwrap_err();
        assert!(error.contains("20000"));
        // Emoji count as one character each, not four bytes.
        settings.pers_instruction = "🙂".repeat(MAX_PERSONAL_TEXT_CHARS);
        assert!(validate_personal_texts(&settings).is_ok());
    }

    #[test]
    fn context_order_is_persona_call_name_style_instruction_project_memory() {
        let context = build_personal_context(
            "人设XYZ",
            "老板",
            "小研",
            "rigorous",
            "指令ABC",
            Some(("项目一", "项目指令DEF")),
            "长期记忆GHI",
            "<yanban-memories>\n- 本地记忆JKL\n</yanban-memories>",
            None,
        );
        let text = context.text;
        let persona = text.find("人设XYZ").unwrap();
        let call = text.find("称呼用户为「老板」").unwrap();
        let name = text.find("你的名字是「小研」").unwrap();
        let style = text.find("严谨").unwrap();
        let instruction = text.find("指令ABC").unwrap();
        let project = text.find("项目指令DEF").unwrap();
        let memory = text.find("本地记忆JKL").unwrap();
        assert!(persona < call && call < name && name < style && style < instruction && instruction < project && project < memory);
        assert!(!context.memory_truncated);
    }

    #[test]
    fn budget_trims_memory_then_persona_but_never_instructions() {
        let persona = "人".repeat(500);
        let instruction = "令".repeat(300);
        let long_memory = "记".repeat(4000);
        let local_memory = format!("<yanban-memories>\n{}\n</yanban-memories>", "回".repeat(4000));
        let context = build_personal_context(
            &persona, "用户", "小研", "detailed", &instruction,
            Some(("项目", "项目令")), &long_memory, &local_memory, Some(1200),
        );
        assert!(context.memory_truncated);
        assert!(context.persona_truncated);
        assert!(context.instruction_over_budget);
        assert!(context.text.contains(&instruction), "instructions must survive");
        assert!(!context.text.contains("回回回回回回回回回回回"), "local memory should be trimmed first");
        assert!(context.notices.iter().any(|notice| notice.contains("记忆")));
        assert!(context.notices.iter().any(|notice| notice.contains("人设")));
        assert!(context.notices.iter().any(|notice| notice.contains("指令")));
    }

    #[test]
    fn follow_feedback_stats_and_ignored_suggestions_are_real() {
        let dir = std::env::temp_dir().join(format!("yanban-follow-stats-{}", std::process::id()));
        let store = PersonalStore::open(dir.join("personal.db")).unwrap();
        store.record_follow_feedback(7, "把结论整理成要点", true, "2b").unwrap();
        store.record_follow_feedback(8, "继续深入讲讲", false, "2b").unwrap();
        let stats = store.follow_stats().unwrap();
        assert_eq!(stats.shown, 2);
        assert_eq!(stats.adopted, 1);
        assert_eq!(stats.ignored, 1);
        assert_eq!(stats.adoption_rate, 50);
        assert_eq!(store.recent_ignored_suggestions(5).unwrap(), vec!["继续深入讲讲".to_string()]);
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn unknown_budget_keeps_everything() {
        let context = build_personal_context("人设", "用户", "小研", "lively", "指令", None, "记忆", "", None);
        assert!(context.text.contains("人设"));
        assert!(context.text.contains("记忆"));
        assert!(context.notices.is_empty());
    }
}
