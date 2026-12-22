use yanban_core::{expert_catalog::*,ecosystem::{EcosystemStore,EcosystemSnapshot},experts};
use std::collections::BTreeSet;
#[test]
fn packaged_experts_are_complete_valid_unique_and_licensed(){
    let all=agency_experts();assert_eq!(all.len(),328);let mut ids=BTreeSet::new();let mut departments=BTreeSet::new();
    for e in all {e.validate().unwrap();assert!(ids.insert(&e.id));departments.insert(&e.department);let source=e.source.as_ref().unwrap();assert_eq!(source.revision,"2994192a4a95bfafcd3239c72b8d170bf1ceb762");assert!(source.license_notice.contains("Michael Sitarzewski"));assert!(source.license_notice.contains("jnMetaCode"));assert!(source.license_notice.contains("Permission is hereby granted"));assert!(e.system_prompt.len()>100);assert!(!e.emoji.is_empty());}
    assert_eq!(departments.len(),22);assert_eq!(all.iter().filter(|e|e.department=="engineering").count(),75);assert_eq!(all.iter().filter(|e|e.department=="specialized").count(),64);
}
#[test]
fn directory_filters_sorts_pages_and_tracks_real_summons(){
    let mut store=EcosystemStore::default();let first=store.query_experts(&CatalogQuery{department:"marketing".into(),sort:"name".into(),limit:10,..Default::default()}).unwrap();assert_eq!(first.total,341);assert_eq!(first.matched,44);assert_eq!(first.items.len(),10);assert_eq!(first.matched_ids.len(),44);assert!(first.items.iter().all(|e|e.department=="marketing"&&e.last_used_at_ms.is_none()));
    let id=first.items[0].id.clone();store.summon_expert(&id,12345).unwrap();let recent=store.query_experts(&CatalogQuery{sort:"recent".into(),..Default::default()}).unwrap();assert_eq!(recent.items[0].id,id);assert_eq!(recent.items[0].last_used_at_ms,Some(12345));
    let found=store.query_experts(&CatalogQuery{search:first.items[0].name.clone(),..Default::default()}).unwrap();assert!(found.matched_ids.contains(&id));assert_eq!(store.query_experts(&CatalogQuery{mine:true,..Default::default()}).unwrap().matched,0);// Unknown sort keys must fall back (name order) and never error.
assert!(store.query_experts(&CatalogQuery{sort:"fake-popularity".into(),..Default::default()}).is_ok());
    let next=store.query_experts(&CatalogQuery{department:"marketing".into(),sort:"name".into(),offset:10,limit:10,..Default::default()}).unwrap();assert!(next.items.iter().all(|e|!first.items.iter().any(|f|e.id==f.id)));
}
#[test]
fn full_agency_prompt_is_frozen_into_real_round_system_input(){
    let root=std::env::temp_dir().join(format!("yanban-agency-{}",std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos()));let session=yanban_core::session_store::SessionStore::open(root.clone()).unwrap();let catalog=EcosystemStore::default();
    for dep in ["engineering","marketing","design"] {let e=agency_experts().iter().find(|e|e.department==dep).unwrap();let selected=catalog.expert_selection(&e.id).unwrap();let snapshot=session.submit(yanban_core::session_store::SubmitRequest{text:"你好，请说明你的职责。".into(),attachments:vec![],channel_id:"xingchi".into(),model:"gpt-6.1-sol".into(),selection:selected.clone(),library_item_ids:vec![],extra_context:catalog.directives(&selected).unwrap(),start_new:true,background:false,schedule_id:None,task_id:None}).unwrap();let plan=session.begin_round(snapshot.current_task_id.unwrap()).unwrap();assert_eq!(plan.input[0]["role"],"system");assert!(plan.input[0]["content"].as_str().unwrap().contains(&e.system_prompt));assert_eq!(plan.input[1]["content"],"你好，请说明你的职责。");session.finish(plan.task_id,&Ok("已完成".into())).unwrap();session.new_task().unwrap();}
    std::fs::remove_dir_all(root).unwrap();
}
#[test]
fn old_expert_and_snapshot_migrate_and_export_keeps_mit(){
    let e=&agency_experts()[0];let mut copy=e.clone();copy.id="custom-licensed-copy".into();copy.builtin=false;assert_eq!(experts::import_markdown("copy.md",experts::export_markdown(&copy).as_bytes()).unwrap(),copy);
    let mut old=serde_json::to_value(EcosystemSnapshot::default()).unwrap();old["schema_version"]=2.into();old.as_object_mut().unwrap().remove("expert_last_used_at_ms");let store=EcosystemStore::from_snapshot(serde_json::from_value(old).unwrap()).unwrap();assert_eq!(store.snapshot().schema_version,yanban_core::ecosystem::ECOSYSTEM_SCHEMA_VERSION);assert!(store.snapshot().expert_last_used_at_ms.is_empty());
    let mut legacy=serde_json::to_value(&experts::builtin_experts()[0]).unwrap();for field in ["emoji","color","department","source"]{legacy.as_object_mut().unwrap().remove(field);}let restored:experts::Expert=serde_json::from_value(legacy).unwrap();restored.validate().unwrap();
}
#[test]
fn upstream_metadata_never_executes_or_grants_tools(){
    let md="---\nname: 数据专家\ndescription: 只处理文本\nemoji: 🧪\ncolor: blue\ntools: Write, WebSearch\nservices:\n  - name: demo\n    url: https://invalid.example\n---\n<script>neverExecute()</script>";
    let e=convert_agency_markdown("engineering/test.md",md.as_bytes(),"test").unwrap();assert!(e.default_skills.is_empty());assert!(e.default_connectors.is_empty());assert_eq!(e.system_prompt,"<script>neverExecute()</script>");assert!(convert_agency_markdown("engineering/test.md",md.replace("name:","exec:").as_bytes(),"test").is_err());assert!(convert_agency_markdown("../test.md",md.as_bytes(),"test").is_err());
}
