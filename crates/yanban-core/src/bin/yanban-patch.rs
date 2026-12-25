//! 1.3.13 发布流水线：生成差分补丁（zstd 字典=上一版主程序，窗口 27，19 级）。
//! 用法：yanban-patch <base.exe> <target.exe> <out.patch> [max_bytes]
//! 生成后立即本地还原并逐字节比对；超过上限退出码 3（流水线改发组件包）。
use sha2::{Digest, Sha256};
use std::{fs, process::ExitCode};

fn sha256(bytes: &[u8]) -> String {
    format!("{:x}", Sha256::digest(bytes))
}

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 4 {
        eprintln!("usage: yanban-patch <base.exe> <target.exe> <out.patch> [max_bytes]");
        return ExitCode::from(2);
    }
    let base = fs::read(&args[1]).expect("read base");
    let target = fs::read(&args[2]).expect("read target");
    let max_bytes: u64 = args.get(4).and_then(|v| v.parse().ok()).unwrap_or(0);
    let mut compressor =
        zstd::bulk::Compressor::with_dictionary(19, &base).expect("compressor with dictionary");
    compressor
        .set_parameter(zstd::zstd_safe::CParameter::WindowLog(27))
        .expect("window log 27");
    compressor
        .set_parameter(zstd::zstd_safe::CParameter::ChecksumFlag(true))
        .expect("checksum flag");
    let patch = compressor.compress(&target).expect("compress patch");
    // 还原自检：与客户端同一条 restore_patch 路径。
    let restored = yanban_core::update::auto::restore_patch(&base, &patch, target.len() as u64)
        .expect("restore patch");
    assert!(restored == target, "restored bytes differ from target");
    if max_bytes > 0 && patch.len() as u64 > max_bytes {
        eprintln!(
            "patch {} bytes exceeds limit {} bytes; ship component package instead",
            patch.len(),
            max_bytes
        );
        return ExitCode::from(3);
    }
    fs::write(&args[3], &patch).expect("write patch");
    println!(
        "{{\"patch_size\":{},\"patch_sha256\":\"{}\",\"base_sha256\":\"{}\",\"target_sha256\":\"{}\",\"target_size\":{}}}",
        patch.len(),
        sha256(&patch),
        sha256(&base),
        sha256(&target),
        target.len()
    );
    ExitCode::SUCCESS
}
