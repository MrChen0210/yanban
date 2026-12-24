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
pub fn expert_pin_toggle(expert_id:String,services:tauri::State<'_,Services>)->Result<Vec<String>,String>{
    let settings=&services.executor.models.settings;
    let mut prefs=settings.get()?;
    if let Some(i)=prefs.pinned_experts.iter().position(|id|id==&expert_id){prefs.pinned_experts.remove(i);}
    else{prefs.pinned_experts.push(expert_id);}
    let saved=settings.save(prefs)?;
    Ok(saved.pinned_experts)
}
#[tauri::command]
pub fn expert_pinned(services:tauri::State<'_,Services>)->Result<Vec<String>,String>{
    Ok(services.executor.models.settings.get()?.pinned_experts)
}
#[tauri::command]
pub fn expert_sample()->String{core::experts::ORIGIN_CHART_EXPERT_SAMPLE.to_string()}
#[derive(Serialize)]
pub struct SummonedExpert {snapshot:Snapshot,ecosystem:EcosystemSnapshot,downloaded:bool,example_question:Option<String>}
#[tauri::command]
pub async fn summon_expert(expert_id:String,services:tauri::State<'_,Services>)->Result<SummonedExpert,String>{
    let source_expert=catalog(&services)?.expert(&expert_id).cloned().ok_or("找不到专家")?;
    let mut downloaded_now=false;
    let effective_expert=if core::expert_remote::requires_download(&source_expert){
        match services.eco.snapshot()?.downloaded_experts.get(&expert_id).map(|d|d.expert.clone()){
            Some(cached)=>cached,
            None=>{
                // Real online download; failure must abort the summon, never fake success.
                let downloaded=core::expert_remote::download(&source_expert).await?;
                services.eco.update(|s|s.record_downloaded_expert(downloaded.clone(),ecosystem::now_ms()))?;
                downloaded_now=true;
                downloaded
            }
        }
    }else{source_expert};
    services.eco.update(|s|s.summon_expert(&expert_id,ecosystem::now_ms()))?;
    let mut snapshot=services.session.new_task()?;
    // If the expert has a saved preferred model, prefill the fresh task with it.
    // The effort is validated against the live catalogue; a stale binding is
    // ignored rather than failing the summon.
    if let Some(pref)=services.eco.snapshot()?.expert_models.get(&expert_id).cloned(){
        if let Ok((ch,model,effort))=resolve_channel(&services,&pref.channel_id,Some(pref.model.clone()),pref.reasoning_effort.clone()){
            if let Some(id)=snapshot.current_task_id{ snapshot=services.session.switch_configured(id,&ch,&model,effort)?; }
        }
    }
    let example=effective_expert.example_questions.first().cloned();
    Ok(SummonedExpert{snapshot,ecosystem:services.eco.snapshot()?,downloaded:downloaded_now,example_question:example})
}

#[derive(Serialize)]
pub struct ExpertDownloadResult {pub expert_id:String,pub downloaded:bool,pub cached:bool,pub message:String}
#[tauri::command]
pub async fn download_expert(expert_id:String,services:tauri::State<'_,Services>)->Result<ExpertDownloadResult,String>{
    let source_expert=catalog(&services)?.expert(&expert_id).cloned().ok_or("找不到专家")?;
    if !core::expert_remote::requires_download(&source_expert){
        return Ok(ExpertDownloadResult{expert_id,downloaded:false,cached:false,message:"该专家无需在线下载".into()});
    }
    if services.eco.snapshot()?.downloaded_experts.contains_key(&expert_id){
        return Ok(ExpertDownloadResult{expert_id,downloaded:false,cached:true,message:"已使用本地缓存".into()});
    }
    let downloaded=core::expert_remote::download(&source_expert).await?;
    services.eco.update(|s|s.record_downloaded_expert(downloaded,ecosystem::now_ms()))?;
    let _=services.app.emit("ecosystem-updated",());
    Ok(ExpertDownloadResult{expert_id,downloaded:true,cached:true,message:"在线下载完成，已缓存到本地".into()})
}
#[tauri::command]
pub fn delete_expert_cache(expert_id:String,services:tauri::State<'_,Services>)->Result<(),String>{
    services.eco.update(|s|s.remove_downloaded_expert(&expert_id))?;
    let _=services.app.emit("ecosystem-updated",());
    Ok(())
}

#[tauri::command]
pub fn set_expert_model(expert_id:String,channel_id:String,model:String,reasoning_effort:Option<String>,services:tauri::State<'_,Services>)->Result<EcosystemSnapshot,String>{
    // An empty channel/model clears the binding; otherwise resolve_channel enforces
    // that the channel is usable and the thinking level is one the model's own
    // source reports (never invented / cross-channel).
    if channel_id.trim().is_empty() || model.trim().is_empty() {
        services.eco.update(|s|s.set_expert_model(&expert_id,core::ecosystem::ExpertModelPref{channel_id:String::new(),model:String::new(),reasoning_effort:None}))?;
    } else {
        let requested_channel=channel_id.trim().to_string();
        let requested_model=model.trim().to_string();
        let (resolved_channel,resolved_model,effort)=resolve_channel(&services,&channel_id,Some(model),reasoning_effort)?;
        // Do not silently persist a different channel/model than the user chose:
        // resolve_channel falls back to a usable provider when the requested one is
        // unavailable, which would otherwise store a binding the user never picked.
        if resolved_channel!=requested_channel || resolved_model!=requested_model {
            return Err(format!("所选通道或模型当前不可用（{requested_channel} / {requested_model}），请刷新目录后重选"));
        }
        services.eco.update(|s|s.set_expert_model(&expert_id,core::ecosystem::ExpertModelPref{channel_id:resolved_channel,model:resolved_model,reasoning_effort:effort}))?;
    }
    let _=services.app.emit("ecosystem-updated",()); services.eco.snapshot()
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
pub async fn start_expert_team(team:ExpertTeam,goal:String,services:tauri::State<'_,Services>)->Result<Snapshot,String> {
    for member in team.members.iter().chain(std::iter::once(&team.leader)) {
        resolve_channel(&services,&member.channel_id,Some(member.model.clone()),member.reasoning_effort.clone())?;
    }
    // 任务23：专家团逐个成员走下载路径；未缓存真下载、已缓存命中缓存，失败如实中止。
    let catalog_now=catalog(&services)?;
    let mut unique=std::collections::BTreeSet::new();
    for member in team.members.iter().chain(std::iter::once(&team.leader)){if unique.insert(member.expert_id.clone()){}}
    let mut stats=serde_json::Map::new();
    for expert_id in unique {
        let Some(source_expert)=catalog_now.expert(&expert_id).cloned() else { return Err(format!("专家团引用了不存在的专家：{expert_id}")); };
        if !core::expert_remote::requires_download(&source_expert){stats.insert(expert_id,serde_json::json!({"status":"builtin"}));continue;}
        if services.eco.snapshot()?.downloaded_experts.contains_key(&expert_id){stats.insert(expert_id,serde_json::json!({"status":"cached"}));continue;}
        let _=services.app.emit("yanban://expert/team-download",serde_json::json!({"expert_id":expert_id,"status":"downloading"}));
        match core::expert_remote::download(&source_expert).await {
            Ok(downloaded)=>{
                services.eco.update(|s|s.record_downloaded_expert(downloaded,ecosystem::now_ms()))?;
                stats.insert(expert_id,serde_json::json!({"status":"downloaded"}));
            }
            Err(error)=>{
                let _=services.app.emit("yanban://expert/team-download",serde_json::json!({"expert_id":expert_id,"status":"failed","error":error}));
                return Err(format!("专家团成员 {expert_id} 下载失败：{error}；未启动团队（不假装成功）"));
            }
        }
    }
    let _=services.app.emit("yanban://expert/team-download",serde_json::json!({"status":"complete","members":stats}));
    let snapshot=services.session.start_team(team,goal,&catalog(&services)?)?;
    let _=services.app.emit("task-updated",()); Ok(snapshot)
}
