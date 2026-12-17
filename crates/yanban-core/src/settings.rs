//! Versioned, non-secret preferences shared by both platform shells.
use serde::{Deserialize, Serialize};
use std::{collections::BTreeMap, fs, path::PathBuf, sync::Mutex};

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct ChannelPreference {
    pub enabled: bool,
    pub executable: String,
    pub endpoint: String,
    pub key_env: String,
}
/// A user-defined provider that reuses the OpenAI-compatible chat discovery and
/// execution seam. Only an endpoint and an environment-variable *name* are kept;
/// the secret itself never enters the config (it is read from the environment).
#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct CustomProvider {
    pub id: String,
    pub name: String,
    /// Channel kind: only "chat" is user-creatable today (OpenAI-compatible).
    pub kind: String,
    pub endpoint: String,
    pub key_env: String,
    /// Icon key shared with the built-in channel palette (star/gateway/cloud/local/…).
    pub icon: String,
}
/// A pinned "favorite" model in the provider picker. Stores only the channel id
/// and model id (never a secret). Favorites are advisory shortcuts: the picker
/// still validates the model against the live catalogue before use.
#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct FavoriteModel {
    pub channel_id: String,
    pub model: String,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(default, deny_unknown_fields)]
pub struct Settings {
    pub schema_version: u32,
    pub revision: u64,
    pub appearance: String,
    pub text_size: String,
    pub send_shortcut: String,
    pub show_quick_actions: bool,
    /// Simplified UI mode: the composer/provider picker hide advanced controls
    /// (reasoning-effort selector, quick actions) and run with sensible defaults.
    pub simple_mode: bool,
    /// User-pinned provider models, shown first in the model picker.
    pub favorite_models: Vec<FavoriteModel>,
    pub timeout_seconds: u64,
    pub default_channel: String,
    pub default_model: String,
    pub default_effort: Option<String>,
    pub channels: BTreeMap<String, ChannelPreference>,
    pub custom_channels: Vec<CustomProvider>,
    /// Closing the main window: "ask" shows the in-app dialog every time,
    /// "tray" hides to the notification area, "close" quits the process.
    /// Persisted here so the choice survives restarts and stays in one store.
    pub close_behavior: String,
}
impl Default for Settings {
    fn default() -> Self { Self { schema_version:1,revision:0,appearance:"light".into(),text_size:"normal".into(),send_shortcut:"enter".into(),show_quick_actions:true,simple_mode:false,favorite_models:Vec::new(),timeout_seconds:120,default_channel:"xingchi".into(),default_model:crate::DEFAULT_MODEL.into(),default_effort:Some(crate::DEFAULT_EFFORT.into()),channels:BTreeMap::new(),custom_channels:Vec::new(),close_behavior:"ask".into() } }
}
impl Settings {
    pub fn validate(&self) -> Result<(),String> {
        if self.schema_version!=1 { return Err("不支持的设置版本，保留原数据".into()); }
        if !["light","dark","system"].contains(&self.appearance.as_str()) || !["normal","large"].contains(&self.text_size.as_str()) || !["enter","ctrl_enter"].contains(&self.send_shortcut.as_str()) {return Err("设置选项无效".into());}
        if !["ask","tray","close"].contains(&self.close_behavior.as_str()) {return Err("关闭按钮行为无效".into());}
        if !(10..=300).contains(&self.timeout_seconds) {return Err("任务超时须在10–300秒之间".into());}
        if self.channels.len()>64 {return Err("通道数量超过上限".into());}
        for (id,c) in &self.channels {
            if id.len()>128 || c.executable.len()>2048 || c.executable.chars().any(char::is_control) {return Err("通道路径无效".into());}
            if !c.endpoint.is_empty(){crate::usage::safe_url(&c.endpoint).map_err(|_|"模型地址无效；禁止内联凭据/查询密钥")?;}
            if !c.key_env.is_empty() && (c.key_env.len()>128 || !c.key_env.chars().all(|x|x.is_ascii_alphanumeric()||x=='_') || c.key_env.starts_with(|x:char|x.is_ascii_digit())) {return Err("只填写凭据环境变量名，不能填写密钥".into());}
        }
        if self.custom_channels.len()>32 {return Err("自定义提供方数量超过上限".into());}
        if self.favorite_models.len()>32 {return Err("模型收藏数量超过上限".into());}
        let mut fav_seen=std::collections::BTreeSet::new();
        for f in &self.favorite_models {
            if f.channel_id.trim().is_empty() || f.channel_id.len()>80 || f.channel_id.chars().any(char::is_control) {return Err("收藏模型的通道标识无效".into());}
            if f.model.trim().is_empty() || f.model.len()>200 || f.model.chars().any(char::is_control) {return Err("收藏模型标识无效".into());}
            if !fav_seen.insert((f.channel_id.clone(), f.model.clone())) {return Err("收藏模型重复".into());}
        }
        let mut seen=std::collections::BTreeSet::new();
        for cp in &self.custom_channels {
            if cp.id.is_empty() || cp.id.len()>64 || !cp.id.chars().all(|x|x.is_ascii_alphanumeric()||x=='-'||x=='_'||x==':') || cp.id.starts_with(|x:char|x.is_ascii_digit()) {return Err("自定义提供方标识无效（仅字母数字-_：，且不以数字开头）".into());}
            if cp.id=="xingchi"||cp.id=="magpie"||cp.id.starts_with("magpie:") {return Err("自定义提供方标识与内置通道冲突".into());}
            if !seen.insert(cp.id.clone()) {return Err("自定义提供方标识重复".into());}
            if cp.name.trim().is_empty() || cp.name.len()>80 || cp.name.chars().any(char::is_control) {return Err("自定义提供方名称无效".into());}
            if cp.kind!="chat" {return Err("自定义提供方目前仅支持 chat（OpenAI 兼容）类型".into());}
            if cp.icon.len()>24 || cp.icon.chars().any(char::is_control) {return Err("自定义提供方图标无效".into());}
            if cp.endpoint.is_empty(){return Err("自定义提供方需填写 API 地址".into());}
            crate::usage::safe_url(&cp.endpoint).map_err(|_|"模型地址无效；禁止内联凭据/查询密钥")?;
            if !cp.key_env.is_empty() && (cp.key_env.len()>128 || !cp.key_env.chars().all(|x|x.is_ascii_alphanumeric()||x=='_') || cp.key_env.starts_with(|x:char|x.is_ascii_digit())) {return Err("只填写凭据环境变量名，不能填写密钥".into());}
        }
        Ok(())
    }
    pub fn portable(&self)->Self {let mut p=self.clone();for c in p.channels.values_mut(){c.executable.clear();c.key_env.clear();c.endpoint.clear();}for cp in p.custom_channels.iter_mut(){cp.endpoint.clear();cp.key_env.clear();}p}
}
pub struct Store { value:Mutex<Settings>, directory:PathBuf }
impl Store {
    pub fn open(directory:PathBuf)->Result<Self,String>{
        fs::create_dir_all(&directory).map_err(|_|"无法创建设置目录")?;
        let path=directory.join("settings-v1.json");
        let recover=directory.join("settings-backup.json");
        let value=if path.exists()||recover.exists(){let b=fs::read(if path.exists(){path}else{recover}).map_err(|_|"无法读取设置")?;if b.len()>128*1024{return Err("设置文件超过上限".into());}let mut v:Settings=serde_json::from_slice(&b).map_err(|_|"设置文件损坏，保留原数据")?;if v.default_channel=="xingchi"&&v.default_model=="gpt-6.1-sol"{v.default_model="gpt-6.3-astra".into();v.default_effort=Some(crate::DEFAULT_EFFORT.into());}else if v.default_channel=="xingchi"&&v.default_model==crate::DEFAULT_MODEL&&v.default_effort.as_deref()==Some("max"){v.default_effort=Some(crate::DEFAULT_EFFORT.into());}v.validate()?;v}else{Settings::default()};
        Ok(Self{value:Mutex::new(value),directory})
    }
    pub fn get(&self)->Result<Settings,String>{Ok(self.value.lock().map_err(|_|"设置锁不可用")?.clone())}
    pub fn save(&self,mut value:Settings)->Result<Settings,String>{
        value.validate()?;let mut guard=self.value.lock().map_err(|_|"设置锁不可用")?;
        if value.revision!=guard.revision{return Err("设置已被另一操作修改，请刷新后重试".into());}value.revision+=1;
        let next=self.directory.join("settings-next.json");let dest=self.directory.join("settings-v1.json");
        fs::write(&next,serde_json::to_vec_pretty(&value).map_err(|_|"设置序列化失败")?).map_err(|_|"写入设置失败")?;
        // Keep a recovery copy on platforms where rename cannot replace a file.
        if dest.exists(){fs::copy(&dest,self.directory.join("settings-backup.json")).map_err(|_|"设置备份失败")?;}
        #[cfg(windows)] { if dest.exists(){fs::remove_file(&dest).map_err(|_|"设置替换失败")?;} }
        fs::rename(&next,&dest).map_err(|_|"设置提交失败")?;*guard=value.clone();Ok(value)
    }
}
#[cfg(test)] mod tests {
    use super::*;
    #[test] fn preferences_reopen_and_revision_conflict(){let d=std::env::temp_dir().join(format!("yanban-settings-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();v.appearance="dark".into();let saved=s.save(v.clone()).unwrap();assert!(s.save(v).is_err());assert_eq!(Store::open(d.clone()).unwrap().get().unwrap(),saved);fs::remove_dir_all(d).unwrap();}
    #[test] fn secrets_and_unbounded_timeout_are_rejected(){let mut v=Settings::default();v.timeout_seconds=301;assert!(v.validate().is_err());v.timeout_seconds=120;v.channels.insert("x".into(),ChannelPreference{endpoint:"https://user:secret@example.org/v1".into(),..Default::default()});assert!(v.validate().is_err());}
    #[test] fn portable_settings_drop_machine_bindings(){let mut v=Settings::default();v.channels.insert("x".into(),ChannelPreference{executable:"C:/cli.exe".into(),key_env:"PRIVATE_KEY".into(),..Default::default()});let p=v.portable();assert!(p.channels["x"].executable.is_empty());assert!(p.channels["x"].key_env.is_empty());}
    #[test] fn default_xingchi_model_migrates_without_touching_custom_choices(){let d=std::env::temp_dir().join(format!("yanban-model-migration-{}",std::process::id()));fs::create_dir_all(&d).unwrap();let mut old=Settings::default();old.default_model="gpt-6.1-sol".into();fs::write(d.join("settings-v1.json"),serde_json::to_vec(&old).unwrap()).unwrap();assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().default_model,crate::DEFAULT_MODEL);let mut custom=old;custom.default_model="gpt-custom".into();fs::write(d.join("settings-v1.json"),serde_json::to_vec(&custom).unwrap()).unwrap();assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().default_model,"gpt-custom");fs::remove_dir_all(d).unwrap();}
    #[test] fn favorites_and_simple_mode_roundtrip_and_validate(){
        // Old JSON without the new fields still loads (defaults fill in).
        let legacy:Settings=serde_json::from_str(r#"{"schema_version":1}"#).unwrap();
        assert!(!legacy.simple_mode);
        assert!(legacy.favorite_models.is_empty());
        // Valid favorites/simple mode persist through save/get.
        let d=std::env::temp_dir().join(format!("yanban-favorites-{}",std::process::id()));let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();
        v.simple_mode=true;v.favorite_models=vec![FavoriteModel{channel_id:"magpie".into(),model:"codearts/deepseek-v4.1-flash-1017".into()}];
        let saved=s.save(v).unwrap();assert!(saved.simple_mode);assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().favorite_models.len(),1);fs::remove_dir_all(d).unwrap();
        // Invalid / duplicate favorites are rejected.
        let mut bad=Settings::default();bad.favorite_models=vec![FavoriteModel{channel_id:"".into(),model:"m".into()}];assert!(bad.validate().is_err());
        let mut dup=Settings::default();let f=FavoriteModel{channel_id:"magpie".into(),model:"m".into()};dup.favorite_models=vec![f.clone(),f];assert!(dup.validate().is_err());
    }
    #[test] fn close_behavior_defaults_and_roundtrips(){
        // Existing settings files (no close_behavior) default to "ask".
        let legacy:Settings=serde_json::from_str(r#"{"schema_version":1}"#).unwrap();
        assert_eq!(legacy.close_behavior,"ask");
        // The three documented values persist across a store reopen.
        for value in ["ask","tray","close"] {
            let d=std::env::temp_dir().join(format!("yanban-close-{}-{}",value,std::process::id()));
            let s=Store::open(d.clone()).unwrap();let mut v=s.get().unwrap();v.close_behavior=value.into();
            let saved=s.save(v).unwrap();assert_eq!(saved.close_behavior,value);
            assert_eq!(Store::open(d.clone()).unwrap().get().unwrap().close_behavior,value);
            fs::remove_dir_all(d).unwrap();
        }
        // Anything else is rejected instead of silently stored.
        let mut bad=Settings::default();bad.close_behavior="minimize".into();assert!(bad.validate().is_err());
    }
}
