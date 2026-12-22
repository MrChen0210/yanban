//! Android credential adapter. Only ciphertext is stored by the Keystore plugin.
use serde::{Deserialize, Serialize};
use std::sync::{Mutex, OnceLock};

#[derive(Clone, Default, Deserialize, Serialize)]
pub struct XingchiAuth {
    pub base_url: String,
    pub token: String,
    pub actor_header: Option<String>,
    pub model: String,
}

#[derive(Clone, Default, Deserialize, Serialize)]
struct Vault {
    #[serde(default)] connectors: std::collections::BTreeMap<String,String>,
    xingchi: Option<XingchiAuth>,
    magpie_key: Option<String>,
}
static VAULT: Mutex<Option<Vault>> = Mutex::new(None);
#[cfg(target_os = "android")]
static NATIVE: OnceLock<tauri::plugin::PluginHandle<tauri::Wry>> = OnceLock::new();

pub fn plugin() -> tauri::plugin::TauriPlugin<tauri::Wry> {
    tauri::plugin::Builder::new("yanban-vault")
        .setup(|_app, _api| {
            #[cfg(target_os = "android")]
            NATIVE.set(_api.register_android_plugin("cn.yanban.app", "VaultPlugin")?)
                .map_err(|_| std::io::Error::other("凭据存储重复初始化"))?;
            Ok(())
        }).build()
}

#[cfg(target_os="android")]
pub struct PairVault;
#[cfg(target_os="android")]
impl yanban_core::pairing::vault::Vault for PairVault {
    fn read(&self) -> Result<Option<Vec<u8>>, String> {
        let response: NativeRead = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin("readPairing", serde_json::json!({})).map_err(|_|"无法解锁配对记录")?;
        Ok((!response.data.is_empty()).then(||response.data.into_bytes()))
    }
    fn write(&self, bytes: &[u8]) -> Result<(), String> {
        let _: serde_json::Value = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin("writePairing", serde_json::json!({"data":std::str::from_utf8(bytes).map_err(|_|"配对记录无效")?}))
            .map_err(|_|"无法保存配对记录")?;
        Ok(())
    }
}
#[cfg(target_os="android")]
pub struct AssistantVault;
#[cfg(target_os="android")]
impl yanban_core::pairing::vault::Vault for AssistantVault {
    fn read(&self) -> Result<Option<Vec<u8>>, String> {
        let response: NativeRead = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin("readAssistant", serde_json::json!({})).map_err(|_|"无法解锁助理配置")?;
        Ok((!response.data.is_empty()).then(||response.data.into_bytes()))
    }
    fn write(&self, bytes: &[u8]) -> Result<(), String> {
        let _: serde_json::Value = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin("writeAssistant", serde_json::json!({"data":std::str::from_utf8(bytes).map_err(|_|"助理配置无效")?}))
            .map_err(|_|"无法保存助理配置")?;
        Ok(())
    }
}
#[derive(Deserialize)]
struct NativeRead { data: String }

pub async fn restore() -> Result<(), String> {
    #[cfg(target_os = "android")]
    {
        let response: NativeRead = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin_async("read", serde_json::json!({})).await
            .map_err(|_| "无法解锁系统凭据存储".to_string())?;
        let vault: Vault = if response.data.is_empty() { Vault::default() } else {
            serde_json::from_str(&response.data).map_err(|_| "凭据格式无效，请重新配置")?
        };
        if let Some(key) = &vault.magpie_key { std::env::set_var("YANBAN_MOBILE_MAGPIE_KEY", key); }
        for (id,key) in &vault.connectors {std::env::set_var(format!("YANBAN_CONNECTOR_{}",id.replace('-',"_").to_uppercase()),key);}
        for (id,key) in &vault.connectors {if let Some(id)=id.strip_prefix("provider-"){if let Ok(env)=yanban_core::provider_presets::secret_env(id){std::env::set_var(env,key);}}}
        *VAULT.lock().map_err(|_| "凭据状态不可用")? = Some(vault);
    }
    Ok(())
}

pub async fn open_source_url(url:&str)->Result<(),String>{
 #[cfg(target_os="android")]{let _:serde_json::Value=NATIVE.get().ok_or("原文打开插件未就绪")?.run_mobile_plugin_async("openUrl",serde_json::json!({"url":url})).await.map_err(|_|"系统浏览器无法打开原文")?;Ok(())}
 #[cfg(not(target_os="android"))]{let _=url;Err("仅Android使用此适配".into())}
}

pub fn xingchi() -> Result<XingchiAuth, String> {
    VAULT.lock().map_err(|_| "凭据状态不可用")?.as_ref()
        .and_then(|v| v.xingchi.clone()).filter(|c| !c.token.is_empty())
        .ok_or("星驰未配置，请在设置中添加本设备的 API 密钥".into())
}
pub async fn save_connector(id:&str,secret:&str)->Result<(),String>{
 if !yanban_core::connectors::valid_id(id)||secret.is_empty()||secret.len()>16384||secret.contains(['\r','\n']){return Err("凭据格式无效".into());}
 #[cfg(target_os="android")] {let mut next=VAULT.lock().map_err(|_|"凭据锁")?.clone().unwrap_or_default();next.connectors.insert(id.into(),secret.into());let _:serde_json::Value=NATIVE.get().ok_or("系统凭据存储未就绪")?.run_mobile_plugin_async("write",serde_json::json!({"data":serde_json::to_string(&next).map_err(|_|"凭据编码失败")?})).await.map_err(|_|"系统凭据保存失败")?;std::env::set_var(format!("YANBAN_CONNECTOR_{}",id.replace('-',"_").to_uppercase()),secret);*VAULT.lock().map_err(|_|"凭据锁")?=Some(next);Ok(())}
 #[cfg(not(target_os="android"))] Err("仅支持Android系统凭据库".into())
}
pub async fn delete_connector(id:&str)->Result<(),String>{
 if !yanban_core::connectors::valid_id(id){return Err("连接器ID无效".into());}
 #[cfg(target_os="android")] {
  let mut next=VAULT.lock().map_err(|_|"凭据锁")?.clone().unwrap_or_default();next.connectors.remove(id);
  let _:serde_json::Value=NATIVE.get().ok_or("系统凭据存储未就绪")?.run_mobile_plugin_async("write",serde_json::json!({"data":serde_json::to_string(&next).map_err(|_|"凭据编码失败")?})).await.map_err(|_|"系统凭据删除失败")?;
  std::env::remove_var(format!("YANBAN_CONNECTOR_{}",id.replace('-',"_").to_uppercase()));*VAULT.lock().map_err(|_|"凭据锁")?=Some(next);
 }Ok(())
}

pub async fn save(channel: String, base_url: String, model: String, token: String, actor: String) -> Result<(), String> {
    if token.len() > 16384 || token.contains(['\r', '\n']) || actor.contains(['\r', '\n']) {
        return Err("凭据格式不符合要求".into());
    }
    let mut next = VAULT.lock().map_err(|_| "凭据状态不可用")?.clone().unwrap_or_default();
    match channel.as_str() {
        "xingchi" => {
            yanban_core::magpie::validate_base_url(&base_url)?;
            if model.trim().is_empty() || model.len() > 160 { return Err("请填写有效的模型 ID".into()); }
            let old = next.xingchi.as_ref();
            let token = if token.is_empty() { old.map(|c| c.token.clone()).unwrap_or_default() } else { token };
            if token.is_empty() { return Err("星驰未配置：请填写 API 密钥".into()); }
            next.xingchi = Some(XingchiAuth { base_url: base_url.trim_end_matches('/').into(), model, token, actor_header: (!actor.is_empty()).then_some(actor).or_else(|| old.and_then(|c| c.actor_header.clone())) });
        }
        "magpie" => { next.magpie_key = (!token.is_empty()).then_some(token); }
        _ => return Err("未知通道".into()),
    }
    #[cfg(target_os = "android")]
    {
        let _: serde_json::Value = NATIVE.get().ok_or("系统凭据存储未就绪")?
            .run_mobile_plugin_async("write", serde_json::json!({"data":serde_json::to_string(&next).map_err(|_| "无法编码凭据")?})).await
            .map_err(|_| "系统凭据保存失败".to_string())?;
    }
    #[cfg(not(target_os = "android"))]
    return Err("本入口只在 Android 系统安全存储中保存凭据".into());
    #[cfg(target_os = "android")]
    {
        if let Some(key) = &next.magpie_key { std::env::set_var("YANBAN_MOBILE_MAGPIE_KEY", key); }
        else { std::env::remove_var("YANBAN_MOBILE_MAGPIE_KEY"); }
        *VAULT.lock().map_err(|_| "凭据状态不可用")? = Some(next);
        Ok(())
    }
}
