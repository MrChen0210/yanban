package main

// Go 重写 orchestration.rs 的执行层：CLI agent（codex/opencode/claude/
// antigravity 参数拼装、流式日志 humanize、输出解析、超时杀进程树）
// 与 model agent（parse_model_writes、路径校验、权限门、改前快照、
// 落盘）。全部经 hiddenCommand 启动，Windows 无黑框（.cmd/.bat 走
// cmd.exe /d /c + CREATE_NO_WINDOW，.ps1 走 powershell 隐藏窗口，
// 对齐 Rust command_for 的 creation_flags(0x08000000)）。
//
// 差异（如实标注）：
//   - Go 现行 CLI 目录已删 OpenCode 入口（wails_cli_probe.go），
//     targets 不再探测 opencode；执行层保留其参数拼装，恢复的旧
//     checkpoint/reassign 指到 opencode 仍可真执行。
//   - 改前快照落 <dataDir>/orchestration-snapshots/（Rust 走 task21
//     store，该表未移植）。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// orchCLIArgs 对齐 run_cli_agent 的参数拼装。返回 args 与 stdin 提示
// （stdinPrompt 非空走 stdin，否则提示在 args 里）。
func orchCLIArgs(kind string, assignee orchAssignee, workdir, prompt, permissionMode string) (args []string, stdinPrompt string, err error) {
	full := permissionMode == "full_access"
	switch kind {
	case "codex":
		args = []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "-C", workdir}
		if assignee.Model != nil {
			args = append(args, "-m", *assignee.Model)
		}
		if assignee.ProviderOverride != nil {
			args = append(args, "-c", fmt.Sprintf("model_provider=%q", *assignee.ProviderOverride))
		}
		if assignee.ReasoningEffort != nil {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", *assignee.ReasoningEffort))
		}
		if full {
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		} else {
			args = append(args, "--sandbox", "workspace-write")
		}
		args = append(args, "-")
		stdinPrompt = prompt
	case "opencode":
		args = []string{"run", "--dir", workdir, "--format", "json"}
		if assignee.Model != nil {
			args = append(args, "--model", *assignee.Model)
		}
		if full {
			args = append(args, "--auto")
		}
		args = append(args, prompt)
	case "claude":
		args = []string{"-p", "--output-format", "text"}
		if full {
			args = append(args, "--dangerously-skip-permissions")
		} else {
			args = append(args, "--permission-mode", "acceptEdits")
		}
		stdinPrompt = prompt
	case "antigravity":
		args = []string{"run"}
		if assignee.Model != nil && *assignee.Model != "" {
			args = append(args, "--model", *assignee.Model)
		}
		args = append(args, "--prompt", prompt)
	default:
		return nil, "", fmt.Errorf("暂不支持派发到 CLI 类型 %s", kind)
	}
	return args, stdinPrompt, nil
}

// orchCommandFor 对齐 command_for：.ps1 经 powershell 隐藏运行；
// .cmd/.bat 与普通 exe 经 hiddenCommand（无黑框）。
func orchCommandFor(ctx context.Context, executable string, args ...string) *exec.Cmd {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(executable), "."))
	if runtime.GOOS == "windows" && ext == "ps1" {
		all := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", executable}, args...)
		return hiddenCommand(ctx, "powershell.exe", all...)
	}
	return hiddenCommand(ctx, executable, args...)
}

// orchApplyEnv 对齐 apply_env：跳过空键与 vault: 引用值，合并进环境表。
func orchApplyEnv(base []string, env map[string]string) []string {
	out := append([]string{}, base...)
	index := map[string]int{}
	for i, kv := range out {
		if k, _, ok := strings.Cut(kv, "="); ok {
			index[strings.ToUpper(k)] = i
		}
	}
	for key, value := range env {
		if strings.TrimSpace(key) == "" || strings.HasPrefix(value, "vault:") {
			continue
		}
		if i, ok := index[strings.ToUpper(key)]; ok {
			out[i] = key + "=" + value
		} else {
			index[strings.ToUpper(key)] = len(out)
			out = append(out, key+"="+value)
		}
	}
	return out
}

func (m *orchSupervisor) orchTaskTimeout() time.Duration {
	if m.taskTimeout > 0 {
		return m.taskTimeout
	}
	if v := os.Getenv("YANBAN_ORCHESTRATION_TIMEOUT_SECS"); v != "" {
		if secs, err := strconv.ParseUint(v, 10, 64); err == nil && secs >= 10 && secs <= 7200 {
			return time.Duration(secs) * time.Second
		}
	}
	return orchDefaultTaskTimeoutSecs * time.Second
}

// runCLIAgent 对齐 run_cli_agent。
func (m *orchSupervisor) runCLIAgent(ctx context.Context, spec orchTaskSpec, workdir, prompt string) (string, error) {
	assignee := spec.Task.Assignee
	if assignee.Executable == nil || *assignee.Executable == "" {
		return "", fmt.Errorf("%s 未安装或未找到可执行文件", assignee.Name)
	}
	args, stdinPrompt, err := orchCLIArgs(assignee.Kind, assignee, workdir, prompt, spec.PermissionMode)
	if err != nil {
		return "", err
	}
	timeout := m.orchTaskTimeout()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := orchCommandFor(cctx, *assignee.Executable, args...)
	cmd.Dir = workdir
	baseEnv := os.Environ()
	if m.cliEnv != nil {
		if env := m.cliEnv(assignee.Kind); env != nil {
			baseEnv = env
		}
	}
	cmd.Env = orchApplyEnv(baseEnv, assignee.Env)
	if stdinPrompt != "" {
		cmd.Stdin = strings.NewReader(stdinPrompt)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("启动 %s 失败：%v", assignee.Name, err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", fmt.Errorf("启动 %s 失败：%v", assignee.Name, err)
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("启动 %s 失败：%v", assignee.Name, err)
	}
	pid := uint32(cmd.Process.Pid)
	handle := fmt.Sprintf("run%d:%s:%d", spec.RunID, spec.Task.ID, spec.Task.Attempts+1)
	m.mutateTask(spec.RunID, spec.Task.ID, func(task *orchTask) {
		task.PID = &pid
		task.Handle = &handle
	})
	m.mu.Lock()
	m.processes[handle] = orchAgentProcess{PID: pid, TaskKey: fmt.Sprintf("%d:%s", spec.RunID, spec.Task.ID)}
	m.mu.Unlock()
	m.appendLog(spec.RunID, spec.Task.ID, spec.Task.Attempts, "system", fmt.Sprintf("已启动进程 PID %d", pid))

	var stdoutText, stderrText strings.Builder
	var mu sync.Mutex
	var wg sync.WaitGroup
	pump := func(pipe io.Reader, stream string, sink *strings.Builder) {
		defer wg.Done()
		m.orchPumpStream(pipe, spec, stream, sink, &mu)
	}
	wg.Add(2)
	go pump(stdoutPipe, "stdout", &stdoutText)
	go pump(stderrPipe, "stderr", &stderrText)

	waitErr := cmd.Wait()
	wg.Wait()
	m.mu.Lock()
	delete(m.processes, handle)
	m.mu.Unlock()
	m.mutateTask(spec.RunID, spec.Task.ID, func(task *orchTask) {
		task.PID = nil
		task.Handle = nil
	})
	if cctx.Err() == context.DeadlineExceeded {
		_ = orchKillProcessTree(pid)
		return "", fmt.Errorf("子任务超过 %d 秒未完成，进程已终止", int(timeout/time.Second))
	}
	stdout, stderr := stdoutText.String(), stderrText.String()
	parsed := orchParseCLIOutput(assignee.Kind, stdout)
	if parsed.Error != nil {
		return "", errors.New(*parsed.Error)
	}
	if waitErr != nil {
		code := "未知"
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() >= 0 {
			code = strconv.Itoa(exitErr.ExitCode())
		}
		detail := orchFirstMeaningfulLine(stderr)
		if detail == "" {
			detail = orchFirstMeaningfulLine(stdout)
		}
		if detail == "" {
			detail = "无输出"
		}
		return "", fmt.Errorf("CLI 退出码 %s：%s", code, detail)
	}
	answer := strings.TrimSpace(parsed.Text)
	if answer == "" {
		return "", errors.New("CLI 已退出但未返回可核对的文本")
	}
	return answer, nil
}

// orchPumpStream 对齐 pump_stream：原文留存上限 4 MiB（保留尾部），
// 可见行 humanize 后进任务日志。
func (m *orchSupervisor) orchPumpStream(pipe io.Reader, spec orchTaskSpec, stream string, sink *strings.Builder, mu *sync.Mutex) {
	reader := bufio.NewReaderSize(pipe, 64<<10)
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line != "" || err == nil {
			mu.Lock()
			sink.WriteString(line)
			sink.WriteByte('\n')
			if sink.Len() > 4*1024*1024 {
				keep := sink.String()[sink.Len()-4*1024*1024:]
				sink.Reset()
				sink.WriteString(keep)
			}
			mu.Unlock()
			if visible := orchHumanizeLogLine(stream, line); visible != "" {
				m.appendLog(spec.RunID, spec.Task.ID, spec.Task.Attempts, stream, visible)
			}
		}
		if err != nil {
			return
		}
	}
}

// orchHumanizeLogLine 对齐 humanize_log_line。
func orchHumanizeLogLine(stream, line string) string {
	var value map[string]any
	if json.Unmarshal([]byte(line), &value) == nil && value != nil {
		kind, _ := value["type"].(string)
		switch kind {
		case "item.completed":
			item, _ := value["item"].(map[string]any)
			itemType, _ := item["type"].(string)
			switch itemType {
			case "agent_message":
				text, _ := item["text"].(string)
				return "[assistant] " + text
			case "command_execution":
				command, _ := item["command"].(string)
				code := "-"
				if exit, ok := item["exit_code"].(float64); ok {
					code = strconv.FormatInt(int64(exit), 10)
				}
				return fmt.Sprintf("[command] %s (exit %s)", command, code)
			case "reasoning":
				text, _ := item["text"].(string)
				return "[reasoning] " + orchTruncate(text, 1200)
			default:
				return "[" + itemType + "]"
			}
		case "item.started":
			item, _ := value["item"].(map[string]any)
			if itemType, _ := item["type"].(string); itemType == "command_execution" {
				command, _ := item["command"].(string)
				return "[command] " + command
			}
			return ""
		case "turn.started":
			return "[status] 模型回合开始"
		case "turn.completed":
			return "[status] 模型回合完成"
		case "turn.failed":
			msg := "模型回合失败"
			if errObj, ok := value["error"].(map[string]any); ok {
				if s, ok := errObj["message"].(string); ok {
					msg = s
				}
			}
			return "[error] " + msg
		case "error":
			msg, _ := value["message"].(string)
			if msg == "" {
				msg = "未知错误"
			}
			return "[error] " + msg
		}
		if text, ok := value["text"].(string); ok {
			return fmt.Sprintf("[%s] %s", stream, text)
		}
		return ""
	}
	return orchTruncate(line, 3000)
}

type orchParsedCLIOutput struct {
	Text  string
	Error *string
}

// orchParseCLIOutput 对齐 parse_cli_output。
func orchParseCLIOutput(kind, stdout string) orchParsedCLIOutput {
	switch kind {
	case "codex":
		answer := ""
		var parseErr *string
		for _, line := range strings.Split(stdout, "\n") {
			var value map[string]any
			if json.Unmarshal([]byte(line), &value) != nil {
				continue
			}
			switch value["type"] {
			case "item.completed":
				if item, ok := value["item"].(map[string]any); ok && item["type"] == "agent_message" {
					answer, _ = item["text"].(string)
				}
			case "turn.failed":
				msg := "模型回合失败"
				if errObj, ok := value["error"].(map[string]any); ok {
					if s, ok := errObj["message"].(string); ok {
						msg = s
					}
				}
				parseErr = &msg
			case "error":
				msg, _ := value["message"].(string)
				if msg == "" {
					msg = "模型错误"
				}
				parseErr = &msg
			}
		}
		return orchParsedCLIOutput{Text: answer, Error: parseErr}
	case "opencode":
		answer := ""
		for _, line := range strings.Split(stdout, "\n") {
			var value map[string]any
			if json.Unmarshal([]byte(line), &value) != nil {
				continue
			}
			if text, ok := value["text"].(string); ok && text != "" {
				answer = text
			}
			if part, ok := value["part"].(map[string]any); ok {
				if text, ok := part["text"].(string); ok && text != "" {
					answer += text
				}
			}
		}
		if answer == "" {
			answer = strings.TrimSpace(stdout)
		}
		return orchParsedCLIOutput{Text: answer}
	default:
		return orchParsedCLIOutput{Text: strings.TrimSpace(stdout)}
	}
}

func orchFirstMeaningfulLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			return orchTruncate(orchSanitizeError(line), 300)
		}
	}
	return ""
}

// orchKillProcessTree 对齐 kill_process_tree（Windows taskkill /T /F
// 隐藏窗口；非 Windows kill -9）。
func orchKillProcessTree(pid uint32) error {
	if pid == 0 {
		return errors.New("进程 PID 无效")
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = hiddenCommand(context.Background(), "taskkill.exe", "/PID", strconv.FormatUint(uint64(pid), 10), "/T", "/F")
	} else {
		cmd = hiddenCommand(context.Background(), "kill", "-9", strconv.FormatUint(uint64(pid), 10))
	}
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("终止进程 %d 失败", pid)
		}
		return fmt.Errorf("终止进程 %d 失败", pid)
	}
	return nil
}

// --- model agent ---

type orchAppliedFile struct {
	Path    string
	Content string
}

type orchAppliedFiles struct {
	Files   []orchAppliedFile
	Summary string
}

// orchParseModelWrites 对齐 parse_model_writes。
func orchParseModelWrites(text string) (orchAppliedFiles, error) {
	candidate, ok := orchExtractJSONObject(text)
	if !ok {
		return orchAppliedFiles{}, errors.New("模型输出没有返回 JSON 文件修改结构")
	}
	var value map[string]json.RawMessage
	if json.Unmarshal([]byte(candidate), &value) != nil {
		return orchAppliedFiles{}, errors.New("模型输出返回的 JSON 无法解析")
	}
	var summary string
	if raw, ok := value["summary"]; ok {
		_ = json.Unmarshal(raw, &summary)
	}
	rawFiles, hasFiles := value["files"]
	if !hasFiles {
		return orchAppliedFiles{}, errors.New("模型输出返回的 JSON 缺少 files 字段")
	}
	var files []orchAppliedFile
	var items []map[string]json.RawMessage
	if json.Unmarshal(rawFiles, &items) == nil {
		for _, item := range items {
			var path string
			if raw, ok := item["path"]; ok {
				_ = json.Unmarshal(raw, &path)
			}
			path = strings.TrimSpace(path)
			content := ""
			if raw, ok := item["content"]; ok {
				var s string
				var lines []string
				if json.Unmarshal(raw, &s) == nil {
					content = s
				} else if json.Unmarshal(raw, &lines) == nil {
					content = strings.Join(lines, "\n")
				}
			}
			if path == "" {
				return orchAppliedFiles{}, errors.New("模型输出返回了空文件路径")
			}
			files = append(files, orchAppliedFile{Path: path, Content: content})
		}
		return orchAppliedFiles{Files: files, Summary: summary}, nil
	}
	var asMap map[string]json.RawMessage
	if json.Unmarshal(rawFiles, &asMap) == nil {
		// {"files":{"path":"content"}} 形态；顺序按路径排序保证确定性
		// （Rust serde Map 默认保序/字母序视 feature，落盘结果等价）。
		paths := make([]string, 0, len(asMap))
		for p := range asMap {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			path := strings.TrimSpace(p)
			if path == "" {
				return orchAppliedFiles{}, errors.New("模型输出返回了空文件路径")
			}
			var content string
			_ = json.Unmarshal(asMap[p], &content)
			files = append(files, orchAppliedFile{Path: path, Content: content})
		}
		return orchAppliedFiles{Files: files, Summary: summary}, nil
	}
	return orchAppliedFiles{Files: files, Summary: summary}, nil
}

// orchExtractJSONObject 对齐 extract_json_object（字符串/转义感知）。
func orchExtractJSONObject(text string) (string, bool) {
	start := strings.Index(text, "{")
	if start < 0 {
		return "", false
	}
	depth := 0
	inString, escaped := false, false
	for i, ch := range text[start:] {
		if inString {
			switch {
			case escaped:
				escaped = false
			case ch == '\\':
				escaped = true
			case ch == '"':
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : start+i+1], true
			}
		}
	}
	return "", false
}

// orchSnapshotBeforeWrite 改文件前快照（Rust task21 snapshot_file 的
// Go 落点：dataDir/orchestration-snapshots/run-<id>/<task>/<相对路径>）。
func (m *orchSupervisor) orchSnapshotBeforeWrite(spec orchTaskSpec, target string) {
	data, err := os.ReadFile(target)
	if err != nil {
		return
	}
	rel := filepath.Base(target)
	dir := filepath.Join(m.dataDir, "orchestration-snapshots",
		fmt.Sprintf("run-%08d", spec.RunID), orchSafeTaskID(spec.Task.ID))
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	name := fmt.Sprintf("%s.%d.bak", rel, orchNowMs())
	_ = os.WriteFile(filepath.Join(dir, name), data, 0o600)
}

// runModelAgent 对齐 run_model_agent。
func (m *orchSupervisor) runModelAgent(ctx context.Context, spec orchTaskSpec, workdir, prompt string) (string, error) {
	assignee := spec.Task.Assignee
	if assignee.ChannelID == nil {
		return "", errors.New("内置智能体通道缺失")
	}
	if assignee.Model == nil {
		return "", errors.New("内置智能体模型缺失")
	}
	if m.modelAgent == nil {
		return "", errors.New("内置智能体执行器未接入")
	}
	text, err := m.modelAgent(ctx, orchModelAgentRequest{
		Prompt: prompt, Workdir: workdir, ChannelID: *assignee.ChannelID,
		Model: *assignee.Model, ReasoningEffort: assignee.ReasoningEffort,
		TaskKey: fmt.Sprintf("orchestration-%d-%s", spec.RunID, spec.Task.ID),
	})
	if err != nil {
		return "", err
	}
	m.appendLog(spec.RunID, spec.Task.ID, spec.Task.Attempts, "assistant", orchTruncate(text, 4000))
	applied, err := orchParseModelWrites(text)
	if err != nil {
		return "", err
	}
	var written []string
	for _, file := range applied.Files {
		if filepath.IsAbs(file.Path) || strings.Contains(file.Path, "..") || strings.TrimSpace(file.Path) == "" {
			return "", fmt.Errorf("内置智能体返回了非法文件路径：%s", file.Path)
		}
		target := filepath.Join(workdir, filepath.FromSlash(file.Path))
		if m.gate != nil {
			taskKey := fmt.Sprintf("orchestration-%d-%s", spec.RunID, spec.Task.ID)
			if err := m.gate(ctx, taskKey, target, len(file.Content), workdir); err != nil {
				return "", err
			}
		}
		if parent := filepath.Dir(target); parent != "" {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return "", fmt.Errorf("无法创建目录：%s", parent)
			}
		}
		m.orchSnapshotBeforeWrite(spec, target)
		if err := os.WriteFile(target, []byte(file.Content), 0o644); err != nil {
			return "", fmt.Errorf("写入 %s 失败：%v", file.Path, err)
		}
		m.appendLog(spec.RunID, spec.Task.ID, spec.Task.Attempts, "system",
			fmt.Sprintf("已写入 %s（%d 字节）", file.Path, len(file.Content)))
		written = append(written, file.Path)
	}
	hint := spec.Task.Title + " " + spec.Task.Instruction + " " + spec.Task.Acceptance
	mentionsFile := strings.Contains(hint, "文件") || strings.Contains(hint, ".md") ||
		strings.Contains(hint, ".txt") || strings.Contains(hint, ".json") ||
		strings.Contains(hint, ".rs") || strings.Contains(hint, ".js") || strings.Contains(hint, ".html")
	writesFile := strings.Contains(hint, "创建") || strings.Contains(hint, "写入") ||
		strings.Contains(hint, "编写") || strings.Contains(hint, "修改") ||
		strings.Contains(hint, "生成") || strings.Contains(hint, "保存") || strings.Contains(hint, "落盘")
	if len(written) == 0 && mentionsFile && writesFile {
		return "", errors.New("模型响应没有返回任何文件修改（子任务要求创建/修改文件）")
	}
	if len(written) == 0 {
		if strings.TrimSpace(applied.Summary) == "" {
			return "已完成核对，无需改动文件。", nil
		}
		return applied.Summary, nil
	}
	if strings.TrimSpace(applied.Summary) == "" {
		return fmt.Sprintf("已写入 %d 个文件：%s", len(written), strings.Join(written, ", ")), nil
	}
	return fmt.Sprintf("%s（写入：%s）", applied.Summary, strings.Join(written, ", ")), nil
}
