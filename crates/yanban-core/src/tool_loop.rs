//! Model tool protocol conversion shared by the two shells.
use crate::connectors::Tool;
use serde_json::{json, Value};
pub fn function_name(id: &str, tool: &str) -> String {
    format!(
        "yb_{}_{}",
        &crate::skills::hash(id.as_bytes())[..12],
        tool.chars().take(42).collect::<String>()
    )
}
pub fn definitions(tools: &[(String, Tool)]) -> Value {
    Value::Array(tools.iter().map(|(id,t)|json!({"type":"function","name":function_name(id,&t.name),"description":format!("{} / {}. {}",id,t.description,if t.risk()=="read"{"只读"}else{"每次操作需用户确认"}),"parameters":t.input_schema,"strict":false})).collect())
}
pub fn chat_definitions(tools:&[(String,Tool)])->Value{
    Value::Array(definitions(tools).as_array().unwrap().iter().map(|v|{let mut f=v.clone();f.as_object_mut().unwrap().remove("type");json!({"type":"function","function":f})}).collect())
}
pub fn chat_calls(body:&Value)->Vec<Value>{body["choices"][0]["message"]["tool_calls"].as_array().into_iter().flatten().map(|v|json!({"call_id":v["id"],"name":v["function"]["name"],"arguments":v["function"]["arguments"]})).collect()}
pub fn chat_input(input:&Value)->Result<Vec<Value>,String>{
    let mut messages:Vec<Value>=vec![];
    for v in input.as_array().ok_or("消息格式错误")? {
        if v["type"]=="function_call_output"{messages.push(json!({"role":"tool","tool_call_id":v["call_id"],"content":v["output"]}));}
        else if v["type"]=="function_call"{
            let call=json!({"id":v["call_id"],"type":"function","function":{"name":v["name"],"arguments":v["arguments"]}});
            if let Some(last)=messages.last_mut().filter(|m|m["role"]=="assistant"&&m["tool_calls"].is_array()){last["tool_calls"].as_array_mut().unwrap().push(call);}else{messages.push(json!({"role":"assistant","content":null,"tool_calls":[call]}));}
        }
        else if v["type"]=="message"{messages.push(json!({"role":"assistant","content":text(&json!({"output":[v]})).unwrap_or_default()}));}
        else if v["role"].is_string(){messages.push(v.clone());}
    }Ok(messages)
}
pub fn responses_input(input:&Value)->Result<Value,String>{
    let mut messages=vec![];
    for v in input.as_array().ok_or("消息格式错误")?{
        if v["role"]=="tool"{messages.push(json!({"type":"function_call_output","call_id":v["tool_call_id"],"output":v["content"]}));}
        else if v["role"]=="assistant"&&v["tool_calls"].is_array(){
            if let Some(text)=v["content"].as_str().filter(|s|!s.is_empty()){messages.push(json!({"role":"assistant","content":text}));}
            for c in v["tool_calls"].as_array().unwrap(){messages.push(json!({"type":"function_call","call_id":c["id"],"name":c["function"]["name"],"arguments":c["function"]["arguments"]}));}
        }else{let mut m=v.clone();if let Some(parts)=v["content"].as_array(){m["content"]=parts.iter().map(|p|if p["type"]=="image_url"{json!({"type":"input_image","image_url":p["image_url"]["url"]})}else{json!({"type":if v["role"]=="assistant"{"output_text"}else{"input_text"},"text":p["text"]})}).collect::<Vec<_>>().into();}messages.push(m);}
    }Ok(Value::Array(messages))
}
pub fn completed(text: &str) -> Result<Value, String> {
    for event in text.replace("\r\n", "\n").split("\n\n") {
        let data = event
            .lines()
            .filter_map(|l| l.strip_prefix("data:"))
            .map(str::trim_start)
            .collect::<Vec<_>>()
            .join("\n");
        if data.is_empty() || data == "[DONE]" {
            continue;
        }
        let v: Value = serde_json::from_str(&data).map_err(|_| "模型流 JSON 无效")?;
        match v["type"].as_str() {
            Some("response.completed") => return Ok(v["response"].clone()),
            Some("response.failed" | "response.incomplete" | "error") => {
                return Err("模型响应失败或未完成；服务端正文隐藏".into())
            }
            _ => {}
        }
    }
    Err("模型响应流在完成前结束，请重试".into())
}
pub fn text(body: &Value) -> Result<String, String> {
    let mut out = String::new();
    if let Some(s) = body["output_text"].as_str() {
        out.push_str(s);
    } else if let Some(items) = body["output"].as_array() {
        for item in items {
            if let Some(parts) = item["content"].as_array() {
                for p in parts {
                    if p["type"] == "output_text" {
                        out.push_str(p["text"].as_str().unwrap_or(""));
                    }
                }
            }
        }
    }
    if out.is_empty() {
        Err("模型响应没有最终文本".into())
    } else {
        Ok(out)
    }
}
pub fn calls(body: &Value) -> Vec<Value> {
    body["output"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|v| v["type"] == "function_call")
        .cloned()
        .collect()
}
