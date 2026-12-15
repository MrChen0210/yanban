//! Verified vendor endpoints; credentials remain device-local references.
use serde::{Serialize,Deserialize};
#[derive(Clone,Serialize,Deserialize)]pub struct Preset{pub id:String,pub name:String,pub endpoint:String,pub docs:String,pub note:String}
pub fn presets()->Vec<Preset>{[
 ("deepseek","DeepSeek","https://api.deepseek.com/v1","https://api-docs.deepseek.com/","真实目录GET /models"),
 ("kimi","Kimi","https://api.moonshot.cn/v1","https://platform.moonshot.cn/docs/intro","中国大陆端点；模型目录以授权返回为准"),
 ("zhipu","GLM · 智谱","https://open.bigmodel.cn/api/paas/v4","https://docs.bigmodel.cn/","若目录接口不可用需使用官方模型ID测试；不虚构目录"),
 ("dashscope","通义 · 百炼","https://dashscope.aliyuncs.com/compatible-mode/v1","https://help.aliyun.com/zh/model-studio/","北京端点；其他地域需修改地址"),
 ("volcengine","豆包 · 火山方舟","https://ark.cn-beijing.volces.com/api/v3","https://www.volcengine.com/docs/82379","模型或推理接入点ID取决于账户授权"),
 ("minimax","MiniMax","https://api.minimaxi.com/v1","https://platform.minimaxi.com/docs/api-reference/text-openai-api","模型目录接口可能不提供，需官方ID实测")
 ].into_iter().map(|(id,name,endpoint,docs,note)|Preset{id:id.into(),name:name.into(),endpoint:endpoint.into(),docs:docs.into(),note:note.into()}).collect()}
pub fn get(id:&str)->Result<Preset,String>{presets().into_iter().find(|p|p.id==id).ok_or("未知供应商预设".into())}
pub fn secret_env(id:&str)->Result<String,String>{get(id)?;Ok(format!("YANBAN_PROVIDER_{}",id.to_uppercase()))}
