//! Tauri glue only; discovery, preferences and CLI execution are shared Rust.
use crate::Services;
use yanban_core::{model_registry::{Snapshot,DiscoveryContext},settings::Settings};
pub fn context(s:&Services)->DiscoveryContext{let mut c=crate::agents::registry_context();c.magpie=s.magpie.config().ok().flatten();c}
#[tauri::command]
pub fn model_registry(s:tauri::State<'_,Services>)->Result<Snapshot,String>{s.executor.models.snapshot()}
#[tauri::command]
pub async fn discover_models(s:tauri::State<'_,Services>)->Result<Snapshot,String>{s.executor.models.discover(context(&s)).await}
#[tauri::command]
pub fn preferences(s:tauri::State<'_,Services>)->Result<Settings,String>{s.executor.models.settings.get()}
#[tauri::command]
pub fn save_preferences(value:Settings,s:tauri::State<'_,Services>,window:tauri::Window)->Result<Settings,String>{
    value.validate()?;
    let theme=match value.appearance.as_str(){"dark"=>Some(tauri::Theme::Dark),"light"=>Some(tauri::Theme::Light),_=>None};
    window.set_theme(theme).map_err(|_|"设置窗口外观失败")?;
    s.executor.models.settings.save(value)
}
#[tauri::command]
pub fn test_model_connection(channel_id:String,model:String,reasoning_effort:Option<String>,s:tauri::State<'_,Services>)->Result<crate::session::Snapshot,String>{
    s.executor.models.validate(&channel_id,&model,reasoning_effort.as_deref())?;
    s.session.submit_configured(crate::session::SubmitRequest{text:"请只回复：测试成功".into(),attachments:vec![],selection:Default::default(),library_item_ids:vec![],channel_id,model,extra_context:String::new(),start_new:true,background:false,schedule_id:None,task_id:None},reasoning_effort)
}
