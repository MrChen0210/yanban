package main

// Go 重写 crates/yanban-core/src/usage_upload.rs（B 类：用量 CloudBase 上行）。
// 现有 Go 只有本地账本 wails_usage.go（usage-events.json），缺上行；本文件补：
//   - 状态文件 usage-upload-v1/state.json，字段与 Rust UsageUploadState 一致
//     （另带 uploaded_keys 多重集，见下）；
//   - 每批 100 条增量 POST 到 YANBAN_AUTH_ENDPOINT 同一触发器
//     （action=usage_upload，Bearer + body access_token 双带，CloudBase
//     网关不透传 Authorization 头），10 秒超时；
//   - 成功推进 cursor，失败（未配置/未登录/HTTP 非 2xx/ok:false/网络）
//     保留离线队列并把原因落盘，绝不伪造成功；
//   - 上行内容只有通道、模型、token/请求数与时间，不含提示词/回复/凭据。
// 与 Rust 的差异（如实说明）：Rust 事件源是 sqlite usage_events 自增 id，
// cursor=id；Go 账本是 JSON 文件无自增 id，改用事件内容指纹多重集
// （uploaded_keys）判定待上行，cursor=累计已上行数，UploadedEvent.id 为
// 本机累计序号。账本裁剪最旧（cap）后指纹随之修剪；裁剪与同内容新事件
// 恰在同一上行间隔内发生时可能误判一条为已上行（概率极低，账本上限
// 20000 条而上行每批 100 条）。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type usageUploadState struct {
	SchemaVersion      uint32 `json:"schema_version"`
	Cursor             int64  `json:"cursor"`
	UploadedEvents     uint64 `json:"uploaded_events"`
	PendingEvents      uint64 `json:"pending_events"`
	LastSuccessMS      uint64 `json:"last_success_ms"`
	LastAttemptMS      uint64 `json:"last_attempt_ms"`
	LastError          string `json:"last_error"`
	EndpointConfigured bool   `json:"endpoint_configured"`
	// Go 账本无自增 id：已上行事件指纹多重集（Rust 读此文件会忽略未知字段）。
	UploadedKeys map[string]int `json:"uploaded_keys,omitempty"`
}

type usageUploadedEvent struct {
	ID           int64   `json:"id"`
	ChannelID    string  `json:"channel_id"`
	Model        string  `json:"model"`
	TaskID       *uint64 `json:"task_id"`
	InputTokens  *uint64 `json:"input_tokens"`
	OutputTokens *uint64 `json:"output_tokens"`
	TotalTokens  *uint64 `json:"total_tokens"`
	Success      bool    `json:"success"`
	DurationMS   uint64  `json:"duration_ms"`
	AtMS         uint64  `json:"at_ms"`
}

type usageUploadReport struct {
	Attempted     int    `json:"attempted"`
	Accepted      uint64 `json:"accepted"`
	PendingEvents uint64 `json:"pending_events"`
	Cursor        int64  `json:"cursor"`
	Status        string `json:"status"`
}

type usageUploadService struct {
	dataDir     string
	usage       *usageStore
	endpoint    func() string
	token       func() string
	clientLabel string
	httpClient  *http.Client
	now         func() time.Time
	mu          sync.Mutex
}

func (s *usageUploadService) clockMS() uint64 {
	if s.now != nil {
		return uint64(s.now().UnixMilli())
	}
	return uint64(time.Now().UnixMilli())
}

func (s *usageUploadService) statePath() string {
	return filepath.Join(s.dataDir, "usage-upload-v1", "state.json")
}

func usageUploadEventKey(e usageEvent) string {
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// pendingEvents 返回尚未上行的账本事件（按账本时间序），并修剪已裁剪的指纹。
func usageUploadPending(state *usageUploadState, events []usageEvent) []usageEvent {
	remaining := map[string]int{}
	for k, n := range state.UploadedKeys {
		remaining[k] = n
	}
	pending := []usageEvent{}
	seen := map[string]int{}
	for _, e := range events {
		key := usageUploadEventKey(e)
		seen[key]++
		if remaining[key] > 0 {
			remaining[key]--
		} else {
			pending = append(pending, e)
		}
	}
	// 修剪：指纹计数不超过当前账本中同内容事件数，防状态无限膨胀。
	for k, n := range state.UploadedKeys {
		if seen[k] == 0 {
			delete(state.UploadedKeys, k)
		} else if n > seen[k] {
			state.UploadedKeys[k] = seen[k]
		}
	}
	return pending
}

func (s *usageUploadService) loadState() usageUploadState {
	var state usageUploadState
	if data, err := os.ReadFile(s.statePath()); err == nil {
		_ = json.Unmarshal(data, &state)
	}
	state.SchemaVersion = 1
	if state.UploadedKeys == nil {
		state.UploadedKeys = map[string]int{}
	}
	if s.usage != nil {
		s.usage.mu.Lock()
		events, err := s.usage.read()
		s.usage.mu.Unlock()
		if err == nil {
			state.PendingEvents = uint64(len(usageUploadPending(&state, events)))
		}
	}
	return state
}

// state 对齐 Rust state()：读状态并按账本重算 pending。
func (s *usageUploadService) state() usageUploadState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadState()
}

func (s *usageUploadService) saveState(state *usageUploadState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return errors.New("无法序列化用量上行状态")
	}
	if err := durableAtomicWrite(s.statePath(), data, 0600); err != nil {
		return errors.New("无法写入用量上行状态")
	}
	return nil
}

func usageUploadToEvent(e usageEvent, id int64) usageUploadedEvent {
	out := usageUploadedEvent{ID: id, ChannelID: e.Channel, Model: e.Model,
		Success: e.Success, DurationMS: uint64(max(e.DurationMS, 0)), AtMS: uint64(max(e.At, 0))}
	if n, err := strconv.ParseUint(strings.TrimSpace(e.Task), 10, 64); err == nil && e.Task != "" {
		out.TaskID = &n
	}
	// 无数字且来源 unknown = 未报告，null 不冒充 0（对齐 Rust Option）。
	if !(e.InputTokens == 0 && e.OutputTokens == 0 && e.UsageSource == "unknown") {
		in, outTok := uint64(max(e.InputTokens, 0)), uint64(max(e.OutputTokens, 0))
		total := in + outTok
		out.InputTokens, out.OutputTokens, out.TotalTokens = &in, &outTok, &total
	}
	return out
}

// flush 上传一批：成功推进 cursor；失败保留队列、状态落盘后可重试。
func (s *usageUploadService) flush(ctx context.Context) (usageUploadReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	endpoint, token := "", ""
	if s.endpoint != nil {
		endpoint = strings.TrimSpace(s.endpoint())
	}
	if s.token != nil {
		token = strings.TrimSpace(s.token())
	}
	state := s.loadState()
	state.EndpointConfigured = endpoint != ""
	state.LastAttemptMS = s.clockMS()
	fail := func(msg string) (usageUploadReport, error) {
		state.LastError = msg
		_ = s.saveState(&state)
		return usageUploadReport{}, errors.New(msg)
	}
	if endpoint == "" {
		return fail("用量同步暂时不可用，本机已保留离线队列")
	}
	if token == "" {
		return fail("未登录或缺少访问令牌，无法上行；本机已保留离线队列")
	}
	if s.usage == nil {
		return fail("用量账本不可用，本机已保留离线队列")
	}
	s.usage.mu.Lock()
	events, err := s.usage.read()
	s.usage.mu.Unlock()
	if err != nil {
		return fail("用量账本不可读，本机已保留离线队列")
	}
	pending := usageUploadPending(&state, events)
	state.PendingEvents = uint64(len(pending))
	if len(pending) == 0 {
		state.LastError = ""
		_ = s.saveState(&state)
		return usageUploadReport{Attempted: 0, Accepted: 0, PendingEvents: 0,
			Cursor: state.Cursor, Status: "idle"}, nil
	}
	batch := pending
	if len(batch) > 100 {
		batch = batch[:100]
	}
	payload := make([]usageUploadedEvent, 0, len(batch))
	for i, e := range batch {
		payload = append(payload, usageUploadToEvent(e, state.Cursor+int64(i)+1))
	}
	label := s.clientLabel
	if label == "" {
		label = "yanban-desktop"
	}
	body, _ := json.Marshal(map[string]any{
		"action": "usage_upload",
		// CloudBase HTTP 网关不透传 Authorization 头，令牌必须同时放 body。
		"access_token":   token,
		"schema_version": 1,
		"client":         label,
		"events":         payload,
	})
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return fail(fmt.Sprintf("网络不可达：%v；本机已保留离线队列", err))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "yanban/1.1 usage-upload")
	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail(fmt.Sprintf("网络不可达：%v；本机已保留离线队列", err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fail(fmt.Sprintf("用量同步暂时不可用（HTTP %s），本机已保留离线队列", resp.Status))
	}
	var value struct {
		OK       *bool   `json:"ok"`
		Accepted *uint64 `json:"accepted"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(respBody, &value) // 解析失败按 Rust 默认 ok:true
	if value.OK != nil && !*value.OK {
		msg := "云端拒绝用量上行"
		if value.Error != nil && value.Error.Message != "" {
			msg = value.Error.Message
		}
		return fail("云端拒绝：" + msg)
	}
	for _, e := range batch {
		state.UploadedKeys[usageUploadEventKey(e)]++
	}
	state.Cursor += int64(len(batch))
	state.UploadedEvents += uint64(len(batch))
	state.PendingEvents = uint64(len(pending) - len(batch))
	state.LastSuccessMS = s.clockMS()
	state.LastError = ""
	_ = s.saveState(&state)
	accepted := uint64(len(batch))
	if value.Accepted != nil {
		accepted = *value.Accepted
	}
	return usageUploadReport{Attempted: len(batch), Accepted: accepted,
		PendingEvents: state.PendingEvents, Cursor: state.Cursor, Status: "uploaded"}, nil
}

// HTTP 接线：POST /migration/usage-upload {action: state|flush}
func (s *usageUploadService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/migration/usage-upload" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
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
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch q.Action {
		case "state":
			st := s.state()
			st.UploadedKeys = nil // 指纹多重集不外泄到界面
			emit(map[string]any{"ok": true, "state": st})
		case "flush":
			report, err := s.flush(r.Context())
			if err != nil {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(502)
				st := s.state()
				st.UploadedKeys = nil
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error(), "state": st})
				return
			}
			emit(map[string]any{"ok": true, "report": report})
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
