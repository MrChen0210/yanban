package main

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func batch11MakeBackupZip(t *testing.T, zipPath string, entries map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func batch11LegacyBackup(t *testing.T, withVersion int) (zipPath string, prefData []byte) {
	t.Helper()
	prefData = []byte(`{"theme":"legacy-blue","legacy":true}`)
	sum := sha256.Sum256(prefData)
	manifest := map[string]any{
		"format": "yanban-user-backup",
		"files": []map[string]any{{
			"path": "preferences.json", "size": len(prefData), "sha256": hex.EncodeToString(sum[:]),
		}},
		"old_manifest_field": "legacy-field-value",
	}
	if withVersion >= 0 {
		manifest["version"] = withVersion
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	zipPath = filepath.Join(t.TempDir(), "legacy-backup.zip")
	batch11MakeBackupZip(t, zipPath, map[string][]byte{
		"manifest.json":         raw,
		"data/preferences.json": prefData,
	})
	return zipPath, prefData
}

func batch11StartHeapSampler() (func() int64, uint64) {
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var maxHeap atomic.Int64
	maxHeap.Store(int64(base.HeapAlloc))
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(2 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				v := int64(m.HeapAlloc)
				for {
					old := maxHeap.Load()
					if v <= old || maxHeap.CompareAndSwap(old, v) {
						break
					}
				}
				return
			case <-tk.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				v := int64(m.HeapAlloc)
				for {
					old := maxHeap.Load()
					if v <= old || maxHeap.CompareAndSwap(old, v) {
						break
					}
				}
			}
		}
	}()
	return func() int64 {
		close(stop)
		<-done
		delta := maxHeap.Load() - int64(base.HeapAlloc)
		if delta < 0 {
			delta = 0
		}
		return delta
	}, base.HeapAlloc
}

func TestBatch11BackupLegacyVersionLargePackageAndDiskPrecheck(t *testing.T) {
	// 1) 旧格式 manifest 兼容：缺 version（按 v1 兼容）、缺 scope/excluded/total_bytes/file_count、含旧未知字段。
	zipLegacy, pref := batch11LegacyBackup(t, -1)
	legacyRoot := t.TempDir()
	legacyEco := &ecosystemService{path: filepath.Join(legacyRoot, "ecosystem-state.json")}
	vres, err := legacyEco.validateUserBackup(zipLegacy)
	if err != nil {
		t.Fatalf("legacy backup validate failed: %v", err)
	}
	vm := vres["manifest"].(backupManifest)
	if !vm.LegacyCompat || !strings.Contains(vm.LegacyNote, "version") || !strings.Contains(vm.LegacyNote, "old_manifest_field") ||
		vm.Version != backupManifestSchema || vm.TotalBytes != int64(len(pref)) || vm.FileCount != 1 {
		t.Fatalf("legacy manifest compat fields wrong: %+v", vm)
	}
	rres, err := legacyEco.restoreUserBackup(zipLegacy)
	if err != nil || !rres.OK || rres.Status != "completed" || rres.RestoredCount != 1 || rres.Manifest == nil || !rres.Manifest.LegacyCompat {
		t.Fatalf("legacy backup restore failed: res=%+v err=%v", rres, err)
	}
	gotPref, err := os.ReadFile(filepath.Join(legacyRoot, "preferences.json"))
	if err != nil || string(gotPref) != string(pref) {
		t.Fatalf("legacy restored file mismatch: %q err=%v", gotPref, err)
	}

	// version=0 也按 v1 兼容；version=2（未来版本）明确拒绝并给出下一步。
	zipV0, _ := batch11LegacyBackup(t, 0)
	ecoV0 := &ecosystemService{path: filepath.Join(t.TempDir(), "ecosystem-state.json")}
	if vr, err := ecoV0.validateUserBackup(zipV0); err != nil {
		t.Fatalf("version=0 legacy backup should validate: %v", err)
	} else if m := vr["manifest"].(backupManifest); !m.LegacyCompat || !strings.Contains(m.LegacyNote, "version=0") {
		t.Fatalf("version=0 legacy compat wrong: %+v", m)
	}
	zipFuture, _ := batch11LegacyBackup(t, 2)
	ecoFuture := &ecosystemService{path: filepath.Join(t.TempDir(), "ecosystem-state.json")}
	_, ferr := ecoFuture.validateUserBackup(zipFuture)
	if ferr == nil || !strings.Contains(ferr.Error(), "backup_version_unsupported") || !strings.Contains(ferr.Error(), "下一步") {
		t.Fatalf("future version should be rejected with next step: %v", ferr)
	}

	// 2) 磁盘空间不足预检：导出与恢复都明确 backup_disk_full，不写半成品/暂存目录。
	origFree := backupFreeSpaceFn
	defer func() { backupFreeSpaceFn = origFree }()
	diskRoot := t.TempDir()
	diskEco := &ecosystemService{path: filepath.Join(diskRoot, "ecosystem-state.json")}
	if err := os.WriteFile(filepath.Join(diskRoot, "preferences.json"), []byte(`{"theme":"disk-check"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	backupFreeSpaceFn = func(string) (int64, error) { return 16, nil }
	outPath := filepath.Join(diskRoot, "out", "disk-check.zip")
	if _, err := diskEco.exportUserBackup(outPath); err == nil || !strings.Contains(err.Error(), "backup_disk_full") {
		t.Fatalf("export should fail disk precheck: %v", err)
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("disk precheck failure must not leave output file")
	}
	if res, err := diskEco.restoreUserBackup(zipLegacy); err == nil || res.ErrorCode != "backup_disk_full" || !strings.Contains(err.Error(), "backup_disk_full") {
		t.Fatalf("restore should fail disk precheck: res=%+v err=%v", res, err)
	}
	entries, _ := os.ReadDir(diskRoot)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".backup-staging-") || strings.HasPrefix(ent.Name(), ".backup-rollback-") {
			t.Fatalf("disk precheck left staging/rollback dir: %s", ent.Name())
		}
	}
	backupFreeSpaceFn = origFree

	// 3) 百 MB 级备份压力：流式导出、校验、恢复，耗时与峰值堆内存有界；用完清理。
	largeRoot := t.TempDir()
	largeEco := &ecosystemService{path: filepath.Join(largeRoot, "ecosystem-state.json")}
	const bigSize = 100 << 20
	blobPath := filepath.Join(largeRoot, "installed-skills", "bigkit", "blob.bin")
	if err := os.MkdirAll(filepath.Dir(blobPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if free, ferr := updatePlatformFreeSpace(largeRoot); ferr == nil && free < 500<<20 {
		t.Fatalf("insufficient disk free for 100MB backup fixture: %d", free)
	}
	f, err := os.Create(blobPath)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256<<10)
	block := make([]byte, 1<<20)
	var x uint64 = 0x9e3779b97f4a7c15
	writtenTotal := 0
	for writtenTotal < bigSize {
		for i := 0; i < len(block); i += 8 {
			x ^= x << 13
			x ^= x >> 7
			x ^= x << 17
			block[i] = byte(x)
			block[i+1] = byte(x >> 8)
			block[i+2] = byte(x >> 16)
			block[i+3] = byte(x >> 24)
			block[i+4] = byte(x >> 32)
			block[i+5] = byte(x >> 40)
			block[i+6] = byte(x >> 48)
			block[i+7] = byte(x >> 56)
		}
		toWrite := bigSize - writtenTotal
		if toWrite > len(block) {
			toWrite = len(block)
		}
		if _, err := bw.Write(block[:toWrite]); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		writtenTotal += toWrite
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	beforeSHA, beforeSize, err := backupHashFile(blobPath)
	if err != nil || beforeSize != bigSize {
		t.Fatalf("big fixture hash failed: size=%d err=%v", beforeSize, err)
	}

	largeZip := filepath.Join(t.TempDir(), "big-backup.zip")
	stopExport, _ := batch11StartHeapSampler()
	exportStart := time.Now()
	exp, err := largeEco.exportUserBackup(largeZip)
	exportDur := time.Since(exportStart)
	exportHeap := stopExport()
	if err != nil {
		t.Fatalf("large export failed: %v", err)
	}
	if exp["ok"] != true || exp["file_count"] != 1 {
		t.Fatalf("large export response wrong: %+v", exp)
	}
	zipInfo, err := os.Stat(largeZip)
	if err != nil || zipInfo.Size() <= 0 || zipInfo.Size() > backupMaxPackageBytes {
		t.Fatalf("large zip size wrong: info=%v err=%v", zipInfo, err)
	}
	t.Logf("large backup export: 100MB -> zip %d bytes in %v, peak_heap_delta=%d bytes", zipInfo.Size(), exportDur, exportHeap)
	if exportHeap >= 80<<20 {
		t.Fatalf("export heap peak not bounded (loaded whole file?): %d bytes", exportHeap)
	}

	stopValidate, _ := batch11StartHeapSampler()
	validateStart := time.Now()
	vr, err := largeEco.validateUserBackup(largeZip)
	validateDur := time.Since(validateStart)
	validateHeap := stopValidate()
	if err != nil || vr["valid"] != true {
		t.Fatalf("large validate failed: %v res=%+v", err, vr)
	}
	t.Logf("large backup validate: %v, peak_heap_delta=%d bytes", validateDur, validateHeap)
	if validateHeap >= 80<<20 {
		t.Fatalf("validate heap peak not bounded: %d bytes", validateHeap)
	}

	restoreRoot := t.TempDir()
	defer func() {
		_ = os.RemoveAll(largeRoot)
		_ = os.RemoveAll(restoreRoot)
		_ = os.RemoveAll(filepath.Dir(largeZip))
	}()
	restoreEco := &ecosystemService{path: filepath.Join(restoreRoot, "ecosystem-state.json")}
	stopRestore, _ := batch11StartHeapSampler()
	restoreStart := time.Now()
	rr, err := restoreEco.restoreUserBackup(largeZip)
	restoreDur := time.Since(restoreStart)
	restoreHeap := stopRestore()
	if err != nil || !rr.OK || rr.Status != "completed" || rr.RestoredCount != 1 {
		t.Fatalf("large restore failed: res=%+v err=%v", rr, err)
	}
	t.Logf("large backup restore: %v, peak_heap_delta=%d bytes", restoreDur, restoreHeap)
	if restoreHeap >= 80<<20 {
		t.Fatalf("restore heap peak not bounded (loaded whole file?): %d bytes", restoreHeap)
	}
	restoredPath := filepath.Join(restoreRoot, "installed-skills", "bigkit", "blob.bin")
	afterSHA, afterSize, err := backupHashFile(restoredPath)
	if err != nil || afterSize != bigSize || afterSHA != beforeSHA {
		t.Fatalf("restored big file mismatch: size=%d sha=%s err=%v", afterSize, afterSHA, err)
	}
	// 清理大产物，避免占用磁盘。
	_ = os.Remove(largeZip)
	_ = os.RemoveAll(largeRoot)
	_ = os.RemoveAll(restoreRoot)
}
