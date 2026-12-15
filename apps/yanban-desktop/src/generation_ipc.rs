//! Identical generation controls on Windows and Android.
use super::*;
#[tauri::command]
pub fn stop_generation(task_id:u64,services:tauri::State<'_,Services>)->Result<Snapshot,String>{
    services.executor.signal_stop(task_id);let result=services.session.pause(task_id)?;
    services.eco.connectors.revoke_task(&task_id.to_string());let _=services.app.emit("task-updated",());Ok(result)
}
#[tauri::command]
pub fn retry_generation(task_id:u64,channel_id:Option<String>,model:Option<String>,reasoning_effort:Option<String>,services:tauri::State<'_,Services>)->Result<Snapshot,String>{
    let choice=if let Some(channel)=channel_id{let(channel,model)=resolve_channel(&services,&channel,model,reasoning_effort.clone())?;let effort=reasoning_effort.or_else(||(channel=="xingchi").then(||"max".into()));Some((channel,model,effort))}else{None};
    let result=services.session.retry_generation(task_id,choice)?;let _=services.app.emit("task-updated",());Ok(result)
}
#[tauri::command]
pub fn compress_context(task_id:u64,services:tauri::State<'_,Services>)->Result<Snapshot,String>{services.session.compress_context(task_id)}
