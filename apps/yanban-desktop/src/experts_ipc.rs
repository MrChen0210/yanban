//! Shared IPC adapters; validation, persistence and orchestration live in yanban-core.
use super::*;
use yanban_core::experts::Expert;
use yanban_core::teams::ExpertTeam;

use yanban_core::local_experts as local;

#[tauri::command]
pub async fn scan_local_experts(root:String, services:tauri::State<'_,Services>)->Result<local::Scan,String>{
    let eco=services.eco.clone();
    tauri::async_runtime::spawn_blocking(move||local::scan(&root,&eco.snapshot()?)).await.map_err(|_|"本地扫描中断")?
}
#[tauri::command]
pub async fn preview_local_expert(directory:String, persona:String, services:tauri::State<'_,Services>)->Result<local::Preview,String>{
    let eco=services.eco.clone();
    tauri::async_runtime::spawn_blocking(move||local::preview(std::path::Path::new(&directory),&persona,&eco.snapshot()?)).await.map_err(|_|"预览中断")?
}
#[tauri::command]
pub async fn import_local_expert(directory:String, persona:String, sha256:String, previous:Option<String>, services:tauri::State<'_,Services>)->Result<Expert,String>{
    let eco=services.eco.clone();
    let expert=tauri::async_runtime::spawn_blocking(move||{
        let preview=local::preview(std::path::Path::new(&directory),&persona,&eco.snapshot()?)?;
        eco.update(|state|local::import(state,preview,&sha256,previous.as_deref(),ecosystem::now_ms()))
    }).await.map_err(|_|"导入中断")??;
    let _=services.app.emit("ecosystem-updated",());Ok(expert)
}
#[tauri::command]
pub fn review_local_script(expert_id:String, path:String, services:tauri::State<'_,Services>)->Result<local::Review,String>{
    services.eco.local_reviews.request(&services.eco.snapshot()?,expert_id,path)
}
#[tauri::command]
pub fn confirm_local_script(confirmation:String,allow:bool,services:tauri::State<'_,Services>)->Result<String,String>{
    services.eco.local_reviews.confirm(&services.eco.snapshot()?,&confirmation,allow)
}

fn catalog(services:&Services)->Result<core::ecosystem::EcosystemStore,String> { core::ecosystem::EcosystemStore::from_snapshot(services.eco.snapshot()?) }

#[tauri::command]
pub fn query_experts(query:core::expert_catalog::CatalogQuery,services:tauri::State<'_,Services>)->Result<core::expert_catalog::CatalogPage,String>{catalog(&services)?.query_experts(&query)}
#[tauri::command]
pub fn expert_detail(expert_id:String,services:tauri::State<'_,Services>)->Result<Expert,String>{catalog(&services)?.expert(&expert_id).cloned().ok_or("找不到专家".into())}
#[tauri::command]
pub fn expert_sample()->String{core::experts::ORIGIN_CHART_EXPERT_SAMPLE.to_string()}
#[derive(Serialize)]
pub struct SummonedExpert {snapshot:Snapshot,ecosystem:EcosystemSnapshot}
#[tauri::command]
pub fn summon_expert(expert_id:String,services:tauri::State<'_,Services>)->Result<SummonedExpert,String>{
    services.eco.update(|s|s.summon_expert(&expert_id,ecosystem::now_ms()))?;
    Ok(SummonedExpert{snapshot:services.session.new_task()?,ecosystem:services.eco.snapshot()?})
}

#[tauri::command]
pub fn select_expert(expert_id:String, services:tauri::State<'_,Services>)->Result<EcosystemSnapshot,String> {
    services.eco.update(|s|s.set_selection(s.expert_selection(&expert_id)?))?;
    services.eco.snapshot()
}
#[tauri::command]
pub fn import_expert(filename:String,bytes:Vec<u8>, services:tauri::State<'_,Services>)->Result<Expert,String> {
    let expert=core::experts::import_markdown(&filename,&bytes)?;
    services.eco.update(|s|s.save_expert(expert.clone(),false))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(expert)
}
#[tauri::command]
pub fn import_expert_path(path:String,services:tauri::State<'_,Services>)->Result<Expert,String> {
    let expert=core::experts::import_file(std::path::Path::new(&path))?;
    services.eco.update(|s|s.save_expert(expert.clone(),false))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(expert)
}
#[tauri::command]
pub fn save_expert(expert:Expert,services:tauri::State<'_,Services>)->Result<(),String> {
    services.eco.update(|s|s.save_expert(expert,true))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(())
}
#[tauri::command]
pub fn delete_expert(expert_id:String,services:tauri::State<'_,Services>)->Result<(),String> {
    services.eco.update(|s|s.delete_expert(&expert_id))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(())
}
#[tauri::command]
pub fn export_expert(expert_id:String,services:tauri::State<'_,Services>)->Result<String,String> {
    if services.eco.snapshot()?.local_experts.contains_key(&expert_id){return Err("本地插件仅保存在本机，不导出为公开模板".into())}
    let mut expert=catalog(&services)?.experts().into_iter().find(|e|e.id==expert_id).ok_or("找不到专家")?;
    if expert.builtin { expert.id=format!("custom-{}",expert.id); expert.builtin=false; }
    Ok(core::experts::export_markdown(&expert))
}
#[tauri::command]
pub fn export_expert_file(expert_id:String,path:String,services:tauri::State<'_,Services>)->Result<(),String> {
    if services.eco.snapshot()?.local_experts.contains_key(&expert_id){return Err("本地插件仅保存在本机，不导出为公开模板".into())}
    let mut expert=catalog(&services)?.experts().into_iter().find(|e|e.id==expert_id).ok_or("找不到专家")?;
    if expert.builtin { expert.id=format!("custom-{}",expert.id);expert.builtin=false; }
    core::experts::export_file(&expert,std::path::Path::new(&path))
}
#[tauri::command]
pub fn save_expert_team(team:ExpertTeam,services:tauri::State<'_,Services>)->Result<(),String> {
    services.eco.update(|s|s.save_team(team))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(())
}
#[tauri::command]
pub fn delete_expert_team(team_id:String,services:tauri::State<'_,Services>)->Result<(),String> {
    services.eco.update(|s|s.delete_team(&team_id))?;
    let _=services.app.emit("ecosystem-updated",()); Ok(())
}
#[tauri::command]
pub fn start_expert_team(team:ExpertTeam,goal:String,services:tauri::State<'_,Services>)->Result<Snapshot,String> {
    for member in team.members.iter().chain(std::iter::once(&team.leader)) {
        resolve_channel(&services,&member.channel_id,Some(member.model.clone()),None)?;
    }
    let snapshot=services.session.start_team(team,goal,&catalog(&services)?)?;
    let _=services.app.emit("task-updated",()); Ok(snapshot)
}
