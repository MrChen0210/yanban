package main

// BATCH10: 用户数据备份 / 导出 / 校验 / 恢复（纯标准库 archive/zip）。
// - 导出包 = zip（manifest.json + data/<相对路径>）；manifest 含格式版本、创建时间、
//   app 版本、包含范围、逐文件 size/sha256，以及默认排除的密钥/凭据规则与命中清单；
// - 密钥/凭据类文件（*.dpapi、cli-auth/、connectors-state.json、voice 权重等）默认不导出；
// - 导入先完整校验（包大小/文件数/路径穿越/清单格式/文件清单一一对应/大小+SHA256），
//   校验通过后解到暂存目录；恢复前把将被覆盖的现有文件快照到回滚目录，逐文件原子替换；
//   任一步失败回滚到恢复前字节状态并保留回滚目录供人工排查；回滚也失败时明确报
//   backup_rollback_failed 与人工恢复下一步；
// - 恢复后若某文件内容为损坏 JSON，读取方仍走各 Store 既有 fail-closed 隔离备份策略。

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	backupFormatName        = "yanban-user-backup"
	backupManifestSchema    = 1
	backupMaxManifestBytes  = 4 << 20
	backupMaxSingleFileSize = 128 << 20
	backupMaxTotalSize      = 512 << 20
	backupMaxFileCount      = 20000
)

var (
	backupMaxPackageBytes int64 = 256 << 20
	backupFreeSpaceFn           = updatePlatformFreeSpace
	backupStagingMargin   int64 = 4 << 20
	backupIncludedFiles         = []string{
		"conversations.json",
		"preferences.json",
		"projects.json",
		"shared-memory.json",
		"room-messages.json",
		"scheduled-tasks.json",
		"artifacts.json",
		"experts-state.json",
		"knowledge.json",
		"ecosystem-state.json",
		"usage-events.json",
		"delegation-runs.json",
		"embedding-config.json",
		"assistant-windows.json",
		"room-tasks.json",
		"assistant-gate.json",
	}
	backupExcludedRules = []backupManifestExcluded{
		{Pattern: "*.dpapi", Reason: "系统凭据库/DPAPI 加密配置默认不导出"},
		{Pattern: "cli-auth/", Reason: "CLI 授权目录与登录态默认不导出，避免泄露或挤掉本机登录"},
		{Pattern: "connectors-state.json", Reason: "连接器凭据/令牌状态默认不导出"},
		{Pattern: "room-bindings.dpapi", Reason: "房间配对凭据默认不导出"},
		{Pattern: "wechat-session.dpapi", Reason: "微信会话凭据默认不导出"},
		{Pattern: "*.key, *.pem, *.p12, *.pfx", Reason: "密钥/证书类文件默认不导出"},
		{Pattern: "voice-dafeiyu/", Reason: "语音模型权重体积大且受许可约束，不随用户数据导出"},
	}
)

type backupManifestFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifestExcluded struct {
	Pattern string `json:"pattern"`
	Reason  string `json:"reason"`
}

// BATCH12: 导出时显式列出被跳过的条目（符号链接/重解析点/非普通文件/越界路径等），不静默丢文件。
type backupSkippedFile struct {
	Path   string `json:"path"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// BATCH12: 恢复失败时逐文件列出的失败清单（路径/错误码/错误信息）。
type backupRestoreFailure struct {
	Path      string `json:"path"`
	ErrorCode string `json:"error_code"`
	Error     string `json:"error"`
}

type backupManifestScope struct {
	IncludedPatterns []string `json:"included_patterns"`
	SecretsExcluded  bool     `json:"secrets_excluded"`
	Note             string   `json:"note"`
}

type backupManifest struct {
	Format        string                   `json:"format"`
	Version       int                      `json:"version"`
	AppVersion    string                   `json:"app_version"`
	CreatedAtMS   int64                    `json:"created_at_ms"`
	CreatedAt     string                   `json:"created_at"`
	Scope         backupManifestScope      `json:"scope"`
	Files         []backupManifestFile     `json:"files"`
	Excluded      []backupManifestExcluded `json:"excluded"`
	ExcludedFound []string                 `json:"excluded_found,omitempty"`
	Skipped       []backupSkippedFile      `json:"skipped,omitempty"`
	SkippedCount  int                      `json:"skipped_count,omitempty"`
	TotalBytes    int64                    `json:"total_bytes"`
	FileCount     int                      `json:"file_count"`
	// BATCH11: 旧版本兼容标注（version 缺省/0、缺新字段、含旧字段时置 true 并说明）。
	LegacyCompat bool   `json:"legacy_compat,omitempty"`
	LegacyNote   string `json:"legacy_note,omitempty"`
}

type backupStagedFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	StagedPath string `json:"-"`
}

type backupStaging struct {
	Dir      string
	Manifest backupManifest
	Files    []backupStagedFile
}

type backupRollbackEntry struct {
	Path       string `json:"path"`
	Existed    bool   `json:"existed"`
	Size       int64  `json:"size,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	BackupFile string `json:"backup_file,omitempty"`
}

type backupRestoreResult struct {
	OK                  bool                   `json:"ok"`
	Status              string                 `json:"status"` // completed | rolled_back | rollback_failed
	RestoredCount       int                    `json:"restored_count"`
	RestoredFiles       []string               `json:"restored_files"`
	RolledBack          bool                   `json:"rolled_back"`
	RollbackError       string                 `json:"rollback_error,omitempty"`
	RollbackBackupDir   string                 `json:"rollback_backup_dir,omitempty"`
	ManualNextStep      string                 `json:"manual_next_step,omitempty"`
	ErrorCode           string                 `json:"error_code,omitempty"`
	Error               string                 `json:"error,omitempty"`
	Manifest            *backupManifest        `json:"manifest,omitempty"`
	Entries             []backupManifestFile   `json:"entries,omitempty"`
	FailedFiles         []backupRestoreFailure `json:"failed_files,omitempty"`
	CommittedBeforeFail int                    `json:"committed_before_fail,omitempty"`
}

func backupRandomID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func backupErr(code, msg string) error { return errWith(code, msg) }

// backupIsNoSpace / backupIsPermission 识别真实 I/O 写失败（Windows: 112/39/28 磁盘满，
// 5/只读属性权限拒绝）并映射为稳定错误码；不会改动系统 ACL。
func backupIsNoSpace(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uintptr(errno) {
		case 28, 39, 112: // ENOSPC / ERROR_HANDLE_DISK_FULL / ERROR_DISK_FULL
			return true
		}
	}
	return false
}

func backupIsPermission(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && uintptr(errno) == 5 {
		return true
	}
	return false
}

func backupWriteErr(stage string, err error) error {
	code := "backup_export_failed"
	if backupIsNoSpace(err) {
		code = "backup_disk_full"
	} else if backupIsPermission(err) {
		code = "backup_permission_denied"
	}
	return backupErr(code, stage+"："+err.Error())
}

func backupCommitWriteErr(path string, err error) error {
	code := "backup_commit_failed"
	if backupIsNoSpace(err) {
		code = "backup_disk_full"
	} else if backupIsPermission(err) {
		code = "backup_permission_denied"
	}
	return backupErr(code, "写入恢复文件失败："+path+"："+err.Error())
}

func backupDataRoot(s *ecosystemService) string {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return ""
	}
	return filepath.Dir(s.path)
}

func backupRelAllowed(rel string) bool {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return false
	}
	for _, f := range backupIncludedFiles {
		if rel == f {
			return true
		}
	}
	if strings.HasPrefix(rel, "installed-skills/") {
		rest := strings.TrimPrefix(rel, "installed-skills/")
		return rest != "" && !strings.Contains(rest, "..")
	}
	return false
}

func backupValidateRel(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "\\:\x00") || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", backupErr("backup_path_traversal", "备份条目路径包含绝对路径/盘符/反斜杠等非法字符："+raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", backupErr("backup_path_traversal", "备份条目路径包含越界/空段："+raw)
		}
	}
	clean, err := sandboxSafeRel(raw)
	if err != nil || clean != raw {
		return "", backupErr("backup_path_traversal", "备份条目路径不安全："+raw)
	}
	if !backupRelAllowed(clean) {
		return "", backupErr("backup_path_not_allowed", "备份条目不在用户数据允许范围内："+raw)
	}
	return clean, nil
}

func backupSecureTarget(root, rel string) (string, error) {
	clean, err := backupValidateRel(rel)
	if err != nil {
		return "", err
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	cur := rootAbs
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if sandboxIsReparse(info) {
			return "", backupErr("backup_target_unsafe", "恢复目标路径经过符号链接/junction，已拒绝："+rel)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", backupErr("backup_target_unsafe", "恢复目标父路径不是目录："+rel)
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", backupErr("backup_target_unsafe", "恢复目标不是普通文件："+rel)
		}
	}
	return filepath.Join(rootAbs, filepath.FromSlash(clean)), nil
}

// backupAtomicCopyFile 以流式复制 + fsync + 同目录原子 rename 写入目标，避免整文件载入内存
// （BATCH11 百 MB 级备份恢复内存有界）。
func backupAtomicCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".yanban-restore-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		// Windows 目标文件为只读属性时 rename 会失败；清掉只读位后再试一次，仍失败则明确报错。
		if chErr := os.Chmod(dst, 0o600); chErr == nil {
			if err2 := os.Rename(tmpPath, dst); err2 == nil {
				cleanup = false
				return nil
			}
		}
		return err
	}
	cleanup = false
	return nil
}

func backupHashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func backupCollectFiles(dataRoot string) ([]string, []string, []backupSkippedFile, error) {
	var rels []string
	var skipped []backupSkippedFile
	seen := map[string]bool{}
	skip := func(rel, code, reason string) {
		rel = strings.TrimSpace(filepath.ToSlash(rel))
		if rel == "" {
			rel = "."
		}
		skipped = append(skipped, backupSkippedFile{Path: rel, Code: code, Reason: reason})
	}
	for _, name := range backupIncludedFiles {
		p := filepath.Join(dataRoot, name)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if sandboxIsReparse(info) {
			skip(name, "symlink_reparse", "符号链接/重解析点（junction）默认跳过，不跟随出界")
			continue
		}
		if !info.Mode().IsRegular() {
			skip(name, "not_regular", "非普通文件默认跳过（不导出目录/设备文件）")
			continue
		}
		rels = append(rels, name)
		seen[name] = true
	}
	skillRoot := filepath.Join(dataRoot, "installed-skills")
	if info, err := os.Lstat(skillRoot); err == nil {
		if sandboxIsReparse(info) || !info.IsDir() {
			skip("installed-skills", "symlink_reparse", "installed-skills 为符号链接/重解析点或非目录，整目录跳过不跟随")
		} else {
			_ = filepath.WalkDir(skillRoot, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d == nil {
					if p != skillRoot {
						rel, _ := filepath.Rel(dataRoot, p)
						skip(rel, "walk_error", "读取目录项失败："+err.Error())
					}
					return nil
				}
				if p == skillRoot {
					return nil
				}
				info, ie := d.Info()
				if ie != nil {
					rel, _ := filepath.Rel(dataRoot, p)
					skip(rel, "stat_error", "无法读取文件属性："+ie.Error())
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if sandboxIsReparse(info) {
					rel, _ := filepath.Rel(dataRoot, p)
					skip(rel, "symlink_reparse", "符号链接/重解析点（junction）默认跳过，不跟随出界")
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					return nil
				}
				if !info.Mode().IsRegular() {
					rel, _ := filepath.Rel(dataRoot, p)
					skip(rel, "not_regular", "非普通文件默认跳过")
					return nil
				}
				rel, re := filepath.Rel(dataRoot, p)
				if re != nil {
					skip(rel, "path_invalid", "无法计算相对路径")
					return nil
				}
				rel = filepath.ToSlash(rel)
				if _, e := backupValidateRel(rel); e != nil {
					skip(rel, "path_not_allowed", e.Error())
					return nil
				}
				if !seen[rel] {
					rels = append(rels, rel)
					seen[rel] = true
				}
				return nil
			})
		}
	}
	sort.Strings(rels)
	sort.SliceStable(skipped, func(i, j int) bool { return skipped[i].Path < skipped[j].Path })
	excluded := backupFindExcluded(dataRoot)
	return rels, excluded, skipped, nil
}

func backupFindExcluded(dataRoot string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(rel string) {
		if rel != "" && !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	entries, err := os.ReadDir(dataRoot)
	if err != nil {
		return out
	}
	for _, ent := range entries {
		name := ent.Name()
		ext := strings.ToLower(filepath.Ext(name))
		switch {
		case name == "connectors-state.json", name == "cli-auth", name == "voice-dafeiyu":
			add(name)
		case ext == ".dpapi", ext == ".key", ext == ".pem", ext == ".p12", ext == ".pfx":
			add(name)
		}
	}
	sort.Strings(out)
	return out
}

func (s *ecosystemService) backupDefaultOutPath() string {
	dir := filepath.Join(backupDataRoot(s), "backups")
	_ = os.MkdirAll(dir, 0o700)
	stamp := time.Now().Format("20060102-150405")
	base := filepath.Join(dir, "yanban-backup-"+stamp+".zip")
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	for i := 1; i < 1000; i++ {
		p := strings.TrimSuffix(base, ".zip") + fmt.Sprintf("-%03d.zip", i)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
	}
	return base
}

// exportUserBackup 生成 zip+manifest 用户数据导出包。
func (s *ecosystemService) exportUserBackup(outPath string) (map[string]any, error) {
	root := backupDataRoot(s)
	if root == "" {
		return nil, backupErr("backup_storage_unavailable", "用户数据目录不可用")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, backupErr("backup_storage_unavailable", "无法访问用户数据目录")
	}
	outPath = strings.TrimSpace(outPath)
	if outPath == "" {
		outPath = s.backupDefaultOutPath()
	}
	if abs, err := filepath.Abs(outPath); err == nil {
		outPath = abs
	}
	if _, err := os.Stat(outPath); err == nil {
		return nil, backupErr("backup_output_exists", "导出目标文件已存在，请换一个路径以免覆盖")
	}
	rels, excludedFound, skippedFound, err := backupCollectFiles(root)
	if err != nil {
		return nil, backupErr("backup_export_failed", "读取用户数据失败："+err.Error())
	}
	if len(rels) > backupMaxFileCount {
		return nil, backupErr("backup_too_large", fmt.Sprintf("待导出文件数超过上限 %d", backupMaxFileCount))
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return nil, backupErr("backup_export_failed", "无法创建导出目录："+err.Error())
	}
	// BATCH11: 导出前磁盘空间预检（按源文件总大小 + 4MB 余量），不足明确报错不写半成品。
	var plannedBytes int64
	for _, rel := range rels {
		info, ierr := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if ierr != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
			return nil, backupErr("backup_export_failed", "文件不可读或不是普通文件："+rel)
		}
		if info.Size() > backupMaxSingleFileSize {
			return nil, backupErr("backup_too_large", "单个文件超过导出上限："+rel)
		}
		plannedBytes += info.Size()
		if plannedBytes > backupMaxTotalSize {
			return nil, backupErr("backup_too_large", "导出总大小超过上限")
		}
	}
	if backupFreeSpaceFn != nil {
		free, ferr := backupFreeSpaceFn(filepath.Dir(outPath))
		if ferr != nil {
			return nil, backupErr("backup_disk_check_failed", "无法检查导出目录剩余磁盘空间："+ferr.Error())
		}
		need := plannedBytes + backupStagingMargin
		if free < need {
			return nil, backupErr("backup_disk_full", fmt.Sprintf("导出目录剩余空间不足：可用 %d 字节，预计至少需要 %d 字节（源数据 %d + 安全余量）", free, need, plannedBytes))
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(outPath), ".yanban-backup-*.tmp")
	if err != nil {
		return nil, backupWriteErr("无法创建导出临时文件", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	zw := zip.NewWriter(tmp)
	defer func() {
		// BATCH13: 任一写入/注入失败提前返回时也要先关闭 zip writer 与文件句柄，
		// 再删除临时文件；否则 Windows 下句柄占用会残留 .yanban-backup-*.tmp。
		_ = zw.Close()
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	manifest := backupManifest{
		Format: backupFormatName, Version: backupManifestSchema, AppVersion: currentVersion(),
		CreatedAtMS: time.Now().UnixMilli(), CreatedAt: time.Now().Format(time.RFC3339),
		Scope: backupManifestScope{
			IncludedPatterns: append([]string{}, backupIncludedFiles...),
			SecretsExcluded:  true,
			Note:             "仅包含白名单用户数据文件与 installed-skills/；密钥/凭据/模型权重默认排除",
		},
		Excluded:      append([]backupManifestExcluded{}, backupExcludedRules...),
		ExcludedFound: excludedFound,
		Skipped:       skippedFound,
		SkippedCount:  len(skippedFound),
	}
	manifest.Scope.IncludedPatterns = append(manifest.Scope.IncludedPatterns, "installed-skills/**")
	var total int64
	for fi, rel := range rels {
		if s.backupExportHook != nil {
			if herr := s.backupExportHook(rel, fi); herr != nil {
				return nil, backupWriteErr("写入导出包失败："+rel, herr)
			}
		}
		srcPath := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(srcPath)
		if err != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
			return nil, backupErr("backup_export_failed", "文件不可读或不是普通文件："+rel)
		}
		if info.Size() > backupMaxSingleFileSize {
			return nil, backupErr("backup_too_large", "单个文件超过导出上限："+rel)
		}
		if total+info.Size() > backupMaxTotalSize {
			return nil, backupErr("backup_too_large", "导出总大小超过上限")
		}
		sum, size, err := backupHashFile(srcPath)
		if err != nil {
			return nil, backupErr("backup_export_failed", "计算文件哈希失败："+rel)
		}
		w, err := zw.Create("data/" + rel)
		if err != nil {
			return nil, backupWriteErr("写入导出包失败", err)
		}
		src, err := os.Open(srcPath)
		if err != nil {
			return nil, backupErr("backup_export_failed", "读取文件失败："+rel)
		}
		_, cerr := io.Copy(w, src)
		_ = src.Close()
		if cerr != nil {
			return nil, backupWriteErr("写入导出包失败", cerr)
		}
		manifest.Files = append(manifest.Files, backupManifestFile{Path: rel, Size: size, SHA256: sum})
		total += size
	}
	manifest.TotalBytes = total
	manifest.FileCount = len(manifest.Files)
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, backupErr("backup_export_failed", "编码 manifest 失败")
	}
	mw, err := zw.Create("manifest.json")
	if err != nil {
		return nil, backupWriteErr("写入 manifest 失败", err)
	}
	if _, err := mw.Write(manifestRaw); err != nil {
		return nil, backupWriteErr("写入 manifest 失败", err)
	}
	if err := zw.Close(); err != nil {
		_ = tmp.Close()
		return nil, backupWriteErr("关闭导出包失败", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, backupWriteErr("同步导出包失败", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, backupWriteErr("关闭导出包失败", err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return nil, backupWriteErr("保存导出包失败", err)
	}
	cleanup = false
	zipSHA, zipSize, _ := backupHashFile(outPath)
	return map[string]any{
		"ok": true, "path": outPath, "size_bytes": zipSize, "sha256": zipSHA,
		"manifest": manifest, "file_count": manifest.FileCount,
		"skipped": skippedFound, "skipped_count": len(skippedFound),
	}, nil
}

func backupParseAndValidatePackage(zipPath, dataRoot string, extract bool) (*backupStaging, error) {
	info, err := os.Stat(zipPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, backupErr("backup_not_found", "备份包不存在")
		}
		return nil, backupErr("backup_unreadable", "备份包不可读："+err.Error())
	}
	if !info.Mode().IsRegular() {
		return nil, backupErr("backup_invalid_path", "备份包不是普通文件")
	}
	if info.Size() > backupMaxPackageBytes {
		return nil, backupErr("backup_too_large", fmt.Sprintf("备份包大小 %d 超过上限 %d 字节", info.Size(), backupMaxPackageBytes))
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, backupErr("backup_zip_invalid", "备份包不是有效 zip："+err.Error())
	}
	defer zr.Close()
	var manifestRaw []byte
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		name := f.Name
		if name == "" || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
			return nil, backupErr("backup_path_traversal", "备份包包含非法条目路径："+name)
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." || seg == "" {
				return nil, backupErr("backup_path_traversal", "备份包条目路径包含越界/空段："+name)
			}
		}
		if f.Mode()&os.ModeSymlink != 0 || !f.Mode().IsRegular() {
			return nil, backupErr("backup_unexpected_entry", "备份包包含目录/符号链接/非普通文件条目："+name)
		}
		if name == "manifest.json" {
			if manifestRaw != nil {
				return nil, backupErr("backup_manifest_invalid", "备份包存在重复 manifest.json")
			}
			if f.UncompressedSize64 > backupMaxManifestBytes {
				return nil, backupErr("backup_manifest_invalid", "manifest.json 超过大小上限")
			}
			rc, err := f.Open()
			if err != nil {
				return nil, backupErr("backup_zip_invalid", "读取 manifest 失败")
			}
			manifestRaw, err = io.ReadAll(io.LimitReader(rc, backupMaxManifestBytes+1))
			_ = rc.Close()
			if err != nil || len(manifestRaw) > backupMaxManifestBytes {
				return nil, backupErr("backup_manifest_invalid", "读取 manifest 失败或超过上限")
			}
			continue
		}
		if !strings.HasPrefix(name, "data/") {
			return nil, backupErr("backup_unexpected_entry", "备份包包含未知条目："+name)
		}
		rel := strings.TrimPrefix(name, "data/")
		clean, verr := backupValidateRel(rel)
		if verr != nil {
			return nil, verr
		}
		if _, dup := entries[clean]; dup {
			return nil, backupErr("backup_unexpected_entry", "备份包包含重复条目："+clean)
		}
		entries[clean] = f
	}
	if manifestRaw == nil {
		return nil, backupErr("backup_manifest_missing", "备份包缺少 manifest.json")
	}
	compatFields := map[string]bool{
		"format": true, "version": true, "app_version": true, "created_at_ms": true, "created_at": true,
		"scope": true, "files": true, "excluded": true, "excluded_found": true,
		"total_bytes": true, "file_count": true, "legacy_compat": true, "legacy_note": true,
		"skipped": true, "skipped_count": true,
	}
	rawMap := map[string]json.RawMessage{}
	_ = json.Unmarshal(manifestRaw, &rawMap)
	var manifest backupManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, backupErr("backup_manifest_invalid", "manifest.json 解析失败："+err.Error())
	}
	if manifest.Format != backupFormatName {
		return nil, backupErr("backup_manifest_invalid", "备份包格式不受支持（"+manifest.Format+"）；下一步：确认选择的是研伴导出的用户数据备份包")
	}
	var legacyNotes []string
	if _, has := rawMap["version"]; !has {
		legacyNotes = append(legacyNotes, "缺少 version 字段，按 v1 兼容")
		manifest.Version = backupManifestSchema
	} else if manifest.Version == 0 {
		legacyNotes = append(legacyNotes, "version=0，按 v1 兼容")
		manifest.Version = backupManifestSchema
	} else if manifest.Version > backupManifestSchema {
		return nil, backupErr("backup_version_unsupported", fmt.Sprintf("备份包版本 %d 高于当前支持的版本 %d；下一步：请先升级研伴到支持该备份版本的版本后再恢复", manifest.Version, backupManifestSchema))
	} else if manifest.Version < 1 {
		return nil, backupErr("backup_version_unsupported", fmt.Sprintf("备份包版本 %d 非法；下一步：重新导出用户数据备份", manifest.Version))
	}
	for k := range rawMap {
		if !compatFields[k] {
			legacyNotes = append(legacyNotes, "忽略未知旧字段 "+k)
		}
	}
	for _, miss := range []string{"app_version", "created_at_ms", "created_at", "scope", "excluded", "total_bytes", "file_count"} {
		if _, ok := rawMap[miss]; !ok {
			legacyNotes = append(legacyNotes, "缺少字段 "+miss+"，按默认值兼容")
		}
	}
	if strings.TrimSpace(manifest.AppVersion) == "" {
		manifest.AppVersion = "legacy/unknown"
	}
	if manifest.Scope.IncludedPatterns == nil {
		manifest.Scope.IncludedPatterns = []string{}
	}
	if manifest.Scope.Note == "" {
		manifest.Scope.SecretsExcluded = true
		manifest.Scope.Note = "旧版备份 manifest 未提供 scope.note；仍按现行密钥排除策略校验"
	}
	if manifest.Excluded == nil {
		manifest.Excluded = []backupManifestExcluded{}
	}
	if manifest.Files == nil {
		manifest.Files = []backupManifestFile{}
	}
	if len(manifest.Files) > backupMaxFileCount {
		return nil, backupErr("backup_too_large", "manifest 文件数超过上限")
	}
	seen := map[string]bool{}
	var declaredTotal int64
	for _, mf := range manifest.Files {
		clean, verr := backupValidateRel(mf.Path)
		if verr != nil {
			return nil, verr
		}
		if clean != mf.Path {
			return nil, backupErr("backup_path_traversal", "manifest 文件路径未规范化："+mf.Path)
		}
		if seen[clean] {
			return nil, backupErr("backup_manifest_invalid", "manifest 文件路径重复："+clean)
		}
		seen[clean] = true
		if mf.Size < 0 || mf.Size > backupMaxSingleFileSize {
			return nil, backupErr("backup_too_large", "manifest 文件大小超出上限："+clean)
		}
		if len(mf.SHA256) != 64 {
			return nil, backupErr("backup_manifest_invalid", "manifest sha256 非法："+clean)
		}
		if _, err := hex.DecodeString(mf.SHA256); err != nil {
			return nil, backupErr("backup_manifest_invalid", "manifest sha256 非法："+clean)
		}
		declaredTotal += mf.Size
		if declaredTotal > backupMaxTotalSize {
			return nil, backupErr("backup_too_large", "manifest 声明总大小超过上限")
		}
		if _, ok := entries[clean]; !ok {
			return nil, backupErr("backup_missing_entry", "备份包缺少 manifest 声明的文件："+clean)
		}
	}
	for rel := range entries {
		if !seen[rel] {
			return nil, backupErr("backup_unexpected_entry", "备份包包含 manifest 未声明的文件："+rel)
		}
	}
	// 旧版 manifest 可能缺 total_bytes/file_count：缺失或 0 时按实际文件表补齐；非 0 不一致则拒绝。
	if manifest.TotalBytes == 0 {
		manifest.TotalBytes = declaredTotal
	} else if manifest.TotalBytes != declaredTotal {
		return nil, backupErr("backup_manifest_invalid", fmt.Sprintf("manifest total_bytes=%d 与实际文件总大小 %d 不一致；下一步：重新导出备份包", manifest.TotalBytes, declaredTotal))
	}
	if manifest.FileCount == 0 {
		manifest.FileCount = len(manifest.Files)
	} else if manifest.FileCount != len(manifest.Files) {
		return nil, backupErr("backup_manifest_invalid", fmt.Sprintf("manifest file_count=%d 与实际文件数 %d 不一致；下一步：重新导出备份包", manifest.FileCount, len(manifest.Files)))
	}
	if len(legacyNotes) > 0 {
		manifest.LegacyCompat = true
		manifest.LegacyNote = strings.Join(legacyNotes, "；")
	}
	if extract {
		// BATCH11: 恢复解包前磁盘空间预检（声明总大小 + 4MB 余量），不足明确报错不留暂存半成品。
		if backupFreeSpaceFn != nil {
			free, ferr := backupFreeSpaceFn(dataRoot)
			if ferr != nil {
				return nil, backupErr("backup_disk_check_failed", "无法检查恢复目录剩余磁盘空间："+ferr.Error())
			}
			need := declaredTotal + backupStagingMargin
			if free < need {
				return nil, backupErr("backup_disk_full", fmt.Sprintf("恢复目录剩余空间不足：可用 %d 字节，预计至少需要 %d 字节（备份数据 %d + 安全余量）", free, need, declaredTotal))
			}
		}
	}
	st := &backupStaging{Manifest: manifest, Files: make([]backupStagedFile, 0, len(manifest.Files))}
	if extract {
		dir, err := os.MkdirTemp(dataRoot, ".backup-staging-")
		if err != nil {
			return nil, backupErr("backup_stage_failed", "无法创建暂存目录："+err.Error())
		}
		st.Dir = dir
	}
	cleanup := func() {
		if st.Dir != "" {
			_ = os.RemoveAll(st.Dir)
		}
	}
	for _, mf := range manifest.Files {
		zf := entries[mf.Path]
		rc, err := zf.Open()
		if err != nil {
			cleanup()
			return nil, backupErr("backup_zip_invalid", "读取备份条目失败："+mf.Path)
		}
		stagedPath := ""
		var dst *os.File
		if extract {
			stagedPath = filepath.Join(st.Dir, "data", filepath.FromSlash(mf.Path))
			if err := os.MkdirAll(filepath.Dir(stagedPath), 0o700); err != nil {
				_ = rc.Close()
				cleanup()
				return nil, backupErr("backup_stage_failed", "创建暂存文件失败："+mf.Path)
			}
			dst, err = os.OpenFile(stagedPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				_ = rc.Close()
				cleanup()
				return nil, backupErr("backup_stage_failed", "写入暂存文件失败："+mf.Path)
			}
		}
		h := sha256.New()
		var w io.Writer = h
		if dst != nil {
			w = io.MultiWriter(h, dst)
		}
		written, err := io.Copy(w, io.LimitReader(rc, mf.Size+1))
		_ = rc.Close()
		if dst != nil {
			if serr := dst.Sync(); serr != nil && err == nil {
				err = serr
			}
			if cerr := dst.Close(); cerr != nil && err == nil {
				err = cerr
			}
		}
		if err != nil {
			cleanup()
			return nil, backupErr("backup_zip_invalid", "读取备份条目失败："+mf.Path+"："+err.Error())
		}
		if written != mf.Size {
			cleanup()
			return nil, backupErr("backup_size_mismatch", fmt.Sprintf("文件 %s 大小校验失败：期望 %d 实际 %d", mf.Path, mf.Size, written))
		}
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, mf.SHA256) {
			cleanup()
			return nil, backupErr("backup_checksum_mismatch", fmt.Sprintf("文件 %s SHA256 校验失败", mf.Path))
		}
		st.Files = append(st.Files, backupStagedFile{Path: mf.Path, Size: mf.Size, SHA256: mf.SHA256, StagedPath: stagedPath})
	}
	return st, nil
}

func (s *ecosystemService) validateUserBackup(path string) (map[string]any, error) {
	root := backupDataRoot(s)
	st, err := backupParseAndValidatePackage(strings.TrimSpace(path), root, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok": true, "valid": true, "path": path, "manifest": st.Manifest,
		"files": st.Files, "verified_count": len(st.Files),
		"total_bytes": st.Manifest.TotalBytes, "excluded_found": st.Manifest.ExcludedFound,
	}, nil
}

func backupRollback(dataRoot, rollbackDir string, entries []backupRollbackEntry, rollbackHook func(string) error) error {
	var errs []string
	for i := len(entries) - 1; i >= 0; i-- {
		ent := entries[i]
		if rollbackHook != nil {
			if herr := rollbackHook(ent.Path); herr != nil {
				errs = append(errs, ent.Path+": 回滚钩子失败: "+herr.Error())
				continue
			}
		}
		target, err := backupSecureTarget(dataRoot, ent.Path)
		if err != nil {
			errs = append(errs, ent.Path+": "+err.Error())
			continue
		}
		if ent.Existed {
			src := filepath.Join(rollbackDir, "files", filepath.FromSlash(ent.Path))
			if err := backupAtomicCopyFile(src, target); err != nil {
				errs = append(errs, ent.Path+": 恢复旧文件失败: "+err.Error())
			}
		} else {
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				errs = append(errs, ent.Path+": 清理新文件失败: "+err.Error())
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "；"))
	}
	return nil
}

// restoreUserBackup 先暂存校验，再原子替换；失败自动回滚并保留回滚快照。
func (s *ecosystemService) restoreUserBackup(path string) (backupRestoreResult, error) {
	res := backupRestoreResult{Status: "failed", RestoredFiles: []string{}}
	root := backupDataRoot(s)
	if root == "" {
		err := backupErr("backup_storage_unavailable", "用户数据目录不可用")
		res.ErrorCode, res.Error = "backup_storage_unavailable", err.Error()
		return res, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		err = backupErr("backup_storage_unavailable", "无法访问用户数据目录")
		res.ErrorCode, res.Error = "backup_storage_unavailable", err.Error()
		return res, err
	}
	staging, err := backupParseAndValidatePackage(strings.TrimSpace(path), root, true)
	if err != nil {
		res.Error = err.Error()
		if code, _, ok := splitErrCode(err); ok {
			res.ErrorCode = code
		} else {
			res.ErrorCode = "backup_validation_failed"
		}
		return res, err
	}
	defer os.RemoveAll(staging.Dir)
	res.Manifest = &staging.Manifest
	for _, mf := range staging.Manifest.Files {
		res.Entries = append(res.Entries, mf)
	}
	rollbackDir := filepath.Join(root, ".backup-rollback-"+backupRandomID())
	if err := os.MkdirAll(filepath.Join(rollbackDir, "files"), 0o700); err != nil {
		err = backupErr("backup_rollback_setup_failed", "无法创建回滚快照目录")
		res.ErrorCode, res.Error = "backup_rollback_setup_failed", err.Error()
		return res, err
	}
	rollbackEntries := make([]backupRollbackEntry, 0, len(staging.Files))
	// 1) 快照将被覆盖的现有文件（校验目标路径安全，拒绝 reparse 逃逸）。
	for _, sf := range staging.Files {
		target, err := backupSecureTarget(root, sf.Path)
		if err != nil {
			_ = os.RemoveAll(rollbackDir)
			res.Error = err.Error()
			if code, _, ok := splitErrCode(err); ok {
				res.ErrorCode = code
			} else {
				res.ErrorCode = "backup_target_unsafe"
			}
			res.FailedFiles = append(res.FailedFiles, backupRestoreFailure{Path: sf.Path, ErrorCode: res.ErrorCode, Error: err.Error()})
			return res, err
		}
		ent := backupRollbackEntry{Path: sf.Path}
		if info, statErr := os.Lstat(target); statErr == nil {
			if info.IsDir() || sandboxIsReparse(info) || !info.Mode().IsRegular() {
				_ = os.RemoveAll(rollbackDir)
				err := backupErr("backup_target_unsafe", "恢复目标不是普通文件："+sf.Path)
				res.ErrorCode, res.Error = "backup_target_unsafe", err.Error()
				res.FailedFiles = append(res.FailedFiles, backupRestoreFailure{Path: sf.Path, ErrorCode: "backup_target_unsafe", Error: err.Error()})
				return res, err
			}
			sum, size, rerr := backupHashFile(target)
			if rerr != nil {
				_ = os.RemoveAll(rollbackDir)
				err := backupErr("backup_rollback_setup_failed", "读取现有文件失败："+sf.Path)
				res.ErrorCode, res.Error = "backup_rollback_setup_failed", err.Error()
				res.FailedFiles = append(res.FailedFiles, backupRestoreFailure{Path: sf.Path, ErrorCode: "backup_rollback_setup_failed", Error: err.Error()})
				return res, err
			}
			backupFile := filepath.Join(rollbackDir, "files", filepath.FromSlash(sf.Path))
			if werr := backupAtomicCopyFile(target, backupFile); werr != nil {
				_ = os.RemoveAll(rollbackDir)
				err := backupErr("backup_rollback_setup_failed", "保存回滚快照失败："+sf.Path)
				res.ErrorCode, res.Error = "backup_rollback_setup_failed", err.Error()
				res.FailedFiles = append(res.FailedFiles, backupRestoreFailure{Path: sf.Path, ErrorCode: "backup_rollback_setup_failed", Error: err.Error()})
				return res, err
			}
			ent.Existed, ent.Size, ent.SHA256, ent.BackupFile = true, size, sum, "files/"+sf.Path
		}
		rollbackEntries = append(rollbackEntries, ent)
	}
	if metaRaw, merr := json.MarshalIndent(map[string]any{
		"created_at_ms": time.Now().UnixMilli(), "files": rollbackEntries,
	}, "", "  "); merr == nil {
		_ = durableAtomicWrite(filepath.Join(rollbackDir, "rollback.json"), metaRaw, 0o600)
	}
	// 2) 暂存已校验：逐文件原子替换；任一步失败回滚。
	committed := 0
	for _, sf := range staging.Files {
		if s.backupCommitHook != nil {
			if herr := s.backupCommitHook(sf.Path, committed); herr != nil {
				cause := backupErr("backup_commit_failed", "写入恢复文件失败："+sf.Path+"："+herr.Error())
				if backupIsNoSpace(herr) || backupIsPermission(herr) {
					cause = backupCommitWriteErr(sf.Path, herr)
				}
				return s.backupCommitFailure(root, rollbackDir, rollbackEntries, res, committed, cause, sf.Path)
			}
		}
		target, err := backupSecureTarget(root, sf.Path)
		if err != nil {
			return s.backupCommitFailure(root, rollbackDir, rollbackEntries, res, committed, err, sf.Path)
		}
		if err := backupAtomicCopyFile(sf.StagedPath, target); err != nil {
			return s.backupCommitFailure(root, rollbackDir, rollbackEntries, res, committed, backupCommitWriteErr(sf.Path, err), sf.Path)
		}
		committed++
		res.RestoredFiles = append(res.RestoredFiles, sf.Path)
	}
	_ = os.RemoveAll(rollbackDir)
	res.OK = true
	res.Status = "completed"
	res.RestoredCount = len(res.RestoredFiles)
	return res, nil
}

func (s *ecosystemService) backupCommitFailure(root, rollbackDir string, entries []backupRollbackEntry, res backupRestoreResult, committed int, cause error, failedPath string) (backupRestoreResult, error) {
	res.RestoredFiles = []string{}
	res.RestoredCount = 0
	res.CommittedBeforeFail = committed
	res.RollbackBackupDir = rollbackDir
	res.Error = cause.Error()
	if code, _, ok := splitErrCode(cause); ok {
		res.ErrorCode = code
	} else {
		res.ErrorCode = "backup_commit_failed"
	}
	res.FailedFiles = append(res.FailedFiles, backupRestoreFailure{Path: failedPath, ErrorCode: res.ErrorCode, Error: cause.Error()})
	rbErr := backupRollback(root, rollbackDir, entries, s.backupRollbackHook)
	if rbErr == nil {
		res.Status = "rolled_back"
		res.RolledBack = true
		_ = os.RemoveAll(rollbackDir)
		res.RollbackBackupDir = ""
	} else {
		res.Status = "rollback_failed"
		res.RolledBack = false
		res.RollbackError = rbErr.Error()
		res.ErrorCode = "backup_rollback_failed"
		res.ManualNextStep = "自动回滚未完全成功：请关闭占用文件的程序，使用回滚快照目录 " + rollbackDir + " 中的 files/ 与 rollback.json 手动恢复旧文件；不要重启前继续写入数据"
	}
	return res, cause
}

func splitErrCode(err error) (string, string, bool) {
	if err == nil {
		return "", "", false
	}
	msg := err.Error()
	if i := strings.Index(msg, ": "); i > 0 {
		code := msg[:i]
		if strings.HasPrefix(code, "backup_") {
			return code, msg[i+2:], true
		}
	}
	return "", msg, false
}

// ---- ecosystem actions ----

func (s *ecosystemService) actionExportUserData(raw json.RawMessage) (any, bool, error) {
	var in struct {
		OutPath string `json:"out_path"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	res, e := s.exportUserBackup(in.OutPath)
	if e != nil {
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	return res, true, nil
}

func (s *ecosystemService) actionValidateUserBackup(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if strings.TrimSpace(in.Path) == "" {
		e := backupErr("backup_path_required", "path 必填")
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	res, e := s.validateUserBackup(in.Path)
	if e != nil {
		return map[string]any{"ok": false, "valid": false, "error": e.Error()}, true, e
	}
	return res, true, nil
}

func (s *ecosystemService) actionRestoreUserBackup(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path string `json:"path"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if strings.TrimSpace(in.Path) == "" {
		e := backupErr("backup_path_required", "path 必填")
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	res, e := s.restoreUserBackup(in.Path)
	if e != nil {
		return res, true, e
	}
	out := map[string]any{
		"ok": true, "status": res.Status, "restored_count": res.RestoredCount,
		"restored_files": res.RestoredFiles, "rolled_back": res.RolledBack,
		"manifest": res.Manifest,
	}
	return out, true, nil
}

// actionClearUserData 数据管理页「清空全部数据」：删全部对话、项目与
// 本地记忆（设置/备份/审计日志保留），写一条清理日志并回计数。
// 此前 data_clear 在 Go 版没有后端，按钮点了只报「尚未迁移」。
func (s *ecosystemService) actionClearUserData(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	if !in.Confirm {
		e := backupErr("clear_not_confirmed", "清空数据需要先确认")
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	root := backupDataRoot(s)
	if root == "" {
		e := backupErr("backup_storage_unavailable", "用户数据目录不可用")
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	counts := map[string]int{}
	for _, name := range []string{"conversations.json", "projects.json", "shared-memory.json"} {
		path := filepath.Join(root, name)
		n := 0
		if data, err := os.ReadFile(path); err == nil {
			var arr []json.RawMessage
			if json.Unmarshal(data, &arr) == nil {
				n = len(arr)
			}
		} else if !os.IsNotExist(err) {
			e := backupErr("clear_failed", "读取 "+name+" 失败："+err.Error())
			return map[string]any{"ok": false, "error": e.Error()}, true, e
		}
		if err := durableAtomicWrite(path, []byte("[]"), 0600); err != nil {
			e := backupErr("clear_failed", "清空 "+name+" 失败："+err.Error())
			return map[string]any{"ok": false, "error": e.Error()}, true, e
		}
		counts[name] = n
	}
	logPath := filepath.Join(root, "data-clear-log.json")
	entry := map[string]any{
		"at_ms":            time.Now().UnixMilli(),
		"removed_tasks":    counts["conversations.json"],
		"removed_projects": counts["projects.json"],
		"removed_memories": counts["shared-memory.json"],
	}
	var entries []map[string]any
	if data, err := os.ReadFile(logPath); err == nil {
		_ = json.Unmarshal(data, &entries)
	}
	entries = append(entries, entry)
	if len(entries) > 100 {
		entries = entries[len(entries)-100:]
	}
	if err := durableWriteJSON(logPath, entries, 0600); err != nil {
		e := backupErr("clear_failed", "清理日志写入失败："+err.Error())
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	return map[string]any{
		"ok": true, "removed_tasks": counts["conversations.json"],
		"removed_projects": counts["projects.json"],
		"removed_memories": counts["shared-memory.json"], "path": logPath,
	}, true, nil
}


// 选择器导入：前端文件选择器读到的 zip 字节落到数据目录临时文件，
// 再走与路径导入完全相同的校验/恢复管线，临时文件用后即删。
func (s *ecosystemService) backupBytesToTemp(name, b64 string) (string, func(), error) {
	if strings.TrimSpace(b64) == "" {
		return "", nil, backupErr("backup_file_required", "请先选择备份文件")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return "", nil, backupErr("backup_file_invalid", "备份文件读取失败，请重新选择")
	}
	if int64(len(raw)) > backupMaxPackageBytes {
		return "", nil, backupErr("backup_too_large", "备份文件超过大小上限")
	}
	root := backupDataRoot(s)
	if root == "" {
		return "", nil, backupErr("backup_storage_unavailable", "用户数据目录不可用")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, backupErr("backup_storage_unavailable", "无法访问用户数据目录")
	}
	f, err := os.CreateTemp(root, ".import-*.zip")
	if err != nil {
		return "", nil, backupErr("backup_storage_unavailable", "无法暂存所选备份文件")
	}
	tmp := f.Name()
	cleanup := func() { _ = os.Remove(tmp) }
	if _, err := f.Write(raw); err != nil {
		_ = f.Close(); cleanup()
		return "", nil, backupErr("backup_storage_unavailable", "无法暂存所选备份文件")
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, backupErr("backup_storage_unavailable", "无法暂存所选备份文件")
	}
	_ = name
	return tmp, cleanup, nil
}

func (s *ecosystemService) actionValidateUserBackupBytes(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name   string `json:"name"`
		Base64 string `json:"base64"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	tmp, cleanup, e := s.backupBytesToTemp(in.Name, in.Base64)
	if e != nil {
		return map[string]any{"ok": false, "valid": false, "error": e.Error()}, true, e
	}
	defer cleanup()
	res, e := s.validateUserBackup(tmp)
	if e != nil {
		return map[string]any{"ok": false, "valid": false, "error": e.Error()}, true, e
	}
	res["path"] = in.Name
	return res, true, nil
}

func (s *ecosystemService) actionRestoreUserBackupBytes(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name   string `json:"name"`
		Base64 string `json:"base64"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	tmp, cleanup, e := s.backupBytesToTemp(in.Name, in.Base64)
	if e != nil {
		return map[string]any{"ok": false, "error": e.Error()}, true, e
	}
	defer cleanup()
	res, e := s.restoreUserBackup(tmp)
	if e != nil {
		return res, true, e
	}
	return map[string]any{
		"ok": true, "status": res.Status, "restored_count": res.RestoredCount,
		"restored_files": res.RestoredFiles, "rolled_back": res.RolledBack,
		"manifest": res.Manifest,
	}, true, nil
}
