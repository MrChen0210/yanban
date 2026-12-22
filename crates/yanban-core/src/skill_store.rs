//! Bounded, cross-platform imports. Git objects are read without checkout filters or hooks.
//! 任务24 上游机制吸收：xingkongliang/skills-manager（MIT）「同步卸载拒绝删除
//! 本地改过的技能副本，除非明确要求删除」——研伴以 remove_package_guarded 落地，
//! Rust 重实现，未搬运上游代码。
use crate::skills::*;
use std::{collections::{BTreeMap,BTreeSet}, fs, io::{Read,Write}, path::{Path,PathBuf}, sync::{Mutex,atomic::{AtomicBool,Ordering}}, time::{Duration,Instant}};
use serde::{Deserialize,Serialize};
type Files=BTreeMap<String,Vec<u8>>;

pub struct SkillLibrary { root:PathBuf, operation:Mutex<()>, grants:Mutex<BTreeMap<String,Grant>> }
struct Grant { skill:String, script:String, scope:String, digest:String, expires:Instant }
#[derive(Debug,Serialize,Deserialize)]
pub struct InstallReport {pub installed:usize,pub rejected:usize,pub skill_id:Option<String>,pub message:String,pub files:usize,pub bytes:usize,pub scripts_quarantined:usize}
#[derive(Debug,Serialize,Deserialize)]
pub struct UpdateResult {pub skill_id:String,pub status:String,pub from_revision:String,pub to_revision:Option<String>,pub message:String}
#[derive(Debug,Serialize)]
pub struct ScriptRequest {pub token:String,pub skill_id:String,pub script:String,pub agent:String,pub sha256:String,pub preview:String,pub sandbox:String}
impl SkillLibrary {
    pub fn open(root:PathBuf)->Result<Self,String>{
        fs::create_dir_all(&root).map_err(|_|"创建技能库失败")?;
        let root=root.canonicalize().map_err(|_|"技能库路径无效")?;
        fs::create_dir_all(root.join("packages")).map_err(|_|"创建技能包目录失败")?;
        fs::create_dir_all(root.join("repos")).map_err(|_|"创建 Git 目录失败")?;
        Ok(Self{root,operation:Mutex::new(()),grants:Mutex::new(BTreeMap::new())})
    }
    pub fn location(&self)->String{self.root.display().to_string()}
    fn put(&self,files:&Files,source:SkillSource,now:u64)->Result<InstalledSkill,String>{
        let skill=parse(files.get("SKILL.md").ok_or("包内需有且仅有一个根 SKILL.md")?)?;
        if builtin_skills_ref().iter().any(|s|s.id==skill.id){return Err("内置技能 ID 不能被覆盖".into());}
        let scan=crate::agent_shield::scan_skill_files(&files.iter().map(|(p,b)|(p.clone(),b.clone())).collect::<Vec<_>>());
        if scan.verdict=="block"{return Err(crate::agent_shield::message(&scan));}
        if files.len()>MAX_FILES{return Err("包文件数超过 256".into());}
        let mut total=0;let mut manifest=Vec::new();let mut case=BTreeSet::new();
        for (p,b) in files {
            if !case.insert(p.to_ascii_lowercase()){return Err("大小写冲突的文件路径".into());}
            total+=b.len();if total>MAX_PACKAGE_BYTES {return Err("包解压后超过 16 MiB".into());}
            let script=validate_file(p,b)?;
            if (script || b.starts_with(b"#!")) && !skill.scripts.contains(p) {return Err(format!("脚本未在 scripts 清单明示：{p}"));}
            manifest.push(SkillFile{path:p.clone(),bytes:b.len(),sha256:hash(b),script:script||skill.scripts.contains(p)});
        }
        for p in skill.scripts.iter().chain(&skill.resources){if !files.contains_key(p){return Err(format!("清单引用缺失文件：{p}"));}}
        let digest=hash(&serde_json::to_vec(&manifest).map_err(|_|"清单序列化失败")?);
        let dest=self.root.join("packages").join(&digest);
        if !dest.exists(){
            let stage=self.root.join("packages").join(format!("stage-{}",nonce()?));fs::create_dir(&stage).map_err(|_|"创建暂存目录失败")?;
            let result=(||{for(p,b)in files {let path=stage.join(p);if let Some(parent)=path.parent(){fs::create_dir_all(parent).map_err(|_|"创建包子目录失败")?;}let mut f=fs::OpenOptions::new().create_new(true).write(true).open(&path).map_err(|_|"写入技能文件失败")?;f.write_all(b).map_err(|_|"写入技能文件失败")?;f.sync_all().map_err(|_|"同步技能文件失败")?;}fs::rename(&stage,&dest).map_err(|_|"提交技能包失败")?;Ok::<(),String>(())})();
            if result.is_err(){let _=fs::remove_dir_all(&stage);}result?;
        }
        Ok(InstalledSkill{skill,source,content_sha256:digest,files:manifest,installed_at_ms:now,updated_at_ms:now})
    }
    pub fn import_path(&self,path:&Path,now:u64)->Result<InstalledSkill,String>{
        let _lock=self.operation.lock().map_err(|_|"技能库忙")?;
        let meta=fs::symlink_metadata(path).map_err(|_|"无法读取本地技能路径")?;
        reject_link(&meta)?;
        let canonical=path.canonicalize().map_err(|_|"技能路径不可用")?;
        if meta.is_dir(){let mut files=Files::new();read_directory(&canonical,&canonical,&mut files,0)?;self.put(&files,SkillSource{kind:"directory".into(),location:canonical.display().to_string(),revision:String::new(),subdirectory:String::new(),local_repo:String::new()},now)}
        else {let bytes=read_limit(&canonical,MAX_PACKAGE_BYTES)?;self.import_bytes_locked(path.file_name().and_then(|p|p.to_str()).ok_or("文件名无效")?,&bytes,now)}
    }
    pub fn import_bytes(&self,name:&str,bytes:&[u8],now:u64)->Result<InstalledSkill,String>{let _lock=self.operation.lock().map_err(|_|"技能库忙")?;self.import_bytes_locked(name,bytes,now)}
    /// Install a skill from an uploaded folder (e.g. a browser `webkitdirectory` selection).
    /// Relative paths are preserved so the package structure is not dismantled; a single
    /// top-level wrapper directory is stripped so that the package root holds SKILL.md.
    pub fn import_folder(&self,files:&[(String,Vec<u8>)],now:u64)->Result<InstalledSkill,String>{
        let _lock=self.operation.lock().map_err(|_|"技能库忙")?;
        if files.is_empty(){return Err("所选文件夹为空，未找到 SKILL.md".into());}
        let mut raw:Vec<(String,Vec<u8>)>=Vec::new();let mut case=BTreeSet::new();
        for (path,bytes) in files {
            let p=path.replace('\\',"/");let p=p.trim_start_matches('/').to_string();
            if p.is_empty(){continue;}
            if !case.insert(p.to_ascii_lowercase()){return Err("文件夹内存在重复或大小写冲突的文件路径".into());}
            raw.push((p,bytes.clone()));
        }
        if raw.len()>MAX_FILES{return Err("技能文件夹文件数超过 256".into());}
        let prefix=if raw.iter().any(|(p,_)|p=="SKILL.md"){None}else{
            let roots:Vec<&String>=raw.iter().map(|(p,_)|p).filter(|p|p.ends_with("/SKILL.md")).collect();
            let root=if roots.len()==1{roots[0]}else{return Err("技能文件夹需包含唯一根 SKILL.md".into());};
            let prefix=root.strip_suffix("SKILL.md").unwrap().to_string();
            if !raw.iter().all(|(p,_)|p.starts_with(prefix.as_str())){return Err("技能文件夹结构不完整：存在顶层目录之外的文件".into());}
            Some(prefix)
        };
        let mut map=Files::new();
        for (p,b) in raw {
            let rel=match &prefix{Some(pre)=>p[pre.len()..].to_string(),None=>p};
            if rel.is_empty(){continue;}
            safe_path(&rel)?;
            map.insert(rel,b);
        }
        if !map.contains_key("SKILL.md"){return Err("技能文件夹缺少根 SKILL.md".into());}
        self.put(&map,SkillSource{kind:"directory".into(),location:"已选择文件夹（结构保留）".into(),revision:String::new(),subdirectory:String::new(),local_repo:String::new()},now)
    }
    fn import_bytes_locked(&self,name:&str,bytes:&[u8],now:u64)->Result<InstalledSkill,String>{
        let kind=if name.to_ascii_lowercase().ends_with(".zip"){ "zip" }else if name.to_ascii_lowercase().ends_with(".md"){ "file" }else{return Err("请选择 .md、ZIP 或技能目录".into());};
        let files=if kind=="zip"{unzip(bytes)?}else{Files::from([("SKILL.md".into(),bytes.to_vec())])};
        self.put(&files,SkillSource{kind:kind.into(),location:Path::new(name).file_name().and_then(|n|n.to_str()).unwrap_or("import").into(),revision:hash(bytes),subdirectory:String::new(),local_repo:String::new()},now)
    }
    pub fn import_git(&self,url:&str,subdirectory:&str,now:u64)->Result<InstalledSkill,String>{
        let _lock=self.operation.lock().map_err(|_|"技能库忙")?;
        let (files,revision,local_repo)=self.clone_files(url,subdirectory)?;
        let source=SkillSource{kind:"git".into(),location:url.into(),revision,subdirectory:subdirectory.into(),local_repo};
        let result=self.put(&files,source.clone(),now);if result.is_err(){let _=self.remove_repo(&source);}result
    }
    pub fn update_git(&self,old:&InstalledSkill,now:u64)->Result<InstalledSkill,String>{
        let mut next=self.import_git(&old.source.location,&old.source.subdirectory,now)?;
        if next.skill.id!=old.skill.id{let _=self.remove_package(&next);return Err("更新改变技能 ID，拒绝替换".into());}
        let previous=semver::Version::parse(&old.skill.version).map_err(|_|"旧版本无效")?;
        if semver::Version::parse(&next.skill.version).map_err(|_|"新版本无效")?<previous{if next.content_sha256!=old.content_sha256{let _=self.remove_package(&next);}else{let _=self.remove_repo(&next.source);}return Err("版本回退被拒绝".into());}
        next.installed_at_ms=old.installed_at_ms;Ok(next)
    }
    /// Recompute the manifest digest from the on-disk package. Used by B09 to
    /// skip skills the user edited locally instead of overwriting their changes.
    pub fn local_digest(&self,item:&InstalledSkill)->Result<String,String>{
        if item.content_sha256.len()!=64 || !item.content_sha256.bytes().all(|b|b.is_ascii_hexdigit()){return Err("技能包指纹无效".into());}
        let dir=self.root.join("packages").join(&item.content_sha256);
        if !dir.is_dir(){return Err("技能包目录不存在".into());}
        let mut files=Files::new();read_directory(&dir,&dir,&mut files,0)?;
        let mut manifest=Vec::new();
        for(p,b)in &files{
            let script=validate_file(p,b)?||item.skill.scripts.contains(p);
            manifest.push(SkillFile{path:p.clone(),bytes:b.len(),sha256:hash(b),script});
        }
        Ok(hash(&serde_json::to_vec(&manifest).map_err(|_|"清单序列化失败")?))
    }
    fn clone_files(&self,url:&str,subdirectory:&str)->Result<(Files,String,String),String>{
        let parsed=reqwest::Url::parse(url).map_err(|_|"Git 仅支持无凭据 HTTPS 仓库 URL")?;
        if parsed.scheme()!="https" || parsed.host_str().is_none() || !parsed.username().is_empty() || parsed.password().is_some() || parsed.query().is_some() || parsed.fragment().is_some(){return Err("Git 仅支持无凭据 HTTPS URL，不接收令牌或本地协议".into());}
        if !subdirectory.is_empty(){safe_path(subdirectory)?;}
        let path=self.root.join("repos").join(nonce()?);
        let stop=std::sync::Arc::new(AtomicBool::new(false));let flag=stop.clone();let watchpath=path.clone();let (tx,rx)=std::sync::mpsc::channel();
        let watcher=std::thread::spawn(move||{let start=Instant::now();loop{if rx.recv_timeout(Duration::from_millis(100)).is_ok(){break;}if start.elapsed()>Duration::from_secs(45)||disk_bytes(&watchpath)>64*1024*1024{flag.store(true,Ordering::Relaxed);break;}}});
        let result=(||{
            let mut prep=gix::clone::PrepareFetch::new(url,&path,gix::create::Kind::Bare,Default::default(),gix::open::Options::isolated()).map_err(|_|"初始化 Git 克隆失败")?
                .configure_connection({let deadline=Instant::now()+Duration::from_secs(45);move|connection|{
                    use gix::protocol::transport::client::http;
                    let mut options=http::Options::default();options.follow_redirects=http::options::FollowRedirects::None;
                    options.backend=Some(std::sync::Arc::new(Mutex::new(http::reqwest::Options{configure_request:Some(Box::new(move|r|{let remaining=deadline.checked_duration_since(Instant::now()).ok_or("Git deadline exceeded")?;*r.timeout_mut()=Some(remaining);Ok(())}))})));
                    connection.set_transport_options(Box::new(options));Ok(())
                }})
                .with_in_memory_config_overrides(["http.connectTimeout=10","http.lowSpeedLimit=1024","http.lowSpeedTime=15","http.followRedirects=false","credential.helper=","credential.interactive=false"])
                .with_shallow(gix::remote::fetch::Shallow::DepthAtRemote(std::num::NonZeroU32::new(1).unwrap()));
            let (repo,_)=prep.fetch_only(gix::progress::Discard,&stop).map_err(|_|"Git 克隆失败、超过45秒或64MiB边界；未安装")?;
            if stop.load(Ordering::Relaxed){return Err("Git 克隆超时或超限".into());}
            let commit=repo.head_commit().map_err(|_|"仓库没有有效 HEAD 提交")?;let revision=commit.id.to_string();let mut tree=commit.tree().map_err(|_|"无法读取提交目录")?;
            if !subdirectory.is_empty(){let entry=tree.lookup_entry_by_path(subdirectory).map_err(|_|"Git 子目录无效")?.ok_or("Git 子目录不存在")?;tree=entry.object().map_err(|_|"子目录不可读")?.try_into_tree().map_err(|_|"指定路径不是目录")?;}
            let mut files=Files::new();read_tree(&tree,"",&mut files,0)?;Ok((files,revision,path.file_name().unwrap().to_string_lossy().to_string()))
        })();let _=tx.send(());let _=watcher.join();
        // The bare clone is retained only after validation succeeds, with no hook/filter execution.
        if result.is_err(){let _=fs::remove_dir_all(&path);}result
    }
    /// 任务24（skills-manager 机制）：本地改过的副本拒绝直接删除。
    /// force=false 且磁盘内容指纹与安装时不一致（或目录已损坏）时返回 Err 且
    /// 不删任何文件；force=true 才真删。包目录不存在视为无副本可删，直接清理。
    pub fn remove_package_guarded(&self,item:&InstalledSkill,force:bool)->Result<(),String>{
        if !force {
            let dir=self.root.join("packages").join(&item.content_sha256);
            if dir.is_dir() {
                match self.local_digest(item) {
                    Ok(digest) if digest==item.content_sha256 => {}
                    _ => return Err(format!("技能「{}」的本地副本已被修改，拒绝直接删除；确认要连同修改一起删除请再次确认强制卸载",item.skill.name)),
                }
            }
        }
        self.remove_package(item)
    }
    pub fn remove_package(&self,item:&InstalledSkill)->Result<(),String>{
        if item.content_sha256.len()!=64 || !item.content_sha256.bytes().all(|b|b.is_ascii_hexdigit()){return Err("包指纹无效".into());}
        let path=self.root.join("packages").join(&item.content_sha256);if path.exists(){fs::remove_dir_all(&path).map_err(|_|"删除技能包失败")?;}self.remove_repo(&item.source)
    }
    pub fn remove_repo(&self,source:&SkillSource)->Result<(),String>{if source.local_repo.is_empty(){return Ok(());}if source.local_repo.len()!=32||!source.local_repo.bytes().all(|b|b.is_ascii_hexdigit()){return Err("Git 本地标识无效".into());}let p=self.root.join("repos").join(&source.local_repo);if p.exists(){fs::remove_dir_all(p).map_err(|_|"删除 Git 副本失败")?;}Ok(())}
    pub fn request_script(&self,item:&InstalledSkill,script:&str,scope:&str)->Result<ScriptRequest,String>{
        validate_scope(scope)?;if !item.skill.scripts.iter().any(|s|s==script){return Err("脚本未在清单中声明".into());}
        let bytes=self.script_bytes(item,script)?;let digest=hash(&bytes);let token=nonce()?;let preview=std::str::from_utf8(&bytes).map_err(|_|"脚本必须为 UTF-8")?.to_string();
        let mut grants=self.grants.lock().map_err(|_|"权限状态不可用")?;grants.retain(|_,g|g.expires>Instant::now());if grants.len()>=20{return Err("待确认脚本过多".into());}
        grants.insert(token.clone(),Grant{skill:item.skill.id.clone(),script:script.into(),scope:scope.into(),digest:digest.clone(),expires:Instant::now()+Duration::from_secs(60)});
        Ok(ScriptRequest{token,skill_id:item.skill.id.clone(),script:script.into(),agent:scope.into(),sha256:digest,preview,sandbox:"仅 .rhai：无文件/网络/进程/模块导入；10000操作、32层表达式、64KiB字符串、128项集合。其他语言拒绝执行。授权一次有效60秒。".into()})
    }
    pub fn execute_script(&self,item:&InstalledSkill,token:&str,scope:&str,confirmed:bool)->Result<String,String>{
        let g=self.grants.lock().map_err(|_|"权限状态不可用")?.remove(token).ok_or("缺少有效的一次性权限确认")?;
        if !confirmed || g.skill!=item.skill.id || g.scope!=scope || g.expires<Instant::now(){return Err("未确认、Agent 不匹配或权限已过期，未执行".into());}
        let bytes=self.script_bytes(item,&g.script)?;if hash(&bytes)!=g.digest{return Err("脚本已改变，需重新确认".into());}
        if !g.script.ends_with(".rhai"){return Err("此脚本语言没有受限沙箱，已拒绝执行；支持 .rhai".into());}
        let text=std::str::from_utf8(&bytes).map_err(|_|"脚本编码无效")?;
        Self::eval_sandboxed(text)
    }
    pub(crate) fn eval_sandboxed(text:&str)->Result<String,String>{
        use rhai::packages::{Package,ArithmeticPackage,LogicPackage,BasicStringPackage};
        let mut engine=rhai::Engine::new_raw();
        engine.register_global_module(ArithmeticPackage::new().as_shared_module());
        engine.register_global_module(LogicPackage::new().as_shared_module());
        engine.register_global_module(BasicStringPackage::new().as_shared_module());
        engine.set_max_operations(10_000).set_max_expr_depths(32,16).set_max_string_size(64*1024).set_max_array_size(128).set_max_map_size(128).set_max_call_levels(16);
        engine.set_module_resolver(rhai::module_resolvers::DummyModuleResolver::new());engine.on_print(|_|{});engine.on_debug(|_,_,_|{});
        let value=engine.eval::<rhai::Dynamic>(text).map_err(|_|"脚本被沙箱拒绝或超出执行边界")?;let result=value.to_string();if result.len()>64*1024{return Err("脚本结果超限".into());}Ok(result)
    }
    fn script_bytes(&self,item:&InstalledSkill,script:&str)->Result<Vec<u8>,String>{
        safe_path(script)?;let path=self.root.join("packages").join(&item.content_sha256).join(script);let bytes=read_limit(&path,64*1024)?;
        let expected=item.files.iter().find(|f|f.path==script).ok_or("脚本清单缺失")?;if hash(&bytes)!=expected.sha256{return Err("技能文件指纹改变，拒绝执行")?;}Ok(bytes)
    }
}
fn nonce()->Result<String,String>{let mut b=[0;16];getrandom::fill(&mut b).map_err(|_|"生成技能操作标识失败")?;Ok(b.iter().map(|b|format!("{b:02x}")).collect())}
fn reject_link(m:&fs::Metadata)->Result<(),String>{if m.file_type().is_symlink(){return Err("符号链接被拒绝".into());}#[cfg(windows)]{use std::os::windows::fs::MetadataExt;if m.file_attributes()&0x400!=0{return Err("重解析点被拒绝".into());}}Ok(())}
fn read_limit(path:&Path,max:usize)->Result<Vec<u8>,String>{let m=fs::symlink_metadata(path).map_err(|_|"文件不可读")?;reject_link(&m)?;if !m.is_file()||m.len()>max as u64{return Err("文件非普通文件或大小超限".into());}let mut b=Vec::new();fs::File::open(path).map_err(|_|"打开文件失败")?.take((max+1)as u64).read_to_end(&mut b).map_err(|_|"读取文件失败")?;if b.len()>max{return Err("文件超限".into());}Ok(b)}
fn read_directory(root:&Path,path:&Path,files:&mut Files,depth:usize)->Result<(),String>{
    if depth>12{return Err("目录深度超过12".into());}
    for e in fs::read_dir(path).map_err(|_|"目录不可读")? {let e=e.map_err(|_|"目录项不可读")?;let p=e.path();let m=fs::symlink_metadata(&p).map_err(|_|"目录项不可读")?;reject_link(&m)?;let name=p.strip_prefix(root).map_err(|_|"目录越界")?.to_str().ok_or("路径需为 UTF-8")?.replace('\\',"/");safe_path(&name)?;if m.is_dir(){read_directory(root,&p,files,depth+1)?;}else{if files.len()>=MAX_FILES{return Err("包文件数超过256".into());}let bytes=read_limit(&p,MAX_FILE_BYTES)?;if files.values().map(Vec::len).sum::<usize>()+bytes.len()>MAX_PACKAGE_BYTES{return Err("包超过16MiB".into());}files.insert(name,bytes);}}
    Ok(())
}
pub fn unzip(bytes:&[u8])->Result<Files,String>{
    if bytes.len()>MAX_PACKAGE_BYTES{return Err("ZIP 超过16MiB".into());}let mut zip=zip::ZipArchive::new(std::io::Cursor::new(bytes)).map_err(|_|"ZIP 格式无效")?;
    if zip.len()>MAX_FILES{return Err("ZIP 文件数超过256".into());}let mut files=Files::new();let mut total=0;let mut seen=BTreeSet::new();
    for i in 0..zip.len(){let mut f=zip.by_index(i).map_err(|_|"ZIP 条目不可读或加密")?;let name=f.name().trim_end_matches('/').to_string();safe_path(&name)?;
        if !seen.insert(name.to_ascii_lowercase()){return Err("ZIP 路径重复或大小写冲突".into());}if f.unix_mode().is_some_and(|m|m&0o170000!=0 && ![0o100000,0o040000].contains(&(m&0o170000))){return Err("ZIP 符号链接/特殊文件被拒绝".into());}if f.is_dir(){continue;}
        if f.size()>MAX_FILE_BYTES as u64{return Err("ZIP 单文件超过2MiB".into());}total+=f.size()as usize;if total>MAX_PACKAGE_BYTES{return Err("ZIP 解压总量超过16MiB".into());}
        let mut b=Vec::new();f.by_ref().take((MAX_FILE_BYTES+1)as u64).read_to_end(&mut b).map_err(|_|"ZIP 解压失败")?;validate_file(&name,&b)?;files.insert(name,b);
    }
    if !files.contains_key("SKILL.md") {let roots:Vec<_>=files.keys().filter(|p|p.ends_with("/SKILL.md")).cloned().collect();if roots.len()==1{let prefix=roots[0].strip_suffix("SKILL.md").unwrap();if files.keys().all(|p|p.starts_with(prefix)){files=files.into_iter().map(|(p,b)|(p[prefix.len()..].to_string(),b)).collect();}}}
    Ok(files)
}
fn read_tree(tree:&gix::Tree<'_>,prefix:&str,files:&mut Files,depth:usize)->Result<(),String>{
    if depth>12{return Err("Git 目录超过12层".into());}for e in tree.iter(){let e=e.map_err(|_|"Git tree 无效")?;let name=std::str::from_utf8(e.filename()).map_err(|_|"Git 文件名不是UTF-8")?;let path=format!("{prefix}{name}");safe_path(&path)?;
        use gix::object::tree::EntryKind;match e.kind(){EntryKind::Tree=>{let sub=e.object().map_err(|_|"Git 对象不可读")?.try_into_tree().map_err(|_|"Git tree 无效")?;read_tree(&sub,&format!("{path}/"),files,depth+1)?;},EntryKind::Blob|EntryKind::BlobExecutable=>{if files.len()>=MAX_FILES{return Err("Git 技能文件数超过256".into());}let o=e.object().map_err(|_|"Git blob 不可读")?;validate_file(&path,&o.data)?;if files.values().map(Vec::len).sum::<usize>()+o.data.len()>MAX_PACKAGE_BYTES{return Err("Git 技能包超过16MiB".into());}files.insert(path,o.data.clone());},_=>return Err("Git 符号链接或子模块被拒绝".into())}}
    Ok(())
}
fn disk_bytes(root:&Path)->u64 {let mut total=0;let mut stack=vec![root.to_path_buf()];let mut count=0;while let Some(p)=stack.pop(){if let Ok(es)=fs::read_dir(p){for e in es.flatten(){count+=1;if count>4096{return u64::MAX;}if let Ok(m)=e.metadata(){if m.is_dir(){stack.push(e.path());}else{total+=m.len();}}}}}total}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_root(name: &str) -> PathBuf {
        let stamp = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_nanos();
        std::env::temp_dir().join(format!("yanban-skill-store-{name}-{stamp:x}"))
    }

    #[test]
    fn guarded_remove_refuses_locally_edited_copy_until_forced() {
        // 任务24 skills-manager 机制：改过的副本拒绝直接删，force 才删。
        let root = temp_root("guarded");
        let library = SkillLibrary::open(root.clone()).unwrap();
        let markdown = "---\nid: guarded-demo\nname: Guarded Demo\ndescription: demo skill\nversion: 1.0.0\ntrigger: demo\ncategory: test\n---\nDo the demo thing.\n";
        let item = library
            .import_folder(&[("SKILL.md".into(), markdown.as_bytes().to_vec())], 1)
            .unwrap();
        let package = root.join("packages").join(&item.content_sha256);
        assert!(package.join("SKILL.md").is_file());
        // 未改动：guarded 删除直接成功。
        let item2 = library
            .import_folder(&[("SKILL.md".into(), markdown.replace("demo thing", "demo thing two").as_bytes().to_vec())], 2)
            .unwrap();
        library.remove_package_guarded(&item2, false).unwrap();
        assert!(!root.join("packages").join(&item2.content_sha256).exists());
        // 本地改过：拒绝且文件保留；force 后真删。
        std::fs::write(package.join("SKILL.md"), format!("{markdown}\nlocal edit\n")).unwrap();
        let error = library.remove_package_guarded(&item, false).unwrap_err();
        assert!(error.contains("本地副本已被修改"), "{error}");
        assert!(package.join("SKILL.md").is_file(), "edited copy must survive refusal");
        library.remove_package_guarded(&item, true).unwrap();
        assert!(!package.exists());
        let _ = std::fs::remove_dir_all(root);
    }
}
