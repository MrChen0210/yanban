package main

// 诊断包（Rust crates/yanban-core/src/diagnostics.rs 的 Go 重写）：
// 版本 + 系统信息 + 脱敏日志打 zip，只落本机、不自动上传。
// 脱敏走现有 Go Redact（占位符体系）并叠加 AgentShield 密钥行整行
// 移除；任一脱敏失败整包失败，不带原值出包。现有 Go 无诊断包，本文件补缺口。
// HTTP 面：POST /migration/diagnostics {action: create|reveal}。

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type diagnosticsBundle struct {
	Path        string   `json:"path"`
	CreatedAtMS int64    `json:"created_at_ms"`
	Files       []string `json:"files"`
}

func diagnosticsCollectDir(dir string, depth int, files *[]string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if depth < 2 {
				diagnosticsCollectDir(path, depth+1, files)
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Size() > 4*1024*1024 {
			continue
		}
		if strings.EqualFold(filepath.Ext(path), ".log") {
			*files = append(*files, path)
		}
	}
}

func diagnosticsCollectLogFiles(dataDir string) []string {
	files := []string{}
	diagnosticsCollectDir(filepath.Join(dataDir, "logs"), 0, &files)
	diagnosticsCollectDir(filepath.Join(dataDir, "updates-v2"), 0, &files)
	for _, name := range []string{"update.log", "helper.log", "app.log"} {
		path := filepath.Join(dataDir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			files = append(files, path)
		}
	}
	sort.Strings(files)
	out := files[:0]
	for i, f := range files {
		if i == 0 || f != files[i-1] {
			out = append(out, f)
		}
	}
	return out
}

func diagnosticsSystemInfo() string {
	osVersion := "Windows 版本不可用"
	if runtime.GOOS == "windows" {
		// 无黑框：hiddenCommand（CREATE_NO_WINDOW），与 Rust 版一致。
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := hiddenCommand(ctx, "cmd", "/C", "ver").Output()
		if err == nil {
			if text := strings.TrimSpace(string(out)); text != "" {
				osVersion = text
			}
		}
	} else {
		osVersion = runtime.GOOS + " " + runtime.GOARCH
	}
	return fmt.Sprintf("os: %s\narch: %s\nfamily: %s\ncpus: %d\nos_version: %s\n",
		runtime.GOOS, runtime.GOARCH, diagnosticsFamily(), runtime.NumCPU(), osVersion)
}

func diagnosticsFamily() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return "unix"
}

// diagnosticsRedactLog 单份日志脱敏：先 AgentShield 密钥行整行移除，
// 再 Redact 占位体系（分块避开单次 1MiB 上限）；失败返回 error。
func diagnosticsRedactLog(text string) (string, error) {
	text = agentShieldRedactSecrets(text)
	var out strings.Builder
	for len(text) > 0 {
		chunk := text
		if len(chunk) > 512*1024 {
			cut := strings.LastIndex(chunk[:512*1024], "\n")
			if cut <= 0 {
				cut = 512 * 1024
				for cut > 0 && (chunk[cut]&0xC0) == 0x80 {
					cut--
				}
			} else {
				cut++
			}
			chunk = text[:cut]
		}
		masked, _, err := Redact(chunk)
		if err != nil {
			return "", errors.New("诊断日志脱敏失败，已中止生成")
		}
		out.WriteString(masked)
		text = text[len(chunk):]
	}
	return out.String(), nil
}

func diagnosticsCreateBundle(dataDir, version, channel string) (diagnosticsBundle, error) {
	var none diagnosticsBundle
	dir := filepath.Join(dataDir, "diagnostics")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return none, errors.New("无法创建诊断目录")
	}
	stamp := time.Now().Format("20060102-150405")
	path := filepath.Join(dir, "yanban-diagnostics-"+stamp+".zip")
	tmp := filepath.Join(dir, ".yanban-diagnostics-"+stamp+".tmp")

	files := diagnosticsCollectLogFiles(dataDir)
	var logs strings.Builder
	relNames := make([]string, 0, len(files))
	for _, file := range files {
		bytes, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		redacted, err := diagnosticsRedactLog(string(bytes))
		if err != nil {
			return none, err
		}
		name, err := filepath.Rel(dataDir, file)
		if err != nil {
			name = file
		}
		relNames = append(relNames, name)
		fmt.Fprintf(&logs, "===== %s =====\n%s\n\n", name, redacted)
	}
	if logs.Len() == 0 {
		logs.WriteString("本机暂无日志文件；诊断包仍包含版本与系统信息。\n")
	}

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return none, errors.New("诊断包不可写")
	}
	writer := zip.NewWriter(f)
	writeEntry := func(name, body string) error {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			return errors.New("诊断包写入失败")
		}
		if _, err := io.WriteString(entry, body); err != nil {
			return errors.New("诊断包写入失败")
		}
		return nil
	}
	diagnostics := fmt.Sprintf("product: 研伴\nversion: %s\nchannel: %s\ncreated_at_ms: %d\n",
		version, channel, time.Now().UnixMilli())
	for _, entry := range []struct{ name, body string }{
		{"diagnostics.txt", diagnostics},
		{"system-info.txt", diagnosticsSystemInfo()},
		{"logs.txt", logs.String()},
	} {
		if err := writeEntry(entry.name, entry.body); err != nil {
			_ = writer.Close()
			_ = f.Close()
			_ = os.Remove(tmp)
			return none, err
		}
	}
	if err := writer.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return none, errors.New("诊断包收尾失败")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return none, errors.New("诊断包收尾失败")
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return none, errors.New("诊断包提交失败")
	}
	names := []string{"diagnostics.txt", "system-info.txt", "logs.txt"}
	names = append(names, relNames...)
	return diagnosticsBundle{
		Path: path, CreatedAtMS: time.Now().UnixMilli(), Files: names,
	}, nil
}

func diagnosticsReadZipText(path string) (string, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errors.New("诊断包不可读")
		}
		return "", errors.New("诊断包格式无效")
	}
	defer reader.Close()
	var text strings.Builder
	for _, entry := range reader.File {
		if !strings.HasSuffix(entry.Name, ".txt") {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return "", errors.New("诊断包条目不可读")
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return "", errors.New("诊断包条目不可读")
		}
		text.Write(body)
		text.WriteByte('\n')
	}
	return text.String(), nil
}

// --- HTTP 面 ---

type diagnosticsService struct {
	dataDir string
	channel string
}

func (svc *diagnosticsService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/diagnostics" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Action string `json:"action"`
			Path   string `json:"path"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		fail := func(err error) {
			w.WriteHeader(http.StatusBadRequest)
			emitChat(w, map[string]any{"ok": false, "error": err.Error()})
		}
		switch req.Action {
		case "create", "":
			channel := svc.channel
			if channel == "" {
				channel = "stable"
			}
			bundle, err := diagnosticsCreateBundle(svc.dataDir, currentVersion(), channel)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "path": bundle.Path,
				"created_at_ms": bundle.CreatedAtMS, "files": bundle.Files})
		case "reveal":
			root := filepath.Join(svc.dataDir, "diagnostics")
			canonicalRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				canonicalRoot = root
			}
			canonical, err := filepath.EvalSymlinks(req.Path)
			if err != nil {
				fail(errors.New("诊断包不存在"))
				return
			}
			rel, err := filepath.Rel(canonicalRoot, canonical)
			if err != nil || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
				fail(errors.New("诊断包路径无效"))
				return
			}
			opened := false
			if runtime.GOOS == "windows" {
				cmd := hiddenCommand(context.Background(), "explorer.exe", "/select,"+canonical)
				if err := cmd.Start(); err == nil {
					opened = true
					go func() { _ = cmd.Wait() }()
				}
			}
			emitChat(w, map[string]any{"ok": true, "opened": opened, "path": canonical})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
