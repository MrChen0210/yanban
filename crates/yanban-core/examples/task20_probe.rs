//! 任务20真跑探针：向量召回、定时触发、模型互调（Magpie 真调用两模型）。
use yanban_core::ecosystem::{EcosystemStore, Selection};
use yanban_core::knowledge_store::KnowledgeStore;
use yanban_core::task20::*;

fn magpie_chat(model: &str, prompt: &str) -> Result<String, String> {
    let client = reqwest::blocking::Client::builder().timeout(std::time::Duration::from_secs(120)).build().map_err(|e| e.to_string())?;
    let body = serde_json::json!({"model": model, "messages": [{"role":"user","content":prompt}], "max_tokens": 300});
    let resp = client.post("http://127.0.0.1:3425/v1/chat/completions").json(&body).send().map_err(|e| e.to_string())?;
    let status = resp.status();
    let value: serde_json::Value = resp.json().map_err(|e| e.to_string())?;
    if !status.is_success() { return Err(format!("Magpie {status}: {value}")); }
    value["choices"][0]["message"]["content"].as_str().map(|s| s.to_string()).ok_or_else(|| format!("无回复内容: {value}"))
}

fn main() {
    let dir = std::env::temp_dir().join(format!("yanban-t20-probe-{}", now_ms()));
    std::fs::create_dir_all(&dir).unwrap();
    // B43 向量真启用真召回（语义近、无关键词）
    let kb = KnowledgeStore::open(dir.join("kb")).unwrap();
    kb.add_manual_item("含水层报告.md", "含水层中氟化物含量偏高，长期饮用影响健康，需监测。", "user", "").unwrap();
    kb.add_manual_item("股市.txt", "今天股票市场大涨，科技股领涨。", "user", "").unwrap();
    let before = kb.search("地下水含氟对饮水安全有什么影响", 5, None, true).unwrap();
    println!("VECTOR_BEFORE enabled={} hits={}", before.vector_enabled, before.hits.len());
    let indexed = kb.rebuild_vector_index().unwrap();
    let after = kb.search("地下水含氟对饮水安全有什么影响", 5, None, true).unwrap();
    println!("VECTOR_AFTER indexed={indexed} enabled={} method={} top={:?} vector={:.3}",
        after.vector_enabled, after.method, after.hits.first().map(|h| h.name.clone()), after.hits.first().map(|h| h.vector).unwrap_or(0.0));
    assert!(after.vector_enabled && after.hits.first().map(|h| h.name.contains("含水层")).unwrap_or(false), "向量召回失败");
    kb.disable_vector_index().unwrap();
    let fallback = kb.search("含水层 氟化物", 5, None, true).unwrap();
    println!("VECTOR_FALLBACK enabled={} hits={}", fallback.vector_enabled, fallback.hits.len());
    assert!(!fallback.vector_enabled && !fallback.hits.is_empty());

    // B12 定时真触发（间隔计划，claim_due 到点领取并重算 next_run）
    let mut eco = EcosystemStore::default();
    let sel = Selection::default();
    let now = now_ms();
    let job = eco.add_schedule_v2("探针定时".into(), "default-project".into(), "只回复OK".into(), "Asia/Shanghai".into(),
        String::new(), 60_000, now + 60_000, "magpie/codearts/deepseek-v4.1-flash-1017".into(), sel.clone(), vec![], now, 480).unwrap();
    println!("SCHEDULE next_run_in_ms={}", job.next_run_ms - now);
    assert!(eco.claim_due(now + 1_000).is_empty(), "未到点不应触发");
    let due = eco.claim_due(now + 61_000);
    println!("SCHEDULE_DUE count={} next_run_in_ms={}", due.len(), due[0].next_run_ms - (now + 61_000));
    assert_eq!(due.len(), 1); assert!(due[0].enabled && due[0].next_run_ms > now + 61_000);
    let cron_job = eco.add_schedule_v2("探针cron".into(), "default-project".into(), "x".into(), "Asia/Shanghai".into(),
        "30 8 * * *".into(), 0, now, String::new(), sel, vec![], now, 480).unwrap();
    println!("SCHEDULE_CRON next={}", cron_job.next_run_ms);

    // 模型互调：闸门 + Magpie 真跑两模型
    let gate = DispatchGate::default();
    gate.set_connected([("magpie".into(), "codearts/deepseek-v4.1-flash-1017".into()), ("magpie".into(), "workbuddy/deepseek-v4.1-flash".into())]);
    let mk = |depth: u8, parent: Option<String>, to: &str| DispatchRequest {
        root_id: "probe-root".into(), parent_id: parent, parent_depth: depth,
        main_channel: "magpie".into(), main_model: "codearts/deepseek-v4.1-flash-1017".into(),
        from_model: "codearts/deepseek-v4.1-flash-1017".into(), to_channel: "magpie".into(), to_model: to.into(),
        task: "用一句话说明地下水氟的健康影响。联系电话13800138000不要外泄。".into(),
        permission_mode: "full_access".into(), approved: true };
    println!("DISPATCH_BAD_TARGET {}", gate.begin(&mk(0, None, "乱填/不存在")).unwrap_err());
    println!("DISPATCH_OVER_DEPTH {}", gate.begin(&mk(2, None, "workbuddy/deepseek-v4.1-flash")).unwrap_err());
    let (child, _) = gate.begin(&mk(0, None, "workbuddy/deepseek-v4.1-flash")).unwrap();
    let redacted = gate.redacted_task("联系电话13800138000").unwrap();
    println!("DISPATCH_REDACTED {redacted}");
    assert!(!redacted.contains("13800138000"));
    let sub = magpie_chat("workbuddy/deepseek-v4.1-flash", "用一句话说明地下水氟的健康影响，只输出这一句。").unwrap();
    println!("DISPATCH_SUB_RESULT {}", sub.chars().take(120).collect::<String>());
    gate.finish(&child.id, &sub, true).unwrap();
    let main_reply = magpie_chat("codearts/deepseek-v4.1-flash-1017",
        &format!("子模型结果：{sub}\n请引用该结果，用一句话汇总回答。")).unwrap();
    println!("DISPATCH_MAIN_RESULT {}", main_reply.chars().take(160).collect::<String>());
    // 取消
    let (child2, flag) = gate.begin(&mk(0, None, "workbuddy/deepseek-v4.1-flash")).unwrap();
    gate.cancel(&child2.id).unwrap();
    assert!(flag.load(std::sync::atomic::Ordering::SeqCst));
    assert_eq!(gate.finish(&child2.id, "迟到", true).unwrap().status, "cancelled");
    println!("DISPATCH_USAGE {:?}", gate.usage_by_model("probe-root"));
    println!("TASK20_PROBE_OK");
    let _ = std::fs::remove_dir_all(dir);
}
