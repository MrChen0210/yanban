use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    ffi::{OsStr, OsString}, fs::{self, OpenOptions}, io::{self, Write},
    os::windows::{ffi::{OsStrExt, OsStringExt}, fs::MetadataExt, process::CommandExt},
    path::{Component, Path, PathBuf}, process::Command, ptr::{null, null_mut},
};
use windows::{
    core::{Interface, PCWSTR},
    Win32::{
        Foundation::HWND as ComWindow,
        System::Com::{CoCreateInstance, CoInitializeEx, CoTaskMemFree, CoUninitialize,
            IPersistFile, CLSCTX_INPROC_SERVER, COINIT_APARTMENTTHREADED, STGM_READ},
        UI::Shell::{FOLDERID_PublicDesktop, FOLDERID_CommonPrograms,
            FOLDERID_Desktop, FOLDERID_LocalAppData, FOLDERID_ProgramFiles, FOLDERID_Programs,
            FOLDERID_RoamingAppData, FileOpenDialog, IFileOpenDialog, IShellItem, IShellLinkW,
            SHCreateItemFromParsingName, SHGetKnownFolderPath, ShellLink, FOS_FORCEFILESYSTEM,
            FOS_NOCHANGEDIR, FOS_PICKFOLDERS, KF_FLAG_DEFAULT, SIGDN_FILESYSPATH},
    },
};
use windows_sys::Win32::{
    Foundation::{CloseHandle, HWND},
    Storage::FileSystem::{GetDiskFreeSpaceExW, GetDriveTypeW, FILE_ATTRIBUTE_REPARSE_POINT},
    System::{SystemInformation::GetSystemDirectoryW, Threading::{GetExitCodeProcess, WaitForSingleObject}},
    UI::{Shell::{ShellExecuteExW, ShellExecuteW, IsUserAnAdmin, SHELLEXECUTEINFOW,
        SEE_MASK_NOCLOSEPROCESS, SEE_MASK_FLAG_NO_UI}, WindowsAndMessaging::{SW_HIDE, SW_SHOWNORMAL}},
};
use winreg::{enums::*, RegKey};

pub type Result<T> = std::result::Result<T, String>;
pub const NAME: &str = if cfg!(setup_acceptance) { "研伴安装验收" } else { "研伴" };
pub const ID: &str = if cfg!(setup_acceptance) { "cn.yanban.app.setup-acceptance" } else { "cn.yanban.app" };
pub const VERSION: &str = env!("YANBAN_SETUP_VERSION");
const DESKTOP: &str = "yanban-desktop.exe";
const UNINSTALLER: &str = "Uninstall.exe";
const METADATA: &str = "install.json";
const PAYLOAD: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/desktop-payload.bin"));
pub const CREATE_NO_WINDOW: u32 = 0x08000000;

#[derive(Clone, Copy, Debug, Default, Deserialize, Serialize, PartialEq, Eq)]
pub enum Scope { #[default] User, Machine }

#[derive(Clone, Debug)]
pub struct Options {
    pub portable: bool,
    pub scope: Scope,
    pub dir: PathBuf,
    pub desktop: bool,
    pub start: bool,
    pub pin_guide: bool,
    pub run_after_install: bool,
    /// In-place update mode: overwrite an existing installation in `dir` (silent
    /// only). Skips the empty-dir / already-installed guards and creates no
    /// shortcuts; reuses the existing uninstall registry key.
    pub update: bool,
    /// When set, wait for this process (the app requesting the update) to exit
    /// before replacing locked executables. Set by the in-app updater.
    pub wait_pid: Option<u32>,
}

#[derive(Debug, Deserialize, Serialize)]
struct Record { scope: Scope, desktop: bool, start: bool, #[serde(default)] portable: bool }

pub fn wide(text: impl AsRef<OsStr>) -> Vec<u16> {
    text.as_ref().encode_wide().chain(Some(0)).collect()
}

fn message(context: &str, error: impl std::fmt::Display) -> String {
    format!("{context}。{error}")
}

struct Apartment;
impl Apartment {
    fn enter() -> Result<Self> {
        unsafe { CoInitializeEx(None, COINIT_APARTMENTTHREADED).ok() }
            .map_err(|e| message("Windows Shell 初始化失败", e))?;
        Ok(Self)
    }
}
impl Drop for Apartment { fn drop(&mut self) { unsafe { CoUninitialize() }; } }

fn known(id: &windows::core::GUID) -> Result<PathBuf> {
    unsafe {
        let path = SHGetKnownFolderPath(id, KF_FLAG_DEFAULT, None)
            .map_err(|e| message("Windows 文件夹不可用", e))?;
        let result = PathBuf::from(OsString::from_wide(path.as_wide()));
        CoTaskMemFree(Some(path.0.cast()));
        Ok(result)
    }
}

pub fn default_path(scope: Scope) -> Result<PathBuf> {
    match scope {
        Scope::User => Ok(known(&FOLDERID_LocalAppData)?.join("Programs").join(NAME)),
        Scope::Machine => Ok(known(&FOLDERID_ProgramFiles)?.join(NAME)),
    }
}

pub fn elevated() -> bool { unsafe { IsUserAnAdmin() != 0 } }

fn reserved(s: &str) -> bool {
    let stem = s.split('.').next().unwrap_or_default().trim_end().to_ascii_uppercase();
    matches!(stem.as_str(), "CON" | "PRN" | "AUX" | "NUL" | "CONIN$" | "CONOUT$")
        || ["COM", "LPT"].iter().any(|p| stem.strip_prefix(p).is_some_and(|n| {
            matches!(n, "1" | "2" | "3" | "4" | "5" | "6" | "7" | "8" | "9" | "¹" | "²" | "³")
        }))
}

fn absolute_local(path: &Path) -> bool {
    let text = path.to_string_lossy();
    let mut parts = path.components();
    matches!(parts.next(), Some(Component::Prefix(p)) if matches!(p.kind(), std::path::Prefix::Disk(_)))
        && matches!(parts.next(), Some(Component::RootDir))
        && path.as_os_str().encode_wide().count() <= 220
        && !text.split(['\\', '/']).any(|p| p == "." || p == "..")
        && parts.all(|part| match part {
            Component::Normal(name) => {
                let s = name.to_string_lossy();
                !s.ends_with([' ', '.']) && !reserved(&s)
                    && !s.chars().any(|c| c.is_control() || ['<', '>', ':', '"', '|', '?', '*'].contains(&c))
            }
            _ => false,
        })
        && path.parent().is_some() && path.file_name().is_some()
}

fn check_ancestors(path: &Path) -> Result<&Path> {
    let mut nearest = None;
    for p in path.ancestors().filter(|p| p.has_root()) {
        match fs::symlink_metadata(p) {
            Ok(m) if m.is_dir() && m.file_attributes() & FILE_ATTRIBUTE_REPARSE_POINT == 0 => {
                nearest.get_or_insert(p);
            }
            Ok(_) => return Err("路径包含文件或重解析点，请选择本机目录".into()),
            Err(e) if e.kind() == io::ErrorKind::NotFound => {},
            Err(e) => return Err(message("无法读取安装路径", e)),
        }
    }
    nearest.ok_or_else(|| "安装卷不存在".into())
}

fn same_path(a: &Path, b: &Path) -> bool {
    match (fs::canonicalize(a), fs::canonicalize(b)) {
        (Ok(a), Ok(b)) => a == b || a.to_string_lossy().eq_ignore_ascii_case(&b.to_string_lossy()),
        _ => a == b || a.to_string_lossy().eq_ignore_ascii_case(&b.to_string_lossy()),
    }
}

pub struct Space { pub required: u64, pub available: u64 }
impl Space {
    fn check(&self) -> Result<()> {
        if self.available < self.required { Err("磁盘空间不足，请选择其他安装位置".into()) }
        else { Ok(()) }
    }
}

pub fn required_space() -> u64 {
    let setup = std::env::current_exe().and_then(fs::metadata).map(|m| m.len()).unwrap_or(0);
    (PAYLOAD.len() as u64).saturating_add(setup).saturating_add(8 * 1024 * 1024)
}

pub fn space(options: &Options) -> Result<Space> {
    let path = &options.dir;
    if !absolute_local(path) { return Err("请输入有效的本机绝对路径，例如 D:/应用/研伴".into()); }
    let nearest = check_ancestors(path)?;
    let volume = path.ancestors().filter(|p| p.has_root()).last().ok_or("安装卷不可用")?;
    if unsafe { GetDriveTypeW(wide(volume).as_ptr()) } != 3 {
        return Err("请选择本机固定磁盘".into());
    }
    if path.exists() && fs::read_dir(path).map_err(|e| message("无法读取安装目录", e))?.next().is_some() {
        return Err("安装目录必须为空，请新建或选择空目录".into());
    }
    let mut available = 0;
    if unsafe { GetDiskFreeSpaceExW(wide(nearest).as_ptr(), &mut available, null_mut(), null_mut()) } == 0 {
        return Err(message("无法读取可用空间", io::Error::last_os_error()));
    }
    Ok(Space { required: required_space(), available })
}

pub fn validate(options: &Options) -> Result<()> { space(options)?.check() }

pub fn browse(owner: HWND, options: &Options) -> Result<Option<PathBuf>> {
    let _com = Apartment::enter()?;
    let pick = || -> windows::core::Result<_> { unsafe {
        let dialog: IFileOpenDialog = CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER)?;
        dialog.SetOptions(dialog.GetOptions()? | FOS_PICKFOLDERS | FOS_FORCEFILESYSTEM | FOS_NOCHANGEDIR)?;
        dialog.SetTitle(windows::core::w!("选择研伴安装位置"))?;
        if let Ok(nearest) = check_ancestors(&options.dir) {
            let buffer = wide(nearest);
            let item: windows::core::Result<IShellItem> = SHCreateItemFromParsingName(PCWSTR(buffer.as_ptr()), None);
            if let Ok(folder) = item { let _ = dialog.SetFolder(&folder); }
        }
        if let Err(e) = dialog.Show(Some(ComWindow(owner))) {
            if e.code().0 as u32 == 0x800704c7 { return Ok(None); }
            return Err(e);
        }
        let path = dialog.GetResult()?.GetDisplayName(SIGDN_FILESYSPATH)?;
        let result = PathBuf::from(OsString::from_wide(path.as_wide()));
        CoTaskMemFree(Some(path.0.cast()));
        Ok(Some(result))
    }};
    pick().map_err(|e| message("无法打开文件夹选择器", e))
}

fn registry_path() -> String {
    format!(r"Software\Microsoft\Windows\CurrentVersion\Uninstall\{ID}")
}

fn hive(scope: Scope) -> RegKey {
    RegKey::predef(if scope == Scope::User { HKEY_CURRENT_USER } else { HKEY_LOCAL_MACHINE })
}

fn link_folder(scope: Scope, desktop: bool) -> Result<PathBuf> {
    known(match (scope, desktop) {
        (Scope::User, true) => &FOLDERID_Desktop,
        (Scope::User, false) => &FOLDERID_Programs,
        (Scope::Machine, true) => &FOLDERID_PublicDesktop,
        (Scope::Machine, false) => &FOLDERID_CommonPrograms,
    })
}

fn links(scope: Scope, desktop: bool) -> Result<[PathBuf; 2]> {
    let dir = link_folder(scope, desktop)?;
    Ok([dir.join(format!("{NAME}.lnk")), dir.join(format!("{NAME}（已安装）.lnk"))])
}

fn make_link(scope: Scope, desktop: bool, dir: &Path) -> Result<PathBuf> {
    let path = links(scope, desktop)?.into_iter().find(|p| fs::symlink_metadata(p).is_err_and(|e| e.kind() == io::ErrorKind::NotFound))
        .ok_or("同名快捷方式已存在且无法保留，请先移走旧快捷方式")?;
    // Reserve the name before COM writes it so a concurrent install cannot overwrite another link.
    OpenOptions::new().write(true).create_new(true).open(&path).map_err(|e| message("创建快捷方式失败", e))?;
    let write = || -> windows::core::Result<()> { unsafe {
        let link: IShellLinkW = CoCreateInstance(&ShellLink, None, CLSCTX_INPROC_SERVER)?;
        let exe = wide(dir.join(DESKTOP));
        link.SetPath(PCWSTR(exe.as_ptr()))?;
        link.SetIconLocation(PCWSTR(exe.as_ptr()), 0)?;
        link.SetDescription(PCWSTR(wide(NAME).as_ptr()))?;
        link.SetWorkingDirectory(PCWSTR(wide(dir).as_ptr()))?;
        link.cast::<IPersistFile>()?.Save(PCWSTR(wide(&path).as_ptr()), true)
    }};
    if let Err(e) = write() {
        let _ = fs::remove_file(&path);
        return Err(message("无法写入 Windows 快捷方式", e));
    }
    Ok(path)
}

fn link_matches(path: &Path, exe: &Path) -> bool {
    let read = || -> windows::core::Result<PathBuf> { unsafe {
        let link: IShellLinkW = CoCreateInstance(&ShellLink, None, CLSCTX_INPROC_SERVER)?;
        link.cast::<IPersistFile>()?.Load(PCWSTR(wide(path).as_ptr()), STGM_READ)?;
        let mut target = [0u16; 1024];
        link.GetPath(&mut target, null_mut(), 4)?;
        let len = target.iter().position(|v| *v == 0).unwrap_or(target.len());
        Ok(PathBuf::from(OsString::from_wide(&target[..len])))
    }};
    read().is_ok_and(|target| same_path(&target, exe))
}

fn write_new(path: &Path, payload: &[u8]) -> Result<()> {
    let mut file = OpenOptions::new().create_new(true).write(true).open(path)
        .map_err(|e| message("创建安装文件失败", e))?;
    if let Err(e) = file.write_all(payload).and_then(|_| file.sync_all()) {
        drop(file);
        let _ = fs::remove_file(path);
        return Err(message("写入安装文件失败", e));
    }
    Ok(())
}

fn copy_verified(path: &Path, bytes: &[u8]) -> Result<()> {
    write_new(path, bytes)?;
    let verified = fs::read(path).is_ok_and(|installed| Sha256::digest(&installed) == Sha256::digest(bytes));
    if !verified {
        let _ = fs::remove_file(path);
        return Err("安装文件校验失败".into());
    }
    Ok(())
}

fn write_registration(dir: &Path, setup: &RegKey) -> io::Result<()> {
    let uninstall = dir.join(UNINSTALLER);
    let command = format!(r#""{}" --uninstall"#, uninstall.display());
    setup.set_value("DisplayName", &NAME)?;
    setup.set_value("DisplayVersion", &VERSION)?;
    setup.set_value("Publisher", &"研伴")?;
    setup.set_value("InstallLocation", &dir.to_string_lossy().as_ref())?;
    setup.set_value("DisplayIcon", &format!(r#""{}",0"#, dir.join(DESKTOP).display()))?;
    setup.set_value("UninstallString", &command)?;
    setup.set_value("QuietUninstallString", &format!("{command} --silent --keep-data"))?;
    setup.set_value("NoModify", &1u32)?;
    setup.set_value("NoRepair", &1u32)?;
    setup.set_value("EstimatedSize", &((required_space() / 1024) as u32))?;
    Ok(())
}

pub fn install(options: &Options) -> Result<()> {
    if PAYLOAD.get(..2) != Some(b"MZ") { return Err("安装包未包含桌面程序，请使用完整构件".into()); }
    if options.scope == Scope::Machine && !elevated() { return Err("为所有用户安装需要管理员权限".into()); }
    validate(options)?;
    for scope in if options.portable { Vec::new() } else { vec![Scope::User, Scope::Machine] } {
        match hive(scope).open_subkey(registry_path()) {
            Ok(_) => return Err("此电脑已有研伴安装。请使用应用内更新，或先在 Windows 设置中卸载".into()),
            Err(e) if e.kind() == io::ErrorKind::NotFound => {},
            Err(e) => return Err(message("无法检查现有安装", e)),
        }
    }
    let _com = Apartment::enter()?;
    let dir = &options.dir;
    let was_present = dir.exists();
    if options.scope == Scope::Machine {
        fs::create_dir(dir).map_err(|e| message("无法创建受保护安装目录", e))?;
    } else {
        fs::create_dir_all(dir).map_err(|e| message("无法创建安装目录", e))?;
    }
    check_ancestors(dir)?;
    let desktop = dir.join(DESKTOP);
    let uninstaller = dir.join(UNINSTALLER);
    let metadata = dir.join(METADATA);
    let mut file_paths = Vec::new();
    let mut shortcuts = Vec::new();
    let reg_hive = hive(options.scope);
    let mut registered = false;
    let result = (|| {
        // All files are created exclusively in an empty app directory.
        let self_bytes = fs::read(std::env::current_exe().map_err(|e| message("无法定位安装器", e))?)
            .map_err(|e| message("无法读取卸载载荷", e))?;
        for (path, bytes) in [(&desktop, PAYLOAD), (&uninstaller, &self_bytes[..])] {
            copy_verified(path, bytes)?;
            file_paths.push(path);
        }
        let record = Record { scope: options.scope, desktop: options.desktop, start: options.start, portable: options.portable };
        let bytes = serde_json::to_vec(&record).map_err(|_| "无法生成安装记录")?;
        write_new(&metadata, &bytes)?;
        file_paths.push(&metadata);
        if options.desktop { shortcuts.push(make_link(options.scope, true, dir)?); }
        if options.start { shortcuts.push(make_link(options.scope, false, dir)?); }
        if options.portable { return Ok(()); }
        let (key, disposition) = reg_hive.create_subkey_with_flags(registry_path(), KEY_WRITE)
            .map_err(|e| message("无法添加 Windows 卸载入口", e))?;
        if disposition != REG_CREATED_NEW_KEY { return Err("检测到另一个研伴安装，请重试".into()); }
        registered = true;
        write_registration(dir, &key).map_err(|e| message("无法写入 Windows 卸载入口", e))?;
        Ok(())
    })();
    if result.is_err() {
        if registered { let _ = reg_hive.delete_subkey(registry_path()); }
        for path in shortcuts { let _ = fs::remove_file(path); }
        for path in file_paths { let _ = fs::remove_file(path); }
        if !was_present { let _ = fs::remove_dir(dir); }
    }
    result
}

/// Validate that `dir` is an existing 研伴 installation matching `--dir`, so an
/// in-place update never overwrites an unrelated directory. Portable installs
/// (no registry entry) are validated by their `install.json` only.
fn check_update_target(dir: &Path) -> Result<Record> {
    if !absolute_local(dir) {
        return Err("请输入有效的本机绝对路径，例如 D:/应用/研伴".into());
    }
    check_ancestors(dir)?;
    let record = read_record(dir)
        .map_err(|_| "目标目录不是现有研伴安装（缺少 install.json），拒绝就地更新".to_string())?;
    if !record.portable {
        let key = hive(record.scope)
            .open_subkey(registry_path())
            .map_err(|_| "找不到此安装对应的 Windows 卸载入口，拒绝就地更新".to_string())?;
        let registered: String = key
            .get_value("InstallLocation")
            .map_err(|_| "Windows 安装位置不可读，拒绝就地更新".to_string())?;
        if !same_path(Path::new(&registered), dir) {
            return Err("卸载记录安装位置与目标目录不符，已拒绝覆盖".into());
        }
    }
    Ok(record)
}

fn temp_sibling(path: &Path) -> PathBuf {
    let name = path
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_default();
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    path.with_file_name(format!(".{name}.{}.{nanos}.tmp", std::process::id()))
}

/// Write `bytes` to a temp sibling, verify, then atomically rename over `path`.
/// On any failure the existing file is left untouched so the old version stays.
fn replace_verified(path: &Path, bytes: &[u8]) -> Result<()> {
    let tmp = temp_sibling(path);
    if let Err(e) = write_new(&tmp, bytes) {
        let _ = fs::remove_file(&tmp);
        return Err(e);
    }
    let verified = fs::read(&tmp).is_ok_and(|b| Sha256::digest(&b) == Sha256::digest(bytes));
    if !verified {
        let _ = fs::remove_file(&tmp);
        return Err("更新文件校验失败，已保留旧版本".into());
    }
    // std::fs::rename replaces an existing destination on Windows (MoveFileEx
    // with MOVEFILE_REPLACE_EXISTING); on failure the temp file is discarded.
    if let Err(e) = fs::rename(&tmp, path) {
        let _ = fs::remove_file(&tmp);
        return Err(message("替换安装文件失败（请先完全退出所有研伴窗口）", e));
    }
    Ok(())
}

#[cfg(windows)]
fn wait_pid_exit(pid: u32, timeout_ms: u32) -> Result<()> {
    #[link(name = "kernel32")]
    unsafe extern "system" {
        fn OpenProcess(a: u32, b: i32, c: u32) -> *mut std::ffi::c_void;
        fn WaitForSingleObject(a: *mut std::ffi::c_void, b: u32) -> u32;
        fn CloseHandle(a: *mut std::ffi::c_void) -> i32;
    }
    unsafe {
        // SYNCHRONIZE (0x00100000). A null handle means the process is already
        // gone, which is the desired state.
        let p = OpenProcess(0x00100000, 0, pid);
        if !p.is_null() {
            let result = WaitForSingleObject(p, timeout_ms);
            CloseHandle(p);
            if result != 0 {
                return Err("等待旧进程退出超时，请稍后重试或手动运行安装包".into());
            }
        }
    }
    Ok(())
}

/// In-place update of an existing installation in `options.dir`. Overwrites the
/// running binary, uninstaller and install record (temp + atomic replace, old
/// kept on failure), reuses the existing uninstall registry key to refresh the
/// version/size, and creates no shortcuts.
pub fn install_update(options: &Options) -> Result<()> {
    if PAYLOAD.get(..2) != Some(b"MZ") {
        return Err("安装包未包含桌面程序，请使用完整构件".into());
    }
    if options.scope == Scope::Machine && !elevated() {
        return Err("为所有用户更新需要管理员权限".into());
    }
    // Validate the target BEFORE waiting/replacing anything.
    let record = check_update_target(&options.dir)?;
    // The app that requested the update must exit so its executable is unlocked.
    if let Some(pid) = options.wait_pid {
        #[cfg(windows)]
        wait_pid_exit(pid, 30_000)?;
    }
    let _com = Apartment::enter()?;
    let dir = &options.dir;
    let desktop = dir.join(DESKTOP);
    let uninstaller = dir.join(UNINSTALLER);
    let metadata = dir.join(METADATA);
    let self_bytes = fs::read(std::env::current_exe().map_err(|e| message("无法定位安装器", e))?)
        .map_err(|e| message("无法读取卸载载荷", e))?;
    // Order matters: replace the uninstaller + record first, the running desktop
    // binary last, so a mid-way failure still leaves a launchable previous build.
    replace_verified(&uninstaller, &self_bytes)?;
    let record_bytes = serde_json::to_vec(&record).map_err(|_| "无法生成安装记录")?;
    replace_verified(&metadata, &record_bytes)?;
    replace_verified(&desktop, PAYLOAD)?;
    if !record.portable {
        let key = hive(record.scope)
            .open_subkey_with_flags(registry_path(), KEY_SET_VALUE)
            .map_err(|e| message("无法更新 Windows 卸载入口", e))?;
        key.set_value("DisplayVersion", &VERSION)
            .map_err(|e| message("无法更新版本记录", e))?;
        key.set_value("EstimatedSize", &((required_space() / 1024) as u32))
            .map_err(|e| message("无法更新占用记录", e))?;
    }
    Ok(())
}

fn read_record(dir: &Path) -> Result<Record> {
    let bytes = fs::read(dir.join(METADATA)).map_err(|_| "找不到安装记录")?;
    serde_json::from_slice(&bytes).map_err(|_| "安装记录无效".into())
}

fn install_location() -> Result<(PathBuf, Record)> {
    let current = std::env::current_exe().map_err(|e| message("无法定位卸载程序", e))?;
    let dir = current.parent().ok_or("卸载目录不可用")?;
    if current.file_name() != Some(OsStr::new(UNINSTALLER)) || !absolute_local(dir) {
        return Err("请从 Windows 设置或已安装目录运行卸载程序".into());
    }
    check_ancestors(dir)?;
    let record = read_record(dir)?;
    if record.portable { return Ok((dir.to_owned(), record)); }
    let key = hive(record.scope).open_subkey(registry_path()).map_err(|_| "找不到此安装对应的 Windows 卸载入口")?;
    let registered: String = key.get_value("InstallLocation").map_err(|_| "Windows 安装位置不可读")?;
    if !same_path(Path::new(&registered), dir) { return Err("卸载位置与 Windows 安装记录不符".into()); }
    Ok((dir.to_owned(), record))
}

pub fn uninstall_scope() -> Result<Scope> { Ok(install_location()?.1.scope) }

pub fn data_locations() -> Result<[PathBuf; 2]> {
    Ok([known(&FOLDERID_RoamingAppData)?.join(ID), known(&FOLDERID_LocalAppData)?.join(ID)])
}

pub fn remove_data() -> Result<()> {
    for dir in data_locations()? {
        if fs::symlink_metadata(&dir).is_ok() {
            check_ancestors(&dir)?;
            fs::remove_dir_all(&dir).map_err(|e| message("无法删除本机研伴数据，请先完全退出研伴", e))?;
        }
    }
    Ok(())
}

fn queue_uninstaller_removal(dir: &Path) -> Result<()> {
    // PowerShell only removes these two owned paths after the executable has closed.
    let mut system = [0u16; 260];
    let len = unsafe { GetSystemDirectoryW(system.as_mut_ptr(), system.len() as u32) } as usize;
    if len == 0 || len >= system.len() { return Err("系统目录不可用".into()); }
    let shell = PathBuf::from(OsString::from_wide(&system[..len])).join("WindowsPowerShell/v1.0/powershell.exe");
    let command = "$end=[DateTime]::UtcNow.AddSeconds(90); $file=Join-Path $env:YANBAN_REMOVE_DIR 'Uninstall.exe'; while([DateTime]::UtcNow -lt $end){ try { [IO.File]::Delete($file); break } catch { Start-Sleep -Milliseconds 250 } }; try { [IO.Directory]::Delete($env:YANBAN_REMOVE_DIR,$false) } catch {}";
    Command::new(shell).args(["-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command])
        .current_dir(PathBuf::from(OsString::from_wide(&system[..len])))
        .env("YANBAN_REMOVE_DIR", dir).creation_flags(CREATE_NO_WINDOW).spawn()
        .map_err(|e| message("无法启动卸载清理", e))?;
    Ok(())
}

pub fn uninstall(delete_data: bool) -> Result<()> {
    let (dir, record) = install_location()?;
    if record.scope == Scope::Machine && !elevated() { return Err("卸载全用户安装需要管理员权限".into()); }
    let _com = Apartment::enter()?;
    let desktop = dir.join(DESKTOP);
    match fs::remove_file(&desktop) {
        Ok(()) => {},
        Err(e) if e.kind() == io::ErrorKind::NotFound => {},
        Err(e) => return Err(message("无法删除研伴程序，请先退出该安装的研伴窗口", e)),
    }
    if delete_data && record.portable { return Err("便携安装不会删除本机共享数据".into()); }
    if delete_data { remove_data()?; }
    for (enabled, is_desktop) in [(record.desktop, true), (record.start, false)] {
        if enabled {
            for link in links(record.scope, is_desktop)? {
                if link_matches(&link, &desktop) { fs::remove_file(link).map_err(|e| message("无法删除快捷方式", e))?; }
            }
        }
    }
    queue_uninstaller_removal(&dir)?;
    if !record.portable { hive(record.scope).delete_subkey(registry_path()).map_err(|e| message("无法移除 Windows 卸载入口", e))?; }
    fs::remove_file(dir.join(METADATA)).map_err(|e| message("无法删除安装记录", e))?;
    Ok(())
}

pub fn launch(dir: &Path) -> Result<()> {
    let mut command = Command::new(dir.join(DESKTOP));
    command.current_dir(dir);
    if cfg!(setup_acceptance) && std::env::var_os("YANBAN_DATA_DIR").is_none() {
        command.env("YANBAN_DATA_DIR", known(&FOLDERID_RoamingAppData)?.join(ID));
    }
    if cfg!(setup_acceptance) && std::env::var_os("WEBVIEW2_USER_DATA_FOLDER").is_none() {
        command.env("WEBVIEW2_USER_DATA_FOLDER", known(&FOLDERID_LocalAppData)?.join(ID).join("EBWebView"));
    }
    command.spawn().map_err(|e| message("无法启动研伴", e))?;
    Ok(())
}

fn pin_target(dir: &Path) -> Result<PathBuf> {
    let record = read_record(dir)?;
    let target = dir.join(DESKTOP);
    for (enabled, desktop) in [(record.start, false), (record.desktop, true)] {
        if enabled {
            if let Some(link) = links(record.scope, desktop)?.into_iter().find(|p| link_matches(p, &target)) {
                return Ok(link);
            }
        }
    }
    // The guide can also be enabled independently of both shortcuts.
    if target.is_file() { Ok(target) } else { Err("找不到已安装的研伴程序".into()) }
}

pub fn open_pin_target(dir: &Path) -> Result<()> {
    let _com = Apartment::enter()?;
    let shortcut = pin_target(dir)?;
    let args = wide(format!(r#"/select,"{}""#, shortcut.display()));
    let result = unsafe { ShellExecuteW(null_mut(), null(), wide("explorer.exe").as_ptr(), args.as_ptr(), null(), SW_SHOWNORMAL) };
    if result as usize <= 32 { return Err("无法打开文件资源管理器".into()); }
    Ok(())
}

pub fn elevate(owner: HWND, arguments: &str) -> Result<()> {
    let exe = wide(std::env::current_exe().map_err(|_| "无法定位安装程序")?);
    let verb = wide("runas");
    let args = wide(arguments);
    unsafe {
        let mut info = SHELLEXECUTEINFOW {
            cbSize: std::mem::size_of::<SHELLEXECUTEINFOW>() as u32,
            fMask: SEE_MASK_NOCLOSEPROCESS | SEE_MASK_FLAG_NO_UI,
            hwnd: owner, lpVerb: verb.as_ptr(), lpFile: exe.as_ptr(), lpParameters: args.as_ptr(),
            nShow: SW_HIDE, ..Default::default()
        };
        if ShellExecuteExW(&mut info) == 0 || info.hProcess.is_null() {
            return Err(message("未取得管理员权限", io::Error::last_os_error()));
        }
        let mut code = 1;
        let done = WaitForSingleObject(info.hProcess, 120_000) == 0;
        let read = GetExitCodeProcess(info.hProcess, &mut code) != 0;
        CloseHandle(info.hProcess);
        if !done { return Err("管理员操作超时，请在 Windows 设置中确认实际状态".into()); }
        if !read || code != 0 { return Err(format!("管理员操作未完成（退出码 {code}）")); }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn guide_reads_install_record_without_shortcuts() {
        let dir = std::env::temp_dir().join(format!("yanban-guide-{}", std::process::id()));
        fs::create_dir(&dir).unwrap();
        let target = dir.join(DESKTOP);
        fs::write(&target, []).unwrap();
        for scope in [Scope::Machine, Scope::User] {
            let record = Record { scope, desktop: false, start: false, portable: false };
            fs::write(dir.join(METADATA), serde_json::to_vec(&record).unwrap()).unwrap();
            assert_eq!(read_record(&dir).unwrap().scope, scope);
            assert_eq!(pin_target(&dir).unwrap(), target);
        }
        fs::remove_file(target).unwrap();
        assert!(pin_target(&dir).is_err());
        fs::remove_file(dir.join(METADATA)).unwrap();
        fs::remove_dir(dir).unwrap();
    }
    #[test]
    fn validates_local_path_syntax() {
        assert!(absolute_local(Path::new(r"D:\应用\研伴")));
        for invalid in [r"D:\", r"D:研伴", r"D:\..\研伴", r"D:\.\研伴", r"D:\研伴.",
            r"D:\AUX.exe", r"D:\LPT²", r"D:\项目\a:b", r"\\server\a\b", r"相对\研伴"] {
            assert!(!absolute_local(Path::new(invalid)), "{invalid}");
        }
    }
    #[test]
    fn space_boundary() {
        assert!(Space { required: 42, available: 41 }.check().is_err());
        assert!(Space { required: 42, available: 42 }.check().is_ok());
    }
    #[test]
    fn update_target_requires_existing_install_record() {
        let dir = std::env::temp_dir().join(format!("yanban-update-target-{}", std::process::id()));
        if dir.exists() {
            let _ = fs::remove_dir_all(&dir);
        }
        fs::create_dir(&dir).unwrap();
        // No install.json yet -> in-place update must be refused.
        assert!(check_update_target(&dir).is_err());
        // A portable record (no registry entry needed) authorizes update-in-place.
        let record = Record { scope: Scope::User, desktop: true, start: false, portable: true };
        fs::write(dir.join(METADATA), serde_json::to_vec(&record).unwrap()).unwrap();
        let loaded = check_update_target(&dir).unwrap();
        assert!(loaded.portable);
        // temp_sibling stays within the same directory and is unique-ish.
        let t = temp_sibling(&dir.join(DESKTOP));
        assert_eq!(t.parent().unwrap(), dir.as_path());
        assert_ne!(t, dir.join(DESKTOP));
        fs::remove_dir_all(&dir).ok();
    }
}
