//! Thin platform adapters. Parsing, generation, statistics and citations live in Rust core.
use crate::Services;use yanban_core::{documents as doc,research,rules};use serde::Serialize;
#[derive(Serialize)]pub struct Artifact{pub name:String,pub base64:String,pub sha256:String,pub document:doc::Document}
#[tauri::command]pub async fn read_document(name:String,base64:String)->Result<doc::Document,String>{tauri::async_runtime::spawn_blocking(move||doc::read(&name,&doc::decode(&base64)?)).await.map_err(|_|"文档读取中断")?}
#[tauri::command]pub async fn generate_document(format:String,draft:doc::Draft)->Result<Artifact,String>{tauri::async_runtime::spawn_blocking(move||{let bytes=doc::generate(&format,&draft)?;let name=format!("研伴文档.{format}");Ok(Artifact{name:name.clone(),sha256:yanban_core::skills::hash(&bytes),base64:doc::encode(&bytes),document:doc::read(&name,&bytes)?})}).await.map_err(|_|"生成文档中断")?}
#[tauri::command]pub async fn edit_document(name:String,base64:String,from:String,to:String)->Result<Artifact,String>{tauri::async_runtime::spawn_blocking(move||{let bytes=doc::replace(&name,&doc::decode(&base64)?,&from,&to)?;Ok(Artifact{name:name.clone(),sha256:yanban_core::skills::hash(&bytes),base64:doc::encode(&bytes),document:doc::read(&name,&bytes)?})}).await.map_err(|_|"编辑文档中断")?}
#[tauri::command]pub fn analyze_data(rows:Vec<Vec<String>>,x:usize,y:usize,kind:String,header:bool)->Result<serde_json::Value,String>{if rows.iter().map(Vec::len).sum::<usize>()>100000{return Err("表格超过100000单元格".into());}let svg=yanban_core::analysis::chart(&rows,x,y,&kind,header)?;Ok(serde_json::json!({"stats":yanban_core::analysis::stats(&rows,y,header),"svg":svg}))}
#[tauri::command]pub fn load_agents_rules(project:String,directory:String)->Result<rules::Rules,String>{let global=std::env::var_os("YANBAN_GLOBAL_AGENTS").map(std::path::PathBuf::from).or_else(||std::env::var_os(if cfg!(windows){"USERPROFILE"}else{"HOME"}).map(|p|std::path::PathBuf::from(p).join(".codex/AGENTS.md")));rules::load(global.as_deref(),std::path::Path::new(&project),std::path::Path::new(&directory))}
#[tauri::command]pub async fn search_references(query:String,kind:String)->Result<Vec<research::Citation>,String>{research::search(&query,&kind).await}
#[tauri::command]pub async fn fetch_source(url:String)->Result<research::Citation,String>{research::source(&url).await}
fn refs_file(s:&Services)->Result<std::path::PathBuf,String>{Ok(crate::updates::data_dir(&s.app)?.join("references-v1.json"))}
#[tauri::command]pub fn saved_references(s:tauri::State<'_,Services>)->Result<Vec<research::Citation>,String>{let f=refs_file(&s)?;if !f.exists(){return Ok(vec![]);}let b=std::fs::read(f).map_err(|_|"引用库不可读")?;if b.len()>8*1024*1024{return Err("引用库超过8MiB".into());}serde_json::from_slice(&b).map_err(|_|"引用库损坏，原文件保留".into())}
#[tauri::command]pub fn save_references(value:Vec<research::Citation>,s:tauri::State<'_,Services>)->Result<(),String>{if value.len()>500{return Err("引用库最多500条".into());}for r in &value{research::safe_url(&r.url)?;}let b=serde_json::to_vec_pretty(&value).map_err(|_|"引用编码失败")?;if b.len()>8*1024*1024{return Err("引用库超过8MiB".into());}let f=refs_file(&s)?;let temp=f.with_extension("next");std::fs::write(&temp,b).map_err(|_|"引用写入失败")?;if f.exists(){std::fs::copy(&f,f.with_extension("backup")).map_err(|_|"引用备份失败")?;std::fs::remove_file(&f).map_err(|_|"引用替换失败")?;}std::fs::rename(temp,f).map_err(|_|"引用提交失败".into())}
#[tauri::command]pub fn export_bibtex(value:Vec<research::Citation>)->String{research::bibtex(&value)}
#[tauri::command]pub fn citation_target(value:research::Citation,index:usize)->Result<String,String>{research::paragraph_url(&value,index)}
#[tauri::command]pub fn provider_presets()->Vec<yanban_core::provider_presets::Preset>{yanban_core::provider_presets::presets()}
#[tauri::command]pub async fn verify_provider_model(id:String,model:String,s:tauri::State<'_,Services>)->Result<(),String>{s.executor.models.verify_configured_model(&id,&model,crate::models_ipc::context(&s)).await}
#[tauri::command]pub async fn configure_provider(id:String,secret:String,s:tauri::State<'_,Services>)->Result<String,String>{
 let preset=yanban_core::provider_presets::get(&id)?;if secret.is_empty()||secret.len()>16384||secret.contains(['\r','\n']){return Err("请输入有效API密钥".into());}
 let env=yanban_core::provider_presets::secret_env(&id)?;
 #[cfg(target_os="android")]crate::credentials::save_connector(&format!("provider-{id}"),&secret).await?;
 #[cfg(not(target_os="android"))]s.eco.connectors.save_secret(&format!("provider-{id}"),&secret)?;
 std::env::set_var(&env,secret);
 let mut p=s.executor.models.settings.get()?;p.channels.insert(id.clone(),yanban_core::settings::ChannelPreference{enabled:true,executable:String::new(),endpoint:preset.endpoint,key_env:env});s.executor.models.settings.save(p)?;Ok(format!("{}密钥已存入本设备安全存储；请探测真实目录。",preset.name))
}
pub fn restore_provider_keys(eco:&crate::ecosystem::DesktopEcosystem,models:&yanban_core::model_registry::Hub){for p in yanban_core::provider_presets::presets(){let id=format!("provider-{}",p.id);let r=if cfg!(target_os="android"){format!("env:YANBAN_CONNECTOR_{}",id.replace('-',"_").to_uppercase())}else{format!("vault:{id}")};if let Ok(key)=eco.connectors.resolve(&r){if let Ok(env)=yanban_core::provider_presets::secret_env(&p.id){std::env::set_var(env,key);}}}if let Ok(prefs)=models.settings.get(){for cp in prefs.custom_channels{if cp.key_env.is_empty(){continue;}if let Ok(key)=eco.connectors.resolve(&format!("custom-provider-{}-key",cp.id)){if !key.is_empty(){std::env::set_var(&cp.key_env,key);}}}}}

#[tauri::command]pub fn prepare_image(name:String,base64:String)->Result<String,String>{yanban_core::vision::image_data(&name,&doc::decode(&base64)?)}
#[tauri::command]pub fn save_generated_file(name:String,base64:String,s:tauri::State<'_,Services>)->Result<String,String>{
 if name.is_empty()||name.len()>180||name.contains(['/', '\\',':'])||name.chars().any(char::is_control){return Err("导出文件名无效".into());}
 let b=doc::decode(&base64)?;let root=crate::updates::data_dir(&s.app)?.join("exports");std::fs::create_dir_all(&root).map_err(|_|"导出目录不可写")?;let dest=root.join(format!("{}-{}",yanban_core::model_registry::now(),name));let mut f=std::fs::OpenOptions::new().write(true).create_new(true).open(&dest).map_err(|_|"创建导出文件失败")?;use std::io::Write;f.write_all(&b).map_err(|_|"保存文件失败")?;Ok(dest.to_string_lossy().into())
}
#[tauri::command]pub async fn open_source_url(url:String)->Result<(),String>{
 let u=research::safe_url(&url)?;let _=u;
 #[cfg(windows)]{use std::os::windows::ffi::OsStrExt;#[link(name="shell32")]unsafe extern "system"{fn ShellExecuteW(h:isize,op:*const u16,file:*const u16,args:*const u16,dir:*const u16,show:i32)->isize;}let op=std::ffi::OsStr::new("open").encode_wide().chain(Some(0)).collect::<Vec<_>>();let file=std::ffi::OsStr::new(&url).encode_wide().chain(Some(0)).collect::<Vec<_>>();if unsafe{ShellExecuteW(0,op.as_ptr(),file.as_ptr(),std::ptr::null(),std::ptr::null(),1)}<=32{return Err("系统浏览器未能打开原文".into());}return Ok(());}
 #[cfg(target_os="android")]{return crate::credentials::open_source_url(&url).await;}
 #[cfg(not(any(windows,target_os="android")))]Err("此平台尚未适配系统浏览器".into())
}
