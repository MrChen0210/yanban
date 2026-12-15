fn main() {
    // Recompile the Windows resource library when only the brand assets change.
    println!("cargo:rerun-if-changed=icons/icon.ico");
    println!("cargo:rerun-if-changed=icons/icon.png");
    println!("cargo:rerun-if-changed=ui");
    tauri_build::build()
}
