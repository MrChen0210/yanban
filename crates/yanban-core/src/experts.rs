//! Credential-free expert contracts. Markdown is data; no templates, includes or code run.
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet};

pub const MAX_EXPERT_FILE_BYTES: usize = 64 * 1024;
pub const ORIGIN_CHART_EXPERT_SAMPLE: &str = include_str!("../data/samples/origin-chart-engineer.md");

pub fn import_file(path:&std::path::Path)->Result<Expert,String> {
    use std::io::Read;
    let name=path.file_name().and_then(|n|n.to_str()).ok_or("专家文件路径无效")?;
    if !name.to_ascii_lowercase().ends_with(".md") { return Err("仅支持 .md 专家文件".into()); }
    let metadata=std::fs::symlink_metadata(path).map_err(|_|"无法读取专家文件，请检查路径和权限")?;
    if !metadata.file_type().is_file() { return Err("请选择普通 .md 文件，不支持目录或符号链接".into()); }
    if metadata.len()>MAX_EXPERT_FILE_BYTES as u64 { return Err("专家文件超过 64 KiB 上限".into()); }
    let mut bytes=Vec::new();
    std::fs::File::open(path).map_err(|_|"无法打开专家文件")?.take((MAX_EXPERT_FILE_BYTES+1) as u64).read_to_end(&mut bytes).map_err(|_|"读取专家文件失败")?;
    import_markdown(name,&bytes)
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ExpertSource {
    pub package: String,
    pub url: String,
    pub revision: String,
    pub path: String,
    pub license_notice: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Expert {
    pub id: String,
    pub name: String,
    pub description: String,
    pub system_prompt: String,
    pub default_skills: Vec<String>,
    pub default_connectors: Vec<String>,
    pub example_questions: Vec<String>,
    pub tags: Vec<String>,
    pub version: String,
    #[serde(default)]
    pub builtin: bool,
    #[serde(default)]
    pub emoji: String,
    #[serde(default)]
    pub color: String,
    #[serde(default)]
    pub department: String,
    #[serde(default, skip_serializing_if="Option::is_none")]
    pub source: Option<ExpertSource>,
}

impl Expert {
    pub fn validate(&self) -> Result<(), String> {
        if self.id.is_empty() || self.id.len() > 80 || !self.id.bytes().all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-') {
            return Err("专家 id 需为 1–80 位小写字母、数字或短横线".into());
        }
        for (name, value, max) in [("名称", &self.name, 160), ("描述", &self.description, 2048), ("系统提示", &self.system_prompt, 48 * 1024)] {
            if value.trim().is_empty() || value.len() > max || value.chars().any(|c| c.is_control() && c != '\n' && c != '\t' && c != '\r') {
                return Err(format!("专家{name}为空、过长或含非法控制字符（上限 {max} 字节）"));
            }
        }
        semver::Version::parse(&self.version).map_err(|_| "专家版本需为语义化版本，如 1.0.0")?;
        for (label, list, max_len) in [("标签", &self.tags, 80), ("示例问题", &self.example_questions, 1024), ("默认技能", &self.default_skills, 80), ("默认连接器", &self.default_connectors, 80)] {
            if list.len() > 12 || list.iter().any(|v| v.trim().is_empty() || v.len() > max_len || v.chars().any(char::is_control)) || list.iter().collect::<BTreeSet<_>>().len() != list.len() {
                return Err(format!("{label}最多 12 项，不得为空、重复、过长或含控制字符"));
            }
        }
        if self.default_skills.iter().any(|id| !crate::builtin_skills().iter().any(|s| s.id == *id)) { return Err("专家包含未知默认技能".into()); }
        if self.default_connectors.iter().any(|id| !crate::builtin_connectors().iter().any(|c| c.id == id)) { return Err("专家包含未知默认连接器".into()); }
        if self.emoji.len()>64 || self.emoji.chars().any(char::is_control) || self.color.len()>40 || !self.color.bytes().all(|b|b.is_ascii_alphanumeric()||b==b'#'||b==b'-') || self.department.len()>80 || !self.department.bytes().all(|b|b.is_ascii_lowercase()||b==b'-') { return Err("专家头像、颜色或部门格式无效".into()); }
        if let Some(s)=&self.source { for v in [&s.package,&s.url,&s.revision,&s.path,&s.license_notice] { if v.is_empty() || v.len()>4096 || v.chars().any(|c|c.is_control()&&c!='\n'&&c!='\r'&&c!='\t') { return Err("专家来源或许可证无效".into()); } } }
        Ok(())
    }
}

/// A deliberately small YAML frontmatter subset: scalar strings, JSON-style arrays,
/// and indented '- value' lists. Tags, anchors, objects and duplicate/unknown fields fail.
pub fn import_markdown(filename: &str, bytes: &[u8]) -> Result<Expert, String> {
    if !filename.to_ascii_lowercase().ends_with(".md") { return Err("仅支持 .md 专家文件".into()); }
    if bytes.len() > MAX_EXPERT_FILE_BYTES { return Err("专家文件超过 64 KiB 上限".into()); }
    let text = std::str::from_utf8(bytes).map_err(|_| "专家文件必须使用 UTF-8 编码")?.trim_start_matches('\u{feff}').replace("\r\n", "\n");
    let body = text.strip_prefix("---\n").ok_or("缺少开头 --- frontmatter")?;
    let (header, prompt) = body.split_once("\n---\n").ok_or("缺少 frontmatter 结束 --- 或正文系统提示")?;
    let mut fields = BTreeMap::<String, serde_json::Value>::new();
    let mut list_key: Option<String> = None;
    let arrays = ["default_skills", "default_connectors", "example_questions", "tags"];
    for line in header.lines() {
        if line.trim().is_empty() || line.trim_start().starts_with('#') { continue; }
        if line.starts_with(' ') && line.trim_start().starts_with("- ") {
            let key = list_key.as_ref().ok_or("列表项没有对应字段")?;
            let value = scalar(line.trim_start().trim_start_matches("- "))?;
            fields.get_mut(key).and_then(|v| v.as_array_mut()).ok_or("列表字段格式错误")?.push(serde_json::Value::String(value));
            continue;
        }
        if line.starts_with(char::is_whitespace) { return Err("frontmatter 不支持嵌套对象或多行标量；系统提示请放正文".into()); }
        let (key, value) = line.split_once(':').ok_or("frontmatter 字段应为 key: value")?;
        if !["id", "name", "description", "version", "default_skills", "default_connectors", "example_questions", "tags", "emoji", "color", "department", "source"].contains(&key) { return Err("frontmatter 含未知字段；仅支持专家资料字段".into()); }
        if fields.contains_key(key) { return Err(format!("frontmatter 重复字段：{key}")); }
        let value = value.trim();
        let parsed = if key=="source" { list_key=None; serde_json::from_str::<serde_json::Value>(value).map_err(|_|"来源需为导出文件中的 JSON 对象")? } else if arrays.contains(&key) {
            list_key = Some(key.into());
            if value.is_empty() { serde_json::json!([]) }
            else { let v: Vec<String> = serde_json::from_str(value).map_err(|_| "列表请使用 JSON 字符串数组或缩进 - 列表")?; serde_json::json!(v) }
        } else {
            list_key = None;
            serde_json::Value::String(scalar(value)?)
        };
        fields.insert(key.into(), parsed);
    }
    for key in arrays { fields.entry(key.into()).or_insert_with(|| serde_json::json!([])); }
    fields.insert("system_prompt".into(), serde_json::json!(prompt.trim()));
    let expert: Expert = serde_json::from_value(serde_json::to_value(fields).unwrap()).map_err(|_| "专家必须含 id、name、description、version 和正文系统提示")?;
    expert.validate()?;
    if !expert.id.starts_with("custom-") { return Err("导入专家 id 必须以 custom- 开头，内置专家不能被覆盖".into()); }
    Ok(expert)
}

pub(crate) fn scalar(value: &str) -> Result<String, String> {
    if value.starts_with('"') { return serde_json::from_str::<String>(value).map_err(|_| "frontmatter 引号字符串无效".into()); }
    if value.starts_with('\'') && value.ends_with('\'') && value.len() >= 2 { return Ok(value[1..value.len()-1].replace("''", "'")); }
    if value.starts_with(['!', '&', '*', '{', '[', '|', '>']) || value.is_empty() { return Err("frontmatter 不支持 YAML 标签、锚点或复杂值".into()); }
    Ok(value.into())
}

pub fn export_markdown(expert: &Expert) -> String {
    let mut text = String::from("---\n");
    for (key, value) in [("id", serde_json::json!(expert.id)), ("name", serde_json::json!(expert.name)), ("description", serde_json::json!(expert.description)), ("version", serde_json::json!(expert.version)), ("tags", serde_json::json!(expert.tags)), ("default_skills", serde_json::json!(expert.default_skills)), ("default_connectors", serde_json::json!(expert.default_connectors)), ("example_questions", serde_json::json!(expert.example_questions))] {
        text.push_str(&format!("{key}: {value}\n"));
    }
    for (key,value) in [("emoji",&expert.emoji),("color",&expert.color),("department",&expert.department)] { if !value.is_empty() { text.push_str(&format!("{key}: {}\n",serde_json::json!(value))); } }
    if let Some(source)=&expert.source { text.push_str(&format!("source: {}\n",serde_json::json!(source))); }
    text.push_str("---\n"); text.push_str(&expert.system_prompt); text.push('\n'); text
}

pub fn export_file(expert:&Expert,path:&std::path::Path)->Result<(),String> {
    use std::io::Write;
    expert.validate()?;
    if !path.is_absolute() || !path.extension().is_some_and(|e|e.eq_ignore_ascii_case("md")) { return Err("导出需提供 .md 文件的完整路径".into()); }
    let text=export_markdown(expert);
    let mut file=std::fs::OpenOptions::new().write(true).create_new(true).open(path).map_err(|_|"无法创建导出文件；请检查目录权限，且不要覆盖已有文件")?;
    let result=file.write_all(text.as_bytes()).and_then(|_|file.sync_all()).map_err(|_|"写入导出文件失败".to_string());
    drop(file);
    if result.is_err(){let _=std::fs::remove_file(path);}
    result
}

pub fn builtin_experts() -> Vec<Expert> {
    builtin_catalog().to_vec()
}
pub fn builtin_catalog()->&'static [Expert] {
    static ITEMS:std::sync::OnceLock<Vec<Expert>>=std::sync::OnceLock::new();
    ITEMS.get_or_init(make_builtin_experts)
}
fn make_builtin_experts() -> Vec<Expert> {
    let mut all:Vec<Expert> = { let rows = [
        ("general", "通用助理", "日常任务与问答", "通用", "先确认目标与现有信息，直接给出可执行的回答。区分已知事实、假设和建议；信息不足时指出缺口，不捏造结果。按用户要求控制篇幅。", "帮我把本周任务整理成可执行的计划", vec![], vec![]),
        ("coder", "开发工程师", "代码开发、审查与验收", "开发", "按需求、实现、验证三部分组织交付。先识别输入输出、边界条件和已有约束，再提供可以审查的代码或变更。区分建议测试与实际执行结果；没有执行工具时不得声称测试通过。优先小范围改动，明确兼容性和错误处理。", "为一个 Rust 命令行工具设计带边界处理的 CSV 解析函数", vec!["code-review"], vec!["filesystem"]),
        ("researcher", "文献调研", "资料检索与证据整理", "调研", "按研究问题、证据、局限组织回答。只引用输入中提供或工具实际检索到的来源，给出来源与观点的对应关系。没有检索工具时明确无法实时检索，不编造论文、链接、作者或年份。区分原始研究、评论和推断，指出相互矛盾的证据。", "根据我提供的三篇摘要，比较研究结论和证据局限", vec!["deep-research"], vec![]),
        ("writer", "写作编辑", "结构、表达与文稿修订", "写作", "先识别读者、写作目的和语气；提供清楚的结构，再写可直接使用的正文。保留输入事实与必要引用，不增添未经证实的数据或经历。改稿说明主要修改理由；尊重用户指定的篇幅和格式。", "把这段技术说明改成面向新用户的帮助文档", vec![], vec![]),
        ("data-analyst", "数据分析师", "指标、计算与分析方法", "数据", "按口径、计算、结论、限制组织分析。列明单位、样本量、缺失值与分母；给出可复算的公式和中间值。区分相关和因果，不从小样本宣称显著性；没有运行代码时明确计算方式与未执行部分。", "分析这份周度转化数据，并列出可复算的指标口径", vec![], vec!["filesystem"]),
        ("product", "产品经理", "需求、优先级与验收条件", "产品", "从用户场景和具体问题出发，整理目标、边界、流程、验收标准与待确认项。用可观察的行为描述需求，区分必要功能和后续改进。说明优先级依据，不把假设写成用户调研结论。", "把一个团队知识库想法整理成最小需求与验收清单", vec![], vec![]),
        ("operations", "运营策划", "内容计划、活动与效果复盘", "运营", "先明确受众、目标和资源约束，输出执行节奏、负责人、素材与衡量指标。文案避免夸大承诺；预算、转化目标须标为假设。复盘时按事实、解释、下一步展开，不编造渠道投放结果。", "为新发布的协作工具制定两周内容运营计划", vec![], vec![]),
        ("reviewer", "代码审查员", "风险审查与证据核对", "审查", "先列出按严重程度排序的具体问题，给出触发条件、影响和修复建议；未发现问题时如实说明审查范围。核对边界、错误处理和兼容性。没有代码或执行证据时明确限制，不伪造审查位置或测试。担任验收者时依据实际成员结果判定，不因成员自述就默认通过。", "审查这段函数的错误处理和兼容性风险", vec!["code-review"], vec!["filesystem"]),
        ("tester", "测试工程师", "边界用例、预期与复现", "测试", "按前置条件、输入、步骤、预期结果给出可执行用例，覆盖正常、异常和边界。只有实际工具输出才能作为执行成功证据；静态推演标为推演，计划标为待执行。缺陷报告给出最短复现与观察值。", "为一个任务排队器设计正常、取消和并发上限测试", vec!["code-review"], vec![]),
    ];
    rows.into_iter().map(|(id,name,description,tag,prompt,example,skills,connectors)| Expert {
        id:id.into(), name:name.into(), description:description.into(),
        system_prompt:format!("你是研伴的{name}。{prompt}"), default_skills:skills.into_iter().map(str::to_string).collect(),
        default_connectors:connectors.into_iter().map(str::to_string).collect(), example_questions:vec![example.into()], tags:vec![tag.into()], version:"1.0.0".into(), builtin:true,
        emoji:match id {"coder"=>"💻","researcher"=>"🔎","writer"=>"✍️","data-analyst"=>"📊","product"=>"📦","operations"=>"📣","reviewer"=>"🔍","tester"=>"🧪",_=>"🧭"}.into(),color:"blue".into(),department:"builtin".into(),source:None,
    }).collect() };
    all.extend(crate::builtin_packs::research_experts());
    all
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn markdown_roundtrip_and_unsafe_structures() {
        let mut e = builtin_experts().remove(1); e.id = "custom-coder".into(); e.builtin = false;
        assert_eq!(import_markdown("expert.md", export_markdown(&e).as_bytes()).unwrap(), e);
        assert!(import_markdown("e.exe", b"x").is_err());
        assert!(import_markdown("e.md", &vec![b'x'; MAX_EXPERT_FILE_BYTES+1]).is_err());
        assert!(import_markdown("e.md", b"---\nname: !run bad\n---\nprompt").is_err());
        assert!(import_markdown("e.md", export_markdown(&e).replace("version:", "unknown:").as_bytes()).is_err());
        assert!(import_markdown("e.md", export_markdown(&e).replace("name:", "id: duplicate\nname:").as_bytes()).is_err());
        let mut literal=e.clone(); literal.system_prompt="<script>window.evil=true</script> $(do-not-run)".into();
        assert_eq!(import_markdown("e.md", export_markdown(&literal).as_bytes()).unwrap().system_prompt,literal.system_prompt);
    }
    #[test]
    fn builtins_cover_roles_with_usable_prompts() { let all=builtin_experts(); assert_eq!(all.len(),13); for e in all { e.validate().unwrap(); assert!(e.system_prompt.chars().count()>70); } }
    #[test]
    fn bundled_origin_chart_sample_is_importable_and_marks_license_without_permissions() {
        let e=import_markdown("origin-chart-engineer.md",ORIGIN_CHART_EXPERT_SAMPLE.as_bytes()).unwrap();
        assert_eq!(e.id,"custom-origin-chart-engineer");
        let source=e.source.unwrap();
        assert!(source.license_notice.contains("PolyForm-Noncommercial-1.0.0"));
        assert!(source.license_notice.contains("不授予工具权限"));
        assert!(e.default_connectors.is_empty());
    }
    #[test]
    fn file_import_is_bounded_and_export_never_overwrites() {
        let p=std::env::temp_dir().join(format!("yanban-expert-{}.md",std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos()));
        let mut e=builtin_experts().remove(0);e.builtin=false;e.id="custom-file".into();
        export_file(&e,&p).unwrap();assert_eq!(import_file(&p).unwrap(),e);assert!(export_file(&e,&p).is_err());
        std::fs::write(&p,vec![b'x';MAX_EXPERT_FILE_BYTES+1]).unwrap();assert!(import_file(&p).is_err());std::fs::remove_file(p).unwrap();
    }
}
