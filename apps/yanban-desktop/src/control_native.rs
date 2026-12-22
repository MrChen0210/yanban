//! B26 native computer-control implementation.
//!
//! Screen capture uses the Windows Graphics Capture API through `xcap`; the GDI
//! BitBlt path is kept only as an explicitly reported fallback (the result
//! carries `engine: "gdi_fallback"` and the reason). The accessibility tree is
//! the real UI Automation tree; the Win32 child-window dump is only a reported
//! fallback. Background mode sends window messages without moving the physical
//! mouse/keyboard; full mode uses SendInput. A low-level keyboard/mouse hook
//! pauses control as soon as the owner produces a real (non-injected) input
//! event; injected events are counted and ignored.
use serde_json::{json, Value};
use std::path::Path;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Mutex, OnceLock};

pub static CONTROL_PAUSED: AtomicBool = AtomicBool::new(false);
/// 任务21/18C：暂停钩子仅操控启用且会话中触发；非会话期不计数、不暂停。
pub static CONTROL_SESSION_ACTIVE: AtomicBool = AtomicBool::new(false);
pub fn set_control_session(active: bool) { CONTROL_SESSION_ACTIVE.store(active, Ordering::SeqCst); if !active { CONTROL_PAUSED.store(false, Ordering::SeqCst); } }
pub fn control_session_active() -> bool { CONTROL_SESSION_ACTIVE.load(Ordering::SeqCst) }
pub static OWNER_INPUT_EVENTS: AtomicU64 = AtomicU64::new(0);
pub static INJECTED_INPUT_EVENTS: AtomicU64 = AtomicU64::new(0);

pub fn is_paused() -> bool { CONTROL_PAUSED.load(Ordering::SeqCst) }

pub fn resume() {
    CONTROL_PAUSED.store(false, Ordering::SeqCst);
}

pub fn pause_status() -> Value {
    json!({
        "paused": is_paused(),
        "owner_input_events": OWNER_INPUT_EVENTS.load(Ordering::Relaxed),
        "injected_input_events": INJECTED_INPUT_EVENTS.load(Ordering::Relaxed),
        "hook": "WH_KEYBOARD_LL + WH_MOUSE_LL (injected flag)",
        "session_active": control_session_active(),
    })
}

#[cfg(not(windows))]
pub fn capture_screen_png(_path: &Path) -> Result<(i32, i32, String, String), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn window_tree_uia(_title: &str) -> Result<Value, String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn spawn_owner_input_watcher(_app: tauri::AppHandle) {}

#[cfg(not(windows))]
pub fn pause_manual() -> bool { false }

#[cfg(not(windows))]
pub fn annotate(_x: i32, _y: i32, _radius: i32, _label: &str, _ttl_ms: u64) -> Result<Value, String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn annotations_state() -> Value { json!({ "active": 0 }) }

#[cfg(not(windows))]
pub fn clear_annotations() {}

#[cfg(not(windows))]
pub fn background_type(_title: &str, _text: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn background_key(_title: &str, _keys: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn background_click(_title: &str, _x: i32, _y: i32, _button: &str) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(not(windows))]
pub fn background_scroll(_title: &str, _delta: i32) -> Result<(), String> { Err("电脑操控仅支持 Windows".into()) }

#[cfg(windows)]
mod imp {
    use super::*;
    use std::ffi::c_void;
    use std::time::{Duration, Instant};
    use windows_sys::Win32::Foundation::{COLORREF, HANDLE, HWND, LPARAM, LRESULT, POINT, TRUE, WPARAM};
    use windows_sys::Win32::Graphics::Gdi::{BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, GetDC, GetDIBits, ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER, CAPTUREBLT, DIB_RGB_COLORS, SRCCOPY};
    use windows_sys::Win32::System::Threading::GetCurrentThreadId;
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::{GetAsyncKeyState, VK_CONTROL, VK_LWIN, VK_MENU, VK_SHIFT};
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        CallNextHookEx, CreateWindowExW, DefWindowProcW, DispatchMessageW, EnumChildWindows, EnumWindows, FindWindowExW, GetClassNameW, GetForegroundWindow,
        GetMessageW, GetSystemMetrics, GetWindowRect, GetWindowTextLengthW, GetWindowTextW, GetWindowThreadProcessId, IsWindowVisible,
        KBDLLHOOKSTRUCT, LLKHF_INJECTED, LLMHF_INJECTED, MSLLHOOKSTRUCT, PeekMessageW, PostMessageW, RegisterClassW, SendMessageW,
        SetLayeredWindowAttributes, SetTimer, SetWindowsHookExW, ShowWindow, TranslateMessage, UnhookWindowsHookEx,
        CREATESTRUCTW, HTTRANSPARENT, LWA_COLORKEY, MSG, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN,
        SW_SHOWNOACTIVATE, SW_HIDE, WH_KEYBOARD_LL, WH_MOUSE_LL, WINDOW_EX_STYLE, WM_CHAR, WM_DESTROY, WM_KEYDOWN, WM_KEYUP, WM_LBUTTONDOWN,
        WM_LBUTTONUP, WM_MOUSEWHEEL, WM_NCHITTEST, WM_PAINT, WM_RBUTTONDOWN, WM_RBUTTONUP, WM_SYSKEYDOWN, WM_SYSKEYUP, WM_TIMER,
        WS_EX_LAYERED, WS_EX_NOACTIVATE, WS_EX_TOOLWINDOW, WS_EX_TOPMOST, WS_EX_TRANSPARENT, WS_POPUP, WNDCLASSW,
    };
    use windows_sys::Win32::Graphics::Gdi::{
        BeginPaint, CreatePen, CreateSolidBrush, DeleteObject as DeleteGdiObject, Ellipse, EndPaint, GetStockObject, UpdateWindow, HBRUSH, HGDIOBJ,
        NULL_BRUSH, PAINTSTRUCT, PS_SOLID,
    };

    fn screen_size() -> (i32, i32) {
        unsafe { (GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)) }
    }
    use windows_sys::Win32::UI::WindowsAndMessaging::{SM_CXSCREEN, SM_CYSCREEN};

    pub fn capture_screen_png(path: &Path) -> Result<(i32, i32, String, String), String> {
        match capture_wgc(path) {
            Ok(size) => Ok((size.0, size.1, "windows_graphics_capture".into(), String::new())),
            Err(reason) => {
                let size = capture_gdi(path)?;
                Ok((size.0, size.1, "gdi_fallback".into(), reason))
            }
        }
    }

    fn capture_wgc(path: &Path) -> Result<(i32, i32), String> {
        let monitors = xcap::Monitor::all().map_err(|error| format!("Windows Graphics Capture 枚举显示器失败：{error}"))?;
        let monitor = monitors.iter().find(|monitor| monitor.is_primary().unwrap_or(false)).or_else(|| monitors.first())
            .ok_or("Windows Graphics Capture 没有可用显示器")?;
        let image = monitor.capture_image().map_err(|error| format!("Windows Graphics Capture 失败：{error}"))?;
        let (width, height) = (image.width() as i32, image.height() as i32);
        if width <= 0 || height <= 0 { return Err("Windows Graphics Capture 返回空画面".into()); }
        image::save_buffer(path, image.as_raw(), width as u32, height as u32, image::ColorType::Rgba8)
            .map_err(|_| "保存屏幕截图失败")?;
        Ok((width, height))
    }

    fn capture_gdi(path: &Path) -> Result<(i32, i32), String> {
        let (width, height) = screen_size();
        if width <= 0 || height <= 0 { return Err("无法读取屏幕尺寸".into()); }
        unsafe {
            let screen = GetDC(std::ptr::null_mut());
            if screen.is_null() { return Err("无法获取屏幕画布".into()); }
            let memory = CreateCompatibleDC(screen);
            let bitmap = CreateCompatibleBitmap(screen, width, height);
            let old = SelectObject(memory, bitmap);
            let copied = BitBlt(memory, 0, 0, width, height, screen, 0, 0, SRCCOPY | CAPTUREBLT);
            let mut info: BITMAPINFO = std::mem::zeroed();
            info.bmiHeader = BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: width,
                biHeight: -height,
                biPlanes: 1,
                biBitCount: 32,
                biCompression: 0,
                ..std::mem::zeroed()
            };
            let mut buffer = vec![0u8; (width as usize) * (height as usize) * 4];
            let lines = if copied != 0 {
                GetDIBits(memory, bitmap, 0, height as u32, buffer.as_mut_ptr() as *mut c_void, &mut info, DIB_RGB_COLORS)
            } else { 0 };
            SelectObject(memory, old);
            DeleteObject(bitmap);
            DeleteDC(memory);
            ReleaseDC(std::ptr::null_mut(), screen);
            if lines == 0 { return Err("GDI 屏幕捕获失败".into()); }
            for pixel in buffer.chunks_exact_mut(4) { pixel.swap(0, 2); pixel[3] = 255; }
            image::save_buffer(path, &buffer, width as u32, height as u32, image::ColorType::Rgba8).map_err(|_| "保存屏幕截图失败")?;
        }
        Ok((width, height))
    }

    fn find_hwnd(title: &str) -> Option<HWND> {
        unsafe extern "system" fn callback(hwnd: HWND, lparam: LPARAM) -> i32 {
            let length = GetWindowTextLengthW(hwnd);
            if length <= 0 { return TRUE; }
            let mut text = vec![0u16; length as usize + 1];
            let written = GetWindowTextW(hwnd, text.as_mut_ptr(), text.len() as i32);
            let value = String::from_utf16_lossy(&text[..written.max(0) as usize]);
            let pair = &mut *(lparam as *mut (String, Option<HWND>));
            if value.to_lowercase().contains(&pair.0.to_lowercase()) { pair.1 = Some(hwnd); return 0; }
            TRUE
        }
        let mut pair: (String, Option<HWND>) = (title.to_string(), None);
        unsafe { EnumWindows(Some(callback), &mut pair as *mut (String, Option<HWND>) as LPARAM); }
        pair.1
    }

    fn title_of(hwnd: HWND) -> String {
        unsafe {
            let length = GetWindowTextLengthW(hwnd);
            let mut text = vec![0u16; length.max(0) as usize + 1];
            let written = GetWindowTextW(hwnd, text.as_mut_ptr(), text.len() as i32);
            String::from_utf16_lossy(&text[..written.max(0) as usize])
        }
    }

    pub fn window_tree_uia(title: &str) -> Result<Value, String> {
        let uia_result = uia_tree(title);
        match uia_result {
            Ok(mut value) => {
                value["engine"] = json!("uia");
                Ok(value)
            }
            Err(reason) => {
                let mut value = win32_tree(title)?;
                value["engine"] = json!("win32_fallback");
                value["fallback_reason"] = json!(reason);
                Ok(value)
            }
        }
    }

    fn uia_tree(title: &str) -> Result<Value, String> {
        let title = title.to_string();
        std::thread::spawn(move || uia_tree_inner(&title))
            .join()
            .map_err(|_| "UI Automation 线程异常")?
    }

    fn uia_tree_inner(title: &str) -> Result<Value, String> {
        use uiautomation::core::UIAutomation;
        use uiautomation::types::Handle;
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的窗口")?;
        let automation = UIAutomation::new().map_err(|error| format!("UI Automation 初始化失败：{error}"))?;
        let element = automation.element_from_handle(Handle::from(hwnd as isize)).map_err(|error| format!("UI Automation 读取窗口失败：{error}"))?;
        let mut count = 0usize;
        let walker = automation.get_control_view_walker().map_err(|error| format!("UI Automation 树遍历初始化失败：{error}"))?;
        let controls = walk_uia(&walker, &element, 0, &mut count)?;
        Ok(json!({
            "window": title_of(hwnd),
            "controls": controls,
            "count": count,
            "max_depth": 6,
        }))
    }

    fn walk_uia(walker: &uiautomation::core::UITreeWalker, element: &uiautomation::core::UIElement, depth: usize, count: &mut usize) -> Result<Vec<Value>, String> {
        use uiautomation::core::UIElement;
        if depth > 6 || *count > 500 { return Ok(Vec::new()); }
        let mut output = Vec::new();
        let children: Vec<UIElement> = walker.get_children(element).unwrap_or_default();
        for child in children {
            if *count > 500 { break; }
            *count += 1;
            let name = child.get_name().unwrap_or_default();
            let control_type = child.get_control_type().map(|value| format!("{value:?}")).unwrap_or_default();
            let automation_id = child.get_automation_id().unwrap_or_default();
            let class_name = child.get_classname().unwrap_or_default();
            let rect = child.get_bounding_rectangle().map(|rect| json!([rect.get_left(), rect.get_top(), rect.get_right() - rect.get_left(), rect.get_bottom() - rect.get_top()])).unwrap_or(json!([0, 0, 0, 0]));
            let nested = walk_uia(walker, &child, depth + 1, count).unwrap_or_default();
            if name.is_empty() && nested.is_empty() && automation_id.is_empty() && class_name.is_empty() { continue; }
            output.push(json!({
                "name": name,
                "control_type": control_type,
                "automation_id": automation_id,
                "class": class_name,
                "rect": rect,
                "children": nested,
            }));
            if output.len() >= 300 { break; }
        }
        Ok(output)
    }

    fn win32_tree(title: &str) -> Result<Value, String> {
        unsafe extern "system" fn collect(hwnd: HWND, lparam: LPARAM) -> i32 {
            let mut class = vec![0u16; 256];
            let class_len = GetClassNameW(hwnd, class.as_mut_ptr(), class.len() as i32);
            let length = GetWindowTextLengthW(hwnd);
            let mut text = vec![0u16; length.max(0) as usize + 1];
            let written = if length > 0 { GetWindowTextW(hwnd, text.as_mut_ptr(), text.len() as i32) } else { 0 };
            let mut rect = windows_sys::Win32::Foundation::RECT { left: 0, top: 0, right: 0, bottom: 0 };
            GetWindowRect(hwnd, &mut rect);
            let value = json!({
                "class": String::from_utf16_lossy(&class[..class_len.max(0) as usize]),
                "text": String::from_utf16_lossy(&text[..written.max(0) as usize]),
                "rect": [rect.left, rect.top, rect.right - rect.left, rect.bottom - rect.top],
            });
            let list = &mut *(lparam as *mut Vec<Value>);
            if list.len() < 2000 { list.push(value); }
            TRUE
        }
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的窗口")?;
        let mut children: Vec<Value> = Vec::new();
        unsafe { EnumChildWindows(hwnd, Some(collect), &mut children as *mut Vec<Value> as LPARAM); }
        Ok(json!({ "window": title_of(hwnd), "controls": children, "count": children.len() }))
    }

    fn key_vk(name: &str) -> Option<u16> {
        let lower = name.trim().to_lowercase();
        Some(match lower.as_str() {
            "ctrl" | "control" => 0x11, "shift" => 0x10, "alt" => 0x12, "win" => 0x5B,
            "enter" | "return" => 0x0D, "tab" => 0x09, "esc" | "escape" => 0x1B, "space" => 0x20,
            "backspace" => 0x08, "delete" | "del" => 0x2E, "home" => 0x24, "end" => 0x23,
            "pageup" => 0x21, "pagedown" => 0x22, "up" => 0x26, "down" => 0x28, "left" => 0x25, "right" => 0x27,
            "f1" => 0x70, "f2" => 0x71, "f3" => 0x72, "f4" => 0x73, "f5" => 0x74, "f6" => 0x75,
            "f7" => 0x76, "f8" => 0x77, "f9" => 0x78, "f10" => 0x79, "f11" => 0x7A, "f12" => 0x7B,
            other => {
                let mut chars = other.chars();
                let ch = chars.next()?;
                if chars.next().is_some() { return None; }
                if ch.is_ascii_alphabetic() { ch.to_ascii_uppercase() as u16 }
                else if ch.is_ascii_digit() { ch as u16 }
                else { return None; }
            }
        })
    }

    fn input_target(hwnd: HWND) -> HWND {
        let class: Vec<u16> = "Edit\0".encode_utf16().collect();
        let edit = unsafe { FindWindowExW(hwnd, std::ptr::null_mut(), class.as_ptr(), std::ptr::null()) };
        if edit.is_null() { hwnd } else { edit }
    }

    pub fn background_type(title: &str, text: &str) -> Result<(), String> {
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的后台窗口")?;
        let target = input_target(hwnd);
        for unit in text.encode_utf16() {
            unsafe { SendMessageW(target, WM_CHAR, unit as WPARAM, 0); }
            std::thread::sleep(Duration::from_millis(1));
        }
        Ok(())
    }

    pub fn background_key(title: &str, keys: &str) -> Result<(), String> {
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的后台窗口")?;
        let parts = keys.split('+').map(str::trim).filter(|part| !part.is_empty()).collect::<Vec<_>>();
        if parts.is_empty() { return Err("按键为空".into()); }
        let vks = parts.iter().map(|part| key_vk(part).ok_or_else(|| format!("不支持的按键：{part}"))).collect::<Result<Vec<_>, _>>()?;
        for vk in &vks { unsafe { SendMessageW(hwnd, WM_KEYDOWN, *vk as WPARAM, 0); } }
        std::thread::sleep(Duration::from_millis(30));
        for vk in vks.iter().rev() { unsafe { SendMessageW(hwnd, WM_KEYUP, *vk as WPARAM, 0); } }
        Ok(())
    }

    pub fn background_click(title: &str, x: i32, y: i32, button: &str) -> Result<(), String> {
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的后台窗口")?;
        let lparam = (((y as u32) & 0xffff) << 16 | ((x as u32) & 0xffff)) as LPARAM;
        let (down, up) = if button == "right" { (WM_RBUTTONDOWN, WM_RBUTTONUP) } else { (WM_LBUTTONDOWN, WM_LBUTTONUP) };
        unsafe {
            SendMessageW(hwnd, down, 1, lparam);
            std::thread::sleep(Duration::from_millis(20));
            SendMessageW(hwnd, up, 0, lparam);
        }
        Ok(())
    }

    pub fn background_scroll(title: &str, delta: i32) -> Result<(), String> {
        let hwnd = find_hwnd(title).ok_or("没有找到匹配的后台窗口")?;
        let mut rect = windows_sys::Win32::Foundation::RECT { left: 0, top: 0, right: 0, bottom: 0 };
        unsafe { GetWindowRect(hwnd, &mut rect); }
        let x = (rect.left + rect.right) / 2;
        let y = (rect.top + rect.bottom) / 2;
        let lparam = (((y as u32) & 0xffff) << 16 | ((x as u32) & 0xffff)) as LPARAM;
        unsafe { SendMessageW(hwnd, WM_MOUSEWHEEL, ((delta as u32) << 16) as WPARAM, lparam); }
        Ok(())
    }

    /* ---------- owner input hook ---------- */
    static APP: OnceLock<tauri::AppHandle> = OnceLock::new();

    pub fn spawn_owner_input_watcher(app: tauri::AppHandle) {
        let _ = APP.set(app);
        static HOOK_ONCE: std::sync::Once = std::sync::Once::new();
        let mut spawned = false;
        HOOK_ONCE.call_once(|| { spawned = true; });
        if !spawned { return; }
        std::thread::spawn(|| unsafe {
            let keyboard = SetWindowsHookExW(WH_KEYBOARD_LL, Some(keyboard_hook), std::ptr::null_mut(), 0);
            let mouse = SetWindowsHookExW(WH_MOUSE_LL, Some(mouse_hook), std::ptr::null_mut(), 0);
            let mut message: MSG = std::mem::zeroed();
            while GetMessageW(&mut message, std::ptr::null_mut(), 0, 0) > 0 {
                TranslateMessage(&message);
                DispatchMessageW(&message);
            }
            if !keyboard.is_null() { UnhookWindowsHookEx(keyboard); }
            if !mouse.is_null() { UnhookWindowsHookEx(mouse); }
        });
    }

    unsafe extern "system" fn keyboard_hook(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
        if !super::control_session_active() { return CallNextHookEx(std::ptr::null_mut(), code, wparam, lparam); }
        if code >= 0 && (wparam as u32 == WM_KEYDOWN || wparam as u32 == WM_SYSKEYDOWN) {
            let event = &*(lparam as *const KBDLLHOOKSTRUCT);
            if event.flags & LLKHF_INJECTED != 0 {
                INJECTED_INPUT_EVENTS.fetch_add(1, Ordering::Relaxed);
            } else {
                mark_owner_input("keyboard");
            }
        }
        CallNextHookEx(std::ptr::null_mut(), code, wparam, lparam)
    }

    unsafe extern "system" fn mouse_hook(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
        if !super::control_session_active() { return CallNextHookEx(std::ptr::null_mut(), code, wparam, lparam); }
        if code >= 0 {
            let event = &*(lparam as *const MSLLHOOKSTRUCT);
            if event.flags & LLMHF_INJECTED != 0 {
                INJECTED_INPUT_EVENTS.fetch_add(1, Ordering::Relaxed);
            } else {
                mark_owner_input("mouse");
            }
        }
        CallNextHookEx(std::ptr::null_mut(), code, wparam, lparam)
    }

    pub fn pause_manual() -> bool {
        OWNER_INPUT_EVENTS.fetch_add(1, Ordering::Relaxed);
        let was = CONTROL_PAUSED.swap(true, Ordering::SeqCst);
        if !was {
            if let Some(app) = APP.get() {
                let _ = tauri::Emitter::emit(app, "yanban://control/paused", json!({ "reason": "manual_owner", "input": "manual" }));
            }
        }
        !was
    }

    fn mark_owner_input(kind: &str) {
        OWNER_INPUT_EVENTS.fetch_add(1, Ordering::Relaxed);
        if !CONTROL_PAUSED.swap(true, Ordering::SeqCst) {
            if let Some(app) = APP.get() {
                let _ = tauri::Emitter::emit(app, "yanban://control/paused", json!({ "reason": "owner_input", "input": kind }));
            }
        }
    }

    /* ---------- explain-mode annotation overlay ---------- */
    struct Annotation {
        id: u64,
        x: i32,
        y: i32,
        radius: i32,
        label: String,
        expires_ms: u64,
    }

    static ANNOTATIONS: OnceLock<Mutex<Vec<Annotation>>> = OnceLock::new();
    static ANNOTATION_SEQ: AtomicU64 = AtomicU64::new(1);
    static OVERLAY_HWND: OnceLock<Mutex<isize>> = OnceLock::new();
    static OVERLAY_DIRTY: AtomicBool = AtomicBool::new(false);
    static OVERLAY_THREAD_STARTED: OnceLock<()> = OnceLock::new();

    fn annotations() -> &'static Mutex<Vec<Annotation>> {
        ANNOTATIONS.get_or_init(|| Mutex::new(Vec::new()))
    }

    fn now_ms() -> u64 {
        std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|duration| duration.as_millis() as u64).unwrap_or(0)
    }

    pub fn annotate(x: i32, y: i32, radius: i32, label: &str, ttl_ms: u64) -> Result<Value, String> {
        if radius < 8 || radius > 600 { return Err("标注半径需在 8~600 之间".into()); }
        ensure_overlay();
        let id = ANNOTATION_SEQ.fetch_add(1, Ordering::SeqCst);
        let ttl = ttl_ms.clamp(1000, 60_000);
        if let Ok(mut list) = annotations().lock() {
            list.push(Annotation { id, x, y, radius, label: label.chars().take(80).collect(), expires_ms: now_ms() + ttl });
        }
        OVERLAY_DIRTY.store(true, Ordering::SeqCst);
        let hwnd = overlay_hwnd();
        if !hwnd.is_null() {
            unsafe { ShowWindow(hwnd, SW_SHOWNOACTIVATE); UpdateWindow(hwnd); }
        }
        Ok(json!({ "annotation_id": id, "visible": true, "engine": "layered_window_gdi", "ttl_ms": ttl, "x": x, "y": y, "radius": radius }))
    }

    pub fn clear_annotations() {
        if let Ok(mut list) = annotations().lock() { list.clear(); }
        OVERLAY_DIRTY.store(true, Ordering::SeqCst);
        let hwnd = overlay_hwnd();
        if !hwnd.is_null() { unsafe { ShowWindow(hwnd, SW_HIDE); } }
    }

    pub fn annotations_state() -> Value {
        let list = annotations().lock().map(|list| list.len()).unwrap_or(0);
        let hwnd = overlay_hwnd();
        let visible = if hwnd.is_null() { false } else { unsafe { IsWindowVisible(hwnd) != 0 } };
        json!({ "active": list, "visible": visible, "engine": if hwnd.is_null() { "none" } else { "layered_window_gdi" } })
    }

    fn overlay_hwnd() -> HWND {
        OVERLAY_HWND.get().and_then(|slot| slot.lock().ok().map(|value| *value as HWND)).unwrap_or(std::ptr::null_mut())
    }

    fn ensure_overlay() {
        if OVERLAY_THREAD_STARTED.set(()).is_err() { return; }
        let _ = OVERLAY_HWND.set(Mutex::new(0));
        std::thread::spawn(|| unsafe {
            let class_name: Vec<u16> = "YanbanControlAnnotate\0".encode_utf16().collect();
            let instance = windows_sys::Win32::System::LibraryLoader::GetModuleHandleW(std::ptr::null());
            let class = WNDCLASSW {
                style: 0,
                lpfnWndProc: Some(overlay_proc),
                cbClsExtra: 0,
                cbWndExtra: 0,
                hInstance: instance,
                hIcon: std::ptr::null_mut(),
                hCursor: std::ptr::null_mut(),
                hbrBackground: CreateSolidBrush(rgb(255, 0, 255)) as HBRUSH,
                lpszMenuName: std::ptr::null(),
                lpszClassName: class_name.as_ptr(),
            };
            RegisterClassW(&class);
            let (vx, vy, vw, vh) = (
                GetSystemMetrics(SM_XVIRTUALSCREEN),
                GetSystemMetrics(SM_YVIRTUALSCREEN),
                GetSystemMetrics(SM_CXVIRTUALSCREEN),
                GetSystemMetrics(SM_CYVIRTUALSCREEN),
            );
            let ex = WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE;
            let hwnd = CreateWindowExW(ex, class_name.as_ptr(), class_name.as_ptr(), WS_POPUP, vx, vy, vw, vh, std::ptr::null_mut(), std::ptr::null_mut(), instance, std::ptr::null());
            if hwnd.is_null() { return; }
            SetLayeredWindowAttributes(hwnd, rgb(255, 0, 255), 0, LWA_COLORKEY);
            if let Some(slot) = OVERLAY_HWND.get() { if let Ok(mut value) = slot.lock() { *value = hwnd as isize; } }
            SetTimer(hwnd, 1, 100, None);
            let mut message: MSG = std::mem::zeroed();
            while GetMessageW(&mut message, std::ptr::null_mut(), 0, 0) > 0 {
                TranslateMessage(&message);
                DispatchMessageW(&message);
            }
        });
    }

    fn rgb(r: u8, g: u8, b: u8) -> COLORREF { (r as u32) | ((g as u32) << 8) | ((b as u32) << 16) }

    unsafe extern "system" fn overlay_proc(hwnd: HWND, message: u32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
        match message {
            WM_NCHITTEST => HTTRANSPARENT as LRESULT,
            WM_TIMER => {
                let now = now_ms();
                let mut changed = OVERLAY_DIRTY.swap(false, Ordering::SeqCst);
                if let Ok(mut list) = annotations().lock() {
                    let before = list.len();
                    list.retain(|annotation| annotation.expires_ms > now);
                    if list.len() != before { changed = true; }
                    if list.is_empty() {
                        ShowWindow(hwnd, SW_HIDE);
                    } else {
                        ShowWindow(hwnd, SW_SHOWNOACTIVATE);
                    }
                }
                if changed { UpdateWindow(hwnd); }
                0
            }
            WM_PAINT => {
                let mut paint: PAINTSTRUCT = std::mem::zeroed();
                let dc = BeginPaint(hwnd, &mut paint);
                if dc.is_null() { return 0; }
                let (vx, vy) = (GetSystemMetrics(SM_XVIRTUALSCREEN), GetSystemMetrics(SM_YVIRTUALSCREEN));
                let list = annotations().lock().map(|list| list.iter().map(|annotation| (annotation.x - vx, annotation.y - vy, annotation.radius, annotation.label.clone())).collect::<Vec<_>>()).unwrap_or_default();
                let pen = CreatePen(PS_SOLID, 4, rgb(230, 40, 40));
                let old_pen = SelectObject(dc, pen as HGDIOBJ);
                let old_brush = SelectObject(dc, GetStockObject(NULL_BRUSH) as HGDIOBJ);
                for (x, y, radius, label) in list {
                    Ellipse(dc, x - radius, y - radius, x + radius, y + radius);
                    if !label.is_empty() {
                        let brush = CreateSolidBrush(rgb(255, 255, 255));
                        let old = SelectObject(dc, brush as HGDIOBJ);
                        let text: Vec<u16> = label.encode_utf16().collect();
                        let mut rect = windows_sys::Win32::Foundation::RECT { left: x + radius + 6, top: y - 12, right: x + radius + 20 + text.len() as i32 * 8, bottom: y + 12 };
                        windows_sys::Win32::Graphics::Gdi::DrawTextW(dc, text.as_ptr(), text.len() as i32, &mut rect, 0);
                        SelectObject(dc, old);
                        DeleteGdiObject(brush as HGDIOBJ);
                    }
                }
                SelectObject(dc, old_pen);
                SelectObject(dc, old_brush);
                DeleteGdiObject(pen as HGDIOBJ);
                EndPaint(hwnd, &paint);
                0
            }
            WM_DESTROY => 0,
            _ => DefWindowProcW(hwnd, message, wparam, lparam),
        }
    }

    // Reserved for future direct foreground helpers; keep the import intentional.
    #[allow(dead_code)]
    fn mods_down() -> bool {
        unsafe {
            (GetAsyncKeyState(VK_CONTROL as i32) & 0x8000u16 as i16) != 0
                || (GetAsyncKeyState(VK_SHIFT as i32) & 0x8000u16 as i16) != 0
                || (GetAsyncKeyState(VK_MENU as i32) & 0x8000u16 as i16) != 0
                || (GetAsyncKeyState(VK_LWIN as i32) & 0x8000u16 as i16) != 0
        }
    }

    #[allow(dead_code)]
    fn current_thread() -> u32 { unsafe { GetCurrentThreadId() } }

    #[allow(dead_code)]
    fn foreground() -> HWND { unsafe { GetForegroundWindow() } }

    #[allow(dead_code)]
    fn process_of(hwnd: HWND) -> u32 { let mut pid = 0u32; unsafe { GetWindowThreadProcessId(hwnd, &mut pid); } pid }

    #[allow(dead_code)]
    fn window_title_of(hwnd: HWND) -> String { title_of(hwnd) }
}

#[cfg(windows)]
pub use imp::{annotate, annotations_state, background_click, background_key, background_scroll, background_type, capture_screen_png, clear_annotations, pause_manual, spawn_owner_input_watcher, window_tree_uia};