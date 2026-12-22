//! Licensed, read-only expert package plus lightweight directory/query contracts.
//! Upstream prompts are data; tools/services metadata never becomes executable capability.
use std::{collections::{BTreeMap,BTreeSet},path::{Path,PathBuf},sync::OnceLock};
use serde::{Deserialize,Serialize};
use sha2::{Digest,Sha256};
use crate::experts::{Expert,ExpertSource,MAX_EXPERT_FILE_BYTES};
pub const AGENCY_URL:&str="https://github.com/MrChen0210/agency-agents-zh";
pub const AGENCY_LICENSE:&str=include_str!("../data/agency-agents-zh/LICENSE");
pub const DEPARTMENTS:[(&str,&str);22]=[("academic","学术"),("company","企业"),("design","设计"),("engineering","工程"),("finance","财务"),("game-development","游戏开发"),("gis","地理信息"),("healthcare","医疗健康"),("hr","人力资源"),("legal","法律"),("marketing","营销"),("paid-media","付费媒体"),("product","产品"),("project-management","项目管理"),("research","研究"),("sales","销售"),("security","安全"),("spatial-computing","空间计算"),("specialized","专项"),("supply-chain","供应链"),("support","支持"),("testing","测试")];
pub fn department_name(id:&str)->&str { if id=="builtin" {"研伴内置"} else if id.is_empty()||id=="custom" {"我的专家"} else {DEPARTMENTS.iter().find(|(k,_)|*k==id).map(|(_,v)|*v).unwrap_or(id)} }
#[derive(Serialize,Deserialize)]
pub struct AgencyPackage {pub schema_version:u32,pub revision:String,pub experts:Vec<Expert>}
pub fn agency_package()->&'static AgencyPackage {static PACK:OnceLock<AgencyPackage>=OnceLock::new();PACK.get_or_init(||{use std::io::Read;let mut data=String::new();flate2::read::GzDecoder::new(&include_bytes!(concat!(env!("OUT_DIR"),"/experts.json.gz"))[..]).take(8*1024*1024).read_to_string(&mut data).expect("validated compressed agency package");serde_json::from_str(&data).expect("validated agency package")})}
pub fn agency_experts()->&'static [Expert] {&agency_package().experts}
#[derive(Clone,Serialize)]
pub struct ExpertCard {pub id:String,pub name:String,pub original_name:String,pub description:String,pub emoji:String,pub department:String,pub department_name:String,pub tags:Vec<String>,pub version:String,pub builtin:bool,pub source_package:Option<String>,pub last_used_at_ms:Option<u64>,pub usage_count:u64,pub downloaded:bool}
impl ExpertCard {pub fn new(e:&Expert,last:Option<u64>)->Self{Self{id:e.id.clone(),name:e.name.clone(),original_name:e.source.as_ref().and_then(|s|s.path.rsplit('/').next()).map(|f|f.trim_end_matches(".md").to_string()).unwrap_or_default(),description:e.description.clone(),emoji:e.emoji.clone(),department:if e.department.is_empty(){"custom".into()}else{e.department.clone()},department_name:department_name(&e.department).into(),tags:e.tags.clone(),version:e.version.clone(),builtin:e.builtin,source_package:e.source.as_ref().map(|s|s.package.clone()),last_used_at_ms:last,usage_count:0,downloaded:false}}}
/// Tolerant catalogue query. Unknown fields, `null` values, common field aliases
/// and a whole-`null` payload all degrade to a well-formed default query instead
/// of failing the paired-MCP call. Field-level mistakes never abort the search.
#[derive(Default)]
pub struct CatalogQuery {pub search:String,pub department:String,pub sort:String,pub mine:bool,pub offset:usize,pub limit:usize}
#[derive(Default,Deserialize)]
struct RawCatalogQuery {
    #[serde(default,alias="q",alias="keyword",alias="query",alias="text",alias="term")]
    search:Option<String>,
    #[serde(default,alias="category",alias="dept",alias="department_name",alias="departmentName")]
    department:Option<String>,
    #[serde(default,alias="order",alias="order_by",alias="orderBy",alias="sort_by",alias="sortBy")]
    sort:Option<String>,
    #[serde(default,alias="only_mine",alias="onlyMine",alias="personal")]
    mine:Option<bool>,
    #[serde(default,alias="skip",alias="start",alias="from",alias="page")]
    offset:Option<i64>,
    #[serde(default,alias="size",alias="page_size",alias="pageSize",alias="count",alias="take")]
    limit:Option<i64>,
}
impl<'de> Deserialize<'de> for CatalogQuery {
    fn deserialize<D:serde::Deserializer<'de>>(d:D)->Result<Self,D::Error>{
        // `null`, a missing key, or an unexpected scalar all fall back to defaults.
        let raw=Option::<RawCatalogQuery>::deserialize(d).ok().flatten().unwrap_or_default();
        Ok(CatalogQuery{
            search:raw.search.unwrap_or_default(),
            department:raw.department.unwrap_or_default(),
            sort:raw.sort.unwrap_or_default(),
            mine:raw.mine.unwrap_or(false),
            offset:raw.offset.map(|v|v.clamp(0,10_000) as usize).unwrap_or(0),
            limit:raw.limit.map(|v|v.clamp(0,100) as usize).unwrap_or(0),
        })
    }
}
#[derive(Serialize)]
pub struct CatalogPage {pub total:usize,pub matched:usize,pub offset:usize,pub matched_ids:Vec<String>,pub items:Vec<ExpertCard>}
fn truncate_chars(s:&str,max:usize)->String{if s.chars().count()<=max{s.to_owned()}else{s.chars().take(max).collect()}}
pub fn query_catalog<'a>(items:impl Iterator<Item=&'a Expert>,recent:&BTreeMap<String,u64>,usage:&BTreeMap<String,u64>,downloaded:&BTreeSet<String>,q:&CatalogQuery)->Result<CatalogPage,String>{
    // Reasonable fallbacks instead of hard errors: bound paging, keep only known
    // sort keys (unknown => name order), cap free-text lengths.
    let sort=match q.sort.as_str(){"recent"|"name"|"department"|"hot"|"latest"=>q.sort.as_str(),_=>""};
    let limit=if q.limit==0{40}else{q.limit.min(100)};
    let offset=q.offset.min(10_000);
    let search=truncate_chars(&q.search,256);
    let department=truncate_chars(&q.department,80);
    let words=search.to_lowercase().split_whitespace().map(str::to_owned).collect::<Vec<_>>();let all=items.collect::<Vec<_>>();let total=all.len();
    let mut found=all.into_iter().filter(|e|{let original=e.source.as_ref().map(|s|s.path.replace('/'," ")).unwrap_or_default();(!q.mine||!e.builtin)&&(department.is_empty()||department==e.department)&&words.iter().all(|w|format!("{} {} {} {} {} {}",e.name,e.description,e.tags.join(" "),department_name(&e.department),e.department,original).to_lowercase().contains(w))}).collect::<Vec<_>>();
    found.sort_by(|a,b|{let primary=match sort{"recent"=>recent.get(&b.id).cmp(&recent.get(&a.id)),"hot"=>usage.get(&b.id).unwrap_or(&0).cmp(usage.get(&a.id).unwrap_or(&0)).then_with(||recent.get(&b.id).cmp(&recent.get(&a.id))),"latest"=>a.source.as_ref().map(|s|s.path.as_str()).cmp(&b.source.as_ref().map(|s|s.path.as_str())).reverse(),"department"=>a.department.cmp(&b.department),_=>std::cmp::Ordering::Equal};primary.then_with(||a.name.cmp(&b.name)).then_with(||a.id.cmp(&b.id))});
    let matched=found.len();let matched_ids=found.iter().map(|e|e.id.clone()).collect();Ok(CatalogPage{total,matched,offset,matched_ids,items:found.into_iter().skip(offset).take(limit).map(|e|{let mut card=ExpertCard::new(e,recent.get(&e.id).copied());card.usage_count=*usage.get(&e.id).unwrap_or(&0);card.downloaded=downloaded.contains(&e.id);card}).collect()})
}

#[derive(Serialize)]
pub struct ImportEntry {pub path:String,pub id:String,pub department:String,pub source_sha256:String,pub prompt_sha256:String,pub prompt_bytes:usize,pub ignored_capability_fields:Vec<String>}
#[derive(Default,Serialize)]
pub struct ImportReport {pub scanned_markdown:usize,pub candidate_experts:usize,pub imported:usize,pub duplicates:Vec<String>,pub rejected:Vec<(String,String)>,pub departments:BTreeMap<String,usize>,pub entries:Vec<ImportEntry>}
pub fn convert_agency_markdown(relative:&str,bytes:&[u8],revision:&str)->Result<Expert,String>{
    if bytes.len()>MAX_EXPERT_FILE_BYTES {return Err("源文件超过64KiB".into());}
    let text=std::str::from_utf8(bytes).map_err(|_|"源文件不是UTF-8")?.trim_start_matches('\u{feff}').replace("\r\n","\n");
    let (header,body)=text.strip_prefix("---\n").and_then(|v|v.split_once("\n---\n")).ok_or("源frontmatter不完整")?;
    let parts=relative.split('/').collect::<Vec<_>>();if parts.len()<2||parts.iter().any(|s|*s==".."||s.is_empty())||!relative.ends_with(".md") {return Err("源文件相对路径无效".into());}
    let department=parts[0];if !DEPARTMENTS.iter().any(|(id,_)|*id==department){return Err("未知部门".into());}
    let mut fields=BTreeMap::new();let mut nested=false;
    for line in header.lines(){if line.trim().is_empty()||line.starts_with('#'){continue;}if line.starts_with(char::is_whitespace){if nested{continue;}return Err("非预期嵌套字段".into());}
        let (key,value)=line.split_once(':').ok_or("源字段格式错误")?;if !["name","description","emoji","color","tools","services"].contains(&key){return Err(format!("未知源字段：{key}"));}if fields.contains_key(key){return Err("重复源字段".into());}nested=key=="services";fields.insert(key.to_owned(),value.trim().to_owned());}
    let get=|k:&str|->Result<String,String>{crate::experts::scalar(fields.get(k).ok_or(format!("缺少源字段：{k}"))?)};
    let name=get("name")?;let digest=format!("{:x}",Sha256::digest(relative.as_bytes()));
    let e=Expert{id:format!("agency-{}-{}",department,&digest[..20]),description:get("description")?,system_prompt:body.trim().into(),default_skills:vec![],default_connectors:vec![],example_questions:vec![format!("请以{name}的职责，先询问完成任务必需的信息，再给出一份简短工作提纲。")],tags:vec![department_name(department).into()],version:"1.0.0".into(),builtin:true,emoji:get("emoji")?,color:get("color")?,department:department.into(),source:Some(ExpertSource{package:"agency-agents-zh".into(),url:AGENCY_URL.into(),revision:revision.into(),path:relative.into(),license_notice:AGENCY_LICENSE.into()}),name};e.validate()?;Ok(e)
}
pub fn import_agency_directory(root:&Path,revision:&str,known:&mut BTreeSet<String>)->Result<(Vec<Expert>,ImportReport),String>{
    fn walk(root:&Path,out:&mut Vec<PathBuf>)->Result<(),String>{for item in std::fs::read_dir(root).map_err(|_|"无法枚举专家源目录")?{let p=item.map_err(|_|"目录项不可读")?.path();if p.file_name().and_then(|n|n.to_str()).is_some_and(|s|s.starts_with('.')){continue;}let m=std::fs::symlink_metadata(&p).map_err(|_|"源元数据不可读")?;if m.file_type().is_symlink(){return Err("源目录不允许符号链接".into());}if m.is_dir(){walk(&p,out)?;}else if p.extension().is_some_and(|v|v=="md"){out.push(p);}}Ok(())}
    let mut paths=vec![];walk(root,&mut paths)?;paths.sort();let mut report=ImportReport::default();let mut experts=vec![];
    for p in paths{report.scanned_markdown+=1;let rel=p.strip_prefix(root).map_err(|_|"源路径越界")?.to_string_lossy().replace('\\',"/");if !DEPARTMENTS.iter().any(|(id,_)|rel.starts_with(&format!("{id}/"))){continue;}
        report.candidate_experts+=1;
        let parsed=(||{use std::io::Read;let meta=std::fs::metadata(&p).map_err(|_|"读取源元数据失败")?;if meta.len()>MAX_EXPERT_FILE_BYTES as u64{return Err("源文件超过64KiB".into());}let mut bytes=vec![];std::fs::File::open(&p).map_err(|_|"打开源文件失败")?.take((MAX_EXPERT_FILE_BYTES+1)as u64).read_to_end(&mut bytes).map_err(|_|"读取源文件失败")?;Ok((convert_agency_markdown(&rel,&bytes,revision)?,bytes))})();
        match parsed{Ok((e,bytes))=>{if !known.insert(e.id.clone()){report.duplicates.push(rel);continue;}*report.departments.entry(e.department.clone()).or_default()+=1;let header=std::str::from_utf8(&bytes).unwrap_or("").split("---").nth(1).unwrap_or("");report.entries.push(ImportEntry{path:rel,id:e.id.clone(),department:e.department.clone(),source_sha256:format!("{:x}",Sha256::digest(&bytes)),prompt_sha256:format!("{:x}",Sha256::digest(e.system_prompt.as_bytes())),prompt_bytes:e.system_prompt.len(),ignored_capability_fields:["tools","services"].into_iter().filter(|k|header.lines().any(|l|l.starts_with(&format!("{k}:")))).map(str::to_owned).collect()});experts.push(e);},Err(error)=>report.rejected.push((rel,error))}
    }
    report.imported=experts.len();Ok((experts,report))
}
