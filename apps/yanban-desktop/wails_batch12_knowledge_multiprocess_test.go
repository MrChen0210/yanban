package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type batch12KMHelperResult struct {
	PID    int      `json:"pid"`
	IDs    []string `json:"ids"`
	Errors []string `json:"errors"`
}

type batch12Spawned struct {
	cmd     *exec.Cmd
	waitCh  chan error
	logPath string
	resPath string
	marker  string
}

func TestBatch12KnowledgeMultiprocessHelper(t *testing.T) {
	mode := strings.TrimSpace(os.Getenv("YANBAN_B12_KM_MODE"))
	if mode == "" {
		return
	}
	dir := os.Getenv("YANBAN_B12_KM_DIR")
	marker := os.Getenv("YANBAN_B12_KM_MARKER")
	resultPath := os.Getenv("YANBAN_B12_KM_RESULT")
	switch mode {
	case "write":
		if marker != "" {
			_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
		}
		files := strings.Split(os.Getenv("YANBAN_B12_KM_FILES"), "|")
		store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
		res := batch12KMHelperResult{PID: os.Getpid()}
		var wg sync.WaitGroup
		var mu sync.Mutex
		started := make(chan string, len(files))
		for _, f := range files {
			if strings.TrimSpace(f) == "" {
				continue
			}
			wg.Add(1)
			go func(path string) {
				defer wg.Done()
				job, err := store.startKnowledgeImport(knowledgeRequest{Path: path})
				if err != nil {
					mu.Lock()
					res.Errors = append(res.Errors, err.Error())
					mu.Unlock()
					return
				}
				started <- job.JobID
				deadline := time.Now().Add(30 * time.Second)
				for time.Now().Before(deadline) {
					snap, ok := store.knowledgeJobSnapshot(job.JobID)
					if ok && knowledgeImportJobTerminal(snap.State) {
						mu.Lock()
						res.IDs = append(res.IDs, job.JobID)
						if snap.State != "completed" {
							res.Errors = append(res.Errors, fmt.Sprintf("%s state=%s code=%s err=%s", job.JobID, snap.State, snap.ErrorCode, snap.Error))
						}
						mu.Unlock()
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				mu.Lock()
				res.Errors = append(res.Errors, "timeout waiting "+job.JobID)
				mu.Unlock()
			}(f)
		}
		wg.Wait()
		close(started)
		raw, _ := json.Marshal(res)
		if resultPath != "" {
			_ = os.WriteFile(resultPath, raw, 0o600)
		}
		if len(res.Errors) > 0 {
			os.Exit(5)
		}
	case "lock":
		target := filepath.Join(dir, "knowledge-import-jobs.json")
		unlock, err := durableAcquireFileLock(target, 10*time.Second)
		if err != nil {
			_ = os.WriteFile(resultPath, []byte("lock_error: "+err.Error()), 0o600)
			os.Exit(2)
		}
		_ = os.WriteFile(marker, []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
		time.Sleep(10 * time.Minute)
		unlock()
	default:
		os.Exit(4)
	}
}

func TestBatch12KnowledgeMultiprocessStateSafety(t *testing.T) {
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
			name := fmt.Sprintf("p%d_%d.txt", p, i)
			path := filepath.Join(base, name)
			content := fmt.Sprintf("知识库多进程导入夹具 %s\n%s\n", name, strings.Repeat("内容条目 ", 40))
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			allFiles = append(allFiles, path)
		}
	}
	var cmds []*batch12Spawned
	for p := 0; p < procs; p++ {
		group := allFiles[p*perProc : (p+1)*perProc]
		resPath := filepath.Join(dir, fmt.Sprintf("helper-result-%d.json", p))
		logPath := filepath.Join(dir, fmt.Sprintf("helper-%d.log", p))
		cmd, waitCh := batch12SpawnTestHelper(t, "TestBatch12KnowledgeMultiprocessHelper", []string{
			"YANBAN_B12_KM_MODE=write",
			"YANBAN_B12_KM_DIR=" + dir,
			"YANBAN_B12_KM_FILES=" + strings.Join(group, "|"),
			"YANBAN_B12_KM_MARKER=" + filepath.Join(dir, fmt.Sprintf("helper-marker-%d.pid", p)),
			"YANBAN_B12_KM_RESULT=" + resPath,
		}, logPath)
		cmds = append(cmds, &batch12Spawned{cmd: cmd, waitCh: waitCh, logPath: logPath, resPath: resPath, marker: filepath.Join(dir, fmt.Sprintf("helper-marker-%d.pid", p))})
	}
	// 等 4 个 helper 子进程全部完成（带硬超时；超时仅清理已启动的 helper 进程）。
	deadline := time.Now().Add(45 * time.Second)
	for i, h := range cmds {
		remain := time.Until(deadline)
		if remain <= 0 {
			batch12KillOwnedHelper(t, h)
			t.Fatalf("knowledge write helper %d timeout", i)
		}
		select {
		case err := <-h.waitCh:
			if err != nil {
				raw, _ := os.ReadFile(h.logPath)
				rraw, _ := os.ReadFile(h.resPath)
				t.Fatalf("knowledge write helper %d failed: %v log=%s result=%s", i, err, raw, rraw)
			}
		case <-time.After(remain):
			batch12KillOwnedHelper(t, h)
			t.Fatalf("knowledge write helper %d timeout", i)
		}
	}
	// 4 个子进程 × 4 个文件 = 16 条任务记录必须全部存在、唯一、有效 JSON、无损坏。
	jobsPath := filepath.Join(dir, "knowledge-import-jobs.json")
	raw, err := os.ReadFile(jobsPath)
	if err != nil {
		t.Fatalf("read import jobs state: %v", err)
	}
	var file knowledgeImportJobsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("import jobs state corrupted: %v raw=%s", err, raw)
	}
	if file.Format != knowledgeImportJobsFormat || file.Version != knowledgeImportJobsVersion || len(file.Jobs) != total {
		t.Fatalf("jobs file count/format wrong: format=%s version=%d jobs=%d want=%d", file.Format, file.Version, len(file.Jobs), total)
	}
	seen := map[string]bool{}
	for _, j := range file.Jobs {
		if j.JobID == "" || seen[j.JobID] || j.State != "completed" || j.Phase != "done" || j.DocumentID == "" {
			t.Fatalf("job record wrong: %+v seen=%v", j, seen[j.JobID])
		}
		seen[j.JobID] = true
	}
	helperIDs := map[string]bool{}
	for i, h := range cmds {
		resRaw, err := os.ReadFile(h.resPath)
		if err != nil {
			t.Fatalf("helper %d result missing: %v", i, err)
		}
		var hr batch12KMHelperResult
		if err := json.Unmarshal(resRaw, &hr); err != nil || len(hr.Errors) != 0 || len(hr.IDs) != perProc {
			t.Fatalf("helper %d result wrong: %+v err=%v", i, hr, err)
		}
		for _, id := range hr.IDs {
			if !seen[id] {
				t.Fatalf("helper %d job %s missing from merged state file", i, id)
			}
			helperIDs[id] = true
		}
	}
	if len(helperIDs) != total {
		t.Fatalf("helper job ids not unique/total mismatch: %d want %d", len(helperIDs), total)
	}
	t.Logf("multiprocess knowledge state merge OK: %d proc x %d files = %d jobs, valid JSON", procs, perProc, len(file.Jobs))

	// 锁等待超时：另一受控 helper 占用状态文件锁；本进程缩短锁超时，import_start 必须返回 import_lock_timeout / HTTP 409。
	lockMarker := filepath.Join(dir, "lock-helper.pid")
	lockResult := filepath.Join(dir, "lock-helper.result")
	lockLog := filepath.Join(dir, "lock-helper.log")
	lockCmd, lockWait := batch12SpawnTestHelper(t, "TestBatch12KnowledgeMultiprocessHelper", []string{
		"YANBAN_B12_KM_MODE=lock",
		"YANBAN_B12_KM_DIR=" + dir,
		"YANBAN_B12_KM_MARKER=" + lockMarker,
		"YANBAN_B12_KM_RESULT=" + lockResult,
	}, lockLog)
	lockPID := batch12WaitPIDMarker(t, lockCmd, lockWait, lockMarker, lockLog, 10*time.Second)
	lockKilled := false
	defer func() {
		// 若断言提前失败，仍需清理自己启动的 lock helper。
		if !lockKilled {
			batch12VerifyChildAndKill(t, lockPID, "TestBatch12KnowledgeMultiprocessHelper")
			select {
			case <-lockWait:
			case <-time.After(5 * time.Second):
			}
		}
	}()
	oldTimeout := knowledgeImportLockTimeout
	knowledgeImportLockTimeout = 250 * time.Millisecond
	defer func() { knowledgeImportLockTimeout = oldTimeout }()

	store := &knowledgeStore{path: filepath.Join(dir, "knowledge.json")}
	probePath := filepath.Join(base, "lock-timeout-probe.txt")
	if err := os.WriteFile(probePath, []byte("锁超时探针\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, startErr := store.startKnowledgeImport(knowledgeRequest{Path: probePath})
	if startErr == nil {
		t.Fatal("import_start should fail with import_lock_timeout while lock held")
	}
	code, _, ok := splitKnowledgeErr(startErr)
	if !ok || code != "import_lock_timeout" {
		t.Fatalf("lock timeout error code wrong: %v code=%q", startErr, code)
	}
	rec := httptest.NewRecorder()
	store.actionKnowledgeImportStart(rec, func(any) {}, knowledgeRequest{Path: probePath})
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "import_lock_timeout") {
		t.Fatalf("lock timeout action status/body wrong: status=%d body=%s", rec.Code, rec.Body.String())
	}
	t.Logf("lock timeout verified: code=import_lock_timeout action_status=%d", rec.Code)

	// 校验命令行后仅杀自己启动的 lock helper，释放锁后可正常导入。
	batch12VerifyChildAndKill(t, lockPID, "TestBatch12KnowledgeMultiprocessHelper")
	lockKilled = true
	select {
	case <-lockWait:
	case <-time.After(5 * time.Second):
		t.Fatal("lock helper did not exit after taskkill")
	}
	knowledgeImportLockTimeout = oldTimeout
	job, err := store.startKnowledgeImport(knowledgeRequest{Path: probePath})
	if err != nil {
		t.Fatalf("import_start after lock release failed: %v", err)
	}
	jobDone := batch11WaitJob(t, store, job.JobID, 10*time.Second)
	if jobDone.State != "completed" {
		t.Fatalf("import after lock release not completed: %+v", jobDone)
	}
	t.Logf("import after lock release completed: job=%s", job.JobID)
}

func batch12KillOwnedHelper(t *testing.T, h *batch12Spawned) {
	t.Helper()
	// 仅用于超时兜底：通过 marker 取 PID 并核对 helper 命令行后 taskkill。
	if h.cmd != nil && h.cmd.Process != nil {
		batch12VerifyChildAndKill(t, h.cmd.Process.Pid, "TestBatch12KnowledgeMultiprocessHelper")
		return
	}
	t.Logf("helper process not available for %s", h.logPath)
}
