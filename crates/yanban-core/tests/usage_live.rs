//! Live usage aggregation against a real local Magpie gateway.
//!
//! Runs only when the gateway is reachable (127.0.0.1:3425 or
//! YANBAN_USAGE_MAGPIE_URL). On a CI box without the gateway the test prints a
//! skip notice and returns successfully instead of failing, so `cargo test`
//! stays green. Set `YANBAN_REQUIRE_MAGPIE=1` to turn a missing gateway into a
//! hard failure (used by the local acceptance run).

use yanban_core::usage::{Config, State};

fn gateway_base() -> String {
    std::env::var("YANBAN_USAGE_MAGPIE_URL")
        .ok()
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| "http://127.0.0.1:3425".into())
}

fn reachable(base: &str) -> bool {
    // Bounded probe; never panics on a missing gateway.
    let url = format!("{}/v1/models", base.trim_end_matches('/'));
    reqwest::blocking::Client::builder()
        .no_proxy()
        .timeout(std::time::Duration::from_secs(3))
        .connect_timeout(std::time::Duration::from_secs(2))
        .build()
        .ok()
        .and_then(|c| c.get(url).send().ok())
        .map(|r| r.status().is_success())
        .unwrap_or(false)
}

#[test]
fn magpie_quotas_produce_real_numbers_when_gateway_is_up() {
    let base = gateway_base();
    if !reachable(&base) {
        if std::env::var("YANBAN_REQUIRE_MAGPIE").as_deref() == Ok("1") {
            panic!("Magpie gateway not reachable at {base} but YANBAN_REQUIRE_MAGPIE=1");
        }
        eprintln!("skip: Magpie gateway not reachable at {base}");
        return;
    }
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    let snapshot = rt.block_on(async {
        let hub = yanban_core::usage::Hub::new();
        let mut config = Config::from_env(None);
        config.magpie_url = base.clone();
        hub.refresh(config).await.expect("refresh should succeed")
    });

    let mut known = 0usize;
    let mut reported = 0usize;
    for group in &snapshot.groups {
        for bucket in &group.buckets {
            reported += 1;
            let has_number = bucket.used.is_some()
                || bucket.remaining.is_some()
                || bucket.total.is_some()
                || bucket.remaining_percent.is_some();
            if matches!(bucket.state, State::Known | State::Partial | State::Stale) && has_number
            {
                known += 1;
                eprintln!(
                    "known: group={} id={} label={} used={:?} total={:?} remaining={:?} pct={:?} unit={} state={:?}",
                    group.id, bucket.id, bucket.label, bucket.used, bucket.total,
                    bucket.remaining, bucket.remaining_percent, bucket.unit, bucket.state
                );
            }
        }
    }
    assert!(
        known > 0,
        "expected at least one real Magpie quota window with numbers, got {known} of {reported} buckets"
    );
}
