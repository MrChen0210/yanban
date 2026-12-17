//! Brand resolution, bundled brand icons and effort labels.
//!
//! The web UI only renders what this module decides. Every provider/model icon
//! comes from the official LobeHub Icons static set (MIT), embedded into the
//! Rust binary so the picker stays usable offline.

use std::collections::BTreeMap;

use crate::branding_data::BRAND_ICONS;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Brand {
    pub slug: &'static str,
    pub mono: bool,
}

impl Brand {
    fn new(slug: &'static str) -> Self {
        Self {
            slug,
            mono: is_mono(slug),
        }
    }
}

pub const DEFAULT_BRAND: &str = "default";

/// Monochrome marks need an inversion filter in dark mode.
pub fn is_mono(slug: &str) -> bool {
    matches!(
        slug,
        "openai" | "grok" | "xai" | "magpie" | "ollama" | "openrouter" | "nvidia" | "perplexity" | "groq" | "lobehub"
    )
}

/// Exact data URI for a bundled icon. Unknown slugs fall back to `default.png`.
pub fn brand_icon_data_uri(slug: &str) -> &'static str {
    BRAND_ICONS
        .iter()
        .find(|(key, _)| *key == slug)
        .or_else(|| BRAND_ICONS.iter().find(|(key, _)| *key == DEFAULT_BRAND))
        .map(|(_, value)| *value)
        .unwrap_or("")
}

/// All bundled brand icons as `slug -> data URI`, for the picker's one-time cache.
pub fn brand_icons() -> BTreeMap<String, String> {
    BRAND_ICONS
        .iter()
        .map(|(slug, data)| ((*slug).to_string(), (*data).to_string()))
        .collect()
}

/// Chinese display labels for reasoning levels. Source values are kept verbatim
/// in `Effort::value`; this only affects what the user sees.
pub fn effort_label(value: &str) -> &'static str {
    match value {
        "none" => "无",
        "minimal" => "最小",
        "low" => "低",
        "medium" => "中等",
        "high" => "高",
        "xhigh" => "极高",
        "max" => "最大",
        "ultra" => "极限",
        "persistent" => "持续",
        _ => "",
    }
}

fn contains_token(raw: &str, token: &str) -> bool {
    raw.split(|c: char| !c.is_ascii_alphanumeric())
        .any(|part| part == token)
}

fn brand_from_raw(raw: &str) -> Brand {
    let s = raw.to_ascii_lowercase();
    let rules: &[(&[&str], &str)] = &[
        (&["gpt", "openai", "chatgpt"], "openai"),
        (&["claude", "anthropic"], "claude"),
        (&["gemini", "google"], "gemini"),
        (&["deepseek"], "deepseek"),
        (&["qwen", "qwq", "tongyi"], "qwen"),
        (&["kimi", "moonshot"], "kimi"),
        (&["glm", "chatglm", "zhipu"], "zhipu"),
        (&["doubao", "seed"], "doubao"),
        (&["hunyuan"], "hunyuan"),
        (&["ernie", "wenxin", "baidu"], "baidu"),
        (&["grok"], "grok"),
        (&["mistral", "mixtral"], "mistral"),
        // `ollama` contains the substring `llama`; keep it before the Llama rule.
        (&["ollama"], "ollama"),
        (&["llama"], "meta"),
        (&["minimax", "abab"], "minimax"),
        (&["stepfun", "step-"], "stepfun"),
        (&["sensenova"], "sensenova"),
        (&["baichuan"], "baichuan"),
        (&["internlm"], "internlm"),
        (&["01-ai"], "yi"),
        (&["cohere", "command-r"], "cohere"),
        (&["nova"], "nova"),
        (&["openrouter"], "openrouter"),
        (&["workbuddy"], "workbuddy"),
        (&["codebuddy"], "codebuddy"),
        (&["antigravity", "agy-tui"], "antigravity"),
        (&["codearts"], "huawei"),
        (&["opencode"], "opencode"),
        (&["tencent"], "tencent"),
        (&["volcengine"], "volcengine"),
        (&["alibaba"], "alibaba"),
        (&["nvidia"], "nvidia"),
        (&["perplexity"], "perplexity"),
        (&["groq"], "groq"),
        (&["gemma"], "gemma"),
    ];
    if contains_token(&s, "o1") || contains_token(&s, "o3") || contains_token(&s, "o4") {
        return Brand::new("openai");
    }
    for (needles, slug) in rules {
        if needles.iter().any(|needle| s.contains(needle)) {
            return Brand::new(slug);
        }
    }
    if contains_token(&s, "yi") { return Brand::new("yi"); }
    if s.contains("bailian") || s.contains("baillian") { return Brand::new("bailian"); }
    Brand::new(DEFAULT_BRAND)
}

/// Icon for a provider/channel row. Magpie sub-channels keep the brand of the
/// upstream provider instead of a single generic Magpie mark.
pub fn channel_brand(id: &str, provider: &str, name: &str) -> Brand {
    match id {
        "codex-cli" => return Brand::new("codex"),
        "antigravity-agy" => return Brand::new("antigravity"),
        "claude-code" => return Brand::new("claudecode"),
        "workbuddy" => return Brand::new("workbuddy"),
        "magpie" => return Brand::new("magpie"),
        "xingchi" => return Brand::new("openai"),
        "dashscope" => return Brand::new("qwen"),
        "qianfan" => return Brand::new("baidu"),
        _ => {}
    }
    if let Some(prefix) = id.strip_prefix("magpie:") {
        return match prefix {
            "codex" => Brand::new("codex"),
            "agy-tui" => Brand::new("antigravity"),
            "xingchiapi" | "xingchi" => Brand::new("openai"),
            "codearts" => Brand::new("huawei"),
            "doubao" => Brand::new("doubao"),
            other if other.contains("opencode") => Brand::new("opencode"),
            _ => brand_from_raw(&format!("{id} {provider} {name}")),
        };
    }
    brand_from_raw(&format!("{id} {provider} {name}"))
}

/// Icon for an individual model. The provider is only a weak hint; a model's
/// own id/name always wins (so a DeepSeek model under a Doubao provider still
/// gets the DeepSeek mark).
pub fn model_brand(id: &str, name: &str, provider: &str) -> Brand {
    // The model's own identity always wins. A provider/host name is only a
    // fallback for rows whose id/name does not identify a brand; otherwise a
    // DeepSeek model exposed through the Codex provider would get the OpenAI
    // mark just because the provider field says "openai".
    let own = brand_from_raw(&format!("{id} {name}"));
    if own.slug != DEFAULT_BRAND {
        return own;
    }
    brand_from_raw(provider)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn channel_brands_cover_cli_and_magpie_groups() {
        assert_eq!(channel_brand("codex-cli", "OpenAI", "ChatGPT · Codex CLI").slug, "codex");
        assert_eq!(channel_brand("antigravity-agy", "Google", "Antigravity · agy").slug, "antigravity");
        assert_eq!(channel_brand("claude-code", "Anthropic", "Claude Code").slug, "claudecode");
        assert_eq!(channel_brand("workbuddy", "腾讯", "WorkBuddy").slug, "workbuddy");
        assert_eq!(channel_brand("magpie:codearts", "codearts", "Magpie · CodeArts").slug, "huawei");
        assert_eq!(channel_brand("magpie:doubao", "doubao", "Magpie · 豆包").slug, "doubao");
        assert_eq!(channel_brand("magpie:agy-tui", "agy-tui", "Magpie · Antigravity").slug, "antigravity");
    }

    #[test]
    fn model_brand_wins_over_provider_prefix() {
        let brand = model_brand("doubao/deepseek-v4-1-flash", "DeepSeek V4.1 Flash", "doubao");
        assert_eq!(brand.slug, "deepseek");
        let gemini = model_brand("agy-tui/gemini-4-neon", "Gemini 4 Neon", "agy-tui");
        assert_eq!(gemini.slug, "gemini");
        let claude = model_brand("agy-tui/claude-opus-5-5", "Claude Opus 5.5", "agy-tui");
        assert_eq!(claude.slug, "claude");
        let codex = model_brand("codex/gpt-6.3-astra", "GPT-6.3 Astra", "codex");
        assert_eq!(codex.slug, "openai");
        let qwen = model_brand("qwen/qwen3.5-max", "Qwen3.5 Max", "dashscope");
        assert_eq!(qwen.slug, "qwen");
        // A model exposed through a foreign host keeps its own mark.
        assert_eq!(model_brand("codearts/deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash 1017", "openai").slug, "deepseek");
        assert_eq!(model_brand("agy-tui/gemini-4-neon", "Gemini 4 Neon", "openai").slug, "gemini");
        assert_eq!(model_brand("agy-tui/claude-opus-5-5", "Claude Opus 5.5", "openai").slug, "claude");
        // Only the provider fallback remains for an otherwise anonymous model.
        assert_eq!(model_brand("internal-model", "Internal Model", "codearts").slug, "huawei");
    }

    #[test]
    fn ollama_is_not_misread_as_llama() {
        assert_eq!(channel_brand("ollama", "本地服务", "Ollama").slug, "ollama");
        assert_eq!(model_brand("llama3.2", "Llama 3.2", "ollama").slug, "meta");
    }

    #[test]
    fn unknown_models_fall_back_to_default() {
        assert_eq!(model_brand("internal/unknown-model", "Unknown Model", "custom").slug, DEFAULT_BRAND);
    }

    #[test]
    fn effort_labels_are_display_only() {
        assert_eq!(effort_label("none"), "无");
        assert_eq!(effort_label("medium"), "中等");
        assert_eq!(effort_label("persistent"), "持续");
        assert_eq!(effort_label("source-specific"), "");
    }

    #[test]
    fn every_icon_is_bundled_and_default_is_present() {
        let icons = brand_icons();
        assert!(icons.contains_key(DEFAULT_BRAND));
        for slug in ["openai", "claude", "gemini", "deepseek", "doubao", "huawei", "workbuddy", "codex", "antigravity"] {
            let uri = brand_icon_data_uri(slug);
            assert!(uri.starts_with("data:image/png;base64,"), "{slug} icon missing");
        }
        assert_eq!(brand_icon_data_uri("does-not-exist"), brand_icon_data_uri(DEFAULT_BRAND));
    }

    #[test]
    fn mono_set_is_explicit() {
        assert!(is_mono("openai"));
        assert!(is_mono("ollama"));
        assert!(!is_mono("deepseek"));
    }
}
