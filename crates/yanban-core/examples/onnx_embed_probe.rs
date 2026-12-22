//! 任务23：BGE ONNX 真推理与 n-gram 对比冒烟。
//! 用法：onnx_embed_probe <model.onnx> <vocab.txt>
use std::time::Instant;
use yanban_core::onnx_embed::OnnxEmbedder;

fn cos(a: &[f32], b: &[f32]) -> f32 {
    let dot: f32 = a.iter().zip(b).map(|(x, y)| x * y).sum();
    let na: f32 = a.iter().map(|x| x * x).sum::<f32>().sqrt();
    let nb: f32 = b.iter().map(|x| x * x).sum::<f32>().sqrt();
    if na == 0.0 || nb == 0.0 { 0.0 } else { dot / (na * nb) }
}

fn main() {
    let args = std::env::args().collect::<Vec<_>>();
    let model = args.get(1).map(String::as_str).unwrap_or("D:\\Temp\\opencode\\bge-small-zh-v1.5\\model.onnx");
    let vocab = args.get(2).map(String::as_str).unwrap_or("D:\\Temp\\opencode\\bge-small-zh-v1.5\\vocab.txt");
    let started = Instant::now();
    let embedder = OnnxEmbedder::load(std::path::Path::new(model), std::path::Path::new(vocab)).expect("load onnx");
    println!("LOAD_OK elapsed_ms={} dim={}", started.elapsed().as_millis(), embedder.dim());
    let texts = ["地下水氟含量偏高会影响饮用水安全", "地下水中氟浓度超过标准会威胁饮水健康", "今天股票市场上涨，科技板块活跃"];
    let mut vectors = Vec::new();
    for text in texts {
        let started = Instant::now();
        let vector = embedder.embed(text).expect("embed");
        println!("EMBED elapsed_ms={} dim={} text={:?}", started.elapsed().as_millis(), vector.len(), text);
        vectors.push(vector);
    }
    let sim = cos(&vectors[0], &vectors[1]);
    let unrelated = cos(&vectors[0], &vectors[2]);
    println!("ONNX similar={sim:.4} unrelated={unrelated:.4} ordered={}", sim > unrelated);
    let n0 = yanban_core::task20::embed_text(texts[0]);
    let n1 = yanban_core::task20::embed_text(texts[1]);
    let n2 = yanban_core::task20::embed_text(texts[2]);
    let nsim = yanban_core::task20::cosine(&n0, &n1);
    let nun = yanban_core::task20::cosine(&n0, &n2);
    println!("NGRAM similar={nsim:.4} unrelated={nun:.4} ordered={}", nsim > nun);
    println!("DISTINCT={}", (sim - unrelated) != (nsim - nun));
}