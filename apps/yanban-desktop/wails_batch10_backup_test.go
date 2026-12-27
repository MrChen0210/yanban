package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func batch10WriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func batch10ReadZipEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = data
	}
	return out
}

func batch10WriteZip(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

func batch10SHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestBatch10BackupExportValidateRestoreAndRollback(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	orig := map[string][]byte{
		"preferences.json":                   []byte(`{"theme":"dark","font_scale":1.0}`),
		"conversations.json":                 []byte(`[]`),
		"usage-events.json":                  []byte(`[]`),
		"knowledge.json":                     []byte(`[]`),
		"installed-skills/demo/SKILL.md":     []byte("---\nname: demo\ndescription: backup fixture\n---\n"),
		"installed-skills/demo/scripts/a.sh": []byte("#!/bin/sh\necho hi\n"),
	}
	for rel, data := range orig {
		batch10WriteFile(t, filepath.Join(dir, filepath.FromSlash(rel)), data)
	}
	secrets := map[string][]byte{
		"model-config.dpapi":         []byte("DPAPI-SECRET-1"),
		"provider-presets.dpapi":     []byte("DPAPI-SECRET-2"),
		"cli-auth/github/token.json": []byte(`{"token":"ghp_secret_cli"}`),
		"connectors-state.json":      []byte(`{"github":{"token":"secret"}}`),
		"voice-dafeiyu/weights.pth":  []byte("BIG-WEIGHTS"),
		"private.pem":                []byte("-----BEGIN PRIVATE KEY-----secret-----END PRIVATE KEY-----"),
	}
	for rel, data := range secrets {
		batch10WriteFile(t, filepath.Join(dir, filepath.FromSlash(rel)), data)
	}
	backupPath := filepath.Join(dir, "export", "user-backup.zip")
	exp, err := eco.exportUserBackup(backupPath)
	if err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if exp["ok"] != true || exp["path"] != backupPath {
		t.Fatalf("export result wrong: %+v", exp)
	}
	if st, err := os.Stat(backupPath); err != nil || st.Size() == 0 {
		t.Fatalf("backup zip missing: %v", err)
	}
	entries := batch10ReadZipEntries(t, backupPath)
	var manifest backupManifest
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	if manifest.Format != backupFormatName || manifest.Version != backupManifestSchema || manifest.CreatedAtMS <= 0 || manifest.AppVersion == "" || !manifest.Scope.SecretsExcluded {
		t.Fatalf("manifest metadata incomplete: %+v", manifest)
	}
	listed := map[string]backupManifestFile{}
	for _, f := range manifest.Files {
		listed[f.Path] = f
		want := orig[f.Path]
		if !bytes.Equal(entries["data/"+f.Path], want) || f.Size != int64(len(want)) || f.SHA256 != batch10SHA256(want) {
			t.Fatalf("manifest/zip file mismatch for %s: %+v", f.Path, f)
		}
	}
	for _, rel := range []string{"preferences.json", "conversations.json", "installed-skills/demo/SKILL.md", "installed-skills/demo/scripts/a.sh"} {
		if _, ok := listed[rel]; !ok {
			t.Fatalf("included file missing from manifest: %s", rel)
		}
	}
	for name := range entries {
		if strings.Contains(name, "dpapi") || strings.Contains(name, "cli-auth") || strings.Contains(name, "connectors-state") || strings.Contains(name, "voice-dafeiyu") || strings.HasSuffix(name, ".pem") {
			t.Fatalf("sensitive file exported: %s", name)
		}
	}
	if len(manifest.Excluded) == 0 {
		t.Fatal("manifest.excluded rules missing")
	}
	joinedExcluded := strings.Join(manifest.ExcludedFound, ",")
	for _, want := range []string{"model-config.dpapi", "provider-presets.dpapi", "connectors-state.json", "cli-auth", "voice-dafeiyu", "private.pem"} {
		if !strings.Contains(joinedExcluded, want) {
			t.Fatalf("excluded_found missing %s: %v", want, manifest.ExcludedFound)
		}
	}

	// 校验通过且不留下暂存目录。
	val, err := eco.validateUserBackup(backupPath)
	if err != nil || val["valid"] != true || val["verified_count"] != len(manifest.Files) {
		t.Fatalf("validate backup failed: %+v err=%v", val, err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, ".backup-staging-*")); len(matches) != 0 {
		t.Fatalf("staging dir leaked after validate: %v", matches)
	}

	// 改动现有数据与 secrets（secrets 不在备份内，不应被恢复触碰）。
	batch10WriteFile(t, filepath.Join(dir, "preferences.json"), []byte(`{"theme":"light"}`))
	_ = os.Remove(filepath.Join(dir, "conversations.json"))
	secretChanged := []byte("CHANGED-SECRET-MUST-STAY")
	batch10WriteFile(t, filepath.Join(dir, "model-config.dpapi"), secretChanged)
	res, err := eco.restoreUserBackup(backupPath)
	if err != nil || !res.OK || res.Status != "completed" || res.RolledBack || res.RestoredCount != len(manifest.Files) {
		t.Fatalf("restore failed: %+v err=%v", res, err)
	}
	for rel, want := range orig {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("restored file mismatch %s: got=%q want=%q err=%v", rel, got, want, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "model-config.dpapi")); !bytes.Equal(got, secretChanged) {
		t.Fatalf("excluded credential file must not be overwritten by restore: %q", got)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, ".backup-staging-*")); len(matches) != 0 {
		t.Fatalf("staging dir leaked after restore: %v", matches)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, ".backup-rollback-*")); len(matches) != 0 {
		t.Fatalf("rollback dir leaked after successful restore: %v", matches)
	}

	// 哈希篡改拒绝：同长度篡改内容，manifest 哈希不变，现有数据不得改变。
	tampered := filepath.Join(dir, "export", "tampered.zip")
	tamperedEntries := batch10ReadZipEntries(t, backupPath)
	content := append([]byte(nil), tamperedEntries["data/preferences.json"]...)
	content[0] = 'X'
	tamperedEntries["data/preferences.json"] = content
	batch10WriteZip(t, tampered, tamperedEntries)
	currentPref, _ := os.ReadFile(filepath.Join(dir, "preferences.json"))
	if _, err := eco.restoreUserBackup(tampered); err == nil || !strings.Contains(err.Error(), "backup_checksum_mismatch") {
		t.Fatalf("tampered backup must reject with backup_checksum_mismatch: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "preferences.json")); !bytes.Equal(after, currentPref) {
		t.Fatalf("tampered import changed existing data: %q vs %q", after, currentPref)
	}

	// 路径穿越拒绝：manifest/zip 含 ../evil.txt，不能写出数据目录。
	evilTarget := filepath.Join(dir, "..", "yanban-b10-evil.txt")
	_ = os.Remove(evilTarget)
	evilContent := []byte("evil")
	evilManifest := backupManifest{
		Format: backupFormatName, Version: backupManifestSchema, AppVersion: currentVersion(),
		CreatedAtMS: time.Now().UnixMilli(), CreatedAt: time.Now().Format(time.RFC3339),
		Files: []backupManifestFile{{Path: "../yanban-b10-evil.txt", Size: int64(len(evilContent)), SHA256: batch10SHA256(evilContent)}},
	}
	evilManifestRaw, _ := json.Marshal(evilManifest)
	traversalZip := filepath.Join(dir, "export", "traversal.zip")
	batch10WriteZip(t, traversalZip, map[string][]byte{
		"manifest.json":               evilManifestRaw,
		"data/../yanban-b10-evil.txt": evilContent,
	})
	if _, err := eco.restoreUserBackup(traversalZip); err == nil || !strings.Contains(err.Error(), "backup_path_traversal") {
		t.Fatalf("traversal backup must reject with backup_path_traversal: %v", err)
	}
	if _, err := os.Stat(evilTarget); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside data root: %v", err)
	}

	// 超大包拒绝（临时调低上限，验证结构化 backup_too_large，不改现有数据）。
	oldLimit := backupMaxPackageBytes
	backupMaxPackageBytes = 16
	_, err = eco.validateUserBackup(backupPath)
	backupMaxPackageBytes = oldLimit
	if err == nil || !strings.Contains(err.Error(), "backup_too_large") {
		t.Fatalf("oversized package must reject backup_too_large: %v", err)
	}

	// 替换中途失败自动回滚：保留恢复前字节，状态 rolled_back。
	curPref := []byte(`{"theme":"CURRENT-BEFORE-FAIL"}`)
	curConv := []byte(`[{"id":"current"}]`)
	batch10WriteFile(t, filepath.Join(dir, "preferences.json"), curPref)
	batch10WriteFile(t, filepath.Join(dir, "conversations.json"), curConv)
	eco.backupCommitHook = func(rel string, committed int) error {
		if committed == 1 {
			return errors.New("injected disk full mid-commit")
		}
		return nil
	}
	res, err = eco.restoreUserBackup(backupPath)
	eco.backupCommitHook = nil
	if err == nil || res.RolledBack != true || res.Status != "rolled_back" || res.ErrorCode != "backup_commit_failed" {
		t.Fatalf("mid-commit failure must rollback: %+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "preferences.json")); !bytes.Equal(got, curPref) {
		t.Fatalf("rollback did not restore preferences bytes: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "conversations.json")); !bytes.Equal(got, curConv) {
		t.Fatalf("rollback did not restore conversations bytes: %q", got)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, ".backup-rollback-*")); len(matches) != 0 {
		t.Fatalf("rollback dir should be cleaned after successful rollback: %v", matches)
	}

	// 回滚也失败：明确 backup_rollback_failed、保留回滚目录和人工恢复下一步。
	batch10WriteFile(t, filepath.Join(dir, "preferences.json"), curPref)
	batch10WriteFile(t, filepath.Join(dir, "conversations.json"), curConv)
	eco.backupCommitHook = func(rel string, committed int) error {
		if committed == 1 {
			return errors.New("injected second mid-commit failure")
		}
		return nil
	}
	eco.backupRollbackHook = func(rel string) error {
		if rel == "conversations.json" {
			return errors.New("injected rollback failure")
		}
		return nil
	}
	res, err = eco.restoreUserBackup(backupPath)
	eco.backupCommitHook, eco.backupRollbackHook = nil, nil
	if err == nil || res.Status != "rollback_failed" || res.ErrorCode != "backup_rollback_failed" || res.ManualNextStep == "" || res.RollbackBackupDir == "" || res.RolledBack {
		t.Fatalf("rollback failure contract wrong: %+v err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(res.RollbackBackupDir, "rollback.json")); err != nil {
		t.Fatalf("rollback backup dir missing rollback.json: %v", err)
	}

	// 恢复后损坏文件走既有 fail-closed 隔离：usage-events.json 恢复为损坏 JSON，读取触发 .corrupt-* 备份。
	corruptBackup := filepath.Join(dir, "export", "corrupt-json.zip")
	badJSON := []byte("{not-valid-json")
	cm := backupManifest{
		Format: backupFormatName, Version: backupManifestSchema, AppVersion: currentVersion(),
		CreatedAtMS: time.Now().UnixMilli(), CreatedAt: time.Now().Format(time.RFC3339),
		Files: []backupManifestFile{{Path: "usage-events.json", Size: int64(len(badJSON)), SHA256: batch10SHA256(badJSON)}},
	}
	cmRaw, _ := json.Marshal(cm)
	batch10WriteZip(t, corruptBackup, map[string][]byte{"manifest.json": cmRaw, "data/usage-events.json": badJSON})
	if r, err := eco.restoreUserBackup(corruptBackup); err != nil || !r.OK {
		t.Fatalf("restore corrupt-json fixture failed: %+v err=%v", r, err)
	}
	// 先清理旧 corrupt 备份避免干扰观察。
	if old, _ := filepath.Glob(filepath.Join(dir, "usage-events.json.corrupt-*")); len(old) > 0 {
		for _, p := range old {
			_ = os.Remove(p)
		}
	}
	u := &usageStore{path: filepath.Join(dir, "usage-events.json")}
	if _, err := u.read(); err == nil {
		t.Fatal("corrupt restored usage-events.json must fail closed on read")
	}
	corruptCopies, _ := filepath.Glob(filepath.Join(dir, "usage-events.json.corrupt-*"))
	if len(corruptCopies) == 0 {
		t.Fatal("existing fail-closed corrupt backup not produced after restore")
	}
}
