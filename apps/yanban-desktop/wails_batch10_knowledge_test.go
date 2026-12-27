package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func batch10WriteBigTextFixture(t *testing.T, path string, targetBytes int64) int64 {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	bw := bufio.NewWriterSize(f, 256<<10)
	var written int64
	para := "水文地质调查段落：地下水氟含量、补给路径与水质评价用于大文件流式导入验证。"
	line := []byte(para + "\n")
	for written < targetBytes {
		if _, err := bw.Write(line); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		written += int64(len(line))
		if written%(64<<10) < int64(len(line)) {
			if _, err := bw.Write([]byte("\n")); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			written++
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return written
}

func batch10KnowledgeImportStatus(t *testing.T, s *knowledgeStore, jobID string) knowledgeImportJob {
	t.Helper()
	w := knowledgeCall(t, s, map[string]any{"action": "import_status", "job_id": jobID})
	var out struct {
		OK  bool               `json:"ok"`
		Job knowledgeImportJob `json:"job"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("import_status failed: %d %s", w.Code, w.Body)
	}
	return out.Job
}

func batch10WaitKnowledgeJob(t *testing.T, s *knowledgeStore, jobID string, timeout time.Duration) knowledgeImportJob {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last knowledgeImportJob
	for time.Now().Before(deadline) {
		last = batch10KnowledgeImportStatus(t, s, jobID)
		if last.State == "completed" || last.State == "failed" || last.State == "canceled" {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("knowledge import job %s did not finish: %+v", jobID, last)
	return last
}

func TestBatch10KnowledgeLargeStreamingCancelConcurrentAndRetry(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "large-24mb.txt")
	bigSize := batch10WriteBigTextFixture(t, bigPath, 24<<20)
	if bigSize < 24<<20 || bigSize > 25<<20 {
		t.Fatalf("large fixture size unexpected: %d", bigSize)
	}
	wantSHA, _, _ := backupHashFile(bigPath)

	// 1) 流式解析大文件：64KB 分块读取进度递增、哈希一致、不一次性读取原始整块。
	var progressCalls int
	var lastProcessed int64
	parsed, shaHex, readSize, pe := knowledgeParseTextFileStream(context.Background(), bigPath, bigSize, func(n int64) {
		progressCalls++
		lastProcessed = n
	})
	if pe != nil {
		t.Fatalf("stream parse large text failed: %+v", pe)
	}
	if shaHex != wantSHA || readSize != bigSize || lastProcessed != bigSize || progressCalls < 100 || len(parsed.Blocks) == 0 {
		t.Fatalf("stream parse stats wrong: sha=%s size=%d last=%d calls=%d blocks=%d", shaHex, readSize, lastProcessed, progressCalls, len(parsed.Blocks))
	}

	// 流式取消：解析过程中取消立即返回 canceled，不再读完整个大文件。
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, _, _, pe = knowledgeParseTextFileStream(ctx, bigPath, bigSize, func(n int64) {
		calls++
		if calls == 20 {
			cancel()
		}
	})
	if pe == nil || pe.code != "canceled" {
		t.Fatalf("stream cancel must return canceled: %+v", pe)
	}

	// 2) 异步导入大文件：进度字段真实（processed/total/phase），取消后不留下半成品索引。
	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	var once sync.Once
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	phases := map[string]bool{}
	var progressSamples []int64
	store.importHook = func(jobID, phase string, processed, total int64) {
		mu.Lock()
		phases[phase] = true
		if phase == "reading" && processed > 0 {
			progressSamples = append(progressSamples, processed)
		}
		mu.Unlock()
		if phase == "reading" && processed >= 1<<20 && total == bigSize {
			once.Do(func() {
				close(started)
				<-release
			})
		}
	}
	w := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": bigPath})
	if w.Code != 200 {
		t.Fatalf("import_start big failed: %d %s", w.Code, w.Body)
	}
	var startOut struct {
		OK    bool               `json:"ok"`
		JobID string             `json:"job_id"`
		Job   knowledgeImportJob `json:"job"`
	}
	if json.Unmarshal(w.Body.Bytes(), &startOut) != nil || !startOut.OK || startOut.JobID == "" || startOut.Job.TotalBytes != bigSize {
		t.Fatalf("import_start response wrong: %s", w.Body)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("large import did not reach reading progress")
	}
	cancelDone := make(chan struct {
		job knowledgeImportJob
		err error
	}, 1)
	go func() {
		j, e := store.cancelKnowledgeImportJob(startOut.JobID)
		cancelDone <- struct {
			job knowledgeImportJob
			err error
		}{j, e}
	}()
	time.Sleep(80 * time.Millisecond)
	close(release)
	var cr struct {
		job knowledgeImportJob
		err error
	}
	select {
	case cr = <-cancelDone:
	case <-time.After(15 * time.Second):
		t.Fatal("cancel big import timeout")
	}
	if cr.err != nil || cr.job.State != "canceled" || cr.job.ErrorCode != "canceled" || cr.job.Phase != "done" {
		t.Fatalf("canceled job contract wrong: %+v err=%v", cr.job, cr.err)
	}
	if cr.job.ProcessedBytes <= 0 || cr.job.ProcessedBytes >= cr.job.TotalBytes {
		t.Fatalf("canceled progress not real: %+v", cr.job)
	}
	if docs, err := store.read(); err != nil || len(docs) != 0 {
		t.Fatalf("canceled import left partial documents: len=%d err=%v", len(docs), err)
	}
	if status := batch10KnowledgeImportStatus(t, store, startOut.JobID); status.State != "canceled" {
		t.Fatalf("canceled status not persisted in job table: %+v", status)
	}
	mu.Lock()
	if !phases["reading"] || progressSamples[0] <= 0 {
		t.Fatalf("reading progress phases missing: %v samples=%v", phases, progressSamples)
	}
	mu.Unlock()
	store.importHook = nil

	// 3) 并发导入同一文件幂等去重 + 进度阶段完整：阻塞首个 job 的 reading，再并发启动第二个 job。
	smallPath := filepath.Join(dir, "concurrent-note.md")
	smallBody := strings.Repeat("# 水文记录\n\n地下水氟含量监测与除氟治理方案说明段落。\n\n", 500)
	if err := os.WriteFile(smallPath, []byte(smallBody), 0o600); err != nil {
		t.Fatal(err)
	}
	smallSize := int64(len(smallBody))
	var blockOnce sync.Once
	blocked := make(chan struct{})
	unblock := make(chan struct{})
	var phaseMu sync.Mutex
	allPhases := map[string]bool{}
	smallCount := 0
	store.importHook = func(jobID, phase string, processed, total int64) {
		phaseMu.Lock()
		allPhases[phase] = true
		phaseMu.Unlock()
		if phase == "reading" && processed > 0 && smallCount == 0 {
			smallCount++
			blockOnce.Do(func() {
				close(blocked)
				<-unblock
			})
		}
	}
	w1 := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": smallPath})
	if w1.Code != 200 {
		t.Fatalf("import_start #1 failed: %d %s", w1.Code, w1.Body)
	}
	var s1 struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(w1.Body.Bytes(), &s1)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("first concurrent job did not block at reading")
	}
	w2 := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": smallPath})
	if w2.Code != 200 {
		t.Fatalf("import_start #2 failed: %d %s", w2.Code, w2.Body)
	}
	var s2 struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(w2.Body.Bytes(), &s2)
	close(unblock)
	j1 := batch10WaitKnowledgeJob(t, store, s1.JobID, 15*time.Second)
	j2 := batch10WaitKnowledgeJob(t, store, s2.JobID, 15*time.Second)
	store.importHook = nil
	if j1.State != "completed" || j2.State != "completed" {
		t.Fatalf("concurrent jobs failed: j1=%+v j2=%+v", j1, j2)
	}
	if j1.DocumentID == "" || j1.DocumentID != j2.DocumentID {
		t.Fatalf("concurrent jobs not deduped to same doc: j1=%+v j2=%+v", j1, j2)
	}
	if j1.Duplicate == j2.Duplicate {
		t.Fatalf("exactly one concurrent job must be duplicate: j1=%+v j2=%+v", j1, j2)
	}
	if !j1.Reindexed && !j2.Reindexed && j1.Duplicate && j2.Duplicate {
		t.Fatalf("duplicate flags inconsistent: %+v %+v", j1, j2)
	}
	readyJob := j1
	if j1.Duplicate {
		readyJob = j2
	}
	if readyJob.TotalBytes != smallSize || readyJob.ProcessedBytes != smallSize || readyJob.Percent != 100 || readyJob.ChunkCount == 0 {
		t.Fatalf("completed progress fields wrong: %+v", readyJob)
	}
	phaseMu.Lock()
	for _, want := range []string{"reading", "parsing", "chunking", "indexing", "done"} {
		if !allPhases[want] {
			t.Fatalf("import phase %s missing; got %v", want, allPhases)
		}
	}
	phaseMu.Unlock()
	docs, err := store.read()
	if err != nil || len(docs) != 1 || docs[0].Status != "ready" || docs[0].ChunkCount == 0 {
		t.Fatalf("concurrent same-file import must keep one ready doc: %+v err=%v", docs, err)
	}

	// 4) 失败可重试且不重复计数：坏 UTF-8 导入失败落一条 failed；重试仍只一条；修好后原地变 ready。
	badPath := filepath.Join(dir, "retry-file.txt")
	if err := os.WriteFile(badPath, []byte{0xff, 0xfe, 0x80, 0x81}, 0o600); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		wb := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": badPath})
		if wb.Code != 200 {
			t.Fatalf("bad import_start attempt %d: %d %s", attempt, wb.Code, wb.Body)
		}
		var sb struct {
			JobID string `json:"job_id"`
		}
		_ = json.Unmarshal(wb.Body.Bytes(), &sb)
		jb := batch10WaitKnowledgeJob(t, store, sb.JobID, 10*time.Second)
		if jb.State != "failed" || jb.ErrorCode != "encoding" {
			t.Fatalf("bad utf8 import attempt %d should fail encoding: %+v", attempt, jb)
		}
	}
	docs, _ = store.read()
	failedCount := 0
	for _, d := range docs {
		if d.Name == "retry-file.txt" && d.Status == "failed" {
			failedCount++
		}
	}
	if len(docs) != 2 || failedCount != 1 {
		t.Fatalf("failed retry must not duplicate count: docs=%d failed=%d", len(docs), failedCount)
	}
	if err := os.WriteFile(badPath, []byte("修复后的 UTF-8 文本：地下水氟含量恢复正常，可以检索。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wfix := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": badPath})
	var sfix struct {
		JobID string `json:"job_id"`
	}
	_ = json.Unmarshal(wfix.Body.Bytes(), &sfix)
	jfix := batch10WaitKnowledgeJob(t, store, sfix.JobID, 10*time.Second)
	if wfix.Code != 200 || jfix.State != "completed" || jfix.DocumentID == "" || jfix.ChunkCount == 0 {
		t.Fatalf("repaired retry should complete: %+v", jfix)
	}
	docs, _ = store.read()
	if len(docs) != 2 {
		t.Fatalf("repaired retry must update same doc, not add new: count=%d", len(docs))
	}
	foundReady := false
	for _, d := range docs {
		if d.Name == "retry-file.txt" {
			if d.Status != "ready" || d.ChunkCount == 0 {
				t.Fatalf("repaired doc not ready: %+v", d)
			}
			foundReady = true
		}
	}
	if !foundReady {
		t.Fatal("repaired doc missing")
	}

	// 5) 磁盘剩余空间不足预检：明确 disk_full，不创建任务/不落文档/不假下载。
	oldFree := knowledgeFreeSpaceFn
	knowledgeFreeSpaceFn = func(string) (int64, error) { return 1024, nil }
	beforeDocs, _ := store.read()
	wfull := knowledgeCall(t, store, map[string]any{"action": "import_start", "path": smallPath})
	syncFull := knowledgeCall(t, store, map[string]any{"action": "import", "path": smallPath})
	knowledgeFreeSpaceFn = oldFree
	if wfull.Code != 507 || !strings.Contains(wfull.Body.String(), "disk_full") {
		t.Fatalf("async disk precheck wrong: %d %s", wfull.Code, wfull.Body)
	}
	if syncFull.Code != 507 || !strings.Contains(syncFull.Body.String(), "disk_full") {
		t.Fatalf("sync disk precheck wrong: %d %s", syncFull.Code, syncFull.Body)
	}
	afterDocs, _ := store.read()
	if len(afterDocs) != len(beforeDocs) {
		t.Fatalf("disk_full import changed documents: before=%d after=%d", len(beforeDocs), len(afterDocs))
	}
	// 确保测试大文件与大索引清理（t.TempDir 自动清理；此处先删除大文件释放空间）。
	_ = os.Remove(bigPath)
}

func TestBatch10KnowledgeSyncStreamingPathKeepsContract(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stream-sync.txt")
	content := "第一段：地下水氟。\n\n第二段：除氟治理，含 UTF-8 中文。\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	w := knowledgeCall(t, s, map[string]any{"action": "import", "path": path})
	if w.Code != 200 {
		t.Fatalf("sync streaming text import failed: %d %s", w.Code, w.Body)
	}
	var resp struct {
		Document  knowledgeDoc `json:"document"`
		Duplicate bool         `json:"duplicate"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Document.Status != "ready" || resp.Document.Kind != "text" || resp.Document.ChunkCount == 0 {
		t.Fatalf("sync streaming response wrong: %s", w.Body)
	}
	// 同内容再导入应 duplicate。
	w2 := knowledgeCall(t, s, map[string]any{"action": "import", "path": path})
	if w2.Code != 200 || !bytes.Contains(w2.Body.Bytes(), []byte(`"duplicate":true`)) {
		t.Fatalf("sync duplicate detection regressed: %d %s", w2.Code, w2.Body)
	}
}
