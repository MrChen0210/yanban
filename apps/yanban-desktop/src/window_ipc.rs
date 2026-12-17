//! 主窗口显示/隐藏、系统托盘、关闭行为与单实例。
//!
//! 托盘图标在应用启动时创建并常驻；右键菜单使用独立的无边框 WebView 窗口，
//! 从而复用研伴的黛蓝 + Claude 样式，而不是无法定制的系统原生菜单。
use crate::Services;
use tauri::{AppHandle, Manager};

pub const TRAY_ID: &str = "yanban";
pub const TRAY_MENU_LABEL: &str = "tray-menu";

pub fn show_main(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.show();
        let _ = window.unminimize();
        let _ = window.set_focus();
    }
}

pub fn hide_main(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.hide();
    }
}

/// 真正退出：先移除托盘图标与菜单窗口，再交给 Tauri 的既有退出流程。
pub fn quit(app: &AppHandle) {
    if let Some(menu) = app.get_webview_window(TRAY_MENU_LABEL) {
        let _ = menu.hide();
    }
    if let Some(tray) = app.remove_tray_by_id(TRAY_ID) {
        drop(tray);
    }
    app.exit(0);
}

/// 预创建托盘右键菜单窗口。Tauri 文档明确警告：在同步命令/事件回调里创建
/// WebView 窗口会在 Windows 上死锁；启动阶段也会推迟主界面首帧，所以放到
/// setup 完成后的异步任务里创建，右键时只负责显示。
pub fn setup_tray_menu(app: &AppHandle) -> tauri::Result<()> {
    if app.get_webview_window(TRAY_MENU_LABEL).is_some() {
        return Ok(());
    }
    let window = tauri::WebviewWindowBuilder::new(
        app,
        TRAY_MENU_LABEL,
        tauri::WebviewUrl::App("tray-menu.html".into()),
    )
    .title("研伴菜单")
    .inner_size(196.0, 108.0)
    .resizable(false)
    .decorations(false)
    .transparent(true)
    .shadow(false)
    .always_on_top(true)
    .skip_taskbar(true)
    .visible(false)
    .focused(false)
    .build()?;
    let handle = window.clone();
    window.on_window_event(move |event| {
        if matches!(event, tauri::WindowEvent::Focused(false)) {
            let _ = handle.hide();
        }
    });
    Ok(())
}

pub fn setup_tray(app: &AppHandle) -> tauri::Result<()> {
    // Prefer the embedded window icon; fall back to the icon resource that
    // tauri-build embeds in the PE so the notification-area icon never
    // silently disappears on minimal builds.
    let icon = app.default_window_icon().cloned().or_else(|| {
        #[cfg(windows)]
        {
            tauri::image::Image::from_app_icon_resource(32).ok()
        }
        #[cfg(not(windows))]
        {
            None
        }
    });
    let Some(icon) = icon else {
        return Ok(());
    };
    use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
    // Keep the handle registered in Tauri's resource table; dropping the local
    // binding would otherwise drop the last reference and remove the icon.
    let _tray = TrayIconBuilder::with_id(TRAY_ID)
        .icon(icon)
        .tooltip("研伴")
        .show_menu_on_left_click(false)
        .on_tray_icon_event(|tray, event| match event {
            TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            }
            | TrayIconEvent::DoubleClick {
                button: MouseButton::Left,
                ..
            } => show_main(tray.app_handle()),
            TrayIconEvent::Click {
                button: MouseButton::Right,
                button_state: MouseButtonState::Up,
                position,
                ..
            } => show_tray_menu(tray.app_handle(), position),
            _ => {}
        })
        .build(app)?;
    Ok(())
}

fn position_tray_menu(menu: &tauri::WebviewWindow, position: tauri::PhysicalPosition<f64>) {
    let size = menu
        .outer_size()
        .unwrap_or(tauri::PhysicalSize::new(196, 108));
    let gap = 8.0 * menu.scale_factor().unwrap_or(1.0);
    // Anchor the menu's bottom-right corner near the tray icon.
    let x = (position.x - size.width as f64) as i32;
    let y = (position.y - size.height as f64 - gap) as i32;
    let _ = menu.set_position(tauri::PhysicalPosition::new(x, y));
    let _ = menu.show();
    let _ = menu.set_focus();
}

fn show_tray_menu(app: &AppHandle, position: tauri::PhysicalPosition<f64>) {
    if let Some(menu) = app.get_webview_window(TRAY_MENU_LABEL) {
        position_tray_menu(&menu, position);
        return;
    }
    // A very early right-click may arrive before the lazily-created menu is
    // ready. Create it off the event callback (WebView2 creation must not run
    // synchronously inside a tray callback) and then open it.
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(std::time::Duration::from_millis(250)).await;
        if setup_tray_menu(&app).is_ok() {
            if let Some(menu) = app.get_webview_window(TRAY_MENU_LABEL) {
                position_tray_menu(&menu, position);
            }
        }
    });
}

#[tauri::command]
pub fn show_main_window(app: AppHandle) {
    show_main(&app);
}

#[tauri::command]
pub fn hide_main_window(app: AppHandle) {
    hide_main(&app);
}

#[tauri::command]
pub fn quit_app(app: AppHandle) {
    quit(&app);
}

#[tauri::command]
pub fn hide_tray_menu(app: AppHandle) {
    if let Some(menu) = app.get_webview_window(TRAY_MENU_LABEL) {
        let _ = menu.hide();
    }
}

#[tauri::command]
pub fn tray_menu_action(action: String, app: AppHandle) -> Result<(), String> {
    if let Some(menu) = app.get_webview_window(TRAY_MENU_LABEL) {
        let _ = menu.hide();
    }
    match action.as_str() {
        "open" => {
            show_main(&app);
            Ok(())
        }
        "quit" => {
            quit(&app);
            Ok(())
        }
        _ => Err("未知的托盘菜单操作".into()),
    }
}

#[tauri::command]
pub fn get_close_behavior(services: tauri::State<'_, Services>) -> Result<String, String> {
    Ok(services.executor.models.settings.get()?.close_behavior)
}

#[tauri::command]
pub fn set_close_behavior(
    behavior: String,
    services: tauri::State<'_, Services>,
) -> Result<yanban_core::settings::Settings, String> {
    let mut value = services.executor.models.settings.get()?;
    value.close_behavior = behavior;
    services.executor.models.settings.save(value)
}

#[cfg(windows)]
pub mod single_instance {
    use std::ffi::c_void;

    #[link(name = "kernel32")]
    extern "system" {
        fn CreateMutexW(attributes: *mut c_void, initial_owner: i32, name: *const u16) -> *mut c_void;
        fn GetLastError() -> u32;
        fn CloseHandle(handle: *mut c_void) -> i32;
    }

    #[link(name = "user32")]
    extern "system" {
        fn EnumWindows(
            callback: extern "system" fn(*mut c_void, *mut c_void) -> i32,
            lparam: *mut c_void,
        ) -> i32;
        fn GetWindowTextLengthW(window: *mut c_void) -> i32;
        fn GetWindowTextW(window: *mut c_void, buffer: *mut u16, max: i32) -> i32;
        fn GetClassNameW(window: *mut c_void, buffer: *mut u16, max: i32) -> i32;
        fn ShowWindow(window: *mut c_void, command: i32) -> i32;
        fn SetForegroundWindow(window: *mut c_void) -> i32;
        fn BringWindowToTop(window: *mut c_void) -> i32;
    }

    const ERROR_ALREADY_EXISTS: u32 = 183;

    pub struct InstanceGuard(*mut c_void);
    impl Drop for InstanceGuard {
        fn drop(&mut self) {
            unsafe {
                let _ = CloseHandle(self.0);
            }
        }
    }

    pub fn acquire() -> Result<Option<InstanceGuard>, ()> {
        let name: Vec<u16> = "Local\\YanbanDesktop.SingleInstance\0".encode_utf16().collect();
        let handle = unsafe { CreateMutexW(std::ptr::null_mut(), 0, name.as_ptr()) };
        if handle.is_null() {
            return Err(());
        }
        if unsafe { GetLastError() } == ERROR_ALREADY_EXISTS {
            unsafe {
                let _ = CloseHandle(handle);
            }
            return Ok(None);
        }
        Ok(Some(InstanceGuard(handle)))
    }

    extern "system" fn find_main_window(window: *mut c_void, lparam: *mut c_void) -> i32 {
        unsafe {
            let mut class_buffer = [0u16; 64];
            let class_len = GetClassNameW(window, class_buffer.as_mut_ptr(), class_buffer.len() as i32);
            let class_name = String::from_utf16_lossy(&class_buffer[..class_len.max(0) as usize]);
            if class_name != "Tauri Window" {
                return 1;
            }
            let length = GetWindowTextLengthW(window);
            if length <= 0 {
                return 1;
            }
            let mut buffer = vec![0u16; (length + 1) as usize];
            let read = GetWindowTextW(window, buffer.as_mut_ptr(), length + 1);
            if read <= 0 {
                return 1;
            }
            let title = String::from_utf16_lossy(&buffer[..read as usize]);
            // Main window title may be updated by the frontend (版本号); the
            // tray popup is explicitly excluded. Class Tauri Window prevents
            // matching unrelated applications.
            if title == "研伴菜单" {
                return 1;
            }
            if title == "研伴" || title.starts_with("研伴 ") {
                *(lparam as *mut *mut c_void) = window;
                return 0;
            }
            1
        }
    }

    /// Ask the already-running instance to show its main window. The first
    /// instance may still be creating its window, so retry briefly.
    pub fn focus_existing() -> bool {
        for _ in 0..25 {
            let mut found: *mut c_void = std::ptr::null_mut();
            unsafe {
                let _ = EnumWindows(find_main_window, &mut found as *mut *mut c_void as *mut c_void);
                if !found.is_null() {
                    let _ = ShowWindow(found, 5); // SW_SHOW: also reveals hidden-to-tray windows
                    let _ = ShowWindow(found, 9); // SW_RESTORE
                    let _ = BringWindowToTop(found);
                    let _ = SetForegroundWindow(found);
                    return true;
                }
            }
            std::thread::sleep(std::time::Duration::from_millis(200));
        }
        false
    }
}

#[cfg(not(windows))]
pub mod single_instance {
    pub struct InstanceGuard;
    pub fn acquire() -> Result<Option<InstanceGuard>, ()> {
        Ok(Some(InstanceGuard))
    }
    pub fn focus_existing() -> bool {
        false
    }
}
