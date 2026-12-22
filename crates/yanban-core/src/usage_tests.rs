use super::*;
use serde_json::json;
fn bucket() -> Bucket {
    Bucket::unknown("b", "额度", "test", "未知", 1_000_000)
}
#[test]
fn absence_is_unknown_not_zero() {
    let mut b = bucket();
    b.normalize(1_000_000);
    assert_eq!(b.state, State::Unknown);
    assert_eq!(b.remaining, None);
    assert_eq!(b.remaining_percent, None);
}
#[test]
fn amount_and_total_have_exact_complement() {
    let mut b = bucket();
    b.used = Some(40.);
    b.total = Some(100.);
    b.normalize(1_000_000);
    assert_eq!(b.remaining, Some(60.));
    assert_eq!(b.remaining_percent, Some(60.));
}
#[test]
fn balance_does_not_invent_total() {
    let mut b = bucket();
    b.remaining = Some(6.);
    b.normalize(1_000_000);
    assert_eq!(b.total, None);
    assert_eq!(b.used, None);
    assert_eq!(b.state, State::Partial);
}
#[test]
fn zero_total_has_no_percentage() {
    let mut b = bucket();
    b.total = Some(0.);
    b.used = Some(0.);
    b.normalize(1_000_000);
    assert_eq!(b.remaining_percent, None);
}
#[test]
fn alarm_thresholds_are_inclusive() {
    for (p, s) in [
        (0., "critical"),
        (10., "critical"),
        (10.1, "warning"),
        (20., "warning"),
        (20.1, "normal"),
    ] {
        let mut b = bucket();
        b.remaining_percent = Some(p);
        b.normalize(1_000_000);
        assert_eq!(b.severity, s);
    }
}
#[test]
fn expired_read_cannot_be_current_allowance() {
    let mut b = bucket();
    b.remaining_percent = Some(80.);
    b.updated_at_ms = Some(1);
    b.normalize(1_000_000);
    assert_eq!(b.state, State::Stale);
    assert_eq!(b.severity, "stale");
}
#[test]
fn past_reset_requires_recheck() {
    let mut b = bucket();
    b.remaining_percent = Some(0.);
    b.resets_at_ms = Some(999_999);
    b.normalize(1_000_000);
    assert_eq!(b.state, State::Stale);
}
#[test]
fn invalid_numbers_are_not_a_graph() {
    let mut b = bucket();
    b.used = Some(f64::NAN);
    b.total = Some(-10.);
    b.remaining_percent = Some(101.);
    b.normalize(1_000_000);
    assert_eq!(b.state, State::Unknown);
}
#[test]
fn timestamp_offsets_and_epoch_match() {
    assert_eq!(
        timestamp(&json!("2026-12-13T08:00:00+08:00")),
        timestamp(&json!("2026-12-13T00:00:00Z"))
    );
    assert_eq!(timestamp(&json!(1_800_000_000u64)), Some(1_800_000_000_000));
}
#[test]
fn all_required_groups_exist_without_credentials() {
    let g = presets(1);
    assert_eq!(g.len(), 7);
    assert_eq!(g[5].buckets.len(), 8);
    assert!(g
        .iter()
        .flat_map(|g| &g.buckets)
        .all(|b| b.state == State::Unknown));
}
#[test]
fn failed_magpie_read_hides_old_numbers() {
    let mut g = presets(1);
    apply_magpie(
        &mut g,
        (
            Ok(
                json!({"data":[{"provider":"codex","readError":"secret must never appear","windows":[{"name":"weekly","used":40}]}]}),
            ),
            Err(FetchError::Unavailable),
            Err(FetchError::Unavailable),
        ),
        1,
    );
    let b = &group_mut(&mut g, "chatgpt-codex").buckets[0];
    assert_eq!(b.remaining_percent, None);
    assert!(!b.reason.contains("secret"));
}
#[test]
fn magpie_windows_map_provider_and_percent_exactly() {
    let mut g = presets(1);
    apply_magpie(
        &mut g,
        (
            Ok(
                json!({"data":[{"provider":"antigravity","windows":[{"name":"model A","used":78}]}]}),
            ),
            Err(FetchError::Unavailable),
            Err(FetchError::Unavailable),
        ),
        1,
    );
    let b = &group_mut(&mut g, "antigravity").buckets[0];
    assert_eq!(b.remaining_percent, Some(22.));
    assert_eq!(b.total, Some(100.));
}
#[test]
fn codex_primary_secondary_windows_use_5h_7d_labels() {
    let mut g = presets(1);
    apply_magpie(
        &mut g,
        (
            Ok(json!({"data":[{"provider":"codex","windows":[
                {"name":"primary","used":40},
                {"name":"secondary","used":80}
            ]}]})),
            Err(FetchError::Unavailable),
            Err(FetchError::Unavailable),
        ),
        1,
    );
    let labels: Vec<String> = group_mut(&mut g, "chatgpt-codex")
        .buckets
        .iter()
        .map(|bucket| bucket.label.clone())
        .collect();
    assert!(labels.iter().any(|label| label.contains("5 小时")), "{labels:?}");
    assert!(labels.iter().any(|label| label.contains("7 天")), "{labels:?}");
}

#[test]
fn magpie_real_gateway_quota_numbers_are_read() {
    // Mirrors the live /v1/magpie/quotas shape: codearts windows report real
    // amount/limit/unit/remaining fields; they must surface as known numbers.
    let mut g = presets(1);
    apply_magpie(
        &mut g,
        (
            Ok(json!({"data":[{"provider":"codearts","name":"CodeArts","windows":[
                {"name":"总积分","used":0.61,"remaining":99.39,"limit":18700,"amount":113.5,"unit":"credits","resetsAt":"2026-12-25T16:00:00Z"}
            ],"readAt":"2026-12-16T11:31:02.430Z"}]})),
            Err(FetchError::Unavailable),
            Err(FetchError::Unavailable),
        ),
        1,
    );
    let group = group_mut(&mut g, "magpie");
    let b = &group.buckets[0];
    assert_ne!(b.state, State::Unknown, "a real quota window must not stay unknown");
    assert_eq!(b.used, Some(113.5));
    assert_eq!(b.total, Some(18700.));
    assert_eq!(b.unit, "credits");
    assert!(b.reason.contains("账户窗口"));
}
#[test]
fn malformed_model_does_not_drop_other_models() {
    let mut g = presets(1);
    apply_magpie(
        &mut g,
        (
            Ok(json!({"data":[]})),
            Ok(
                json!({"models":[{}, {"model":"a","calls":3,"input":2,"output":1,"cache_read":0,"cache_write":0}]}),
            ),
            Ok(json!({"data":[{"id":"a"},{"id":"b"}]})),
        ),
        1,
    );
    let models = &group_mut(&mut g, "magpie").models;
    assert_eq!(models.len(), 2);
    assert_eq!(models[0].tokens, Some(3));
    assert_eq!(models[1].requests, None);
}
#[test]
fn deepseek_balance_keeps_missing_fields_unknown() {
    let mut g = presets(1);
    apply_deepseek(
        &mut g,
        Ok(Some(
            json!({"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.50"}]}),
        )),
        true,
        1,
    );
    let b = &group_mut(&mut g, "deepseek").buckets[0];
    assert_eq!(b.remaining, Some(12.5));
    assert_eq!(b.total, None);
    assert_eq!(b.resets_at_ms, None);
    assert_eq!(b.unit, "CNY");
}
#[test]
fn upstream_takes_priority_without_cross_channel_fallback() {
    let mut g = presets(1);
    overlay(
        &mut g,
        &json!({"schema_version":1,"groups":[{"id":"xingchi","buckets":[{"label":"额度","used":20,"total":50}]}]}),
        1,
    );
    assert_eq!(g[0].buckets[0].remaining, Some(30.));
    assert!(g[1].buckets[0].remaining.is_none());
}
#[test]
fn bad_upstream_schema_has_visible_unknown() {
    let mut g = presets(1);
    overlay(&mut g, &json!({"schema_version":99}), 1);
    assert_eq!(g[0].buckets.last().unwrap().state, State::Unknown);
}
#[test]
fn upstream_unknown_does_not_expose_cached_numbers() {
    let mut g = presets(1);
    overlay(
        &mut g,
        &json!({"schema_version":1,"groups":[{"id":"xingchi","buckets":[{"label":"未知","state":"unknown","used":10,"total":100}]}]}),
        1,
    );
    assert_eq!(g[0].buckets[0].state, State::Unknown);
    assert_eq!(g[0].buckets[0].remaining_percent, None);
}
#[test]
fn url_rejects_cleartext_and_credential_leaks() {
    for u in [
        "http://remote.example/quota",
        "https://user:secret@example.com/q",
        "https://a.test/?token=secret",
        "https://a.test/#key",
    ] {
        assert!(safe_url(u).is_err());
    }
    assert!(safe_url("http://127.0.0.1:3425/v1/magpie/quotas").is_ok());
    assert!(safe_url("https://api.deepseek.com/user/balance").is_ok());
}
#[test]
fn request_counts_use_usage_not_text_estimates() {
    let h = Hub::new();
    {
        let mut r = h.begin("xingchi", "gpt-6.1-sol", Some(3));
        r.complete(
            Some(&json!({"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}})),
            true,
        );
    }
    {
        let mut r = h.begin("xingchi", "gpt-6.1-sol", Some(3));
        r.complete(Some(&json!({"text":"not a token count"})), true);
    }
    let s = h.snapshot().unwrap();
    assert_eq!(s.measured[0].requests, 2);
    assert_eq!(s.measured[0].reported_requests, 1);
    assert_eq!(s.measured[0].total_tokens, 15);
}
#[test]
fn cancelled_guard_counts_attempt_without_tokens() {
    let h = Hub::new();
    drop(h.begin("magpie", "m", Some(2)));
    let m = h.snapshot().unwrap().measured.remove(0);
    assert_eq!(m.requests, 1);
    assert_eq!(m.failed, 1);
    assert_eq!(m.reported_requests, 0);
}
#[test]
fn chat_tokens_have_separate_task_and_provider_scope() {
    let h = Hub::new();
    {
        let mut r = h.begin("magpie", "m", Some(1));
        r.complete(
            Some(&json!({"usage":{"prompt_tokens":4,"completion_tokens":2}})),
            true,
        );
    }
    drop(h.begin("xingchi", "m", Some(1)));
    drop(h.begin("magpie", "m", Some(2)));
    assert_eq!(h.snapshot().unwrap().measured.len(), 3);
    assert_eq!(
        h.snapshot()
            .unwrap()
            .measured
            .iter()
            .map(|m| m.total_tokens)
            .sum::<u64>(),
        6
    );
}
#[test]
fn sensitive_source_strings_never_reach_cards() {
    for s in [
        "person@example.com",
        "Bearer secret",
        "sk-abc",
        "https://a/?token=x",
    ] {
        assert_eq!(safe_label(s), "已隐藏敏感标识");
    }
}
#[tokio::test]
async fn http_status_and_malformed_body_are_sanitized() {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    for (status, body, expected) in [
        (400, "{\"error\":\"invalid window\"}", FetchError::BadRequest),
        (401, "credential-value", FetchError::Auth),
        (404, "x", FetchError::Unsupported),
        (200, "not-json", FetchError::Invalid),
    ] {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let task = tokio::spawn(async move {
            let (mut s, _) = listener.accept().await.unwrap();
            let mut b = [0; 2048];
            let _ = s.read(&mut b).await;
            let response = format!(
                "HTTP/1.1 {status} Test\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            );
            s.write_all(response.as_bytes()).await.unwrap();
        });
        assert_eq!(
            get_json(&format!("http://{addr}/quota"), None)
                .await
                .unwrap_err(),
            expected
        );
        task.await.unwrap();
    }
}

#[test]
fn magpie_cache_hit_rate_and_unlimited_quota_compat() {
    // 新版 summary 缓存命中率三种位置；旧版无字段为 None。
    assert_eq!(cache_hit_rate(&serde_json::json!({"cache_hit_rate": 0.42})), Some(0.42));
    assert_eq!(cache_hit_rate(&serde_json::json!({"summary": {"cacheHitRate": 42.0}})), Some(42.0));
    assert_eq!(cache_hit_rate(&serde_json::json!({"calls": 3})), None);
    assert_eq!(FetchError::BadRequest.label(), "来源拒绝请求参数（400），额度未知");
}
