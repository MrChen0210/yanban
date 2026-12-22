// 任务24 诊断探针：reqwest 直连镜像/官方小文件，定位 GUI 下载连接超时。
fn main() {
    let urls = [
        "https://hf-mirror.com/Xenova/bge-small-zh-v1.5/resolve/main/vocab.txt",
        "https://hf-mirror.com/Xenova/bge-small-zh-v1.5/resolve/main/onnx/model.onnx",
    ];
    for url in urls {
        for no_proxy in [true, false] {
            let mut builder = reqwest::blocking::Client::builder()
                .connect_timeout(std::time::Duration::from_secs(10))
                .timeout(std::time::Duration::from_secs(30));
            if no_proxy { builder = builder.no_proxy(); }
            let client = builder.build().unwrap();
            let t = std::time::Instant::now();
            match client.get(url).send() {
                Ok(r) => println!("{url} no_proxy={no_proxy} status={} sec={:.2}", r.status(), t.elapsed().as_secs_f64()),
                Err(e) => {
                    let mut causes = String::new();
                    let mut src = std::error::Error::source(&e);
                    while let Some(c) = src { causes.push_str(" / "); causes.push_str(&c.to_string()); src = c.source(); }
                    let detail = format!("{}{}", e.without_url(), causes);
                    println!("{url} no_proxy={no_proxy} ERR {detail} sec={:.2}", t.elapsed().as_secs_f64());
                }
            }
        }
    }
}
