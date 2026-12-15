#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

#[cfg(windows)]
mod install;
#[cfg(windows)]
mod wizard;

#[cfg(windows)]
fn main() -> std::process::ExitCode {
    wizard::run().into()
}

#[cfg(not(windows))]
fn main() {
    eprintln!("研伴安装器仅支持 Windows");
}
