use std::{env, fs, path::PathBuf};

fn main() {
    println!("cargo:rerun-if-env-changed=YANBAN_DESKTOP_PAYLOAD");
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
        fs::copy(source, payload).expect("copy desktop payload into installer");
    } else {
        fs::write(payload, []).expect("write empty development payload");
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
        fs::copy(source, voxcpm).expect("copy voxcpm2-cli into installer");
    } else {
        fs::write(voxcpm, []).expect("write empty voxcpm payload");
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
            fs::copy(&source, &target).unwrap_or_else(|error| panic!("copy {name} into installer: {error}"));
        } else {
            fs::write(&target, []).expect("write empty voxcpm dll payload");
        }
    }
    // 1.3.11：语义搜索模型随包内置（BGE Small 中文 v1.5 量化版约 24MB，
    // 文件放 apps/yanban-desktop/models/bge-small-zh-v1.5/，同 voice-engine 惯例不入 git）。
    let embed_dir = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
        .join("../yanban-desktop/models/bge-small-zh-v1.5");
    for (source_name, target_name) in [("model.onnx", "embed-model.bin"), ("vocab.txt", "embed-vocab.bin")] {
        let source = embed_dir.join(source_name);
        println!("cargo:rerun-if-changed={}", source.display());
        let target = out.join(target_name);
        if source.is_file() {
            fs::copy(&source, &target).unwrap_or_else(|error| panic!("copy {source_name} into installer: {error}"));
        } else {
            fs::write(&target, []).expect("write empty embed payload");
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
