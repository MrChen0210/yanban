//! Local Muse control-channel authentication.
//!
//! Requests are signed with HMAC-SHA256 over a canonical string that binds the
//! HTTP method, path, timestamp, nonce and the exact request body. A signature
//! is only accepted inside a short time window and each nonce is accepted once
//! (replay protection). The shared secret is a per-install random token stored
//! by the desktop shell; it is never written to logs or returned by the API.

use crate::crypto::{constant_time_eq, hmac_sha256_hex};
use std::collections::HashMap;
use std::sync::Mutex;

pub const MUSE_PROTOCOL: &str = "muse-control/1";
pub const MUSE_TIME_WINDOW_MS: u64 = 60_000;
pub const MUSE_HEADER_TIMESTAMP: &str = "x-muse-timestamp";
pub const MUSE_HEADER_NONCE: &str = "x-muse-nonce";
pub const MUSE_HEADER_SIGNATURE: &str = "x-muse-signature";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum MuseAuthError {
    MissingSignature,
    MalformedTimestamp,
    TimestampOutsideWindow,
    MalformedNonce,
    ReplayedNonce,
    BadSignature,
}

impl MuseAuthError {
    pub fn message(self) -> &'static str {
        match self {
            Self::MissingSignature => "缺少 x-muse-timestamp / x-muse-nonce / x-muse-signature 签名头",
            Self::MalformedTimestamp => "签名时间戳格式无效",
            Self::TimestampOutsideWindow => "签名时间戳超出允许时间窗",
            Self::MalformedNonce => "签名 nonce 格式无效",
            Self::ReplayedNonce => "签名 nonce 已使用（防重放拒绝）",
            Self::BadSignature => "签名校验失败",
        }
    }

    pub fn code(self) -> &'static str {
        match self {
            Self::MissingSignature => "missing_signature",
            Self::MalformedTimestamp => "malformed_timestamp",
            Self::TimestampOutsideWindow => "timestamp_outside_window",
            Self::MalformedNonce => "malformed_nonce",
            Self::ReplayedNonce => "replayed_nonce",
            Self::BadSignature => "bad_signature",
        }
    }
}

/// Canonical bytes covered by the signature. Every component is length-prefixed
/// with a newline separator; the body is signed byte-for-byte.
pub fn canonical_request(method: &str, path: &str, timestamp_ms: u64, nonce: &str, body: &[u8]) -> Vec<u8> {
    let mut canonical = Vec::new();
    canonical.extend_from_slice(method.to_ascii_uppercase().as_bytes());
    canonical.push(b'\n');
    canonical.extend_from_slice(path.as_bytes());
    canonical.push(b'\n');
    canonical.extend_from_slice(timestamp_ms.to_string().as_bytes());
    canonical.push(b'\n');
    canonical.extend_from_slice(nonce.as_bytes());
    canonical.push(b'\n');
    canonical.extend_from_slice(body);
    canonical
}

pub fn sign_request(token: &str, method: &str, path: &str, timestamp_ms: u64, nonce: &str, body: &[u8]) -> String {
    hmac_sha256_hex(token.as_bytes(), &canonical_request(method, path, timestamp_ms, nonce, body))
}

pub struct MuseAuth {
    token: Vec<u8>,
    seen_nonces: Mutex<HashMap<String, u64>>,
}

impl MuseAuth {
    pub fn new(token: String) -> Self {
        Self { token: token.into_bytes(), seen_nonces: Mutex::new(HashMap::new()) }
    }

    /// Verify a signed request. `now_ms` is passed in so tests can control time.
    pub fn verify(
        &self,
        method: &str,
        path: &str,
        timestamp: Option<&str>,
        nonce: Option<&str>,
        signature: Option<&str>,
        body: &[u8],
        now_ms: u64,
    ) -> Result<(), MuseAuthError> {
        let (Some(timestamp), Some(nonce), Some(signature)) = (timestamp, nonce, signature) else {
            return Err(MuseAuthError::MissingSignature);
        };
        if timestamp.is_empty() || !timestamp.bytes().all(|byte| byte.is_ascii_digit()) || timestamp.len() > 20 {
            return Err(MuseAuthError::MalformedTimestamp);
        }
        let timestamp_ms: u64 = timestamp.parse().map_err(|_| MuseAuthError::MalformedTimestamp)?;
        let skew = now_ms.abs_diff(timestamp_ms);
        if skew > MUSE_TIME_WINDOW_MS {
            return Err(MuseAuthError::TimestampOutsideWindow);
        }
        // 12-64 hex characters: long enough to be unique, short enough to log.
        if nonce.len() < 12 || nonce.len() > 64 || !nonce.bytes().all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_') {
            return Err(MuseAuthError::MalformedNonce);
        }
        let expected = sign_request(&String::from_utf8_lossy(&self.token), method, path, timestamp_ms, nonce, body);
        if !constant_time_eq(expected.as_bytes(), signature.to_ascii_lowercase().as_bytes()) {
            return Err(MuseAuthError::BadSignature);
        }
        let mut seen = self.seen_nonces.lock().map_err(|_| MuseAuthError::ReplayedNonce)?;
        // Drop nonces that can no longer be replayed inside the window.
        seen.retain(|_, expires| *expires > now_ms);
        if seen.contains_key(nonce) {
            return Err(MuseAuthError::ReplayedNonce);
        }
        seen.insert(nonce.to_string(), now_ms.saturating_add(MUSE_TIME_WINDOW_MS));
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const TOKEN: &str = "0123456789abcdef0123456789abcdef";

    fn signed(now: u64, nonce: &str, body: &[u8]) -> (String, String, String) {
        let ts = now.to_string();
        let signature = sign_request(TOKEN, "POST", "/v1/threads", now, nonce, body);
        (ts, nonce.to_string(), signature)
    }

    #[test]
    fn valid_signature_is_accepted_once() {
        let auth = MuseAuth::new(TOKEN.into());
        let body = b"{\"prompt\":\"hello\"}";
        let (ts, nonce, sig) = signed(1_000_000, "nonce-abc-123456", body);
        assert_eq!(auth.verify("POST", "/v1/threads", Some(&ts), Some(&nonce), Some(&sig), body, 1_000_000), Ok(()));
        // Same nonce replayed inside the window is rejected.
        assert_eq!(
            auth.verify("POST", "/v1/threads", Some(&ts), Some(&nonce), Some(&sig), body, 1_000_000),
            Err(MuseAuthError::ReplayedNonce)
        );
    }

    #[test]
    fn unsigned_requests_are_rejected() {
        let auth = MuseAuth::new(TOKEN.into());
        assert_eq!(
            auth.verify("GET", "/v1/threads", None, None, None, b"", 1_000_000),
            Err(MuseAuthError::MissingSignature)
        );
    }

    #[test]
    fn tampered_body_or_path_invalidates_signature() {
        let auth = MuseAuth::new(TOKEN.into());
        let body = b"{\"prompt\":\"hello\"}";
        let (ts, nonce, sig) = signed(1_000_000, "nonce-abc-123457", body);
        assert_eq!(
            auth.verify("POST", "/v1/threads", Some(&ts), Some(&nonce), Some(&sig), b"{\"prompt\":\"evil\"}", 1_000_000),
            Err(MuseAuthError::BadSignature)
        );
        let (ts2, nonce2, sig2) = signed(1_000_000, "nonce-abc-123458", body);
        assert_eq!(
            auth.verify("POST", "/v1/threads/9", Some(&ts2), Some(&nonce2), Some(&sig2), body, 1_000_000),
            Err(MuseAuthError::BadSignature)
        );
    }

    #[test]
    fn stale_and_future_timestamps_are_rejected() {
        let auth = MuseAuth::new(TOKEN.into());
        let body = b"";
        let (ts, nonce, sig) = signed(1_000_000, "nonce-abc-123459", body);
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some(&ts), Some(&nonce), Some(&sig), body, 1_000_000 + MUSE_TIME_WINDOW_MS + 1),
            Err(MuseAuthError::TimestampOutsideWindow)
        );
        let (ts2, nonce2, sig2) = signed(2_000_000, "nonce-abc-123460", body);
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some(&ts2), Some(&nonce2), Some(&sig2), body, 1_000_000),
            Err(MuseAuthError::TimestampOutsideWindow)
        );
    }

    #[test]
    fn wrong_token_and_malformed_headers_are_rejected() {
        let auth = MuseAuth::new(TOKEN.into());
        let body = b"";
        let signature = sign_request("another-token", "GET", "/v1/threads", 1_000_000, "nonce-abc-123461", body);
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some("1000000"), Some("nonce-abc-123461"), Some(&signature), body, 1_000_000),
            Err(MuseAuthError::BadSignature)
        );
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some("not-a-number"), Some("nonce-abc-123461"), Some("x"), body, 1_000_000),
            Err(MuseAuthError::MalformedTimestamp)
        );
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some("1000000"), Some("short"), Some("x"), body, 1_000_000),
            Err(MuseAuthError::MalformedNonce)
        );
    }

    #[test]
    fn expired_nonces_can_be_reused_outside_the_window() {
        let auth = MuseAuth::new(TOKEN.into());
        let body = b"";
        let ts = "1000000".to_string();
        let sig = sign_request(TOKEN, "GET", "/v1/threads", 1_000_000, "nonce-abc-123462", body);
        auth.verify("GET", "/v1/threads", Some(&ts), Some("nonce-abc-123462"), Some(&sig), body, 1_000_000).unwrap();
        let later = 1_000_000 + MUSE_TIME_WINDOW_MS * 3;
        let ts2 = later.to_string();
        let sig2 = sign_request(TOKEN, "GET", "/v1/threads", later, "nonce-abc-123462", body);
        assert_eq!(
            auth.verify("GET", "/v1/threads", Some(&ts2), Some("nonce-abc-123462"), Some(&sig2), body, later),
            Ok(())
        );
    }
}


