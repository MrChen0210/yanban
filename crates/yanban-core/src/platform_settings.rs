//! OS-level preference side effects used by the desktop settings page:
//! HKCU Run auto-start, reference-counted anti-sleep and Windows session lock detection.
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::Once;

static SLEEP_GUARD_THREAD: Once = Once::new();
static PREVENT_SLEEP_ENABLED: AtomicBool = AtomicBool::new(false);
static ACTIVE_TASKS: AtomicUsize = AtomicUsize::new(0);

#[cfg(windows)]
pub fn set_auto_start(enabled: bool) -> Result<(), String> {
    use winreg::enums::{HKEY_CURRENT_USER, KEY_SET_VALUE};
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let key = hkcu.open_subkey_with_flags("Software\\Microsoft\\Windows\\CurrentVersion\\Run", KEY_SET_VALUE)
        .map_err(|_| "无法打开开机启动注册表项")?;
    if enabled {
        let exe = std::env::current_exe().map_err(|_| "无法定位研伴可执行文件")?;
        let value = format!("\"{}\"", exe.display());
        key.set_value("Yanban", &value).map_err(|_| "写入开机启动注册表失败")?;
    } else {
        match key.delete_value("Yanban") {
            Ok(()) => {}
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
            Err(_) => return Err("移除开机启动注册表失败".into()),
        }
    }
    Ok(())
}

#[cfg(not(windows))]
pub fn set_auto_start(_enabled: bool) -> Result<(), String> { Ok(()) }

#[cfg(windows)]
fn apply_sleep_state() {
    use windows_sys::Win32::System::Power::{SetThreadExecutionState, ES_CONTINUOUS, ES_SYSTEM_REQUIRED};
    // SetThreadExecutionState is per-thread: the long-lived guard thread below is
    // the sole requester so the OS request belongs to one stable thread.
    let wanted = PREVENT_SLEEP_ENABLED.load(Ordering::SeqCst) && ACTIVE_TASKS.load(Ordering::SeqCst) > 0;
    unsafe {
        if wanted {
            SetThreadExecutionState(ES_CONTINUOUS | ES_SYSTEM_REQUIRED);
        } else {
            SetThreadExecutionState(ES_CONTINUOUS);
        }
    }
}

#[cfg(windows)]
fn ensure_sleep_guard_thread() {
    SLEEP_GUARD_THREAD.call_once(|| {
        std::thread::Builder::new()
            .name("yanban-power-guard".into())
            .spawn(|| loop {
                apply_sleep_state();
                std::thread::sleep(std::time::Duration::from_secs(1));
            })
            .ok();
    });
}

/// Enable or disable the user's anti-sleep preference. The OS request is only
/// held while at least one task is actually running (`task_started`/`task_finished`).
#[cfg(windows)]
pub fn set_prevent_sleep(enabled: bool) {
    PREVENT_SLEEP_ENABLED.store(enabled, Ordering::SeqCst);
    ensure_sleep_guard_thread();
    apply_sleep_state();
}

#[cfg(not(windows))]
pub fn set_prevent_sleep(_enabled: bool) {}

pub fn task_started() {
    ACTIVE_TASKS.fetch_add(1, Ordering::SeqCst);
    #[cfg(windows)]
    apply_sleep_state();
}

pub fn task_finished() {
    let _ = ACTIVE_TASKS.fetch_update(Ordering::SeqCst, Ordering::SeqCst, |n| n.checked_sub(1));
    #[cfg(windows)]
    apply_sleep_state();
}

pub fn active_task_count() -> usize { ACTIVE_TASKS.load(Ordering::SeqCst) }
pub fn prevent_sleep_enabled() -> bool { PREVENT_SLEEP_ENABLED.load(Ordering::SeqCst) }

/// True while the interactive session is locked (secure input desktop active).
#[cfg(windows)]
pub fn session_locked() -> bool {
    use windows_sys::Win32::System::StationsAndDesktops::{CloseDesktop, OpenInputDesktop};
    // DESKTOP_SWITCHDESKTOP = 0x0100. OpenInputDesktop returns NULL when the
    // secure logon desktop owns the input desktop, i.e. while locked.
    let handle = unsafe { OpenInputDesktop(0, 0, 0x0100) };
    if handle.is_null() {
        true
    } else {
        unsafe { CloseDesktop(handle) };
        false
    }
}

#[cfg(not(windows))]
pub fn session_locked() -> bool { false }

/// B06: with "锁屏运行" off, new tool work waits while the session is locked.
pub fn tools_should_pause(lock_run: &str) -> bool {
    lock_run == "off" && session_locked()
}

#[cfg(all(windows, test))]
mod tests {
    use super::*;

    #[test]
    fn auto_start_is_written_and_removed() {
        set_auto_start(true).unwrap();
        let hkcu = winreg::RegKey::predef(winreg::enums::HKEY_CURRENT_USER);
        let key = hkcu.open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Run").unwrap();
        let value: String = key.get_value("Yanban").unwrap();
        assert!(value.contains("yanban"));
        set_auto_start(false).unwrap();
        assert!(key.get_value::<String, _>("Yanban").is_err());
    }

    #[test]
    fn prevent_sleep_is_reference_counted_by_running_tasks() {
        set_prevent_sleep(true);
        assert!(prevent_sleep_enabled());
        let before = active_task_count();
        task_started();
        task_started();
        assert_eq!(active_task_count(), before + 2);
        task_finished();
        task_finished();
        task_finished();
        assert_eq!(active_task_count(), before);
        set_prevent_sleep(false);
        assert!(!prevent_sleep_enabled());
    }
}
