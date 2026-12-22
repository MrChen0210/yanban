//! 任务21真跑探针：断点续跑模拟中断恢复、通道断开切备用真调用、
//! 子任务单独重试、文件快照回滚真恢复、看门狗真触发、
//! 记忆冲突/去重/召回删改、token明细分别记账落盘查询。
use yanban_core::task21::*;

fn magpie_chat(model: &str, prompt: &str) -> Result<(String, Option<u64>, Option<u64>), String> {
    let client = reqwest::blocking::Client::builder()
        .timeout(std::time::Duration::from_secs(120)).build().map_err(|e| e.to_string())?;
    let body = serde_json::json!({"model": model, "messages": [{"role":"user","content":prompt}], "max_tokens": 200});
    let resp = client.post("http://127.0.0.1:3425/v1/chat/completions").json(&body).send()
        .map_err(|e| format!("通道连接失败：{e}"))?;
    let status = resp.status();
    let value: serde_json::Value = resp.json().map_err(|e| e.to_string())?;
    if !status.is_success() {
        return Err(format!("通道返回 {status}：{}", value.to_string().chars().take(200).collect::<String>()));
    }
    let text = value["choices"][0]["message"]["content"].as_str().unwrap_or_default().to_string();
    if text.trim().is_empty() { return Err("通道返回空内容".into()); }
    Ok((text, value["usage"]["prompt_tokens"].as_u64(), value["usage"]["completion_tokens"].as_u64()))
}

fn main() {
    let dir = std::env::temp_dir().join(format!("yanban-t21-probe-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    let store = Task21Store::open(&dir).unwrap();

    // 1) 断点续跑：逐步落盘 -> 模拟杀进程（drop+重开）-> 从断点恢复
    for step in 1..=3u64 {
        store.checkpoint_save(&Checkpoint { task_key: "probe-long".into(), title: "探针长任务".into(),
            step_index: step, step_name: format!("步骤{step}"),
            state_json: format!("{{\"finished_steps\":{step}}}"), status: "running".into(), updated_at_ms: 0 }).unwrap();
    }
    drop(store);
    let store = Task21Store::open(&dir).unwrap();
    let interrupted = store.checkpoints_interrupted().unwrap();
    assert_eq!(interrupted.len(), 1);
    assert_eq!(interrupted[0].step_index, 3);
    println!("CHECKPOINT_RESUME step={} state={}", interrupted[0].step_index, interrupted[0].state_json);
    store.checkpoint_save(&Checkpoint { step_index: 4, step_name: "续跑完成".into(), status: "done".into(),
        ..interrupted[0].clone() }).unwrap();

    // 2) 通道断开自动切备用真调用：首选乱填模型必失败，备用走 Magpie 真模型
    let candidates = vec![
        ChannelCandidate { channel_id: "magpie:broken".into(), model: "no-such-model-t21".into() },
        ChannelCandidate { channel_id: "magpie:codearts".into(), model: "codearts/deepseek-v4.1-flash-1017".into() },
    ];
    let timer = FirstTokenTimer::start();
    let ((text, input, output), outcome) = run_with_fallback(&candidates, |c| {
        magpie_chat(&c.model, "只回复两个字：收到")
    }).expect("备用通道应成功");
    assert!(outcome.switched);
    println!("FALLBACK switched={} used={}/{} notice={} reply={:?}",
        outcome.switched, outcome.used_channel, outcome.used_model, outcome.notice,
        text.chars().take(40).collect::<String>());
    store.record_channel_switch("magpie:broken", &outcome.used_channel, &outcome.used_model, &outcome.attempts.join("；")).unwrap();
    store.usage_detail_record(&UsageDetailEvent { channel_id: outcome.used_channel.clone(),
        model: outcome.used_model.clone(), task_key: "probe-long".into(), agent_label: "主模型".into(),
        input_tokens: input, output_tokens: output, first_token_ms: Some(timer.elapsed()),
        duration_ms: timer.elapsed(), success: true, ..Default::default() }).unwrap();

    // 3) 子任务单独重试：a 已完成不重跑，b 失败单独重试真调用子模型
    store.subtask_set(&SubtaskState { run_key: "probe-run".into(), subtask_key: "a".into(),
        status: "done".into(), attempts: 1, last_error: String::new(), result: "A已完成".into(), updated_at_ms: 0 }).unwrap();
    store.subtask_set(&SubtaskState { run_key: "probe-run".into(), subtask_key: "b".into(),
        status: "failed".into(), attempts: 1, last_error: "上次通道断开".into(), result: String::new(), updated_at_ms: 0 }).unwrap();
    let retried = store.subtask_retry("probe-run", "b", |_attempt| {
        magpie_chat("workbuddy/deepseek-v4.1-flash", "只回复两个字：完成").map(|(t, i, o)| {
            let _ = store.usage_detail_record(&UsageDetailEvent { channel_id: "magpie:workbuddy".into(),
                model: "workbuddy/deepseek-v4.1-flash".into(), task_key: "probe-run".into(),
                subtask_key: "b".into(), agent_label: "子模型".into(),
                input_tokens: i, output_tokens: o, success: true, ..Default::default() });
            t
        })
    }).unwrap();
    assert_eq!(retried.status, "done");
    let all = store.subtasks("probe-run").unwrap();
    assert_eq!(all[0].attempts, 1);
    println!("SUBTASK_RETRY b_attempts={} a_attempts={} a_result={}", retried.attempts, all[0].attempts, all[0].result);

    // 4) 文件快照回滚真恢复
    let file = dir.join("probe-doc.txt");
    std::fs::write(&file, "回滚前的原始内容").unwrap();
    let snap = snapshot_file(&store, &file, "探针改前快照").unwrap();
    std::fs::write(&file, "改坏的内容").unwrap();
    rollback_snapshot(&store, snap.id).unwrap();
    assert_eq!(std::fs::read_to_string(&file).unwrap(), "回滚前的原始内容");
    println!("SNAPSHOT_ROLLBACK id={} restored=true", snap.id);

    // 5) 看门狗真触发
    store.heartbeat_beat("probe-job", "探针长任务", 1000).unwrap();
    std::thread::sleep(std::time::Duration::from_millis(1200));
    let triggered = store.watchdog_check(now_ms()).unwrap();
    assert_eq!(triggered.len(), 1);
    println!("WATCHDOG triggered={} note={}", triggered.len(), triggered[0].note);

    // 6) 记忆三层冲突/召回/删改/去重
    store.memory_add_layered("用户研究地下水氟", "探针对话", LAYER_FACT, "research", 0).unwrap();
    store.memory_add_layered("回复要简洁", "探针设置", LAYER_PREFERENCE, "style", 0).unwrap();
    store.memory_add_layered("用户研究土壤氮素", "探针对话", LAYER_FACT, "research", 0).unwrap();
    let pending = store.memories_layered(None).unwrap().iter().filter(|m| m.pending).count();
    assert_eq!(pending, 1);
    let hits = store.memory_recall("probe-conv", "土壤氮素研究", 5).unwrap();
    assert!(hits.iter().any(|h| h.memory.content.contains("土壤氮素")));
    println!("MEMORY pending_conflict={} recall_hits={} recall_log={}",
        pending, hits.len(), store.memory_recall_log("probe-conv", 5).unwrap().len());
    store.memory_add_layered("回复要简洁", "探针设置", LAYER_PREFERENCE, "style", 0).unwrap();
    println!("MEMORY_DEDUPE removed={}", store.memory_dedupe().unwrap());

    // 7) token 明细分别记账落盘查询 + 列表缓存
    let detail = store.usage_detail("all").unwrap();
    assert_eq!(detail.by_model.len(), 2);
    assert!(!detail.by_subtask.is_empty());
    println!("USAGE_DETAIL requests={} total={} by_model={} by_task={} by_subtask={}",
        detail.requests, detail.total_tokens, detail.by_model.len(), detail.by_task.len(), detail.by_subtask.len());
    for row in &detail.by_model {
        println!("  MODEL {}/{} req={} in={} out={} total={}", row.channel_id, row.model, row.requests, row.input_tokens, row.output_tokens, row.total_tokens);
    }
    store.list_cache_put("experts", "[{\"id\":\"e1\"}]").unwrap();
    let (_, meta) = store.list_cache_get("experts").unwrap().unwrap();
    println!("LIST_CACHE count={} stale={}", meta.count, meta.stale);
    println!("TASK21_PROBE_OK");
}
