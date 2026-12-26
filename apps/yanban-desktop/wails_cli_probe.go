package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 本机 CLI 提供方：检测 / 一键自动安装 / 登录引导。
// 安装走各家官方方式：Codex、Claude Code、OpenCode 为官方 npm 包
// （缺 Node.js 时先用 winget 装官方 LTS）；Antigravity 为 Google 官方
// 安装脚本（irm https://antigravity.google/cli/install.ps1 | iex，命令 agy）。
type supportedCLI struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Detected bool   `json:"detected"`
}

type cliSpec struct {
	id, name, cmd string
	npmPackage    string // 非空走 npm 全局安装
	loginArgs     []string
}

var cliSpecs = []cliSpec{
	{id: "codex", name: "Codex CLI", cmd: "codex", npmPackage: "@openai/codex", loginArgs: []string{"login"}},
	{id: "claude", name: "Claude Code", cmd: "claude", npmPackage: "@anthropic-ai/claude-code", loginArgs: []string{"auth", "login"}},
	{id: "antigravity", name: "Antigravity CLI", cmd: "agy", loginArgs: []string{"login"}},
}

func cliSpecByID(id string) (cliSpec, bool) {
	for _, s := range cliSpecs {
		if s.id == id {
			return s, true
		}
	}
	return cliSpec{}, false
}

// cliLookPath 在 PATH 与各官方安装目录里找命令（刚装完 PATH 未刷新也能检测到）。
func cliLookPath(cmd string) (string, error) {
	if p, err := exec.LookPath(cmd); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	var dirs []string
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "npm"))
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "agy", "bin"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{".cmd", ".exe", ".bat", ""}
	}
	for _, d := range dirs {
		for _, ext := range exts {
			p := filepath.Join(d, cmd+ext)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func cliProbe(look func(string) (string, error)) []supportedCLI {
	if look == nil {
		look = cliLookPath
	}
	out := make([]supportedCLI, 0, len(cliSpecs))
	for _, s := range cliSpecs {
		path, e := look(s.cmd)
		// A PATH hit is only detection, not a claim that login or requests work.
		out = append(out, supportedCLI{ID: s.id, Name: s.name, Detected: e == nil && filepath.IsAbs(path)})
	}
	return out
}

func runInstallCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideConsole(cmd)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > 2000 {
		text = text[len(text)-2000:]
	}
	if err != nil {
		return text, fmt.Errorf("%s 执行失败：%w", name, err)
	}
	return text, nil
}

// ensureNPM 缺 Node.js/npm 时用 winget 装官方 Node.js LTS，返回 npm 路径。
func ensureNPM(ctx context.Context) (string, error) {
	if p, err := exec.LookPath("npm"); err == nil {
		return p, nil
	}
	if runtime.GOOS != "windows" {
		return "", fmt.Errorf("未检测到 Node.js/npm，请先安装 Node.js LTS 后再点安装")
	}
	winget, err := exec.LookPath("winget")
	if err != nil {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			cand := filepath.Join(local, "Microsoft", "WindowsApps", "winget.exe")
			if _, e := os.Stat(cand); e == nil {
				winget, err = cand, nil
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("未检测到 Node.js/npm，且系统没有 winget，无法自动安装；请先安装 Node.js LTS 后再点安装")
	}
	if _, err := runInstallCommand(ctx, winget, "install", "--id", "OpenJS.NodeJS.LTS", "-e",
		"--accept-package-agreements", "--accept-source-agreements", "--silent"); err != nil {
		return "", fmt.Errorf("自动安装 Node.js LTS 失败（%v），请手动安装 Node.js 后重试", err)
	}
	for _, cand := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "nodejs", "npm.cmd"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "nodejs", "npm.cmd"),
	} {
		if _, e := os.Stat(cand); e == nil {
			return cand, nil
		}
	}
	if p, err := exec.LookPath("npm"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("Node.js 已安装但没找到 npm，请重启研伴后再点安装")
}

func cliInstall(ctx context.Context, spec cliSpec) (string, error) {
	if spec.npmPackage != "" {
		npm, err := ensureNPM(ctx)
		if err != nil {
			return "", err
		}
		return runInstallCommand(ctx, npm, "install", "-g", spec.npmPackage)
	}
	// Antigravity：Google 官方安装脚本。
	if runtime.GOOS == "windows" {
		return runInstallCommand(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass",
			"-Command", "irm https://antigravity.google/cli/install.ps1 | iex")
	}
	return runInstallCommand(ctx, "bash", "-c", "curl -fsSL https://antigravity.google/cli/install.sh | bash")
}

func cliDiscovery(next http.Handler, look func(string) (string, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/migration/cli") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/migration/cli":
			if r.Method != "GET" {
				http.Error(w, "GET required", 405)
				return
			}
			_ = json.NewEncoder(w).Encode(cliProbe(look))
		case "/migration/cli/login/status":
			if r.Method != "GET" {
				http.Error(w, "GET required", 405)
				return
			}
			sess := cliLoginSessionByID(r.URL.Query().Get("id"))
			if sess == nil {
				w.WriteHeader(404)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": "登录会话不存在，请重新点登录"})
				return
			}
			_ = json.NewEncoder(w).Encode(sess.snapshot())
		case "/migration/cli/install", "/migration/cli/login", "/migration/cli/login/input", "/migration/cli/login/cancel":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			var body struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "请求格式不对", 400)
				return
			}
			if r.URL.Path == "/migration/cli/login/input" || r.URL.Path == "/migration/cli/login/cancel" {
				sess := cliLoginSessionByID(body.ID)
				if sess == nil {
					w.WriteHeader(404)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": "登录会话不存在，请重新点登录"})
					return
				}
				if r.URL.Path == "/migration/cli/login/cancel" {
					sess.cancelLogin()
				} else if err := sess.sendInput(body.Text); err != nil {
					w.WriteHeader(400)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
					return
				}
				_ = json.NewEncoder(w).Encode(sess.snapshot())
				return
			}
			spec, ok := cliSpecByID(body.ID)
			if !ok {
				http.Error(w, "不支持的 CLI", 400)
				return
			}
			if r.URL.Path == "/migration/cli/login" {
				sess, err := startCLILogin(spec)
				if err != nil {
					w.WriteHeader(500)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
					return
				}
				_ = json.NewEncoder(w).Encode(sess.snapshot())
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
			defer cancel()
			out, err := cliInstall(ctx, spec)
			if err != nil {
				w.WriteHeader(500)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false,
					"message": spec.name + " 自动安装失败：" + err.Error(), "detail": out})
				return
			}
			detected := false
			for _, c := range cliProbe(look) {
				if c.ID == spec.id {
					detected = c.Detected
				}
			}
			msg := spec.name + " 已安装。点「登录」完成账号登录后即可使用。"
			if !detected {
				msg = spec.name + " 安装命令已完成，但还没检测到命令，请点「重新检测」；仍没有请重启研伴。"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "detected": detected, "message": msg})
		default:
			next.ServeHTTP(w, r)
		}
	})
}
