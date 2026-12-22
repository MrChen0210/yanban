//! B42 设置页只读说明与 redaction_log 查询。界面没有关闭入口。
use crate::Services;
use yanban_core::redaction::{RedactionInfo, RedactionLogEntry};

#[tauri::command]
pub fn redaction_info(services: tauri::State<'_, Services>) -> RedactionInfo {
    services.executor.models.redaction.info()
}

#[tauri::command]
pub fn redaction_log_list(
    limit: Option<usize>,
    services: tauri::State<'_, Services>,
) -> Result<Vec<RedactionLogEntry>, String> {
    services
        .executor
        .models
        .redaction
        .list(limit.unwrap_or(50).clamp(1, 500))
}

/// 仅验收环境启用的故障注入口；正常启动不暴露（环境变量未开启时直接拒绝）。
#[tauri::command]
pub fn redaction_fault_test(
    enabled: bool,
    services: tauri::State<'_, Services>,
) -> Result<bool, String> {
    if std::env::var("YANBAN_REDACTION_FAULT_TEST").as_deref() != Ok("1") {
        return Err("未启用脱敏故障注入".into());
    }
    services
        .executor
        .models
        .redaction
        .set_fault_for_test(enabled);
    Ok(enabled)
}
