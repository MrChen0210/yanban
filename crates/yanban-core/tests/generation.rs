use yanban_core::generation::*;
use serde_json::json;
fn event(v:serde_json::Value)->String{format!("data: {v}\n\n")}
#[test]
fn responses_unicode_split_at_every_byte_is_incremental_and_requires_completion(){
    let stream=[event(json!({"type":"response.reasoning_summary_text.delta","delta":"来源摘要"})),event(json!({"type":"response.output_text.delta","delta":"你好🌊"}))].concat();
    let mut parser=Decoder::new(Protocol::Responses);let mut deltas=vec![];
    for b in stream.bytes(){parser.feed(&[b],|d|{deltas.push(d);Ok(())}).unwrap();}
    assert_eq!(parser.text,"你好🌊");assert_eq!(parser.reasoning,"来源摘要");assert_eq!(deltas.len(),2);assert!(parser.finish().is_err());
    let mut parser=Decoder::new(Protocol::Responses);
    parser.feed(event(json!({"type":"response.completed","response":{"output_text":"完成"}})).as_bytes(),|_|Ok(())).unwrap();
    assert_eq!(parser.finish().unwrap()["output_text"],"完成");
}
#[test]
fn chat_stream_reassembles_tool_arguments_and_usage_then_converts_feedback(){
    let pieces=[json!({"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_","function":{"name":"yb_read","arguments":"{\"path\":"}}]}}]}),json!({"choices":[{"delta":{"tool_calls":[{"index":0,"id":"1","function":{"arguments":"\"a\"}"}}]},"finish_reason":"tool_calls"}]}),json!({"choices":[],"usage":{"prompt_tokens":42}})];
    let mut parser=Decoder::new(Protocol::Chat);
    for p in pieces{parser.feed(event(p).as_bytes(),|_|Ok(())).unwrap();}
    let body=parser.finish().unwrap();let calls=yanban_core::tool_loop::chat_calls(&body);assert_eq!(calls[0]["call_id"],"call_1");assert_eq!(calls[0]["arguments"],"{\"path\":\"a\"}");assert_eq!(body["usage"]["prompt_tokens"],42);
    let messages=json!([body["choices"][0]["message"],{"type":"function_call_output","call_id":"call_1","output":"真实工具结果"}]);
    let chat=yanban_core::tool_loop::chat_input(&messages).unwrap();assert_eq!(chat[1]["role"],"tool");assert_eq!(chat[1]["tool_call_id"],"call_1");
    let resp=yanban_core::tool_loop::responses_input(&json!(chat)).unwrap();assert_eq!(resp[0]["type"],"function_call");assert_eq!(resp[1]["type"],"function_call_output");
}
#[test]
fn mixed_crlf_and_lf_are_ordered_and_both_text_and_reasoning_visible(){
    let mut parser=Decoder::new(Protocol::Chat);
    let stream=[event(json!({"choices":[{"delta":{"reasoning_content":"来源思考"}}]})).replace("\n","\r\n"),event(json!({"choices":[{"delta":{"content":"正文"},"finish_reason":"stop"}]}))].concat();
    let mut count=0;parser.feed(stream.as_bytes(),|_|{count+=1;Ok(())}).unwrap();assert_eq!(count,2);let b=parser.finish().unwrap();assert_eq!(b["choices"][0]["message"]["content"],"正文");assert_eq!(b["choices"][0]["message"]["reasoning_content"],"来源思考");
}
#[test]
fn incomplete_failed_and_oversized_streams_never_succeed(){
    for reason in ["length","content_filter"]{let mut p=Decoder::new(Protocol::Chat);assert!(p.feed(event(json!({"choices":[{"delta":{},"finish_reason":reason}]})).as_bytes(),|_|Ok(())).is_err());}
    let mut p=Decoder::new(Protocol::Responses);assert!(p.feed(event(json!({"type":"response.failed","response":{"error":{"code":"insufficient_quota","message":"private-credential"}}})).as_bytes(),|_|Ok(())).unwrap_err().contains("quota"));
    let mut p=Decoder::new(Protocol::Chat);assert!(p.feed(&vec![b'x';RESPONSE_LIMIT+1],|_|Ok(())).is_err());
}
#[test]
fn errors_are_actionable_and_never_echo_remote_secrets(){
    for (status,detail,category) in [(429,"insufficient_quota private-credential","quota"),(400,"context_length_exceeded private-credential","session_limit"),(503,"private-credential","network"),(401,"private-credential","configuration"),(429,"private-credential","rate_limit")]{let e=Failure::classify(Some(status),detail);assert_eq!(e.category,category);assert!(!e.encoded().contains("private-credential"));assert!(e.retryable);assert_eq!(Failure::classify(None,&e.encoded()),e);}
}
#[test]
fn github_rate_limit_has_exact_reset_and_safe_configuration_guidance(){
    let mut h=reqwest::header::HeaderMap::new();h.insert("x-ratelimit-remaining","0".parse().unwrap());h.insert("x-ratelimit-reset","1797120732".parse().unwrap());
    let e=yanban_core::mcp::github_error(403,&h,false);assert!(e.contains("匿名"));assert!(e.contains("UTC"));assert!(e.contains("修改配置"));assert!(e.contains("安全存储"));
}
#[test]
fn tencent_and_custom_selections_use_the_new_catalog(){
    let mut store=yanban_core::ecosystem::EcosystemStore::default();let mut selection=yanban_core::ecosystem::Selection::default();selection.connector_ids=vec!["custom-example".into(),"tencent-cloud".into()];store.set_selection(selection.clone()).unwrap();
    let context=store.directives(&selection).unwrap();assert!(context.contains("腾讯云"));assert!(context.contains("custom-example"));assert!(!context.contains("仅作状态记录"));assert!(!context.contains("未向模型提供工具调用"));
}
