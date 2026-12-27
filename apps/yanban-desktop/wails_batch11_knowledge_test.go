package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func batch11WaitJob(t *testing.T, s *knowledgeStore, jobID string, timeout time.Duration) knowledgeImportJob {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last knowledgeImportJob
	for time.Now().Before(deadline) {
		last = batch10KnowledgeImportStatus(t, s, jobID)
		if last.State == "completed" || last.State == "failed" || last.State == "canceled" || last.State == "interrupted" {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not reach terminal state: %+v", jobID, last)
	return last
}

func TestBatch11KnowledgeImportJobsPersistAcrossRestartAndBoundedRotation(t *testing.T) {
	dir := t.TempDir()
	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}

	// 1) completed 任务
	okPath := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(okPath, []byte("第一段：水文地质监测记录。\n\n第二段：地下水氟含量分析。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	okJob, err := store.startKnowledgeImport(knowledgeRequest{Path: okPath})
	if err != nil {
		t.Fatalf("start ok job: %v", err)
	}
	okDone := batch11WaitJob(t, store, okJob.JobID, 5*time.Second)
	if okDone.State != "completed" || okDone.DocumentID == "" || okDone.ChunkCount == 0 {
		t.Fatalf("ok job wrong: %+v", okDone)
	}

	// 2) failed 任务（非法 UTF-8）
	badPath := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(badPath, []byte{0xff, 0xfe, 0xfd, 0x80, 0x81}, 0o600); err != nil {
		t.Fatal(err)
	}
	badJob, err := store.startKnowledgeImport(knowledgeRequest{Path: badPath})
	if err != nil {
		t.Fatalf("start bad job: %v", err)
	}
	badDone := batch11WaitJob(t, store, badJob.JobID, 5*time.Second)
	if badDone.State != "failed" || badDone.ErrorCode != "encoding" {
		t.Fatalf("bad job wrong: %+v", badDone)
	}

	// 3) canceled 任务（阻塞在 reading 阶段后取消）
	bigPath := filepath.Join(dir, "cancel-big.txt")
	line := strings.Repeat("水文监测数据段落。", 20) + "\n"
	if err := os.WriteFile(bigPath, []byte(strings.Repeat(line, 6000)), 0o600); err != nil {
		t.Fatal(err)
	}
	var blockJobID atomic.Value
	blocked := make(chan struct{})
	release := make(chan struct{})
	var blockOnce sync.Once
	store.importHook = func(jobID, phase string, processed, total int64) {
		if v := blockJobID.Load(); v != nil && v.(string) == jobID && phase == "reading" && processed > 0 {
			blockOnce.Do(func() {
				close(blocked)
				<-release
			})
		}
	}
	cancelJob, err := store.startKnowledgeImport(knowledgeRequest{Path: bigPath})
	if err != nil {
		t.Fatalf("start cancel job: %v", err)
	}
	blockJobID.Store(cancelJob.JobID)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatalf("cancel job did not block reading; state=%+v", batch10KnowledgeImportStatus(t, store, cancelJob.JobID))
	}
	cancelDone := make(chan struct {
		job knowledgeImportJob
		err error
	}, 1)
	go func() {
		j, e := store.cancelKnowledgeImportJob(cancelJob.JobID)
		cancelDone <- struct {
			job knowledgeImportJob
			err error
		}{j, e}
	}()
	time.Sleep(40 * time.Millisecond)
	close(release)
	cr := <-cancelDone
	store.importHook = nil
	if cr.err != nil || cr.job.State != "canceled" || cr.job.ErrorCode != "canceled" {
		t.Fatalf("canceled job wrong: %+v err=%v", cr.job, cr.err)
	}

	// 任务历史已落盘且格式正确。
	historyPath := filepath.Join(dir, "knowledge-import-jobs.json")
	raw, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatalf("read import history: %v", err)
	}
	var lf knowledgeImportJobsFile
	if err := json.Unmarshal(raw, &lf); err != nil || lf.Format != knowledgeImportJobsFormat || lf.Version != knowledgeImportJobsVersion || len(lf.Jobs) != 3 {
		t.Fatalf("import history file wrong: format=%q version=%d jobs=%d err=%v", lf.Format, lf.Version, len(lf.Jobs), err)
	}

	// 4) 重开 store 模拟进程重启：三种终态任务均可查询且字段一致。
	store2 := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	for _, want := range []knowledgeImportJob{okDone, badDone, cr.job} {
		got, ok := store2.knowledgeJobSnapshot(want.JobID)
		if !ok || got.State != want.State || got.ErrorCode != want.ErrorCode || got.DocumentID != want.DocumentID ||
			got.ChunkCount != want.ChunkCount || got.TotalBytes != want.TotalBytes || got.FileName != want.FileName {
			t.Fatalf("job after restart mismatch want=%+v got=%+v ok=%v", want, got, ok)
		}
	}
	list := store2.listKnowledgeImportJobs(50)
	if len(list) != 3 {
		t.Fatalf("list jobs after restart count=%d", len(list))
	}
	for _, j := range list {
		if j.State == "queued" || j.State == "running" {
			t.Fatalf("restart must not resurrect active job: %+v", j)
		}
	}
	if _, e := store2.cancelKnowledgeImportJob(okDone.JobID); e == nil || !strings.Contains(e.Error(), "job_not_running") {
		t.Fatalf("cancel completed after restart should be rejected: %v", e)
	}

	// 5) 重启时 queued/running 任务标 interrupted，不重复计数、不留半成品。
	dir2 := t.TempDir()
	now := time.Now().UnixMilli()
	oldJobs := knowledgeImportJobsFile{Format: knowledgeImportJobsFormat, Version: knowledgeImportJobsVersion, Jobs: []knowledgeImportJob{
		{JobID: "ki-q", State: "queued", Phase: "disk_check", FileName: "q.txt", TotalBytes: 100, StartedAtMS: now - 3000, UpdatedAtMS: now - 3000},
		{JobID: "ki-r", State: "running", Phase: "reading", FileName: "r.txt", TotalBytes: 200, ProcessedBytes: 64, StartedAtMS: now - 2000, UpdatedAtMS: now - 2000},
		{JobID: "ki-c", State: "completed", Phase: "done", FileName: "c.txt", TotalBytes: 10, ProcessedBytes: 10, StartedAtMS: now - 1000, UpdatedAtMS: now - 1000, FinishedAtMS: now - 500},
	}}
	oldRaw, _ := json.Marshal(oldJobs)
	if err := durableAtomicWrite(filepath.Join(dir2, "knowledge-import-jobs.json"), oldRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	store3 := &knowledgeStore{path: filepath.Join(dir2, "knowledge.json")}
	for _, id := range []string{"ki-q", "ki-r"} {
		got, ok := store3.knowledgeJobSnapshot(id)
		if !ok || got.State != "interrupted" || !got.Interrupted || got.ErrorCode != "interrupted" || got.Phase != "done" || got.FinishedAtMS <= 0 {
			t.Fatalf("restart active job %s should be interrupted: %+v ok=%v", id, got, ok)
		}
	}
	if got, _ := store3.knowledgeJobSnapshot("ki-c"); got.State != "completed" || got.Interrupted {
		t.Fatalf("completed job changed on restart: %+v", got)
	}
	// 持久化文件也已更新为 interrupted，重启后状态保持。
	var persisted knowledgeImportJobsFile
	raw3, _ := os.ReadFile(filepath.Join(dir2, "knowledge-import-jobs.json"))
	if json.Unmarshal(raw3, &persisted) != nil || len(persisted.Jobs) != 3 {
		t.Fatalf("interrupted persistence file wrong: %s", raw3)
	}
	interruptedCount := 0
	for _, j := range persisted.Jobs {
		if j.State == "interrupted" && j.ErrorCode == "interrupted" {
			interruptedCount++
		}
	}
	if interruptedCount != 2 {
		t.Fatalf("expected 2 persisted interrupted jobs, got %d: %s", interruptedCount, raw3)
	}
	if _, err := store3.cancelKnowledgeImportJob("ki-r"); err == nil || !strings.Contains(err.Error(), "job_not_running") {
		t.Fatalf("cancel interrupted should be rejected: %v", err)
	}

	// 6) 有界轮转：历史超过 100 条只保留最近 100 条，最旧被淘汰。
	dir3 := t.TempDir()
	many := knowledgeImportJobsFile{Format: knowledgeImportJobsFormat, Version: knowledgeImportJobsVersion}
	for i := 1; i <= 130; i++ {
		many.Jobs = append(many.Jobs, knowledgeImportJob{
			JobID: fmt.Sprintf("ki-%03d", i), State: "completed", Phase: "done", FileName: fmt.Sprintf("f-%03d.txt", i),
			TotalBytes: 10, ProcessedBytes: 10, StartedAtMS: int64(1000 + i), UpdatedAtMS: int64(1000 + i), FinishedAtMS: int64(1000 + i),
		})
	}
	rawMany, _ := json.Marshal(many)
	if err := durableAtomicWrite(filepath.Join(dir3, "knowledge-import-jobs.json"), rawMany, 0o600); err != nil {
		t.Fatal(err)
	}
	store4 := &knowledgeStore{path: filepath.Join(dir3, "knowledge.json")}
	list4 := store4.listKnowledgeImportJobs(100)
	if len(list4) != 100 {
		t.Fatalf("bounded history load count=%d want 100", len(list4))
	}
	if _, ok := store4.knowledgeJobSnapshot("ki-001"); ok {
		t.Fatalf("oldest job should be rotated out")
	}
	if _, ok := store4.knowledgeJobSnapshot("ki-130"); !ok {
		t.Fatalf("newest job should be retained")
	}
	var trimmed knowledgeImportJobsFile
	rawTrim, _ := os.ReadFile(filepath.Join(dir3, "knowledge-import-jobs.json"))
	if json.Unmarshal(rawTrim, &trimmed) != nil || len(trimmed.Jobs) != 100 {
		t.Fatalf("persisted rotated history should be 100, got %d", len(trimmed.Jobs))
	}
	// 再启动新任务时仍保持 <=100 条。
	newPath := filepath.Join(dir3, "new.txt")
	_ = os.WriteFile(newPath, []byte("新增导入内容用于验证轮转上限。"), 0o600)
	newJob, err := store4.startKnowledgeImport(knowledgeRequest{Path: newPath})
	if err != nil {
		t.Fatalf("start after rotation: %v", err)
	}
	batch11WaitJob(t, store4, newJob.JobID, 5*time.Second)
	rawTrim2, _ := os.ReadFile(filepath.Join(dir3, "knowledge-import-jobs.json"))
	trimmed = knowledgeImportJobsFile{}
	if json.Unmarshal(rawTrim2, &trimmed) != nil || len(trimmed.Jobs) != 100 {
		t.Fatalf("history after new job should stay 100, got %d", len(trimmed.Jobs))
	}

	// 7) 损坏历史文件：旁路备份并空表启动，不崩溃不覆盖损坏原文件。
	dir4 := t.TempDir()
	corruptPath := filepath.Join(dir4, "knowledge-import-jobs.json")
	if err := os.WriteFile(corruptPath, []byte("{broken-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store5 := &knowledgeStore{path: filepath.Join(dir4, "knowledge.json")}
	if got := store5.listKnowledgeImportJobs(10); len(got) != 0 {
		t.Fatalf("corrupt history should start empty: %+v", got)
	}
	store5.importMu.Lock()
	backup := store5.importRecoveredFile
	store5.importMu.Unlock()
	if backup == "" {
		t.Fatalf("corrupt history should create backup copy")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("corrupt backup missing: %v", err)
	}
	if raw, _ := os.ReadFile(corruptPath); string(raw) != "{broken-json" {
		t.Fatalf("corrupt history original file must stay unchanged: %q", raw)
	}
}

func TestBatch11KnowledgeMultiFileConcurrencyCancelAndRetry(t *testing.T) {
	dir := t.TempDir()
	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}

	// 准备两个正常文件 + 一个阻塞用大文件。
	small := make([]string, 2)
	for i := 0; i < 2; i++ {
		small[i] = filepath.Join(dir, fmt.Sprintf("multi-%d.txt", i+1))
		body := strings.Repeat(fmt.Sprintf("文件%d：地下水监测与水质评价段落。\n\n", i+1), 1200)
		if err := os.WriteFile(small[i], []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cancelPath := filepath.Join(dir, "multi-cancel.txt")
	if err := os.WriteFile(cancelPath, []byte(strings.Repeat("大文件段落：水文地质监测数据。\n", 20000)), 0o600); err != nil {
		t.Fatal(err)
	}

	// hook 只阻塞 cancelJob；先启动 cancelJob，再记录其 jobID（大文件多分块，后续分块必命中阻塞）。
	var targetMu sync.Mutex
	targetID := ""
	blocked := make(chan struct{})
	release := make(chan struct{})
	var blockOnce sync.Once
	store.importHook = func(jobID, phase string, processed, total int64) {
		targetMu.Lock()
		isTarget := jobID == targetID && targetID != ""
		targetMu.Unlock()
		if isTarget && phase == "reading" && processed > 0 {
			blockOnce.Do(func() {
				close(blocked)
				<-release
			})
		}
	}
	cancelJob, err := store.startKnowledgeImport(knowledgeRequest{Path: cancelPath})
	if err != nil {
		t.Fatalf("start cancel job: %v", err)
	}
	targetMu.Lock()
	targetID = cancelJob.JobID
	targetMu.Unlock()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatalf("cancel job not blocked: %+v", batch10KnowledgeImportStatus(t, store, cancelJob.JobID))
	}

	// cancelJob 阻塞期间，job2/job3 并发导入并各自真实完成，进度互不串扰。
	job2, err := store.startKnowledgeImport(knowledgeRequest{Path: small[0]})
	if err != nil {
		t.Fatalf("start job2: %v", err)
	}
	job3, err := store.startKnowledgeImport(knowledgeRequest{Path: small[1]})
	if err != nil {
		t.Fatalf("start job3: %v", err)
	}
	done2 := batch11WaitJob(t, store, job2.JobID, 8*time.Second)
	done3 := batch11WaitJob(t, store, job3.JobID, 8*time.Second)
	if done2.State != "completed" || done3.State != "completed" || done2.DocumentID == done3.DocumentID ||
		done2.ProcessedBytes != done2.TotalBytes || done3.ProcessedBytes != done3.TotalBytes ||
		done2.Percent != 100 || done3.Percent != 100 {
		t.Fatalf("concurrent jobs progress/id wrong: job2=%+v job3=%+v", done2, done3)
	}
	// cancelJob 期间状态应为 downloading/reading 且进度未完成。
	mid := batch10KnowledgeImportStatus(t, store, cancelJob.JobID)
	if mid.State != "running" || mid.ProcessedBytes <= 0 || mid.ProcessedBytes >= mid.TotalBytes {
		t.Fatalf("cancel job mid-state not real: %+v", mid)
	}

	// 取消 jobC：不影响已完成的 job2/job3，不留下 jobC 文档。
	cancelDone := make(chan knowledgeImportJob, 1)
	go func() {
		j, _ := store.cancelKnowledgeImportJob(cancelJob.JobID)
		cancelDone <- j
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	var doneC knowledgeImportJob
	select {
	case doneC = <-cancelDone:
	case <-time.After(8 * time.Second):
		t.Fatalf("cancel job wait timeout")
	}
	store.importHook = nil
	if doneC.State != "canceled" || doneC.ErrorCode != "canceled" {
		t.Fatalf("cancel jobC wrong: %+v", doneC)
	}
	if s2 := batch10KnowledgeImportStatus(t, store, job2.JobID); s2.State != "completed" || s2.DocumentID != done2.DocumentID {
		t.Fatalf("job2 affected by canceling jobC: %+v", s2)
	}
	if s3 := batch10KnowledgeImportStatus(t, store, job3.JobID); s3.State != "completed" || s3.DocumentID != done3.DocumentID {
		t.Fatalf("job3 affected by canceling jobC: %+v", s3)
	}
	docs, err := store.read()
	if err != nil {
		t.Fatalf("read docs: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("expected 2 ready docs after canceling one of 3, got %d", len(docs))
	}

	// 失败可重试且不重复计数：先导入非法 UTF-8 失败，再修复同名文件重试成功。
	failPath := filepath.Join(dir, "retry.txt")
	if err := os.WriteFile(failPath, []byte{0xff, 0xfe, 0xfd}, 0o600); err != nil {
		t.Fatal(err)
	}
	jobF, err := store.startKnowledgeImport(knowledgeRequest{Path: failPath})
	if err != nil {
		t.Fatalf("start fail retry job: %v", err)
	}
	failed := batch11WaitJob(t, store, jobF.JobID, 5*time.Second)
	if failed.State != "failed" || failed.ErrorCode != "encoding" {
		t.Fatalf("retry initial fail wrong: %+v", failed)
	}
	docsAfterFail, _ := store.read()
	if len(docsAfterFail) != 3 {
		t.Fatalf("failed doc should be recorded once, docs=%d", len(docsAfterFail))
	}
	if err := os.WriteFile(failPath, []byte("修复后的可导入文本段落一。\n\n修复后的可导入文本段落二。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	jobRetry, err := store.startKnowledgeImport(knowledgeRequest{Path: failPath})
	if err != nil {
		t.Fatalf("start retry second: %v", err)
	}
	retried := batch11WaitJob(t, store, jobRetry.JobID, 5*time.Second)
	if retried.State != "completed" || !retried.Reindexed || retried.DocumentID != failed.DocumentID || retried.ChunkCount <= 0 {
		t.Fatalf("retry success wrong: %+v", retried)
	}
	docsFinal, _ := store.read()
	if len(docsFinal) != 3 {
		t.Fatalf("retry must not duplicate count, docs=%d", len(docsFinal))
	}
	readyRetry := false
	for _, d := range docsFinal {
		if d.ID == failed.DocumentID && d.Status == "ready" && d.ChunkCount > 0 {
			readyRetry = true
		}
	}
	if !readyRetry {
		t.Fatalf("retried doc not ready: %+v", docsFinal)
	}
}
