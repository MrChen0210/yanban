use std::{env, fs, path::PathBuf};

fn main() {
    let manifest = PathBuf::from(env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"));
    // Package the full licensed expert data once; inflate lazily on first catalog access.
    let experts=manifest.join("data/agency-agents-zh/experts.json");
    let out=PathBuf::from(env::var_os("OUT_DIR").unwrap()).join("experts.json.gz");
    use std::io::Write;
    let mut gzip=flate2::write::GzEncoder::new(Vec::new(),flate2::Compression::best());
    gzip.write_all(&fs::read(&experts).expect("expert package")).expect("compress expert package");
    fs::write(out,gzip.finish().expect("finish expert compression")).expect("write compressed package");
    println!("cargo:rerun-if-changed={}",experts.display());
    let version_file = manifest.join("../../version.json");
    let text = fs::read_to_string(&version_file)
        .unwrap_or_else(|error| panic!("read {} failed: {error}", version_file.display()));
    let value: serde_json::Value = serde_json::from_str(&text).expect("version.json must be valid JSON");
    let version = value
        .get("version")
        .and_then(|value| value.as_str())
        .expect("version.json must contain a string version")
        .trim()
        .to_string();
    assert!(!version.is_empty(), "version.json version must not be empty");
    assert_eq!(env::var("CARGO_PKG_VERSION").unwrap(), version, "run node tools/sync-version.js before building");
    let channel = value.get("channel").and_then(|v| v.as_str()).expect("version.json must contain channel");
    println!("cargo:rustc-env=YANBAN_UPDATE_CHANNEL={channel}");
    println!("cargo:rustc-env=YANBAN_VERSION={version}");
    println!("cargo:rerun-if-changed={}", version_file.display());
}
