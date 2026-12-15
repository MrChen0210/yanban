use std::{env, fs, path::PathBuf};

fn main() {
    println!("cargo:rerun-if-env-changed=YANBAN_DESKTOP_PAYLOAD");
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
    #[cfg(windows)]
    {
        let icon = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("manifest dir"))
            .join("../yanban-desktop/icons/icon.ico");
        println!("cargo:rerun-if-changed={}", icon.display());
        let mut resource = tauri_winres::WindowsResource::new();
        resource
            .set_icon_with_id(icon.to_str().expect("icon path"), "1")
            .set("ProductName", "研伴安装器")
            .set("FileDescription", "研伴安装与卸载向导")
            .set("InternalName", "yanban-setup")
            .set("OriginalFilename", "yanban-setup.exe");
        resource.compile().expect("compile installer resources");
    }
}
