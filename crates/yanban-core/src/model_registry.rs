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
pub struct Effort {pub value:String,pub description:String}
#[derive(Clone,Debug,Serialize,Deserialize)]
pub struct Model {pub id:String,pub name:String,pub efforts:Vec<Effort>,pub default_effort:Option<String>,pub effort_source:String,
    /// Source-reported provider/owner for this model (Magpie splits its gateway
    /// catalogue by this field). Never inferred from a model's display name.
    #[serde(default)] pub provider:String,
    /// Lobehub icon key matched from the source-reported provider/model family.
    #[serde(default)] pub brand_icon:String,
    /// Only true when the source explicitly advertises Fast mode (or the
    /// channel's own catalogue contract does, e.g. Codex GPT/o models).
    #[serde(default)] pub supports_fast:bool,
    /// Source-reported or user-configured context window / max output.
    #[serde(default)] pub context_window:Option<u64>,
    #[serde(default)] pub max_output:Option<u64>}
#[derive(Clone,Debug,Serialize,Deserialize)]
pub struct Channel {
    pub id:String,pub name:String,pub provider:String,pub kind:String,pub icon:String,
    pub enabled:bool,pub executable:Option<String>,pub path_source:String,pub version:Option<String>,
    pub status:String,pub detail:String,pub guidance:String,pub catalogue_source:String,pub models:Vec<Model>,pub checked_at_ms:u64,
    /// Computed availability for the UI/MCP: user-enabled AND really connected
    /// AND carries at least one model. Never true for an empty channel.
    #[serde(default)] pub usable:bool,
    /// User-defined provider wire protocol (empty for built-in channels).
    #[serde(default)] pub wire_protocol:String,
}
impl Channel {
    pub fn usable(&self)->bool{self.enabled&&self.status=="available"&&!self.models.is_empty()}
    pub fn recompute_usable(&mut self){self.usable=self.usable()}
}
#[derive(Clone,Debug,Default,Serialize,Deserialize)]
pub struct Snapshot {pub schema_version:u32,pub channels:Vec<Channel>,pub checked_at_ms:u64}
#[derive(Clone,Debug,Serialize)]
pub struct CatalogModel {
    pub provider:String,
    pub model_id:String,
    pub display_name:String,
    pub brand_icon:String,
    pub thinking_levels:Vec<String>,
    pub thinking_descriptions:Vec<String>,
    pub default_thinking_level:Option<String>,
    pub supports_fast:bool,
    #[serde(default)] pub context_window:Option<u64>,
    #[serde(default)] pub max_output:Option<u64>,
}
#[derive(Clone,Debug,Serialize)]
pub struct CatalogChannel {
    pub id:String,
    pub name:String,
    pub provider:String,
    pub kind:String,
    pub icon:String,
    pub enabled:bool,
    pub usable:bool,
    pub status:String,
    pub status_label:String,
    pub detail:String,
    pub guidance:String,
    pub model_count:usize,
    pub models:Vec<CatalogModel>,
    pub checked_at_ms:u64,
}
#[derive(Clone,Debug,Serialize)]
pub struct ModelCatalog {
    pub schema_version:u32,
    pub checked_at_ms:u64,
    pub ttl_ms:u64,
    pub channels:Vec<CatalogChannel>,
}
pub const CATALOG_TTL_MS:u64=300_000;
pub fn status_label(status:&str)->&'static str{
    match status {"available"=>"可用","unconfigured"=>"未配置","not_installed"=>"未安装","not_logged_in"=>"未登录","timeout"=>"超时","command_failed"=>"探测失败","installed_unchecked"=>"已安装 · 未检查登录","error"=>"探测失败","blocked"=>"不可用","unavailable"=>"不可用","unsupported"=>"不支持","platform_blocked"=>"平台不支持",_=>"未知"}
}
#[derive(Clone,Default)]
pub struct DiscoveryContext {pub xingchi_endpoint:String,pub xingchi_key:Option<String>,pub xingchi_model:String,pub magpie:Option<crate::magpie::MagpieConfig>,pub provider_env:BTreeMap<String,BTreeMap<String,String>>}
pub struct Hub {pub settings:Arc<Store>,snapshot:Mutex<Snapshot>,refresh:tokio::sync::Mutex<()>,pub redaction:Arc<crate::redaction::RedactionHub>}
/// Map a source-reported provider/model family to a bundled lobehub icon key.
/// `explicit` is only accepted when it is a plain icon key (filesystem paths
/// from usage logs are not used as model icons).
pub fn brand_icon_for(provider:&str,model_id:&str,display_name:&str,explicit:Option<&str>)->String{
    if let Some(key)=explicit.map(str::trim).filter(|k|!k.is_empty()&&k.len()<=40&&k.chars().all(|c|c.is_ascii_alphanumeric()||c=='-'||c=='_')){return key.to_ascii_lowercase();}
    let text=format!("{} {} {}",provider,model_id,display_name).to_ascii_lowercase();
    let rules:[(&str,&[&str]);19]=[
        ("codearts",&["codearts","huawei","华为"]),
        ("claude",&["claude","anthropic","opus","sonnet","haiku","fable"]),
        ("gemini",&["gemini","google","palm"]),
        ("deepseek",&["deepseek","深度求索"]),
        ("kimi",&["kimi","moonshot","月之暗面"]),
        ("qwen",&["qwen","通义","alibaba","dashscope","bailian","百炼"]),
        ("grok",&["grok","xai"]),
        ("doubao",&["doubao","豆包","volcengine","火山","bytedance"]),
        ("workbuddy",&["workbuddy"]),
        ("opencode",&["opencode"]),
        ("antigravity",&["antigravity","agy"]),
        ("muse",&["muse"]),
        ("openai",&["openai","chatgpt","gpt","codex","o1","o3","o4"]),
        ("minimax",&["minimax"]),
        ("zhipu",&["zhipu","glm","智谱"]),
        ("hunyuan",&["hunyuan","混元","tencent"]),
        ("baidu",&["baidu","qianfan","千帆","ernie","文心"]),
        ("siliconflow",&["siliconflow","硅基流动"]),
        ("ollama",&["ollama"]),
    ];
    for (key,needles) in rules{if needles.iter().any(|n|text.contains(n)){return key.into();}}
    if text.contains("lm studio")||text.contains("lmstudio"){return "lmstudio".into();}
    "default".into()
}
fn source_supports_fast(v:&Value)->bool{
    for key in ["supports_fast","supportsFast","fast","is_fast","fast_mode"]{
        if let Some(b)=v[key].as_bool(){return b;}
    }
    v["capabilities"]["fast"].as_bool().or_else(||v["capabilities"]["supports_fast"].as_bool()).unwrap_or(false)
}
fn inferred_supports_fast(provider:&str,model_id:&str,explicit:bool)->bool{
    if explicit{return true;}
    let provider=provider.to_ascii_lowercase();
    let model=model_id.to_ascii_lowercase();
    let openai_like=provider=="openai"||provider=="codex"||provider=="chatgpt"||provider=="openai-codex";
    openai_like&&(model.contains("gpt")||model.contains("codex")||model.starts_with("o3")||model.starts_with("o4"))
}
fn raw_model(id:&str,source:&str)->Model{Model{id:id.into(),name:id.into(),efforts:vec![],default_effort:None,effort_source:format!("{source} 未提供等级"),provider:String::new(),brand_icon:String::new(),supports_fast:false,context_window:None,max_output:None}}
fn definition(id:&str,name:&str,provider:&str,kind:&str,icon:&str)->Channel{Channel{id:id.into(),name:name.into(),provider:provider.into(),kind:kind.into(),icon:icon.into(),enabled:false,executable:None,path_source:if kind=="cli"{"自动发现"}else{"网络服务，无本地可执行文件要求"}.into(),version:None,status:"unconfigured".into(),detail:"尚未探测".into(),guidance:"在设置中探测并配置此通道".into(),catalogue_source:String::new(),models:vec![],checked_at_ms:0,usable:false,wire_protocol:String::new()}}
pub fn definitions()->Vec<Channel>{
    let mut v=vec![definition("xingchi","星驰直连","星驰","responses","star"),definition("magpie","Magpie","Magpie","chat","gateway"),definition("codex-cli","ChatGPT · Codex CLI","OpenAI","cli","codex"),definition("antigravity-agy","Antigravity · agy","Google","cli","orbit"),definition("claude-code","Claude Code","Anthropic","cli","spark"),definition("workbuddy","WorkBuddy","腾讯","cli","grid")];
    for (id,n) in [("deepseek","DeepSeek"),("dashscope","通义 · 百炼"),("volcengine","豆包 · 火山"),("zhipu","智谱"),("kimi","Kimi"),("minimax","MiniMax"),("hunyuan","腾讯混元"),("qianfan","百度千帆"),("siliconflow","硅基流动")] {v.push(definition(id,n,n,"chat","cloud"));}
    v.push(definition("ollama","Ollama","本地服务","ollama","local"));v.push(definition("lmstudio","LM Studio","本地服务","chat","local"));v
}
/// Map user-defined providers (five wire protocols) into discoverable channels.
/// Their endpoint/key_env/protocol live on the CustomProvider itself.
pub fn custom_definitions(list:&[crate::settings::CustomProvider])->Vec<Channel>{
    list.iter().map(|cp|{let mut c=definition(&cp.id,&cp.name,&cp.name,"chat",if cp.icon.is_empty(){"cloud"}else{cp.icon.as_str()});c.wire_protocol=cp.protocol.clone();c}).collect()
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
    /// 默认使用仅内存映射的脱敏引擎；桌面壳用 `with_redaction` 注入带 redaction_log 的实例。
    pub fn new(settings:Arc<Store>)->Arc<Self>{Self::with_redaction(settings,crate::redaction::RedactionHub::memory())}
    pub fn with_redaction(settings:Arc<Store>,redaction:Arc<crate::redaction::RedactionHub>)->Arc<Self>{Arc::new(Self{settings,snapshot:Mutex::new(Snapshot{schema_version:1,channels:definitions(),checked_at_ms:0}),refresh:tokio::sync::Mutex::new(()),redaction})}

    /// 对出站模型输入执行强制脱敏；失败时返回固定错误，调用方必须拦截发送。
    fn redact_input(&self,task_id:u64,input:&Value)->Result<(Value,Arc<crate::redaction::Session>,u64),String>{
        let (key,session)=self.redaction.begin(task_id).map_err(|_|crate::redaction::REDACTION_FAILED.to_string())?;
        let (redacted,counts)=session.redact_value(input).map_err(|_|crate::redaction::REDACTION_FAILED.to_string())?;
        self.redaction.log_counts(&counts);
        Ok((redacted,session,key))
    }
    pub fn snapshot(&self)->Result<Snapshot,String>{
        let mut s=self.snapshot.lock().map_err(|_|"模型注册表不可用")?.clone();let p=self.settings.get()?;
        let builtin:std::collections::BTreeSet<String>=definitions().into_iter().map(|c|c.id).collect();
        let custom_ids:std::collections::BTreeSet<String>=p.custom_channels.iter().map(|c|c.id.clone()).collect();
        // Keep built-in channels (+ magpie subgroups) and live custom ids; drop deleted customs.
        s.channels.retain(|c|c.id.starts_with("magpie:")||builtin.contains(&c.id)||custom_ids.contains(&c.id));
        // Surface newly added custom providers immediately, before the next discovery.
        for cp in &p.custom_channels {if !s.channels.iter().any(|c|c.id==cp.id){let mut c=definition(&cp.id,&cp.name,&cp.name,"chat",if cp.icon.is_empty(){"cloud"}else{cp.icon.as_str()});c.wire_protocol=cp.protocol.clone();c.detail="尚未探测".into();s.channels.push(c);}}
        for c in &mut s.channels {if let Some(x)=p.channels.get(&c.id){c.enabled=x.enabled;}else if custom_ids.contains(&c.id){c.enabled=c.enabled||c.status=="available";}c.recompute_usable();}
        Ok(s)
    }
    pub fn catalog(&self)->Result<ModelCatalog,String>{
        let s=self.snapshot()?;
        let mut channels=Vec::new();
        for c in &s.channels{
            let mut models=Vec::new();
            for m in &c.models{
                let provider=if m.provider.is_empty(){c.provider.clone()}else{m.provider.clone()};
                let brand=if m.brand_icon.is_empty(){brand_icon_for(&provider,&m.id,&m.name,Some(&c.icon))}else{m.brand_icon.clone()};
                models.push(CatalogModel{
                    provider,
                    model_id:m.id.clone(),
                    display_name:if m.name.is_empty(){m.id.clone()}else{m.name.clone()},
                    brand_icon:brand,
                    thinking_levels:m.efforts.iter().map(|e|e.value.clone()).collect(),
                    thinking_descriptions:m.efforts.iter().map(|e|e.description.clone()).collect(),
                    default_thinking_level:m.default_effort.clone(),
                    supports_fast:inferred_supports_fast(&c.provider,&m.id,m.supports_fast),
                    context_window:m.context_window,
                    max_output:m.max_output,
                });
            }
            channels.push(CatalogChannel{
                id:c.id.clone(),name:c.name.clone(),provider:c.provider.clone(),kind:c.kind.clone(),icon:c.icon.clone(),
                enabled:c.enabled,usable:c.usable(),status:c.status.clone(),status_label:status_label(&c.status).into(),
                detail:c.detail.clone(),guidance:c.guidance.clone(),model_count:models.len(),models,checked_at_ms:c.checked_at_ms,
            });
        }
        Ok(ModelCatalog{schema_version:1,checked_at_ms:s.checked_at_ms,ttl_ms:CATALOG_TTL_MS,channels})
    }
    pub fn catalog_is_stale(&self)->Result<bool,String>{
        let s=self.snapshot()?;Ok(s.checked_at_ms==0||now().saturating_sub(s.checked_at_ms)>CATALOG_TTL_MS)
    }
    /// Single-flight freshness check: concurrent callers wait for one discovery
    /// and return the same catalogue instead of re-running every probe.
    pub async fn ensure_fresh(&self,context:DiscoveryContext)->Result<Snapshot,String>{
        if !self.catalog_is_stale()?{return self.snapshot();}
        {let _guard=self.refresh.lock().await;if !self.catalog_is_stale()?{return self.snapshot();}}
        self.discover(context).await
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
        channels.extend(map.into_values());
        // `enabled` is the user switch. A channel the user never touched starts
        // enabled only when discovery actually connected it and it has models;
        // an unconfigured/failed/empty channel is never presented as enabled.
        for c in &mut channels{if let Some(x)=settings.channels.get(&c.id){c.enabled=x.enabled;}else if c.status=="available"&&!c.models.is_empty(){c.enabled=true;}c.recompute_usable();}
        let s=Snapshot{schema_version:1,channels,checked_at_ms:now()};*self.snapshot.lock().map_err(|_|"模型注册表不可用")?=s.clone();Ok(s)
    }
    pub async fn chat_once(&self,id:&str,model:&str,effort:Option<&str>,input:&Value,tools:Value,context:DiscoveryContext,task_id:u64,usage:&Arc<crate::usage::Hub>,publish:impl FnMut(crate::generation::Delta)->Result<(),String>)->Result<Value,String>{
        self.validate(id,model,effort)?;let p=self.settings.get()?;let s=self.snapshot()?;let c=s.channels.iter().find(|c|c.id==id).ok_or("通道不存在")?;
        if c.kind!="chat"{return Err("此通道未提供Chat流式工具协议".into());}
        // B42：所有出站内容先本地脱敏；失败时在建立任何 HTTP 请求前返回拦截错误。
        let (redacted_input,session,redaction_key)=self.redact_input(task_id,input)?;
        let _redaction_guard=self.redaction.ephemeral_guard(redaction_key);
        let mut publish=publish;
        if let Some(cp)=p.custom_channels.iter().find(|cp|cp.id==id) {
            let protocol=crate::custom_protocol::ApiProtocol::parse(&cp.protocol)?;
            let key=if cp.key_env.is_empty(){None}else{std::env::var(&cp.key_env).ok().filter(|value|!value.is_empty())};
            let options=crate::custom_protocol::ChatOptions{streaming:cp.streaming,max_output_tokens:crate::custom_protocol::parse_token_size(&cp.max_output).unwrap_or(0),context_window:crate::custom_protocol::per_model_context(&cp.context_windows,model).or_else(||crate::custom_protocol::parse_token_size(&cp.context_window)).unwrap_or(0),route_errors:cp.route_errors.clone()};
            let mut measured=usage.begin(id,model,Some(task_id));
            let mut restorer=session.stream_restorer();
            let mut result={
                let mut restored_publish=|delta|crate::redaction::StreamRestorer::push(&mut restorer,delta).and_then(|value|publish(value));
                let mut result=crate::custom_protocol::chat(&cp.endpoint,protocol,key.as_deref(),model,effort,&redacted_input,&tools,&options,&mut restored_publish).await;
                if result.is_err()&&cp.route_errors=="retry" {
                    result=crate::custom_protocol::chat(&cp.endpoint,protocol,key.as_deref(),model,effort,&redacted_input,&tools,&options,|_|Ok(())).await;
                }
                if let Ok(delta)=restorer.flush(){if !delta.text.is_empty()||!delta.reasoning.is_empty(){let _=publish(delta);}}
                result
            };
            if let Ok(value)=&mut result {
                session.restore_value(value);
                if let Some(cost)=value["usage"]["cost"].as_f64() {
                    let minute=((now()/60000)%1440) as u32;
                    let charged=crate::custom_protocol::apply_multipliers(cost,cp.price_multiplier,cp.recharge_discount,cp.free_for_me,&cp.billing_mode,&cp.time_multiplier,minute);
                    value["usage"]["charged_cost"]=serde_json::json!(charged);
                }
            }
            let body=result.as_ref().ok();
            measured.complete(body,result.is_ok());
            return result;
        }
        let(url,key)=endpoint(c,&p,&context)?;crate::usage::safe_url(&url).map_err(|_|"模型地址无效")?;
        let mut body=json!({"model":model,"messages":crate::tool_loop::chat_input(&redacted_input)?,"stream":true,"stream_options":{"include_usage":true}});
        if tools.as_array().is_some_and(|t|!t.is_empty()){body["tools"]=tools;}
        if let Some(e)=effort{body["reasoning_effort"]=e.into();}
        crate::productivity::parameters(&mut body,false);
        let mut request=client(p.timeout_seconds)?.post(format!("{}/chat/completions",url.trim_end_matches('/'))).json(&body);
        if let Some(key)=key{request=request.bearer_auth(key);}
        let mut measured=usage.begin(id,model,Some(task_id));
        let response=request.send().await.map_err(network_error)?;
        let mut restorer=session.stream_restorer();
        let mut result=crate::generation::read_response(response,crate::generation::Protocol::Chat,|delta|crate::redaction::StreamRestorer::push(&mut restorer,delta).and_then(|value|publish(value))).await;
        if let Ok(delta)=restorer.flush(){if !delta.text.is_empty()||!delta.reasoning.is_empty(){let _=publish(delta);}}
        if let Ok(value)=&mut result {session.restore_value(value);}
        measured.complete(result.as_ref().ok(),result.is_ok());
        result
    }
    pub async fn execute(&self,id:&str,model:&str,effort:Option<&str>,input:&Value,context:DiscoveryContext,task_id:u64,usage:&Arc<crate::usage::Hub>)->Result<String,String>{
        self.validate(id,model,effort)?;let p=self.settings.get()?;let limit=Duration::from_secs(p.timeout_seconds);
        let s=self.snapshot()?;let c=s.channels.iter().find(|c|c.id==id).ok_or("通道不存在")?;
        // B42：CLI / 自定义供应商 / 普通聊天全部先脱敏再发送，失败直接拦截。
        let (redacted_input,session,redaction_key)=self.redact_input(task_id,input)?;
        let _redaction_guard=self.redaction.ephemeral_guard(redaction_key);
        let mut measured=usage.begin(id,model,Some(task_id));let mut report:Option<Value>=None;
        let result=tokio::time::timeout(limit,async {
            if c.kind=="cli" {
                let path=c.executable.as_deref().ok_or("未安装CLI")?;
                if redacted_input.as_array().is_some_and(|a|a.iter().any(|m|m["content"].is_array())){return Err("此CLI未适配图片输入，请显式选择视觉API通道".into());}
                let prompt=redacted_input.as_array().ok_or("任务上下文不是消息数组")?.iter().map(|m|format!("[{}]\n{}",m["role"].as_str().unwrap_or("user"),m["content"].as_str().unwrap_or(""))).collect::<Vec<_>>().join("\n\n");
                let mut args=match id {
                    "codex-cli"=>vec!["exec".into(),"--json".into(),"--skip-git-repo-check".into(),"--sandbox".into(),"read-only".into(),"--model".into(),model.into()],
                    "antigravity-agy"=>vec!["run".into(),"--model".into(),model.into(),"--prompt".into(),prompt.clone()],
                    _=>return Err("此CLI未提供可验证的模型目录/非交互执行接缝".into())
                };
                if let Some(e)=effort {if id=="codex-cli"{args.extend(["-c".into(),format!("model_reasoning_effort=\"{e}\"")]);}else{args.extend(["--reasoning-effort".into(),e.into()]);}}
                if id=="codex-cli"{args.push("-".into());}
                let env=crate::local_agent::channel_provider_kind(id).and_then(|kind|context.provider_env.get(kind)).cloned().unwrap_or_default();
                let output=run_with_env(path,&args,if id=="codex-cli"{Some(prompt.as_bytes())}else{None},limit,&env).await?;
                if id=="codex-cli" {
                    let mut answer=String::new();for line in output.lines(){if let Ok(x)=serde_json::from_str::<Value>(line){if x["type"]=="turn.completed"{report=Some(x.clone());}if x["type"]=="item.completed"&&x["item"]["type"]=="agent_message"{answer=x["item"]["text"].as_str().unwrap_or("").into();}}}
                    if answer.is_empty(){return Err("Codex未返回有效任务回复；检查CLI登录/提供方配置".into());}Ok(answer)
                }else{if let Ok(v)=serde_json::from_str::<Value>(&output){let text=v["text"].as_str().or_else(||v["response"].as_str()).unwrap_or("");if !text.is_empty(){return Ok(text.into());}}if output.trim().is_empty(){Err("agy未返回任务回复".into())}else{Ok(output.trim().into())}}
            } else {
                if let Some(cp)=p.custom_channels.iter().find(|cp|cp.id==id) {
                    let protocol=crate::custom_protocol::ApiProtocol::parse(&cp.protocol)?;
                    let key=if cp.key_env.is_empty(){None}else{std::env::var(&cp.key_env).ok().filter(|value|!value.is_empty())};
                    let options=crate::custom_protocol::ChatOptions{streaming:false,max_output_tokens:crate::custom_protocol::parse_token_size(&cp.max_output).unwrap_or(0),context_window:0,route_errors:cp.route_errors.clone()};
                    let mut value=crate::custom_protocol::chat(&cp.endpoint,protocol,key.as_deref(),model,effort,&redacted_input,&serde_json::json!([]),&options,|_|Ok(())).await;
                    if value.is_err()&&cp.route_errors=="retry" {
                        value=crate::custom_protocol::chat(&cp.endpoint,protocol,key.as_deref(),model,effort,&redacted_input,&serde_json::json!([]),&options,|_|Ok(())).await;
                    }
                    let mut value=value?;
                    session.restore_value(&mut value);
                    if let Some(cost)=value["usage"]["cost"].as_f64() {
                        let minute=((now()/60000)%1440) as u32;
                        value["usage"]["charged_cost"]=serde_json::json!(crate::custom_protocol::apply_multipliers(cost,cp.price_multiplier,cp.recharge_discount,cp.free_for_me,&cp.billing_mode,&cp.time_multiplier,minute));
                    }
                    report=Some(value.clone());
                    return Ok(value["choices"][0]["message"]["content"].as_str().unwrap_or("").to_string());
                }
                let (url,key)=endpoint(c,&p,&context)?;let client=client(p.timeout_seconds)?;
                let target=if c.kind=="ollama"{format!("{}/api/chat",url.trim_end_matches('/'))}else{format!("{}/chat/completions",url.trim_end_matches('/'))};
                let mut messages=redacted_input.clone();if c.kind=="ollama"{if let Some(ms)=messages.as_array_mut(){for m in ms{if let Some(parts)=m["content"].as_array(){let text=parts.iter().filter_map(|p|p["text"].as_str()).collect::<Vec<_>>().join("\n");let images=parts.iter().filter_map(|p|p["image_url"]["url"].as_str()).filter_map(|s|s.split_once(";base64,").map(|(_,b)|b.to_string())).collect::<Vec<_>>();m["content"]=text.into();m["images"]=images.into();}}}}
                let mut body=json!({"model":model,"messages":messages,"stream":false});if let Some(e)=effort{body["reasoning_effort"]=e.into();}
                let mut request=client.post(target).json(&body);if let Some(k)=key{request=request.bearer_auth(k);}
                let r=request.send().await.map_err(network_error)?;let code=r.status();if !code.is_success(){return Err(format!("模型调用 HTTP {}（响应正文不回显）",code.as_u16()));}
                let mut v=read_json(r).await?;session.restore_value(&mut v);report=Some(v.clone());v["choices"][0]["message"]["content"].as_str().or_else(||v["message"]["content"].as_str()).filter(|s|!s.trim().is_empty()).map(str::to_string).ok_or("模型回复中没有文本".into())
            }
        }).await.map_err(|_|format!("模型请求超过{}秒，已中止",p.timeout_seconds))?;
        let result=result.map(|text|session.restore_text(&text));
        measured.complete(report.as_ref(),result.is_ok());result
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
            let manual=p.channels.get(&c.id).map(|x|x.executable.as_str()).unwrap_or("");
            let kind=match c.id.as_str(){"codex-cli"=>"codex","antigravity-agy"=>"antigravity","claude-code"=>"claude",_=>"workbuddy"};
            let env=ctx.provider_env.get(kind).cloned().unwrap_or_default();
            let probe=crate::local_agent::probe_kind(kind,manual,&env).await;
            c.executable=probe.executable.clone();c.version=probe.version.clone();c.path_source=probe.path_source.clone();c.catalogue_source=probe.models_source.clone();
            c.models=probe.models.iter().map(|m|Model{id:m.id.clone(),name:m.name.clone(),efforts:m.thinking_levels.iter().zip(m.thinking_descriptions.iter()).map(|(value,description)|Effort{value:value.clone(),description:description.clone()}).collect(),default_effort:m.default_thinking_level.clone(),effort_source:probe.models_source.clone(),provider:m.provider.clone(),brand_icon:m.brand_icon.clone(),supports_fast:m.supports_fast,context_window:None,max_output:None}).collect();
            c.status=match probe.status.as_str(){"available"=>"available","not_logged_in"=>"not_logged_in","not_found"=>"not_installed","timeout"=>"timeout","command_failed"=>"command_failed","installed_unchecked"=>"installed_unchecked","unavailable"=>"unavailable",_=>"unsupported"}.into();
            c.detail=probe.detail.clone();
            return vec![c];
        }
    }
    if let Some(cp)=p.custom_channels.iter().find(|cp|cp.id==c.id) {
        let protocol=match crate::custom_protocol::ApiProtocol::parse(&cp.protocol){Ok(protocol)=>protocol,Err(error)=>{c.status="unavailable".into();c.detail=error;return vec![c];}};
        let key=if cp.key_env.is_empty(){None}else{std::env::var(&cp.key_env).ok().filter(|value|!value.is_empty())};
        let fetched=crate::custom_protocol::fetch_models(&cp.endpoint,protocol,key.as_deref()).await;
        let mut models:Vec<Model>=vec![];
        let source=format!("{} GET /models",protocol.label());
        match &fetched {
            Ok(list)=>{models=list.iter().map(|item|{let mut model=raw_model(&item.id,&source);model.name=item.name.clone();model.provider=cp.name.clone();model.brand_icon=item.brand_icon.clone();model.context_window=item.context_window;model.max_output=item.max_output;model.efforts=item.thinking_levels.iter().map(|value|Effort{value:value.clone(),description:String::new()}).collect();model.default_effort=item.default_thinking_level.clone();if !model.efforts.is_empty(){model.effort_source=format!("{source} / 模型家族能力");}model}).collect();}
            Err(_)=>models=vec![],
        }
        for id in &cp.models {
            if !models.iter().any(|model|model.id==*id) {
                let mut model=raw_model(id,"用户手动添加模型ID");
                model.provider=cp.name.clone();
                let (levels,default)=crate::custom_protocol::thinking_levels_for(id,None);
                model.efforts=levels.iter().map(|value|Effort{value:value.clone(),description:String::new()}).collect();
                model.default_effort=default;
                if !model.efforts.is_empty(){model.effort_source="模型家族能力（手动模型ID）".into();}
                model.context_window=crate::custom_protocol::per_model_context(&cp.context_windows,id).or_else(||crate::custom_protocol::parse_token_size(&cp.context_window));
                model.max_output=crate::custom_protocol::parse_token_size(&cp.max_output);
                models.push(model);
            }
        }
        for model in &mut models {
            if model.context_window.is_none(){model.context_window=crate::custom_protocol::per_model_context(&cp.context_windows,&model.id).or_else(||crate::custom_protocol::parse_token_size(&cp.context_window));}
            if model.max_output.is_none(){model.max_output=crate::custom_protocol::parse_token_size(&cp.max_output);}
        }
        if models.is_empty() {
            c.status=if fetched.is_err(){"unavailable"}else{"unconfigured"}.into();
            c.detail=match fetched {Err(error)=>format!("模型目录拉取失败：{error}；请在表单中手动填写模型ID后保存"),Ok(_)=>"服务未返回模型目录，请手动添加模型ID".into()};
            c.catalogue_source=source;
            return vec![c];
        }
        let fetched_count=match &fetched {Ok(list)=>list.len(),Err(_)=>0};
        c.models=models;
        c.status="available".into();
        c.catalogue_source=source;
        c.detail=if fetched_count>0{format!("真实目录返回{}个模型，附加手动模型{}个；协议：{}",fetched_count,cp.models.len(),protocol.label())}else{format!("目录接口不可用，使用手动模型ID（{}个）；调用时以真实响应为准；协议：{}",cp.models.len(),protocol.label())};
        return vec![c];
    }
    c.guidance="配置此通道API地址及凭据环境变量；启动本地服务后重新探测".into();
    if c.id=="ollama"||c.id=="lmstudio" {
        let manual=p.channels.get(&c.id).map(|x|x.executable.as_str()).unwrap_or("");
        if let Some(path)=find_executable(if c.id=="ollama"{"ollama"}else{"lms"},manual){
            c.executable=Some(path.clone());c.path_source=if manual.is_empty(){"本地服务CLI自动发现"}else{"手动指定本地服务CLI"}.into();
            c.version=run(&path,&["--version".into()],None,Duration::from_secs(4)).await.ok().and_then(|s|s.lines().find(|l|l.len()<180&&l.chars().any(|x|x.is_ascii_digit())).map(str::to_owned));
        }
    }
    let result=async {let (url,key)=endpoint(&c,p,ctx)?;if c.id=="xingchi"&&key.is_none(){return Err("星驰未配置授权".into());}let suffix=if c.kind=="ollama"{"api/tags"}else{"models"};c.catalogue_source=format!("GET {suffix}");let budget=if c.id=="ollama"||c.id=="lmstudio"{3}else{8};let mut req=client(budget)?.get(format!("{}/{suffix}",url.trim_end_matches('/')));if let Some(k)=key{req=req.bearer_auth(k);}let r=req.send().await.map_err(network_error)?;if !r.status().is_success(){return Err(format!("目录HTTP {}（不回显正文）",r.status().as_u16()));}let v=read_json(r).await?;c.models=parse_models(&v,&c.catalogue_source);if c.models.is_empty(){return Err("服务未返回模型目录".into());}Ok(())}.await;
    if let Err(e)=result {c.status=if e.contains("未配置")||e.contains("未导入"){"unconfigured"}else{"unavailable"}.into();c.detail=e;}else{c.status="available".into();c.detail=format!("真实目录返回{}个模型；任务连接测试单独执行",c.models.len());}
    if c.id=="xingchi" {
        // Persistent is the configured default mode for Xingchi. It is never
        // reused as an effort value for another channel.
        let served=c.models.len();
        if !c.models.iter().any(|m|m.id==ctx.xingchi_model)&&ctx.xingchi_key.is_some(){let mut m=raw_model(&ctx.xingchi_model,"星驰本机配置");m.provider="openai".into();m.brand_icon=brand_icon_for("openai",&m.id,&m.name,None);c.models.push(m);}
        if c.models.len()!=served {c.detail=format!("真实目录返回{served}个模型；另保留本机已配置模型，目录未验证");}
        for m in &mut c.models{m.efforts=vec![Effort{value:"persistent".into(),description:"星驰默认持续思考模式".into()}];m.default_effort=Some("persistent".into());m.effort_source="星驰独立Responses契约（持续模式）".into();}
    }
    // Magpie's import picks the models the user accepted (same-account
    // duplicates can be unchecked); the live catalogue must never resurface
    // those skipped IDs as selectable.
    if c.id=="magpie" {if let Some(m)=ctx.magpie.as_ref().filter(|m|!m.models.is_empty()){c.models.retain(|x|m.models.iter().any(|id|id==&x.id));}}
    let mut out=vec![];if c.id=="magpie" {
        let mut groups:BTreeMap<String,Vec<Model>>=BTreeMap::new();for m in &c.models{let name=m.id.split_once('/').map(|(a,_)|a).unwrap_or("未分组");groups.entry(name.into()).or_default().push(m.clone());}
        for (name,models) in groups{let mut sub=c.clone();sub.id=format!("magpie:{name}");sub.name=format!("Magpie · {name}");sub.provider=name.clone();sub.detail=format!("Magpie 聚合目录中的 {name} 子通道：{} 个模型",models.len());sub.models=models;if let Some(v)=p.channels.get(&sub.id){sub.enabled=v.enabled;}out.push(sub);}
    }out.insert(0,c);out
}
pub fn parse_models(v:&Value,source:&str)->Vec<Model>{
    let items=v.as_array().or_else(||v["data"].as_array()).or_else(||v["models"].as_array());let mut result=vec![];
    for x in items.into_iter().flatten().take(512){let Some(id)=x.as_str().or_else(||x["id"].as_str()).or_else(||x["name"].as_str()) else{continue};if id.is_empty()||id.len()>256||id.chars().any(char::is_control){continue;}
        let mut m=raw_model(id,source);
        // Only objects carry a friendly display name; bare-string catalogues keep the id.
        if x.is_object(){m.name=x["displayName"].as_str().or_else(||x["display_name"].as_str()).unwrap_or(id).into();}
        m.provider=x["provider"].as_str().or_else(||x["owned_by"].as_str()).or_else(||id.split_once('/').map(|(p,_)|p)).unwrap_or("").trim().to_string();
        m.supports_fast=source_supports_fast(x);
        let explicit_icon=x["brand_icon"].as_str().or_else(||x["icon"].as_str()).filter(|s|!s.contains(':'));
        m.brand_icon=brand_icon_for(&m.provider,&m.id,&m.name,explicit_icon);
        let mut seen=std::collections::BTreeSet::new();
        let mut add=|m:&mut Model,value:&str,desc:&str|{let value=value.trim();if !value.is_empty()&&value.len()<=64&&!value.chars().any(char::is_control)&&seen.insert(value.to_string()){m.efforts.push(Effort{value:value.into(),description:desc.chars().take(256).collect()});}};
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
    const LEVELS:[&str;4]=["xhigh","high","medium","low"];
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
        let mut m=raw_model(id,"agy models");m.name=display.to_string();m.provider="antigravity".into();m.brand_icon=brand_icon_for("antigravity",id,&display,None);
        let lower=display.to_ascii_lowercase();
        let level=LEVELS.iter().find(|l|lower.contains(&format!("({l})"))).copied().or_else(||{let idl=id.to_ascii_lowercase();LEVELS.iter().find(|l|idl.ends_with(&format!("-{l}"))||idl.ends_with(&format!("_{l}"))).copied()});
        if let Some(level)=level{m.efforts.push(Effort{value:level.into(),description:String::new()});m.default_effort=Some(level.into());m.effort_source="agy models 显示名/ID 后缀".into();}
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
    run_with_env(path,args,stdin,limit,&BTreeMap::new()).await
}
pub async fn run_with_env(path:&str,args:&[String],stdin:Option<&[u8]>,limit:Duration,env:&BTreeMap<String,String>)->Result<String,String>{
    let mut cmd=command(path)?;cmd.args(args);for(k,v) in env{cmd.env(k,v);}let mut child=cmd.spawn().map_err(|_|"启动CLI失败；检查路径和权限")?;
    let mut tree=ProcessTree(child.id());
    let result=tokio::time::timeout(limit,async {let mut input=child.stdin.take().ok_or("CLI标准输入不可用")?;if let Some(b)=stdin{input.write_all(b).await.map_err(|_|"CLI输入失败")?;}drop(input);let mut b=vec![];child.stdout.take().ok_or("CLI标准输出不可用")?.take(OUTPUT_LIMIT+1).read_to_end(&mut b).await.map_err(|_|"CLI输出读取失败")?;if b.len()>OUTPUT_LIMIT as usize{return Err("CLI输出超过4MiB上限".into());}let status=child.wait().await.map_err(|_|"CLI等待失败")?;if !status.success(){return Err(format!("CLI退出码 {:?}；检查登录/模型/命令支持（诊断原文不回显）",status.code()));}String::from_utf8(b).map_err(|_|"CLI输出不是UTF-8".into())}).await;
    match result{Ok(r)=>{if child.id().is_none(){tree.0=None;}r},Err(_)=>{drop(tree);let _=child.kill().await;Err("CLI探测/任务超时，进程已终止".into())}}
}
struct ProcessTree(Option<u32>);
impl Drop for ProcessTree {fn drop(&mut self){
    #[cfg(windows)] if let Some(id)=self.0 {use std::os::windows::process::CommandExt;let _=std::process::Command::new("taskkill.exe").args(["/PID",&id.to_string(),"/T","/F"]).creation_flags(0x08000000).stdout(Stdio::null()).stderr(Stdio::null()).status();}
}}
#[allow(dead_code)]
async fn rpc(child:&mut Child,reader:&mut BufReader<tokio::process::ChildStdout>,id:u64,method:&str,params:Value)->Result<Value,String>{
    child.stdin.as_mut().ok_or("Codex输入不可用")?.write_all(format!("{}\n",json!({"id":id,"method":method,"params":params})).as_bytes()).await.map_err(|_|"Codex请求失败")?;
    for _ in 0..256 {let mut line=String::new();let n=reader.read_line(&mut line).await.map_err(|_|"Codex目录读取失败")?;if n==0||line.len()>OUTPUT_LIMIT as usize{return Err("Codex目录连接已结束或超过上限".into());}if let Ok(v)=serde_json::from_str::<Value>(&line){if v["id"]==id{if v.get("error").is_some(){return Err("Codex目录协议返回错误".into());}return Ok(v["result"].clone());}}}Err("Codex协议通知超过上限".into())
}
#[allow(dead_code)]
async fn codex_catalogue(path:&str)->Result<(Vec<Model>,bool),String>{
    let mut cmd=command(path)?;cmd.args(["app-server","--listen","stdio://"]);let mut child=cmd.spawn().map_err(|_|"Codex app-server启动失败")?;let tree=ProcessTree(child.id());let stdout=child.stdout.take().ok_or("Codex目录输出不可用")?;let mut reader=BufReader::new(stdout);
    let result=tokio::time::timeout(Duration::from_secs(12),async{
        rpc(&mut child,&mut reader,1,"initialize",json!({"clientInfo":{"name":"yanban_registry","version":crate::VERSION},"capabilities":{"experimentalApi":true}})).await?;
        child.stdin.as_mut().unwrap().write_all(b"{\"method\":\"initialized\",\"params\":{}}\n").await.map_err(|_|"Codex初始化失败")?;
        let mut models=vec![];let mut cursor:Option<String>=None;for n in 0..8{let v=rpc(&mut child,&mut reader,2+n,"model/list",json!({"includeHidden":true,"cursor":cursor})).await?;models.extend(parse_models(&v,"codex app-server model/list · supportedReasoningEfforts"));cursor=v["nextCursor"].as_str().map(str::to_owned);if cursor.is_none(){break;}}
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
    #[test] fn source_levels_are_not_translated(){let v=json!({"data":[{"id":"a","supportedReasoningEfforts":[{"reasoningEffort":"xhigh","description":"Original"},{"reasoningEffort":"ultra"}]},{"id":"b"}]});let m=parse_models(&v,"source");assert_eq!(m[0].efforts[0].value,"xhigh");assert_eq!(m[0].efforts[0].description,"Original");assert!(m[1].efforts.is_empty());}
    #[test] fn invented_effort_rejected_per_channel(){let c=definition("magpie:a","a","a","chat","gateway");let m=raw_model("gpt","models");assert!(validate_effort(&c,&m,Some("max")).is_err());assert!(validate_effort(&c,&m,None).is_ok());}
    #[test] fn xingchi_uses_persistent_and_keeps_other_source_levels_untouched(){let c=definition("xingchi","x","x","responses","star");let m=raw_model("x","x");assert!(validate_effort(&c,&m,Some("persistent")).is_err());let mut fixed=m.clone();fixed.efforts.push(Effort{value:"persistent".into(),description:String::new()});assert!(validate_effort(&c,&fixed,Some("persistent")).is_ok());assert!(validate_effort(&c,&fixed,Some("max")).is_err());let source=json!({"data":[{"id":"cli-model","supportedReasoningEfforts":[{"reasoningEffort":"max"},{"reasoningEffort":"xhigh"}]}]});let parsed=parse_models(&source,"cli source");assert_eq!(parsed[0].efforts.iter().map(|e|e.value.as_str()).collect::<Vec<_>>(),["max","xhigh"]);}
    #[test] fn model_ids_deduplicated_and_bounded(){assert_eq!(parse_models(&json!(["a","a","b","bad\nvalue"]),"x").len(),2);}
    #[test] fn unconfigured_channels_are_not_marked_enabled_or_usable(){
        let d=definition("deepseek","DeepSeek","DeepSeek","chat","cloud");
        assert!(!d.enabled);assert!(!d.usable());assert_eq!(status_label("not_installed"),"未安装");assert_eq!(status_label("unavailable"),"不可用");
    }
    #[test] fn catalogue_rows_carry_source_provider_brand_and_levels(){
        let v=json!({"data":[{"id":"codearts/deepseek-v4.1-flash-1017","display_name":"DeepSeek V4.1 Flash 1017","owned_by":"codearts","reasoning_levels":["none","low","high","max"]}]});
        let m=parse_models(&v,"magpie");
        assert_eq!(m[0].provider,"codearts");
        assert_eq!(m[0].brand_icon,"codearts");
        assert_eq!(m[0].efforts.iter().map(|e|e.value.as_str()).collect::<Vec<_>>(),["none","low","high","max"]);
        assert_eq!(brand_icon_for("workbuddy","workbuddy/deepseek-v4.1-flash","DeepSeek V4.1 Flash",None),"deepseek");
        assert_eq!(brand_icon_for("codearts","codearts/x","CodeArts",None),"codearts");
    }
    #[test] fn magpie_reasoning_levels_are_parsed_from_gateway_fields(){
        // Real /v1/models shape: display_name + reasoning_levels + supported_reasoning_levels.
        let v=json!({"data":[{"id":"codearts/deepseek-v4.1-flash-1017","display_name":"DeepSeek V4.1 Flash 1017",
            "reasoning_levels":["none","low","medium","high","xhigh","max"],
            "supported_reasoning_levels":[{"effort":"none"},{"effort":"low"},{"effort":"medium"},{"effort":"high"},{"effort":"xhigh"},{"effort":"max"}]}]});
        let m=parse_models(&v,"magpie");assert_eq!(m.len(),1);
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
    #[tokio::test] async fn unconfigured_channels_cannot_execute(){let d=std::env::temp_dir().join(format!("yanban-registry-{}",std::process::id()));let h=Hub::new(Arc::new(Store::open(d.clone()).unwrap()));assert!(h.validate("antigravity-agy","invented",None).is_err());std::fs::remove_dir_all(d).unwrap();}
    #[test] fn custom_provider_becomes_chat_channel_and_uses_its_endpoint(){
        let cp=crate::settings::CustomProvider{id:"my-endpoint".into(),name:"我的端点".into(),kind:"chat".into(),endpoint:"http://127.0.0.1:9999/v1".into(),key_env:String::new(),icon:"cloud".into(),..Default::default()};
        let defs=custom_definitions(std::slice::from_ref(&cp));assert_eq!(defs.len(),1);
        assert_eq!(defs[0].id,"my-endpoint");assert_eq!(defs[0].kind,"chat");assert_eq!(defs[0].name,"我的端点");
        let mut p=Settings::default();p.custom_channels.push(cp);
        // endpoint() must resolve from the CustomProvider itself (local → no key needed).
        let (url,key)=endpoint(&defs[0],&p,&DiscoveryContext::default()).unwrap();
        assert_eq!(url,"http://127.0.0.1:9999/v1");assert!(key.is_none());
    }
    #[test] fn custom_provider_ids_are_validated(){
        let mut p=Settings::default();
        p.custom_channels.push(crate::settings::CustomProvider{id:"xingchi".into(),name:"x".into(),kind:"chat".into(),endpoint:"http://127.0.0.1:1/v1".into(),key_env:String::new(),icon:"cloud".into(),..Default::default()});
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
