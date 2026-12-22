//! Per-user Xingchi credentials protected with Windows DPAPI.
//! Cleartext API keys are only held in request memory and are never logged.
use serde::{Deserialize, Serialize};
use std::path::PathBuf;

const FILE_NAME: &str = "xingchi-credentials-v1.json";

/// Reuse the same Windows DPAPI protection for the auth refresh token.
pub fn protect_secret(bytes: &[u8]) -> Result<Vec<u8>, String> { dpapi::protect(bytes) }
pub fn unprotect_secret(bytes: &[u8]) -> Result<Vec<u8>, String> { dpapi::unprotect(bytes) }
pub fn replace_secret_file(source: &std::path::Path, destination: &std::path::Path) -> Result<(), String> { dpapi::replace_file(source, destination) }

#[derive(Serialize, Deserialize)]
struct StoredCredentials {
    schema_version: u8,
    base_url: String,
    model: String,
    token_ciphertext_hex: String,
}

pub struct XingchiCredentials {
    pub base_url: String,
    pub model: String,
    pub token: String,
}

fn data_path() -> Result<PathBuf, String> {
    let root = std::env::var_os("YANBAN_DATA_DIR")
        .map(PathBuf::from)
        .or_else(|| std::env::var_os("APPDATA").map(|p| PathBuf::from(p).join("cn.yanban.app")))
        .ok_or("本机应用数据目录不可用")?;
    Ok(root.join(FILE_NAME))
}

fn validate(base_url: &str, model: &str, token: &str) -> Result<(), String> {
    let url = reqwest::Url::parse(base_url.trim()).map_err(|_| "请输入有效的星驰 Base URL")?;
    if url.scheme() != "https" && !(url.scheme() == "http" && url.host_str() == Some("127.0.0.1")) {
        return Err("星驰 Base URL 必须使用 HTTPS；本机回环地址可使用 HTTP".into());
    }
    if url.host_str().is_none() || !url.username().is_empty() || url.password().is_some() || url.query().is_some() || url.fragment().is_some() {
        return Err("星驰 Base URL 格式无效".into());
    }
    if model.trim().is_empty() || model.len() > 160 || model.chars().any(char::is_control) {
        return Err("模型 ID 必须为 1 至 160 个可见字符".into());
    }
    if token.trim().is_empty() || token.len() > 16384 || token.chars().any(char::is_control) {
        return Err("请输入有效 API 密钥".into());
    }
    Ok(())
}

pub fn load() -> Result<Option<XingchiCredentials>, String> {
    let path = data_path()?;
    if !path.exists() {
        return Ok(None);
    }
    let bytes = std::fs::read(&path).map_err(|_| "星驰安全凭据不可读")?;
    if bytes.len() > 65536 {
        return Err("星驰安全凭据大小无效".into());
    }
    let stored: StoredCredentials = serde_json::from_slice(&bytes).map_err(|_| "星驰安全凭据格式无效")?;
    if stored.schema_version != 1 {
        return Err("星驰安全凭据版本不兼容".into());
    }
    let cipher = decode_hex(&stored.token_ciphertext_hex)?;
    let clear = dpapi::unprotect(&cipher)?;
    let token = String::from_utf8(clear).map_err(|_| "星驰安全凭据解密失败")?;
    validate(&stored.base_url, &stored.model, &token)?;
    Ok(Some(XingchiCredentials { base_url: stored.base_url, model: stored.model, token }))
}

pub fn save(base_url: &str, model: &str, token: &str) -> Result<(), String> {
    validate(base_url, model, token)?;
    let ciphertext = dpapi::protect(token.trim().as_bytes())?;
    let stored = StoredCredentials {
        schema_version: 1,
        base_url: base_url.trim().trim_end_matches('/').to_string(),
        model: model.trim().to_string(),
        token_ciphertext_hex: encode_hex(&ciphertext),
    };
    let bytes = serde_json::to_vec(&stored).map_err(|_| "星驰配置编码失败")?;
    let path = data_path()?;
    let parent = path.parent().ok_or("本机应用数据目录不可用")?;
    std::fs::create_dir_all(parent).map_err(|_| "本机应用数据目录不可用")?;
    let temporary = path.with_extension("next");
    std::fs::write(&temporary, bytes).map_err(|_| "星驰配置暂存失败")?;
    if let Err(error) = dpapi::replace_file(&temporary, &path) {
        let _ = std::fs::remove_file(&temporary);
        return Err(error);
    }
    Ok(())
}

fn encode_hex(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut output = String::with_capacity(bytes.len() * 2);
    for byte in bytes {
        output.push(HEX[(byte >> 4) as usize] as char);
        output.push(HEX[(byte & 15) as usize] as char);
    }
    output
}

fn decode_hex(value: &str) -> Result<Vec<u8>, String> {
    if value.is_empty() || value.len() % 2 != 0 || value.len() > 65536 {
        return Err("星驰安全凭据格式无效".into());
    }
    value.as_bytes().chunks_exact(2).map(|pair| {
        let digit = |byte: u8| match byte {
            b'0'..=b'9' => Some(byte - b'0'),
            b'a'..=b'f' => Some(byte - b'a' + 10),
            b'A'..=b'F' => Some(byte - b'A' + 10),
            _ => None,
        };
        Ok((digit(pair[0]).ok_or("星驰安全凭据格式无效")? << 4) | digit(pair[1]).ok_or("星驰安全凭据格式无效")?)
    }).collect()
}

#[cfg(windows)]
mod dpapi {
    use std::ffi::c_void;
    use std::os::windows::ffi::OsStrExt;
    use std::path::Path;
    use std::ptr::{null, null_mut};

    #[repr(C)]
    struct DataBlob { size: u32, data: *mut u8 }

    #[link(name = "Crypt32")]
    extern "system" {
        fn CryptProtectData(input: *const DataBlob, description: *const u16, entropy: *const DataBlob, reserved: *mut c_void, prompt: *mut c_void, flags: u32, output: *mut DataBlob) -> i32;
        fn CryptUnprotectData(input: *const DataBlob, description: *mut *mut u16, entropy: *const DataBlob, reserved: *mut c_void, prompt: *mut c_void, flags: u32, output: *mut DataBlob) -> i32;
    }
    #[link(name = "Kernel32")]
    extern "system" { fn LocalFree(memory: *mut c_void) -> *mut c_void; fn MoveFileExW(existing: *const u16, replacement: *const u16, flags: u32) -> i32; }

    fn blob(bytes: &[u8]) -> Result<DataBlob, String> {
        let size = u32::try_from(bytes.len()).map_err(|_| "星驰密钥长度无效")?;
        Ok(DataBlob { size, data: bytes.as_ptr() as *mut u8 })
    }
    fn copy_and_free(output: DataBlob) -> Result<Vec<u8>, String> {
        if output.data.is_null() || output.size == 0 { return Err("Windows 安全存储操作失败".into()); }
        let bytes = unsafe { std::slice::from_raw_parts(output.data, output.size as usize).to_vec() };
        unsafe { LocalFree(output.data as *mut c_void); }
        Ok(bytes)
    }
    pub fn protect(bytes: &[u8]) -> Result<Vec<u8>, String> {
        let input = blob(bytes)?;
        let mut output = DataBlob { size: 0, data: null_mut() };
        let ok = unsafe { CryptProtectData(&input, null(), null(), null_mut(), null_mut(), 1, &mut output) };
        if ok == 0 { return Err("Windows DPAPI 无法保护星驰密钥".into()); }
        copy_and_free(output)
    }
    pub fn unprotect(bytes: &[u8]) -> Result<Vec<u8>, String> {
        let input = blob(bytes)?;
        let mut output = DataBlob { size: 0, data: null_mut() };
        let ok = unsafe { CryptUnprotectData(&input, null_mut(), null(), null_mut(), null_mut(), 1, &mut output) };
        if ok == 0 { return Err("Windows DPAPI 无法解锁星驰密钥".into()); }
        copy_and_free(output)
    }
    pub fn replace_file(source: &Path, destination: &Path) -> Result<(), String> {
        let source: Vec<u16> = source.as_os_str().encode_wide().chain(Some(0)).collect();
        let destination: Vec<u16> = destination.as_os_str().encode_wide().chain(Some(0)).collect();
        if unsafe { MoveFileExW(source.as_ptr(), destination.as_ptr(), 0x1 | 0x8) } == 0 {
            return Err("星驰安全凭据原子提交失败".into());
        }
        Ok(())
    }
}

#[cfg(not(windows))]
mod dpapi {
    use std::path::Path;
    pub fn protect(_: &[u8]) -> Result<Vec<u8>, String> { Err("当前桌面平台没有可用的安全存储适配".into()) }
    pub fn unprotect(_: &[u8]) -> Result<Vec<u8>, String> { Err("当前桌面平台没有可用的安全存储适配".into()) }
    pub fn replace_file(_: &Path, _: &Path) -> Result<(), String> { Err("当前桌面平台没有可用的安全存储适配".into()) }
}

#[cfg(all(test, windows))]
mod tests {
    #[test]
    fn windows_dpapi_round_trip() {
        let sample = b"yanban-local-credential-test";
        let encrypted = super::dpapi::protect(sample).unwrap();
        assert_ne!(encrypted, sample);
        assert_eq!(super::dpapi::unprotect(&encrypted).unwrap(), sample);
    }
}
