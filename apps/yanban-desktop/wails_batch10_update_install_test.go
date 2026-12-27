package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batch10WriteInstallFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func batch10InstallFixture(t *testing.T, root, newVersion string) (workDir, targetDir, payloadDir string, oldExe []byte) {
	t.Helper()
	workDir = filepath.Join(root, "state", "updates")
	targetDir = filepath.Join(root, "install")
	payloadDir = filepath.Join(root, "payload")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldExe = []byte("YANBAN-EXE-OLD-1.3.20-MARKER")
	batch10WriteInstallFile(t, filepath.Join(targetDir, "yanban-desktop.exe"), oldExe)
	batch10WriteInstallFile(t, filepath.Join(targetDir, "version.txt"), []byte("1.3.20\n"))
	batch10WriteInstallFile(t, filepath.Join(targetDir, "user-config.json"), []byte(`{"keep":true}`))

	newFiles := map[string][]byte{
		"yanban-desktop.exe": []byte("YANBAN-EXE-NEW-" + newVersion + "-MARKER-PAYLOAD"),
		"version.txt":        []byte(newVersion + "\n"),
	}
	m := updateInstallManifest{SchemaVersion: 1, Version: newVersion, VersionFile: "version.txt", Files: []updateInstallManifestFile{
		{Name: "yanban-desktop.exe"}, {Name: "version.txt"},
	}}
	for i := range m.Files {
		f := &m.Files[i]
		data := newFiles[f.Name]
		batch10WriteInstallFile(t, filepath.Join(payloadDir, f.Name), data)
		sha, size, err := backupHashFile(filepath.Join(payloadDir, f.Name))
		if err != nil {
			t.Fatal(err)
		}
		f.Size, f.SHA256 = size, sha
	}
	raw, _ := json.Marshal(m)
	batch10WriteInstallFile(t, filepath.Join(payloadDir, updateInstallManifestName), raw)
	return workDir, targetDir, payloadDir, oldExe
}

func batch10ReadTarget(t *testing.T, targetDir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(targetDir, name))
	if err != nil {
		t.Fatalf("read target %s: %v", name, err)
	}
	return string(raw)
}

func TestBatch10UpdateInstallSandboxSuccessAndValidation(t *testing.T) {
	root := t.TempDir()
	workDir, targetDir, payloadDir, oldExe := batch10InstallFixture(t, root, "1.3.24")
	res := runUpdateInstallTransaction(workDir, targetDir, payloadDir, nil)
	if !res.OK || res.Status != "installed" || res.Stage != "committed" || res.Version != "1.3.24" ||
		res.PreviousVersion != "1.3.20" || res.FilesInstalled != 2 || res.RolledBack || res.ErrorCode != "" {
		t.Fatalf("success install result wrong: %+v", res)
	}
	if got := batch10ReadTarget(t, targetDir, "yanban-desktop.exe"); !strings.Contains(got, "NEW-1.3.24-MARKER") {
		t.Fatalf("new exe not installed: %q", got)
	}
	if got := batch10ReadTarget(t, targetDir, "version.txt"); strings.TrimSpace(got) != "1.3.24" {
		t.Fatalf("version marker wrong: %q", got)
	}
	if got := batch10ReadTarget(t, targetDir, "user-config.json"); got != `{"keep":true}` {
		t.Fatalf("unrelated user file changed: %q", got)
	}
	j, err := readUpdateInstallJournal(workDir)
	if err != nil || j.Status != "installed" || j.Stage != "committed" || j.RolledBack || !j.BackupRemoved || j.FilesReplaced != 2 {
		t.Fatalf("journal after success wrong: %+v err=%v", j, err)
	}
	if _, err := os.Stat(updateInstallLockPath(workDir)); !os.IsNotExist(err) {
		t.Fatalf("install lock not released after success")
	}
	if _, err := os.Stat(res.BackupDir); !os.IsNotExist(err) {
		t.Fatalf("backup dir should be cleaned after verified success: %s", res.BackupDir)
	}

	// 更新状态接口（onlineUpdater.status）真读 install-journal.json。
	u := newOnlineUpdater(filepath.Dir(workDir))
	st := u.status()
	if st.InstallStage != "committed" || st.InstallRolledBack || st.InstallErrorCode != "" || st.InstallLockBusy {
		t.Fatalf("online status did not read install journal: %+v", st)
	}

	// 哈希不符：payload 文件被篡改 -> 拒绝安装，旧版本一字节不改。
	root2 := t.TempDir()
	work2, target2, payload2, old2 := batch10InstallFixture(t, root2, "1.3.24")
	origPayload, _ := os.ReadFile(filepath.Join(payload2, "yanban-desktop.exe"))
	tampered := append([]byte(nil), origPayload...)
	tampered[0] ^= 0x01
	batch10WriteInstallFile(t, filepath.Join(payload2, "yanban-desktop.exe"), tampered)
	res2 := runUpdateInstallTransaction(work2, target2, payload2, nil)
	if res2.OK || res2.Status != "failed" || res2.ErrorCode != "payload_checksum_mismatch" || res2.FilesInstalled != 0 || res2.RolledBack {
		t.Fatalf("tampered payload should fail checksum: %+v", res2)
	}
	if got := batch10ReadTarget(t, target2, "yanban-desktop.exe"); got != string(old2) {
		t.Fatalf("old exe modified on checksum failure: %q", got)
	}
	if got := batch10ReadTarget(t, target2, "version.txt"); strings.TrimSpace(got) != "1.3.20" {
		t.Fatalf("old version marker modified on checksum failure: %q", got)
	}

	// manifest 路径穿越/非法文件名：明确拒绝，不写目标目录。
	root3 := t.TempDir()
	work3, target3, payload3, _ := batch10InstallFixture(t, root3, "1.3.24")
	var bad updateInstallManifest
	raw, _ := os.ReadFile(filepath.Join(payload3, updateInstallManifestName))
	_ = json.Unmarshal(raw, &bad)
	bad.Files[0].Name = "../evil.exe"
	raw, _ = json.Marshal(bad)
	batch10WriteInstallFile(t, filepath.Join(payload3, updateInstallManifestName), raw)
	res3 := runUpdateInstallTransaction(work3, target3, payload3, nil)
	if res3.OK || res3.ErrorCode != "manifest_invalid" || res3.Status != "failed" {
		t.Fatalf("unsafe manifest should be rejected: %+v", res3)
	}
	if _, err := os.Stat(filepath.Join(root3, "evil.exe")); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote outside target")
	}
	if got := batch10ReadTarget(t, target3, "version.txt"); strings.TrimSpace(got) != "1.3.20" {
		t.Fatalf("old version changed after rejected manifest: %q", got)
	}
	_ = oldExe
}

func TestBatch10UpdateInstallSandboxRollbackPaths(t *testing.T) {
	// 1) 目标文件被占用（替换前检查失败）-> 自动回退语义，旧版本完整。
	root := t.TempDir()
	workDir, targetDir, payloadDir, oldExe := batch10InstallFixture(t, root, "1.3.24")
	res := runUpdateInstallTransaction(workDir, targetDir, payloadDir, &updateInstallHooks{
		BeforeReplace: func(name string, index int) error {
			if index == 0 {
				return errUpdateInstallFileInUse
			}
			return nil
		},
	})
	if res.OK || res.Status != "rolled_back" || !res.RolledBack || res.ErrorCode != "file_in_use" || res.FilesInstalled != 0 {
		t.Fatalf("file-in-use path wrong: %+v", res)
	}
	if batch10ReadTarget(t, targetDir, "yanban-desktop.exe") != string(oldExe) || strings.TrimSpace(batch10ReadTarget(t, targetDir, "version.txt")) != "1.3.20" {
		t.Fatalf("old version not intact after file-in-use")
	}
	j, err := readUpdateInstallJournal(workDir)
	if err != nil || j.Status != "rolled_back" || !j.RolledBack || j.ErrorCode != "file_in_use" {
		t.Fatalf("journal after file-in-use wrong: %+v err=%v", j, err)
	}

	// 2) 替换中途失败（第一个文件已替换，第二个报错）-> 回退已替换文件，旧版本可启动（哈希+版本标记）。
	root2 := t.TempDir()
	work2, target2, payload2, oldExe2 := batch10InstallFixture(t, root2, "1.3.24")
	res2 := runUpdateInstallTransaction(work2, target2, payload2, &updateInstallHooks{
		AfterReplace: func(name string, index int) error {
			if index == 0 {
				return errors.New("simulated mid-commit disk failure")
			}
			return nil
		},
	})
	if res2.OK || res2.Status != "rolled_back" || !res2.RolledBack || res2.FilesInstalled != 1 || res2.FilesRestored < 1 || res2.ErrorCode == "" {
		t.Fatalf("mid-commit rollback result wrong: %+v", res2)
	}
	if batch10ReadTarget(t, target2, "yanban-desktop.exe") != string(oldExe2) || strings.TrimSpace(batch10ReadTarget(t, target2, "version.txt")) != "1.3.20" {
		t.Fatalf("old files not restored after mid-commit failure")
	}
	sha, _, herr := backupHashFile(filepath.Join(target2, "yanban-desktop.exe"))
	wantSha, _, _ := backupHashFile(filepath.Join(target2, "version.txt"))
	_ = wantSha
	if herr != nil || sha == "" {
		t.Fatalf("restored exe unreadable: %v", herr)
	}

	// 3) 模拟断电中断：替换一个文件后进程“中止”，journal=interrupted 保留；新进程恢复自动回退旧版本。
	root3 := t.TempDir()
	work3, target3, payload3, oldExe3 := batch10InstallFixture(t, root3, "1.3.24")
	res3 := runUpdateInstallTransaction(work3, target3, payload3, &updateInstallHooks{
		AfterReplace: func(name string, index int) error {
			if index == 0 {
				return errUpdateInstallSimulatedCrash
			}
			return nil
		},
	})
	if res3.OK || res3.Status != "interrupted" || res3.RolledBack || res3.ErrorCode != "install_interrupted" {
		t.Fatalf("simulated crash result wrong: %+v", res3)
	}
	if !strings.Contains(batch10ReadTarget(t, target3, "yanban-desktop.exe"), "NEW-1.3.24") {
		t.Fatalf("simulated crash should leave partially replaced new exe before recovery")
	}
	j3, err := readUpdateInstallJournal(work3)
	if err != nil || j3.Status != "interrupted" || j3.BackupDir == "" || j3.FilesReplaced != 1 {
		t.Fatalf("interrupted journal wrong: %+v err=%v", j3, err)
	}
	rec, rerr := recoverUpdateInstall(work3)
	if rerr != nil || rec.Status != "rolled_back" || !rec.RolledBack {
		t.Fatalf("recovery after simulated crash failed: %+v err=%v", rec, rerr)
	}
	if batch10ReadTarget(t, target3, "yanban-desktop.exe") != string(oldExe3) || strings.TrimSpace(batch10ReadTarget(t, target3, "version.txt")) != "1.3.20" {
		t.Fatalf("old version not restored after crash recovery")
	}
	j3, _ = readUpdateInstallJournal(work3)
	if j3.Status != "rolled_back" || !j3.RolledBack {
		t.Fatalf("journal after crash recovery wrong: %+v", j3)
	}
	if _, err := os.Stat(updateInstallLockPath(work3)); !os.IsNotExist(err) {
		t.Fatalf("lock left after crash recovery")
	}

	// 4) 回退失败：明确 rollback_failed + 人工恢复下一步 + 保留备份目录；状态字段可读。
	root4 := t.TempDir()
	work4, target4, payload4, _ := batch10InstallFixture(t, root4, "1.3.24")
	res4 := runUpdateInstallTransaction(work4, target4, payload4, &updateInstallHooks{
		AfterReplace: func(name string, index int) error { return errors.New("commit failed then rollback breaks") },
		RollbackFail: func(name string, index int) error {
			if name == "yanban-desktop.exe" {
				return errors.New("backup disk wedged")
			}
			return nil
		},
	})
	if res4.OK || res4.Status != "rollback_failed" || res4.RolledBack || res4.ErrorCode != "rollback_failed" ||
		res4.ManualNextStep == "" || res4.BackupDir == "" || !strings.Contains(res4.ManualNextStep, res4.BackupDir) {
		t.Fatalf("rollback_failed result wrong: %+v", res4)
	}
	if _, err := os.Stat(filepath.Join(res4.BackupDir, "backup.json")); err != nil {
		t.Fatalf("backup dir must be preserved on rollback failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res4.BackupDir, "files", "yanban-desktop.exe")); err != nil {
		t.Fatalf("backup old exe missing on rollback failure: %v", err)
	}
	j4, err := readUpdateInstallJournal(work4)
	if err != nil || j4.Status != "rollback_failed" || j4.ManualNextStep == "" || j4.BackupDir != res4.BackupDir {
		t.Fatalf("journal after rollback failure wrong: %+v err=%v", j4, err)
	}
	// onlineUpdater.status 真读该失败 journal 字段。
	u := newOnlineUpdater(filepath.Dir(work4))
	st := u.status()
	if st.InstallStage != "rollback_failed" || st.InstallErrorCode != "rollback_failed" || st.InstallRolledBack ||
		st.InstallBackupDir != res4.BackupDir || !strings.Contains(st.InstallManualNextStep, res4.BackupDir) {
		t.Fatalf("online status missing rollback_failed fields: %+v", st)
	}
}

func TestBatch10UpdateInstallLockPreventsConcurrentInstall(t *testing.T) {
	root := t.TempDir()
	workDir, targetDir, payloadDir, _ := batch10InstallFixture(t, root, "1.3.24")
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan updateInstallResult, 1)
	go func() {
		done <- runUpdateInstallTransaction(workDir, targetDir, payloadDir, &updateInstallHooks{
			BeforeReplace: func(name string, index int) error {
				if index == 0 {
					close(entered)
					<-release
				}
				return nil
			},
		})
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first install did not reach replace phase")
	}
	if _, err := os.Stat(updateInstallLockPath(workDir)); err != nil {
		t.Fatalf("install lock file missing while first install running: %v", err)
	}
	second := runUpdateInstallTransaction(workDir, targetDir, payloadDir, nil)
	if second.OK || second.Status != "lock_busy" || !second.LockBusy || second.ErrorCode != "install_locked" {
		t.Fatalf("second concurrent install must be rejected by lock: %+v", second)
	}
	close(release)
	var first updateInstallResult
	select {
	case first = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("first install timeout")
	}
	if !first.OK || first.Status != "installed" || first.FilesInstalled != 2 {
		t.Fatalf("first install failed: %+v", first)
	}
	if got := batch10ReadTarget(t, targetDir, "version.txt"); strings.TrimSpace(got) != "1.3.24" {
		t.Fatalf("target version wrong after concurrent attempt: %q", got)
	}
	if _, err := os.Stat(updateInstallLockPath(workDir)); !os.IsNotExist(err) {
		t.Fatalf("lock file left after install completes")
	}
	j, _ := readUpdateInstallJournal(workDir)
	if j.Status != "installed" || j.FilesReplaced != 2 {
		t.Fatalf("journal inconsistent after concurrent attempt: %+v", j)
	}

	// onlineUpdater.install() 同一更新锁：锁被占用时拒绝并标失败，不启动安装器。
	u := newOnlineUpdater(filepath.Dir(workDir))
	lock, err := acquireUpdateInstallLock(u.updatesDir())
	if err != nil {
		t.Fatalf("reacquire lock: %v", err)
	}
	u.phase = "pending_restart"
	u.manifest = &onlineUpdateManifest{Version: "1.3.24"}
	u.setupPath = filepath.Join(root, "fake-setup.exe")
	err = u.install()
	if err == nil || !strings.Contains(err.Error(), "已有更新安装正在进行") {
		lock.release()
		t.Fatalf("onlineUpdater.lock install should be rejected while lock busy: %v", err)
	}
	u.mu.Lock()
	phase, code := u.phase, u.errCode
	u.mu.Unlock()
	if phase != "failed" || code != "install" {
		lock.release()
		t.Fatalf("updater state after lock rejection wrong: phase=%s code=%s", phase, code)
	}
	if st := u.status(); !st.InstallLockBusy {
		lock.release()
		t.Fatalf("status should report install_lock_busy while lock exists")
	}
	lock.release()
}
