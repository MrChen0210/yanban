use super::*;
use crate::ecosystem_store::DesktopEcosystem;
struct Case(PathBuf);
impl Drop for Case {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}
fn sample() -> Case {
    let d = std::env::temp_dir().join(format!(
        "yb-local-{}",
        crate::crypto::random_hex(8).unwrap()
    ));
    for sub in [
        ".workbuddy-plugin",
        "agents",
        "skills/plot/scripts",
        "commands",
    ] {
        fs::create_dir_all(d.join(sub)).unwrap()
    }
    fs::write(d.join(".workbuddy-plugin/plugin.json"),r#"{"name":"chart-demo","version":"2.0.0","description":"demo","agents":["./agents/demo.md"],"skills":["./skills/plot"],"quickPrompts":[{"zh":"请核对单位"}],"hooks":"never-run"}"#).unwrap();
    fs::write(
        d.join("agents/demo.md"),
        "---\nname: 图表测试\ndescription: |\n  核对图例\n  核对标尺\n---\nprivate-demo-prompt",
    )
    .unwrap();
    fs::write(
        d.join("skills/plot/SKILL.md"),
        "---\nname: plot\n---\nprivate-demo-skill",
    )
    .unwrap();
    fs::write(d.join("skills/plot/scripts/compute.rhai"), "6*7").unwrap();
    fs::write(
        d.join("skills/plot/scripts/rejected.py"),
        "# never executed",
    )
    .unwrap();
    fs::write(d.join("commands/check.md"), "检查图例").unwrap();
    Case(d)
}
fn inspect(dir: &Path, s: &EcosystemStore) -> Preview {
    preview(dir, "agents/demo.md", &s.snapshot).unwrap()
}
fn save(s: &mut EcosystemStore, p: Preview) -> Result<Expert, String> {
    let expected = p.registration.sha256.clone();
    let old = p.previous.as_ref().map(|a| a.sha256.clone());
    import(s, p, &expected, old.as_deref(), 70)
}
#[test]
fn register_reopen_and_remove() {
    let d = sample();
    let dir = d.0.join("data/ecosystem-v1");
    let db = DesktopEcosystem::open(dir.clone()).unwrap();
    let entries = scan(d.0.to_str().unwrap(), &db.snapshot().unwrap()).unwrap();
    assert_eq!(entries.entries.len(), 1);
    let e = db
        .update(|s| {
            let p = inspect(&d.0, s);
            assert_eq!(p.expert.example_questions, ["请核对单位", "检查图例"]);
            let e = save(s, p)?;
            s.summon_expert(&e.id, 101)?;
            Ok(e)
        })
        .unwrap();
    drop(db);
    let db = DesktopEcosystem::open(dir).unwrap();
    db.update(|s| {
        assert_eq!(s.snapshot.selection.expert_id, e.id);
        let sys = s.directives(&s.snapshot.selection)?;
        assert!(
            sys.contains("private-demo-prompt")
                && sys.contains("private-demo-skill")
                && !sys.contains("6*7")
        );
        assert_eq!(s.snapshot.selection.skill_ids.len(), 1);
        let portable = s.portable_snapshot();
        // 导入专家同步到用户自己的云端账号：人设/技能保留，本机路径与脚本钩子不离开本机
        let portable_json = serde_json::to_string(&portable).unwrap();
        assert!(portable_json.contains("private-demo-prompt"));
        assert!(!portable_json.contains("6*7"));
        EcosystemStore::from_snapshot(portable)?;
        let p = inspect(&d.0, s);
        assert_eq!(p.status, "current");
        save(s, p)?;
        assert_eq!(s.snapshot.custom_experts.len(), 1);
        s.delete_expert(&e.id)?;
        assert!(s.snapshot.installed_skills.is_empty());
        Ok(())
    })
    .unwrap();
}
#[test]
fn changed_content_requires_fresh_preview() {
    let d = sample();
    let mut s = EcosystemStore::default();
    let p = inspect(&d.0, &s);
    let old = p.registration.sha256.clone();
    let e = save(&mut s, p).unwrap();
    fs::write(d.0.join("agents/demo.md"), "updated").unwrap();
    let p = inspect(&d.0, &s);
    assert_eq!(p.status, "changed");
    assert!(import(&mut s, p, &old, Some(&old), 100).is_err());
    let p = inspect(&d.0, &s);
    let e2 = save(&mut s, p).unwrap();
    assert_eq!(e.id, e2.id);
    assert_eq!(e2.system_prompt, "updated");
    let path = d.0.join(".workbuddy-plugin/plugin.json");
    for (v, state) in [("3.0.0", "update"), ("1.1.0", "older")] {
        let txt = fs::read_to_string(&path)
            .unwrap()
            .replace(if v == "3.0.0" { "2.0.0" } else { "3.0.0" }, v);
        fs::write(&path, txt).unwrap();
        let p = inspect(&d.0, &s);
        assert_eq!(p.status, state);
        assert_eq!(save(&mut s, p).is_ok(), state == "update");
    }
    assert_eq!(s.expert(&e.id).unwrap().version, "3.0.0");
}
#[test]
fn no_implicit_script_authority() {
    let d = sample();
    let mut s = EcosystemStore::default();
    let p = inspect(&d.0, &s);
    let id = save(&mut s, p).unwrap().id;
    let a = ScriptReviews::default();
    let request = |ext: &str| {
        a.request(
            &s.snapshot,
            id.clone(),
            format!("skills/plot/scripts/{ext}"),
        )
    };
    assert!(request("rejected.py").is_err());
    assert!(a.confirm(&s.snapshot, "no", true).is_err());
    let grant = request("compute.rhai").unwrap();
    assert!(a.confirm(&s.snapshot, &grant.confirmation, false).is_err());
    let grant = request("compute.rhai").unwrap();
    assert_eq!(
        a.confirm(&s.snapshot, &grant.confirmation, true).unwrap(),
        "42"
    );
    assert!(a.confirm(&s.snapshot, &grant.confirmation, true).is_err());
    let grant = request("compute.rhai").unwrap();
    fs::write(d.0.join("skills/plot/scripts/compute.rhai"), "0").unwrap();
    assert!(a.confirm(&s.snapshot, &grant.confirmation, true).is_err());
}
#[test]
fn reject_traversal_and_missing_persona() {
    let d = sample();
    let s = EcosystemSnapshot::default();
    assert!(preview(&d.0, "../other.md", &s).is_err());
    fs::write(
        d.0.join(".workbuddy-plugin/plugin.json"),
        r#"{"skills":["../bad"]}"#,
    )
    .unwrap();
    assert!(preview(&d.0, "agents/demo.md", &s).is_err());
}
#[test]
fn earlier_schema_keeps_custom_expert() {
    let mut s = EcosystemSnapshot::default();
    s.schema_version = 4;
    let mut e = crate::builtin_experts().remove(0);
    e.builtin = false;
    e.id = "custom-keep".into();
    s.custom_experts.push(e);
    let s = EcosystemStore::from_snapshot(
        serde_json::from_value(serde_json::to_value(s).unwrap()).unwrap(),
    )
    .unwrap();
    assert!(s.expert("custom-keep").is_some());
    assert!(s.snapshot.local_experts.is_empty());
}
