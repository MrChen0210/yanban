//! Shared Tauri adapters. The same commands and permission checks serve the UI and the paired controller.
use super::*;
use serde::de::DeserializeOwned;
use serde_json::{json, Value};
use tauri::{AppHandle, Manager};
use yanban_core::pairing::{control, vault::Vault, Handler, Host, LOCAL_PORT};

struct Pairing(std::sync::OnceLock<Result<Arc<Host>, String>>);
impl Pairing {
    fn host(&self) -> Result<&Arc<Host>, String> {
        self.0
            .get()
            .ok_or("配对服务启动中")?
            .as_ref()
            .map_err(Clone::clone)
    }
}
pub fn setup(app: &AppHandle) {
    app.manage(Pairing(std::sync::OnceLock::new()));
    let app = app.clone();
    tauri::async_runtime::spawn_blocking(move || {
        let controller = app.clone();
        let handler: Handler = Arc::new(move |method, args| {
            let app = controller.clone();
            Box::pin(async move { route(&app, &method, args).await })
        });
        let init = || {
            #[cfg(target_os = "android")]
            let vault: Box<dyn Vault> = Box::new(crate::credentials::PairVault);
            #[cfg(not(target_os = "android"))]
            let vault: Box<dyn Vault> = Box::new(yanban_core::pairing::vault::FileVault(
                updates::data_dir(&app)?.join("pairing-v1/binding.bin"),
            ));
            let port = std::env::var("YANBAN_PAIR_PORT")
                .ok()
                .and_then(|p| p.parse::<u16>().ok())
                .filter(|p| *p >= 1024)
                .unwrap_or(LOCAL_PORT);
            Host::new(vault, port, handler)
        };
        let result = init();
        if let Ok(h) = &result {
            tauri::async_runtime::spawn(h.clone().start());
        }
        let _ = app.state::<Pairing>().0.set(result);
    });
}
#[tauri::command]
pub fn pairing_status(app: AppHandle) -> Result<Value, String> {
    Ok(app.state::<Pairing>().host()?.status())
}
#[tauri::command]
pub fn pairing_begin(app: AppHandle, relay: Option<String>) -> Result<Value, String> {
    app.state::<Pairing>().host()?.invite(relay.as_deref())
}
#[tauri::command]
pub async fn pairing_clear(app: AppHandle, unbind: bool) -> Result<(), String> {
    let host = app.state::<Pairing>().host()?.clone();
    tauri::async_runtime::spawn_blocking(move || host.clear(unbind))
        .await
        .map_err(|_| "无法撤销配对")?
}
async fn route(app: &AppHandle, method: &str, args: Value) -> Result<Value, String> {
    let s = app.state::<Services>();
    match method {
        "status" => Ok(
            json!({"protocol":"yanban-pair/1","version":core::VERSION,"platform":std::env::consts::OS,"max_concurrent":core::MAX_CONCURRENT_TASKS,"window_readable":app.get_webview_window("main").is_some(),"access":"application"}),
        ),
        "list_windows" => {
            let snap = s.session.snapshot()?;
            Ok(
                json!({"tasks":snap.tasks,"projects":snap.recent,"counts":snap.counts,"current_task_id":snap.current_task_id,"max_concurrent":snap.max_concurrent}),
            )
        }
        "new_window" | "send_instruction" => {
            let r = control::submit(
                &s.session,
                &s.eco,
                &s.executor.models,
                method == "new_window",
                args,
            )?;
            let _ = app.emit("task-updated", ());
            Ok(r)
        }
        "read_result" | "wait_complete" => {
            control::read(&s.session, &args, method == "wait_complete").await
        }
        "list_actions" => actions(app, None, json!({})).await,
        "action" => {
            let name = args["action"].as_str().ok_or("需要操作名")?;
            let value = args["params"].clone();
            if !value.is_object() {
                return Err("params 须为对象".into());
            }
            let result = actions(app, Some(name), value).await?;
            let _ = app.emit("paired-action", name);
            Ok(result)
        }
        _ => Err("未知配对操作".into()),
    }
}
fn field<T: DeserializeOwned>(value: &Value, key: &str) -> Result<T, String> {
    serde_json::from_value(value[key].clone()).map_err(|_| format!("请检查 {key} 参数"))
}
fn encode<T: Serialize>(value: T) -> Result<Value, String> {
    serde_json::to_value(value).map_err(|_| "无法编码操作结果".into())
}
async fn actions(app: &AppHandle, name: Option<&str>, p: Value) -> Result<Value, String> {
    use super::{
        generation_ipc::*, models_ipc::*, productivity_ipc::*, usage_ipc::*, workbench_ipc::*,
    };
    let s = app.state::<Services>();
    macro_rules! get {
        ($id:ident) => {
            field(&p, stringify!($id))?
        };
    }
    // A single explicit registry supplies both discovery and dispatch. No arbitrary IPC or JS execution.
    macro_rules! registry {($($action:ident($($arg:ident),*) => $body:expr),* $(,)?)=>{{
        match name {
            None=>Ok(json!({"actions":[$(json!({"action":stringify!($action),"params":[$(stringify!($arg)),*]})),*],
                "workbench":["search","branch","auto_name","star","sop_team","template_save","template_render","preview","stage","hunk","apply","rollback","plan_create","plan_save_dag","plan_start","plan_pause","plan_approve","plan_replan","knowledge_chunks","knowledge_search","research","translate_prompt","image_generate","estimate","options","terminal","session_export","config_export","config_import","backup","restore_stage","diagnostics"],
                "platform":["voice","autostart","shortcut","notification"]})),
            $(Some(stringify!($action))=>encode($body),)*
            _=>Err("未开放的操作，请先查看 list_actions".into())
        }
    }}}
    registry! {
        session_state()=>session_state(s)?,new_task()=>new_task(s)?,select_task(task_id)=>select_task(get!(task_id),s)?,
        recent_action(action)=>recent_action(get!(action),s)?,pause_task(task_id)=>pause_task(get!(task_id),s)?,resume_task(task_id)=>resume_task(get!(task_id),s)?,cancel_task(task_id)=>cancel_task(get!(task_id),s)?,
        stop_generation(task_id)=>stop_generation(get!(task_id),s)?,compress_context(task_id)=>compress_context(get!(task_id),s)?,
        retry_generation(task_id,channel_id,model)=>{let channel:Option<String>=get!(channel_id);let effort=channel.as_deref().map(control::effort);retry_generation(get!(task_id),channel,get!(model),effort,s)?},
        switch_task_model(task_id,channel_id,model)=>{let channel:String=get!(channel_id);let effort=control::effort(&channel);switch_task_model(get!(task_id),channel,get!(model),Some(effort),s)?},
        dispatch_subtask(parent_task_id,prompt,channel_id,model,expert_id,skill_ids,connector_ids,library_item_ids)=>{let channel:String=get!(channel_id);let effort=control::effort(&channel);dispatch_subtask(get!(parent_task_id),get!(prompt),Some(channel),get!(model),Some(effort),get!(expert_id),get!(skill_ids),get!(connector_ids),get!(library_item_ids),s)?},
        verdict(task_id,passed,reason)=>{let reason:String=get!(reason);if reason.trim().is_empty()||reason.chars().count()>2000{return Err("请填写验收理由".into())}s.session.set_verdict(get!(task_id),get!(passed),&reason,"paired-assistant")?},
        rename_task(task_id,title)=>rename_task(get!(task_id),get!(title),s)?,pin_task(task_id,pinned)=>pin_task(get!(task_id),get!(pinned),s)?,archive_task(task_id,archived)=>archive_task(get!(task_id),get!(archived),s)?,delete_task(task_id)=>delete_task(get!(task_id),s)?,rollback_task(task_id,message_index)=>rollback_task(get!(task_id),get!(message_index),s)?,
        preferences()=>preferences(s)?.portable(),
        set_preference(key,value)=>{let key:String=get!(key);let mut prefs=preferences(s.clone())?;match key.as_str(){
            "appearance"=>prefs.appearance=get!(value),"text_size"=>prefs.text_size=get!(value),"send_shortcut"=>prefs.send_shortcut=get!(value),"timeout_seconds"=>prefs.timeout_seconds=get!(value),"show_quick_actions"=>prefs.show_quick_actions=get!(value),_=>return Err("未知偏好".into())}
            prefs.validate()?;let theme=match prefs.appearance.as_str(){"dark"=>Some(tauri::Theme::Dark),"light"=>Some(tauri::Theme::Light),_=>None};app.get_webview_window("main").ok_or("主窗口不可用")?.set_theme(theme).map_err(|_|"设置外观失败")?;s.executor.models.settings.save(prefs)?.portable()},
        set_channel_enabled(channel_id,enabled)=>{let id:String=get!(channel_id);let mut prefs=preferences(s.clone())?;
            if !s.executor.models.snapshot()?.channels.iter().any(|c|c.id==id){return Err("未知模型通道".into())}
            prefs.channels.entry(id).or_default().enabled=get!(enabled);s.executor.models.settings.save(prefs)?;discover_models(s).await?},
        set_default_model(channel_id,model)=>{let c:String=get!(channel_id);let m:String=get!(model);let e=control::effort(&c);s.executor.models.validate(&c,&m,Some(&e))?;let mut v=preferences(s.clone())?;v.default_channel=c;v.default_model=m;v.default_effort=Some(e);s.executor.models.settings.save(v)?.portable()},
        model_registry()=>model_registry(s)?,discover_models()=>discover_models(s).await?,
        test_model_connection(channel_id,model)=>{let c:String=get!(channel_id);let e=control::effort(&c);test_model_connection(c,get!(model),Some(e),s)?},
        magpie_state()=>magpie_state(s)?,import_magpie(config_json)=>import_magpie(get!(config_json),s).await?,verify_magpie()=>verify_magpie(s).await?,
        usage_snapshot()=>usage_snapshot(s)?,refresh_usage()=>refresh_usage(s).await?,
        ecosystem()=>s.eco.snapshot()?,set_ecosystem_selection(expert_id,skill_ids,connector_ids)=>set_ecosystem_selection(get!(expert_id),get!(skill_ids),get!(connector_ids),s)?,
        skill_library()=>skill_library(s)?,set_skill_enabled(skill_id,agent,enabled)=>set_skill_enabled(get!(skill_id),get!(agent),get!(enabled),s)?,select_agent_skill(skill_id,agent,selected)=>select_agent_skill(get!(skill_id),get!(agent),get!(selected),s)?,
        install_skill_file(filename,bytes)=>install_skill_file(get!(filename),get!(bytes),s).await?,install_skill_git(url,subdirectory)=>install_skill_git(get!(url),get!(subdirectory),s).await?,install_skill_path(path)=>install_skill_path(get!(path),s).await?,update_all_skills()=>update_all_skills(s).await?,uninstall_skill(skill_id)=>uninstall_skill(get!(skill_id),s)?,
        query_experts(query)=>query_experts(get!(query),s)?,expert_detail(expert_id)=>expert_detail(get!(expert_id),s)?,expert_sample()=>experts_ipc::expert_sample(),summon_expert(expert_id)=>summon_expert(get!(expert_id),s)?,select_expert(expert_id)=>select_expert(get!(expert_id),s)?,
        scan_local_experts(root)=>experts_ipc::scan_local_experts(get!(root),s).await?,preview_local_expert(directory,persona)=>experts_ipc::preview_local_expert(get!(directory),get!(persona),s).await?,import_local_expert(directory,persona,sha256,previous)=>experts_ipc::import_local_expert(get!(directory),get!(persona),get!(sha256),get!(previous),s).await?,
        import_expert(filename,bytes)=>import_expert(get!(filename),get!(bytes),s)?,import_expert_path(path)=>import_expert_path(get!(path),s)?,save_expert(expert)=>save_expert(get!(expert),s)?,delete_expert(expert_id)=>delete_expert(get!(expert_id),s)?,export_expert(expert_id)=>export_expert(get!(expert_id),s)?,export_expert_file(expert_id,path)=>export_expert_file(get!(expert_id),get!(path),s)?,save_expert_team(team)=>save_expert_team(get!(team),s)?,delete_expert_team(team_id)=>delete_expert_team(get!(team_id),s)?,start_expert_team(team,goal)=>start_expert_team(get!(team),get!(goal),s)?,
        connector_directory()=>connector_directory(s)?,save_connector(config)=>save_connector(get!(config),s).await?,connect_connector(connector_id)=>connect_connector(get!(connector_id),s).await?,disconnect_connector(connector_id)=>disconnect_connector(get!(connector_id),s).await?,delete_connector(connector_id)=>delete_connector(get!(connector_id),s).await?,
        set_connector_policy(scope,key,connector_id,tool,enabled)=>set_connector_policy(get!(scope),get!(key),get!(connector_id),get!(tool),get!(enabled),s)?,call_connector_tool(connector_id,tool,args)=>call_connector_tool(get!(connector_id),get!(tool),get!(args),None,s).await?,
        probe_filesystem(path)=>probe_filesystem(get!(path),s)?,list_library(query)=>list_library(get!(query),s)?,search_library_hits(query,limit)=>{let limit:Option<usize>=get!(limit);search_library_hits(get!(query),limit,s)?},import_library_item(name,text,path,project_id)=>{let path:Option<String>=get!(path);let project_id:Option<String>=get!(project_id);import_library_item(get!(name),get!(text),path,project_id,s)?},delete_library_item(item_id)=>delete_library_item(get!(item_id),s)?,
        list_scheduled_tasks()=>list_scheduled_tasks(s)?,add_scheduled_task(prompt,timezone,run_at_ms,selection,library_item_ids)=>add_scheduled_task(get!(prompt),get!(timezone),get!(run_at_ms),get!(selection),get!(library_item_ids),s)?,set_scheduled_task_enabled(schedule_id,enabled)=>set_scheduled_task_enabled(get!(schedule_id),get!(enabled),s)?,delete_scheduled_task(schedule_id)=>delete_scheduled_task(get!(schedule_id),s)?,
        p1_state()=>p1_state(s)?,p1_action(action,value)=>p1_action(get!(action),get!(value),s).await?,p1_platform(action,enabled)=>p1_platform(get!(action),get!(enabled),s).await?,
        read_document(name,base64)=>read_document(get!(name),get!(base64)).await?,generate_document(format,draft)=>generate_document(get!(format),get!(draft)).await?,edit_document(name,base64,from,to)=>edit_document(get!(name),get!(base64),get!(from),get!(to)).await?,analyze_data(rows,x,y,kind,header)=>analyze_data(get!(rows),get!(x),get!(y),get!(kind),get!(header))?,
        search_references(query,kind)=>search_references(get!(query),get!(kind)).await?,fetch_source(url)=>fetch_source(get!(url)).await?,saved_references()=>saved_references(s)?,save_references(value)=>save_references(get!(value),s)?,export_bibtex(value)=>export_bibtex(get!(value)),citation_target(value,index)=>citation_target(get!(value),get!(index))?,provider_presets()=>provider_presets(),verify_provider_model(id,model)=>verify_provider_model(get!(id),get!(model),s).await?,prepare_image(name,base64)=>prepare_image(get!(name),get!(base64))?,save_generated_file(name,base64)=>save_generated_file(get!(name),get!(base64),s)?,open_source_url(url)=>open_source_url(get!(url)).await?,
        update_status()=>update_status(app.state()),check_update()=>check_update(app.clone(),app.state()).await?,download_update()=>download_update(app.clone(),app.state()).await?,install_update()=>install_update(app.clone(),app.state()).await?,
    }
}
