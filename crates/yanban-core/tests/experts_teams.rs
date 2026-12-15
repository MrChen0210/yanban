use yanban_core::{ecosystem::{EcosystemStore,Selection},experts,teams,session_store::{SessionStore,SubmitRequest}};
fn session()->(SessionStore,std::path::PathBuf){let p=std::env::temp_dir().join(format!("yanban-team-{}-{}",std::process::id(),std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos()));(SessionStore::open(p.clone()).unwrap(),p)}
#[test]
fn old_ecosystem_migrates_and_custom_registry_is_used_in_system_role(){
    let mut old=serde_json::to_value(EcosystemStore::default().snapshot()).unwrap(); old["schema_version"]=serde_json::json!(1);old.as_object_mut().unwrap().remove("custom_experts");old.as_object_mut().unwrap().remove("custom_teams");
    let mut catalog=EcosystemStore::from_snapshot(serde_json::from_value(old).unwrap()).unwrap();assert_eq!(catalog.snapshot().schema_version,yanban_core::ecosystem::ECOSYSTEM_SCHEMA_VERSION);
    let mut expert=experts::builtin_experts().remove(0);expert.id="custom-rule".into();expert.builtin=false;expert.system_prompt="每次回复必须以【独有系统规则】开头".into();catalog.save_expert(expert.clone(),false).unwrap();
    assert!(catalog.save_expert(expert.clone(),false).is_err());
    let selection=Selection::new(&expert.id,vec![],vec![]);catalog.set_selection(selection.clone()).unwrap();
    let (s,p)=session();let r=s.submit(SubmitRequest{text:"你好".into(),attachments:vec![],selection:selection.clone(),library_item_ids:vec![],channel_id:"magpie".into(),model:"arbitrary-model".into(),extra_context:catalog.directives(&selection).unwrap(),start_new:true,background:false,schedule_id:None,task_id:None}).unwrap();
    let plan=s.begin_round(r.current_task_id.unwrap()).unwrap();assert_eq!(plan.input[0]["role"],"system");assert!(plan.input[0]["content"].as_str().unwrap().contains(&expert.system_prompt));assert_eq!(plan.input[1]["content"],"你好");assert_eq!(plan.model,"arbitrary-model");
    drop(s);let restored=SessionStore::open(p.clone()).unwrap();assert!(restored.thread(r.current_task_id.unwrap()).unwrap().messages.iter().any(|m|m.text=="你好"));
    catalog.delete_expert(&expert.id).unwrap();assert_eq!(catalog.snapshot().selection.expert_id,"general");drop(restored);std::fs::remove_dir_all(p).unwrap();
}
#[test]
fn four_members_queue_then_exactly_one_leader_accepts_all_results(){
    let catalog=EcosystemStore::default();let mut team=teams::builtin_teams().remove(0);team.members.push(team.members[0].clone());
    let (s,p)=session();let r=s.start_team(team,"交付可复算结果".into(),&catalog).unwrap();let parent=r.current_task_id.unwrap();let ids=r.team_run.unwrap().member_task_ids;
    assert_eq!(r.counts.running,3);assert_eq!(r.counts.queued,1);
    for (i,id) in ids.iter().enumerate(){s.begin_round(*id).unwrap();s.finish(*id,&Ok(format!("交付{i}"))).unwrap();let r=s.select_task(parent).unwrap();assert_eq!(r.team_run.unwrap().phase,if i==3{"acceptance"}else{"members"});}
    let r=s.select_task(parent).unwrap();assert_eq!(r.messages.iter().filter(|m|m.text.contains("【专家团汇总验收】")).count(),1);let plan=s.begin_round(parent).unwrap();let text=plan.input.to_string();for i in 0..4{assert!(text.contains(&format!("交付{i}")));}
    s.finish(parent,&Ok("验收结论：通过\n理由：全部交付可复算".into())).unwrap();let r=s.select_task(parent).unwrap();assert_eq!(r.team_run.unwrap().phase,"complete");assert!(r.verdict.unwrap().passed);
    drop(s);let restored=SessionStore::open(p.clone()).unwrap();assert_eq!(restored.select_task(parent).unwrap().team_run.unwrap().phase,"complete");drop(restored);std::fs::remove_dir_all(p).unwrap();
}
#[test]
fn failed_or_cancelled_member_cannot_result_in_passing_team(){
    let catalog=EcosystemStore::default();let (s,p)=session();let r=s.start_team(teams::builtin_teams().remove(1),"证据核对".into(),&catalog).unwrap();let parent=r.current_task_id.unwrap();let ids=r.team_run.unwrap().member_task_ids;
    s.cancel(ids[0]).unwrap();s.finish(ids[1],&Err("网络失败".into())).unwrap();s.finish(ids[2],&Ok("资料".into())).unwrap();
    assert_eq!(s.select_task(parent).unwrap().team_run.unwrap().phase,"acceptance");s.finish(parent,&Ok("验收结论：通过\n理由：错误自述".into())).unwrap();let r=s.select_task(parent).unwrap();assert!(!r.verdict.unwrap().passed);
    drop(s);std::fs::remove_dir_all(p).unwrap();
}
#[test]
fn team_admission_is_atomic_and_restart_does_not_replay(){
    let mut catalog=EcosystemStore::default();let mut team=teams::builtin_teams().remove(0);team.id="custom-dev".into();team.builtin=false;catalog.save_team(team.clone()).unwrap();catalog.delete_team(&team.id).unwrap();
    let (s,p)=session();let mut invalid=team.clone();invalid.members[1].expert_id="missing".into();assert!(s.start_team(invalid,"目标".into(),&catalog).is_err());assert!(s.snapshot().unwrap().tasks.is_empty());
    let r=s.start_team(team,"目标".into(),&catalog).unwrap();let parent=r.current_task_id.unwrap();drop(s);let restored=SessionStore::open(p.clone()).unwrap();let r=restored.select_task(parent).unwrap();assert_eq!(r.counts.running,0);assert_eq!(r.team_run.unwrap().phase,"interrupted");drop(restored);std::fs::remove_dir_all(p).unwrap();
}

#[test]
fn history_limit_never_evicts_part_of_a_team(){
    let catalog=EcosystemStore::default();let (s,p)=session();
    for _ in 0..25{s.start_team(teams::builtin_teams().remove(0),"保留完整关系".into(),&catalog).unwrap();}
    let before=s.snapshot().unwrap();assert_eq!(before.tasks.len(),100);
    assert!(s.submit(SubmitRequest{text:"新任务".into(),attachments:vec![],selection:Selection::default(),library_item_ids:vec![],channel_id:"xingchi".into(),model:"gpt-6.1-sol".into(),extra_context:String::new(),start_new:true,background:false,schedule_id:None,task_id:None}).is_err());
    assert_eq!(s.snapshot().unwrap().tasks.len(),100);drop(s);let restored=SessionStore::open(p.clone()).unwrap();assert_eq!(restored.snapshot().unwrap().tasks.len(),100);drop(restored);std::fs::remove_dir_all(p).unwrap();
}
