//! Channel identities, discovery and execution. Never infer reasoning levels
//! from a model's name or borrow another channel's credential or catalogue.
use serde::{Deserialize,Serialize};
use serde_json::{json,Value};
use std::{collections::BTreeMap,path::{Path,PathBuf},process::Stdio,sync::{Arc,Mutex},time::{Duration,SystemTime,UNIX_EPOCH}};
use tokio::{io::{AsyncBufReadExt,AsyncReadExt,AsyncWriteExt,BufReader},process::{Child,Command}};
use crate::settings::{Settings,Store};
const OUTPUT_LIMIT:u64=4*1024*1024;
pub fn now()->u64{SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_millis() as u64}
#[derive(Clone,Debug,Serialize,Deserialize,PartialEq,Eq)]
pub struct Effort {
    pub value:String,
    pub description:String,
    /// Display-only Chinese label; the source value above is never translated.
    #[serde(default)]
    pub label:String,
}
#[derive(Clone,Debug,Serialize,Deserialize)]
pub struct Model {
    pub id:String,
    pub name:String,
    pub efforts:Vec<Effort>,
    pub default_effort:Option<String>,
    pub effort_source:String,
    /// LobeHub icon slug, resolved in Rust.
    #[serde(default)]
    pub brand:String,
    #[serde(default)]
    pub brand_mono:bool,
}
#[derive(Clone,Debug,Serialize,Deserialize)]
pub struct Channel {
    pub id:String,pub name:String,pub provider:String,pub kind:String,pub icon:String,
    pub enabled:bool,pub executable:Option<String>,pub path_source:String,pub version:Option<String>,
    pub status:String,pub detail:String,pub guidance:String,pub catalogue_source:String,pub models:Vec<Model>,pub checked_at_ms:u64,
    #[serde(default)] pub brand:String,
    #[serde(default)] pub brand_mono:bool,
}
impl Channel {pub fn usable(&self)->bool{self.enabled&&self.status=="available"}}
#[derive(Clone,Debug,Default,Serialize,Deserialize)]
pub struct Snapshot {pub schema_version:u32,pub channels:Vec<Channel>,pub checked_at_ms:u64}
#[derive(Clone,Default)]
pub struct DiscoveryContext {pub xingchi_endpoint:String,pub xingchi_key:Option<String>,pub xingchi_model:String,pub magpie:Option<crate::magpie::MagpieConfig>}
pub struct Hub {pub settings:Arc<Store>,snapshot:Mutex<Snapshot>,refresh:tokio::sync::Mutex<()>}
fn raw_model(id:&str,source:&str)->Model{
    let brand=crate::branding::model_brand(id,id,"");
    Model{id:id.into(),name:id.into(),efforts:vec![],default_effort:None,effort_source:format!("{source} 未提供等级"),brand:brand.slug.into(),brand_mono:brand.mono}
}
fn definition(id:&str,name:&str,provider:&str,kind:&str,icon:&str)->Channel{
    let brand=crate::branding::channel_brand(id,provider,name);
    Channel{id:id.into(),name:name.into(),provider:provider.into(),kind:kind.into(),icon:icon.into(),enabled:true,executable:None,path_source:if kind=="cli"{"自动发现"}else{"网络服务，无本地可执行文件要求"}.into(),version:None,status:"unconfigured".into(),detail:"尚未探测".into(),guidance:"在设置中探测并配置此通道".into(),catalogue_source:String::new(),models:vec![],checked_at_ms:0,brand:brand.slug.into(),brand_mono:brand.mono}
}
pub fn definitions()->Vec<Channel>{
    let mut v=vec![definition("xingchi","星驰直连","星驰","responses","star"),definition("magpie","Magpie","Magpie","chat","gateway"),definition("codex-cli","ChatGPT · Codex CLI","OpenAI","cli","codex"),definition("antigravity-agy","Antigravity · agy","Google","cli","orbit"),definition("claude-code","Claude Code","Anthropic","cli","spark"),definition("workbuddy","WorkBuddy","腾讯","cli","grid")];
    for (id,n) in [("deepseek","DeepSeek"),("dashscope","通义 · 百炼"),("volcengine","豆包 · 火山"),("zhipu","智谱"),("kimi","Kimi"),("minimax","MiniMax"),("hunyuan","腾讯混元"),("qianfan","百度千帆"),("siliconflow","硅基流动")] {v.push(definition(id,n,n,"chat","cloud"));}
    v.push(definition("ollama","Ollama","本地服务","ollama","local"));v.push(definition("lmstudio","LM Studio","本地服务","chat","local"));v
}
/// Map user-defined providers (OpenAI-compatible chat) into discoverable channels.
/// Their endpoint/key_env live on the CustomProvider itself (see `endpoint`).
pub fn custom_definitions(list:&[crate::settings::CustomProvider])->Vec<Channel>{
    list.iter().map(|cp|definition(&cp.id,&cp.name,&cp.name,"chat",if cp.icon.is_empty(){"cloud"}else{cp.icon.as_str()})).collect()
}
impl Hub {
    /// A vendor without GET /models can be used only after an explicit model-ID request succeeds.
    pub async fn verify_configured_model(&self,id:&str,model:&str,context:DiscoveryContext)->Result<(),String>{
        crate::provider_presets::get(id)?;
        if model.is_empty()||model.len()>256||model.chars().any(char::is_control){return Err("模型ID无效".into());}
        let p=self.settings.get()?;let c=definitions().into_iter().find(|c|c.id==id).ok_or("通道不存在")?;let(url,key)=endpoint(&c,&p,&context)?;
        let mut request=client(20)?.post(format!("{}/chat/completions",url.trim_end_matches('/'))).json(&json!({"model":model,"messages":[{"role":"user","content":"Reply OK"}],"max_tokens":8,"stream":false}));
        if let Some(key)=key{request=request.bearer_auth(key);}
        let r=request.send().await.map_err(network_error)?;if !r.status().is_success(){return Err(format!("模型ID验证HTTP {}；不回显响应正文",r.status().as_u16()));}let v=read_json(r).await?;
        if !v["choices"][0]["message"]["content"].as_str().is_some_and(|s|!s.is_empty()){return Err("来源没有返回可核对的文本，未启用模型".into());}
        let mut snap=self.snapshot.lock().map_err(|_|"注册表锁")?;let c=snap.channels.iter_mut().find(|c|c.id==id).ok_or("通道不存在")?;
        c.models=vec![raw_model(model,"用户明确填写ID，真实Chat请求验证")];c.status="available".into();c.catalogue_source="用户指定模型ID，经真实请求验证（非完整目录）".into();c.detail="该模型ID的真实请求已成功；来源未报告思考等级，未推断max。重新探测将重新核对目录。".into();c.checked_at_ms=now();Ok(())
    }
    pub fn new(settings:Arc<Store>)->Arc<Self>{Arc::new(Self{settings,snapshot:Mutex::new(Snapshot{schema_version:1,channels:definitions(),checked_at_ms:0}),refresh:tokio::sync::Mutex::new(())})}
    pub fn snapshot(&self)->Result<Snapshot,String>{
        let mut s=self.snapshot.lock().map_err(|_|"模型注册表不可用")?.clone();let p=self.settings.get()?;
        let builtin:std::collections::BTreeSet<String>=definitions().into_iter().map(|c|c.id).collect();
        let custom_ids:std::collections::BTreeSet<String>=p.custom_channels.iter().map(|c|c.id.clone()).collect();
        // Keep built-in channels (+ magpie subgroups) and live custom ids; drop deleted customs.
        s.channels.retain(|c|c.id.starts_with("magpie:")||builtin.contains(&c.id)||custom_ids.contains(&c.id));
        // Surface newly added custom providers immediately, before the next discovery.
        for cp in &p.custom_channels {if !s.channels.iter().any(|c|c.id==cp.id){let mut c=definition(&cp.id,&cp.name,&cp.name,"chat",if cp.icon.is_empty(){"cloud"}else{cp.icon.as_str()});c.detail="尚未探测".into();s.channels.push(c);}}
        for c in &mut s.channels {if let Some(x)=p.channels.get(&c.id){c.enabled=x.enabled;}else if custom_ids.contains(&c.id){c.enabled=true;}}
        Ok(s)
    }
    pub fn validate(&self,id:&str,model:&str,effort:Option<&str>)->Result<(),String>{
        let s=self.snapshot()?;let c=s.channels.iter().find(|c|c.id==id).ok_or("未知智能体/通道")?;
        if !c.usable(){return Err(format!("{}：{}。{}",c.name,c.detail,c.guidance));}
        let m=c.models.iter().find(|m|m.id==model).ok_or("模型不在此通道真实目录中，请重新探测")?;
        validate_effort(c,m,effort)
    }
    pub async fn discover(&self,context:DiscoveryContext)->Result<Snapshot,String>{
        let _guard=self.refresh.lock().await;let settings=self.settings.get()?;
        let mut defs=definitions();defs.extend(custom_definitions(&settings.custom_channels));
        let mut work=tokio::task::JoinSet::new();
        for c in &defs{let c=c.clone();let p=settings.clone();let ctx=context.clone();work.spawn(async move {discover_one(c,&p,&ctx).await});}
        let mut map=BTreeMap::new();while let Some(r)=work.join_next().await {let channels=r.map_err(|_|"探测工作中断")?;for c in channels{map.insert(c.id.clone(),c);}}
        let mut channels=vec![];for d in &defs{if let Some(c)=map.remove(&d.id){channels.push(c);}if d.id=="magpie"{let keys:Vec<_>=map.keys().filter(|k|k.starts_with("magpie:")).cloned().collect();for k in keys{channels.push(map.remove(&k).unwrap());}}}
        channels.extend(map.into_values());let s=Snapshot{schema_version:1,channels,checked_at_ms:now()};*self.snapshot.lock().map_err(|_|"模型注册表不可用")?=s.clone();Ok(s)
    }
    pub async fn chat_once(&self,id:&str,model:&str,effort:Option<&str>,input:&Value,tools:Value,context:DiscoveryContext,task_id:u64,usage:&Arc<crate::usage::Hub>,publish:impl FnMut(crate::generation::Delta)->Result<(),String>)->Result<Value,String>{
        self.validate(id,model,effort)?;let p=self.settings.get()?;let s=self.snapshot()?;let c=s.channels.iter().find(|c|c.id==id).ok_or("通道不存在")?;
        if c.kind!="chat"{return Err("此通道未提供Chat流式工具协议".into());}
        let(url,key)=endpoint(c,&p,&context)?;crate::usage::safe_url(&url).map_err(|_|"模型地址无效")?;
        let mut body=json!({"model":model,"messages":crate::tool_loop::chat_input(input)?,"stream":true,"stream_options":{"include_usage":true}});
        if tools.as_array().is_some_and(|t|!t.is_empty()){body["tools"]=tools;}
        if let Some(e)=effort{body["reasoning_effort"]=e.into();}
        crate::productivity::parameters(&mut body,false);
        let mut request=client(p.timeout_seconds)?.post(format!("{}/chat/completions",url.trim_end_matches('/'))).json(&body);
        if let Some(key)=key{request=request.bearer_auth(key);}
        let mut measured=usage.begin(id,model,Some(task_id));
        let response=request.send().await.map_err(network_error)?;
        let result=crate::generation::read_response(response,crate::generation::Protocol::Chat,publish).await;
        measured.complete(result.as_ref().ok(),result.is_ok());result
    }
    pub async fn execute(&self,id:&str,model:&str,effort:Option<&str>,input:&Value,context:DiscoveryContext,task_id:u64,usage:&Arc<crate::usage::Hub>)->Result<String,String>{
        self.validate(id,model,effort)?;let p=self.settings.get()?;let limit=Duration::from_secs(p.timeout_seconds);
        let s=self.snapshot()?;let c=s.channels.iter().find(|c|c.id==id).ok_or("通道不存在")?;
        let mut measured=usage.begin(id,model,Some(task_id));let mut report:Option<Value>=None;
        let result=tokio::time::timeout(limit,async {
            if c.kind=="cli" {
                let path=c.executable.as_deref().ok_or("未安装CLI")?;
                if input.as_array().is_some_and(|a|a.iter().any(|m|m["content"].is_array())){return Err("此CLI未适配图片输入，请显式选择视觉API通道".into());}
                let prompt=input.as_array().ok_or("任务上下文不是消息数组")?.iter().map(|m|format!("[{}]\n{}",m["role"].as_str().unwrap_or("user"),m["content"].as_str().unwrap_or(""))).collect::<Vec<_>>().join("\n\n");
                let mut args=match id {
                    "codex-cli"=>vec!["exec".into(),"--json".into(),"--skip-git-repo-check".into(),"--sandbox".into(),"read-only".into(),"--model".into(),model.into()],
                    "antigravity-agy"=>vec!["run".into(),"--model".into(),model.into(),"--prompt".into(),prompt.clone()],
                    _=>return Err("此CLI未提供可验证的模型目录/非交互执行接缝".into())
                };
                if let Some(e)=effort {if id=="codex-cli"{args.extend(["-c".into(),format!("model_reasoning_effort=\"{e}\"")]);}else{args.extend(["--reasoning-effort".into(),e.into()]);}}
                if id=="codex-cli"{args.push("-".into());}
                let output=run(path,&args,if id=="codex-cli"{Some(prompt.as_bytes())}else{None},limit).await?;
                if id=="codex-cli" {
                    let mut answer=String::new();for line in output.lines(){if let Ok(x)=serde_json::from_str::<Value>(line){if x["type"]=="turn.completed"{report=Some(x.clone());}if x["type"]=="item.completed"&&x["item"]["type"]=="agent_message"{answer=x["item"]["text"].as_str().unwrap_or("").into();}}}
                    if answer.is_empty(){return Err("Codex未返回有效任务回复；检查CLI登录/提供方配置".into());}Ok(answer)
                }else{if let Ok(v)=serde_json::from_str::<Value>(&output){let text=v["text"].as_str().or_else(||v["response"].as_str()).unwrap_or("");if !text.is_empty(){return Ok(text.into());}}if output.trim().is_empty(){Err("agy未返回任务回复".into())}else{Ok(output.trim().into())}}
            } else {
                let (url,key)=endpoint(c,&p,&context)?;let client=client(p.timeout_seconds)?;
                let target=if c.kind=="ollama"{format!("{}/api/chat",url.trim_end_matches('/'))}else{format!("{}/chat/completions",url.trim_end_matches('/'))};
                let mut messages=input.clone();if c.kind=="ollama"{if let Some(ms)=messages.as_array_mut(){for m in ms{if let Some(parts)=m["content"].as_array(){let text=parts.iter().filter_map(|p|p["text"].as_str()).collect::<Vec<_>>().join("\n");let images=parts.iter().filter_map(|p|p["image_url"]["url"].as_str()).filter_map(|s|s.split_once(";base64,").map(|(_,b)|b.to_string())).collect::<Vec<_>>();m["content"]=text.into();m["images"]=images.into();}}}}
                let mut body=json!({"model":model,"messages":messages,"stream":false});if let Some(e)=effort{body["reasoning_effort"]=e.into();}
                let mut request=client.post(target).json(&body);if let Some(k)=key{request=request.bearer_auth(k);}
                let r=request.send().await.map_err(network_error)?;let code=r.status();if !code.is_success(){return Err(format!("模型调用 HTTP {}（响应正文不回显）",code.as_u16()));}
                let v=read_json(r).await?;report=Some(v.clone());v["choices"][0]["message"]["content"].as_str().or_else(||v["message"]["content"].as_str()).filter(|s|!s.trim().is_empty()).map(str::to_string).ok_or("模型回复中没有文本".into())
            }
        }).await.map_err(|_|format!("模型请求超过{}秒，已中止",p.timeout_seconds))?;measured.complete(report.as_ref(),result.is_ok());result
    }
}
pub fn validate_effort(c:&Channel,m:&Model,e:Option<&str>)->Result<(),String>{
    if c.id=="xingchi"&&e!=Some("persistent"){return Err("星驰必须使用persistent".into());}
    match e {Some(v) if !m.efforts.iter().any(|x|x.value==v)=>Err("此模型来源未报告该思考等级；禁止跨通道套用".into()),None if !m.efforts.is_empty()=>Err("请选择来源提供的思考等级".into()),_=>Ok(())}
}
fn client(seconds:u64)->Result<reqwest::Client,String>{crate::productivity::network(reqwest::Client::builder()).connect_timeout(Duration::from_secs(2)).timeout(Duration::from_secs(seconds)).http1_only().build().map_err(|_|"无法创建模型客户端".into())}
fn network_error(e:reqwest::Error)->String{if e.is_timeout(){"连接超时"}else{"服务不可达或TLS验证失败"}.into()}
async fn read_json(mut r:reqwest::Response)->Result<Value,String>{let mut b=vec![];while let Some(chunk)=r.chunk().await.map_err(network_error)?{if b.len()+chunk.len()>OUTPUT_LIMIT as usize{return Err("目录/响应超过4MiB上限".into());}b.extend_from_slice(&chunk);}serde_json::from_slice(&b).map_err(|_|"返回内容不是有效JSON".into())}
fn endpoint(c:&Channel,p:&Settings,ctx:&DiscoveryContext)->Result<(String,Option<String>),String>{
    if c.id=="xingchi"{return Ok((ctx.xingchi_endpoint.clone(),ctx.xingchi_key.clone()));}
    if c.id=="magpie"||c.id.starts_with("magpie:"){let m=ctx.magpie.as_ref().ok_or("未导入Magpie")?;return Ok((m.base_url.clone(),m.api_key_env.as_ref().and_then(|e|std::env::var(e).ok())));}
    if let Some(cp)=p.custom_channels.iter().find(|x|x.id==c.id){
        let url=cp.endpoint.trim();if url.is_empty(){return Err("自定义提供方未配置API地址".into());}
        let u=reqwest::Url::parse(url).map_err(|_|"地址无效")?;let local=u.host_str().is_some_and(|h|h=="127.0.0.1"||h=="localhost"||h=="[::1]");
        let key=if cp.key_env.is_empty(){None}else{std::env::var(&cp.key_env).ok().filter(|x|!x.is_empty())};
        if !local&&key.is_none(){return Err("尚未授权：配置凭据环境变量".into());}
        return Ok((url.into(),key));
    }
    let pref=p.channels.get(&c.id);let default=match c.id.as_str(){"ollama"=>"http://127.0.0.1:11434","lmstudio"=>"http://127.0.0.1:1234/v1",_=>""};
    let url=pref.map(|x|x.endpoint.as_str()).filter(|s|!s.is_empty()).unwrap_or(default);if url.is_empty(){return Err("未配置模型API地址及授权".into());}crate::usage::safe_url(url).map_err(|_|"模型地址无效")?;
    let key=pref.and_then(|x|std::env::var(&x.key_env).ok()).filter(|x|!x.is_empty());
    let u=reqwest::Url::parse(url).map_err(|_|"地址无效")?;let local=u.host_str().is_some_and(|h|h=="127.0.0.1"||h=="localhost"||h=="[::1]");if !local&&key.is_none(){return Err("尚未授权：配置凭据环境变量".into());}Ok((url.into(),key))
}
async fn discover_one(mut c:Channel,p:&Settings,ctx:&DiscoveryContext)->Vec<Channel>{
    c.checked_at_ms=now();if let Some(x)=p.channels.get(&c.id){c.enabled=x.enabled;}
    if c.kind=="cli" {
        c.guidance=match c.id.as_str(){"codex-cli"=>"安装Codex CLI，终端执行codex login，或配置CLI自己的提供方；然后重新探测","antigravity-agy"=>"安装并登录提供 agy models / agy run 的CLI；手动填写路径后重新探测","claude-code"=>"安装并登录Claude Code；需CLI报告可核验的模型目录后启用",_=>"WorkBuddy桌面程序不等于CLI；需提供可探测模型与非交互执行的CLI接缝"}.into();
        #[cfg(target_os="android")] {c.status="platform_blocked".into();c.detail="Android应用沙箱无法执行桌面CLI；尚无已配对远端CLI执行服务".into();return vec![c];}
        #[cfg(not(target_os="android"))] {
            let manual=p.channels.get(&c.id).map(|x|x.executable.as_str()).unwrap_or("");let name=match c.id.as_str(){"codex-cli"=>"codex","antigravity-agy"=>"agy","claude-code"=>"claude",_=>"workbuddy"};
            let found=find_executable(name,manual);c.path_source=if manual.is_empty(){"PATH/已知安装目录自动发现"}else{"手动指定"}.into();
            let Some(path)=found else{c.status="not_installed".into();c.detail="未安装或未找到可执行路径".into();if c.id=="workbuddy" {if let Some(local)=std::env::var_os("LOCALAPPDATA"){let desk=PathBuf::from(local).join("Programs/WorkBuddy/WorkBuddy.exe");if desk.is_file(){c.status="unsupported".into();c.detail="发现WorkBuddy桌面程序；未发现CLI模型目录/执行接缝".into();c.executable=Some(desk.to_string_lossy().into());c.path_source="已知桌面安装目录（不作为CLI执行）".into();}}}return vec![c];};c.executable=Some(path.clone());
            c.version=run(&path,&["--version".into()],None,Duration::from_secs(5)).await.ok().and_then(|s|s.lines().find(|l|l.len()<180&&l.chars().any(|x|x.is_ascii_digit())).map(str::to_owned));
            if c.id=="codex-cli" {
                match codex_catalogue(&path).await {Ok((models,login))=>{c.catalogue_source="codex app-server · model/list + account/read".into();c.models=models;c.status=if login&&!c.models.is_empty(){"available"}else{"not_logged_in"}.into();c.detail=if login{"CLI报告无需登录或已有授权；实际执行使用CLI当前提供方（不等于ChatGPT订阅）"}else{"未登录/缺少CLI授权"}.into();},Err(e)=>{c.status="error".into();c.detail=e;}}
            }else if c.id=="antigravity-agy" {
                match run(&path,&["models".into()],None,Duration::from_secs(10)).await {
                    Ok(s)=>{let models=parse_agy_models(&s);if models.is_empty(){c.status="blocked".into();c.detail="agy models 未返回可识别的模型目录；需可核验的目录输出（模型ID<TAB>显示名）".into();}else{c.models=models;c.catalogue_source="agy models 文本目录（模型ID/显示名）".into();c.status="available".into();c.detail="已读取 agy 模型目录；执行使用 agy run 非交互模式（登录态由 CLI 决定）".into();}},
                    Err(e)=>{c.status="blocked".into();c.detail=e;}}
            }else{c.status="unsupported".into();c.detail="已安装；没有可核验的动态模型/等级目录接缝，暂不能选择执行".into();}
            return vec![c];
        }
    }
    c.guidance="配置此通道API地址及凭据环境变量；启动本地服务后重新探测".into();
    if c.id=="ollama"||c.id=="lmstudio" {
        let manual=p.channels.get(&c.id).map(|x|x.executable.as_str()).unwrap_or("");
        if let Some(path)=find_executable(if c.id=="ollama"{"ollama"}else{"lms"},manual){
            c.executable=Some(path.clone());c.path_source=if manual.is_empty(){"本地服务CLI自动发现"}else{"手动指定本地服务CLI"}.into();
            c.version=run(&path,&["--version".into()],None,Duration::from_secs(4)).await.ok().and_then(|s|s.lines().find(|l|l.len()<180&&l.chars().any(|x|x.is_ascii_digit())).map(str::to_owned));
        }
    }
    let result=async {let (url,key)=endpoint(&c,p,ctx)?;if c.id=="xingchi"&&key.is_none(){return Err("星驰未配置授权".into());}let suffix=if c.kind=="ollama"{"api/tags"}else{"models"};c.catalogue_source=format!("GET {suffix}");let budget=if c.id=="ollama"||c.id=="lmstudio"{3}else{8};let mut req=client(budget)?.get(format!("{}/{suffix}",url.trim_end_matches('/')));if let Some(k)=key{req=req.bearer_auth(k);}let r=req.send().await.map_err(network_error)?;if !r.status().is_success(){return Err(format!("目录HTTP {}（不回显正文）",r.status().as_u16()));}let v=read_json(r).await?;c.models=parse_models(&v,&c.catalogue_source,&c.provider);if c.models.is_empty(){return Err("服务未返回模型目录".into());}Ok(())}.await;
    if let Err(e)=result {c.status=if e.contains("未配置")||e.contains("未导入"){"unconfigured"}else{"unavailable"}.into();c.detail=e;}else{c.status="available".into();c.detail=format!("真实目录返回{}个模型；任务连接测试单独执行",c.models.len());}
    if c.id=="xingchi" {
        // Persistent is the configured default mode for Xingchi. It is never
        // reused as an effort value for another channel.
        if !c.models.iter().any(|m|m.id==ctx.xingchi_model)&&ctx.xingchi_key.is_some(){c.models.push(raw_model(&ctx.xingchi_model,"星驰本机配置"));if c.status!="available"{c.detail.push_str("；保留已配置模型，目录未验证");}}
        for m in &mut c.models{m.efforts=vec![Effort{value:"persistent".into(),description:"星驰默认持续思考模式".into(),label:crate::branding::effort_label("persistent").into()}];m.default_effort=Some("persistent".into());m.effort_source="星驰独立Responses契约（持续模式）".into();}
    }
    let mut out=vec![];if c.id=="magpie" {
        let mut groups:BTreeMap<String,Vec<Model>>=BTreeMap::new();for m in &c.models{let name=m.id.split_once('/').map(|(a,_)|a).unwrap_or("未分组");groups.entry(name.into()).or_default().push(m.clone());}
        for (name,models) in groups{let mut sub=c.clone();sub.id=format!("magpie:{name}");let display=match name.as_str(){"codex"=>"ChatGPT","agy-tui"=>"Antigravity","xingchiapi"=>"星驰","codearts"=>"CodeArts","doubao"=>"豆包","opencode-zen-free"=>"OpenCode Zen Free",_=>name.as_str()};sub.name=format!("Magpie · {display}");sub.provider=name.clone();let brand=crate::branding::channel_brand(&sub.id,&sub.provider,&sub.name);sub.brand=brand.slug.into();sub.brand_mono=brand.mono;sub.models=models;if let Some(v)=p.channels.get(&sub.id){sub.enabled=v.enabled;}out.push(sub);}
    }out.insert(0,c);out
}
pub fn parse_models(v:&Value,source:&str,provider:&str)->Vec<Model>{
    let items=v.as_array().or_else(||v["data"].as_array()).or_else(||v["models"].as_array());let mut result=vec![];
    for x in items.into_iter().flatten().take(512){let Some(id)=x.as_str().or_else(||x["id"].as_str()).or_else(||x["name"].as_str()) else{continue};if id.is_empty()||id.len()>256||id.chars().any(char::is_control){continue;}
        let mut m=raw_model(id,source);
        // Only objects carry a friendly display name; bare-string catalogues keep the id.
        if x.is_object(){m.name=x["displayName"].as_str().or_else(||x["display_name"].as_str()).unwrap_or(id).into();}
        let brand=crate::branding::model_brand(&m.id,&m.name,provider);m.brand=brand.slug.into();m.brand_mono=brand.mono;
        let mut seen=std::collections::BTreeSet::new();
        let mut add=|m:&mut Model,value:&str,desc:&str|{let value=value.trim();if !value.is_empty()&&value.len()<=64&&!value.chars().any(char::is_control)&&seen.insert(value.to_string()){m.efforts.push(Effort{value:value.into(),description:desc.chars().take(256).collect(),label:crate::branding::effort_label(value).into()});}};
        // Structured effort objects (OpenAI / Codex app-server style).
        if let Some(es)=x["supportedReasoningEfforts"].as_array().or_else(||x["reasoning_efforts"].as_array()){for e in es.iter().take(32){if let Some(value)=e.as_str().or_else(||e["reasoningEffort"].as_str()).or_else(||e["effort"].as_str()).or_else(||e["value"].as_str()){add(&mut m,value,e["description"].as_str().unwrap_or(""));}}}
        // Magpie gateway: `supported_reasoning_levels` = [{ "effort": "low" }, ...]
        if let Some(es)=x["supported_reasoning_levels"].as_array(){for e in es.iter().take(32){if let Some(value)=e["effort"].as_str().or_else(||e.as_str()){add(&mut m,value,e["description"].as_str().or_else(||e["label"].as_str()).unwrap_or(""));}}}
        // Magpie gateway: `reasoning_levels` = ["none","low",...]
        if let Some(es)=x["reasoning_levels"].as_array(){for e in es.iter().take(32){if let Some(value)=e.as_str(){add(&mut m,value,"");}}}
        if !m.efforts.is_empty(){m.effort_source=source.into();m.default_effort=x["defaultReasoningEffort"].as_str().or_else(||x["default_effort"].as_str()).filter(|e|m.efforts.iter().any(|x|x.value==*e)).map(str::to_owned);}
        if !result.iter().any(|old:&Model|old.id==m.id){result.push(m);}
    }result
}
/// Parse `agy models` output: tab-separated `模型ID\t显示名` rows (a `Fetching…`
/// banner may precede them). The reasoning level is read from a trailing
/// low/medium/high/xhigh token in the display name `(...)` or the model-id suffix.
pub fn parse_agy_models(output:&str)->Vec<Model>{
    // `agy --help` exposes none|low|medium|high|xhigh|max; keep the official
    // suffixes recognized so a row is never silently stripped of its level.
    const LEVELS:[&str;6]=["xhigh","high","medium","low","none","max"];
    let mut result:Vec<Model>=vec![];
    for line in output.lines(){
        let line=line.trim_end_matches(['\r',' ']);
        if line.is_empty(){continue;}
        let mut parts=line.split('\t');
        let id=parts.next().unwrap_or("").trim();
        let display=parts.next().unwrap_or(id).trim();
        if id.is_empty()||id.len()>256||id.chars().any(char::is_control){continue;}
        // A banner/prose line has no tab and its "id" equals the whole line.
        if display==id&&id.contains(' '){continue;}
        let mut m=raw_model(id,"agy models");m.name=display.to_string();
        let lower=display.to_ascii_lowercase();
        let level=LEVELS.iter().find(|l|lower.contains(&format!("({l})"))).copied().or_else(||{let idl=id.to_ascii_lowercase();LEVELS.iter().find(|l|idl.ends_with(&format!("-{l}"))||idl.ends_with(&format!("_{l}"))).copied()});
        let brand=crate::branding::model_brand(&m.id,&m.name,"agy");m.brand=brand.slug.into();m.brand_mono=brand.mono;
        if let Some(level)=level{m.efforts.push(Effort{value:level.into(),description:String::new(),label:crate::branding::effort_label(level).into()});m.default_effort=Some(level.into());m.effort_source="agy models 显示名/ID 后缀".into();}
        if !result.iter().any(|old:&Model|old.id==m.id){result.push(m);}
    }
    result
}
pub fn find_executable(name:&str,manual:&str)->Option<String>{
    if !manual.is_empty(){let p=Path::new(manual);return (p.is_absolute()&&p.is_file()&&allowed_executable(p)).then(||p.to_string_lossy().into());}
    let mut dirs:Vec<PathBuf>=std::env::split_paths(&std::env::var_os("PATH").unwrap_or_default()).collect();
    if let Some(a)=std::env::var_os("APPDATA"){dirs.push(PathBuf::from(a).join("npm"));}if let Some(u)=std::env::var_os("USERPROFILE"){dirs.push(PathBuf::from(u).join(".local/bin"));}
    for d in dirs{for ext in if cfg!(windows){vec![".exe",".cmd",".bat"]}else{vec![""]}{let p=d.join(format!("{name}{ext}"));if p.is_file(){return Some(p.to_string_lossy().into());}}}None
}
fn allowed_executable(p:&Path)->bool{!cfg!(windows)||p.extension().and_then(|x|x.to_str()).is_some_and(|e|["exe","cmd","bat"].contains(&e.to_ascii_lowercase().as_str()))}
fn command(path:&str)->Result<Command,String>{
    let mut c=if cfg!(windows)&&Path::new(path).extension().and_then(|x|x.to_str()).is_some_and(|e|e.eq_ignore_ascii_case("cmd")||e.eq_ignore_ascii_case("bat")){
        // Resolve npm shims to their installed native binary / JS entry. Never
        // interpolate model or prompt strings into cmd.exe shell syntax.
        let dir=Path::new(path).parent().ok_or("CLI路径无效")?;let native=dir.join("node_modules/@openai/codex/node_modules/@openai/codex-win32-x64/vendor/x86_64-pc-windows-msvc/bin/codex.exe");
        if Path::new(path).file_stem().is_some_and(|s|s=="codex")&&native.is_file(){Command::new(native)}else{return Err("请指定CLI原生.exe路径；不经shell执行未受信任批处理".into());}
    }else{Command::new(path)};
    // CLI task execution cannot mutate this project's source tree simply by
    // inheriting its working directory. Context is delivered as prompt data.
    c.current_dir(std::env::temp_dir());
    c.kill_on_drop(true).stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::null());
    #[cfg(windows)]{c.creation_flags(0x08000000);}
    Ok(c)
}
async fn run(path:&str,args:&[String],stdin:Option<&[u8]>,limit:Duration)->Result<String,String>{
    let mut cmd=command(path)?;cmd.args(args);let mut child=cmd.spawn().map_err(|_|"启动CLI失败；检查路径和权限")?;
    let mut tree=ProcessTree(child.id());
    let result=tokio::time::timeout(limit,async {let mut input=child.stdin.take().ok_or("CLI标准输入不可用")?;if let Some(b)=stdin{input.write_all(b).await.map_err(|_|"CLI输入失败")?;}drop(input);let mut b=vec![];child.stdout.take().ok_or("CLI标准输出不可用")?.take(OUTPUT_LIMIT+1).read_to_end(&mut b).await.map_err(|_|"CLI输出读取失败")?;if b.len()>OUTPUT_LIMIT as usize{return Err("CLI输出超过4MiB上限".into());}let status=child.wait().await.map_err(|_|"CLI等待失败")?;if !status.success(){return Err(format!("CLI退出码 {:?}；检查登录/模型/命令支持（诊断原文不回显）",status.code()));}String::from_utf8(b).map_err(|_|"CLI输出不是UTF-8".into())}).await;
    match result{Ok(r)=>{if child.id().is_none(){tree.0=None;}r},Err(_)=>{drop(tree);let _=child.kill().await;Err("CLI探测/任务超时，进程已终止".into())}}
}
struct ProcessTree(Option<u32>);
impl Drop for ProcessTree {fn drop(&mut self){
    #[cfg(windows)] if let Some(id)=self.0 {use std::os::windows::process::CommandExt;let _=std::process::Command::new("taskkill.exe").args(["/PID",&id.to_string(),"/T","/F"]).creation_flags(0x08000000).stdout(Stdio::null()).stderr(Stdio::null()).status();}
}}
async fn rpc(child:&mut Child,reader:&mut BufReader<tokio::process::ChildStdout>,id:u64,method:&str,params:Value)->Result<Value,String>{
    child.stdin.as_mut().ok_or("Codex输入不可用")?.write_all(format!("{}\n",json!({"id":id,"method":method,"params":params})).as_bytes()).await.map_err(|_|"Codex请求失败")?;
    for _ in 0..256 {let mut line=String::new();let n=reader.read_line(&mut line).await.map_err(|_|"Codex目录读取失败")?;if n==0||line.len()>OUTPUT_LIMIT as usize{return Err("Codex目录连接已结束或超过上限".into());}if let Ok(v)=serde_json::from_str::<Value>(&line){if v["id"]==id{if v.get("error").is_some(){return Err("Codex目录协议返回错误".into());}return Ok(v["result"].clone());}}}Err("Codex协议通知超过上限".into())
}
async fn codex_catalogue(path:&str)->Result<(Vec<Model>,bool),String>{
    let mut cmd=command(path)?;cmd.args(["app-server","--listen","stdio://"]);let mut child=cmd.spawn().map_err(|_|"Codex app-server启动失败")?;let tree=ProcessTree(child.id());let stdout=child.stdout.take().ok_or("Codex目录输出不可用")?;let mut reader=BufReader::new(stdout);
    let result=tokio::time::timeout(Duration::from_secs(12),async{
        rpc(&mut child,&mut reader,1,"initialize",json!({"clientInfo":{"name":"yanban_registry","version":crate::VERSION},"capabilities":{"experimentalApi":true}})).await?;
        child.stdin.as_mut().unwrap().write_all(b"{\"method\":\"initialized\",\"params\":{}}\n").await.map_err(|_|"Codex初始化失败")?;
        let mut models=vec![];let mut cursor:Option<String>=None;for n in 0..8{let v=rpc(&mut child,&mut reader,2+n,"model/list",json!({"includeHidden":false,"cursor":cursor})).await?;models.extend(parse_models(&v,"codex app-server model/list · supportedReasoningEfforts","openai"));cursor=v["nextCursor"].as_str().map(str::to_owned);if cursor.is_none(){break;}}
        let account=rpc(&mut child,&mut reader,20,"account/read",json!({"refreshToken":false})).await?;let login=account["requiresOpenaiAuth"]==false||!account["account"].is_null();Ok((models,login))
    }).await.map_err(|_|"Codex模型目录超时12秒".to_string()).and_then(|r|r);drop(tree);let _=child.kill().await;result
}
pub fn parse_codex_exec_reply(output:&str)->String{
    let mut answer=String::new();
    for line in output.lines(){if let Ok(x)=serde_json::from_str::<Value>(line){if x["type"]=="item.completed"&&x["item"]["type"]=="agent_message"{answer=x["item"]["text"].as_str().unwrap_or("").to_string();}}}
    answer
}
/// Run the official Codex CLI for a non-interactive, read-only probe reply.
/// The product credentials are never passed as arguments or logged.
pub async fn codex_cli_reply(prompt:&str,model:&str,effort:&str,limit:Duration)->Result<String,String>{
    #[cfg(target_os="android")] {let _=(prompt,model,effort,limit);return Err("Android 沙箱无法启动桌面 Codex CLI 探针".into());}
    #[cfg(not(target_os="android"))] {
        if prompt.is_empty()||prompt.len()>4096{return Err("探针提示长度无效".into());}
        if model.is_empty()||model.len()>128||model.chars().any(char::is_control){return Err("探针模型无效".into());}
        if !["low","medium","high","xhigh","max","ultra","persistent"].contains(&effort){return Err("探针思考等级无效".into());}
        let path=find_executable("codex","").ok_or("未找到官方 Codex CLI")?;
        let args=vec!["exec".into(),"--json".into(),"--skip-git-repo-check".into(),"--sandbox".into(),"read-only".into(),"--model".into(),model.into(),"-c".into(),format!("model_reasoning_effort=\"{effort}\"") ,"-".into()];
        let output=run(&path,&args,Some(prompt.as_bytes()),limit).await?;
        let answer=parse_codex_exec_reply(&output);
        let answer=answer.trim();
        if answer.is_empty(){return Err("Codex CLI 未返回有效探针回复".into());}
        Ok(answer.to_string())
    }
}
#[cfg(test)] mod tests{
    use super::*;
    #[test] fn source_levels_are_not_translated(){let v=json!({"data":[{"id":"a","supportedReasoningEfforts":[{"reasoningEffort":"xhigh","description":"Original"},{"reasoningEffort":"ultra"}]},{"id":"b"}]});let m=parse_models(&v,"source","");assert_eq!(m[0].efforts[0].value,"xhigh");assert_eq!(m[0].efforts[0].label,"极高");assert_eq!(m[0].efforts[0].description,"Original");assert!(m[1].efforts.is_empty());}
    #[test] fn invented_effort_rejected_per_channel(){let c=definition("magpie:a","a","a","chat","gateway");let m=raw_model("gpt","models");assert!(validate_effort(&c,&m,Some("max")).is_err());assert!(validate_effort(&c,&m,None).is_ok());}
    #[test] fn xingchi_uses_persistent_and_keeps_other_source_levels_untouched(){let c=definition("xingchi","x","x","responses","star");let m=raw_model("x","x");assert!(validate_effort(&c,&m,Some("persistent")).is_err());let mut fixed=m.clone();fixed.efforts.push(Effort{value:"persistent".into(),description:String::new(),label:"持续".into()});assert!(validate_effort(&c,&fixed,Some("persistent")).is_ok());assert!(validate_effort(&c,&fixed,Some("max")).is_err());let source=json!({"data":[{"id":"cli-model","supportedReasoningEfforts":[{"reasoningEffort":"max"},{"reasoningEffort":"xhigh"}]}]});let parsed=parse_models(&source,"cli source","openai");assert_eq!(parsed[0].efforts.iter().map(|e|e.value.as_str()).collect::<Vec<_>>(),["max","xhigh"]);assert_eq!(parsed[0].brand,"openai");}
    #[test] fn model_ids_deduplicated_and_bounded(){assert_eq!(parse_models(&json!(["a","a","b","bad\nvalue"]),"x","").len(),2);}
    #[test] fn magpie_reasoning_levels_are_parsed_from_gateway_fields(){
        // Real /v1/models shape: display_name + reasoning_levels + supported_reasoning_levels.
        let v=json!({"data":[{"id":"codearts/deepseek-v4.1-flash-1017","display_name":"DeepSeek V4.1 Flash 1017",
            "reasoning_levels":["none","low","medium","high","xhigh","max"],
            "supported_reasoning_levels":[{"effort":"none"},{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}]}]});
        let m=parse_models(&v,"magpie","codearts");assert_eq!(m.len(),1);assert_eq!(m[0].brand,"deepseek");assert_eq!(m[0].efforts[0].label,"无");
        assert_eq!(m[0].name,"DeepSeek V4.1 Flash 1017");
        assert_eq!(m[0].efforts.iter().map(|e|e.value.as_str()).collect::<Vec<_>>(),["none","low","medium","high","xhigh","max"]);
        // "max" from source is accepted; an invented level is not.
        let c=definition("magpie","m","Magpie","chat","gateway");
        assert!(validate_effort(&c,&m[0],Some("max")).is_ok());
        assert!(validate_effort(&c,&m[0],Some("persistent")).is_err());
    }
    #[test] fn agy_text_catalogue_extracts_effort_from_suffix(){
        let out="Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\ngemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\ngemini-4-neon-low\tGemini 4 Neon (Low)\ngemini-pro-orchestrator-neon\tOrchestrator (Neon)\nclaude-opus-5-5-medium\tClaude Opus 5.5 (Medium)\n";
        let m=parse_agy_models(out);
        assert_eq!(m.len(),5,"banner line must be skipped, model rows kept");
        assert_eq!(m[0].id,"gemini-4-neon-high");assert_eq!(m[0].name,"Gemini 4 Neon (High)");assert_eq!(m[0].efforts[0].value,"high");
        assert_eq!(m[1].efforts[0].value,"xhigh");
        assert_eq!(m[2].efforts[0].value,"low");
        assert!(m[3].efforts.is_empty(),"orchestrator-neon has no level suffix");
        assert_eq!(m[4].efforts[0].value,"medium");
    }
    #[test] fn agy_none_and_max_levels_are_kept_from_official_suffix(){
        let m=parse_agy_models("gemini-4-neon-none\tGemini 4 Neon (None)\ngemini-4-neon-max\tGemini 4 Neon (Max)\n");
        assert_eq!(m.len(),2);
        assert_eq!(m[0].efforts[0].value,"none");
        assert_eq!(m[1].efforts[0].value,"max");
    }
    #[tokio::test] async fn unconfigured_channels_cannot_execute(){let d=std::env::temp_dir().join(format!("yanban-registry-{}",std::process::id()));let h=Hub::new(Arc::new(Store::open(d.clone()).unwrap()));assert!(h.validate("antigravity-agy","invented",None).is_err());std::fs::remove_dir_all(d).unwrap();}
    #[test] fn custom_provider_becomes_chat_channel_and_uses_its_endpoint(){
        let cp=crate::settings::CustomProvider{id:"my-endpoint".into(),name:"我的端点".into(),kind:"chat".into(),endpoint:"http://127.0.0.1:9999/v1".into(),key_env:String::new(),icon:"cloud".into()};
        let defs=custom_definitions(std::slice::from_ref(&cp));assert_eq!(defs.len(),1);
        assert_eq!(defs[0].id,"my-endpoint");assert_eq!(defs[0].kind,"chat");assert_eq!(defs[0].name,"我的端点");
        let mut p=Settings::default();p.custom_channels.push(cp);
        // endpoint() must resolve from the CustomProvider itself (local → no key needed).
        let (url,key)=endpoint(&defs[0],&p,&DiscoveryContext::default()).unwrap();
        assert_eq!(url,"http://127.0.0.1:9999/v1");assert!(key.is_none());
    }
    #[test] fn custom_provider_ids_are_validated(){
        let mut p=Settings::default();
        p.custom_channels.push(crate::settings::CustomProvider{id:"xingchi".into(),name:"x".into(),kind:"chat".into(),endpoint:"http://127.0.0.1:1/v1".into(),key_env:String::new(),icon:"cloud".into()});
        assert!(p.validate().is_err(),"id must not collide with builtin");
        p.custom_channels[0].id="my-p".into();p.custom_channels[0].endpoint="https://user:pw@host/v1".into();
        assert!(p.validate().is_err(),"inline credentials must be rejected");
        p.custom_channels[0].endpoint="https://api.example.com/v1".into();
        assert!(p.validate().is_ok());
    }
    #[cfg(windows)]
    #[tokio::test] async fn cli_timeout_terminates_and_suppresses_raw_diagnostics(){
        let path="C:/Windows/System32/WindowsPowerShell/v1.0/powershell.exe";
        let args=vec!["-NoProfile".into(),"-NonInteractive".into(),"-Command".into(),"Start-Sleep -Seconds 30".into()];let start=std::time::Instant::now();let r=run(path,&args,None,Duration::from_millis(250)).await;assert!(r.unwrap_err().contains("超时"));assert!(start.elapsed()<Duration::from_secs(5));
        let args=vec!["-NoProfile".into(),"-NonInteractive".into(),"-Command".into(),"Write-Error 'private-value';exit 2".into()];let e=run(path,&args,None,Duration::from_secs(5)).await.unwrap_err();assert!(!e.contains("private-value"));
    }
    #[test] fn codex_exec_json_reply_is_extracted_without_diagnostics(){
        let sample="{\"type\":\"item.completed\",\"item\":{\"type\":\"error\",\"message\":\"ignored\"}}\n{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"YB-RESTART-1234abcd\"}}\n";
        assert_eq!(parse_codex_exec_reply(sample),"YB-RESTART-1234abcd");
        assert_eq!(parse_codex_exec_reply("{\"type\":\"turn.completed\"}"),"");
    }
}
