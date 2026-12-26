package main

// REA 逆向分析接入（主人学逆向用）：技能内置 + MCP 连接器真检测/真握手。
//
// 来源（2026-12-26 核实）：REA = Reverse Engineer Anything，公开仓库
// github.com/morluto/rea（MIT），npm 包 rea-agents，技能名
// reverse-engineer-anything（skills.sh/morluto/rea/reverse-engineer-anything），
// 本地 MCP 以 stdio 启动：npx -y rea-agents@<版本> mcp。
// 本机实测：rea-agents 7.2.0，initialize 返回 serverInfo rea/7.2.0，
// tools/list 共 288 个工具；doctor 显示 Node 正常、Ghidra/IDA/JADX/Kuna
// 未配置时如实报 missing_analysis_engine，不影响 MCP 本身握手。
//
// 合法用途边界（写进技能与界面文案）：只分析自有软件、已获授权的软件、
// 开源软件与合法学习样本；不用于绕过授权/DRM/付费墙、不破解商业工具
// 许可证（IDA/Hopper/JEB 须自备合法授权，REA 不提供任何密钥）。
// 本模块只做工具检测、安装引导与 MCP 握手验证，不接收用户传入的
// 任意命令或目标文件路径，避免变成通用命令执行入口。
import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// reaPinnedVersion 固定版本：与实测一致，避免 @latest 静默漂移；
// 用户可在连接器配置里改 rea_version（只接受 x.y.z 形态）。
const reaPinnedVersion = "7.2.0"

// reaUpstreamCommit 内置中文技能所依据的上游提交（核实当日仓库 HEAD）。
const reaUpstreamCommit = "a4d0ef1d207adedfcfa1bafe2a6a08a5c7ddabc5"

var reaVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// reaSkillIdentity 内置技能在已安装技能库中的身份，与上游同名同源；
// 正文是研伴中文改写版（非上游原文逐字复制），依据提交见上。
var reaSkillIdentity = skillIdentity{
	Owner: "morluto", Repo: "rea",
	ID: "reverse-engineer-anything", Revision: reaUpstreamCommit,
}

// reaSkillText 内置技能正文（中文注释版）。
// 约束：对话选用技能时 task-text 上限 5000 字节，故正文控制在限内；
// frontmatter 的 name 必须与技能 ID 一致（安装校验要求）。
const reaSkillText = `---
name: reverse-engineer-anything
description: 用 REA（Reverse Engineer Anything）MCP 分析自有或已授权软件：先分诊目标类型，再按证据链调查，最后标注未知项。仅限合法学习、自有软件分析与互操作研究。
---

# REA 逆向调查（研伴中文版）

来源：morluto/rea（MIT，github.com/morluto/rea），npm 包 rea-agents。
本文件为中文改写版，工作流与上游技能一致，细节以 REA 工具返回的
Evidence（证据）为准。

## 使用边界（先确认，再动手）
- 只分析：自己写的软件、已获书面授权的软件、开源软件、合法学习样本
  （如 CTF 题目、自备测试程序）。
- 不做：绕过授权校验/DRM/付费墙、破解商业工具许可证、窃取凭据、
  未经授权分析他人系统。IDA/Hopper/JEB 须自备合法授权。
- 分析副本，不动原件；结论与证据一起交付，不凭猜测下结论。

## 第一步：分诊（选对工具，别一上来反编译）
先判断目标类型，再选 REA 工具族：
- 原生二进制（PE/ELF/Mach-O）：binary_overview 看全景，
  inspect_binary_layout / inspect_file_strings 看结构与字符串，
  深挖函数走 Ghidra/IDA/Hopper/Kuna（需本机已装对应引擎）。
- JavaScript/Electron 应用：analyze_javascript_application 看模块、
  路由与 IPC，先理清主进程/渲染进程边界。
- .NET 程序集：inspect_managed_artifact；Android APK 走 JADX；
  WASM/Go/Rust 分别用 inspect_wasm_artifact / inspect_go_binary /
  inspect_rust_binary；未知文件先 inspect_artifact 定性。

## 第二步：证据链调查
1. 写清问题：一句话说清要查什么（如「保存按钮把数据写到哪」）。
2. 由外向内：字符串/导入表/模块关系 → 交叉引用 → 具体函数，
   每一步引用工具返回的地址、符号或片段，不跳步。
3. 区分三档：已观察（工具直接返回）、已推断（由证据推出，写明
   推理）、未知（还没查到，列出来，不要编）。
4. 动态验证：静态结论能用运行观察核对的，核对后再写进结论。

## 第三步：交付
- 结论 + 证据出处（工具名、函数/地址、关键片段）+ 未知项清单。
- 要复刻功能时，先写清行为规格（输入、输出、边界条件）再写代码，
  用自己的实现，不复制对方受版权保护的代码与资源。
- 工具缺失时如实说缺什么（如未装 Ghidra），给安装引导，不假装查过。

## 常用入口
- 连接器页「REA 逆向分析」可检测本机工具并验证 MCP 连接。
- 终端等价命令：npx -y rea-agents@7.2.0 doctor --json（只读体检）。
`

// reaTool 单个逆向工具的检测结果（不回传完整路径，只给状态与引导）。
type reaTool struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Detected bool   `json:"detected"`
	Version  string `json:"version,omitempty"`
	Required bool   `json:"required"` // true=REA 基础运行必需；false=按目标选装
	Hint     string `json:"hint"`     // 未装时的中文安装引导
	Source   string `json:"source"`   // 官方来源说明（不给第三方下载站）
}

type reaService struct {
	skills     *skillInstallStore
	connectors *connectorStore
	// 以下为测试注入点；nil 时用真实实现。
	look       func(string) (string, error)
	getenv     func(string) string
	stat       func(string) (os.FileInfo, error)
	runVersion func(ctx context.Context, path string, args ...string) string
	startMCP   func(ctx context.Context, env []string, version string) (io.WriteCloser, io.Reader, func(), error)
}

func (s *reaService) lookPath(cmd string) (string, error) {
	if s.look != nil {
		return s.look(cmd)
	}
	return cliLookPath(cmd)
}
func (s *reaService) env(key string) string {
	if s.getenv != nil {
		return s.getenv(key)
	}
	return os.Getenv(key)
}
func (s *reaService) statPath(p string) (os.FileInfo, error) {
	if s.stat != nil {
		return s.stat(p)
	}
	return os.Stat(p)
}

// reaConfigValues 读连接器里保存的 REA 配置（版本与各引擎路径）；
// 读不到就用空配置，不阻断检测。
func (s *reaService) reaConfigValues() map[string]string {
	if s.connectors == nil {
		return map[string]string{}
	}
	s.connectors.mu.Lock()
	defer s.connectors.mu.Unlock()
	all, err := s.connectors.read()
	if err != nil {
		return map[string]string{}
	}
	if st, ok := all["rea-reverse"]; ok && st.Values != nil {
		return st.Values
	}
	return map[string]string{}
}

// reaVersion 生效版本：配置合法才用配置，否则固定版。
func (s *reaService) reaVersion() string {
	if v := strings.TrimSpace(s.reaConfigValues()["rea_version"]); reaVersionPattern.MatchString(v) {
		return v
	}
	return reaPinnedVersion
}

// reaEngineEnv 把配置/环境里的引擎路径组装成子进程环境（白名单键，
// 不透传任意用户输入的键名）。
func (s *reaService) reaEngineEnv() []string {
	cfg := s.reaConfigValues()
	pairs := []struct{ envKey, cfgKey string }{
		{"GHIDRA_INSTALL_DIR", "ghidra_dir"},
		{"JAVA_HOME", "java_home"},
		{"REA_IDA_MCP_CONFIG", "ida_mcp_config"},
		{"REA_JADX_MCP_JAR", "jadx_jar"},
		{"REA_KUNA_COMMAND", "kuna_command"},
	}
	env := os.Environ()
	for _, p := range pairs {
		if v := strings.TrimSpace(cfg[p.cfgKey]); v != "" {
			env = append(env, p.envKey+"="+v)
		}
	}
	return env
}

// reaEnvValue 引擎路径生效值：连接器配置优先，其次环境变量。
func (s *reaService) reaEnvValue(envKey, cfgKey string) string {
	if v := strings.TrimSpace(s.reaConfigValues()[cfgKey]); v != "" {
		return v
	}
	return strings.TrimSpace(s.env(envKey))
}

func (s *reaService) versionOf(ctx context.Context, path string, args ...string) string {
	if s.runVersion != nil {
		return s.runVersion(ctx, path, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, args...)
	hideConsole(cmd)
	out, _ := cmd.CombinedOutput() // java -version 走 stderr，合并读
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}

// detect 检测本机逆向工具链：基础必需（Node/npx）+ 按目标选装的引擎。
// 只报告检测到与否和版本首行，不回传完整路径。
func (s *reaService) detect(ctx context.Context) []reaTool {
	tools := []reaTool{}
	addCmd := func(id, name string, required bool, cmds []string, verArgs []string, hint, source string) {
		t := reaTool{ID: id, Name: name, Required: required, Hint: hint, Source: source}
		for _, cmd := range cmds {
			if p, err := s.lookPath(cmd); err == nil && filepath.IsAbs(p) {
				t.Detected = true
				if len(verArgs) > 0 {
					t.Version = s.versionOf(ctx, p, verArgs...)
				}
				break
			}
		}
		tools = append(tools, t)
	}
	addCmd("node", "Node.js", true, []string{"node"}, []string{"-v"},
		"REA 需要 Node.js 22.x（≥22.23.4）/ 24.x（≥24.22.1）/ 26.12.1+；缺失时先装官方 LTS，装完重启研伴再检测。",
		"nodejs.org 官方安装包")
	addCmd("npx", "npx（随 Node 安装）", true, []string{"npx"}, []string{"-v"},
		"npx 随 Node.js 一起安装；有 Node 没 npx 时重装官方 Node.js LTS。",
		"nodejs.org 官方安装包")
	addCmd("rea", "REA 命令行（可选）", false, []string{"rea"}, []string{"--version"},
		"不装全局也能用：研伴通过 npx -y rea-agents@"+s.reaVersion()+" mcp 启动；想在终端常用可 npm install --global rea-agents@"+s.reaVersion()+"。",
		"npm 包 rea-agents / github.com/morluto/rea（只认这两个官方来源，没有官方 .exe 下载）")
	addCmd("java", "Java JDK（Ghidra/JADX 用）", false, []string{"java"}, []string{"-version"},
		"深挖原生二进制（Ghidra）或 APK（JADX）才需要；REA 7.2 的 doctor 要求 64 位 JDK 25 或更新，装好后可在连接器配置里填 JAVA_HOME。",
		"JDK 官方发行版（如 Eclipse Temurin / Oracle JDK）")

	// Ghidra：配置/环境变量指向安装目录，或 PATH 里有 analyzeHeadless。
	ghidra := reaTool{ID: "ghidra", Name: "Ghidra（原生反编译，免费）",
		Hint:   "装 Ghidra 12.x（≥12.2）+ 64 位 JDK 25+，把安装目录填到连接器配置「Ghidra 安装目录」或设环境变量 GHIDRA_INSTALL_DIR；REA 不代装 Ghidra/Java。",
		Source: "Ghidra 官方发布（NSA 开源）"}
	if dir := s.reaEnvValue("GHIDRA_INSTALL_DIR", "ghidra_dir"); dir != "" {
		headless := filepath.Join(dir, "support", "analyzeHeadless")
		if runtime.GOOS == "windows" {
			headless += ".bat"
		}
		if info, err := s.statPath(headless); err == nil && !info.IsDir() {
			ghidra.Detected = true
		}
	}
	if !ghidra.Detected {
		if p, err := s.lookPath("analyzeHeadless"); err == nil && filepath.IsAbs(p) {
			ghidra.Detected = true
		}
	}
	tools = append(tools, ghidra)

	// IDA：REA 走上游 IDA MCP 注册文件；或本机有 ida64 命令。
	ida := reaTool{ID: "ida", Name: "IDA Pro（商业，须自备授权）",
		Hint:   "已有合法 IDA 授权时，装上游 IDA MCP 后把注册 JSON 路径填到连接器配置或设 REA_IDA_MCP_CONFIG；没有授权就用免费的 Ghidra，不要用破解版。",
		Source: "Hex-Rays 官方授权"}
	if cfg := s.reaEnvValue("REA_IDA_MCP_CONFIG", "ida_mcp_config"); cfg != "" {
		if info, err := s.statPath(cfg); err == nil && !info.IsDir() {
			ida.Detected = true
		}
	}
	if !ida.Detected {
		if p, err := s.lookPath("ida64"); err == nil && filepath.IsAbs(p) {
			ida.Detected = true
		}
	}
	tools = append(tools, ida)

	addCmd("hopper", "Hopper（商业，macOS 为主）", false, []string{"hopper", "Hopper"}, nil,
		"Hopper 主要在 macOS 上用，Windows 上 REA 不代装；Windows 学原生逆向优先 Ghidra。",
		"Hopper 官方授权")
	// JADX：REA 需要 jadx-headless-mcp JAR 路径。
	jadx := reaTool{ID: "jadx", Name: "JADX（Android APK 反编译）",
		Hint:   "分析 APK 才需要：下载 jadx-headless-mcp 的 JAR（按 REA doctor 给的版本与 SHA-256 校验），把路径填到连接器配置或设 REA_JADX_MCP_JAR，并备好完整 JDK。",
		Source: "JADX / jadx-headless-mcp 官方发布"}
	if jar := s.reaEnvValue("REA_JADX_MCP_JAR", "jadx_jar"); jar != "" {
		if info, err := s.statPath(jar); err == nil && !info.IsDir() {
			jadx.Detected = true
		}
	}
	if !jadx.Detected {
		if p, err := s.lookPath("jadx"); err == nil && filepath.IsAbs(p) {
			jadx.Detected = true
		}
	}
	tools = append(tools, jadx)

	kuna := reaTool{ID: "kuna", Name: "Kuna（开源反编译器）",
		Hint:   "可选的原生反编译引擎：自备 kuna 可执行文件后把路径填到连接器配置或设 REA_KUNA_COMMAND；REA 不代下载。",
		Source: "Kuna 官方发布"}
	if cmd := s.reaEnvValue("REA_KUNA_COMMAND", "kuna_command"); cmd != "" {
		if info, err := s.statPath(cmd); err == nil && !info.IsDir() {
			kuna.Detected = true
		}
	}
	if !kuna.Detected {
		if p, err := s.lookPath("kuna"); err == nil && filepath.IsAbs(p) {
			kuna.Detected = true
		}
	}
	tools = append(tools, kuna)
	return tools
}

// reaMCPResult MCP 握手验证结果：真启动子进程、真走 initialize+tools/list。
type reaMCPResult struct {
	OK          bool     `json:"ok"`
	Server      string   `json:"server,omitempty"`
	Version     string   `json:"version,omitempty"`
	Protocol    string   `json:"protocol,omitempty"`
	ToolCount   int      `json:"tool_count,omitempty"`
	SampleTools []string `json:"sample_tools,omitempty"`
	Note        string   `json:"note"`
}

// startRealMCP 真启动 REA MCP（stdio）：固定命令形态，版本已校验，
// 不接受任何用户传入的命令片段。
func (s *reaService) startRealMCP(ctx context.Context, env []string, version string) (io.WriteCloser, io.Reader, func(), error) {
	npx, err := s.lookPath("npx")
	if err != nil || !filepath.IsAbs(npx) {
		return nil, nil, nil, errors.New("未检测到 npx：请先安装 Node.js LTS（22/24），重启研伴后再验证")
	}
	cmd := exec.CommandContext(ctx, npx, "-y", "rea-agents@"+version, "mcp")
	cmd.Env = env
	hideConsole(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, nil, nil, err
	}
	return stdin, stdout, func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}, nil
}

// probeMCP 验证 MCP 真接通：initialize 握手 + tools/list 计数。
// 首次运行 npx 要下载 rea-agents 包，给足超时；不分析任何目标文件。
func (s *reaService) probeMCP(ctx context.Context) (reaMCPResult, error) {
	version := s.reaVersion()
	start := s.startMCP
	if start == nil {
		start = s.startRealMCP
	}
	pctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	stdin, stdout, cleanup, err := start(pctx, s.reaEngineEnv(), version)
	if err != nil {
		return reaMCPResult{}, err
	}
	defer cleanup()
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"yanban","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}
	for _, line := range requests {
		if _, err = io.WriteString(stdin, line+"\n"); err != nil {
			return reaMCPResult{}, errors.New("REA MCP 写入失败：" + err.Error())
		}
	}
	result := reaMCPResult{Note: "MCP 已真接通。深挖原生/APK 还需对应引擎（Ghidra/JADX 等），缺引擎时先按检测引导安装；只分析自有或已授权软件。"}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), 8<<20) // tools/list 响应可达数百 KB
	seenInit, seenTools := false, false
	for scanner.Scan() {
		var msg struct {
			ID     int `json:"id"`
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
				ServerInfo      struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue // 跳过非 JSON-RPC 行（如 npm 提示走 stdout 时）
		}
		switch msg.ID {
		case 1:
			seenInit = true
			result.Server = msg.Result.ServerInfo.Name
			result.Version = msg.Result.ServerInfo.Version
			result.Protocol = msg.Result.ProtocolVersion
		case 2:
			seenTools = true
			result.ToolCount = len(msg.Result.Tools)
			for i, tool := range msg.Result.Tools {
				if i >= 12 {
					break
				}
				result.SampleTools = append(result.SampleTools, tool.Name)
			}
		}
		if seenInit && seenTools {
			result.OK = result.Server != "" && result.ToolCount > 0
			return result, nil
		}
	}
	if err = scanner.Err(); err != nil {
		return reaMCPResult{}, errors.New("读取 REA MCP 响应失败：" + err.Error())
	}
	return reaMCPResult{}, errors.New("REA MCP 未完成握手（initialize/tools/list 无完整响应），请确认 Node 版本与网络后重试")
}

// installSkill 把内置中文技能装进已安装技能库（对话里可选用）；
// 已装且校验通过时幂等返回，不重复报错。
func (s *reaService) installSkill() (bool, error) {
	if s.skills == nil {
		return false, errors.New("技能库不可用")
	}
	if _, err := s.skills.load(reaSkillIdentity); err == nil {
		return true, nil // 已安装
	}
	if _, err := s.skills.install(reaSkillIdentity, []byte(reaSkillText)); err != nil {
		if errors.Is(err, os.ErrExist) {
			// 目录在但校验不过：如实报，不覆盖用户文件。
			return false, errors.New("已安装目录存在但校验未通过，未覆盖；请检查 installed-skills 后重试")
		}
		return false, err
	}
	return false, nil
}

// reaMiddleware REA 接口：detect（工具检测）/ mcp-probe（真握手）/
// skill（内置技能正文）/ skill-install（装进技能库）。
func reaMiddleware(next http.Handler, skills *skillInstallStore, connectors *connectorStore) http.Handler {
	svc := &reaService{skills: skills, connectors: connectors}
	return svc.middleware(next)
}

func (s *reaService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/rea" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q struct {
			Action string `json:"action"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(code int, msg string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
		}
		switch q.Action {
		case "detect":
			emit(map[string]any{
				"ok": true, "version": s.reaVersion(), "tools": s.detect(r.Context()),
				"note": "基础必需是 Node.js+npx；Ghidra/IDA/JADX/Kuna 按分析目标选装。只分析自有或已授权软件。",
			})
		case "mcp-probe":
			result, err := s.probeMCP(r.Context())
			if err != nil {
				fail(502, err.Error())
				return
			}
			emit(result)
		case "skill":
			installed := false
			if s.skills != nil {
				_, err := s.skills.load(reaSkillIdentity)
				installed = err == nil
			}
			emit(map[string]any{
				"ok": true, "id": reaSkillIdentity.ID,
				"source": "morluto/rea", "revision": reaUpstreamCommit,
				"installed": installed, "text": reaSkillText,
			})
		case "skill-install":
			already, err := s.installSkill()
			if err != nil {
				fail(409, err.Error())
				return
			}
			emit(map[string]any{
				"ok": true, "already_installed": already,
				"id": reaSkillIdentity.ID, "source": "morluto/rea",
				"note": "已装进技能库，到「对话」里选用 reverse-engineer-anything 即可。",
			})
		default:
			fail(400, "unknown action")
		}
	})
}
