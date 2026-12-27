package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBatch13KnowledgeBodyMultiprocessMergeAndLockTimeout(t *testing.T) {
	dir := t.TempDir()
	const procs, perProc = 4, 4
	total := procs * perProc
	base := filepath.Join(dir, "imports")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	var allFiles []string
	for p := 0; p < procs; p++ {
		for i := 0; i < perProc; i++ {
			name := fmt.Sprintf("b13_p%d_%d.txt", p, i)
			path := filepath.Join(base, name)
			content := fmt.Sprintf("知识库文档体多进程合并夹具 %s\n%s\n引用偏移校验内容：地下水氟含量监测。\n", name, strings.Repeat("样本数据段落 ", 30))
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			allFiles = append(allFiles, path)
		}
	}
	var spawns []*batch12Spawned
	for p := 0; p < procs; p++ {
		group := allFiles[p*perProc : (p+1)*perProc]
		resPath := filepath.Join(dir, fmt.Sprintf("helper-result-%d.json", p))
		logPath := filepath.Join(dir, fmt.Sprintf("helper-%d.log", p))
		marker := filepath.Join(dir, fmt.Sprintf("helper-marker-%d.pid", p))
		cmd, waitCh := batch12SpawnTestHelper(t, "TestBatch12KnowledgeMultiprocessHelper", []string{
			"YANBAN_B12_KM_MODE=write",
			"YANBAN_B12_KM_DIR=" + dir,
			"YANBAN_B12_KM_FILES=" + strings.Join(group, "|"),
			"YANBAN_B12_KM_MARKER=" + marker,
			"YANBAN_B12_KM_RESULT=" + resPath,
		}, logPath)
		spawns = append(spawns, &batch12Spawned{cmd: cmd, waitCh: waitCh, logPath: logPath, resPath: resPath, marker: marker})
	}
	deadline := time.Now().Add(50 * time.Second)
	for i, h := range spawns {
		remain := time.Until(deadline)
		if remain <= 0 {
			batch12KillOwnedHelper(t, h)
			t.Fatalf("knowledge body helper %d timeout", i)
		}
		select {
		case err := <-h.waitCh:
			if err != nil {
				raw, _ := os.ReadFile(h.logPath)
				rraw, _ := os.ReadFile(h.resPath)
				t.Fatalf("knowledge body helper %d failed: %v log=%s result=%s", i, err, raw, rraw)
			}
		case <-time.After(remain):
			batch12KillOwnedHelper(t, h)
			t.Fatalf("knowledge body helper %d timeout", i)
		}
	}
	// 4 子进程 × 4 文件 = 16 篇文档，doc id 唯一、不丢、JSON 合法。
	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	docs, err := store.read()
	if err != nil {
		t.Fatalf("read merged knowledge.json: %v", err)
	}
	if len(docs) != total {
		t.Fatalf("knowledge.json lost docs: got %d want %d", len(docs), total)
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, doc := range docs {
		if ids[doc.ID] || names[doc.Name] || doc.Status != "ready" || len(doc.Chunks) == 0 || doc.Content == "" {
			t.Fatalf("merged doc invalid/duplicate: id=%s name=%s status=%s chunks=%d", doc.ID, doc.Name, doc.Status, len(doc.Chunks))
		}
		ids[doc.ID], names[doc.Name] = true, true
		// 引用偏移可回溯原文：首块 source_text 必须等于原块文本。
		ch := doc.Chunks[0]
		src, ok := knowledgeChunkSourceText(doc, ch)
		if !ok || src != ch.Text || ch.OffsetEnd <= ch.OffsetStart || !strings.Contains(doc.Content, ch.Text) {
			t.Fatalf("doc %s chunk offset/citation broken: ok=%v chunk=%q src=%q", doc.Name, ok, ch.Text, src)
		}
	}
	// 原始 JSON 必须能重新 unmarshal 且不含损坏/重复项。
	raw, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	var rawDocs []knowledgeDoc
	if err := json.Unmarshal(raw, &rawDocs); err != nil {
		t.Fatalf("merged knowledge.json invalid JSON: %v", err)
	}
	if len(rawDocs) != total {
		t.Fatalf("raw merged count=%d want %d", len(rawDocs), total)
	}
	t.Logf("knowledge body multiprocess merge OK: 4 procs x 4 files = %d docs, valid JSON, offsets verified", len(docs))

	// 删除墓碑语义：旧进程陈旧快照不能复活已删除文档；同 ID 较新写入胜。
	convID := docs[0].ID
	stale := docs[0]
	if ok, err := store.deleteLibrary(convID); err != nil || !ok {
		t.Fatalf("deleteLibrary: ok=%v err=%v", ok, err)
	}
	if active, _ := store.read(); len(active) != total-1 {
		t.Fatalf("deleted doc still active: %d", len(active))
	}
	// 模拟旧进程把删除前读到的旧快照写回（UpdatedAtMS 较旧）——不得复活。
	if err := store.write([]knowledgeDoc{stale}); err != nil {
		t.Fatalf("stale write: %v", err)
	}
	active, _ := store.read()
	for _, d := range active {
		if d.ID == convID {
			t.Fatal("tombstone was resurrected by stale process snapshot")
		}
	}
	// 同 ID 较新写入（UpdatedAtMS 晚于墓碑）允许恢复；同时间墓碑胜。
	rawAll, _ := store.readRaw()
	var tomb knowledgeDoc
	for _, d := range rawAll {
		if d.ID == convID && knowledgeTombstone(d) {
			tomb = d
		}
	}
	if tomb.ID == "" {
		t.Fatal("tombstone record not persisted in knowledge.json")
	}
	sameTime := stale
	sameTime.UpdatedAtMS = tomb.UpdatedAtMS
	_ = store.write([]knowledgeDoc{sameTime})
	if active, _ := store.read(); len(active) != total-1 {
		t.Fatalf("tie timestamp resurrected deleted doc: %d", len(active))
	}
	newer := stale
	newer.UpdatedAtMS = tomb.UpdatedAtMS + 1
	newer.Content = "重新导入的新版本内容"
	_ = store.write([]knowledgeDoc{newer})
	active, _ = store.read()
	foundNew := false
	for _, d := range active {
		if d.ID == convID && d.Status == "ready" && d.Content == "重新导入的新版本内容" {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatal("newer write after tombstone was not accepted")
	}

	// 跨进程文件锁超时：另一受控子进程占住 knowledge.json.lock；明确返回 knowledge_lock_timeout，HTTP 409。
	lockDir := t.TempDir()
	lockStore := &knowledgeStore{path: filepath.Join(lockDir, "knowledge.json")}
	seed := knowledgeDoc{ID: "00112233445566778899aabbccddeeff", Name: "锁测试", Kind: "text", Status: "ready",
		Created: 1798300000000, UpdatedAtMS: 1798300000000, Content: "内容", ChunkCount: 1,
		Chunks: []knowledgeChunk{{ID: "00112233445566778899aabbccddeeff:0", DocID: "00112233445566778899aabbccddeeff", Index: 0, Text: "内容", OffsetEnd: len("内容")}}}
	if err := lockStore.write([]knowledgeDoc{seed}); err != nil {
		t.Fatal(err)
	}
	lockLog := filepath.Join(lockDir, "lock-helper.log")
	lockMarker := filepath.Join(lockDir, "lock-helper.pid")
	lcmd, lwait := batch12SpawnTestHelper(t, "TestBatch13KnowledgeBodyLockHelper", []string{
		"YANBAN_B13_KB_DIR=" + lockDir, "YANBAN_B13_KB_MARKER=" + lockMarker,
	}, lockLog)
	pid := batch12WaitPIDMarker(t, lcmd, lwait, lockMarker, lockLog, 10*time.Second)
	oldTimeout := knowledgeWriteLockTimeout
	knowledgeWriteLockTimeout = 250 * time.Millisecond
	defer func() { knowledgeWriteLockTimeout = oldTimeout }()
	err = lockStore.write([]knowledgeDoc{seed})
	if !errors.Is(err, errKnowledgeLockTimeout) || !strings.Contains(err.Error(), "knowledge_lock_timeout") {
		t.Fatalf("lock timeout error wrong: %v", err)
	}
	// HTTP delete 路径：409 + code=knowledge_lock_timeout。
	reqBody := `{"action":"delete","id":"` + seed.ID + `"}`
	req := httptest.NewRequest("POST", "/migration/knowledge", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	lockStore.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "knowledge_lock_timeout") {
		t.Fatalf("HTTP lock timeout should 409 knowledge_lock_timeout: %d %s", rec.Code, rec.Body.String())
	}
	// 核对命令行后只杀本测试 helper。
	batch12VerifyChildAndKill(t, pid, "TestBatch13KnowledgeBodyLockHelper")
	knowledgeWriteLockTimeout = oldTimeout
	// 锁释放后重试成功（删除落墓碑）。
	req = httptest.NewRequest("POST", "/migration/knowledge", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	lockStore.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry delete after lock release failed: %d %s", rec.Code, rec.Body.String())
	}
	if active, _ := lockStore.read(); len(active) != 0 {
		t.Fatalf("doc still active after delete retry: %d", len(active))
	}
	t.Logf("knowledge lock timeout verified: direct=knowledge_lock_timeout http=409 retry_after_release=ok helper_pid=%d", pid)
}

// TestBatch13KnowledgeBodyLockHelper 受控子进程：占住 knowledge.json.lock 并写 PID marker。
func TestBatch13KnowledgeBodyLockHelper(t *testing.T) {
	dir := os.Getenv("YANBAN_B13_KB_DIR")
	if dir == "" {
		return
	}
	marker := os.Getenv("YANBAN_B13_KB_MARKER")
	unlock, err := durableAcquireFileLock(filepath.Join(dir, "knowledge.json"), 10*time.Second)
	if err != nil {
		_ = os.WriteFile(marker, []byte("error"), 0o600)
		os.Exit(2)
	}
	_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
	time.Sleep(10 * time.Minute)
	unlock()
}

func batch13LongNestedPath(t *testing.T, base string, depth int) string {
	t.Helper()
	p := base
	for i := 0; i < depth; i++ {
		p = filepath.Join(p, fmt.Sprintf("中文超长嵌套目录第%02d层测试数据文件", i))
	}
	if utf8.RuneCountInString(p) <= 300 || len(p) <= 300 {
		t.Fatalf("fixture path not long enough: runes=%d bytes=%d path=%s", utf8.RuneCountInString(p), len(p), p)
	}
	return p
}

func TestBatch13LongChinesePathsBackupKnowledgeArtifact(t *testing.T) {
	base := t.TempDir()
	// 1) 备份导出/恢复：installed-skills/** 允许白名单内的 >300 字符中文嵌套路径。
	dataRoot := filepath.Join(base, "data")
	longRelDir := batch13LongNestedPath(t, "installed-skills", 18)
	longDir := filepath.Join(dataRoot, filepath.FromSlash(longRelDir))
	if err := os.MkdirAll(longDir, 0o700); err != nil {
		t.Fatalf("mkdir long backup dir: %v", err)
	}
	longFile := filepath.Join(longDir, "说明 文件.md")
	if err := os.WriteFile(longFile, []byte("中文长路径备份内容 B13-LONG-BACKUP"), 0o600); err != nil {
		t.Fatalf("write long backup file: %v", err)
	}
	if utf8.RuneCountInString(longFile) <= 300 {
		t.Fatalf("backup file path not >300 runes: %d", utf8.RuneCountInString(longFile))
	}
	eco := newEcosystemService(dataRoot,
		&expertStore{path: filepath.Join(dataRoot, "experts-state.json")},
		&connectorStore{path: filepath.Join(dataRoot, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dataRoot, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dataRoot, "installed-skills")})
	outZip := filepath.Join(base, "long-backup.zip")
	exp, err := eco.exportUserBackup(outZip)
	if err != nil {
		t.Fatalf("backup export long path failed: %v", err)
	}
	manifest := exp["manifest"].(backupManifest)
	foundLong := false
	longRelSlash := filepath.ToSlash(filepath.Join(longRelDir, "说明 文件.md"))
	for _, f := range manifest.Files {
		if f.Path == longRelSlash {
			foundLong = true
		}
	}
	if !foundLong {
		t.Fatalf("long path missing from backup manifest: %+v", manifest.Files)
	}
	// 修改源文件确认恢复真的写回备份内容。
	if err := os.WriteFile(longFile, []byte("MUTATED"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := eco.restoreUserBackup(outZip)
	if err != nil || !res.OK || res.Status != "completed" {
		t.Fatalf("backup restore long path failed: res=%+v err=%v", res, err)
	}
	got, err := os.ReadFile(longFile)
	if err != nil || string(got) != "中文长路径备份内容 B13-LONG-BACKUP" {
		t.Fatalf("restored long path content wrong: %q err=%v", got, err)
	}
	t.Logf("long path backup verified: abs_runes=%d abs_bytes=%d rel_bytes=%d", utf8.RuneCountInString(longFile), len(longFile), len(longRelSlash))
	// 清理长路径残留并确认可删除。
	if err := os.RemoveAll(longDir); err != nil {
		t.Fatalf("remove long backup dir failed: %v", err)
	}
	if _, err := os.Stat(longDir); !os.IsNotExist(err) {
		t.Fatalf("long backup dir residue remains: %v", err)
	}

	// 2) 知识库导入：从 >300 字符中文嵌套路径导入真实文本并校验引用偏移。
	kLongDir := batch13LongNestedPath(t, filepath.Join(base, "kinput"), 18)
	if err := os.MkdirAll(kLongDir, 0o700); err != nil {
		t.Fatalf("mkdir long knowledge input: %v", err)
	}
	kFile := filepath.Join(kLongDir, "水质记录.txt")
	kContent := "长路径知识库导入测试\n地下水氟含量为 1.6 mg/L，超过标准限值，需要分析成因并给出风险评价建议。\n"
	if err := os.WriteFile(kFile, []byte(kContent), 0o600); err != nil {
		t.Fatalf("write long knowledge file: %v", err)
	}
	if utf8.RuneCountInString(kFile) <= 300 {
		t.Fatalf("knowledge input path not >300 runes: %d", utf8.RuneCountInString(kFile))
	}
	ks := &knowledgeStore{path: filepath.Join(base, "kdata", "knowledge.json")}
	if err := os.MkdirAll(filepath.Dir(ks.path), 0o700); err != nil {
		t.Fatal(err)
	}
	doc, dup, status, msg, err := ks.importLibrary("", "", kFile, "")
	if err != nil || dup || status != http.StatusOK || doc.ID == "" || doc.Name != "水质记录.txt" {
		t.Fatalf("knowledge import long path failed: doc=%+v dup=%v status=%d msg=%s err=%v", doc, dup, status, msg, err)
	}
	allDocs, err := ks.read()
	if err != nil || len(allDocs) != 1 || len(allDocs[0].Chunks) == 0 {
		t.Fatalf("knowledge read after long path import failed: %v docs=%d", err, len(allDocs))
	}
	ch := allDocs[0].Chunks[0]
	src, ok := knowledgeChunkSourceText(allDocs[0], ch)
	if !ok || src != ch.Text || !strings.Contains(allDocs[0].Content, "地下水氟含量为 1.6 mg/L") {
		t.Fatalf("long path knowledge citation broken: ok=%v src=%q", ok, src)
	}
	hits, err := ks.searchLibrary("地下水氟含量", 5)
	if err != nil || len(hits) == 0 || hits[0].DocID != doc.ID {
		t.Fatalf("search after long path import failed: hits=%+v err=%v", hits, err)
	}
	t.Logf("long path knowledge import verified: abs_runes=%d chunks=%d hit=%s", utf8.RuneCountInString(kFile), len(allDocs[0].Chunks), hits[0].ChunkID)
	if err := os.RemoveAll(kLongDir); err != nil {
		t.Fatalf("remove long knowledge input dir failed: %v", err)
	}
	if _, err := os.Stat(kLongDir); !os.IsNotExist(err) {
		t.Fatalf("long knowledge input residue remains: %v", err)
	}

	// 3) 产物落盘：导出到 >300 字符中文嵌套目录。
	aDir := filepath.Join(base, "adata")
	if err := os.MkdirAll(aDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ast := &artifactStore{path: filepath.Join(aDir, "artifacts.json")}
	art := artifact{
		ID: "00112233445566778899aabbccddeeff", Title: "长路径导出报告", Kind: "text",
		Created: 1798300000000, Updated: 1798300000000,
		Versions: []artifactVersion{{Content: "产物长路径导出内容 B13-ARTIFACT", Created: 1798300000000, Version: 1}},
	}
	if err := ast.write([]artifact{art}); err != nil {
		t.Fatal(err)
	}
	longExportDir := batch13LongNestedPath(t, filepath.Join(base, "aexport"), 18)
	if utf8.RuneCountInString(longExportDir) <= 300 {
		t.Fatalf("artifact export dir not >300 runes: %d", utf8.RuneCountInString(longExportDir))
	}
	body := mustJSONString(map[string]any{"action": "export", "id": art.ID, "dir": longExportDir})
	req := httptest.NewRequest("POST", "/migration/artifacts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ast.middleware(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("artifact long path export failed: %d %s", rec.Code, rec.Body.String())
	}
	var expOut struct {
		OK       bool   `json:"ok"`
		Path     string `json:"path"`
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &expOut); err != nil || !expOut.OK || expOut.Path == "" {
		t.Fatalf("artifact export response invalid: %v %s", err, rec.Body.String())
	}
	raw, err := os.ReadFile(expOut.Path)
	if err != nil || string(raw) != "产物长路径导出内容 B13-ARTIFACT" {
		t.Fatalf("artifact long path export content wrong: %q err=%v", raw, err)
	}
	if utf8.RuneCountInString(expOut.Path) <= 300 {
		t.Fatalf("artifact exported path not >300 runes: %d", utf8.RuneCountInString(expOut.Path))
	}
	t.Logf("long path artifact export verified: abs_runes=%d filename=%s", utf8.RuneCountInString(expOut.Path), expOut.Filename)
	if err := os.RemoveAll(longExportDir); err != nil {
		t.Fatalf("remove long artifact export dir failed: %v", err)
	}
	if _, err := os.Stat(longExportDir); !os.IsNotExist(err) {
		t.Fatalf("long artifact export residue remains: %v", err)
	}
}

func TestBatch13BackupWriteFailureNoPartialRollbackRetry(t *testing.T) {
	base := t.TempDir()
	dataRoot := filepath.Join(base, "data")
	mustWrite := func(rel, content string) {
		p := filepath.Join(dataRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("preferences.json", `{"theme":"old-pref"}`)
	mustWrite("installed-skills/demo/SKILL.md", "OLD-SKILL-CONTENT")
	mustWrite("conversations.json", "[]")
	eco := newEcosystemService(dataRoot,
		&expertStore{path: filepath.Join(dataRoot, "experts-state.json")},
		&connectorStore{path: filepath.Join(dataRoot, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dataRoot, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dataRoot, "installed-skills")})

	// 1) 导出中途磁盘满（真实 errno 112）→ backup_disk_full，无半成品输出、无临时文件残留。
	outDir := filepath.Join(base, "out")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(outDir, "full-fail.zip")
	eco.backupExportHook = func(rel string, index int) error {
		if index == 1 {
			return syscall.Errno(112)
		}
		return nil
	}
	_, err := eco.exportUserBackup(outPath)
	if err == nil || !strings.Contains(err.Error(), "backup_disk_full") {
		t.Fatalf("export disk full should return backup_disk_full: %v", err)
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatalf("failed export left output file: %v", statErr)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Fatalf("failed export left temp files: %v", entries)
	}
	// 2) 导出中途只读/权限拒绝（Errno 5）→ backup_permission_denied，无半成品。
	outPathPerm := filepath.Join(outDir, "perm-fail.zip")
	eco.backupExportHook = func(rel string, index int) error {
		if index == 0 {
			return syscall.Errno(5)
		}
		return nil
	}
	_, err = eco.exportUserBackup(outPathPerm)
	if err == nil || !strings.Contains(err.Error(), "backup_permission_denied") {
		t.Fatalf("export permission failure should return backup_permission_denied: %v", err)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Fatalf("failed permission export left files: %v", entries)
	}
	// 3) 去掉注入后重试导出成功（错误状态不残留）。
	eco.backupExportHook = nil
	outOK := filepath.Join(outDir, "ok.zip")
	exp, err := eco.exportUserBackup(outOK)
	if err != nil || exp["ok"] != true {
		t.Fatalf("export retry after failure failed: %v", err)
	}
	// 构造一份将覆盖现有文件的备份包：修改数据后导出到另一个包，作为恢复源。
	mustWrite("preferences.json", `{"theme":"new-pref-from-backup"}`)
	mustWrite("installed-skills/demo/SKILL.md", "NEW-SKILL-FROM-BACKUP")
	srcZip := filepath.Join(outDir, "src-new.zip")
	if _, err := eco.exportUserBackup(srcZip); err != nil {
		t.Fatalf("export source backup: %v", err)
	}
	// 把当前数据恢复回旧值，再测试恢复中途写失败自动回滚。
	mustWrite("preferences.json", `{"theme":"old-pref"}`)
	mustWrite("installed-skills/demo/SKILL.md", "OLD-SKILL-CONTENT")

	// 4) 恢复提交第 2 个文件时磁盘满（真实 errno 112）：回滚成功、旧数据完整、failed_files 准确、无半成品。
	eco.backupCommitHook = func(rel string, committed int) error {
		if committed == 1 {
			return syscall.Errno(112)
		}
		return nil
	}
	res, err := eco.restoreUserBackup(srcZip)
	if err == nil || !strings.Contains(err.Error(), "backup_disk_full") {
		t.Fatalf("restore disk full should return backup_disk_full: err=%v res=%+v", err, res)
	}
	if !res.RolledBack || res.Status != "rolled_back" || res.RollbackBackupDir != "" {
		t.Fatalf("restore failure did not rollback cleanly: %+v", res)
	}
	if len(res.FailedFiles) != 1 || res.FailedFiles[0].ErrorCode != "backup_disk_full" || res.FailedFiles[0].Path == "" {
		t.Fatalf("failed_files inaccurate: %+v", res.FailedFiles)
	}
	if got, _ := os.ReadFile(filepath.Join(dataRoot, "preferences.json")); string(got) != `{"theme":"old-pref"}` {
		t.Fatalf("old preferences corrupted after rollback: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dataRoot, "installed-skills", "demo", "SKILL.md")); string(got) != "OLD-SKILL-CONTENT" {
		t.Fatalf("old skill file corrupted after rollback: %q", got)
	}
	// 5) 权限拒绝路径同样回滚并给出 backup_permission_denied。
	eco.backupCommitHook = func(rel string, committed int) error {
		if committed == 1 {
			return syscall.Errno(5)
		}
		return nil
	}
	res, err = eco.restoreUserBackup(srcZip)
	if err == nil || !strings.Contains(err.Error(), "backup_permission_denied") || !res.RolledBack ||
		len(res.FailedFiles) != 1 || res.FailedFiles[0].ErrorCode != "backup_permission_denied" {
		t.Fatalf("restore permission failure wrong: err=%v res=%+v", err, res)
	}
	if got, _ := os.ReadFile(filepath.Join(dataRoot, "preferences.json")); string(got) != `{"theme":"old-pref"}` {
		t.Fatalf("old preferences corrupted after permission rollback: %q", got)
	}
	// 6) 清除故障注入后重试恢复成功，数据更新为备份内容。
	eco.backupCommitHook = nil
	res, err = eco.restoreUserBackup(srcZip)
	if err != nil || !res.OK || res.Status != "completed" {
		t.Fatalf("restore retry after failure failed: res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dataRoot, "preferences.json")); string(got) != `{"theme":"new-pref-from-backup"}` {
		t.Fatalf("restore retry content wrong: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dataRoot, "installed-skills", "demo", "SKILL.md")); string(got) != "NEW-SKILL-FROM-BACKUP" {
		t.Fatalf("restore retry skill content wrong: %q", got)
	}
	// 无 rollback 残留目录。
	entries, _ := os.ReadDir(dataRoot)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".backup-rollback-") || strings.HasPrefix(e.Name(), ".backup-staging-") {
			t.Fatalf("backup temp residue after success: %s", e.Name())
		}
	}
	_ = errors.Is(err, fs.ErrPermission)
}

func TestBatch13ProbeFilesystemWriteBoundariesAndDesktopControlStillUnavailable(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "probe-root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	eco := newEcosystemService(dir,
		&expertStore{path: filepath.Join(dir, "experts-state.json")},
		&connectorStore{path: filepath.Join(dir, "connectors-state.json"), getenv: func(string) string { return "" }},
		&knowledgeStore{path: filepath.Join(dir, "knowledge.json")},
		&skillInstallStore{root: filepath.Join(dir, "installed-skills")})
	eco.probeRoots = []string{root}
	okRes := mustEcoAction(t, eco, "probe_filesystem_write", mustJSONString(map[string]any{
		"path": filepath.Join(root, "probe-ok.txt"), "content": "安全写探针内容",
	}))
	if okRes["ok"] != true || okRes["written"] != true || okRes["verified"] != true || okRes["created"] != true {
		t.Fatalf("probe_filesystem_write success response wrong: %+v", okRes)
	}
	if raw, _ := os.ReadFile(filepath.Join(root, "probe-ok.txt")); string(raw) != "安全写探针内容" {
		t.Fatalf("probe write content wrong: %q", raw)
	}
	// 不覆盖已有文件；overwrite=true 允许且回读校验。
	if _, e := ecoAction(t, eco, "probe_filesystem_write", mustJSONString(map[string]any{"path": filepath.Join(root, "probe-ok.txt"), "content": "second"})); e == nil {
		t.Fatal("probe write overwrote existing file without overwrite=true")
	}
	ow := mustEcoAction(t, eco, "probe_filesystem_write", mustJSONString(map[string]any{"path": filepath.Join(root, "probe-ok.txt"), "content": "updated", "overwrite": true}))
	wantSum := sha256.Sum256([]byte("updated"))
	if ow["overwritten"] != true || ow["sha256"] != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("overwrite response wrong: %+v", ow)
	}
	// 越界/穿越/UNC/敏感文件名/保留名/超长内容全部拒绝。
	badCases := []map[string]any{
		{"path": filepath.Join(root, "..", "escape.txt"), "content": "x"},
		{"path": filepath.Join(dir, "outside.txt"), "content": "x"},
		{"path": `\\server\share\x.txt`, "content": "x"},
		{"path": filepath.Join(root, "secret.json"), "content": "x"},
		{"path": filepath.Join(root, "id_rsa"), "content": "x"},
		{"path": filepath.Join(root, "CON.txt"), "content": "x"},
		{"path": filepath.Join(root, "sub", "nested.txt"), "content": "x"},
		{"path": filepath.Join(root, "big.txt"), "content": strings.Repeat("a", 4097)},
	}
	for _, args := range badCases {
		if _, e := ecoAction(t, eco, "probe_filesystem_write", mustJSONString(args)); e == nil {
			t.Fatalf("probe write should reject %+v", args)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "outside.txt")); !os.IsNotExist(err) {
		t.Fatal("probe write escaped whitelist")
	}
	// junction/symlink 逃逸：在根内建目录链接指向根外目录，写入必须拒绝。
	outsideDir := filepath.Join(dir, "outside-dir")
	_ = os.MkdirAll(outsideDir, 0o700)
	linkDir := filepath.Join(root, "link-out")
	if batch9LinkDir(t, outsideDir, linkDir) {
		if _, e := ecoAction(t, eco, "probe_filesystem_write", mustJSONString(map[string]any{"path": filepath.Join(linkDir, "evil.txt"), "content": "x"})); e == nil {
			t.Fatal("probe write followed junction/symlink out of root")
		}
		if _, err := os.Stat(filepath.Join(outsideDir, "evil.txt")); !os.IsNotExist(err) {
			t.Fatal("probe write wrote outside through junction")
		}
	} else {
		t.Log("junction creation unsupported on this host; link escape branch skipped (path traversal still covered)")
	}
	// list_actions：probe_filesystem_write implemented；BATCH16 起 desktop_control 已接入真驱动并受权限档约束。
	seen := map[string]string{}
	notes := map[string]string{}
	for _, a := range eco.actions() {
		seen[a["name"].(string)] = fmt.Sprint(a["availability"])
		if n, ok := a["note"].(string); ok {
			notes[a["name"].(string)] = n
		}
	}
	if seen["probe_filesystem_write"] != "implemented" || seen["desktop_control"] != "implemented" {
		t.Fatalf("action availability mismatch: write=%s control=%s", seen["probe_filesystem_write"], seen["desktop_control"])
	}
	if !strings.Contains(notes["desktop_control"], "权限") || !strings.Contains(notes["desktop_control"], "真实") && !strings.Contains(notes["desktop_control"], "真电脑操控") {
		t.Fatalf("desktop_control note should explain permission gate + real driver: %s", notes["desktop_control"])
	}
	// 未知动作必须明确报错（ok=false/error_code=unknown_action），不得假成功。
	if out, handled, e := eco.action("tester", "desktop_control", json.RawMessage(`{"action":"click"}`)); !handled || e != nil {
		t.Fatalf("desktop_control implemented action should be handled: handled=%v err=%v", handled, e)
	} else if m, ok := out.(map[string]any); !ok || m["ok"] != false || (m["error_code"] != "unknown_action" && m["error_code"] != "control_unavailable") {
		t.Fatalf("unknown desktop_control action must fail explicitly: %+v", out)
	}
}

func TestBatch13RedactionSplitSurnameCorpus(t *testing.T) {
	res := evalRedactionCorpus()
	if res.SensitiveMiss != 0 || res.NormalFalsePositive != 0 || res.RoundtripConsistency != res.SensitiveTotal {
		t.Fatalf("redact eval regression: %+v", res)
	}
	if res.SplitSurnameVocabulary != len(redactSplitSurnameWords) || res.SplitSurnameVocabulary < 20 {
		t.Fatalf("split surname vocabulary stat wrong: %+v words=%d", res, len(redactSplitSurnameWords))
	}
	// 敏感样本必遮，正常样本（含单段偏旁）不误报。
	for _, c := range []struct{ in, wantLabel string }{
		{"联系人：木子李", "姓名"}, {"弓长张提交了材料", "姓名"}, {"双口吕参加会议", "姓名"}, {"口天吴，请核对", "姓名"},
	} {
		masked, mapping, err := Redact(c.in)
		if err != nil || len(mapping) == 0 || Restore(masked, mapping) != c.in || !strings.Contains(masked, "["+c.wantLabel+"_") {
			t.Fatalf("split surname not masked: in=%q masked=%q mapping=%v err=%v", c.in, masked, mapping, err)
		}
	}
	for _, in := range []string{"“木子”两个字常见于拆字讲解。", "弓长和双口只是偏旁名称。", "请核对木子旁的写法。"} {
		masked, mapping, err := Redact(in)
		if err != nil || masked != in || len(mapping) != 0 {
			t.Fatalf("normal text false positive: in=%q masked=%q mapping=%v err=%v", in, masked, mapping, err)
		}
	}
	joined := strings.Join(res.Boundaries, " | ")
	if !strings.Contains(joined, "有限词表") || !strings.Contains(joined, "split_surname_vocabulary") {
		t.Fatalf("boundary note missing finite vocabulary boundary: %v", res.Boundaries)
	}
	t.Logf("redact eval batch13: total=%d sensitive=%d hit=%d normal=%d safe=%d fp=%d split_vocab=%d",
		res.Total, res.SensitiveTotal, res.SensitiveHit, res.NormalTotal, res.NormalSafe, res.NormalFalsePositive, res.SplitSurnameVocabulary)
}