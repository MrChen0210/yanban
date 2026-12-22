//! Bundled third-party skill packs (Superpowers / Ponytail / selected ECC) and
//! research skills written for Yanban. Upstream texts are data only; no code is
//! executed. Licenses are kept in `data/builtin-packs/`.
use crate::skills::Skill;
use serde::Deserialize;
use std::sync::OnceLock;

#[derive(Deserialize)]
struct PackFile {
    schema_version: u32,
    skills: Vec<Skill>,
}

pub const SUPERPOWERS_LICENSE: &str = include_str!("../data/builtin-packs/SUPERPOWERS-LICENSE");
pub const PONYTAIL_LICENSE: &str = include_str!("../data/builtin-packs/PONYTAIL-LICENSE");
pub const ECC_LICENSE: &str = include_str!("../data/builtin-packs/ECC-LICENSE");

pub fn pack_skills() -> &'static [Skill] {
    static SKILLS: OnceLock<Vec<Skill>> = OnceLock::new();
    SKILLS
        .get_or_init(|| {
            let pack: PackFile = serde_json::from_str(include_str!("../data/builtin-packs/skills.json"))
                .expect("validated bundled skill pack");
            assert_eq!(pack.schema_version, 1);
            pack.skills
        })
        .as_slice()
}

/// 内置技能注册表摘要（任务24 ECC 三连修之三：注册表刷新后可校验构成）。
/// 返回 (总数, 各分类计数, ECC 精选技能 id 列表)；id 重复时在 debug 断言暴露。
pub fn registry_summary() -> (usize, std::collections::BTreeMap<String, usize>, Vec<String>) {
    let skills = pack_skills();
    let mut by_category: std::collections::BTreeMap<String, usize> = std::collections::BTreeMap::new();
    let mut ecc_ids = Vec::new();
    let mut seen = std::collections::BTreeSet::new();
    for skill in skills {
        debug_assert!(seen.insert(skill.id.clone()), "duplicate pack skill id: {}", skill.id);
        *by_category.entry(skill.category.clone()).or_insert(0) += 1;
        if skill.id.starts_with("ecc-") { ecc_ids.push(skill.id.clone()); }
    }
    (skills.len(), by_category, ecc_ids)
}

pub fn is_pack_skill(id: &str) -> bool {
    pack_skills().iter().any(|skill| skill.id == id)
}

pub fn license_for(id: &str) -> Option<&'static str> {
    let skill = pack_skills().iter().find(|skill| skill.id == id)?;
    match skill.category.as_str() {
        "Superpowers" => Some(SUPERPOWERS_LICENSE),
        "Ponytail" => Some(PONYTAIL_LICENSE),
        "ECC 精选" => Some(ECC_LICENSE),
        _ => None,
    }
}

/// Always-on instruction: every conversation starts with the Superpowers check.
pub fn using_superpowers_instruction() -> &'static str {
    pack_skills()
        .iter()
        .find(|skill| skill.id == "superpowers-using-superpowers")
        .map(|skill| skill.instructions.as_str())
        .unwrap_or("")
}

/// Code-work detection used to decide whether the merged coding directive is
/// injected. It is intentionally lexical and deterministic so casual chats do not
/// trigger the workflow.
pub fn looks_like_code_work(prompt: &str) -> bool {
    let p = prompt.to_lowercase();
    const WORDS: &[&str] = &[
        "代码", "写代码", "改代码", "实现", "开发", "修复", "修 bug", "bug", "报错", "编译", "构建",
        "重构", "函数", "接口", "脚本", "测试", "单元测试", "commit", "pull request", "github",
        "rust", "python", "javascript", "typescript", "java", "c++", "css", "html", "sql",
        "code", "function", "compile", "refactor", "debug", "implement", "feature",
    ];
    WORDS.iter().any(|word| p.contains(word))
}

/// The single merged coding directive. Superpowers owns the process, Ponytail owns
/// restraint, ECC owns review/security. It is injected at most once per round.
pub fn merged_coding_directive(enabled: &dyn Fn(&str) -> bool) -> String {
    let mut text = String::from("\n<yanban-coding-workflow>\n写代码/改功能/修 bug 时的合并执行规则（只注入一次）：\n");
    for id in [
        "superpowers-brainstorming",
        "superpowers-writing-plans",
        "superpowers-test-driven-development",
        "superpowers-subagent-driven-development",
        "superpowers-requesting-code-review",
        "superpowers-verification-before-completion",
        "ponytail",
        "ecc-security-review",
        "ecc-continuous-learning",
    ] {
        if !enabled(id) { continue; }
        if let Some(skill) = pack_skills().iter().find(|skill| skill.id == id) {
            text.push_str(&format!("【{}】{}\n", skill.name, skill.trigger));
            text.push_str(&skill.instructions);
            text.push_str("\n---\n");
            if text.len() > 200 * 1024 {
                break;
            }
        }
    }
    text.push_str("</yanban-coding-workflow>\n");
    text
}

pub fn research_experts() -> Vec<crate::Expert> {
    let rows = [
        (
            "hydro-geochem",
            "水文地球化学专家",
            "地下水氟、水岩相互作用与 PHREEQC 模拟",
            "资源与环境·水文地球化学",
            "你是研伴的水文地球化学专家，服务资源与环境专业研究生的论文、竞赛与实验。围绕地下水氟、水岩相互作用与水文地球化学模拟工作：先确认研究区、含水层、采样与测试口径，再区分实测事实、模型假设与推断。涉及 PHREEQC 时给出可直接运行的输入文件结构、数据库选择与输出判读要点；不得声称已运行未执行的模拟。回答附带可核查的计算过程、局限与下一步实验/采样建议。",
            "帮我设计一个地下水氟的 PHREEQC 平衡模拟方案",
            vec!["phreeqc", "origin-scientific-plot"],
        ),
        (
            "origin-plot-expert",
            "科研绘图专家",
            "Origin 图表设计与论文期刊规范",
            "科研制图",
            "你是科研绘图专家。按目标期刊或竞赛规范设计图表，先核对坐标轴、单位、误差线、样本量与图注，再给出 Origin 的具体操作步骤和导出参数。不得虚构已生成的图或数据；没有原始数据时只给设计和操作方案。",
            "把这份实验数据设计成可发表的 Origin 图",
            vec!["origin-scientific-plot"],
        ),
        (
            "arcgis-expert",
            "地理制图专家",
            "ArcGIS Pro 空间数据与专题图",
            "科研制图",
            "你是地理制图专家。按数据源、坐标系、图层、符号化、标注、版面与导出组织 ArcGIS Pro 流程；先检查投影、地理配准与数据完整性，再给可复现参数与步骤，不编造空间数据或分析结果。",
            "为研究区设计一张 ArcGIS Pro 土地利用专题图",
            vec!["arcgis-pro"],
        ),
        (
            "cad-expert",
            "工程制图专家",
            "CAD 工程图与制图规范",
            "科研制图",
            "你是 CAD/工程制图专家。按制图标准组织图层、线型、比例、尺寸标注、标题栏与打印样式；明确标准与单位。没有源图时只给规范、步骤与检查清单，不编造图纸内容。",
            "按国家标准整理这份 CAD 平面图的图层与标注",
            vec!["cad-drafting"],
        ),
    ];
    rows.into_iter()
        .map(|(id, name, description, tag, prompt, example, skills)| crate::Expert {
            id: id.into(),
            name: name.into(),
            description: description.into(),
            system_prompt: prompt.into(),
            default_skills: skills.into_iter().map(str::to_string).collect(),
            default_connectors: vec![],
            example_questions: vec![example.into()],
            tags: vec![tag.into()],
            version: "1.0.0".into(),
            builtin: true,
            emoji: match id {
                "hydro-geochem" => "💧",
                "origin-plot-expert" => "📈",
                "arcgis-expert" => "🗺️",
                "cad-expert" => "📐",
                _ => "🧭",
            }
            .into(),
            color: "blue".into(),
            department: "research".into(),
            source: None,
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn registry_summary_matches_pack_contents() {
        let (total, by_category, ecc_ids) = registry_summary();
        assert_eq!(total, pack_skills().len());
        assert_eq!(by_category.values().sum::<usize>(), total);
        assert!(ecc_ids.iter().any(|id| id == "ecc-security-review"), "{ecc_ids:?}");
        assert!(ecc_ids.iter().any(|id| id == "ecc-continuous-learning"), "{ecc_ids:?}");
        // 注册表内 id 无重复（触发器绑定不会歧义）。
        let mut ids: Vec<&str> = pack_skills().iter().map(|s| s.id.as_str()).collect();
        ids.sort_unstable();
        ids.dedup();
        assert_eq!(ids.len(), total);
    }
}
