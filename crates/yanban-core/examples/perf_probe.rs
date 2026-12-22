//! 性能基线探针：量化流式推送负载与整快照序列化成本。
//! 仅用于测量，不参与应用运行。运行：cargo run -p yanban-core --example perf_probe
use std::time::Instant;
use yanban_core::ecosystem::Selection;
use yanban_core::generation::{Delta, Generation};
use yanban_core::session_store::{DesktopSession, SubmitRequest};

fn sel() -> Selection {
    Selection { expert_id: "general".into(), skill_ids: vec![], connector_ids: vec![] }
}

fn main() {
    // ---- M1: 流式事件负载（基线=每次发整段 generation；优化=只发增量 delta）----
    println!("== M1 流式推送负载 ==");
    for &n in &[4096usize, 16384, 65536, 262144] {
        let g = Generation {
            attempt: 1,
            status: "streaming".into(),
            text: "字".repeat(n / 3), // 约 n 字节（UTF-8 中文 3 字节/字）
            reasoning: String::new(),
            message_index: None,
            sequence: 500,
        };
        let full = serde_json::to_vec(&g).unwrap().len();
        println!("整段 generation: 文本约 {:>7}B -> 事件 JSON {:>8}B", n, full);
    }
    let d = Delta { text: "这是模型增量文本块".repeat(2), reasoning: "推理".repeat(3) };
    let delta_evt = serde_json::json!({"task_id":1u64,"attempt":1,"seq":500,"text":d.text,"reasoning":d.reasoning});
    let dj = serde_json::to_vec(&delta_evt).unwrap().len();
    println!("增量 delta 事件: 约 {:?} 字节文本 -> 事件 JSON {:>8}B", d.text.chars().count(), dj);

    // 一次 64KiB 回复、流式 ~ 每秒 25 个事件（40ms 节流），累计发送量估算
    let reply = 65536usize;
    let freq = 25usize; // 事件/秒
    // 基线：文本线性增长，事件载荷≈当前文本长度；总发送≈ (reply/2)*事件数
    let stream_secs = 6.0; // 假设 6 秒输出 64KiB
    let events = (freq as f64 * stream_secs) as usize;
    let baseline_total = reply / 2 * events; // 平均载荷 reply/2
    let delta_total = dj * events;
    println!(
        "64KiB 回复/6s（{freq}Hz, {} 事件）: 基线累计发送≈{:.1}MB, 增量累计发送≈{:.1}KB, 降幅≈{:.0}%",
        events,
        baseline_total as f64 / 1e6,
        delta_total as f64 / 1e3,
        100.0 * (1.0 - delta_total as f64 / baseline_total as f64)
    );

    // ---- M2: 整快照序列化成本（task-updated / 冷启动 session_state 每次都会整段序列化）----
    println!("\n== M2 整快照序列化成本 ==");
    let dir = std::env::temp_dir().join(format!(
        "yanban-perf-{}",
        std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos()
    ));
    let s = DesktopSession::open(dir.clone()).unwrap();
    let task_n = 100usize;
    let msg_text = "问题与说明".repeat(120); // ~ 600 字 ≈ 1.2KiB
    for _ in 0..task_n {
        s.submit(SubmitRequest {
            text: msg_text.clone(),
            attachments: vec![],
            selection: sel(),
            library_item_ids: vec![],
            channel_id: "xingchi".into(),
            model: "gpt-6.3-astra".into(),
            extra_context: String::new(),
            start_new: true,
            background: false,
            schedule_id: None,
            task_id: None,
        })
        .unwrap();
    }
    // 预热一次
    let _ = s.snapshot().unwrap();
    let iters = 30;
    let t = Instant::now();
    for _ in 0..iters {
        std::hint::black_box(s.snapshot().unwrap());
    }
    let per = t.elapsed().as_secs_f64() * 1e3 / iters as f64;
    let bytes = serde_json::to_vec(&s.snapshot().unwrap()).unwrap().len();
    println!(
        "snapshot: {task_n} 任务 × 1 消息, JSON≈{:.0}KB, snapshot() 平均耗时≈{:.2}ms（序列化后 {:.0}KB）",
        bytes as f64 / 1024.0,
        per,
        serde_json::to_vec(&s.snapshot().unwrap()).unwrap().len() as f64 / 1024.0
    );
    let t2 = Instant::now();
    let _ = serde_json::to_vec(&s.snapshot().unwrap()).unwrap();
    println!("snapshot()+序列化(单次)≈{:.2}ms", t2.elapsed().as_secs_f64() * 1e3);
    let _ = std::fs::remove_dir_all(&dir);

    // ---- M3 任务24 热点：embed / 向量点积 / 脱敏 / 内置技能表 ----
    println!("\n== M3 任务24 热点 ==");
    let doc = "地下水氟浓度与含水层水文地球化学过程有关，土壤浸提实验需要记录浓度与含量。".repeat(40);
    let iters = 200;
    let t = Instant::now();
    for _ in 0..iters { std::hint::black_box(yanban_core::task20::embed_text(&doc)); }
    println!("embed_text({}B) 平均≈{:.3}ms", doc.len(), t.elapsed().as_secs_f64() * 1e3 / iters as f64);

    let q = yanban_core::task20::embed_text("地下水氟");
    let blobs: Vec<Vec<u8>> = (0..2000).map(|i| {
        yanban_core::task20::vector_to_blob(&yanban_core::task20::embed_text(&format!("文档{i} 地下水 土壤 实验 浓度")))
    }).collect();
    let t = Instant::now();
    let mut acc = 0f32;
    for blob in &blobs { acc += yanban_core::task20::cosine(&q, &yanban_core::task20::blob_to_vector(blob)); }
    println!("向量扫描旧路径 blob_to_vector+cosine 2000行≈{:.2}ms (acc={acc:.2})", t.elapsed().as_secs_f64() * 1e3);
    let t = Instant::now();
    let mut acc = 0f32;
    for blob in &blobs { acc += yanban_core::task20::dot_blob(&q, blob); }
    println!("向量扫描新路径 dot_blob 零分配 2000行≈{:.2}ms (acc={acc:.2})", t.elapsed().as_secs_f64() * 1e3);

    let session = yanban_core::redaction::Session::new();
    let text = format!("联系 13800138000，邮箱 a@example.com，{}", "普通说明文字。".repeat(200));
    let (redacted, _) = session.redact_text(&text).unwrap();
    let iters = 200;
    let t = Instant::now();
    for _ in 0..iters { std::hint::black_box(session.redact_text(&text).unwrap()); }
    println!("redact_text({}B) 平均≈{:.3}ms", text.len(), t.elapsed().as_secs_f64() * 1e3 / iters as f64);
    let t = Instant::now();
    for _ in 0..iters { std::hint::black_box(session.restore_text(&redacted)); }
    println!("restore_text 单次扫描 平均≈{:.3}ms", t.elapsed().as_secs_f64() * 1e3 / iters as f64);

    let iters = 1000;
    let t = Instant::now();
    for _ in 0..iters { std::hint::black_box(yanban_core::skills::builtin_skills_ref().len()); }
    println!("builtin_skills_ref() 平均≈{:.4}ms", t.elapsed().as_secs_f64() * 1e3 / iters as f64);
    let t = Instant::now();
    for _ in 0..iters { std::hint::black_box(yanban_core::skills::builtin_skills().len()); }
    println!("builtin_skills() 克隆整表 平均≈{:.4}ms", t.elapsed().as_secs_f64() * 1e3 / iters as f64);
}
