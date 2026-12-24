//! 研伴 1.0 共用 Rust 核心（桌面 + 安卓）。
//! 第一阶段原型：简化生态注册表、多 Agent 调度（不限并发、不排队）、
//! 模型通道配置（星驰直连 / Magpie 独立通道）。

pub const VERSION: &str = env!("YANBAN_VERSION");
pub const UPDATE_CHANNEL: &str = env!("YANBAN_UPDATE_CHANNEL");
pub const REMOTE_PLUGIN_COMPONENT_VERSION: &str = "1.1.0.98";
pub const DEFAULT_MODEL: &str = "gpt-6.3-astra";
pub const DEFAULT_EFFORT: &str = "persistent";


pub mod agent;
pub mod agent_shield;
pub mod builtin_packs;
pub mod crypto;
pub mod ecosystem;
pub mod ecosystem_store;
pub mod experts;
pub mod expert_catalog;
pub mod expert_remote;
pub mod local_experts;
pub mod teams;
pub mod skills;
pub mod skill_store;
pub mod skill_market;
pub mod plugins;
pub mod connectors;
pub mod connector_store;
pub mod catalog;
pub mod mcp;
pub mod collaboration;
pub mod pairing;
pub mod tool_loop;
pub mod permission;
pub mod usage;
pub mod usage_store;
pub mod usage_upload;
pub mod redaction;
pub mod personal;
pub mod local_model;
pub mod recommendations;
pub mod settings; 
pub mod platform_settings;
pub mod task6;
pub mod transfer;
pub mod model_registry;
pub mod custom_protocol;
pub mod provider_icon;
pub mod local_agent;
pub mod orchestration;
pub mod documents;
pub mod analysis;
pub mod research;
pub mod rules;
pub mod prompt;
pub mod provider_presets;
pub mod vision;
pub mod control;
pub mod control_stream;
pub mod agent_page;
pub mod voice_model;
pub mod productivity;
pub mod knowledge;
pub mod knowledge_store;
pub mod onnx_embed;
pub mod browser;
pub mod browser_store;
pub mod device;
pub mod extension_bridge;
pub mod diagnostics;
pub mod ws;

pub mod magpie;
pub mod muse;
pub mod auth;
pub mod memory_sync;
pub mod mobile_sync;
pub mod wechat_sync;
pub mod session;
pub mod session_store;
pub mod update;
pub mod artifacts;

pub use agent::MAX_DISPATCH_DEPTH;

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
pub mod task20;
pub mod task21;
pub mod generation;
