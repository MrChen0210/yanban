package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// cliChatModel runs one non-interactive turn through the installed CLI in a
// hidden, isolated workspace (no console window, no writes outside the
// app's private directory). It backs models listed under "cli:<id>:<model>".
type cliChatModel struct {
	mgr   *cliManager
	id    string
	model string
	// BATCH16: 应用思考等级后由 clone 携带（只支持真实 CLI flag；不支持则 ignored 在响应/用量标注）。
	effort    string
	effortSet bool
	// Codex Fast 加速：serviceTier="fast" 时给 codex exec 追加 --service-tier fast。
	serviceTier string
	// 派发子任务带入的执行策略：工作目录（仅绝对路径且存在目录时生效）与权限档（仅允许时放开可写沙箱）。
	cwd        string
	permission string
}

func cliPrompt(messages []chatMessage) string {
	if len(messages) == 1 {
		return messages[0].Content
	}
	var b strings.Builder
	b.WriteString("Continue this conversation as the assistant. Reply to the last user message.\n\n")
	for _, m := range messages {
		b.WriteString(m.Role)
		b.WriteString(": ")
		if m.Role == "system" {
			b.WriteString("[context]\n")
		}
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	b.WriteString("assistant: ")
	out := b.String()
	runes := []rune(out)
	if len(runes) > 12000 {
		// Keep the latest turns: drop from the front.
		out = string(runes[len(runes)-12000:])
	}
	return out
}

func (c *cliChatModel) reply(ctx context.Context, messages []chatMessage) (string, error) {
	var b strings.Builder
	err := c.stream(ctx, messages, func(s string) error {
		b.WriteString(s)
		return nil
	})
	if err != nil {
		return "", err
	}
	return b.String(), nil
}

func (c *cliChatModel) stream(ctx context.Context, messages []chatMessage, emit func(string) error) error {
	spec, ok := cliSpecByID(c.id)
	if !ok {
		return errors.New("unsupported cli")
	}
	path, err := c.mgr.resolvePath(spec)
	if err != nil || path == "" {
		return errors.New("cli not installed")
	}
	model := strings.TrimSpace(c.model)
	prompt := cliPrompt(messages)
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// 派发子任务可指定有效工作目录（绝对路径且存在）与权限档；未指定或目录无效时退回 CLI 自身隔离目录。
	workDir := c.mgr.workDir(c.id)
	scopedWorkDir := false
	if dir := strings.TrimSpace(c.cwd); dir != "" && filepath.IsAbs(dir) {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			workDir = dir
			scopedWorkDir = true
		}
	}
	perm, _ := normalizePermission(c.permission)
	var args []string
	stdinPrompt := ""
	switch c.id {
	case "codex":
		sandbox := "read-only"
		if scopedWorkDir && perm == permAllowAll {
			sandbox = "workspace-write"
		}
		args = []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--sandbox", sandbox}
		if model != "" {
			args = append(args, "-m", model)
		}
		args = append(args, cliEffortArgs("codex", c.effort)...)
		args = append(args, cliServiceTierArgs("codex", c.serviceTier)...)
		args = append(args, "-")
		stdinPrompt = prompt
	case "claude":
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--no-session-persistence"}
		if model != "" {
			args = append(args, "--model", model)
		}
		args = append(args, cliEffortArgs("claude", c.effort)...)
		stdinPrompt = prompt
	case "antigravity":
		// agy 用模型名后缀区分思考档位：基础模型 + 选定档位 → 具体变体模型 ID。
		if resolved := c.antigravityRequestModel(model); resolved != "" {
			model = resolved
		}
		args = []string{"-p", prompt, "--output-format", "json", "--print-timeout", "5m"}
		if model != "" {
			args = append(args, "--model="+model)
		}
	}
	cmd := hiddenCommand(cctx, path, args...)
	cmd.Env = c.mgr.isolatedEnv(c.id)
	cmd.Dir = workDir
	if stdinPrompt != "" {
		cmd.Stdin = strings.NewReader(stdinPrompt)
	} else {
		cmd.Stdin = strings.NewReader("")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("cannot capture cli output")
	}
	var errBuf limitedBuffer
	cmd.Stderr = &limitedBuffer{w: &errBuf, n: 8 << 10}
	if err := cmd.Start(); err != nil {
		return errors.New("cannot start cli")
	}
	var emitted strings.Builder
	emitOnce := func(text string) error {
		if text == "" {
			return nil
		}
		emitted.WriteString(text)
		return emit(text)
	}
	var parseErr error
	br := bufio.NewReaderSize(stdout, 64<<10)
	lineCount := 0
	var claudeFallback string
	var agyRaw strings.Builder
	for {
		line, rerr := br.ReadString('\n')
		if line != "" {
			lineCount++
			trimmed := strings.TrimSpace(line)
			switch c.id {
			case "codex":
				var ev struct {
					Type string `json:"type"`
					Item *struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"item"`
					Error string `json:"error"`
				}
				if json.Unmarshal([]byte(trimmed), &ev) == nil {
					switch {
					case ev.Item != nil && ev.Item.Type == "agent_message" && ev.Item.Text != "":
						if e := emitOnce(ev.Item.Text); e != nil {
							parseErr = e
						}
					case ev.Error != "":
						parseErr = errors.New("cli returned an error")
					}
				}
			case "claude":
				var ev struct {
					Type    string `json:"type"`
					Subtype string `json:"subtype"`
					IsError bool   `json:"is_error"`
					Result  string `json:"result"`
					Event   *struct {
						Type  string `json:"type"`
						Delta *struct {
							Type string `json:"type"`
							Text string `json:"text"`
						} `json:"delta"`
					} `json:"event"`
					Message *struct {
						Content []struct {
							Type string `json:"type"`
							Text string `json:"text"`
						} `json:"content"`
					} `json:"message"`
				}
				if json.Unmarshal([]byte(trimmed), &ev) == nil {
					switch ev.Type {
					case "stream_event":
						if ev.Event != nil && ev.Event.Delta != nil && ev.Event.Type == "content_block_delta" && ev.Event.Delta.Text != "" {
							if e := emitOnce(ev.Event.Delta.Text); e != nil {
								parseErr = e
							}
						}
					case "assistant":
						if ev.Message != nil {
							for _, block := range ev.Message.Content {
								if block.Type == "text" && block.Text != "" {
									claudeFallback = block.Text
								}
							}
						}
					case "result":
						if ev.IsError {
							parseErr = errors.New("cli returned an error")
						} else if ev.Result != "" {
							claudeFallback = ev.Result
						}
					}
				}
			case "antigravity":
				agyRaw.WriteString(line)
				if agyRaw.Len() > 1<<20 {
					parseErr = errors.New("cli response too large")
				}
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				parseErr = errors.New("cli output read failed")
			}
			break
		}
		if lineCount > 4000 {
			parseErr = errors.New("cli output too long")
			break
		}
	}
	waitErr := cmd.Wait()
	if parseErr != nil {
		return parseErr
	}
	if cctx.Err() != nil {
		return cctx.Err()
	}
	if waitErr != nil && emitted.Len() == 0 {
		return errors.New("cli exited with error")
	}
	if emitted.Len() == 0 {
		switch c.id {
		case "claude":
			if claudeFallback != "" {
				if e := emitOnce(claudeFallback); e != nil {
					return e
				}
			}
		case "antigravity":
			var env struct {
				Status   string `json:"status"`
				Response string `json:"response"`
				Error    string `json:"error"`
			}
			raw := strings.TrimSpace(agyRaw.String())
			if raw != "" && json.Unmarshal([]byte(raw), &env) == nil {
				if strings.EqualFold(env.Status, "SUCCESS") || env.Status == "" {
					if env.Response != "" {
						if e := emitOnce(env.Response); e != nil {
							return e
						}
					}
				} else {
					return errors.New("cli returned an error")
				}
			} else if raw != "" && c.id == "antigravity" && waitErr == nil {
				// Older agy versions ignored --output-format json and printed text.
				if e := emitOnce(raw); e != nil {
					return e
				}
			}
		}
	}
	if emitted.Len() == 0 {
		return errChatModel
	}
	return nil
}

type limitedBuffer struct {
	w io.Writer
	n int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	n, err := l.w.Write(p)
	l.n -= n
	return n, err
}

func (l *limitedBuffer) String() string {
	if s, ok := l.w.(interface{ String() string }); ok {
		return s.String()
	}
	return ""
}

// resolve builds a CLI chat model for "cli:<id>:<model>".
func (m *cliManager) resolveModel(ctx context.Context, id, model string) (chatModel, error) {
	return m.resolveModelScoped(ctx, id, model, "", "")
}

// resolveModelScoped 允许派发子任务携带工作目录与权限档；校验规则与 resolveModel 相同。
func (m *cliManager) resolveModelScoped(ctx context.Context, id, model, cwd, permission string) (chatModel, error) {
	spec, ok := cliSpecByID(id)
	if !ok {
		return nil, errors.New("unsupported cli")
	}
	status := m.probe(ctx, spec)
	if !status.Detected {
		return nil, errors.New("cli not installed")
	}
	if status.Login != "logged_in" {
		return nil, errors.New("cli not logged in")
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("cli model required")
	}
	model = strings.TrimSpace(model)
	if !modelIDRe.MatchString(model) {
		return nil, errors.New("invalid cli model")
	}
	return &cliChatModel{mgr: m, id: id, model: model, cwd: strings.TrimSpace(cwd), permission: strings.TrimSpace(permission)}, nil
}
