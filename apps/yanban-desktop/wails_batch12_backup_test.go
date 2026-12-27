package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func batch12ForceRemoveAll(path string) {
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(path)
}

func batch12NewEcoAt(dir string) *ecosystemService {
	experts := &expertStore{path: filepath.Join(dir, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }}
	knowledge := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	skills := &skillInstallStore{root: filepath.Join(dir, "installed-skills")}
	return newEcosystemService(dir, experts, connectors, knowledge, skills)
}

func TestBatch12BackupChineseLongReadonlyLinkCrossUserAndFailureList(t *testing.T) {
	root, err := os.MkdirTemp("", "b12b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { batch12ForceRemoveAll(root) })
	eco := batch12NewEcoAt(root)

	// 中文路径 + 接近 Windows 260 字符边界的超长相对路径。
	chineseRel := "installed-skills/中文技能/说明 文件.md"
	longRel := "installed-skills"
	for i := 0; i < 20; i++ {
		next := longRel + "/" + fmt.Sprintf("seg%02d", i) + strings.Repeat("x", 10)
		if len(filepath.Join(root, filepath.FromSlash(next+"/file.txt"))) >= 248 {
			break
		}
		longRel = next
	}
	longRel += "/长文件-name.txt"
	longAbs := filepath.Join(root, filepath.FromSlash(longRel))
	if len(longAbs) < 220 || len(longAbs) >= 260 {
		t.Fatalf("long path fixture length unexpected: len=%d path=%s", len(longAbs), longAbs)
	}
	t.Logf("backup fixture long path abs length=%d", len(longAbs))

	orig := map[string][]byte{
		"preferences.json":        []byte(`{"theme":"dark","owner":"中文用户"}`),
		"conversations.json":      []byte(`[{"id":"c1"}]`),
		chineseRel:                []byte("中文技能说明内容\n"),
		longRel:                   []byte("长路径文件内容\n"),
		"installed-skills/普通.txt": []byte("normal skill file\n"),
	}
	for rel, data := range orig {
		batch10WriteFile(t, filepath.Join(root, filepath.FromSlash(rel)), data)
	}
	// 只读文件：导出应可读取，恢复时需覆盖只读目标。
	prefPath := filepath.Join(root, "preferences.json")
	if err := os.Chmod(prefPath, 0o444); err != nil {
		t.Fatalf("chmod readonly source: %v", err)
	}
	// 重解析点：installed-skills/link-out 指向外部 secret 目录，导出/恢复不得跟随出界。
	extDir, err := os.MkdirTemp("", "b12ext")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { batch12ForceRemoveAll(extDir) })
	secretPath := filepath.Join(extDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("EXTERNAL-SECRET-MUST-NOT-LEAK"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkRel := "installed-skills/link-out"
	linkPath := filepath.Join(root, filepath.FromSlash(linkRel))
	if !batch9LinkDir(t, extDir, linkPath) {
		t.Fatalf("failed to create junction/symlink fixture %s -> %s", linkPath, extDir)
	}

	backupPath := filepath.Join(root, "export", "user-backup.zip")
	exp, err := eco.exportUserBackup(backupPath)
	if err != nil {
		t.Fatalf("export backup failed: %v", err)
	}
	if exp["ok"] != true || exp["skipped_count"] == nil {
		t.Fatalf("export result missing skipped fields: %+v", exp)
	}
	entries := batch10ReadZipEntries(t, backupPath)
	var manifest backupManifest
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	if manifest.SkippedCount == 0 || len(manifest.Skipped) == 0 {
		t.Fatalf("manifest skipped list empty: %+v", manifest)
	}
	foundLinkSkip := false
	for _, s := range manifest.Skipped {
		if strings.HasPrefix(s.Path, linkRel) {
			foundLinkSkip = true
			if s.Code != "symlink_reparse" || s.Reason == "" {
				t.Fatalf("symlink skipped entry wrong: %+v", s)
			}
		}
	}
	if !foundLinkSkip {
		t.Fatalf("skipped list missing link-out reparse: %+v", manifest.Skipped)
	}
	for name := range entries {
		if strings.Contains(name, "link-out") || strings.Contains(name, "secret") {
			t.Fatalf("reparse/external secret leaked into backup: %s", name)
		}
	}
	listed := map[string]bool{}
	for _, f := range manifest.Files {
		listed[f.Path] = true
	}
	for _, rel := range []string{"preferences.json", chineseRel, longRel, "installed-skills/普通.txt"} {
		if !listed[rel] {
			t.Fatalf("expected file missing from manifest: %s", rel)
		}
		if _, ok := entries["data/"+rel]; !ok {
			t.Fatalf("expected file missing from zip: %s", rel)
		}
	}
	if val, err := eco.validateUserBackup(backupPath); err != nil || val["valid"] != true {
		t.Fatalf("validate backup failed: %+v err=%v", val, err)
	}

	// 修改目标：中文/长路径删除，只读 preferences（目标也设为只读），恢复需全部还原。
	_ = os.Remove(filepath.Join(root, filepath.FromSlash(chineseRel)))
	_ = os.Remove(longAbs)
	_ = os.Chmod(prefPath, 0o600)
	batch10WriteFile(t, prefPath, []byte(`{"theme":"light","changed":true}`))
	_ = os.Chmod(prefPath, 0o444)
	batch10WriteFile(t, filepath.Join(root, "installed-skills", "普通.txt"), []byte("changed\n"))
	if err := os.WriteFile(secretPath, []byte("EXTERNAL-SECRET-MUST-NOT-LEAK"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := eco.restoreUserBackup(backupPath)
	if err != nil || !res.OK || res.Status != "completed" || res.RestoredCount != len(manifest.Files) || len(res.FailedFiles) != 0 {
		t.Fatalf("restore failed: res=%+v err=%v", res, err)
	}
	for rel, want := range orig {
		got, rerr := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if rerr != nil || string(got) != string(want) {
			t.Fatalf("restored file mismatch %s: err=%v got=%q want=%q", rel, rerr, got, want)
		}
	}
	if got, _ := os.ReadFile(secretPath); string(got) != "EXTERNAL-SECRET-MUST-NOT-LEAK" {
		t.Fatalf("external secret modified through link: %q", got)
	}
	_ = os.Chmod(prefPath, 0o600)
	if _, err := os.Stat(filepath.Join(extDir, "说明 文件.md")); !os.IsNotExist(err) {
		t.Fatalf("restore escaped through external directory: %v", err)
	}

	// 恢复失败清单：目标路径存在 junction 指向外部目录时拒绝，failed_files 明确且外部目录未被写入。
	failRoot, err := os.MkdirTemp("", "b12fail")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { batch12ForceRemoveAll(failRoot) })
	outside, err := os.MkdirTemp("", "b12outside")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { batch12ForceRemoveAll(outside) })
	if err := os.MkdirAll(filepath.Join(failRoot, "installed-skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !batch9LinkDir(t, outside, filepath.Join(failRoot, "installed-skills", "中文技能")) {
		t.Fatalf("failed to create target junction fixture")
	}
	failEco := batch12NewEcoAt(failRoot)
	fres, ferr := failEco.restoreUserBackup(backupPath)
	if ferr == nil || fres.OK {
		t.Fatalf("restore through target junction should fail: res=%+v err=%v", fres, ferr)
	}
	if len(fres.FailedFiles) == 0 {
		t.Fatalf("restore failure list missing: %+v", fres)
	}
	foundFail := false
	for _, ff := range fres.FailedFiles {
		if ff.Path == chineseRel && ff.ErrorCode == "backup_target_unsafe" && ff.Error != "" {
			foundFail = true
		}
	}
	if !foundFail {
		t.Fatalf("failed_files missing expected path/code: %+v", fres.FailedFiles)
	}
	if _, err := os.Stat(filepath.Join(outside, "说明 文件.md")); !os.IsNotExist(err) {
		t.Fatalf("restore wrote outside target through junction: %v", err)
	}

	// 跨机器/跨用户目录模拟：切换 USERPROFILE/LOCALAPPDATA/APPDATA 到另一目录并用新 stateDir 恢复；
	// 备份使用相对路径，不覆盖旧用户目录。
	altHome, err := os.MkdirTemp("", "b12alt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { batch12ForceRemoveAll(altHome) })
	t.Setenv("USERPROFILE", altHome)
	t.Setenv("LOCALAPPDATA", filepath.Join(altHome, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(altHome, "AppData", "Roaming"))
	altData := filepath.Join(os.Getenv("LOCALAPPDATA"), "YanbanData")
	if err := os.MkdirAll(altData, 0o755); err != nil {
		t.Fatal(err)
	}
	altEco := batch12NewEcoAt(altData)
	markerBefore := "OLD-USER-MODIFIED-MARKER"
	if err := os.WriteFile(filepath.Join(root, "conversations.json"), []byte(markerBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	ares, aerr := altEco.restoreUserBackup(backupPath)
	if aerr != nil || !ares.OK || ares.Status != "completed" {
		t.Fatalf("cross-user env restore failed: res=%+v err=%v", ares, aerr)
	}
	for rel, want := range orig {
		got, rerr := os.ReadFile(filepath.Join(altData, filepath.FromSlash(rel)))
		if rerr != nil || string(got) != string(want) {
			t.Fatalf("cross-user restored mismatch %s: err=%v", rel, rerr)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(root, "conversations.json")); string(got) != markerBefore {
		t.Fatalf("old user dir changed during cross-user restore: %q", got)
	}
	if _, err := os.Stat(filepath.Join(altData, filepath.FromSlash(linkRel))); !os.IsNotExist(err) {
		t.Fatalf("reparse link must not be recreated in restored tree: %v", err)
	}
	t.Logf("backup batch12 verified: files=%d skipped=%d chinese=%s long_abs_len=%d failed_files=%d",
		manifest.FileCount, manifest.SkippedCount, chineseRel, len(longAbs), len(fres.FailedFiles))
}
