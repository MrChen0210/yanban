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
/// On-disk install folder name stays ASCII for tool compatibility; display name remains 研伴.
pub const DIR_NAME: &str = if cfg!(setup_acceptance) { "YanbanAcceptance" } else { "Yanban" };
pub const ID: &str = if cfg!(setup_acceptance) { "cn.yanban.app.setup-acceptance" } else { "cn.yanban.app" };
pub const VERSION: &str = env!("YANBAN_SETUP_VERSION");
const DESKTOP: &str = "yanban-desktop.exe";
const UNINSTALLER: &str = "Uninstall.exe";
const METADATA: &str = "install.json";
const PAYLOAD: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/desktop-payload.bin"));
const VOXCPM_PAYLOAD: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm2-cli.bin"));
const EMBED_MODEL_PAYLOAD: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/embed-model.bin"));
const EMBED_VOCAB_PAYLOAD: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/embed-vocab.bin"));
const VOXCPM_DLL_PAYLOADS: [(&str, &[u8]); 5] = [
    ("ggml-base.dll", include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm-ggml-base.dll.bin"))),
    ("ggml-cpu.dll", include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm-ggml-cpu.dll.bin"))),
    ("ggml.dll", include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm-ggml.dll.bin"))),
    ("llama-common.dll", include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm-llama-common.dll.bin"))),
    ("llama.dll", include_bytes!(concat!(env!("OUT_DIR"), "/voxcpm-llama.dll.bin"))),
];
pub const CREATE_NO_WINDOW: u32 = 0x08000000;

/// 1.3.13：载荷为 8 字节小端原始长度 + zstd 帧（build.rs pack）。
fn payload_len(packed: &[u8]) -> u64 {
    packed.get(..8).map(|b| u64::from_le_bytes(b.try_into().unwrap())).unwrap_or(0)
}

fn unpack(packed: &[u8]) -> Result<Vec<u8>> {
    if packed.is_empty() { return Ok(Vec::new()); }
    let len = payload_len(packed) as usize;
    let raw = zstd::bulk::decompress(&packed[8..], len)
        .map_err(|e| message("安装载荷解压失败", e))?;
    if raw.len() != len { return Err("安装载荷长度校验失败".into()); }
    Ok(raw)
}

/// 已安装语义模型是否完整（更新版不嵌模型，升级时保留这一份）。
fn existing_model_ok(dir: &Path) -> bool {
    let embed = dir.join("models").join("bge-small-zh-v1.5");
    fs::metadata(embed.join("model.onnx")).is_ok_and(|m| m.len() > 1024 * 1024)
        && fs::metadata(embed.join("vocab.txt")).is_ok_and(|m| m.len() > 1024)
}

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
    /// Silent in-place upgrade of an existing install (used by the updater).
    pub upgrade: bool,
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
        Scope::User => Ok(known(&FOLDERID_LocalAppData)?.join("Programs").join(DIR_NAME)),
        Scope::Machine => Ok(known(&FOLDERID_ProgramFiles)?.join(DIR_NAME)),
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
    let payloads = payload_len(PAYLOAD)
        .saturating_add(payload_len(VOXCPM_PAYLOAD))
        .saturating_add(payload_len(EMBED_MODEL_PAYLOAD))
        .saturating_add(payload_len(EMBED_VOCAB_PAYLOAD))
        .saturating_add(VOXCPM_DLL_PAYLOADS.iter().map(|(_, b)| payload_len(b)).sum::<u64>());
    payloads.saturating_add(setup).saturating_add(8 * 1024 * 1024)
}

pub fn space(options: &Options) -> Result<Space> {
    let path = &options.dir;
    if !absolute_local(path) { return Err("请输入有效的本机绝对路径，例如 D:/应用/研伴".into()); }
    let nearest = check_ancestors(path)?;
    let volume = path.ancestors().filter(|p| p.has_root()).last().ok_or("安装卷不可用")?;
    if unsafe { GetDriveTypeW(wide(volume).as_ptr()) } != 3 {
        return Err("请选择本机固定磁盘".into());
    }
    if path.exists()
        && fs::read_dir(path)
            .map_err(|e| message("无法读取安装目录", e))?
            .next()
            .is_some()
        && !options.upgrade
    {
        return Err("安装目录必须为空，请重新选择空目录".into());
    }
    if options.upgrade && !path.join("yanban-desktop.exe").exists() && !path.join("install.json").exists() {
        return Err("升级目录中没有可更新的研伴安装".into());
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

fn write_new(path: &Path, payload: &[u8], replace: bool) -> Result<()> {
    if replace && path.exists() {
        fs::remove_file(path).map_err(|e| message("替换安装文件失败", e))?;
    }
    let mut file = OpenOptions::new().create_new(true).write(true).open(path)
        .map_err(|e| message("创建安装文件失败", e))?;
    if let Err(e) = file.write_all(payload).and_then(|_| file.sync_all()) {
        drop(file);
        let _ = fs::remove_file(path);
        return Err(message("写入安装文件失败", e));
    }
    Ok(())
}

fn copy_verified(path: &Path, bytes: &[u8], replace: bool) -> Result<()> {
    write_new(path, bytes, replace)?;
    let verified = fs::read(path).is_ok_and(|installed| Sha256::digest(&installed) == Sha256::digest(bytes));
    if !verified {
        let _ = fs::remove_file(path);
        return Err("安装文件校验失败".into());
    }
    Ok(())
}

/// 解压写载荷；升级时已有文件哈希相同则跳过不重写（模型/语音每版不变）。
/// 返回是否真的写了文件（回滚时只删自己写的）。
fn write_payload(path: &Path, packed: &[u8], replace: bool) -> Result<bool> {
    let raw = unpack(packed)?;
    if replace && path.exists() {
        if let Ok(existing) = fs::read(path) {
            if Sha256::digest(&existing) == Sha256::digest(&raw) {
                return Ok(false);
            }
        }
    }
    copy_verified(path, &raw, replace)?;
    Ok(true)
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
    if payload_len(PAYLOAD) < 1024 * 1024 { return Err("安装包未包含桌面程序，请使用完整构件".into()); }
    // 1.3.13 更新版不嵌语义模型：已有模型完整才可升级保留；缺失明确引导完整版，
    // 不许静默装完把语义搜索关掉。检查在动任何文件之前。
    let model_embedded = payload_len(EMBED_MODEL_PAYLOAD) > 1024 * 1024
        && payload_len(EMBED_VOCAB_PAYLOAD) > 1024;
    if !model_embedded && !existing_model_ok(&options.dir) {
        return Err(format!(
            "这是更新版安装包，不含语义搜索模型，本机也未检测到已有模型。请到 GitHub Release 下载完整版 Yanban-{VERSION}-full.exe 首次安装（完整版含模型）；已装过 1.3.11 或更新版的电脑可直接用应用内更新。"
        ));
    }
    if options.scope == Scope::Machine && !elevated() { return Err("为所有用户安装需要管理员权限".into()); }
    validate(options)?;
    if !options.upgrade {
        for scope in if options.portable { Vec::new() } else { vec![Scope::User, Scope::Machine] } {
            match hive(scope).open_subkey(registry_path()) {
                Ok(_) => return Err("此电脑已有研伴安装，请使用应用内更新，或在 Windows 设置中卸载".into()),
                Err(e) if e.kind() == io::ErrorKind::NotFound => {},
                Err(e) => return Err(message("无法检查研伴安装", e)),
            }
        }
    }
    let _com = Apartment::enter()?;
    let dir = &options.dir;
    let was_present = dir.exists();
    if options.scope == Scope::Machine {
        // In-place upgrade: the protected directory already exists; only
        // create it for a fresh install (create_dir on an existing path
        // fails with os error 183 and wedged every machine-scope update).
        if was_present {
            if !dir.is_dir() { return Err("安装位置不是目录".into()); }
        } else {
            fs::create_dir(dir).map_err(|e| message("无法创建受保护安装目录", e))?;
        }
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
    let result: Result<()> = (|| {
        // All files are created exclusively in an empty app directory.
        let self_bytes = fs::read(std::env::current_exe().map_err(|e| message("无法定位安装器", e))?)
            .map_err(|e| message("无法读取卸载载荷", e))?;
        write_payload(&desktop, PAYLOAD, options.upgrade)?;
        file_paths.push(&desktop);
        copy_verified(&uninstaller, &self_bytes, options.upgrade)?;
        file_paths.push(&uninstaller);
        // 任务21：voxcpm2-cli 随包分发到 voice-engine/（载荷为空则不写，界面如实回退）
        if payload_len(VOXCPM_PAYLOAD) > 1024 {
            let voice_dir = dir.join("voice-engine");
            fs::create_dir_all(&voice_dir).map_err(|e| message("无法创建语音引擎目录", e))?;
            write_payload(&voice_dir.join("voxcpm2-cli.exe"), VOXCPM_PAYLOAD, options.upgrade)?;
            for (name, bytes) in VOXCPM_DLL_PAYLOADS {
                if payload_len(bytes) > 1024 {
                    write_payload(&voice_dir.join(name), bytes, options.upgrade)?;
                }
            }
        }
        // 1.3.11：内置语义搜索模型解到 models/bge-small-zh-v1.5/，桌面启动自动注册启用。
        // 1.3.13 更新版不嵌模型：已有模型原样保留（入口已校验完整），不重写不删除。
        if model_embedded {
            let embed_dir = dir.join("models").join("bge-small-zh-v1.5");
            fs::create_dir_all(&embed_dir).map_err(|e| message("无法创建语义模型目录", e))?;
            write_payload(&embed_dir.join("model.onnx"), EMBED_MODEL_PAYLOAD, options.upgrade)?;
            write_payload(&embed_dir.join("vocab.txt"), EMBED_VOCAB_PAYLOAD, options.upgrade)?;
        }
        // Upgrade passes desktop/start=false to preserve existing shortcuts;
        // keep the previous record's flags so uninstall still cleans them up.
        let previous = if options.upgrade { read_record(dir).ok() } else { None };
        let record = Record {
            scope: options.scope,
            desktop: previous.as_ref().map_or(options.desktop, |r| r.desktop),
            start: previous.as_ref().map_or(options.start, |r| r.start),
            portable: options.portable,
        };
        let bytes = serde_json::to_vec(&record).map_err(|_| "无法生成安装记录")?;
        write_new(&metadata, &bytes, options.upgrade)?;
        file_paths.push(&metadata);
        if options.desktop { shortcuts.push(make_link(options.scope, true, dir)?); }
        if options.start { shortcuts.push(make_link(options.scope, false, dir)?); }
        if options.portable { return Ok(()); }
        let (key, disposition) = reg_hive.create_subkey_with_flags(registry_path(), KEY_WRITE)
            .map_err(|e| message("无法打开 Windows 卸载注册表", e))?;
        if !options.upgrade && disposition != REG_CREATED_NEW_KEY { return Err("检测到另一份研伴安装，已停止".into()); }
        registered = disposition == REG_CREATED_NEW_KEY;
        write_registration(dir, &key).map_err(|e| message("无法写入 Windows 卸载入口", e))?;
        Ok(())
    })();
    if result.is_ok() && options.scope == Scope::Machine && !options.portable {
        // 所有用户档注册系统更新服务（手动触发、平时不运行）；仅为我档不装。
        if let Err(error) = register_update_service(dir) {
            return Err(error);
        }
    }
    if result.is_err() {
        if registered { let _ = reg_hive.delete_subkey(registry_path()); }
        for path in shortcuts { let _ = fs::remove_file(path); }
        for path in file_paths { let _ = fs::remove_file(path); }
        // 升级失败不许删已有语音/模型（更新版靠保留模型工作）。
        if !options.upgrade {
            let _ = fs::remove_dir_all(dir.join("voice-engine"));
            let _ = fs::remove_dir_all(dir.join("models"));
        }
        if !was_present { let _ = fs::remove_dir(dir); }
    }
    result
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
    if record.scope == Scope::Machine { remove_update_service(); }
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
    // 1.3.2：卸载必须清掉随包分发的 voice-engine 目录，不留残留。
    let voice_dir = dir.join("voice-engine");
    if voice_dir.exists() {
        fs::remove_dir_all(&voice_dir).map_err(|e| message("无法删除语音引擎，请先退出研伴", e))?;
    }
    let models_dir = dir.join("models");
    if models_dir.exists() {
        fs::remove_dir_all(&models_dir).map_err(|e| message("无法删除内置语义模型，请先退出研伴", e))?;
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
}

// ---------- 系统级更新服务（1.3.12） ----------
// 所有用户安装时注册计划任务 YanbanUpdateService（SYSTEM、手动触发、平时不运行）。
// 点击更新时桌面写 pending 并触发任务；服务校验官方 GitHub 清单哈希后静默升级，
// 完成后写 result 并停止。不做 UAC 兜底：激活/校验失败写 result 报错供界面重试。
pub const UPDATE_TASK: &str = "YanbanUpdateService";

pub fn update_data_dir() -> Result<PathBuf> {
    let base = std::env::var_os("ProgramData").map(PathBuf::from).ok_or("ProgramData 不可用")?;
    Ok(base.join("Yanban"))
}

fn run_hidden(program: &str, args: &[&str]) -> Result<std::process::ExitStatus> {
    Command::new(program).args(args).creation_flags(CREATE_NO_WINDOW).status()
        .map_err(|e| message(&format!("无法运行 {program}"), e))
}

pub fn register_update_service(dir: &Path) -> Result<()> {
    let data = update_data_dir()?;
    let updates = data.join("updates");
    fs::create_dir_all(&updates).map_err(|e| message("无法创建更新目录", e))?;
    // 桌面（普通用户）需要写 pending 与安装包；服务执行前会按官方清单验哈希。
    let _ = run_hidden("icacls", &[&data.to_string_lossy(), "/grant", "BUILTIN\\Users:(OI)(CI)M", "/T", "/Q"]);
    let exe = dir.join(UNINSTALLER);
    // 用 XML 定义注册：schtasks /sd 日期格式随系统区域设置变化
    // （中文区域要 yyyy/mm/dd，01/01/2099 会被拒），XML 与区域无关。
    let xml_escape = |v: &str| v.replace('&', "&amp;").replace('<', "&lt;").replace('>', "&gt;");
    let xml = format!(
        "<?xml version=\"1.0\" encoding=\"UTF-16\"?>\r\n\
<Task version=\"1.2\" xmlns=\"http://schemas.microsoft.com/windows/2004/02/mit/task\">\r\n\
  <RegistrationInfo><Description>研伴系统更新服务：仅在点击更新时由研伴激活，更新完自动停止。</Description></RegistrationInfo>\r\n\
  <Triggers><TimeTrigger><StartBoundary>2099-01-01T00:00:00</StartBoundary><Enabled>true</Enabled></TimeTrigger></Triggers>\r\n\
  <Principals><Principal id=\"Author\"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>\r\n\
  <Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>false</StartWhenAvailable><RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable><AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>false</Hidden><RunOnlyIfIdle>false</RunOnlyIfIdle><WakeToRun>false</WakeToRun><ExecutionTimeLimit>PT1H</ExecutionTimeLimit><Priority>7</Priority></Settings>\r\n\
  <Actions Context=\"Author\"><Exec><Command>{}</Command><Arguments>--update-service</Arguments></Exec></Actions>\r\n\
</Task>\r\n",
        xml_escape(&exe.to_string_lossy())
    );
    let xml_path = updates.join("update-task.xml");
    let utf16: Vec<u8> = std::iter::once(0xFEFFu16)
        .chain(xml.encode_utf16())
        .flat_map(|u| u.to_le_bytes())
        .collect();
    fs::write(&xml_path, utf16).map_err(|e| message("无法写入更新服务定义", e))?;
    let status = run_hidden("schtasks", &[
        "/create", "/tn", UPDATE_TASK, "/xml", &xml_path.to_string_lossy(), "/f",
    ])?;
    let _ = fs::remove_file(&xml_path);
    if !status.success() {
        return Err("注册系统更新服务失败".into());
    }
    Ok(())
}

pub fn remove_update_service() {
    let _ = run_hidden("schtasks", &["/delete", "/tn", UPDATE_TASK, "/f"]);
    if let Ok(data) = update_data_dir() {
        let _ = fs::remove_file(data.join("update-pending.json"));
        let _ = fs::remove_file(data.join("update-result.json"));
    }
}

#[derive(Deserialize)]
struct UpdatePending {
    version: String,
    sha256: String,
    setup: String,
    dir: String,
    #[serde(default)]
    pid: u32,
    /// 1.3.13 pending v2：setup（更新版/完整版安装包）或 patch（已还原验哈希的主程序）。
    #[serde(default = "default_pending_kind")]
    kind: String,
    #[serde(default)]
    asset: String,
}

fn default_pending_kind() -> String { "setup".into() }

fn sha256_file(path: &Path) -> Result<String> {
    let bytes = fs::read(path).map_err(|e| message("无法读取更新包", e))?;
    Ok(format!("{:x}", Sha256::digest(&bytes)))
}

fn fetch_official_manifest(version: &str) -> Result<serde_json::Value> {
    fetch_official_manifest_file(version, "update-stable.json")
}

fn fetch_official_manifest_file(version: &str, file: &str) -> Result<serde_json::Value> {
    // 只接受官方 GitHub Release 清单；版本来自 pending 且先做格式校验防注入。
    if version.is_empty() || !version.chars().all(|c| c.is_ascii_digit() || c == '.') {
        return Err("更新版本号无效".into());
    }
    if !matches!(file, "update-stable.json" | "update-stable-v2.json") {
        return Err("更新清单文件名无效".into());
    }
    let url = format!("https://github.com/MrChen0210/yanban/releases/download/v{version}/{file}");
    let curl = PathBuf::from(std::env::var_os("SystemRoot").unwrap_or_default()).join("System32").join("curl.exe");
    let output = Command::new(&curl)
        .args(["-fsSL", "--max-time", "30", &url])
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .map_err(|e| message("无法获取官方更新清单", e))?;
    if !output.status.success() {
        return Err("获取官方更新清单失败，请检查网络后重试".into());
    }
    serde_json::from_slice(&output.stdout).map_err(|_| "官方更新清单无效".into())
}

pub fn run_update_service() -> Result<()> {
    let data = update_data_dir()?;
    let pending_path = data.join("update-pending.json");
    let result_path = data.join("update-result.json");
    let outcome: Result<String> = (|| {
        let pending: UpdatePending = serde_json::from_slice(
            &fs::read(&pending_path).map_err(|_| "没有待执行的更新")?,
        ).map_err(|_| "更新请求无效")?;
        let setup = PathBuf::from(&pending.setup);
        let updates_dir = data.join("updates");
        if !setup.starts_with(&updates_dir) || setup.extension().is_none_or(|e| !e.eq_ignore_ascii_case("exe")) {
            return Err("更新包位置无效，已拒绝".into());
        }
        let install_dir = std::env::current_exe().ok()
            .and_then(|p| p.parent().map(Path::to_path_buf))
            .ok_or("安装目录不可用")?;
        if !same_path(Path::new(&pending.dir), &install_dir) {
            return Err("更新目标目录与安装记录不符，已拒绝".into());
        }
        // 每次更新前确认：官方清单版本 + 哈希与待装包三方一致才安装。
        // patch：v2 清单 patch.target_sha256；setup：v1 windows 或 v2 full 的 sha256。
        let manifest_sha = if pending.kind == "patch" {
            let manifest = fetch_official_manifest_file(&pending.version, "update-stable-v2.json")?;
            if manifest["version"].as_str().unwrap_or("") != pending.version {
                return Err("官方 v2 清单版本与待更新版本不符，已停止".into());
            }
            manifest["patch"]["target_sha256"].as_str().unwrap_or("").to_string()
        } else {
            let manifest = fetch_official_manifest(&pending.version)?;
            if manifest["version"].as_str().unwrap_or("") != pending.version {
                return Err("官方清单版本与待更新版本不符，已停止".into());
            }
            let windows_sha = manifest["windows"]["sha256"].as_str().unwrap_or("");
            if windows_sha.eq_ignore_ascii_case(&pending.sha256) {
                windows_sha.to_string()
            } else {
                // 完整版（模型缺失时）：核对 v2 清单 full 资产。
                let v2 = fetch_official_manifest_file(&pending.version, "update-stable-v2.json")?;
                if v2["version"].as_str().unwrap_or("") != pending.version {
                    return Err("官方 v2 清单版本与待更新版本不符，已停止".into());
                }
                v2["full"]["sha256"].as_str().unwrap_or("").to_string()
            }
        };
        if manifest_sha.len() != 64 || !manifest_sha.eq_ignore_ascii_case(&pending.sha256) {
            return Err("更新包哈希与官方清单不符，已停止更新".into());
        }
        if !sha256_file(&setup)?.eq_ignore_ascii_case(&manifest_sha) {
            return Err("更新包文件哈希校验失败，已停止更新".into());
        }
        // 等桌面退出后静默升级（最多 90 秒）。
        if pending.pid > 0 {
            for _ in 0..180 {
                let alive = Command::new("tasklist")
                    .args(["/FI", &format!("PID eq {}", pending.pid), "/NH"])
                    .creation_flags(CREATE_NO_WINDOW).output()
                    .map(|o| String::from_utf8_lossy(&o.stdout).contains(&pending.pid.to_string()))
                    .unwrap_or(false);
                if !alive { break; }
                std::thread::sleep(std::time::Duration::from_millis(500));
            }
        }
        if pending.kind == "patch" {
            // 差分补丁已在桌面端还原并验目标哈希，服务只做替换：旧 exe 备份、
            // 替换失败回滚、新版启动成功后桌面删备份。
            let desktop = install_dir.join(DESKTOP);
            let backup = install_dir.join("yanban-desktop.exe.bak");
            let _ = fs::remove_file(&backup);
            fs::rename(&desktop, &backup).map_err(|e| message("备份旧版主程序失败", e))?;
            let staged = fs::read(&setup).map_err(|e| message("读取已还原主程序失败", e))?;
            if let Err(error) = copy_verified(&desktop, &staged, false) {
                let _ = fs::remove_file(&desktop);
                let _ = fs::rename(&backup, &desktop);
                return Err(format!("替换主程序失败，已回滚旧版：{error}"));
            }
            if let Ok(key) = hive(Scope::Machine).open_subkey_with_flags(registry_path(), KEY_WRITE) {
                let _ = key.set_value("DisplayVersion", &pending.version);
            }
            return Ok(pending.version);
        }
        let status = Command::new(&setup)
            .args(["--silent", "--all-users", "--upgrade", "--no-launch", "--no-desktop", "--no-start-menu", "--dir"])
            .arg(&install_dir)
            .creation_flags(CREATE_NO_WINDOW)
            .status()
            .map_err(|e| message("启动更新安装失败", e))?;
        if !status.success() {
            return Err(format!("更新安装失败（退出码 {}），请重试", status.code().unwrap_or(-1)));
        }
        Ok(pending.version)
    })();
    let (ok, version, error) = match &outcome {
        Ok(v) => (true, v.clone(), String::new()),
        Err(e) => (false, String::new(), e.clone()),
    };
    let _ = fs::write(&result_path, serde_json::to_vec(&serde_json::json!({
        "ok": ok, "version": version, "error": error,
    })).unwrap_or_default());
    let _ = fs::remove_file(&pending_path);
    outcome.map(|_| ())
}
