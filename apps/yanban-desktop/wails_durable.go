package main

// 状态文件落盘耐久性统一实现（BATCH6 第 6 项）：
//   - 所有 JSON 状态文件写入统一走 durableWriteJSON：同目录临时文件 → Write →
//     fsync → Close → Chmod → 原子 rename 覆盖（Windows 上 os.Rename 走
//     MoveFileEx(MOVEFILE_REPLACE_EXISTING)，失败时短重试）。
//   - 同一路径写入/读取隔离用按路径的进程内互斥锁串行，避免并发写交错损坏。
//   - 读取到损坏/截断/超限 JSON 文件时不崩溃也不静默清空：把原文件原子改名为
//     <path>.corrupt-<时间戳> 隔离备份，返回 recovered=true 与备份路径，调用方
//     以空状态继续并在状态接口标注 recovered/recovered_file。
//   - 旧版本 JSON 文件（字段缺失/新增字段）保持可读：json.Unmarshal 忽略未知字段，
//     调用方按既有默认值补齐。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var durablePathLocks sync.Map // canonical path -> *sync.Mutex

func durableCanonicalPath(path string) string {
	if abs, e := filepath.Abs(path); e == nil {
		path = abs
	}
	return filepath.Clean(path)
}

func durablePathLock(path string) *sync.Mutex {
	key := durableCanonicalPath(path)
	if v, ok := durablePathLocks.Load(key); ok {
		return v.(*sync.Mutex)
	}
	mu := &sync.Mutex{}
	actual, _ := durablePathLocks.LoadOrStore(key, mu)
	return actual.(*sync.Mutex)
}

// durableAtomicWrite 是统一原子落盘入口：临时文件 + fsync + 原子 rename。
func durableAtomicWrite(path string, data []byte, perm os.FileMode) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("状态文件路径为空")
	}
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	return durableAtomicWriteLocked(path, data, perm)
}

func durableAtomicWriteLocked(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	base := filepath.Base(path)
	f, e := os.CreateTemp(dir, "."+base+".tmp-*")
	if e != nil {
		return e
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if perm != 0 {
		if ce := os.Chmod(tmp, perm); ce != nil && runtime.GOOS != "windows" {
			return ce
		}
	}
	// Windows 上目标文件被短暂占用/杀毒扫描时 rename 可能失败，短重试；
	// 不先删除旧文件，避免失败时丢失原状态。
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	var re error
	for i := 0; i < attempts; i++ {
		re = os.Rename(tmp, path)
		if re == nil {
			cleanup = false
			return nil
		}
		if runtime.GOOS == "windows" {
			time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
		}
	}
	return re
}

func durableWriteJSON(path string, v any, perm os.FileMode) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		return e
	}
	return durableAtomicWrite(path, buf.Bytes(), perm)
}

// durableIsolateCorruptLocked 把损坏文件改名隔离为 <path>.corrupt-<时间戳>。
// 调用方需持有 durablePathLock(path) 或确保无并发写。
// durableBackupCorruptCopy 为 fail-closed 安全配置生成损坏副本备份：
//   - 不移动、不覆盖原损坏文件；在旁路生成 <path>.corrupt-<时间戳>-<内容哈希前12位>
//     拷贝（临时文件 fsync 后 rename）；
//   - 按内容 SHA-256 去重：同一目录已存在同哈希的 .corrupt-* 备份时直接复用，
//     重复读取不会无限生成备份；
//   - 备份失败返回错误（调用方如实上报，不改变原读取失败语义）。
func durableBackupCorruptCopy(path string, now func() time.Time) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("备份目标路径为空")
	}
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	return durableBackupCorruptCopyLocked(path, now)
}

// durableBackupCorruptCopyLocked 与 durableBackupCorruptCopy 相同，但要求调用方已持有
// durablePathLock(path)（供已持锁的原子写路径使用，避免不可重入锁死锁）。
func durableBackupCorruptCopyLocked(path string, now func() time.Time) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("备份目标路径为空")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	// 按内容哈希去重：复用已有 .corrupt-* 备份（含历史隔离备份）。
	if entries, re := os.ReadDir(dir); re == nil {
		prefix := base + ".corrupt-"
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasPrefix(ent.Name(), prefix) {
				continue
			}
			p := filepath.Join(dir, ent.Name())
			if old, oe := os.ReadFile(p); oe == nil {
				oldSum := sha256.Sum256(old)
				if hex.EncodeToString(oldSum[:]) == hash {
					return p, nil
				}
			}
		}
	}
	if now == nil {
		now = time.Now
	}
	stamp := now().Format("20060102-150405")
	backup := path + ".corrupt-" + stamp + "-" + hash[:12]
	for i := 1; i < 1000; i++ {
		if _, se := os.Stat(backup); errors.Is(se, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.corrupt-%s-%s-%03d", path, stamp, hash[:12], i)
	}
	f, e := os.CreateTemp(dir, "."+base+".corrupt-copy-*")
	if e != nil {
		return "", e
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return "", e
	}
	if ce := os.Chmod(tmp, 0600); ce != nil && runtime.GOOS != "windows" {
		return "", ce
	}
	if e = os.Rename(tmp, backup); e != nil {
		return "", e
	}
	cleanup = false
	return backup, nil
}

// 供测试模拟备份失败；生产始终指向 durableBackupCorruptCopy。
var durableBackupCorruptCopyFn = durableBackupCorruptCopy

// durableBackupCorrupt 调用可注入备份实现，返回 backup 与备份失败错误。
func durableBackupCorrupt(path string, now func() time.Time) (string, error) {
	return durableBackupCorruptCopyFn(path, now)
}

func durableIsolateCorruptLocked(path string, now func() time.Time) (string, error) {
	if _, e := os.Stat(path); e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return "", nil
		}
		return "", e
	}
	if now == nil {
		now = time.Now
	}
	stamp := now().Format("20060102-150405")
	backup := path + ".corrupt-" + stamp
	for i := 1; i < 1000; i++ {
		if _, e := os.Stat(backup); errors.Is(e, os.ErrNotExist) {
			break
		}
		backup = fmt.Sprintf("%s.corrupt-%s-%03d", path, stamp, i)
	}
	if e := os.Rename(path, backup); e != nil {
		return "", e
	}
	return backup, nil
}

// durableIsolateCorrupt 把损坏状态文件原子改名为 <path>.corrupt-<时间戳>。
func durableIsolateCorrupt(path string, now func() time.Time) (string, error) {
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	return durableIsolateCorruptLocked(path, now)
}

// durableReadFile 读取状态文件原始字节；若文件为空/超限则视为损坏并隔离备份，
// 返回 exists=true, recovered=true, backup=<备份路径>, err=nil（调用方按空状态继续）。
func durableReadFile(path string, maxBytes int64, now func() time.Time) (data []byte, exists, recovered bool, backup string, err error) {
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	f, e := os.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil, false, false, "", nil
	}
	if e != nil {
		return nil, false, false, "", e
	}
	if maxBytes > 0 {
		data, e = io.ReadAll(io.LimitReader(f, maxBytes+1))
	} else {
		data, e = io.ReadAll(f)
	}
	_ = f.Close()
	if e != nil {
		return nil, true, false, "", e
	}
	if (maxBytes > 0 && int64(len(data)) > maxBytes) || len(bytes.TrimSpace(data)) == 0 {
		bp, ie := durableIsolateCorruptLocked(path, now)
		if ie != nil {
			return nil, true, false, "", fmt.Errorf("状态文件损坏且隔离备份失败：%v", ie)
		}
		return nil, true, true, bp, nil
	}
	return data, true, false, "", nil
}

// durableReadJSON: 文件不存在返回 exists=false。若 JSON 损坏/截断/超限：
// 隔离损坏文件并返回 exists=true, recovered=true, backup=<备份路径>, err=nil，
// 调用方应按空状态继续。其他 I/O 错误返回 err（不隔离、不静默清空）。
func durableReadJSON(path string, maxBytes int64, v any, now func() time.Time) (exists bool, recovered bool, backup string, err error) {
	mu := durablePathLock(path)
	mu.Lock()
	defer mu.Unlock()
	f, e := os.Open(path)
	if errors.Is(e, os.ErrNotExist) {
		return false, false, "", nil
	}
	if e != nil {
		return false, false, "", e
	}
	var data []byte
	if maxBytes > 0 {
		data, e = io.ReadAll(io.LimitReader(f, maxBytes+1))
	} else {
		data, e = io.ReadAll(f)
	}
	_ = f.Close()
	if e != nil {
		return true, false, "", e
	}
	corrupt := false
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		corrupt = true
	} else if len(bytes.TrimSpace(data)) == 0 {
		// 空文件视为损坏（写入中途截断），隔离后按空状态启动。
		corrupt = true
	} else if ue := json.Unmarshal(data, v); ue != nil {
		corrupt = true
	}
	if corrupt {
		bp, ie := durableIsolateCorruptLocked(path, now)
		if ie != nil {
			return true, false, "", fmt.Errorf("状态文件损坏且隔离备份失败：%v", ie)
		}
		return true, true, bp, nil
	}
	return true, false, "", nil
}
