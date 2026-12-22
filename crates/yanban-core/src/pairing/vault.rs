//! OS-local only. Binding material is never included in portable snapshots or diagnostics.
use super::Result;
use std::path::PathBuf;

pub trait Vault: Send + Sync {
    fn read(&self) -> Result<Option<Vec<u8>>>;
    fn write(&self, bytes: &[u8]) -> Result<()>;
}

pub struct FileVault(pub PathBuf);
const ERROR: &str = "无法访问配对安全存储";

/// Seal arbitrary local secret bytes with the same OS protection used for the
/// long-term pairing bindings. Used by the device registry so device keys never
/// sit in SQLite as plaintext.
pub fn seal_bytes(data: &[u8]) -> Result<Vec<u8>> {
    protect(data, true)
}

pub fn unseal_bytes(data: &[u8]) -> Result<Vec<u8>> {
    protect(data, false)
}
#[cfg(windows)]
fn protect(data: &[u8], seal: bool) -> Result<Vec<u8>> {
    use std::ptr::{null, null_mut};
    use windows_sys::Win32::{Foundation::LocalFree, Security::Cryptography::*};
    let input = CRYPT_INTEGER_BLOB {
        cbData: data.len().try_into().map_err(|_| ERROR)?,
        pbData: data.as_ptr().cast_mut(),
    };
    let mut output = CRYPT_INTEGER_BLOB {
        cbData: 0,
        pbData: null_mut(),
    };
    // DPAPI allocates output with LocalAlloc. No UI, no machine-wide flag.
    unsafe {
        let ok = if seal {
            CryptProtectData(
                &input,
                null(),
                null(),
                null(),
                null(),
                CRYPTPROTECT_UI_FORBIDDEN,
                &mut output,
            )
        } else {
            CryptUnprotectData(
                &input,
                null_mut(),
                null(),
                null(),
                null(),
                CRYPTPROTECT_UI_FORBIDDEN,
                &mut output,
            )
        };
        if ok == 0 || output.pbData.is_null() {
            return Err(ERROR.into());
        }
        let result = std::slice::from_raw_parts(output.pbData, output.cbData as usize).to_vec();
        LocalFree(output.pbData.cast());
        Ok(result)
    }
}
#[cfg(not(windows))]
fn protect(data: &[u8], _: bool) -> Result<Vec<u8>> {
    Ok(data.to_vec())
}
impl Vault for FileVault {
    fn read(&self) -> Result<Option<Vec<u8>>> {
        match std::fs::read(&self.0) {
            Ok(data) if data.len() < 65536 => protect(&data, false).map(Some),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
            _ => Err(ERROR.into()),
        }
    }
    fn write(&self, bytes: &[u8]) -> Result<()> {
        use std::{fs, io::Write};
        let path = &self.0;
        let dir = path.parent().ok_or(ERROR)?;
        fs::create_dir_all(dir).map_err(|_| ERROR)?;
        let data = protect(bytes, true)?;
        let tmp = dir.join(format!(".pair-{}", crate::crypto::random_hex(12)?));
        let mut opts = fs::OpenOptions::new();
        opts.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            opts.mode(0o600);
        }
        let mut f = opts.open(&tmp).map_err(|_| ERROR)?;
        let result = f.write_all(&data).and_then(|_| f.sync_all());
        drop(f);
        if result.and_then(|_| fs::rename(&tmp, path)).is_err() {
            let _ = fs::remove_file(tmp);
            return Err(ERROR.into());
        }
        Ok(())
    }
}
