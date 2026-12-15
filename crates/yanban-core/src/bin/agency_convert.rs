use std::{collections::BTreeSet,path::PathBuf};
use yanban_core::expert_catalog::*;
fn main()->Result<(),String>{
    let args=std::env::args().skip(1).collect::<Vec<_>>();if args.len()!=4{return Err("usage: agency_convert SOURCE REVISION PACKAGE_DIR EVIDENCE_DIR".into());}
    let source=PathBuf::from(&args[0]);let dest=PathBuf::from(&args[2]);let evidence=PathBuf::from(&args[3]);std::fs::create_dir_all(&dest).map_err(|e|e.to_string())?;std::fs::create_dir_all(&evidence).map_err(|e|e.to_string())?;
    let mut known=BTreeSet::new();let (experts,report)=import_agency_directory(&source,&args[1],&mut known)?;
    let write=|p:PathBuf,v:serde_json::Value|std::fs::write(p,serde_json::to_vec_pretty(&v).unwrap()).map_err(|e|e.to_string());
    write(evidence.join("import-report.json"),serde_json::to_value(&report).unwrap())?;
    let (_,repeat)=import_agency_directory(&source,&args[1],&mut known)?;write(evidence.join("dedup-report.json"),serde_json::to_value(&repeat).unwrap())?;
    let base="---\nname: 验证员\ndescription: 数据验证\nemoji: 🧪\ncolor: blue\n---\n固定系统提示";
    let invalid=[("unknown",base.replace("name:","execute:")),("yaml-tag",base.replace("name: 验证员","name: !run bad")),("missing",base.replace("emoji: 🧪\n","")),("oversize","x".repeat(65537)),("bad-path",base.into())];
    let checks=invalid.into_iter().map(|(case,text)|{let rel=if case=="bad-path"{"../engineering/x.md"}else{"engineering/fixture.md"};let result=convert_agency_markdown(rel,text.as_bytes(),&args[1]);serde_json::json!({"case":case,"rejected":result.is_err(),"error":result.err()})}).collect::<Vec<_>>();
    if checks.iter().any(|c|c["rejected"]!=true){return Err("非法输入未拒绝".into());}write(evidence.join("invalid-report.json"),serde_json::json!(checks))?;
    if experts.len()!=328||report.departments.len()!=22||!report.rejected.is_empty()||repeat.duplicates.len()!=328{return Err("源计数或校验不符合固定包预期；详见报告".into());}
    write(dest.join("experts.json"),serde_json::to_value(AgencyPackage{schema_version:1,revision:args[1].clone(),experts}).unwrap())?;
    std::fs::copy(source.join("LICENSE"),dest.join("LICENSE")).map_err(|e|e.to_string())?;
    println!("{} experts, {} departments; repeat skipped {}, invalid rejected {}",report.imported,report.departments.len(),repeat.duplicates.len(),checks.len());Ok(())
}
