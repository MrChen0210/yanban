//! Pure rules for the agent page (B23 complexity detection) and the voice
//! presets shared by the desktop shell (B40/B41).

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct VoicePreset {
    pub id: &'static str,
    pub label: &'static str,
    pub description: &'static str,
}

/// B41 preset voice list. `life_jiejie` is the owner-selected default and is
/// mapped to the real installed offline Chinese system voice by the desktop
/// shell; no cloud call is made.
pub const VOICE_PRESETS: [VoicePreset; 4] = [
    VoicePreset { id: "life_jiejie", label: "生活静姐", description: "默认音色 · 温柔自然的生活女声" },
    VoicePreset { id: "gentle_female", label: "温柔女声", description: "轻声细语，适合长文朗读" },
    VoicePreset { id: "news_anchor", label: "新闻主播", description: "清晰稳重，适合资讯播报" },
    VoicePreset { id: "english_female", label: "英文女声", description: "英文内容优先使用" },
];

pub const VOICE_RATES: [f64; 4] = [0.75, 1.0, 1.25, 1.5];

pub fn voice_preset(id: &str) -> Option<VoicePreset> {
    VOICE_PRESETS.iter().copied().find(|preset| preset.id == id)
}

pub fn voice_id_for_language(voice_id: &str, language: &str) -> &'static str {
    let preset = voice_preset(voice_id).unwrap_or(VOICE_PRESETS[0]);
    if language.eq_ignore_ascii_case("en") && preset.id != "english_female" {
        // The desktop shell still records the user's chosen preset; only the
        // physical installed voice is switched for English text.
        return preset.id;
    }
    preset.id
}

/// B23 complex-task heuristic. The final decision is still made by the real
/// orchestration planner (a plan with ≥2 subtasks); this only avoids paying for
/// a planner call on obviously single-step prompts.
pub fn looks_complex(prompt: &str) -> bool {
    let text = prompt.trim();
    if text.chars().count() < 24 {
        return false;
    }
    let lower = text.to_lowercase();
    let multi_step = [
        "然后", "并且", "分别", "同时", "先", "再", "最后", "步骤", "流程", "拆分", "拆解", "对比", "整理", "批量", "多文件", "多个文件",
        "step", "then", "and also", "finally", "workflow", "compare", "batch",
    ]
    .iter()
    .filter(|word| lower.contains(*word))
    .count();
    let file_hits = [".md", ".txt", ".json", ".rs", ".ts", ".js", ".py", ".html", ".css", ".docx", ".xlsx", ".pdf"]
        .iter()
        .filter(|extension| lower.contains(*extension))
        .count();
    let numbered = text.lines().filter(|line| {
        let line = line.trim_start();
        line.starts_with("- ") || line.starts_with("* ") || line.chars().take_while(|ch| ch.is_ascii_digit()).count() > 0 && line.contains('.')
    }).count();
    multi_step >= 2 || file_hits >= 2 || (numbered >= 2 && multi_step >= 1) || (file_hits >= 1 && multi_step >= 1)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn simple_questions_are_not_split() {
        assert!(!looks_complex("你好"));
        assert!(!looks_complex("帮我写一个函数判断回文"));
    }

    #[test]
    fn multi_file_multi_step_is_complex() {
        assert!(looks_complex("请分别修改 a.md 和 b.md，然后整理结果并对比差异"));
    }

    #[test]
    fn voice_default_is_life_jiejie() {
        assert_eq!(VOICE_PRESETS[0].id, "life_jiejie");
        assert!(voice_preset("life_jiejie").is_some());
        assert!(voice_preset("nope").is_none());
        assert_eq!(VOICE_RATES, [0.75, 1.0, 1.25, 1.5]);
    }
}
