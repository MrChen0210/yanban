use crate::install::{self, Options, Result, Scope, DIR_NAME, NAME, VERSION};
use std::{cell::RefCell, mem::zeroed, path::PathBuf, ptr::{null, null_mut}, sync::mpsc, time::Duration};
use windows_sys::Win32::{
    Foundation::{HWND, LPARAM, LRESULT, RECT, WPARAM},
    Graphics::Gdi::*,
    System::LibraryLoader::GetModuleHandleW,
    UI::{Controls::*, HiDpi::GetDpiForSystem, Input::KeyboardAndMouse::{EnableWindow, SetFocus}, WindowsAndMessaging::*},
};

const WIDTH: i32 = 720;
const HEIGHT: i32 = 446;
const BACK: i32 = 100;
const NEXT: i32 = 101;
const CANCEL: i32 = 102;
const USER: i32 = 103;
const MACHINE: i32 = 104;
const LOCATION: i32 = 105;
const BROWSE: i32 = 106;
const SPACE: i32 = 107;
const DESKTOP: i32 = 108;
const START: i32 = 109;
const PIN: i32 = 110;
const LAUNCH: i32 = 111;
const PIN_FOLDER: i32 = 112;
const KEEP: i32 = 113;
const DELETE: i32 = 114;
const ERROR: i32 = 115;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Page { Welcome, Scope, Location, Shortcuts, Confirm, Working, Done, Remove, Removed, Cancelled }

struct Arguments {
    options: Options,
    silent: bool,
    uninstall: bool,
    data_choice: Option<bool>,
}

fn parse(args: impl IntoIterator<Item = std::ffi::OsString>) -> Result<Arguments> {
    let mut scope = Scope::Machine;
    let mut portable = false;
    let mut dir = None;
    let mut desktop = true;
    let mut start = true;
    let mut silent = false;
    let mut uninstall = false;
    let mut run_after_install = true;
    let mut upgrade = false;
    let mut data_choice = None;
    let mut iter = args.into_iter();
    while let Some(arg) = iter.next() {
        match arg.to_str() {
            Some("--silent" | "/S") => silent = true,
            Some("--uninstall") => uninstall = true,
            Some("--upgrade") => upgrade = true,
            Some("--all-users") => scope = Scope::Machine,
            Some("--current-user") => scope = Scope::User,
            Some("--portable") => portable = true,
            Some("--dir" | "--install-dir") => dir = Some(PathBuf::from(iter.next().ok_or("--dir 后需要安装位置")?)),
            Some("--desktop") => desktop = true,
            Some("--no-desktop") => desktop = false,
            Some("--start-menu") => start = true,
            Some("--no-start-menu") => start = false,
            Some("--no-launch") => run_after_install = false,
            Some("--keep-data" | "--delete-data") if data_choice.is_none() => {
                data_choice = Some(arg == "--delete-data");
            }
            _ => return Err("安装器参数无效".into()),
        }
    }
    if data_choice.is_some() && !(silent && uninstall) {
        return Err("数据处理参数仅用于静默卸载".into());
    }
    if upgrade && uninstall {
        return Err("升级与卸载不能同时使用".into());
    }
    if upgrade {
        // Existing shortcuts/taskbar entries are preserved; the updater never
        // recreates them for an in-place upgrade.
        desktop = false;
        start = false;
    }
    if portable && (!silent || dir.is_none() || scope!=Scope::User || desktop || start || run_after_install || uninstall) {
        return Err("便携模式需要 --silent --current-user --dir <空目录> --no-desktop --no-start-menu --no-launch".into());
    }
    let dir = match dir { Some(dir) => dir, None => install::default_path(scope)? };
    Ok(Arguments { options: Options { portable, scope, dir, desktop, start, pin_guide: true, run_after_install, upgrade }, silent, uninstall, data_choice })
}

fn install_args(options: &Options) -> String {
    format!(r#"--silent --all-users --dir "{}" --no-launch {} {} {}"#, options.dir.display(),
        if options.upgrade { "--upgrade" } else { "" },
        if options.desktop { "--desktop" } else { "--no-desktop" },
        if options.start { "--start-menu" } else { "--no-start-menu" })
}

fn apply(options: &Options, owner: HWND, silent: bool) -> Result<()> {
    install::validate(options)?;
    if options.scope == Scope::Machine && !install::elevated() {
        install::elevate(owner, &install_args(options))?;
        return if silent && options.run_after_install { install::launch(&options.dir) } else { Ok(()) };
    }
    install::install(options)?;
    if silent && options.run_after_install { install::launch(&options.dir) } else { Ok(()) }
}

fn remove(delete_data: bool, owner: HWND) -> Result<()> {
    if install::uninstall_scope()? == Scope::Machine && !install::elevated() {
        install::elevate(owner, "--uninstall --silent --keep-data")?;
        return if delete_data { install::remove_data() } else { Ok(()) };
    }
    install::uninstall(delete_data)
}

pub fn run() -> u8 {
    let args: Vec<_> = std::env::args_os().skip(1).collect();
    if args.iter().any(|a| a == "--update-service") {
        // 系统更新服务入口：只在点击更新被计划任务触发时运行，完事即停。
        return match install::run_update_service() { Ok(()) => 0, Err(_) => 1 };
    }
    let quiet = args.iter().any(|a| a == "--silent" || a == "/S");
    let arguments = match parse(args) {
        Ok(arguments) => arguments,
        Err(error) => {
            if !quiet { notice(null_mut(), &error, MB_ICONERROR); }
            return 2;
        }
    };
    if arguments.silent {
        let result = if arguments.uninstall { remove(arguments.data_choice.unwrap_or(false), null_mut()) }
            else { apply(&arguments.options, null_mut(), true) };
        if let Err(error) = result {
            eprintln!("{error}");
            return 1;
        }
        return 0;
    }
    if arguments.uninstall {
        if let Err(error) = install::uninstall_scope() {
            notice(null_mut(), &error, MB_ICONERROR);
            return 1;
        }
    }
    let result = unsafe { show(arguments) };
    match result {
        Ok(code) => code,
        Err(error) => { notice(null_mut(), &error, MB_ICONERROR); 1 }
    }
}

fn notice(owner: HWND, text: &str, kind: u32) {
    unsafe { MessageBoxW(owner, install::wide(text).as_ptr(), install::wide(NAME).as_ptr(), MB_OK | kind); }
}

fn color(r: u32, g: u32, b: u32) -> u32 { r | (g << 8) | (b << 16) }

struct Wizard {
    page: Page,
    options: Options,
    fonts: [HFONT; 3],
    background: HBRUSH,
    rail: HBRUSH,
    icon: HICON,
    scale: u32,
    children: Vec<HWND>,
    pending: Option<mpsc::Receiver<Result<()>>>,
    removing: bool,
    exit_code: u8,
}

impl Wizard {
    fn px(&self, x: i32) -> i32 { x * self.scale as i32 / 96 }

    unsafe fn control(&mut self, parent: HWND, class: &str, text: &str, id: i32,
                      style: u32, ex: u32, rect: [i32; 4], font: usize) -> HWND {
        let [x, y, width, height] = rect.map(|i| self.px(i));
        let hw = CreateWindowExW(ex, install::wide(class).as_ptr(), install::wide(text).as_ptr(),
            WS_CHILD | WS_VISIBLE | style, x, y, width, height, parent,
            id as isize as _, GetModuleHandleW(null()), null());
        if !hw.is_null() {
            SendMessageW(hw, WM_SETFONT, self.fonts[font] as usize, 1);
            self.children.push(hw);
        }
        hw
    }

    unsafe fn label(&mut self, h: HWND, text: &str, id: i32, rect: [i32; 4], font: usize) {
        self.control(h, "STATIC", text, id, 0, 0, rect, font);
    }

    unsafe fn button(&mut self, h: HWND, text: &str, id: i32, rect: [i32; 4], style: i32) -> HWND {
        self.control(h, "BUTTON", text, id, WS_TABSTOP | style as u32, 0, rect, 0)
    }

    unsafe fn checkbox(&mut self, h: HWND, text: &str, id: i32, y: i32, checked: bool) {
        let box_handle = self.button(h, text, id, [219, y, 462, 32], BS_AUTOCHECKBOX);
        SendMessageW(box_handle, BM_SETCHECK, if checked { BST_CHECKED as usize } else { 0 }, 0);
    }

    unsafe fn radio_pair(&mut self, h: HWND, first: (i32, &str), second: (i32, &str), selected: i32) {
        let a = self.button(h, first.1, first.0, [219, 126, 454, 31], BS_AUTORADIOBUTTON | WS_GROUP as i32);
        let b = self.button(h, second.1, second.0, [219, 187, 454, 31], BS_AUTORADIOBUTTON);
        SendMessageW(if selected == first.0 { a } else { b }, BM_SETCHECK, BST_CHECKED as usize, 0);
    }

    unsafe fn heading(&mut self, h: HWND, text: &str, detail: &str) {
        self.label(h, text, 0, [219, 31, 463, 38], 1);
        self.label(h, detail, 0, [219, 78, 463, 44], 0);
    }

    unsafe fn rebuild(&mut self, h: HWND) {
        for child in self.children.drain(..) { DestroyWindow(child); }
        match self.page {
            Page::Welcome => {
                self.heading(h, "欢迎安装研伴", "向导将安装研伴桌面应用。");
                self.label(h, "您可以选择安装范围、保存位置，以及需要创建的快捷方式。", 0, [219, 144, 448, 57], 0);
                self.label(h, "安装结束后，可在 Windows 设置中管理或卸载研伴。", 0, [219, 214, 448, 57], 0);
            }
            Page::Scope => {
                self.heading(h, "选择安装范围", "请选择哪些 Windows 用户可以启动研伴。");
                let selected = if self.options.scope == Scope::User { USER } else { MACHINE };
                let user_name = std::env::var("USERNAME").unwrap_or_else(|_| "当前用户".to_string());
                let user_label = format!("仅为我安装（{user_name}）");
                self.radio_pair(h, (MACHINE, "为使用这台电脑的任何人安装（所有用户）"), (USER, &user_label), selected);
                self.label(h, "安装到 Program Files，需要管理员权限。", 0, [241, 158, 420, 21], 0);
                self.label(h, "安装到当前账户目录，不需要管理员权限。", 0, [241, 220, 420, 32], 0);
            }
            Page::Location => {
                self.heading(h, "选择安装位置", "选择本机固定磁盘上的位置。您可以修改预填的目录。");
                let text = self.options.dir.to_string_lossy().into_owned();
                let edit = self.control(h, "EDIT", &text, LOCATION, WS_TABSTOP | ES_AUTOHSCROLL as u32,
                    WS_EX_CLIENTEDGE, [219, 135, 354, 31], 0);
                SendMessageW(edit, EM_SETLIMITTEXT, 220, 0);
                self.button(h, "浏览…", BROWSE, [588, 135, 89, 31], BS_PUSHBUTTON);
                self.label(h, "", SPACE, [219, 189, 458, 56], 0);
                self.label(h, "", ERROR, [219, 291, 458, 58], 0);
                self.refresh_space(h);
            }
            Page::Shortcuts => {
                self.heading(h, "选择快捷方式", "勾选需要由安装器创建的快捷方式。");
                self.checkbox(h, "创建桌面快捷方式", DESKTOP, 129, self.options.desktop);
                self.checkbox(h, "添加开始菜单项", START, 172, self.options.start);
                self.checkbox(h, "安装后显示任务栏固定指引", PIN, 215, self.options.pin_guide);
                self.label(h, "任务栏固定需要在 Windows 菜单中确认。", 0, [241, 250, 435, 46], 0);
            }
            Page::Confirm => {
                self.heading(h, "准备安装", "请检查选项，确认后开始安装。");
                let scope = if self.options.scope == Scope::User { "当前用户" } else { "所有用户，需要管理员权限" };
                let desktop = if self.options.desktop { "创建" } else { "跳过" };
                let start = if self.options.start { "添加" } else { "跳过" };
                let pin = if self.options.pin_guide { "显示" } else { "跳过" };
                self.label(h, &format!("安装范围　{scope}\r\n安装位置　{}\r\n桌面快捷方式　{desktop}\r\n开始菜单　{start}\r\n任务栏固定指引　{pin}", self.options.dir.display()), 0, [219, 129, 458, 146], 0);
                self.label(h, "", ERROR, [219, 287, 458, 69], 0);
            }
            Page::Working => {
                if self.removing { self.heading(h, "正在卸载研伴", "正在清理应用文件与 Windows 卸载记录。"); }
                else { self.heading(h, "正在安装研伴", "正在复制文件、校验并写入 Windows 安装记录。"); }
                let bar = self.control(h, "msctls_progress32", "", 0, PBS_MARQUEE, 0, [219, 153, 458, 15], 0);
                SendMessageW(bar, PBM_SETMARQUEE, 1, 26);
            }
            Page::Done => {
                self.heading(h, "安装完成", "研伴已安装，可以从快捷方式或安装目录启动。");
                self.checkbox(h, "完成后立即运行研伴", LAUNCH, 141, true);
                if self.options.pin_guide {
                    self.label(h, "固定到任务栏：打开文件位置，右键研伴。在较新 Windows 上可能要先选“显示更多选项”，再选“固定到任务栏”。也可以启动后右键任务栏上的研伴图标。", 0, [219, 195, 459, 96], 0);
                    self.button(h, "打开文件位置", PIN_FOLDER, [219, 300, 147, 34], BS_PUSHBUTTON);
                }
                self.label(h, "", ERROR, [219, 339, 458, 30], 0);
            }
            Page::Remove => {
                self.heading(h, "卸载研伴", "请先退出该安装的全部研伴窗口，再选择如何处理当前 Windows 账户的数据。");
                self.radio_pair(h, (KEEP, "保留本地数据"), (DELETE, "删除本地数据"), KEEP);
                self.label(h, "重新安装后可继续使用已有数据。", 0, [241, 158, 430, 22], 0);
                let paths = install::data_locations().map(|p| format!("删除当前账户的数据目录\r\n{}\r\n{}", p[0].display(), p[1].display()))
                    .unwrap_or_else(|error| error);
                self.label(h, &paths, 0, [241, 220, 428, 92], 2);
                self.label(h, "", ERROR, [219, 285, 458, 72], 0);
            }
            Page::Removed => self.heading(h, "卸载完成", "研伴已从 Windows 的应用列表移除。"),
            Page::Cancelled => {
                if self.removing {
                    self.heading(h, "卸载已取消", "研伴卸载向导已取消，本次卸载未完成。");
                    self.label(h, "研伴仍保留在此电脑上。如需卸载，请重新运行卸载程序。", 0, [219, 144, 448, 57], 0);
                } else {
                    self.heading(h, "安装已取消", "研伴安装向导已取消，本次安装未完成。");
                    self.label(h, "如需继续安装，请重新运行安装程序。", 0, [219, 144, 448, 57], 0);
                }
            }
        }
        if self.page != Page::Working {
            let back = matches!(self.page, Page::Scope | Page::Location | Page::Shortcuts | Page::Confirm);
            if back { self.button(h, "上一步", BACK, [219, 386, 96, 34], BS_PUSHBUTTON | WS_GROUP as i32); }
            let done = matches!(self.page, Page::Done | Page::Removed | Page::Cancelled);
            if !done { self.button(h, "取消", CANCEL, [458, 386, 96, 34], BS_PUSHBUTTON | WS_GROUP as i32); }
            let text = match self.page { Page::Confirm => "安装", Page::Remove => "卸载", Page::Done | Page::Removed => "完成", Page::Cancelled => "关闭", _ => "下一步" };
            let next = self.button(h, text, NEXT, [573, 386, 104, 34], BS_DEFPUSHBUTTON);
            SetFocus(next);
        }
        InvalidateRect(h, null(), 1);
    }

    unsafe fn is_checked(h: HWND, id: i32) -> bool {
        SendMessageW(GetDlgItem(h, id), BM_GETCHECK, 0, 0) == BST_CHECKED as isize
    }

    unsafe fn text(h: HWND, id: i32) -> String {
        let control = GetDlgItem(h, id);
        let mut buffer = [0u16; 512];
        let n = GetWindowTextW(control, buffer.as_mut_ptr(), buffer.len() as i32) as usize;
        String::from_utf16_lossy(&buffer[..n])
    }

    unsafe fn set_text(h: HWND, id: i32, text: &str) {
        let control = GetDlgItem(h, id);
        if !control.is_null() { SetWindowTextW(control, install::wide(text).as_ptr()); }
    }

    unsafe fn refresh_space(&self, h: HWND) {
        let required = install::required_space() as f64 / 1048576.0;
        match install::space(&self.options) {
            Ok(s) => {
                Self::set_text(h, SPACE, &format!("所需空间  {required:.1} MiB\r\n可用空间  {:.1} MiB", s.available as f64 / 1048576.0));
                Self::set_text(h, ERROR, if s.available < s.required { "磁盘空间不足，请选择其他安装位置" } else { "" });
            }
            Err(e) => {
                Self::set_text(h, SPACE, &format!("所需空间  {required:.1} MiB\r\n可用空间  暂不可用"));
                Self::set_text(h, ERROR, &e);
            }
        }
    }

    unsafe fn begin(&mut self, h: HWND, delete: bool) {
        let (send, recv) = mpsc::channel();
        let options = self.options.clone();
        let deleting = self.removing;
        let handle = h as usize;
        std::thread::spawn(move || {
            let owner = handle as HWND;
            let result = if deleting { remove(delete, owner) } else { apply(&options, owner, false) };
            std::thread::sleep(Duration::from_millis(450));
            let _ = send.send(result);
        });
        self.pending = Some(recv);
        self.page = Page::Working;
        self.rebuild(h);
        SetTimer(h, 1, 70, None);
    }

    unsafe fn poll(&mut self, h: HWND) {
        let Some(rx) = &self.pending else { return; };
        let result = match rx.try_recv() {
            Ok(result) => result,
            Err(mpsc::TryRecvError::Empty) => return,
            Err(mpsc::TryRecvError::Disconnected) => Err("安装操作意外结束".into()),
        };
        self.pending = None;
        KillTimer(h, 1);
        self.page = match (&result, self.removing) {
            (Ok(_), false) => Page::Done,
            (Ok(_), true) => Page::Removed,
            (Err(_), false) => Page::Confirm,
            (Err(_), true) => Page::Remove,
        };
        self.exit_code = if result.is_ok() { 0 } else { 1 };
        self.rebuild(h);
        if let Err(error) = result { Self::set_text(h, ERROR, &error); }
    }

    /// X / 取消 / Esc 共用：完成类页面直接关；写入中提示等待（安装线程无安全中止点，
    /// 强行退出会留半成品）；其余页面先确认，确认后跳「已取消」页而不是直接关窗。
    /// 返回 true 表示已处理（调用方不要再走默认关闭）。
    unsafe fn request_cancel(&mut self, h: HWND) -> bool {
        if matches!(self.page, Page::Done | Page::Removed | Page::Cancelled) {
            DestroyWindow(h);
            return true;
        }
        if self.pending.is_some() {
            let text = if self.removing {
                "研伴正在卸载，暂时无法取消。\r\n\r\n请等待卸载完成后再关闭向导。"
            } else {
                "研伴正在安装，暂时无法取消。\r\n\r\n请等待安装完成后再关闭向导，以免留下未完成的安装。"
            };
            MessageBoxW(h, install::wide(text).as_ptr(),
                install::wide(if self.removing { "正在卸载研伴" } else { "正在安装研伴" }).as_ptr(),
                MB_OK | MB_ICONINFORMATION);
            InvalidateRect(h, null(), 1);
            return true;
        }
        let (title, text) = if self.removing {
            ("确认退出卸载", "确定要退出研伴卸载向导吗？\r\n\r\n卸载尚未完成，退出后本次卸载将被取消。")
        } else {
            ("确认退出安装", "确定要退出研伴安装向导吗？\r\n\r\n安装尚未完成，退出后本次安装将被取消。")
        };
        if MessageBoxW(h, install::wide(text).as_ptr(), install::wide(title).as_ptr(),
            MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2) == IDYES {
            self.page = Page::Cancelled;
            self.exit_code = 3;
            self.rebuild(h);
        } else {
            InvalidateRect(h, null(), 1);
        }
        true
    }

    unsafe fn command(&mut self, h: HWND, id: i32, notification: u32) {
        if id == LOCATION && notification == EN_CHANGE && self.page == Page::Location {
            self.options.dir = PathBuf::from(Self::text(h, LOCATION));
            self.refresh_space(h);
            return;
        }
        if notification != 0 { return; }
        if id == CANCEL || id == IDCANCEL { self.request_cancel(h); return; }
        if id == BROWSE && self.page == Page::Location {
            match install::browse(h, &self.options) {
                Ok(Some(path)) => {
                    self.options.dir = if self.options.scope == Scope::Machine { path.join(DIR_NAME) } else { path };
                    Self::set_text(h, LOCATION, &self.options.dir.to_string_lossy());
                    self.refresh_space(h);
                }
                Ok(None) => {},
                Err(error) => Self::set_text(h, ERROR, &error),
            }
            return;
        }
        if id == PIN_FOLDER && self.page == Page::Done {
            if let Err(error) = install::open_pin_target(&self.options.dir) { Self::set_text(h, ERROR, &error); }
            return;
        }
        if self.page == Page::Shortcuts && [DESKTOP, START, PIN].contains(&id) {
            self.options.desktop = Self::is_checked(h, DESKTOP);
            self.options.start = Self::is_checked(h, START);
            self.options.pin_guide = Self::is_checked(h, PIN);
            return;
        }
        if id == NEXT || id == IDOK {
            self.page = match self.page {
                Page::Welcome => Page::Scope,
                Page::Scope => {
                    let scope = if Self::is_checked(h, MACHINE) { Scope::Machine } else { Scope::User };
                    if scope != self.options.scope {
                        match install::default_path(scope) {
                            Ok(path) => { self.options.dir = path; self.options.scope = scope; }
                            Err(error) => { notice(h, &error, MB_ICONERROR); return; }
                        }
                    }
                    Page::Location
                }
                Page::Location => {
                    self.options.dir = PathBuf::from(Self::text(h, LOCATION));
                    if let Err(error) = install::validate(&self.options) { Self::set_text(h, ERROR, &error); return; }
                    Page::Shortcuts
                }
                Page::Shortcuts => Page::Confirm,
                Page::Confirm => { self.begin(h, false); return; }
                Page::Remove => {
                    let delete_data = Self::is_checked(h, DELETE);
                    if delete_data {
                        let paths = install::data_locations().map(|p| format!("\r\n{}\r\n{}", p[0].display(), p[1].display()))
                            .unwrap_or_default();
                        let prompt = format!("此操作会永久删除当前 Windows 账户的研伴数据，无法恢复。{paths}\r\n\r\n确定继续删除吗？");
                        if MessageBoxW(h, install::wide(prompt).as_ptr(), install::wide("确认删除研伴数据").as_ptr(),
                            MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2) != IDYES { return; }
                    }
                    self.begin(h, delete_data);
                    return;
                }
                Page::Done => {
                    if Self::is_checked(h, LAUNCH) {
                        if let Err(error) = install::launch(&self.options.dir) { Self::set_text(h, ERROR, &error); return; }
                    }
                    DestroyWindow(h);
                    return;
                }
                Page::Removed | Page::Cancelled => { DestroyWindow(h); return; }
                Page::Working => return,
            };
        } else if id == BACK {
            self.page = match self.page {
                Page::Scope => Page::Welcome, Page::Location => Page::Scope,
                Page::Shortcuts => Page::Location, Page::Confirm => Page::Shortcuts,
                _ => return,
            };
        } else { return; }
        self.rebuild(h);
    }

    unsafe fn paint(&self, h: HWND) {
        let mut ps: PAINTSTRUCT = zeroed();
        let dc = BeginPaint(h, &mut ps);
        let mut bounds: RECT = zeroed();
        GetClientRect(h, &mut bounds);
        FillRect(dc, &bounds, self.background);
        bounds.right = self.px(186);
        FillRect(dc, &bounds, self.rail);
        if !self.icon.is_null() {
            DrawIconEx(dc, self.px(30), self.px(37), self.icon, self.px(46), self.px(46), 0, null_mut(), DI_NORMAL);
        }
        SetBkMode(dc, TRANSPARENT as i32);
        SelectObject(dc, self.fonts[1]);
        SetTextColor(dc, color(19, 60, 115));
        let mut rect = RECT { left: self.px(29), top: self.px(102), right: self.px(166), bottom: self.px(177) };
        DrawTextW(dc, install::wide(NAME).as_ptr(), -1, &mut rect, DT_LEFT | DT_WORDBREAK);
        SelectObject(dc, self.fonts[2]);
        let mut rect = RECT { left: self.px(29), top: self.px(371), right: self.px(166), bottom: self.px(425) };
        DrawTextW(dc, install::wide(if self.removing { "Windows 卸载".into() } else { format!("Windows 安装\r\n版本 {VERSION}") }).as_ptr(), -1, &mut rect, DT_LEFT);
        EndPaint(h, &ps);
    }
}

impl Drop for Wizard {
    fn drop(&mut self) { unsafe {
        for font in self.fonts { DeleteObject(font); }
        DeleteObject(self.background);
        DeleteObject(self.rail);
    } }
}

unsafe extern "system" fn window(h: HWND, msg: u32, w: WPARAM, l: LPARAM) -> LRESULT {
    if msg == WM_NCCREATE {
        let create = &*(l as *const CREATESTRUCTW);
        SetWindowLongPtrW(h, GWLP_USERDATA, create.lpCreateParams as isize);
    }
    if msg == WM_DESTROY { PostQuitMessage(0); return 0; }
    if msg == WM_ERASEBKGND { return 1; }
    let state = GetWindowLongPtrW(h, GWLP_USERDATA) as *const RefCell<Wizard>;
    if let Some(state) = state.as_ref() {
        match msg {
            WM_PAINT => if let Ok(wizard) = state.try_borrow() { wizard.paint(h); return 0; },
            WM_CTLCOLORSTATIC | WM_CTLCOLORBTN => if let Ok(wizard) = state.try_borrow() {
                SetBkMode(w as HDC, TRANSPARENT as i32);
                let color = if GetDlgCtrlID(l as HWND) == ERROR { color(153, 41, 50) } else { color(28, 48, 76) };
                SetTextColor(w as HDC, color);
                return wizard.background as isize;
            },
            WM_TIMER => if let Ok(mut wizard) = state.try_borrow_mut() { wizard.poll(h); return 0; },
            WM_COMMAND => if let Ok(mut wizard) = state.try_borrow_mut() {
                wizard.command(h, (w & 0xffff) as i32, (w >> 16) as u32);
                return 0;
            },
            WM_CLOSE => if let Ok(mut wizard) = state.try_borrow_mut() { wizard.request_cancel(h); return 0; },
            _ => {},
        }
    }
    DefWindowProcW(h, msg, w, l)
}

unsafe fn show(args: Arguments) -> Result<u8> {
    SetProcessDPIAware();
    let scale = GetDpiForSystem().max(96);
    let instance = GetModuleHandleW(null());
    let class = install::wide("YanbanSetupWizard");
    let icon = LoadIconW(instance, 1usize as _);
    let style = WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX;
    let wc = WNDCLASSW { lpfnWndProc: Some(window), hInstance: instance, hIcon: icon,
        hCursor: LoadCursorW(null_mut(), IDC_ARROW), lpszClassName: class.as_ptr(), ..zeroed() };
    if RegisterClassW(&wc) == 0 { return Err("无法注册安装向导窗口".into()); }
    let controls = INITCOMMONCONTROLSEX { dwSize: std::mem::size_of::<INITCOMMONCONTROLSEX>() as u32,
        dwICC: ICC_PROGRESS_CLASS };
    InitCommonControlsEx(&controls);
    let font = |size: i32, weight: i32| CreateFontW(-(size * scale as i32 / 96), 0, 0, 0, weight,
        0, 0, 0, DEFAULT_CHARSET as u32, 0, 0, CLEARTYPE_QUALITY as u32, 0,
        install::wide("Microsoft YaHei UI").as_ptr());
    let wizard = Box::new(RefCell::new(Wizard {
        page: if args.uninstall { Page::Remove } else { Page::Welcome }, options: args.options,
        scale, fonts: [font(16, 400), font(26, 700), font(14, 400)], icon,
        background: CreateSolidBrush(color(249, 252, 255)), rail: CreateSolidBrush(color(221, 235, 255)),
        children: Vec::new(), pending: None, removing: args.uninstall, exit_code: 3,
    }));
    let mut rect = RECT { left: 0, top: 0, right: wizard.borrow().px(WIDTH), bottom: wizard.borrow().px(HEIGHT) };
    AdjustWindowRectEx(&mut rect, style, 0, WS_EX_CONTROLPARENT);
    let width = rect.right - rect.left;
    let height = rect.bottom - rect.top;
    let mut screen: RECT = zeroed();
    SystemParametersInfoW(SPI_GETWORKAREA, 0, (&mut screen as *mut RECT).cast(), 0);
    let x = screen.left + ((screen.right - screen.left - width) / 2).max(0);
    let y = screen.top + ((screen.bottom - screen.top - height) / 2).max(0);
    let caption = format!("{NAME}{}向导", if args.uninstall { "卸载" } else { "安装" });
    let h = CreateWindowExW(WS_EX_CONTROLPARENT, class.as_ptr(), install::wide(caption).as_ptr(),
        style, x, y, width, height, null_mut(), null_mut(), instance, (&*wizard as *const RefCell<Wizard>).cast());
    if h.is_null() { return Err("无法创建安装向导窗口".into()); }
    wizard.borrow_mut().rebuild(h);
    EnableWindow(h, 1);
    ShowWindow(h, SW_SHOW);
    let mut message: MSG = zeroed();
    while GetMessageW(&mut message, null_mut(), 0, 0) > 0 {
        if IsDialogMessageW(h, &message) == 0 {
            TranslateMessage(&message);
            DispatchMessageW(&message);
        }
    }
    Ok(wizard.into_inner().exit_code)
}
