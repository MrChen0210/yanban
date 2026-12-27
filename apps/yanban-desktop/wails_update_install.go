package main

// BATCH10: 更新安装阶段事务沙箱（文件替换 + 备份 + 回退 + 更新锁）。
// 真实覆盖安装仍由既有 NSIS/Uninstall 安装器完成；本事务引擎用于安装阶段沙箱验证与
// 可恢复语义：manifest 校验 -> 逐文件哈希校验 -> 备份旧版本 -> 临时文件原子替换 ->
// 新版本完整性/版本标记校验 -> 失败自动回退旧版本；回退失败保留备份并给出人工恢复下一步。
// 更新锁防止同一工作目录并发安装；真实 GitHub 大包/真实覆盖安装未在此处验证。

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	updateInstallManifestName = "update-payload.json"
	updateInstallJournalName  = "install-journal.json"
	updateInstallLockName     = "install.lock"
	updateInstallMaxFiles     = 64
	updateInstallMaxManifest  = 256 << 10
)

var (
	errUpdateInstallLocked         = errors.New("install_locked")
	errUpdateInstallFileInUse      = errors.New("file_in_use")
	errUpdateInstallSimulatedCrash = errors.New("simulated_crash")
)

type updateInstallManifestFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type updateInstallManifest struct {
	SchemaVersion int                         `json:"schema_version"`
	Version       string                      `json:"version"`
	VersionFile   string                      `json:"version_file"`
	Files         []updateInstallManifestFile `json:"files"`
}

type updateInstallBackupEntry struct {
	Name    string `json:"name"`
	Existed bool   `json:"existed"`
	Size    int64  `json:"size,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

type updateInstallBackupManifest struct {
	Format          string                     `json:"format"`
	TargetDir       string                     `json:"target_dir"`
	BackupDir       string                     `json:"backup_dir"`
	Version         string                     `json:"version"`
	PreviousVersion string                     `json:"previous_version,omitempty"`
	CreatedAt       string                     `json:"created_at"`
	Files           []updateInstallBackupEntry `json:"files"`
}

type updateInstallJournal struct {
	Format          string   `json:"format"`
	Version         string   `json:"version,omitempty"`
	PreviousVersion string   `json:"previous_version,omitempty"`
	TargetDir       string   `json:"target_dir"`
	BackupDir       string   `json:"backup_dir,omitempty"`
	Stage           string   `json:"stage"`
	Status          string   `json:"status"` // installing|installed|interrupted|rolled_back|rollback_failed|failed
	ErrorCode       string   `json:"error_code,omitempty"`
	Error           string   `json:"error,omitempty"`
	ManualNextStep  string   `json:"manual_next_step,omitempty"`
	RolledBack      bool     `json:"rolled_back"`
	FilesReplaced   int      `json:"files_replaced"`
	BackupRemoved   bool     `json:"backup_removed,omitempty"`
	StartedAt       string   `json:"started_at,omitempty"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
	Files           []string `json:"files,omitempty"`
}

type updateInstallResult struct {
	OK              bool     `json:"ok"`
	Status          string   `json:"status"` // installed|rolled_back|rollback_failed|failed|lock_busy|interrupted
	Stage           string   `json:"stage,omitempty"`
	Version         string   `json:"version,omitempty"`
	PreviousVersion string   `json:"previous_version,omitempty"`
	FilesInstalled  int      `json:"files_installed"`
	FilesRestored   int      `json:"files_restored,omitempty"`
	RolledBack      bool     `json:"rolled_back"`
	LockBusy        bool     `json:"lock_busy,omitempty"`
	ErrorCode       string   `json:"error_code,omitempty"`
	Error           string   `json:"error,omitempty"`
	BackupDir       string   `json:"backup_dir,omitempty"`
	JournalPath     string   `json:"journal_path,omitempty"`
	ManualNextStep  string   `json:"manual_next_step,omitempty"`
	Files           []string `json:"files,omitempty"`
}

type updateInstallHooks struct {
	BeforeReplace func(name string, index int) error
	AfterReplace  func(name string, index int) error
	RollbackFail  func(name string, index int) error
}

type updateInstallLock struct {
	path string
}

func updateInstallJournalPath(workDir string) string {
	return filepath.Join(workDir, updateInstallJournalName)
}

func updateInstallLockPath(workDir string) string {
	return filepath.Join(workDir, updateInstallLockName)
}

// acquireUpdateInstallLock 使用独占创建锁文件防止同一 workDir 并发安装。
// 超过 30 分钟的陈旧锁（进程异常退出遗留）允许清理一次后重试。
func acquireUpdateInstallLock(workDir string) (*updateInstallLock, error) {
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, err
	}
	lockPath := updateInstallLockPath(workDir)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			raw, _ := json.Marshal(map[string]any{
				"pid": os.Getpid(), "started_at": time.Now().UTC().Format(time.RFC3339Nano),
			})
			_, _ = f.Write(raw)
			_ = f.Sync()
			_ = f.Close()
			return &updateInstallLock{path: lockPath}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		// BATCH11: 真进程被强杀后锁文件会残留；若记录的 PID 已不存在则立即判定为陈旧锁并清理，
		// 让新进程启动恢复可拿到锁按 journal+备份回退（不再只依赖 30 分钟 mtime 超时）。
		stale := false
		if raw, re := os.ReadFile(lockPath); re == nil && len(raw) <= 4096 {
			var info struct {
				PID int `json:"pid"`
			}
			if json.Unmarshal(raw, &info) == nil && info.PID > 0 && !updateInstallProcessAlive(info.PID) {
				stale = true
			}
		}
		if !stale {
			if info, stErr := os.Stat(lockPath); stErr == nil && time.Since(info.ModTime()) > 30*time.Minute {
				stale = true
			}
		}
		if stale {
			_ = os.Remove(lockPath)
			continue
		}
		return nil, errUpdateInstallLocked
	}
	return nil, errUpdateInstallLocked
}

func (l *updateInstallLock) release() {
	if l != nil && l.path != "" {
		_ = os.Remove(l.path)
	}
}

func readUpdateInstallJournal(workDir string) (updateInstallJournal, error) {
	var j updateInstallJournal
	raw, err := os.ReadFile(updateInstallJournalPath(workDir))
	if err != nil {
		return j, err
	}
	if len(raw) > 256<<10 || json.Unmarshal(raw, &j) != nil || j.Format != "yanban-install-journal" || j.Status == "" {
		return updateInstallJournal{}, errors.New("invalid install journal")
	}
	return j, nil
}

func writeUpdateInstallJournal(workDir string, j *updateInstallJournal) error {
	j.Format = "yanban-install-journal"
	j.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return durableWriteJSON(updateInstallJournalPath(workDir), *j, 0o600)
}

func updateInstallSafeFileName(name string) bool {
	return name != "" && updateAsset.MatchString(name) && !strings.Contains(name, "..") &&
		!strings.ContainsAny(name, `/\:`) && filepath.Base(name) == name
}

func loadUpdateInstallManifest(payloadDir string) (updateInstallManifest, error) {
	var m updateInstallManifest
	info, err := os.Lstat(filepath.Join(payloadDir, updateInstallManifestName))
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > updateInstallMaxManifest {
		return m, errors.New("manifest_missing")
	}
	raw, err := os.ReadFile(filepath.Join(payloadDir, updateInstallManifestName))
	if err != nil || len(raw) > updateInstallMaxManifest {
		return m, errors.New("manifest_invalid")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF {
		return m, errors.New("manifest_invalid")
	}
	if m.SchemaVersion != 1 || !updateVersion.MatchString(m.Version) || len(m.Files) == 0 || len(m.Files) > updateInstallMaxFiles {
		return m, errors.New("manifest_invalid")
	}
	if m.VersionFile == "" {
		m.VersionFile = "version.txt"
	}
	if !updateInstallSafeFileName(m.VersionFile) {
		return m, errors.New("manifest_invalid")
	}
	seen := map[string]bool{}
	hasVersionFile := false
	for _, f := range m.Files {
		if !updateInstallSafeFileName(f.Name) || seen[f.Name] || f.Size <= 0 || f.Size > updateMaxBytes || !validUpdateHash(f.SHA256) {
			return m, errors.New("manifest_invalid")
		}
		seen[f.Name] = true
		if f.Name == m.VersionFile {
			hasVersionFile = true
		}
	}
	if !hasVersionFile {
		return m, errors.New("manifest_invalid")
	}
	return m, nil
}

func updateInstallHashFile(path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", 0, errors.New("not_regular")
	}
	return backupHashFile(path)
}

// validateUpdateInstallPayload 校验 payload 目录内每个文件的大小/哈希/普通文件属性。
func validateUpdateInstallPayload(payloadDir string, m updateInstallManifest) error {
	for _, f := range m.Files {
		p := filepath.Join(payloadDir, f.Name)
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("payload_missing: %s", f.Name)
		}
		if info.Size() != f.Size {
			return fmt.Errorf("payload_size_mismatch: %s", f.Name)
		}
		sha, _, err := updateInstallHashFile(p)
		if err != nil || sha != f.SHA256 {
			return fmt.Errorf("payload_checksum_mismatch: %s", f.Name)
		}
	}
	raw, err := os.ReadFile(filepath.Join(payloadDir, m.VersionFile))
	if err != nil || strings.TrimSpace(string(raw)) != m.Version {
		return errors.New("payload_version_marker_mismatch")
	}
	return nil
}

func updateInstallCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	if cpErr == nil {
		cpErr = out.Sync()
	}
	closeErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return closeErr
}

// updateInstallAtomicReplace 通过目标目录内临时文件 + fsync + rename 原子替换；
// Windows 上目标文件被占用/重命名失败会返回错误，由调用方触发回退。
func updateInstallAtomicReplace(src, dst string) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".yanban-install-%d-%d.tmp", os.Getpid(), time.Now().UnixNano()))
	if err := updateInstallCopyFile(src, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func updateInstallManualStep(backupDir, targetDir string) string {
	return fmt.Sprintf("旧版本回退未完成：请先不要启动研伴，保留备份目录 %s，手动把其中 files/ 下文件复制回 %s 完成恢复，或下载新版安装包覆盖安装。", backupDir, targetDir)
}

func updateInstallErrCode(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	switch {
	case errors.Is(err, errUpdateInstallFileInUse):
		return "file_in_use"
	case errors.Is(err, errUpdateInstallSimulatedCrash):
		return "install_interrupted"
	case errors.Is(err, errUpdateInstallLocked):
		return "install_locked"
	}
	msg := err.Error()
	if i := strings.IndexByte(msg, ':'); i > 0 {
		code := msg[:i]
		for _, r := range code {
			if !(r == '_' || r >= 'a' && r <= 'z') {
				return fallback
			}
		}
		return code
	}
	return fallback
}

func updateInstallRollback(j *updateInstallJournal, backup updateInstallBackupManifest, hooks *updateInstallHooks) (restored int, err error) {
	if j.BackupDir == "" {
		return 0, errors.New("backup_missing")
	}
	if _, e := os.Stat(filepath.Join(j.BackupDir, "backup.json")); e != nil {
		return 0, errors.New("backup_missing")
	}
	j.Stage = "rolling_back"
	j.Status = "rolling_back"
	_ = writeUpdateInstallJournal(filepath.Dir(j.BackupDir), j)
	for idx, ent := range backup.Files {
		// BATCH12: 只恢复实际已替换的文件（journal.files_replaced 前缀）；未替换的文件保持原样，
		// 既避免无意义覆盖，也避免外部占用尚未替换的目标文件时把回退误判为失败。
		if idx >= j.FilesReplaced {
			continue
		}
		if hooks != nil && hooks.RollbackFail != nil {
			if e := hooks.RollbackFail(ent.Name, idx); e != nil {
				if errors.Is(e, errUpdateInstallFileInUse) {
					return restored, fmt.Errorf("file_in_use: 回退 %s 失败", ent.Name)
				}
				return restored, fmt.Errorf("rollback_failed: 回退 %s 失败: %v", ent.Name, e)
			}
		}
		targetPath := filepath.Join(j.TargetDir, ent.Name)
		if !ent.Existed {
			if e := os.Remove(targetPath); e != nil && !errors.Is(e, os.ErrNotExist) {
				return restored, fmt.Errorf("rollback_failed: 删除新增文件 %s 失败: %v", ent.Name, e)
			}
			continue
		}
		src := filepath.Join(j.BackupDir, "files", ent.Name)
		sha, size, e := updateInstallHashFile(src)
		if e != nil || sha != ent.SHA256 || size != ent.Size {
			return restored, fmt.Errorf("rollback_failed: 备份文件 %s 缺失或损坏", ent.Name)
		}
		if e := updateInstallAtomicReplace(src, targetPath); e != nil {
			return restored, fmt.Errorf("rollback_failed: 恢复 %s 失败: %v", ent.Name, e)
		}
		sha2, size2, e := updateInstallHashFile(targetPath)
		if e != nil || sha2 != ent.SHA256 || size2 != ent.Size {
			return restored, fmt.Errorf("rollback_failed: 恢复后 %s 校验不一致", ent.Name)
		}
		restored++
	}
	return restored, nil
}

func updateInstallFinishRollbackResult(j *updateInstallJournal, backup updateInstallBackupManifest, hooks *updateInstallHooks, origCode, origMsg string, result *updateInstallResult) updateInstallResult {
	restored, rerr := updateInstallRollback(j, backup, hooks)
	result.Stage = j.Stage
	result.FilesRestored = restored
	if rerr != nil {
		j.Stage = "rollback_failed"
		j.Status = "rollback_failed"
		j.RolledBack = false
		j.ErrorCode = "rollback_failed"
		j.Error = origMsg + "；回退失败：" + rerr.Error()
		j.ManualNextStep = updateInstallManualStep(j.BackupDir, j.TargetDir)
		_ = writeUpdateInstallJournal(filepath.Dir(j.BackupDir), j)
		result.OK = false
		result.Status = "rollback_failed"
		result.ErrorCode = "rollback_failed"
		result.Error = j.Error
		result.ManualNextStep = j.ManualNextStep
		result.BackupDir = j.BackupDir
		result.RolledBack = false
		return *result
	}
	j.Stage = "rolled_back"
	j.Status = "rolled_back"
	j.RolledBack = true
	j.ErrorCode = origCode
	j.Error = origMsg
	j.ManualNextStep = ""
	// 回退已校验恢复，备份目录可清理；保留 journal 供状态查询。
	_ = os.RemoveAll(j.BackupDir)
	j.BackupRemoved = true
	_ = writeUpdateInstallJournal(filepath.Dir(j.BackupDir), j)
	result.OK = false
	result.Status = "rolled_back"
	result.ErrorCode = origCode
	result.Error = origMsg
	result.RolledBack = true
	result.BackupDir = j.BackupDir
	result.ManualNextStep = ""
	return *result
}

// runUpdateInstallTransaction 执行一次带锁、可回退的沙箱安装事务。
func runUpdateInstallTransaction(workDir, targetDir, payloadDir string, hooks *updateInstallHooks) updateInstallResult {
	res := updateInstallResult{JournalPath: updateInstallJournalPath(workDir)}
	lock, err := acquireUpdateInstallLock(workDir)
	if err != nil {
		res.Status = "lock_busy"
		res.Stage = "lock"
		res.LockBusy = true
		res.ErrorCode = "install_locked"
		res.Error = "已有更新安装正在进行，请稍后再试"
		if !errors.Is(err, errUpdateInstallLocked) {
			res.ErrorCode = "lock_failed"
			res.Error = err.Error()
		}
		return res
	}
	defer lock.release()
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "validating", "target_unavailable", err.Error()
		return res
	}

	// 若上次安装中断（status=installing/interrupted），先按 journal+备份自动恢复旧版本。
	if prev, e := readUpdateInstallJournal(workDir); e == nil &&
		(prev.Status == "installing" || prev.Status == "interrupted" || prev.Status == "rolling_back") {
		recovered, rerr := updateInstallRecoverLocked(workDir)
		if rerr != nil {
			res.Status, res.Stage, res.ErrorCode, res.Error = "rollback_failed", "rollback_failed", "rollback_failed", rerr.Error()
			res.ManualNextStep = recovered.ManualNextStep
			res.BackupDir = recovered.BackupDir
			return res
		}
	}

	res.Stage = "validating"
	m, err := loadUpdateInstallManifest(payloadDir)
	if err != nil {
		code := updateInstallErrCode(err, "manifest_invalid")
		res.Status, res.ErrorCode, res.Error = "failed", code, err.Error()
		j := updateInstallJournal{
			TargetDir: targetDir, Stage: "validating", Status: "failed", ErrorCode: code, Error: err.Error(),
			StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Files: []string{},
		}
		_ = writeUpdateInstallJournal(workDir, &j)
		return res
	}
	res.Version = m.Version
	res.Files = make([]string, 0, len(m.Files))
	for _, f := range m.Files {
		res.Files = append(res.Files, f.Name)
	}
	if err := validateUpdateInstallPayload(payloadDir, m); err != nil {
		code := updateInstallErrCode(err, "payload_invalid")
		res.Status, res.ErrorCode, res.Error = "failed", code, err.Error()
		j := updateInstallJournal{
			Version: m.Version, TargetDir: targetDir, Stage: "validating", Status: "failed",
			ErrorCode: code, Error: err.Error(), StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Files: res.Files,
		}
		_ = writeUpdateInstallJournal(workDir, &j)
		return res
	}

	// 旧版本标记（优先读旧 version.txt / manifest version_file），仅用于日志与结果。
	oldMarker := ""
	if raw, e := os.ReadFile(filepath.Join(targetDir, m.VersionFile)); e == nil {
		oldMarker = strings.TrimSpace(string(raw))
	}
	res.PreviousVersion = oldMarker

	// 检查目标文件不能是目录/符号链接（避免写坏非普通文件）。
	for _, f := range m.Files {
		tp := filepath.Join(targetDir, f.Name)
		if info, e := os.Lstat(tp); e == nil {
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "validating", "target_unsafe", "目标安装目录存在非普通文件："+f.Name
				return res
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "validating", "target_unavailable", e.Error()
			return res
		}
	}

	started := time.Now().UTC().Format(time.RFC3339Nano)
	res.Stage = "backing_up"
	backupDir := filepath.Join(workDir, fmt.Sprintf("install-backup-%d", time.Now().UnixNano()))
	backup := updateInstallBackupManifest{
		Format: "yanban-install-backup", TargetDir: targetDir, BackupDir: backupDir,
		Version: m.Version, PreviousVersion: oldMarker, CreatedAt: started,
		Files: make([]updateInstallBackupEntry, 0, len(m.Files)),
	}
	j := updateInstallJournal{
		Version: m.Version, PreviousVersion: oldMarker, TargetDir: targetDir, BackupDir: backupDir,
		Stage: "backing_up", Status: "installing", StartedAt: started, Files: res.Files,
	}
	for _, f := range m.Files {
		tp := filepath.Join(targetDir, f.Name)
		ent := updateInstallBackupEntry{Name: f.Name}
		if _, e := os.Lstat(tp); e == nil {
			sha, size, herr := updateInstallHashFile(tp)
			if herr != nil {
				res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "backing_up", "backup_failed", herr.Error()
				return res
			}
			if cerr := updateInstallCopyFile(tp, filepath.Join(backupDir, "files", f.Name)); cerr != nil {
				res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "backing_up", "backup_failed", cerr.Error()
				_ = os.RemoveAll(backupDir)
				return res
			}
			ent.Existed, ent.Size, ent.SHA256 = true, size, sha
		} else if !errors.Is(e, os.ErrNotExist) {
			res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "backing_up", "backup_failed", e.Error()
			return res
		}
		backup.Files = append(backup.Files, ent)
	}
	if err := durableWriteJSON(filepath.Join(backupDir, "backup.json"), backup, 0o600); err != nil {
		res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "backing_up", "backup_failed", err.Error()
		_ = os.RemoveAll(backupDir)
		return res
	}
	if err := writeUpdateInstallJournal(workDir, &j); err != nil {
		res.Status, res.Stage, res.ErrorCode, res.Error = "failed", "backing_up", "backup_failed", err.Error()
		_ = os.RemoveAll(backupDir)
		return res
	}
	res.BackupDir = backupDir

	// 替换阶段：逐文件原子替换；失败/中断自动回退。
	res.Stage = "replacing"
	j.Stage = "replacing"
	_ = writeUpdateInstallJournal(workDir, &j)
	for idx, f := range m.Files {
		if hooks != nil && hooks.BeforeReplace != nil {
			if e := hooks.BeforeReplace(f.Name, idx); e != nil {
				code := updateInstallErrCode(e, "commit_failed")
				origMsg := fmt.Sprintf("替换 %s 失败：%v", f.Name, e)
				if code == "install_interrupted" {
					j.Stage = "interrupted"
					j.Status = "interrupted"
					j.ErrorCode = code
					j.Error = origMsg
					_ = writeUpdateInstallJournal(workDir, &j)
					res.Status, res.Stage, res.ErrorCode, res.Error = "interrupted", "interrupted", code, origMsg
					return res
				}
				return updateInstallFinishRollbackResult(&j, backup, hooks, code, origMsg, &res)
			}
		}
		src := filepath.Join(payloadDir, f.Name)
		dst := filepath.Join(targetDir, f.Name)
		if e := updateInstallAtomicReplace(src, dst); e != nil {
			code := updateInstallErrCode(e, "commit_failed")
			origMsg := fmt.Sprintf("替换 %s 失败：%v", f.Name, e)
			if errors.Is(e, os.ErrPermission) || updateInstallIsFileInUse(e) {
				code, origMsg = "file_in_use", "替换 "+f.Name+" 失败：目标文件正被其他进程占用"
			}
			return updateInstallFinishRollbackResult(&j, backup, hooks, code, origMsg, &res)
		}
		j.FilesReplaced = idx + 1
		res.FilesInstalled = idx + 1
		// BATCH11: 每替换一个文件立即落盘进度，真进程被强杀后 journal 仍能准确反映已替换数量。
		_ = writeUpdateInstallJournal(workDir, &j)
		if hooks != nil && hooks.AfterReplace != nil {
			if e := hooks.AfterReplace(f.Name, idx); e != nil {
				if errors.Is(e, errUpdateInstallSimulatedCrash) {
					j.Stage = "interrupted"
					j.Status = "interrupted"
					j.ErrorCode = "install_interrupted"
					j.Error = fmt.Sprintf("模拟断电中断在替换 %s 之后", f.Name)
					_ = writeUpdateInstallJournal(workDir, &j)
					res.Status, res.Stage, res.ErrorCode, res.Error = "interrupted", "interrupted", "install_interrupted", j.Error
					return res
				}
				code := updateInstallErrCode(e, "install_interrupted")
				origMsg := fmt.Sprintf("替换 %s 后中断：%v", f.Name, e)
				return updateInstallFinishRollbackResult(&j, backup, hooks, code, origMsg, &res)
			}
		}
	}

	// 校验阶段：新版本文件完整性与版本标记。
	res.Stage = "verifying"
	j.Stage = "verifying"
	_ = writeUpdateInstallJournal(workDir, &j)
	for _, f := range m.Files {
		tp := filepath.Join(targetDir, f.Name)
		sha, size, e := updateInstallHashFile(tp)
		if e != nil || sha != f.SHA256 || size != f.Size {
			origMsg := fmt.Sprintf("安装后校验 %s 失败（文件不完整或被篡改）", f.Name)
			return updateInstallFinishRollbackResult(&j, backup, hooks, "verify_failed", origMsg, &res)
		}
	}
	raw, e := os.ReadFile(filepath.Join(targetDir, m.VersionFile))
	if e != nil || strings.TrimSpace(string(raw)) != m.Version {
		return updateInstallFinishRollbackResult(&j, backup, hooks, "verify_failed", "安装后版本标记校验不一致", &res)
	}

	// 成功提交。
	j.Stage = "committed"
	j.Status = "installed"
	j.ErrorCode, j.Error, j.ManualNextStep = "", "", ""
	j.RolledBack = false
	_ = os.RemoveAll(backupDir)
	j.BackupRemoved = true
	_ = writeUpdateInstallJournal(workDir, &j)
	res.OK = true
	res.Status = "installed"
	res.Stage = "committed"
	res.RolledBack = false
	res.ErrorCode, res.Error, res.ManualNextStep = "", "", ""
	return res
}

// updateInstallRecoverLocked 在已持有更新锁时按 journal + 备份恢复中断安装。
func updateInstallRecoverLocked(workDir string) (updateInstallResult, error) {
	j, err := readUpdateInstallJournal(workDir)
	if err != nil {
		return updateInstallResult{Status: "failed", ErrorCode: "journal_invalid", Error: err.Error()}, err
	}
	res := updateInstallResult{
		Version: j.Version, PreviousVersion: j.PreviousVersion, BackupDir: j.BackupDir,
		JournalPath: updateInstallJournalPath(workDir), Files: j.Files,
	}
	if j.Status == "installed" || j.Status == "rolled_back" {
		res.OK = j.Status == "installed"
		res.Status = j.Status
		res.Stage = j.Stage
		res.RolledBack = j.RolledBack
		res.ErrorCode = j.ErrorCode
		return res, nil
	}
	if j.Status == "failed" || j.Status == "rollback_failed" {
		res.Status = j.Status
		res.Stage = j.Stage
		res.ErrorCode = j.ErrorCode
		res.ManualNextStep = j.ManualNextStep
		res.RolledBack = j.RolledBack
		if j.Status == "rollback_failed" {
			return res, errors.New(j.Error)
		}
		return res, nil
	}
	if j.BackupDir == "" {
		return res, errors.New("rollback_failed: 缺少备份目录信息")
	}
	raw, err := os.ReadFile(filepath.Join(j.BackupDir, "backup.json"))
	if err != nil {
		j.Stage, j.Status, j.ErrorCode = "rollback_failed", "rollback_failed", "rollback_failed"
		j.Error = "备份清单丢失，无法自动回退"
		j.ManualNextStep = updateInstallManualStep(j.BackupDir, j.TargetDir)
		_ = writeUpdateInstallJournal(workDir, &j)
		res.Status, res.Stage, res.ErrorCode, res.ManualNextStep = "rollback_failed", "rollback_failed", "rollback_failed", j.ManualNextStep
		return res, errors.New(j.Error)
	}
	var backup updateInstallBackupManifest
	if json.Unmarshal(raw, &backup) != nil || backup.Format != "yanban-install-backup" {
		return res, errors.New("rollback_failed: 备份清单损坏")
	}
	restored, rerr := updateInstallRollback(&j, backup, nil)
	res.FilesRestored = restored
	if rerr != nil {
		j.Stage, j.Status, j.ErrorCode = "rollback_failed", "rollback_failed", "rollback_failed"
		j.Error = rerr.Error()
		j.ManualNextStep = updateInstallManualStep(j.BackupDir, j.TargetDir)
		_ = writeUpdateInstallJournal(workDir, &j)
		res.Status, res.Stage, res.ErrorCode, res.Error, res.ManualNextStep = "rollback_failed", "rollback_failed", "rollback_failed", rerr.Error(), j.ManualNextStep
		return res, rerr
	}
	j.Stage, j.Status, j.RolledBack = "rolled_back", "rolled_back", true
	if j.ErrorCode == "" {
		j.ErrorCode = "install_interrupted"
	}
	_ = os.RemoveAll(j.BackupDir)
	j.BackupRemoved = true
	_ = writeUpdateInstallJournal(workDir, &j)
	res.Status, res.Stage, res.RolledBack, res.ErrorCode = "rolled_back", "rolled_back", true, j.ErrorCode
	res.Error = j.Error
	return res, nil
}

// recoverUpdateInstall 公开给启动/恢复路径：读取未完成安装 journal 并回退旧版本。
func recoverUpdateInstall(workDir string) (updateInstallResult, error) {
	lock, err := acquireUpdateInstallLock(workDir)
	if err != nil {
		if errors.Is(err, errUpdateInstallLocked) {
			return updateInstallResult{Status: "lock_busy", Stage: "lock", LockBusy: true, ErrorCode: "install_locked"}, err
		}
		return updateInstallResult{Status: "failed", Stage: "lock", ErrorCode: "lock_failed", Error: err.Error()}, err
	}
	defer lock.release()
	return updateInstallRecoverLocked(workDir)
}
