//! 研伴 1.0 共用 Rust 核心（桌面 + 安卓）。
//! 第一阶段原型：简化生态注册表、多 Agent 调度（最多 3 并发）、
//! 模型通道配置（星驰直连 / Magpie 独立通道）。

pub const VERSION: &str = env!("YANBAN_VERSION");
pub const UPDATE_CHANNEL: &str = env!("YANBAN_UPDATE_CHANNEL");
pub const DEFAULT_MODEL: &str = "gpt-6.3-astra";
pub const DEFAULT_EFFORT: &str = "persistent";


pub mod agent;
pub mod branding;
mod branding_data;
pub mod crypto;
pub mod ecosystem;
pub mod ecosystem_store;
pub mod experts;
pub mod expert_catalog;
pub mod local_experts;
pub mod teams;
pub mod skills;
pub mod skill_store;
pub mod connectors;
pub mod connector_store;
pub mod catalog;
pub mod mcp;
pub mod pairing;
pub mod tool_loop;
pub mod usage;
pub mod settings;
pub mod model_registry;
pub mod documents;
pub mod analysis;
pub mod research;
pub mod rules;
pub mod prompt;
pub mod provider_presets;
pub mod vision;
pub mod productivity;
pub mod knowledge;

pub mod magpie;
pub mod muse;
pub mod wechat_sync;
pub mod session;
pub mod session_store;
pub mod update;
pub mod orchestration;

pub use agent::{MAX_CONCURRENT_TASKS, MAX_DISPATCH_DEPTH};

// ---------- 简化生态 ----------
pub use experts::{Expert, builtin_experts};

pub use skills::{Skill,builtin_skills};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ConnectorStatus {
    Unconfigured,
    Configured,
    Connected,
    Error,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Connector {
    pub id: &'static str,
    pub name: &'static str,
    pub kind: &'static str, // mcp-stdio | mcp-http | cli
    pub status: ConnectorStatus,
}

pub fn builtin_connectors() -> Vec<Connector> {
    // 状态必须真实：未配置就显示未配置，不预置假“已连接”。
    vec![
        Connector { id: "github", name: "GitHub", kind: "mcp-http", status: ConnectorStatus::Unconfigured },
        Connector { id: "filesystem", name: "本地文件", kind: "mcp-stdio", status: ConnectorStatus::Unconfigured },
    ]
}

// ---------- 模型通道 ----------
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProviderChannel {
    pub id: &'static str,
    pub name: &'static str,
    pub base_url: &'static str,
    pub wire_api: &'static str,
    pub default_model: &'static str,
}

/// 原生与 Magpie 独立通道：都接入都可用，互不替代。
pub fn provider_channels() -> Vec<ProviderChannel> {
    vec![
        ProviderChannel {
            id: "xingchi",
            name: "星驰 API（直连）",
            base_url: "https://api.xingchiapi.com/v1",
            wire_api: "responses",
            default_model: DEFAULT_MODEL,
        },
        ProviderChannel {
            id: "magpie",
            name: "Magpie 网关",
            base_url: "http://127.0.0.1:3425/v1",
            wire_api: "chat",
            default_model: "",
        },
    ]
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn version_matches_the_workspace() {
        assert_eq!(VERSION, env!("CARGO_PKG_VERSION"));
        assert!(semver::Version::parse(VERSION).unwrap() >= semver::Version::new(1,0,0));
    }

    #[test]
    fn connectors_never_fake_connected() {
        assert!(builtin_connectors().iter().all(|c| c.status != ConnectorStatus::Connected));
    }

    #[test]
    fn channels_are_independent() {
        let ch = provider_channels();
        assert_eq!(ch.len(), 2);
        assert_ne!(ch[0].base_url, ch[1].base_url);
    }
}


pub mod recent;
pub mod generation;
