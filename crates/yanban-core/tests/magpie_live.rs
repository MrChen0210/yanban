//! Live Magpie discovery against the real local gateway (127.0.0.1:3425).
//!
//! Skips (returns Ok) when no gateway is reachable, so `cargo test` is green on
//! CI. Set `YANBAN_REQUIRE_MAGPIE=1` to turn a missing gateway into a failure.

use yanban_core::magpie::{discover_gateway, fetch_gateway_models};

fn base() -> String {
    std::env::var("YANBAN_USAGE_MAGPIE_URL")
        .ok()
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| "http://127.0.0.1:3425".into())
}

#[tokio::test]
async fn discovers_local_gateway_and_lists_models() {
    let base = base();
    match fetch_gateway_models(&base, None).await {
        Ok(models) if !models.is_empty() => {
            eprintln!("gateway {base} advertises {} models", models.len());
            assert!(models.iter().any(|m| m == "codearts/deepseek-v4.1-flash-1017"), "codearts model present");
            // The full discovery path must find the same default loopback gateway.
            let suggestion = discover_gateway().await;
            eprintln!("discover found={} base={} models={} source={}", suggestion.found, suggestion.base_url, suggestion.models.len(), suggestion.source);
            assert!(suggestion.found, "discover should find the running gateway");
            assert!(suggestion.models.len() >= 1);
        }
        _ => {
            if std::env::var("YANBAN_REQUIRE_MAGPIE").as_deref() == Ok("1") {
                panic!("Magpie gateway not reachable at {base} but YANBAN_REQUIRE_MAGPIE=1");
            }
            eprintln!("skip: Magpie gateway not reachable at {base}");
        }
    }
}
