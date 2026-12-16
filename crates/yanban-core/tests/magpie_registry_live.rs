//! Live model-registry alignment for an imported Magpie gateway.
//!
//! Verifies that discovering with an imported Magpie config produces the
//! `magpie:codearts` subgroup exposing `codearts/deepseek-v4.1-flash-1017` with a
//! source-provided `max` reasoning level, and that the adopt target resolves to a
//! real usable channel id. Skips when the gateway is down.

use std::sync::Arc;
use yanban_core::magpie::{discover_gateway, MagpieConfig};
use yanban_core::model_registry::{DiscoveryContext, Hub};
use yanban_core::settings::Store;

const TARGET: &str = "codearts/deepseek-v4.1-flash-1017";

#[tokio::test]
async fn imported_magpie_config_yields_codearts_subgroup_with_max() {
    let suggestion = discover_gateway().await;
    if !suggestion.found {
        if std::env::var("YANBAN_REQUIRE_MAGPIE").as_deref() == Ok("1") {
            panic!("gateway not found: {}", suggestion.message);
        }
        eprintln!("skip: {}", suggestion.message);
        return;
    }
    eprintln!(
        "discovered base={} models={}",
        suggestion.base_url,
        suggestion.models.len()
    );
    let config = MagpieConfig {
        name: "本机 Magpie".into(),
        base_url: suggestion.base_url.clone(),
        models: suggestion.models.clone(),
        api_key_env: None,
    };
    yanban_core::magpie::validate_config(&config).unwrap();

    let dir = std::env::temp_dir().join(format!("yanban-registry-live-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    let hub = Hub::new(Arc::new(Store::open(dir.clone()).unwrap()));
    let context = DiscoveryContext {
        magpie: Some(config),
        ..Default::default()
    };
    let snapshot = hub.discover(context).await.unwrap();

    let mut adopt: Option<String> = None;
    for channel in &snapshot.channels {
        if channel.id == "magpie" || channel.id.starts_with("magpie:") {
            let model = channel.models.iter().find(|m| m.id == TARGET);
            eprintln!(
                "channel={} usable={} models={} target_max={}",
                channel.id,
                channel.usable(),
                channel.models.len(),
                model.is_some_and(|m| m.efforts.iter().any(|e| e.value == "max"))
            );
        }
        let is_magpie = channel.id == "magpie" || channel.id.starts_with("magpie:");
        let has_target = channel
            .models
            .iter()
            .any(|m| m.id == TARGET && m.efforts.iter().any(|e| e.value == "max"));
        if is_magpie && channel.usable() && has_target {
            if channel.id == "magpie" {
                adopt.get_or_insert_with(|| channel.id.clone());
            } else {
                adopt = Some(channel.id.clone());
                break;
            }
        }
    }
    let adopted = adopt.expect("a usable magpie channel must expose codearts max");
    eprintln!("adopt default_channel={adopted}");
    assert!(adopted.starts_with("magpie:"), "adopt should pick the provider subgroup, got {adopted}");
    // The subgroup must actually be selectable (contains the target model).
    let chosen = snapshot.channels.iter().find(|c| c.id == adopted).unwrap();
    assert!(chosen.models.iter().any(|m| m.id == TARGET));
    let _ = std::fs::remove_dir_all(&dir);
}
