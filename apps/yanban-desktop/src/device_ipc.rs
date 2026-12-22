//! Device-connection page commands backed by the SQLite device registry and the
//! real pairing relay/loopback protocol.

use crate::Services;
use serde_json::{json, Value};
use std::sync::Arc;
use tauri::{AppHandle, Emitter};
use yanban_core as core;
use yanban_core::pairing::device::DeviceHost;
use yanban_core::settings::Store;

pub struct DeviceService {
    pub host: Arc<DeviceHost>,
    settings: Arc<Store>,
    app: AppHandle,
    local: Value,
}

fn windows_version() -> String {
    let mut command = std::process::Command::new("cmd");
    command.args(["/C", "ver"]);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000); // CREATE_NO_WINDOW：启动时不弹黑窗
    }
    let output = command.output();
    match output {
        Ok(output) => {
            let text = String::from_utf8_lossy(&output.stdout).trim().to_string();
            if text.is_empty() { "Windows".into() } else { text }
        }
        Err(_) => "Windows".into(),
    }
}

impl DeviceService {
    pub fn new(app: AppHandle, settings: Arc<Store>, host: Arc<DeviceHost>) -> Arc<Self> {
        let hostname = std::env::var("COMPUTERNAME").unwrap_or_else(|_| "本机".into());
        let system = windows_version();
        let local = json!({
            "id": "local-windows",
            "name": hostname,
            "kind": "desktop",
            "kind_label": "本机 Windows",
            "platform": system,
            "arch": std::env::consts::ARCH,
            "version": core::VERSION,
            "local": true,
            "connected": true,
            "paired_at_ms": null,
            "last_seen_ms": core::task6::now_ms(),
            "can_disconnect": false
        });
        Arc::new(Self { host, settings, app, local })
    }

    pub fn sync_enabled(&self) -> Result<bool, String> {
        let enabled = self.settings.get()?.device_remote;
        self.host.set_enabled(enabled);
        Ok(enabled)
    }

    pub fn snapshot(&self) -> Result<Value, String> {
        let enabled = self.settings.get()?.device_remote;
        let now = core::task6::now_ms();
        let devices = self
            .host
            .list()?
            .into_iter()
            .map(|device| {
                let kind_label = match device.kind.as_str() {
                    "phone" => "手机",
                    "tablet" => "平板",
                    "server" => "服务器",
                    "desktop" => "电脑",
                    _ => "其他设备",
                };
                json!({
                    "id": device.id,
                    "name": device.name,
                    "kind": device.kind,
                    "kind_label": kind_label,
                    "platform": device.platform,
                    "paired_at_ms": device.paired_at_ms,
                    "last_seen_ms": device.last_seen_ms,
                    "connected": now.saturating_sub(device.last_seen_ms) <= 90_000,
                    "local": false,
                    "can_disconnect": true
                })
            })
            .collect::<Vec<_>>();
        let status = self.host.status();
        Ok(json!({
            "enabled": enabled,
            "local_port": status["local_port"],
            "pending": status["pending"],
            "local": self.local,
            "devices": devices,
            "remote_plugin": self.settings.get()?.remote_plugin,
            "remote_plugin_version": core::REMOTE_PLUGIN_COMPONENT_VERSION,
            "remote_plugin_component": "研伴 Remote",
            "mobile_available": false,
            "mobile_notice": "手机版即将推出：手机端暂未开放，当前扫码还连不上；服务器设备仍可用配对码连接。"
        }))
    }

    pub fn signature(&self) -> String {
        self.host
            .list()
            .map(|devices| devices.into_iter().map(|device| format!("{}:{}", device.id, device.last_seen_ms)).collect::<Vec<_>>().join(","))
            .unwrap_or_default()
    }

    pub fn emit_changed(&self) {
        let _ = self.app.emit("yanban://device/changed", ());
    }

    pub fn disconnect(&self, id: &str) -> Result<Value, String> {
        if id == "local-windows" {
            return Err("本机设备不能断开".into());
        }
        if !self.host.revoke(id)? {
            return Err("设备不存在或已断开".into());
        }
        let _ = self.app.emit("yanban://device/changed", ());
        self.snapshot()
    }
}

#[tauri::command]
pub fn device_pairing_begin(relay: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let enabled = services.device.sync_enabled()?;
    if !enabled {
        return Err("允许移动设备远程连接已关闭，新设备配对被拒绝。请先在 设置 → 设备连接 中开启。".into());
    }
    services.device.host.invite(relay.as_deref())
}

#[tauri::command]
pub fn device_pairing_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let status = services.device.host.status();
    let enabled = services.device.sync_enabled()?;
    Ok(json!({"enabled": enabled, "local_port": status["local_port"], "pending": status["pending"], "local_ready": status["local_ready"]}))
}

#[tauri::command]
pub fn device_list(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.device.snapshot()
}

#[tauri::command]
pub fn device_disconnect(id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.device.disconnect(&id)
}

pub fn device_host_port() -> u16 {
    std::env::var("YANBAN_DEVICE_PORT")
        .ok()
        .and_then(|value| value.parse::<u16>().ok())
        .filter(|port| *port >= 1024)
        .unwrap_or(3475)
}


