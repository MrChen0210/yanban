//! Regression tests for `query_experts` robustness (baseline item 0.1).
//! Empty/null/aliased/oversized/非法 sort payloads must degrade gracefully and
//! never fail the paired-MCP call or hang.
use yanban_core::ecosystem::EcosystemStore;
use yanban_core::expert_catalog::CatalogQuery;

fn query(value: serde_json::Value) -> CatalogQuery {
    serde_json::from_value(value).expect("tolerant CatalogQuery must always deserialize")
}

#[test]
fn empty_null_alias_and_unknown_fields_deserialize_without_error() {
    let store = EcosystemStore::default();
    let payloads = [
        serde_json::json!({}),
        serde_json::Value::Null,
        serde_json::json!({
            "search": null, "department": null, "sort": null,
            "mine": null, "offset": null, "limit": null
        }),
        // Aliased field names plus an unexpected key that used to trip deny_unknown_fields.
        serde_json::json!({"q":"代码","category":"engineering","order":"name","size":10,"unexpected":123}),
        // Non-object scalars must not panic or error.
        serde_json::json!("not-an-object"),
        serde_json::json!(42),
    ];
    for p in payloads {
        let q = query(p);
        assert!(store.query_experts(&q).is_ok(), "query should return Ok for a tolerant payload");
    }
}

#[test]
fn oversized_limit_is_capped_and_illegal_sort_falls_back() {
    let store = EcosystemStore::default();
    let page = store
        .query_experts(&query(serde_json::json!({"limit": 999999, "offset": 999999, "sort": "definitely-not-a-sort"})))
        .unwrap();
    assert!(page.items.len() <= 100, "limit must be capped at 100");
    // Illegal sort falls back to name ordering; matched count equals the default query.
    let base = store.query_experts(&CatalogQuery::default()).unwrap();
    assert_eq!(page.matched, base.matched);
}

#[test]
fn aliases_map_onto_search_and_department() {
    let store = EcosystemStore::default();
    let via_alias = store.query_experts(&query(serde_json::json!({"q": "代码"}))).unwrap();
    let via_field = store.query_experts(&query(serde_json::json!({"search": "代码"}))).unwrap();
    assert_eq!(via_alias.matched, via_field.matched);
    let dept_alias = store.query_experts(&query(serde_json::json!({"category": "engineering"}))).unwrap();
    let dept_field = store.query_experts(&query(serde_json::json!({"department": "engineering"}))).unwrap();
    assert_eq!(dept_alias.matched, dept_field.matched);
}

#[test]
fn negative_and_zero_paging_are_sane() {
    let store = EcosystemStore::default();
    let q = query(serde_json::json!({"offset": -5, "limit": -1}));
    let page = store.query_experts(&q).unwrap();
    assert_eq!(page.offset, 0);
    assert!(page.items.len() <= 100);
}
