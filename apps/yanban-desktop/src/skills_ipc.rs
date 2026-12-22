//! Both shells expose these adapters; skill rules and package operations live in Rust core.
use super::*;
use yanban_core::skill_store::{InstallReport,UpdateResult};
use yanban_core::skills::{InstalledSkill,Skill};

fn catalog(services:&Services)->Result<core::ecosystem::EcosystemStore,String>{core::ecosystem::EcosystemStore::from_snapshot(services.eco.snapshot()?)}
#[derive(Serialize)]
pub struct SkillAgent{scope:String,name:String,skill_ids:Vec<String>}
#[derive(Serialize)]
pub struct SkillView{skills:Vec<Skill>,installed:Vec<InstalledSkill>,policy:core::skills::SkillPolicy,agents:Vec<SkillAgent>,selection:Selection,library_path:String,/// The exact `<yanban-skills>` block the current selection injects at send time (disabled skills already removed).
    injection:String}
#[tauri::command]
pub fn skill_library(services:tauri::State<'_,Services>)->Result<SkillView,String>{
    let c=catalog(&services)?;let snapshot=c.snapshot();let mut agents=Vec::new();
    for e in c.experts().iter().filter(|e|!e.default_skills.is_empty()){agents.push(SkillAgent{scope:format!("expert:{}",e.id),name:format!("专家 · {}",e.name),skill_ids:e.default_skills.clone()});}
    for team in c.teams(){for(i,m)in team.members.iter().enumerate(){agents.push(SkillAgent{scope:format!("team:{}:member:{i}",team.id),name:format!("{} · 成员{} · {}",team.name,i+1,m.expert_id),skill_ids:c.expert_selection(&m.expert_id)?.skill_ids});}agents.push(SkillAgent{scope:format!("team:{}:leader",team.id),name:format!("{} · 团长",team.name),skill_ids:c.expert_selection(&team.leader.expert_id)?.skill_ids});}
    for task in services.session.snapshot()?.tasks{let t=services.session.thread(task.id)?;agents.push(SkillAgent{scope:format!("task:{}",task.id),name:format!("Agent #{} · {}",task.id,task.title),skill_ids:t.selection.skill_ids});}
    for a in &mut agents{if let Some(add)=snapshot.skill_policy.selected_agents.get(&a.scope){a.skill_ids.extend(add.iter().cloned());a.skill_ids.sort();a.skill_ids.dedup();}}
    let injection=c.skill_directives(&snapshot.selection,&[],"").unwrap_or_default();
    Ok(SkillView{skills:c.skills(),installed:snapshot.installed_skills,policy:snapshot.skill_policy,selection:snapshot.selection,agents,library_path:services.eco.skills.location(),injection})
}
fn report(services:&Services,result:Result<InstalledSkill,String>,hint:&str)->InstallReport{
    let out=match result{
        Ok(item)=>{
            let id=item.skill.id.clone();
            let source=format!("{} · {}",item.source.kind,item.source.location);
            let files=item.files.len();
            let bytes=item.files.iter().map(|f|f.bytes).sum();
            let scripts=item.files.iter().filter(|f|f.script).count();
            match services.eco.update(|s|s.install_skill(item.clone(),false)){
                Ok(())=>{
                    let mode=if services.executor.models.settings.get().map(|p|p.auto_install_skills).unwrap_or(false){"auto"}else{"manual"};
                    let _=services.task6.add_skill_install_log(&id,&source,"pass","AgentShield 通过（脚本未执行）",mode);
                    InstallReport{installed:1,rejected:0,skill_id:Some(id),message:"安装成功；脚本未执行".into(),files,bytes,scripts_quarantined:scripts}
                }
                Err(e)=>{
                    let _=services.task6.add_skill_install_log(&id,&source,"blocked",&e,"manual");
                    if !services.eco.snapshot().map(|s|s.installed_skills.iter().any(|i|i.content_sha256==item.content_sha256)).unwrap_or(true){let _=services.eco.skills.remove_package(&item);}else{let _=services.eco.skills.remove_repo(&item.source);}
                    rejected(e)
                }
            }
        }
        Err(e)=>{
            let id=std::path::Path::new(hint).file_stem().and_then(|v|v.to_str()).unwrap_or(hint);
            let _=services.task6.add_skill_install_log(id,hint,"blocked",&e,"manual");
            rejected(e)
        }
    };
    let _=services.app.emit("ecosystem-updated",());out
}
fn rejected(message:String)->InstallReport{InstallReport{installed:0,rejected:1,skill_id:None,message,files:0,bytes:0,scripts_quarantined:0}}
#[tauri::command]
pub async fn install_skill_path(path:String,services:tauri::State<'_,Services>)->Result<InstallReport,String>{let eco=services.eco.clone();let r=tauri::async_runtime::spawn_blocking(move||eco.skills.import_path(std::path::Path::new(&path),ecosystem::now_ms())).await.map_err(|_|"安装任务失败")?;Ok(report(&services,r,"unknown"))}
#[tauri::command]
pub async fn install_skill_file(filename:String,bytes:Vec<u8>,services:tauri::State<'_,Services>)->Result<InstallReport,String>{let eco=services.eco.clone();let r=tauri::async_runtime::spawn_blocking(move||eco.skills.import_bytes(&filename,&bytes,ecosystem::now_ms())).await.map_err(|_|"安装任务失败")?;Ok(report(&services,r,"unknown"))}
#[derive(serde::Deserialize)]
pub struct SkillUpload{pub path:String,pub bytes:Vec<u8>}
/// Install a skill from a selected folder while preserving its internal structure.
#[tauri::command]
pub async fn install_skill_folder(files:Vec<SkillUpload>,services:tauri::State<'_,Services>)->Result<InstallReport,String>{let eco=services.eco.clone();let pairs:Vec<(String,Vec<u8>)>=files.into_iter().map(|f|(f.path,f.bytes)).collect();let r=tauri::async_runtime::spawn_blocking(move||eco.skills.import_folder(&pairs,ecosystem::now_ms())).await.map_err(|_|"安装任务失败")?;Ok(report(&services,r,"unknown"))}
#[tauri::command]
pub async fn install_skill_git(url:String,subdirectory:String,services:tauri::State<'_,Services>)->Result<InstallReport,String>{let eco=services.eco.clone();let r=tauri::async_runtime::spawn_blocking(move||eco.skills.import_git(&url,&subdirectory,ecosystem::now_ms())).await.map_err(|_|"Git任务失败")?;Ok(report(&services,r,"unknown"))}
#[tauri::command]
pub async fn skill_market_search(query:String,limit:Option<usize>,services:tauri::State<'_,Services>)->Result<core::skill_market::MarketPage,String>{core::skill_market::search_cached(&services.data_dir,&query,limit.unwrap_or(30)).await}
#[tauri::command]
pub async fn skill_market_install(market_id:String,services:tauri::State<'_,Services>)->Result<InstallReport,String>{
    let hint=market_id.clone();
    let package=core::skill_market::download(&market_id).await?;
    let eco=services.eco.clone();
    let r=tauri::async_runtime::spawn_blocking(move||{
        let pairs=package.files.into_iter().collect::<Vec<_>>();
        let item=eco.skills.import_folder(&pairs,ecosystem::now_ms())?;
        let mut item=item;
        item.source.kind="skills.sh".into();
        item.source.location=market_id;
        Ok::<InstalledSkill,String>(item)
    }).await.map_err(|_|"技能市场安装任务失败")?;
    Ok(report(&services,r,&hint))
}
#[tauri::command]
pub async fn update_all_skills(services:tauri::State<'_,Services>)->Result<Vec<UpdateResult>,String>{
    let mut results=Vec::new();
    for old in services.eco.snapshot()?.installed_skills{
        if old.source.kind!="git"{results.push(UpdateResult{skill_id:old.skill.id,status:"skipped".into(),from_revision:old.source.revision,to_revision:None,message:"本地/ZIP来源，需重新导入".into()});continue;}
        let eco=services.eco.clone();let item=old.clone();let next=tauri::async_runtime::spawn_blocking(move||eco.skills.update_git(&item,ecosystem::now_ms())).await.map_err(|_|"更新任务失败")?;
        let mut r=UpdateResult{skill_id:old.skill.id.clone(),status:"failed".into(),from_revision:old.source.revision.clone(),to_revision:None,message:String::new()};
        match next{Ok(item)=>{r.to_revision=Some(item.source.revision.clone());r.status=if old.source.revision==item.source.revision{"current"}else{"updated"}.into();r.message=if r.status=="current"{"已核验远端提交，无更新"}else{"远端新提交已通过安全校验并安装"}.into();if let Err(e)=services.eco.update(|s|{let current=s.snapshot().installed_skills.into_iter().find(|i|i.skill.id==old.skill.id).ok_or("检查期间技能已卸载")?;if current.content_sha256!=old.content_sha256{return Err("检查期间技能已改变".into());}s.install_skill(item.clone(),true)}){r.status="failed".into();r.message=e;let _=services.eco.skills.remove_repo(&item.source);}else{if old.content_sha256!=item.content_sha256{let _=services.eco.skills.remove_package_guarded(&old,false);}else{let _=services.eco.skills.remove_repo(&old.source);}}},Err(e)=>r.message=e}
        results.push(r);
    }let _=services.app.emit("ecosystem-updated",());Ok(results)
}
#[tauri::command]
pub fn uninstall_skill(skill_id:String,force:Option<bool>,services:tauri::State<'_,Services>)->Result<(),String>{
    // 任务24 skills-manager 机制：本地改过的副本先拒绝（不卸载、不删包），
    // 用户明确 force=true 才连同修改一起删除。
    let force=force.unwrap_or(false);
    if !force {
        if let Some(item)=services.eco.snapshot()?.installed_skills.into_iter().find(|i|i.skill.id==skill_id){
            // 用 guarded 的同一判定预检：指纹不一致直接报错且不改任何状态。
            let digest=services.eco.skills.local_digest(&item).unwrap_or_default();
            if !digest.is_empty() && digest!=item.content_sha256 {
                return Err(format!("技能「{}」的本地副本已被修改，拒绝直接删除；确认要连同修改一起删除请再次确认强制卸载",item.skill.name));
            }
        }
    }
    let item=services.eco.update(|s|s.uninstall_skill(&skill_id))?;
    services.eco.skills.remove_package_guarded(&item,force)?;
    let _=services.app.emit("ecosystem-updated",());Ok(())
}
#[tauri::command]
pub fn set_skill_enabled(skill_id:String,agent:Option<String>,enabled:bool,services:tauri::State<'_,Services>)->Result<(),String>{services.eco.update(|s|s.set_skill_enabled(&skill_id,agent.as_deref(),enabled))?;let _=services.app.emit("ecosystem-updated",());Ok(())}
#[tauri::command]
pub fn select_agent_skill(skill_id:String,agent:String,selected:bool,services:tauri::State<'_,Services>)->Result<(),String>{services.eco.update(|s|s.select_agent_skill(&skill_id,&agent,selected))?;let _=services.app.emit("ecosystem-updated",());Ok(())}
#[tauri::command]
pub fn request_skill_script(skill_id:String,script:String,agent:String,services:tauri::State<'_,Services>)->Result<core::skill_store::ScriptRequest,String>{let c=catalog(&services)?;if !c.snapshot().skill_policy.enabled(&skill_id,Some(&agent)){return Err("技能已禁用，不能申请执行".into());}let item=c.snapshot().installed_skills.into_iter().find(|s|s.skill.id==skill_id).ok_or("找不到技能")?;services.eco.skills.request_script(&item,&script,&agent)}
#[tauri::command]
pub fn confirm_skill_script(skill_id:String,token:String,agent:String,confirmed:bool,services:tauri::State<'_,Services>)->Result<String,String>{let c=catalog(&services)?;if !c.snapshot().skill_policy.enabled(&skill_id,Some(&agent)){return Err("技能已禁用，拒绝执行".into());}let item=c.snapshot().installed_skills.into_iter().find(|s|s.skill.id==skill_id).ok_or("找不到技能")?;services.eco.skills.execute_script(&item,&token,&agent,confirmed)}
