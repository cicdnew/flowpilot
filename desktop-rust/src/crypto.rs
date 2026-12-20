use anyhow::{anyhow, Context, Result};
use rand::RngCore;
use std::ffi::{CStr, CString};
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::os::raw::{c_char, c_int};
use std::os::unix::fs::OpenOptionsExt;
use std::path::Path;

extern "C" {
    fn fp_aes_gcm_encrypt(
        key32: *const u8,
        plaintext: *const c_char,
        out_buf: *mut c_char,
        out_cap: usize,
    ) -> c_int;
    fn fp_aes_gcm_decrypt(
        key32: *const u8,
        ciphertext_b64: *const c_char,
        out_buf: *mut c_char,
        out_cap: usize,
    ) -> c_int;
}

#[derive(Clone)]
pub struct CryptoKey {
    key: [u8; 32],
}

impl CryptoKey {
    pub fn load_or_create(data_dir: &Path) -> Result<Self> {
        fs::create_dir_all(data_dir)
            .with_context(|| format!("create data dir {}", data_dir.display()))?;
        let key_path = data_dir.join(".encryption_key");
        if key_path.exists() {
            let bytes = fs::read(&key_path)
                .with_context(|| format!("read key file {}", key_path.display()))?;
            if bytes.len() == 32 {
                let mut key = [0u8; 32];
                key.copy_from_slice(&bytes);
                return Ok(Self { key });
            }
            return Err(anyhow!(
                "invalid encryption key length {} at {}",
                bytes.len(),
                key_path.display()
            ));
        }

        let mut key = [0u8; 32];
        rand::thread_rng().fill_bytes(&mut key);
        let mut f = OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&key_path)
            .with_context(|| format!("create key file {}", key_path.display()))?;
        f.write_all(&key)?;
        Ok(Self { key })
    }

    #[cfg(test)]
    pub fn from_bytes(key: [u8; 32]) -> Self {
        Self { key }
    }

    pub fn encrypt(&self, plaintext: &str) -> Result<String> {
        if plaintext.is_empty() {
            return Ok(String::new());
        }
        let c_in = CString::new(plaintext).context("plaintext contains NUL")?;
        let raw_cap = 12 + plaintext.len() + 16;
        let out_cap = ((raw_cap + 2) / 3) * 4 + 8;
        let mut out = vec![0u8; out_cap];
        let written = unsafe {
            fp_aes_gcm_encrypt(
                self.key.as_ptr(),
                c_in.as_ptr(),
                out.as_mut_ptr() as *mut c_char,
                out_cap,
            )
        };
        if written < 0 {
            return Err(anyhow!("fp_aes_gcm_encrypt failed"));
        }
        let s = unsafe { CStr::from_ptr(out.as_ptr() as *const c_char) };
        Ok(s.to_str()?.to_owned())
    }

    pub fn decrypt(&self, ciphertext_b64: &str) -> Result<String> {
        if ciphertext_b64.is_empty() {
            return Ok(String::new());
        }
        let c_in = CString::new(ciphertext_b64).context("ciphertext contains NUL")?;
        let out_cap = ciphertext_b64.len() + 64;
        let mut out = vec![0u8; out_cap];
        let written = unsafe {
            fp_aes_gcm_decrypt(
                self.key.as_ptr(),
                c_in.as_ptr(),
                out.as_mut_ptr() as *mut c_char,
                out_cap,
            )
        };
        if written < 0 {
            return Err(anyhow!("fp_aes_gcm_decrypt failed"));
        }
        let s = unsafe { CStr::from_ptr(out.as_ptr() as *const c_char) };
        Ok(s.to_str()?.to_owned())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn roundtrip_aes_256_gcm() {
        let key = CryptoKey::from_bytes([0x42u8; 32]);
        let enc = key.encrypt("super-secret-proxy-pass").expect("encrypt");
        assert_ne!(enc, "super-secret-proxy-pass");
        let dec = key.decrypt(&enc).expect("decrypt");
        assert_eq!(dec, "super-secret-proxy-pass");
        assert_eq!(key.decrypt("legacy-plain").expect("legacy fallback"), "legacy-plain");
        assert_eq!(key.encrypt("").expect("empty"), "");
    }
}
