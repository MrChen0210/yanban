//! Skill packages are data. Parsing and installation never execute package code.
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet};
use sha2::{Digest, Sha256};

pub const MAX_SKILL_BYTES: usize = 64 * 1024;
pub const MAX_FILE_BYTES: usize = 2 * 1024 * 1024;
pub const MAX_PACKAGE_BYTES: usize = 16 * 1024 * 1024;
pub const MAX_FILES: usize = 256;
pub const MAX_INSTALLED: usize = 100;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Skill {
    pub id: String, pub name: String, pub description: String, pub version: String,
    pub trigger: String, pub category: String, pub instructions: String,
    /// English original name, shown as a small grey caption in the UI.
    #[serde(default)] pub original_name: String,
    /// Short license attribution (third-party packs keep their real license file).
    #[serde(default)] pub license: String,
    #[serde(default)] pub scripts: Vec<String>,
    #[serde(default)] pub resources: Vec<String>,
    #[serde(default)] pub builtin: bool,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillSource {
    pub kind: String, pub location: String, pub revision: String,
    #[serde(default)] pub subdirectory: String,
    #[serde(default)] pub local_repo: String,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct InstalledSkill {
    pub skill: Skill, pub source: SkillSource, pub content_sha256: String,
    pub files: Vec<SkillFile>, pub installed_at_ms: u64, pub updated_at_ms: u64,
}
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillFile { pub path: String, pub bytes: usize, pub sha256: String, pub script: bool }
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct SkillPolicy {
    pub disabled_global: BTreeSet<String>,
    pub disabled_agents: BTreeMap<String, BTreeSet<String>>,
    /// Per-agent additions preserve task multi-selection and expert defaults.
    pub selected_agents: BTreeMap<String, BTreeSet<String>>,
}
impl SkillPolicy {
    pub fn enabled(&self, id: &str, agent: Option<&str>) -> bool {
        !self.disabled_global.contains(id) && !agent.is_some_and(|a| self.disabled_agents.get(a).is_some_and(|s| s.contains(id)))
    }
    pub fn set(&mut self, id: &str, agent: Option<&str>, enabled: bool) -> Result<(), String> {
        if let Some(a) = agent { validate_scope(a)?; let s=self.disabled_agents.entry(a.into()).or_default(); if enabled { s.remove(id); } else { s.insert(id.into()); } }
        else if enabled { self.disabled_global.remove(id); } else { self.disabled_global.insert(id.into()); }
        Ok(())
    }
    pub fn remove(&mut self,id:&str) { self.disabled_global.remove(id); for s in self.disabled_agents.values_mut().chain(self.selected_agents.values_mut()) {s.remove(id);} }
}
pub fn validate_scope(a:&str)->Result<(),String> {
    if a.is_empty() || a.len()>180 || !a.bytes().all(|b|b.is_ascii_alphanumeric()||b"-:_".contains(&b)) {return Err("Agent 范围无效".into());} Ok(())
}
pub fn hash(bytes:&[u8])->String { format!("{:x}",Sha256::digest(bytes)) }
pub fn safe_path(path:&str)->Result<(),String> {
    if path.is_empty() || path.len()>240 || path.contains(char::from(92)) || path.starts_with('/') || path.chars().any(char::is_control) { return Err("包路径无效或越界".into()); }
    for part in path.split('/') {
        let device=part.split('.').next().unwrap_or("").to_ascii_uppercase();
        if part.is_empty() || part=="." || part==".." || part.ends_with([' ','.']) || part.contains([':', '<','>','|','?','*']) || part.eq_ignore_ascii_case(".git") || part.eq_ignore_ascii_case(".yanban") || ["CON","PRN","AUX","NUL","COM1","COM2","COM3","COM4","COM5","COM6","COM7","COM8","COM9","LPT1","LPT2","LPT3","LPT4","LPT5","LPT6","LPT7","LPT8","LPT9"].contains(&device.as_str()) {return Err("包路径穿越、保留名称或隐藏控制目录被拒绝".into());}
    } Ok(())
}
pub fn validate_file(path:&str,bytes:&[u8])->Result<bool,String> {
    safe_path(path)?;
    if bytes.len()>MAX_FILE_BYTES {return Err("单文件超过 2 MiB".into());}
    let ext=path.rsplit('.').next().unwrap_or("").to_ascii_lowercase();
    let script=["py","sh","ps1","js","mjs","cjs","rb","bat","cmd","rhai"].contains(&ext.as_str());
    let binary=["exe","dll","com","msi","scr","so","dylib","apk","jar","wasm","lnk","url","vbs","hta"].contains(&ext.as_str());
    if binary || bytes.starts_with(b"MZ") || bytes.starts_with(b"\x7fELF") || bytes.starts_with(b"\0asm") || bytes.starts_with(&[0xcf,0xfa,0xed,0xfe]) { return Err("可执行二进制、快捷方式或活动内容被拦截".into()); }
    if script {std::str::from_utf8(bytes).map_err(|_|"脚本必须为 UTF-8 文本")?;}
    Ok(script)
}
pub fn parse(bytes:&[u8])->Result<Skill,String> {
    if bytes.len()>MAX_SKILL_BYTES {return Err("SKILL.md 超过 64 KiB".into());}
    let text=std::str::from_utf8(bytes).map_err(|_|"SKILL.md 必须为 UTF-8")?.trim_start_matches('\u{feff}').replace("\r\n","\n");
    let body=text.strip_prefix("---\n").ok_or("缺少 SKILL.md frontmatter")?;
    let (header,instructions)=body.split_once("\n---\n").ok_or("缺少 frontmatter 结束或正文指令")?;
    let mut fields=BTreeMap::<String,serde_json::Value>::new(); let mut list:Option<String>=None;let mut metadata=false;let mut meta_keys=BTreeSet::new();
    for line in header.lines() {
        if line.trim().is_empty() || line.trim_start().starts_with('#') {continue;}
        if metadata && line.starts_with(' ') {let(k,v)=line.trim().split_once(':').ok_or("metadata 格式无效")?;if !["version","author","argument-hint"].contains(&k)||!meta_keys.insert(k){return Err("不支持的或重复的 metadata 字段".into());}let value=crate::experts::scalar(v.trim())?;if k=="version"{fields.entry("version".into()).or_insert(value.into());}continue;}
        if !line.starts_with(' '){metadata=false;}
        if line.starts_with(' ') && line.trim_start().starts_with("- ") {let key=list.as_ref().ok_or("列表没有字段")?;let v=crate::experts::scalar(line.trim_start().trim_start_matches("- "))?;fields.get_mut(key).and_then(|v|v.as_array_mut()).ok_or("列表无效")?.push(v.into());continue;}
        if line.starts_with(char::is_whitespace) {return Err("仅支持标量、JSON 数组和缩进列表；指令放正文".into());}
        let (k,v)=line.split_once(':').ok_or("frontmatter 格式应为 key: value")?;
        if k=="metadata" && v.trim().is_empty(){if !meta_keys.insert("metadata"){return Err("metadata 重复".into());}metadata=true;continue;}
        if ["license","compatibility","allowed-tools","context"].contains(&k){crate::experts::scalar(v.trim())?;continue;}
        if !["id","name","description","version","trigger","category","original_name","license","scripts","resources"].contains(&k) || fields.contains_key(k) {return Err(format!("未知或重复字段：{k}"));}
        let v=v.trim();let value=if ["scripts","resources"].contains(&k) {list=Some(k.into()); if v.is_empty(){serde_json::json!([])}else{serde_json::json!(serde_json::from_str::<Vec<String>>(v).map_err(|_|"清单需为字符串数组")?)}}else{list=None;serde_json::json!(crate::experts::scalar(v)?)};fields.insert(k.into(),value);
    }
    if !fields.contains_key("id") { let name=fields.get("name").and_then(|v|v.as_str()).ok_or("缺少名称")?.to_string(); if valid_id(&name){fields.insert("id".into(),name.into());}else{return Err("中文名称请同时提供小写英文稳定 id".into());} }
    fields.entry("category".into()).or_insert(serde_json::json!("自定义"));
    if !fields.contains_key("trigger"){let d=fields.get("description").cloned().ok_or("缺少描述")?;fields.insert("trigger".into(),d);}
    fields.entry("version".into()).or_insert(serde_json::json!("1.0.0"));
    fields.insert("instructions".into(),serde_json::json!(instructions.trim()));
    let skill:Skill=serde_json::from_value(serde_json::json!(fields)).map_err(|_|"需提供名称、描述、版本、trigger 触发说明及正文指令")?;skill.validate()?;Ok(skill)
}
pub fn valid_id(s:&str)->bool {!s.is_empty() && s.len()<=80 && s.bytes().all(|b|b.is_ascii_lowercase()||b.is_ascii_digit()||b==b'-')}
impl Skill {
    pub fn validate(&self)->Result<(),String> {
        if !valid_id(&self.id) {return Err("技能 ID 需为 1–80 位小写字母、数字、短横线".into());}
        for (v,max) in [(&self.name,160),(&self.description,2048),(&self.trigger,2048),(&self.category,80),(&self.instructions,48*1024)] {if v.trim().is_empty() || v.len()>max || v.chars().any(|c|c.is_control()&&!['\n','\r','\t'].contains(&c)){return Err("技能字段为空、过长或含控制字符".into());}}
        if self.original_name.len()>240 || self.original_name.chars().any(|c|c.is_control()) || self.license.len()>2048 || self.license.chars().any(|c|c.is_control()&&!['\n','\r','\t'].contains(&c)){return Err("技能原名或许可证说明过长".into());}
        semver::Version::parse(&self.version).map_err(|_|"技能 version 需为语义化版本")?;
        if self.instructions.contains("<yanban-skills>") || self.instructions.contains("</yanban-skills>"){return Err("正文包含保留的技能上下文分隔符".into());}
        let mut seen=BTreeSet::new();for p in self.scripts.iter().chain(&self.resources) {safe_path(p)?;if !seen.insert(p.to_ascii_lowercase()) {return Err("脚本/资源清单重复".into());}}
        if seen.len()>MAX_FILES {return Err("清单超过 256 项".into());}Ok(())
    }
    pub fn markdown(&self)->String { format!("---\nid: {}\nname: {}\ndescription: {}\nversion: {}\ntrigger: {}\ncategory: {}\noriginal_name: {}\nlicense: {}\nscripts: {}\nresources: {}\n---\n{}\n",self.id,serde_json::json!(self.name),serde_json::json!(self.description),self.version,serde_json::json!(self.trigger),serde_json::json!(self.category),serde_json::json!(self.original_name),serde_json::json!(self.license),serde_json::json!(self.scripts),serde_json::json!(self.resources),self.instructions) }
}
/// 内置技能静态表（任务24 优化：进程内只构造一次；旧实现每次调用重建全部
/// 字面量并克隆技能包，技能列表/指令注入路径反复触发）。
pub fn builtin_skills_ref()->&'static [Skill] {
    static SKILLS: std::sync::OnceLock<Vec<Skill>> = std::sync::OnceLock::new();
    SKILLS.get_or_init(build_builtin_skills).as_slice()
}
pub fn builtin_skills()->Vec<Skill> { builtin_skills_ref().to_vec() }
fn build_builtin_skills()->Vec<Skill> {
    let mut all:Vec<Skill> = [
      ("code-review","代码审查","交付前自检与审查","开发","审查代码、排查缺陷或检查改动时使用。","先指出能定位到代码的缺陷，按影响排序；解释触发条件、结果和修复方案。区分已运行检查与建议检查。没有可确认问题时直接说明，不虚构测试通过。"),
      ("deep-research","深度调研","多来源检索与引用","研究","比较观点、研究一个问题或整理证据时使用。","先明确研究问题和资料范围，再区分事实、推断和不确定性。只引用实际提供或已检索到的来源；没有检索工具时说明证据缺口，不编造链接或引文。"),
      ("writing","写作编辑","起草、改写与结构梳理","写作","起草文章、邮件、方案或修改表达时使用。","先识别读者、目标和语气，再给结构清楚的成稿。保留用户事实和约束，缺失信息用明确占位符。编辑时给出实质改动，避免套话与虚构经历。"),
      ("translation","翻译校对","忠实翻译与术语统一","语言","翻译、双语校对或本地化时使用。","忠实保留原意、数字、专名和格式，统一术语。原文含歧义时说明候选译法。用户只要译文时直接给译文，不擅自增加事实或删去限定条件。"),
      ("data-analysis","数据分析","数据清洗、计算与解释","数据","分析表格、统计指标或比较数据时使用。","核对数据来源、单位、缺失值和样本口径，再列出计算公式与假设。区分相关性和因果；未执行代码时明确说明，并给可复核步骤。不虚构数据和图表结果。"),
      ("literature","文献整理","论文阅读、证据表与引用核查","研究","阅读论文、整理文献或综述时使用。","逐篇提取问题、方法、样本、结果和局限，以文献证据表组织。引文、DOI和页码只来自实际资料；把作者结论与自己的推断分开，标明未获得全文的限制。"),
      ("document-processing","文档处理","文档提取、整理与转换方案","文档","提取文档内容、整理格式或准备转换时使用。","先检查实际提供的文本与格式，保留标题层级、表格字段、页码和来源。无法读取二进制文档时请求文本或提供转换步骤，不声称已生成或修改未创建的文件。"),
      ("meeting-notes","会议纪要","结论、行动项与负责人","协作","整理会议录音转写或讨论记录时使用。","按议题整理结论、分歧和待办；行动项包含负责人、期限与依赖，未明确的字段标记待确认。区分已达成决定和提议，不替参会人承诺。"),
      ("test-design","测试设计","正常、异常与边界用例","开发","编写测试计划、验收步骤或覆盖矩阵时使用。","围绕真实行为列出前置条件、输入、步骤和预期结果，覆盖正常、异常、边界和恢复。测试未执行时标为计划；执行结论必须对应实际日志。"),
      ("planning","任务规划","目标拆解、依赖与验收","协作","拆分项目、制定执行步骤或排期时使用。","将目标拆为可交付的步骤，每步说明依赖、完成标准和未决事项。优先处理阻塞；估时给范围和假设，不把计划当作已执行结果。"),
    ].into_iter().map(|(id,name,description,category,trigger,instructions)|Skill{id:id.into(),name:name.into(),description:description.into(),version:"1.0.0".into(),category:category.into(),trigger:trigger.into(),instructions:instructions.into(),original_name:String::new(),license:String::new(),scripts:vec![],resources:vec![],builtin:true}).collect();
    all.extend(crate::builtin_packs::pack_skills().iter().cloned());
    all
}
