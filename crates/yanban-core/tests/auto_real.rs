//! Pin the latest published official release manifest as a compatibility
//! fixture: task 15's updater must accept the signed `update-stable.json`
//! format that the real GitHub Release ships today.
use yanban_core::update::{production_config, protocol::Release, validate_release};

#[test]
fn current_official_release_manifest_validates() {
    let bytes = include_bytes!("fixtures/update-stable-v1.2.0.json");
    let release: Release = serde_json::from_slice(bytes).expect("official release manifest JSON");
    assert_eq!(release.manifest.payload.version, "1.2.0");
    assert_eq!(release.manifest.payload.channel, "stable");
    let trust = production_config().trust;
    validate_release(&release, &trust, yanban_core::update::now_ms(), false)
        .expect("published official manifest must validate");
    assert!(release
        .manifest
        .payload
        .artifacts
        .get("windows")
        .is_some_and(|artifact| artifact.url.contains("yanban-1.2.0-setup.exe")));
}
