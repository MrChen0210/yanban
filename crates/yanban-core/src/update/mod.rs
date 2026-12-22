//! Shared update policy. Publication has a single, proof-validating write path.
pub mod auto;
pub mod client;
pub mod gate;
pub mod install;
pub mod protocol;
pub mod verify;
pub use auto::*;
pub use client::*;
pub use protocol::*;

pub fn now_ms() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}
