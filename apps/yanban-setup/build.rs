use std::{env, fs, path::{Path, PathBuf}};

/// 1.3.13：载荷 zstd 压缩内嵌（8 字节小端原始长度 + zstd 帧），
/// 在线升级包从 186MB 全量降到更新版约 26MB / 完整版约 74MB。
fn pack(source: Option<&Path>, target: &Path) {
    let raw = source.map(|path| fs::read(path).expect("read payload")).unwrap_or_default();
    if raw.is_empty() {
        fs::write(target, []).expect("write empty payload");
        return;
    }
    let mut compressor = zstd::bulk::Compressor::new(19).expect("compressor");
    let _ = compressor.set_parameter(zstd::zstd_safe::CParameter::NbWorkers(4));
    let compressed = compressor.compress(&raw).expect("compress payload");
    let mut packed = Vec::with_capacity(8 + compressed.len());
    packed.extend_from_slice(&(raw.len() as u64).to_le_bytes());
    packed.extend_from_slice(&compressed);
    fs::write(target, packed).expect("write packed payload");
}

fn main() {
    println!("cargo:rerun-if-env-changed=YANBAN_DESKTOP_PAYLOAD");
    println!("cargo:rerun-if-env-changed=YANBAN_SETUP_VARIANT");
    println!("cargo:rerun-if-env-changed=YANBAN_VOXCPM2_CLI");
    println!("cargo:rerun-if-env-changed=YANBAN_SETUP_PROFILE");
    println!("cargo:rerun-if-env-changed=YANBAN_SETUP_VERSION");
    println!("cargo:rustc-check-cfg=cfg(setup_acceptance)");
    match env::var("YANBAN_SETUP_PROFILE").as_deref() {
        Ok("acceptance") => println!("cargo:rustc-cfg=setup_acceptance"),
        Err(env::VarError::NotPresent) => {},
        _ => panic!("unknown setup profile"),
    }
    let version = env::var("YANBAN_SETUP_VERSION")
        .unwrap_or_else(|_| env::var("CARGO_PKG_VERSION").expect("package version"));
    assert!(version.split('.').count() == 3 && version.split('.').all(|n| n.parse::<u16>().is_ok()));
    assert!(env::var("YANBAN_SETUP_PROFILE").is_ok() || version == env!("CARGO_PKG_VERSION"));
    println!("cargo:rustc-env=YANBAN_SETUP_VERSION={version}");
    let out = PathBuf::from(env::var_os("OUT_DIR").expect("OUT_DIR"));
    let payload = out.join("desktop-payload.bin");
    if let Some(source) = env::var_os("YANBAN_DESKTOP_PAYLOAD") {
        println!("cargo:rerun-if-changed={}", PathBuf::from(&source).display());
        pack(Some(&PathBuf::from(source)), &payload);
    } else {
        pack(None, &payload);
    }
    // 任务21：voxcpm2-cli 随包分发（可选载荷，未提供时为空，界面如实回退 SAPI）
    let voxcpm = out.join("voxcpm2-cli.bin");
    let voxcpm_source = env::var_os("YANBAN_VOXCPM2_CLI").map(PathBuf::from).or_else(|| {
        let bundled = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
            .join("../yanban-desktop/voice-engine/voxcpm2-cli.exe");
        bundled.is_file().then_some(bundled)
    });
    if let Some(source) = voxcpm_source {
        println!("cargo:rerun-if-changed={}", source.display());
        pack(Some(&source), &voxcpm);
    } else {
        pack(None, &voxcpm);
    }
    // 任务23：五个运行库随包；未提供时为空，安装器跳过（保留真实回退 SAPI）。
    let dlls = ["ggml-base.dll", "ggml-cpu.dll", "ggml.dll", "llama-common.dll", "llama.dll"];
    let voice_dir = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
        .join("../yanban-desktop/voice-engine");
    for name in dlls {
        let target = out.join(format!("voxcpm-{name}.bin"));
        let source = env::var_os("YANBAN_VOXCPM2_CLI").map(PathBuf::from)
            .and_then(|path| path.parent().map(|parent| parent.join(name)))
            .filter(|path| path.is_file())
            .unwrap_or_else(|| voice_dir.join(name));
        if source.is_file() {
            println!("cargo:rerun-if-changed={}", source.display());
            pack(Some(&source), &target);
        } else {
            pack(None, &target);
        }
    }
    // 1.3.11：语义搜索模型随包内置（BGE Small 中文 v1.5 fp32 约 95MB，
    // 文件放 apps/yanban-desktop/models/bge-small-zh-v1.5/，同 voice-engine 惯例不入 git）。
    // 1.3.13：YANBAN_SETUP_VARIANT=update 的更新版不嵌模型（升级保留已有模型），
    // 完整版（默认/full）才嵌，供首次安装。
    let update_variant = env::var("YANBAN_SETUP_VARIANT").as_deref() == Ok("update");
    let embed_dir = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
        .join("../yanban-desktop/models/bge-small-zh-v1.5");
    for (source_name, target_name) in [("model.onnx", "embed-model.bin"), ("vocab.txt", "embed-vocab.bin")] {
        let source = embed_dir.join(source_name);
        println!("cargo:rerun-if-changed={}", source.display());
        let target = out.join(target_name);
        if !update_variant && source.is_file() {
            pack(Some(&source), &target);
        } else {
            pack(None, &target);
        }
    }
    #[cfg(windows)]
    {
        let icon = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
            .join("../yanban-desktop/icons/icon.ico");
        println!("cargo:rerun-if-changed={}", icon.display());
        let mut resource = tauri_winres::WindowsResource::new();
        // asInvoker manifest: without it Windows installer detection treats
        // this unsigned *setup.exe as requiring elevation, and the updater
        // helper's CreateProcess fails with ERROR_ELEVATION_REQUIRED (740)
        // without ever showing UAC (owner's 1.3.3 restart-update loop).
        // Elevation for machine installs stays explicit via ShellExecuteExW
        // "runas" in install::elevate, so exactly one UAC prompt appears.
        resource.set_manifest(
            r#"<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
</assembly>"#,
        );
        resource
            .set_icon_with_id(icon.to_str().expect("icon path"), "1")
            .set("ProductName", "研伴安装器")
            .set("FileDescription", "研伴安装与卸载向导")
            .set("InternalName", "yanban-setup")
            .set("OriginalFilename", "yanban-setup.exe");
        resource.compile().expect("compile installer resources");
    }
}
