package main

// Go 重写 crates/yanban-core/src/productivity.rs（963 行，B 类：P1 生产力
// 状态与受控本地操作）。JSON 形状与 serde 一致（state.json 可互读）。
//
// 现有覆盖：schedule 定时任务、backup 用户数据备份、exec sandbox 已有，
// 但 P1 模板/星标/diff 检查点/计划/SOP/选项/审计/webhook 防重放/只读
// 终端/备份包校验均缺。本文件只补这些；不重复 schedule/backup 主链。
//
// 未接主链（如实列缺口）：runtime options 的 parameters/network 尚未注入
// provider 请求构建与 HTTP 客户端（并行改动中）；apply_restore 只移植函数
// 不接启动（Go 数据布局与 Rust session-v1 等目录不同，恢复走现有 backup）。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

func personalCtxNowMS() uint64 { return uint64(time.Now().UnixMilli()) }

func personalCtxID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// OS 随机源不可用时退化为时间+计数，仍保证唯一性尝试；与 Rust panic 不同，
		// Go 侧不崩进程。
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

// ---------- 数据模型（serde 形状） ----------

type personalCtxTemplate struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Body string `json:"body"`
}

type personalCtxStar struct {
	TaskID       uint64 `json:"task_id"`
	MessageIndex int    `json:"message_index"`
	SHA256       string `json:"sha256"`
	Excerpt      string `json:"excerpt"`
	AtMS         uint64 `json:"at_ms"`
}

type personalCtxAudit struct {
	ID     string `json:"id"`
	AtMS   uint64 `json:"at_ms"`
	Action string `json:"action"`
	Target string `json:"target"`
	Result string `json:"result"`
}

type personalCtxHunk struct {
	Index    int    `json:"index"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Accepted *bool  `json:"accepted"`
}

type personalCtxChange struct {
	ID       string            `json:"id"`
	Path     string            `json:"path"`
	BaseHash string            `json:"base_hash"`
	Original *string           `json:"original"`
	Proposed string            `json:"proposed"`
	Hunks    []personalCtxHunk `json:"hunks"`
	Applied  bool              `json:"applied"`
}

type personalCtxCheckpoint struct {
	ID          string  `json:"id"`
	Path        string  `json:"path"`
	Original    *string `json:"original"`
	WrittenHash string  `json:"written_hash"`
	AtMS        uint64  `json:"at_ms"`
	Restored    bool    `json:"restored"`
}

type personalCtxStep struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Prompt       string   `json:"prompt"`
	DependsOn    []string `json:"depends_on"`
	Confirmation bool     `json:"confirmation"`
	Approved     bool     `json:"approved"`
	State        string   `json:"state"`
	TaskID       *uint64  `json:"task_id"`
	Result       string   `json:"result"`
}

type personalCtxPlan struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Revision    uint64            `json:"revision"`
	Mode        string            `json:"mode"`
	Active      bool              `json:"active"`
	Steps       []personalCtxStep `json:"steps"`
	UpdatedAtMS uint64            `json:"updated_at_ms"`
}

type personalCtxOptions struct {
	Proxy           string   `json:"proxy"`
	Temperature     *float64 `json:"temperature"`
	TopP            *float64 `json:"top_p"`
	MaxOutputTokens *uint32  `json:"max_output_tokens"`
	Notifications   bool     `json:"notifications"`
	ReducedMotion   bool     `json:"reduced_motion"`
	HighContrast    bool     `json:"high_contrast"`
	InputEstimate   bool     `json:"input_estimate"`
	Shortcut        bool     `json:"shortcut"`
	Autostart       bool     `json:"autostart"`
	ToolParallel    bool     `json:"tool_parallel"`
}

func personalCtxDefaultOptions() personalCtxOptions {
	return personalCtxOptions{InputEstimate: true, ToolParallel: true}
}

// UnmarshalJSON 对齐 serde(default, deny_unknown_fields)：缺字段取默认
// （input_estimate/tool_parallel=true），未知字段拒绝。
func (o *personalCtxOptions) UnmarshalJSON(data []byte) error {
	type alias personalCtxOptions
	aux := alias(personalCtxDefaultOptions())
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	*o = personalCtxOptions(aux)
	return nil
}

func (o personalCtxOptions) Validate() error {
	if o.Proxy != "" {
		u, err := url.Parse(o.Proxy)
		if err != nil {
			return errors.New("代理地址无效")
		}
		if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return errors.New("代理须为无凭据HTTP(S)主机与端口")
		}
	}
	if (o.Temperature != nil && (math.IsNaN(*o.Temperature) || math.IsInf(*o.Temperature, 0) ||
		*o.Temperature < 0 || *o.Temperature > 2)) ||
		(o.TopP != nil && (math.IsNaN(*o.TopP) || math.IsInf(*o.TopP, 0) ||
			*o.TopP < 0.01 || *o.TopP > 1)) ||
		(o.MaxOutputTokens != nil && (*o.MaxOutputTokens < 16 || *o.MaxOutputTokens > 32768)) {
		return errors.New("模型参数超出范围")
	}
	return nil
}

// ---------- 运行时选项 / 网络 / 参数 ----------

var (
	personalCtxRuntimeMu      sync.RWMutex
	personalCtxRuntimeOptions = personalCtxDefaultOptions()
)

func personalCtxGetRuntimeOptions() personalCtxOptions {
	personalCtxRuntimeMu.RLock()
	defer personalCtxRuntimeMu.RUnlock()
	return personalCtxRuntimeOptions
}

func personalCtxSetRuntimeOptions(v personalCtxOptions) {
	personalCtxRuntimeMu.Lock()
	defer personalCtxRuntimeMu.Unlock()
	personalCtxRuntimeOptions = v
}

func personalCtxRandomKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errors.New("系统随机源不可用")
	}
	return sha256Hex(b[:]), nil
}

func personalCtxHMACSHA256Hex(key, message []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(message)
	return hex.EncodeToString(mac.Sum(nil))
}

// personalCtxVerifyWebhook 对齐 verify_webhook：60 秒窗口、nonce 形状、
// HMAC 常量时间比较、store 防重放（至多保留 1000 条）。
func personalCtxVerifyWebhook(key, stamp, nonce, signature string, body []byte, store *personalCtxProductivityStore) error {
	stampMS, err := strconv.ParseUint(stamp, 10, 64)
	if err != nil {
		return errors.New("签名时间无效")
	}
	now := personalCtxNowMS()
	diff := now - stampMS
	if stampMS > now {
		diff = stampMS - now
	}
	if diff > 60000 || len(nonce) < 16 || len(nonce) > 128 ||
		strings.IndexFunc(nonce, func(r rune) bool {
			return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-')
		}) >= 0 {
		return errors.New("签名过期或nonce无效")
	}
	message := append([]byte(stamp+"\n"+nonce+"\n"), body...)
	expected := personalCtxHMACSHA256Hex([]byte(key), message)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(signature)) != 1 {
		return errors.New("签名无效")
	}
	return store.Update(func(s *personalCtxState) error {
		for _, n := range s.WebhookReplays {
			if n == nonce {
				return errors.New("拒绝重复Webhook")
			}
		}
		s.WebhookReplays = append(s.WebhookReplays, nonce)
		if len(s.WebhookReplays) > 1000 {
			s.WebhookReplays = s.WebhookReplays[1:]
		}
		return nil
	})
}

// personalCtxNetworkTransport 对齐 network：无代理时不继承环境代理，
// 有代理时固定走该代理（解析失败回退直连，与 Rust 一致）。
func personalCtxNetworkTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	proxy := personalCtxGetRuntimeOptions().Proxy
	if proxy == "" {
		transport.Proxy = nil
		return transport
	}
	if u, err := url.Parse(proxy); err == nil {
		transport.Proxy = http.ProxyURL(u)
	} else {
		transport.Proxy = nil
	}
	return transport
}

// personalCtxApplyParameters 对齐 parameters：把运行时采样参数写进请求体。
func personalCtxApplyParameters(body map[string]any, responses bool) {
	opts := personalCtxGetRuntimeOptions()
	if opts.Temperature != nil {
		body["temperature"] = *opts.Temperature
	}
	if opts.TopP != nil {
		body["top_p"] = *opts.TopP
	}
	if opts.MaxOutputTokens != nil {
		key := "max_tokens"
		if responses {
			key = "max_output_tokens"
		}
		body[key] = *opts.MaxOutputTokens
	}
}

// ---------- State / Store ----------

type personalCtxState struct {
	SchemaVersion  uint32                  `json:"schema_version"`
	Revision       uint64                  `json:"revision"`
	Templates      []personalCtxTemplate   `json:"templates"`
	Stars          []personalCtxStar       `json:"stars"`
	Changes        []personalCtxChange     `json:"changes"`
	Checkpoints    []personalCtxCheckpoint `json:"checkpoints"`
	Plans          []personalCtxPlan       `json:"plans"`
	Audit          []personalCtxAudit      `json:"audit"`
	Options        personalCtxOptions      `json:"options"`
	WebhookReplays []string                `json:"webhook_replays"`
}

func personalCtxDefaultState() personalCtxState {
	return personalCtxState{
		SchemaVersion: 1,
		Templates: []personalCtxTemplate{
			{ID: "research", Name: "研究问题", Body: "请研究{{主题}}，区分证据、推断和未确认信息，并给出来源。"},
			{ID: "review", Name: "方案评审", Body: "请评审{{方案}}：目标、约束、风险、实施步骤与验收条件。"},
		},
		Stars: []personalCtxStar{}, Changes: []personalCtxChange{},
		Checkpoints: []personalCtxCheckpoint{}, Plans: []personalCtxPlan{},
		Audit: []personalCtxAudit{}, Options: personalCtxDefaultOptions(),
		WebhookReplays: []string{},
	}
}

// UnmarshalJSON 对齐 serde(default, deny_unknown_fields)：缺字段取
// State::default() 对应值（含默认模板），未知字段拒绝。
func (s *personalCtxState) UnmarshalJSON(data []byte) error {
	type alias personalCtxState
	aux := alias(personalCtxDefaultState())
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	*s = personalCtxState(aux)
	return nil
}

func (s *personalCtxState) Validate() error {
	if s.SchemaVersion != 1 || len(s.Templates) > 100 || len(s.Stars) > 1000 ||
		len(s.Plans) > 100 || len(s.Changes) > 50 || len(s.Checkpoints) > 100 ||
		len(s.Audit) > 1000 {
		return errors.New("P1数据版本或条数无效")
	}
	if err := s.Options.Validate(); err != nil {
		return err
	}
	for _, t := range s.Templates {
		if len(t.ID) > 100 || strings.TrimSpace(t.Name) == "" || len(t.Name) > 200 || len(t.Body) > 32768 {
			return errors.New("模板无效")
		}
	}
	for i := range s.Plans {
		if err := personalCtxValidatePlan(&s.Plans[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s *personalCtxState) Log(action, target, result string) {
	s.Audit = append(s.Audit, personalCtxAudit{
		ID: personalCtxID("audit"), AtMS: personalCtxNowMS(), Action: action,
		Target: personalCtxTakeChars(target, 160), Result: personalCtxTakeChars(result, 200),
	})
	if len(s.Audit) > 1000 {
		s.Audit = s.Audit[1:]
	}
}

type personalCtxProductivityStore struct {
	directory string
	mu        sync.Mutex
	value     personalCtxState
	Recovered bool
}

func personalCtxLoadState(path string) (personalCtxState, error) {
	info, err := os.Stat(path)
	if err != nil {
		return personalCtxState{}, errors.New("P1备份不可读")
	}
	if info.Size() > 16*1024*1024 {
		return personalCtxState{}, errors.New("P1快照过大")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return personalCtxState{}, errors.New("P1文件不可读")
	}
	var v personalCtxState
	if json.Unmarshal(data, &v) != nil {
		return personalCtxState{}, errors.New("P1快照与备份损坏；原数据保留")
	}
	if err := v.Validate(); err != nil {
		return personalCtxState{}, err
	}
	return v, nil
}

func personalCtxOpenProductivityStore(directory string) (*personalCtxProductivityStore, error) {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return nil, errors.New("P1目录不可写")
	}
	dest := filepath.Join(directory, "state.json")
	backup := filepath.Join(directory, "state.backup.json")
	recovered := false
	var value personalCtxState
	if _, err := os.Stat(dest); err == nil {
		v, err := personalCtxLoadState(dest)
		if err != nil {
			v, err = personalCtxLoadState(backup)
			if err != nil {
				return nil, err
			}
			recovered = true
		}
		value = v
	} else if _, err := os.Stat(backup); err == nil {
		v, err := personalCtxLoadState(backup)
		if err != nil {
			return nil, err
		}
		recovered = true
		value = v
	} else {
		value = personalCtxDefaultState()
	}
	personalCtxSetRuntimeOptions(value.Options)
	return &personalCtxProductivityStore{directory: directory, value: value, Recovered: recovered}, nil
}

func personalCtxCloneState(s personalCtxState) personalCtxState {
	data, _ := json.Marshal(s)
	var out personalCtxState
	_ = json.Unmarshal(data, &out)
	return out
}

func (s *personalCtxProductivityStore) Get() personalCtxState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return personalCtxCloneState(s.value)
}

// Update 对齐 Store::update：克隆上改、revision+1、校验、16MiB 上限、
// 原子写、更新运行时选项；失败不落盘不改内存。
func (s *personalCtxProductivityStore) Update(fn func(*personalCtxState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := personalCtxCloneState(s.value)
	if err := fn(&next); err != nil {
		return err
	}
	next.Revision++
	if err := next.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return errors.New("P1编码失败")
	}
	if len(data) > 16*1024*1024 {
		return errors.New("P1快照超过16MiB")
	}
	if err := personalCtxAtomicWrite(filepath.Join(s.directory, "state.json"), data); err != nil {
		return err
	}
	personalCtxSetRuntimeOptions(next.Options)
	s.value = next
	return nil
}

func (s *personalCtxProductivityStore) Log(action, target, result string) {
	_ = s.Update(func(state *personalCtxState) error {
		state.Log(action, target, result)
		return nil
	})
}

// personalCtxAtomicWrite 对齐 atomic：临时文件写+sync、旧文件拷
// *.backup.json、rename 提交；失败清理临时文件。
func personalCtxAtomicWrite(path string, data []byte) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return errors.New("创建目录失败")
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	next := stem + "." + personalCtxID("save") + ".next"
	result := func() error {
		f, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return errors.New("创建临时文件失败")
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return errors.New("持久化失败")
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return errors.New("持久化失败")
		}
		if err := f.Close(); err != nil {
			return errors.New("持久化失败")
		}
		if _, err := os.Stat(path); err == nil {
			old, err := os.ReadFile(path)
			if err != nil || os.WriteFile(stem+".backup.json", old, 0o644) != nil {
				return errors.New("保存回滚备份失败")
			}
		}
		if err := os.Rename(next, path); err != nil {
			// Windows 目标被占用等情形：删旧再改名兜底一次。
			if removeErr := os.Remove(path); removeErr == nil {
				if err := os.Rename(next, path); err == nil {
					return nil
				}
			}
			return errors.New("提交文件失败")
		}
		return nil
	}()
	if result != nil {
		_ = os.Remove(next)
	}
	return result
}

// ---------- 模板 / 估算 / 沙箱文件 ----------

func personalCtxRenderTemplate(body string, vars map[string]string) (string, error) {
	text := body
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys) // Rust BTreeMap 序
	for _, k := range keys {
		v := vars[k]
		if k == "" || len(k) > 100 || len(v) > 32768 {
			return "", errors.New("模板变量无效")
		}
		text = strings.ReplaceAll(text, "{{"+k+"}}", v)
	}
	if strings.Contains(text, "{{") || len(text) > 32768 {
		return "", errors.New("请填写全部模板变量；成稿不得超过32KiB")
	}
	return text, nil
}

// personalCtxEstimate 对齐 estimate。
func personalCtxEstimate(s string) int {
	wide, wideBytes := 0, 0
	for _, r := range s {
		if r > 127 {
			wide++
			wideBytes += len(string(r))
		}
	}
	ascii := len(s) - wideBytes
	return wide + (ascii+3)/4
}

// personalCtxResolve 对齐 resolve：仅沙箱内相对普通文件，拒绝符号链接/
// 重解析点与越界。
func personalCtxResolve(root, relative string) (string, error) {
	if relative == "" || len(relative) > 240 || strings.ContainsAny(relative, "\\:") ||
		strings.IndexFunc(relative, unicode.IsControl) >= 0 {
		return "", errors.New("路径无效")
	}
	if filepath.IsAbs(relative) || strings.HasPrefix(relative, "/") {
		return "", errors.New("只能访问沙箱内相对文件")
	}
	parts := strings.Split(relative, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("只能访问沙箱内相对文件")
		}
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errors.New("沙箱根不可读")
	}
	p := base
	for _, part := range parts {
		p = filepath.Join(p, part)
		if info, err := os.Lstat(p); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", errors.New("沙箱拒绝符号链接")
			}
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil {
				return "", errors.New("路径不可读")
			}
			if resolved != base && !strings.HasPrefix(resolved, base+string(filepath.Separator)) {
				return "", errors.New("文件越过沙箱")
			}
		}
	}
	return p, nil
}

func personalCtxFileContent(path string) (*string, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("文件不可读")
	}
	if !info.Mode().IsRegular() || info.Size() > 512*1024 {
		return nil, errors.New("仅支持512KiB内UTF-8普通文件")
	}
	data, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(data) {
		return nil, errors.New("文件不是UTF-8文本")
	}
	text := string(data)
	return &text, nil
}

func personalCtxPreview(root, path string) (map[string]any, error) {
	p, err := personalCtxResolve(root, path)
	if err != nil {
		return nil, err
	}
	text, err := personalCtxFileContent(p)
	if err != nil {
		return nil, err
	}
	if text == nil {
		return nil, errors.New("文件不存在")
	}
	kind := strings.TrimPrefix(filepath.Ext(path), ".")
	if kind == "" {
		kind = "text"
	}
	return map[string]any{
		"path": path, "sha256": sha256Hex([]byte(*text)),
		"bytes": len(*text), "text": *text, "kind": kind,
	}, nil
}

func personalCtxSplitInclusiveLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// personalCtxStageDiff 对齐 stage。
func personalCtxStageDiff(state *personalCtxState, root, path, proposed string) (personalCtxChange, error) {
	if len(proposed) > 512*1024 {
		return personalCtxChange{}, errors.New("新内容超过512KiB")
	}
	p, err := personalCtxResolve(root, path)
	if err != nil {
		return personalCtxChange{}, err
	}
	original, err := personalCtxFileContent(p)
	if err != nil {
		return personalCtxChange{}, err
	}
	old := ""
	if original != nil {
		old = *original
	}
	a := personalCtxSplitInclusiveLines(old)
	b := personalCtxSplitInclusiveLines(proposed)
	hunks := []personalCtxHunk{}
	i := 0
	for i < max(len(a), len(b)) {
		var av, bv string
		aOK, bOK := i < len(a), i < len(b)
		if aOK {
			av = a[i]
		}
		if bOK {
			bv = b[i]
		}
		if aOK == bOK && av == bv {
			i++
			continue
		}
		start := i
		var before, after strings.Builder
		for i < max(len(a), len(b)) {
			var x, y string
			xOK, yOK := i < len(a), i < len(b)
			if xOK {
				x = a[i]
			}
			if yOK {
				y = b[i]
			}
			if xOK == yOK && x == y {
				break
			}
			before.WriteString(x)
			after.WriteString(y)
			i++
		}
		hunks = append(hunks, personalCtxHunk{Index: start, Before: before.String(), After: after.String()})
	}
	if len(hunks) == 0 {
		return personalCtxChange{}, errors.New("文件内容相同")
	}
	change := personalCtxChange{
		ID: personalCtxID("diff"), Path: path, BaseHash: sha256Hex([]byte(old)),
		Original: original, Proposed: proposed, Hunks: hunks, Applied: false,
	}
	kept := state.Changes[:0]
	for _, c := range state.Changes {
		if !c.Applied {
			kept = append(kept, c)
		}
	}
	state.Changes = append(kept, change)
	state.Log("diff_staged", path, "pending")
	return change, nil
}

// personalCtxApplyDiff 对齐 apply。
func personalCtxApplyDiff(state *personalCtxState, root, changeID string) (personalCtxCheckpoint, error) {
	if len(state.Checkpoints) >= 100 {
		return personalCtxCheckpoint{}, errors.New("检查点数量已达上限（100），请先回滚或清理后再应用")
	}
	idx := -1
	for i := range state.Changes {
		if state.Changes[i].ID == changeID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return personalCtxCheckpoint{}, errors.New("Diff不存在")
	}
	change := &state.Changes[idx]
	if change.Applied {
		return personalCtxCheckpoint{}, errors.New("请逐段确认或拒绝全部差异")
	}
	for _, h := range change.Hunks {
		if h.Accepted == nil {
			return personalCtxCheckpoint{}, errors.New("请逐段确认或拒绝全部差异")
		}
	}
	p, err := personalCtxResolve(root, change.Path)
	if err != nil {
		return personalCtxCheckpoint{}, err
	}
	actual, err := personalCtxFileContent(p)
	if err != nil {
		return personalCtxCheckpoint{}, err
	}
	if (actual == nil) != (change.Original == nil) ||
		(actual != nil && change.Original != nil && *actual != *change.Original) {
		return personalCtxCheckpoint{}, errors.New("文件已变化，请重新生成Diff")
	}
	originalText := ""
	if change.Original != nil {
		originalText = *change.Original
	}
	lines := personalCtxSplitInclusiveLines(originalText)
	var result strings.Builder
	at := 0
	for _, h := range change.Hunks {
		end := min(h.Index, len(lines))
		for ; at < end; at++ {
			result.WriteString(lines[at])
		}
		if h.Accepted != nil && *h.Accepted {
			result.WriteString(h.After)
		} else {
			result.WriteString(h.Before)
		}
		at = min(h.Index+len(personalCtxSplitInclusiveLines(h.Before)), len(lines))
	}
	for ; at < len(lines); at++ {
		result.WriteString(lines[at])
	}
	if err := personalCtxAtomicWrite(p, []byte(result.String())); err != nil {
		return personalCtxCheckpoint{}, err
	}
	checkpoint := personalCtxCheckpoint{
		ID: personalCtxID("checkpoint"), Path: change.Path, Original: change.Original,
		WrittenHash: sha256Hex([]byte(result.String())), AtMS: personalCtxNowMS(), Restored: false,
	}
	change.Applied = true
	state.Checkpoints = append(state.Checkpoints, checkpoint)
	state.Log("file_applied", checkpoint.Path, "checkpoint_saved")
	return checkpoint, nil
}

// personalCtxRollback 对齐 rollback。
func personalCtxRollback(state *personalCtxState, root, key string) error {
	idx := -1
	for i := range state.Checkpoints {
		if state.Checkpoints[i].ID == key {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errors.New("检查点不存在")
	}
	checkpoint := &state.Checkpoints[idx]
	p, err := personalCtxResolve(root, checkpoint.Path)
	if err != nil {
		return err
	}
	actual, err := personalCtxFileContent(p)
	if err != nil {
		return err
	}
	if actual == nil {
		return errors.New("当前文件缺失")
	}
	if checkpoint.Restored || sha256Hex([]byte(*actual)) != checkpoint.WrittenHash {
		return errors.New("文件在检查点后已改变，拒绝覆盖")
	}
	if checkpoint.Original != nil {
		if err := personalCtxAtomicWrite(p, []byte(*checkpoint.Original)); err != nil {
			return err
		}
	} else if err := os.Remove(p); err != nil {
		return errors.New("移除新增文件失败")
	}
	checkpoint.Restored = true
	state.Log("checkpoint_rollback", checkpoint.Path, "restored")
	return nil
}

// ---------- 计划 ----------

func personalCtxNewPlan(title, lines, mode string) (personalCtxPlan, error) {
	steps := []personalCtxStep{}
	i := 0
	for _, line := range strings.Split(lines, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		confirmation := strings.HasPrefix(strings.TrimSpace(line), "?")
		prompt := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "?"))
		depends := []string{}
		if i > 0 && mode == "serial" {
			depends = []string{fmt.Sprintf("step-%d", i)}
		}
		steps = append(steps, personalCtxStep{
			ID: fmt.Sprintf("step-%d", i+1), Title: personalCtxTakeChars(prompt, 80),
			Prompt: prompt, DependsOn: depends, Confirmation: confirmation,
			State: "pending", Result: "",
		})
		i++
	}
	plan := personalCtxPlan{
		ID: personalCtxID("plan"), Title: title, Revision: 1, Mode: mode,
		Active: false, Steps: steps, UpdatedAtMS: personalCtxNowMS(),
	}
	if err := personalCtxValidatePlan(&plan); err != nil {
		return personalCtxPlan{}, err
	}
	return plan, nil
}

func personalCtxValidatePlan(p *personalCtxPlan) error {
	if p.Title == "" || len(p.Title) > 300 || len(p.Steps) == 0 || len(p.Steps) > 32 ||
		(p.Mode != "serial" && p.Mode != "parallel" && p.Mode != "dag") {
		return errors.New("计划需1–32步，调度为serial/parallel/dag")
	}
	ids := map[string]bool{}
	for _, s := range p.Steps {
		ids[s.ID] = true
	}
	if len(ids) != len(p.Steps) {
		return errors.New("步骤ID重复")
	}
	for _, s := range p.Steps {
		if len(s.ID) > 100 || s.Prompt == "" || len(s.Prompt) > 32768 ||
			(s.State != "pending" && s.State != "running" && s.State != "done" &&
				s.State != "failed" && s.State != "cancelled") {
			return errors.New("步骤内容或依赖无效")
		}
		for _, d := range s.DependsOn {
			if !ids[d] {
				return errors.New("步骤内容或依赖无效")
			}
		}
	}
	visited := map[string]bool{}
	for {
		before := len(visited)
		for _, s := range p.Steps {
			all := true
			for _, d := range s.DependsOn {
				if !visited[d] {
					all = false
					break
				}
			}
			if all {
				visited[s.ID] = true
			}
		}
		if len(visited) == before {
			break
		}
	}
	if len(visited) != len(ids) {
		return errors.New("DAG存在环")
	}
	return nil
}

// personalCtxReadySteps 对齐 ready。
func personalCtxReadySteps(p *personalCtxPlan) []string {
	if !p.Active {
		return []string{}
	}
	running := 0
	for _, s := range p.Steps {
		if s.State == "failed" {
			return []string{}
		}
		if s.State == "running" {
			running++
		}
	}
	limit := 3
	if p.Mode == "serial" {
		limit = 1
	}
	remaining := limit - running
	if remaining < 0 {
		remaining = 0
	}
	ready := []string{}
	for _, s := range p.Steps {
		if len(ready) >= remaining {
			break
		}
		if s.State != "pending" || (s.Confirmation && !s.Approved) {
			continue
		}
		depsDone := true
		for _, d := range s.DependsOn {
			done := false
			for _, v := range p.Steps {
				if v.ID == d && v.State == "done" {
					done = true
				}
			}
			if !done {
				depsDone = false
			}
		}
		if depsDone {
			ready = append(ready, s.ID)
		}
	}
	return ready
}

// personalCtxReplan 对齐 replan。
func personalCtxReplan(p *personalCtxPlan, lines string) error {
	for _, s := range p.Steps {
		if s.State == "running" {
			return errors.New("请等待运行步骤完成后重规划")
		}
	}
	tailPlan, err := personalCtxNewPlan(p.Title, lines, p.Mode)
	if err != nil {
		return err
	}
	tail := tailPlan.Steps
	completed := []personalCtxStep{}
	for _, s := range p.Steps {
		if s.State == "done" {
			completed = append(completed, s)
		}
	}
	offset := p.Revision + 1
	for i := range tail {
		tail[i].ID = fmt.Sprintf("r%d-%s", offset, tail[i].ID)
		for j := range tail[i].DependsOn {
			tail[i].DependsOn[j] = fmt.Sprintf("r%d-%s", offset, tail[i].DependsOn[j])
		}
	}
	if len(completed) > 0 {
		last := completed[len(completed)-1].ID
		for i := range tail {
			if len(tail[i].DependsOn) == 0 {
				tail[i].DependsOn = append(tail[i].DependsOn, last)
			}
		}
	}
	p.Steps = append(completed, tail...)
	p.Revision++
	p.UpdatedAtMS = personalCtxNowMS()
	return personalCtxValidatePlan(p)
}

func personalCtxSOP() []map[string]any {
	return []map[string]any{
		{"id": "research", "name": "研究与复核",
			"lines":   "界定问题与检索范围\n收集并核对来源\n?确认来源与研究范围\n整理证据与反例\n输出结论与待核验项",
			"experts": []string{"general", "researcher", "reviewer"}},
		{"id": "delivery", "name": "方案交付评审",
			"lines":   "梳理需求与验收清单\n设计实现方案\n?确认方案\n执行并记录结果\n独立审查与验收",
			"experts": []string{"general", "coder", "reviewer"}},
	}
}

type personalCtxThreadMessage struct {
	Role        string `json:"role"`
	CreatedAtMS uint64 `json:"created_at_ms"`
	Text        string `json:"text"`
}

// personalCtxExportThread 对齐 export_thread。
func personalCtxExportThread(title string, messages []personalCtxThreadMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	for _, m := range messages {
		fmt.Fprintf(&b, "## %s · %d\n\n%s\n\n", m.Role, m.CreatedAtMS, m.Text)
	}
	return b.String()
}

// personalCtxTerminal 对齐 terminal：只读白名单，无通用 shell。
func personalCtxTerminal(ctx context.Context, root, command string) (map[string]any, error) {
	if len(command) > 300 || strings.ContainsAny(command, "\n\r;|&><`") {
		return nil, errors.New("终端拒绝脚本、重定向与命令链")
	}
	args := strings.Fields(command)
	started := time.Now()
	var output string
	switch {
	case len(args) == 1 && args[0] == "pwd":
		resolved, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, errors.New("目录不可读")
		}
		output = resolved
	case len(args) == 1 && args[0] == "help":
		output = "pwd / ls / cat <相对路径> / hash <相对路径> / git --version / cargo --version。仅只读白名单，无通用shell与任意执行。"
	case len(args) == 1 && args[0] == "ls":
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, errors.New("目录不可读")
		}
		names := []string{}
		for i, e := range entries {
			if i >= 200 {
				break
			}
			names = append(names, e.Name())
		}
		sort.Strings(names)
		output = strings.Join(names, "\n")
	case len(args) == 2 && args[0] == "cat":
		p, err := personalCtxResolve(root, args[1])
		if err != nil {
			return nil, err
		}
		text, err := personalCtxFileContent(p)
		if err != nil {
			return nil, err
		}
		if text == nil {
			return nil, errors.New("文件不存在")
		}
		output = *text
	case len(args) == 2 && args[0] == "hash":
		p, err := personalCtxResolve(root, args[1])
		if err != nil {
			return nil, err
		}
		text, err := personalCtxFileContent(p)
		if err != nil {
			return nil, err
		}
		if text == nil {
			return nil, errors.New("文件不存在")
		}
		output = sha256Hex([]byte(*text))
	case len(args) == 2 && args[1] == "--version" && (args[0] == "git" || args[0] == "cargo"):
		cmdCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, args[0], "--version")
		noConsoleWindow(cmd) // CREATE_NO_WINDOW：git/cargo --version 不弹黑框
		cmd.Dir = root
		cmd.Env = []string{}
		for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "TEMP", "TMP", "RUSTUP_HOME", "CARGO_HOME"} {
			if v, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+v)
			}
		}
		out, err := cmd.Output()
		if cmdCtx.Err() != nil {
			return nil, errors.New("终端命令超过10秒")
		}
		if err != nil {
			if _, ok := err.(*exec.ExitError); ok {
				return nil, errors.New("命令返回失败")
			}
			return nil, errors.New("命令不可用")
		}
		output = personalCtxTakeChars(string(out), 65536)
	default:
		return nil, errors.New("命令不在只读沙箱白名单；输入help查看")
	}
	if len(output) > 65536 {
		return nil, errors.New("终端输出超过64KiB")
	}
	return map[string]any{
		"command": command, "output": output, "exit_code": 0,
		"elapsed_ms":      time.Since(started).Milliseconds(),
		"timeout_seconds": 10, "sandbox": "readonly_allowlist",
	}, nil
}

// ---------- 备份包（Rust P1 格式） ----------

func personalCtxBackupPathOK(name string) bool {
	if strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	switch name {
	case "settings-v1/settings-v1.json", "references-v1.json", "p1-v1/state.json":
		return true
	}
	parts := strings.Split(name, "/")
	if len(parts) != 2 || !strings.HasSuffix(parts[1], ".json") {
		return false
	}
	if parts[0] == "session-v1" {
		return strings.HasPrefix(parts[1], "session-")
	}
	if parts[0] == "ecosystem-v1" {
		return strings.HasPrefix(parts[1], "state-")
	}
	return false
}

func personalCtxBackupEntry(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("备份读取失败")
	}
	if len(data) > 64*1024*1024 {
		return nil, errors.New("备份单文件超过64MiB")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("备份文件非UTF8")
	}
	return map[string]any{"sha256": sha256Hex(data), "text": string(data)}, nil
}

// personalCtxBackup 对齐 backup。
func personalCtxBackup(root string) (map[string]any, error) {
	files := map[string]any{}
	for _, spec := range []struct{ dir, prefix string }{
		{"session-v1", "session-"}, {"ecosystem-v1", "state-"},
	} {
		folder := filepath.Join(root, spec.dir)
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		names := []string{}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), spec.prefix) && strings.HasSuffix(e.Name(), ".json") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			name := spec.dir + "/" + names[len(names)-1]
			entry, err := personalCtxBackupEntry(filepath.Join(folder, names[len(names)-1]))
			if err != nil {
				return nil, err
			}
			files[name] = entry
		}
	}
	for _, name := range []string{"settings-v1/settings-v1.json", "references-v1.json", "p1-v1/state.json"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if _, err := os.Stat(path); err == nil {
			entry, err := personalCtxBackupEntry(path)
			if err != nil {
				return nil, err
			}
			files[name] = entry
		}
	}
	v := map[string]any{
		"schema_version": 1, "version": currentVersion(), "at_ms": personalCtxNowMS(),
		"files": files,
		"scope": "本地会话/资料元数据/设置/引用/P1；不含凭据、SSH、连接器授权、技能包或沙箱文件",
	}
	if err := personalCtxValidateBackup(v); err != nil {
		return nil, err
	}
	return v, nil
}

// personalCtxValidateBackup 对齐 validate_backup 的结构/散列/路径校验；
// 深层校验：p1 状态全校验、引用条数、设置文本上限、其余须为合法 JSON
// （Rust 对 session/ecosystem 快照做领域校验，Go 布局不同，如实降为结构校验）。
func personalCtxValidateBackup(v map[string]any) error {
	if fmt.Sprint(v["schema_version"]) != "1" {
		return errors.New("备份版本无效")
	}
	files, ok := v["files"].(map[string]any)
	if !ok {
		return errors.New("备份缺少文件")
	}
	encoded, _ := json.Marshal(v)
	if len(files) == 0 || len(files) > 5 || len(encoded) > 96*1024*1024 {
		return errors.New("备份范围或体积无效")
	}
	types := map[string]bool{}
	for name, rawEntry := range files {
		top := strings.SplitN(name, "/", 2)[0]
		if !personalCtxBackupPathOK(name) || types[top] {
			return errors.New("备份路径越界或类型重复")
		}
		types[top] = true
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			return errors.New("备份缺少正文")
		}
		text, ok := entry["text"].(string)
		if !ok {
			return errors.New("备份缺少正文")
		}
		if entry["sha256"] != sha256Hex([]byte(text)) {
			return errors.New("备份散列不匹配")
		}
		switch {
		case strings.HasPrefix(name, "p1-v1/"):
			var state personalCtxState
			if json.Unmarshal([]byte(text), &state) != nil || state.Validate() != nil {
				return errors.New("P1备份无效")
			}
		case name == "references-v1.json":
			var refs []personalCtxCitation
			if json.Unmarshal([]byte(text), &refs) != nil {
				return errors.New("引用备份无效")
			}
			if len(refs) > 500 {
				return errors.New("引用条目过多")
			}
		case strings.HasPrefix(name, "settings-v1/"):
			var st settings
			if json.Unmarshal([]byte(text), &st) != nil || personalCtxValidateTexts(st) != nil {
				return errors.New("设置备份无效")
			}
		default:
			if !json.Valid([]byte(text)) {
				if strings.HasPrefix(name, "session-v1/") {
					return errors.New("会话备份无效")
				}
				return errors.New("资料备份无效")
			}
		}
	}
	return nil
}

func personalCtxStageRestore(root string, v map[string]any) error {
	if err := personalCtxValidateBackup(v); err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return errors.New("备份编码失败")
	}
	return personalCtxAtomicWrite(filepath.Join(root, "restore-pending.json"), data)
}

// personalCtxApplyRestore 对齐 apply_restore（函数移植；不接 Go 启动链，
// 见文件头缺口说明）。
func personalCtxApplyRestore(root string) error {
	pending := filepath.Join(root, "restore-pending.json")
	info, err := os.Stat(pending)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return errors.New("恢复不可读")
	}
	if info.Size() > 96*1024*1024 {
		return errors.New("恢复包过大")
	}
	data, err := os.ReadFile(pending)
	if err != nil {
		return errors.New("恢复不可读")
	}
	var v map[string]any
	if json.Unmarshal(data, &v) != nil {
		return errors.New("恢复包无效")
	}
	if err := personalCtxValidateBackup(v); err != nil {
		return err
	}
	archive := filepath.Join(root, fmt.Sprintf("before-restore-%d", personalCtxNowMS()))
	if err := os.MkdirAll(archive, 0o755); err != nil {
		return errors.New("恢复前备份目录失败")
	}
	files := v["files"].(map[string]any)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		text := files[name].(map[string]any)["text"].(string)
		directory := strings.SplitN(name, "/", 2)[0]
		if directory == "session-v1" || directory == "ecosystem-v1" {
			dir := filepath.Join(root, directory)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return errors.New("恢复目录创建失败")
			}
			prefix := "state-"
			if directory == "session-v1" {
				prefix = "session-"
			}
			backupDir := filepath.Join(archive, directory)
			if err := os.MkdirAll(backupDir, 0o755); err != nil {
				return errors.New("恢复前备份失败")
			}
			var maxStamp uint64
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				n := e.Name()
				if !strings.HasPrefix(n, prefix) || !strings.HasSuffix(n, ".json") {
					continue
				}
				rest := strings.TrimPrefix(n, prefix)
				if hexPart := strings.SplitN(rest, "-", 2)[0]; len(hexPart) == 32 {
					if stamp, err := strconv.ParseUint(hexPart, 16, 64); err == nil && stamp > maxStamp {
						maxStamp = stamp
					}
				}
				if err := os.Rename(filepath.Join(dir, n), filepath.Join(backupDir, n)); err != nil {
					return errors.New("保留旧快照失败")
				}
			}
			nowNanos := uint64(time.Now().UnixNano())
			freshStamp := nowNanos
			if maxStamp+1 > freshStamp {
				freshStamp = maxStamp + 1
			}
			fresh := fmt.Sprintf("%s%032x-restore.json", prefix, freshStamp)
			if err := personalCtxAtomicWrite(filepath.Join(dir, fresh), []byte(text)); err != nil {
				return err
			}
		} else {
			target := filepath.Join(root, filepath.FromSlash(name))
			if _, err := os.Stat(target); err == nil {
				dest := filepath.Join(archive, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
					return errors.New("保留目录失败")
				}
				if err := os.Rename(target, dest); err != nil {
					return errors.New("保留旧文件失败")
				}
			}
			if err := personalCtxAtomicWrite(target, []byte(text)); err != nil {
				return err
			}
		}
	}
	if err := os.Rename(pending, filepath.Join(archive, "restored-package.json")); err != nil {
		return errors.New("恢复提交失败")
	}
	return nil
}

// ---------- action 接线 ----------

var personalCtxProductivityMu sync.Mutex

func (s *ecosystemService) personalCtxProductivityStore() (*personalCtxProductivityStore, string, error) {
	dir := s.personalCtxDataDir()
	store, err := personalCtxOpenProductivityStore(filepath.Join(dir, "p1-v1"))
	if err != nil {
		return nil, "", err
	}
	sandbox := filepath.Join(dir, "sandbox")
	if err := os.MkdirAll(sandbox, 0o755); err != nil {
		return nil, "", errors.New("沙箱不可写")
	}
	return store, sandbox, nil
}

func (s *ecosystemService) personalCtxProductivityAction(name string, raw json.RawMessage) (any, bool, error) {
	known := map[string]bool{
		"get_productivity_state": true, "productivity_template_save": true,
		"query_template_render": true, "productivity_star_toggle": true,
		"productivity_plan_create": true, "query_productivity_plan_ready": true,
		"productivity_plan_replan": true, "productivity_plan_update": true,
		"query_token_estimate": true, "query_productivity_options": true,
		"productivity_options_set": true, "query_productivity_preview": true,
		"productivity_diff_stage": true, "productivity_diff_hunk": true,
		"productivity_diff_apply": true, "productivity_checkpoint_rollback": true,
		"productivity_terminal": true, "query_thread_export": true,
		"productivity_webhook_verify": true, "query_productivity_backup_validate": true,
	}
	if !known[name] {
		return nil, false, nil
	}
	personalCtxProductivityMu.Lock()
	defer personalCtxProductivityMu.Unlock()
	store, sandbox, err := s.personalCtxProductivityStore()
	if err != nil {
		return nil, true, err
	}
	switch name {
	case "get_productivity_state":
		return map[string]any{"ok": true, "state": store.Get(), "recovered": store.Recovered,
			"sandbox": sandbox, "sop": personalCtxSOP()}, true, nil
	case "productivity_template_save":
		var in struct {
			Name string `json:"name"`
			Body string `json:"body"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		err := store.Update(func(state *personalCtxState) error {
			state.Templates = append(state.Templates, personalCtxTemplate{
				ID: fmt.Sprintf("template-%d", personalCtxNowMS()), Name: in.Name, Body: in.Body})
			state.Log("template_save", "template", "saved")
			return nil
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "templates": store.Get().Templates}, true, nil
	case "query_template_render":
		var in struct {
			ID   string            `json:"id"`
			Vars map[string]string `json:"vars"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		for _, t := range store.Get().Templates {
			if t.ID == in.ID {
				rendered, err := personalCtxRenderTemplate(t.Body, in.Vars)
				if err != nil {
					return nil, true, err
				}
				return map[string]any{"ok": true, "text": rendered}, true, nil
			}
		}
		return nil, true, errors.New("模板不存在")
	case "productivity_star_toggle":
		var in struct {
			TaskID       uint64 `json:"task_id"`
			MessageIndex int    `json:"message_index"`
			SHA256       string `json:"sha256"`
			Excerpt      string `json:"excerpt"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		err := store.Update(func(state *personalCtxState) error {
			for i, star := range state.Stars {
				if star.TaskID == in.TaskID && star.MessageIndex == in.MessageIndex {
					state.Stars = append(state.Stars[:i], state.Stars[i+1:]...)
					state.Log("star", strconv.FormatUint(in.TaskID, 10), "updated")
					return nil
				}
			}
			state.Stars = append(state.Stars, personalCtxStar{
				TaskID: in.TaskID, MessageIndex: in.MessageIndex, SHA256: in.SHA256,
				Excerpt: personalCtxTakeChars(in.Excerpt, 160), AtMS: personalCtxNowMS()})
			state.Log("star", strconv.FormatUint(in.TaskID, 10), "updated")
			return nil
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "stars": store.Get().Stars}, true, nil
	case "productivity_plan_create":
		var in struct {
			Title string `json:"title"`
			Lines string `json:"lines"`
			Mode  string `json:"mode"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		plan, err := personalCtxNewPlan(in.Title, in.Lines, in.Mode)
		if err != nil {
			return nil, true, err
		}
		err = store.Update(func(state *personalCtxState) error {
			state.Plans = append(state.Plans, plan)
			state.Log("plan_create", plan.ID, "created")
			return nil
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "plan": plan}, true, nil
	case "query_productivity_plan_ready":
		var in struct {
			PlanID string `json:"plan_id"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		for _, plan := range store.Get().Plans {
			if plan.ID == in.PlanID {
				p := plan
				return map[string]any{"ok": true, "ready": personalCtxReadySteps(&p)}, true, nil
			}
		}
		return nil, true, errors.New("计划不存在")
	case "productivity_plan_replan":
		var in struct {
			PlanID string `json:"plan_id"`
			Lines  string `json:"lines"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		var updated *personalCtxPlan
		err := store.Update(func(state *personalCtxState) error {
			for i := range state.Plans {
				if state.Plans[i].ID == in.PlanID {
					if err := personalCtxReplan(&state.Plans[i], in.Lines); err != nil {
						return err
					}
					updated = &state.Plans[i]
					state.Log("plan_replan", in.PlanID, "replanned")
					return nil
				}
			}
			return errors.New("计划不存在")
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "plan": updated}, true, nil
	case "productivity_plan_update":
		var in struct {
			PlanID   string `json:"plan_id"`
			Active   *bool  `json:"active"`
			StepID   string `json:"step_id"`
			State    string `json:"state"`
			Approved *bool  `json:"approved"`
			Result   string `json:"result"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		var updated *personalCtxPlan
		err := store.Update(func(state *personalCtxState) error {
			for i := range state.Plans {
				if state.Plans[i].ID != in.PlanID {
					continue
				}
				plan := &state.Plans[i]
				if in.Active != nil {
					plan.Active = *in.Active
				}
				if in.StepID != "" {
					found := false
					for j := range plan.Steps {
						if plan.Steps[j].ID != in.StepID {
							continue
						}
						found = true
						if in.State != "" {
							plan.Steps[j].State = in.State
						}
						if in.Approved != nil {
							plan.Steps[j].Approved = *in.Approved
						}
						if in.Result != "" {
							plan.Steps[j].Result = in.Result
						}
					}
					if !found {
						return errors.New("步骤不存在")
					}
				}
				plan.UpdatedAtMS = personalCtxNowMS()
				if err := personalCtxValidatePlan(plan); err != nil {
					return err
				}
				updated = plan
				state.Log("plan_update", in.PlanID, "updated")
				return nil
			}
			return errors.New("计划不存在")
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "plan": updated}, true, nil
	case "query_token_estimate":
		var in struct {
			Text string `json:"text"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "estimated_tokens": personalCtxEstimate(in.Text)}, true, nil
	case "query_productivity_options":
		return map[string]any{"ok": true, "options": personalCtxGetRuntimeOptions()}, true, nil
	case "productivity_options_set":
		var in struct {
			Options personalCtxOptions `json:"options"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		if err := in.Options.Validate(); err != nil {
			return nil, true, err
		}
		err := store.Update(func(state *personalCtxState) error {
			state.Options = in.Options
			state.Log("options_set", "options", "saved")
			return nil
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "options": personalCtxGetRuntimeOptions(),
			"note": "选项已落盘并更新运行时；模型请求参数/代理注入 provider 主链尚未接通"}, true, nil
	case "query_productivity_preview":
		var in struct {
			Path string `json:"path"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		preview, err := personalCtxPreview(sandbox, in.Path)
		if err != nil {
			return nil, true, err
		}
		preview["ok"] = true
		return preview, true, nil
	case "productivity_diff_stage":
		var in struct {
			Path     string `json:"path"`
			Proposed string `json:"proposed"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		var change personalCtxChange
		err := store.Update(func(state *personalCtxState) error {
			c, err := personalCtxStageDiff(state, sandbox, in.Path, in.Proposed)
			change = c
			return err
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "change": change}, true, nil
	case "productivity_diff_hunk":
		var in struct {
			ChangeID string `json:"change_id"`
			Index    int    `json:"index"`
			Accepted bool   `json:"accepted"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		err := store.Update(func(state *personalCtxState) error {
			for i := range state.Changes {
				if state.Changes[i].ID != in.ChangeID {
					continue
				}
				for j := range state.Changes[i].Hunks {
					if state.Changes[i].Hunks[j].Index == in.Index {
						accepted := in.Accepted
						state.Changes[i].Hunks[j].Accepted = &accepted
						return nil
					}
				}
				return errors.New("差异段不存在")
			}
			return errors.New("Diff不存在")
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true}, true, nil
	case "productivity_diff_apply":
		var in struct {
			ChangeID string `json:"change_id"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		var checkpoint personalCtxCheckpoint
		err := store.Update(func(state *personalCtxState) error {
			c, err := personalCtxApplyDiff(state, sandbox, in.ChangeID)
			checkpoint = c
			return err
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "checkpoint": checkpoint}, true, nil
	case "productivity_checkpoint_rollback":
		var in struct {
			CheckpointID string `json:"checkpoint_id"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		err := store.Update(func(state *personalCtxState) error {
			return personalCtxRollback(state, sandbox, in.CheckpointID)
		})
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true}, true, nil
	case "productivity_terminal":
		var in struct {
			Command string `json:"command"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		result, err := personalCtxTerminal(context.Background(), sandbox, in.Command)
		if err != nil {
			return nil, true, err
		}
		result["ok"] = true
		store.Log("terminal", in.Command, "readonly")
		return result, true, nil
	case "query_thread_export":
		var in struct {
			Title    string                     `json:"title"`
			Messages []personalCtxThreadMessage `json:"messages"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true,
			"markdown": personalCtxExportThread(in.Title, in.Messages)}, true, nil
	case "productivity_webhook_verify":
		var in struct {
			Key       string `json:"key"`
			Stamp     string `json:"stamp"`
			Nonce     string `json:"nonce"`
			Signature string `json:"signature"`
			Body      string `json:"body"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		if err := personalCtxVerifyWebhook(in.Key, in.Stamp, in.Nonce, in.Signature,
			[]byte(in.Body), store); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "verified": true}, true, nil
	case "query_productivity_backup_validate":
		var in struct {
			Backup map[string]any `json:"backup"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		if err := personalCtxValidateBackup(in.Backup); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "valid": true}, true, nil
	}
	return nil, false, nil
}
