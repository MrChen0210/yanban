package main

// 用量统计：每次模型/智能体调用记一条事件，真落盘（原子写），供 KPI 瓦片与堆叠柱聚合。
// 只记真实发生的调用；无数据时如实返回空数组与零值，不造假、不预填示例。
// 事件文件由集成方指定路径（约定 usage-events.json），条数有上限，超限裁剪最旧。
import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	usageDefaultMaxEvents = 20000  // 默认保留条数上限，防文件无限膨胀
	usageHardMaxEvents    = 100000 // 落盘文件条数硬上限，超过视为数据库损坏
	usageMaxRangeDays     = 1096   // 单次聚合按天序列最多天数（约三年）
	usageMaxListLimit     = 1000   // list 单次最多返回条数
	usageDefaultListLimit = 50     // list 未指定 limit 时的默认条数
	usageUnlabeled        = "未标注"  // 通道/智能体为空时聚合桶的显示名（事件原值仍为空）
)

var errUsageInvalid = errors.New("invalid usage request")

// usageEvent 是一次调用的用量事件。At 为毫秒时间戳，0 表示记录时取当前时间。
type usageEvent struct {
	At           int64  `json:"at_ms"`
	Model        string `json:"model"`
	Channel      string `json:"channel,omitempty"` // 通道，如供应商/接入方式
	Agent        string `json:"agent,omitempty"`   // 智能体/专家名
	Task         string `json:"task,omitempty"`    // BATCH8: 任务/请求标识（按任务聚合）
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	DurationMS   int64  `json:"duration_ms"`
	Success      bool   `json:"success"`
	Truncated    bool   `json:"truncated,omitempty"`    // BATCH8: 被打断/截断的请求如实标注且 success=false
	ErrorKind    string `json:"error_kind,omitempty"`   // 失败分类短码，不放错误原文
	UsageSource  string `json:"usage_source,omitempty"` // provider | estimated | unknown
	// BATCH16: 思考等级真实传参与忽略/映射标注（模型不支持时为 requested 非空、applied 空、reasoning_note 说明）。
	ReasoningEffort  string `json:"reasoning_effort,omitempty"`
	ReasoningApplied string `json:"reasoning_applied,omitempty"`
	ReasoningSource  string `json:"reasoning_source,omitempty"`
	ReasoningNote    string `json:"reasoning_note,omitempty"`
}

func (e usageEvent) totalTokens() int64 { return e.InputTokens + e.OutputTokens }

// usageBucket 是按某个维度（模型/通道/智能体/任务）聚合的一桶。
// 只有上游明确返回的数字计入真实用量，兼容字段 total_tokens 仍包括历史估算。
type usageCoverage struct {
	Available      bool  `json:"usage_available"`
	Complete       bool  `json:"usage_complete"`
	ProviderTokens int64 `json:"provider_tokens"`
}

func (c *usageCoverage) add(ev usageEvent, n int64) {
	known := ev.UsageSource == "provider"
	c.Complete = known && (n == 1 || c.Complete)
	if known {
		c.Available = true
		c.ProviderTokens += ev.totalTokens()
	}
}

type usageBucket struct {
	usageCoverage
	Name              string `json:"name"`
	Requests          int64  `json:"requests"`
	Success           int64  `json:"success_requests"`
	Failed            int64  `json:"failed_requests"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	TotalTokens       int64  `json:"total_tokens"`
	DurationMS        int64  `json:"duration_ms"`
	AvgDuration       int64  `json:"avg_duration_ms"`
	ProviderRequests  int64  `json:"provider_requests"`
	EstimatedRequests int64  `json:"estimated_requests"`
	UnknownRequests   int64  `json:"unknown_requests"`
}

// usageDay 是按天序列的一天，ByModel 供堆叠柱按模型堆叠；无调用的天零值补齐。
type usageDay struct {
	usageCoverage
	Date         string        `json:"date"` // 本地时区 YYYY-MM-DD
	Requests     int64         `json:"requests"`
	Success      int64         `json:"success_requests"`
	Failed       int64         `json:"failed_requests"`
	InputTokens  int64         `json:"input_tokens"`
	OutputTokens int64         `json:"output_tokens"`
	TotalTokens  int64         `json:"total_tokens"`
	ByModel      []usageBucket `json:"by_model"`
}

// usageSummary 是 summary 动作的返回：总量 KPI + 三个维度聚合 + 按天序列。
type usageSummary struct {
	usageCoverage
	Period            string        `json:"period,omitempty"`
	FromMS            int64         `json:"from_ms"` // 聚合范围起（含），0 表示不限
	ToMS              int64         `json:"to_ms"`   // 聚合范围止（不含），0 表示不限
	Requests          int64         `json:"total_requests"`
	Success           int64         `json:"success_requests"`
	Failed            int64         `json:"failed_requests"`
	InputTokens       int64         `json:"input_tokens"`
	OutputTokens      int64         `json:"output_tokens"`
	TotalTokens       int64         `json:"total_tokens"`
	DurationMS        int64         `json:"duration_ms"`
	AvgDuration       int64         `json:"avg_duration_ms"`
	ProviderRequests  int64         `json:"provider_requests"`
	EstimatedRequests int64         `json:"estimated_requests"`
	UnknownRequests   int64         `json:"unknown_requests"`
	ByModel           []usageBucket `json:"by_model"`
	ByChannel         []usageBucket `json:"by_channel"`
	ByAgent           []usageBucket `json:"by_agent"`
	ByTask            []usageBucket `json:"by_task"`
	ByDay             []usageDay    `json:"by_day"`
	Filters           usageFilters  `json:"filters,omitempty"`
}

type usageFilters struct {
	Model   string `json:"model,omitempty"`
	Channel string `json:"channel,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Task    string `json:"task,omitempty"`
}

type usageStore struct {
	path      string
	mu        sync.Mutex
	now       func() time.Time
	maxEvents int // 0 用默认值；测试可调小验证裁剪

	// BATCH8: fail-closed 损坏账本截图备份标记（不改写原损坏文件）。
	recoveredBackup    bool
	recoveredFile      string
	recoveredBackupErr string
}

type usageRequest struct {
	Period           string `json:"period"`
	Action           string `json:"action"`
	At               int64  `json:"at_ms"`
	Model            string `json:"model"`
	Channel          string `json:"channel"`
	Agent            string `json:"agent"`
	Task             string `json:"task"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	DurationMS       int64  `json:"duration_ms"`
	Success          *bool  `json:"success"` // 省略按成功记；失败必须显式传 false
	Truncated        *bool  `json:"truncated,omitempty"`
	ErrorKind        string `json:"error_kind"`
	UsageSource      string `json:"usage_source,omitempty"` // provider | estimated | unknown（省略按 unknown）
	ReasoningEffort  string `json:"reasoning_effort,omitempty"`
	ReasoningApplied string `json:"reasoning_applied,omitempty"`
	ReasoningSource  string `json:"reasoning_source,omitempty"`
	ReasoningNote    string `json:"reasoning_note,omitempty"`
	FromMS           *int64 `json:"from_ms"`
	ToMS             *int64 `json:"to_ms"`
	Days             *int   `json:"days"`  // summary：最近 N 个自然日（含今天），与 from/to 互斥
	Limit            int    `json:"limit"` // list：最近 N 条，0 用默认，上限 usageMaxListLimit
}

func usageNameValid(s string, required bool) bool {
	if s == "" {
		return !required
	}
	return strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= 120 &&
		strings.IndexFunc(s, unicode.IsControl) < 0
}

// usageValid 校验事件字段本身（不含时间范围，落盘回读与新记录共用）。
func usageValid(e usageEvent) bool {
	if e.UsageSource != "" && e.UsageSource != "provider" && e.UsageSource != "estimated" && e.UsageSource != "unknown" {
		return false
	}
	for _, s := range []string{e.ReasoningEffort, e.ReasoningApplied, e.ReasoningSource, e.ReasoningNote} {
		if strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > 200 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return false
		}
	}
	return e.At > 0 && usageNameValid(e.Model, true) && usageNameValid(e.Channel, false) &&
		usageNameValid(e.Agent, false) && usageNameValid(e.Task, false) && usageNameValid(e.ErrorKind, false) &&
		e.InputTokens >= 0 && e.InputTokens <= 100_000_000 &&
		e.OutputTokens >= 0 && e.OutputTokens <= 100_000_000 &&
		e.DurationMS >= 0 && e.DurationMS <= 24*60*60*1000
}

func (s *usageStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *usageStore) cap() int {
	if s.maxEvents > 0 {
		return s.maxEvents
	}
	return usageDefaultMaxEvents
}

// read 读全部事件并按时间升序稳定排序；文件不存在返回空切片（无数据不造假）。
// 文件损坏/字段非法时按 fail-closed 策略：不改写原文件、旁路生成 .corrupt-<时间戳>-<hash>
// 备份（同内容去重）并返回错误，不静默清空账本。
func (s *usageStore) read() ([]usageEvent, error) {
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return []usageEvent{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 64*1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all []usageEvent
	bad := errors.New("invalid usage database")
	corrupt := false
	if len(data) > 64*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > usageHardMaxEvents {
		corrupt = true
	} else {
		for _, v := range all {
			if !usageValid(v) {
				corrupt = true
				break
			}
		}
	}
	if corrupt {
		s.markCorruptBackup()
		return nil, bad
	}
	s.recoveredBackup, s.recoveredFile, s.recoveredBackupErr = false, "", ""
	sort.SliceStable(all, func(i, j int) bool { return all[i].At < all[j].At })
	return all, nil
}

func (s *usageStore) markCorruptBackup() {
	if strings.TrimSpace(s.path) == "" {
		return
	}
	bp, e := durableBackupCorruptCopy(s.path, s.clock)
	if e != nil {
		s.recoveredBackup = false
		s.recoveredFile = ""
		s.recoveredBackupErr = "usage corrupt backup failed: " + e.Error()
		return
	}
	s.recoveredBackup = true
	s.recoveredFile = bp
	s.recoveredBackupErr = ""
}

func (s *usageStore) recoveryStatus() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"recovered_backup": s.recoveredBackup}
	if s.recoveredFile != "" {
		out["recovered_file"] = s.recoveredFile
	}
	if s.recoveredBackupErr != "" {
		out["recovered_backup_error"] = s.recoveredBackupErr
	}
	return out
}

// write 原子写：临时文件写满同步后改名覆盖，崩溃不留半截文件。
func (s *usageStore) write(all []usageEvent) error {
	return durableWriteJSON(s.path, all, 0600)
}

// record 记一条事件并落盘；超上限裁剪最旧。字段非法返回 errUsageInvalid。
func (s *usageStore) record(ev usageEvent) (usageEvent, error) {
	ev.Model = strings.TrimSpace(ev.Model)
	ev.Channel = strings.TrimSpace(ev.Channel)
	ev.Agent = strings.TrimSpace(ev.Agent)
	ev.Task = strings.TrimSpace(ev.Task)
	ev.ErrorKind = strings.TrimSpace(ev.ErrorKind)
	ev.UsageSource = strings.TrimSpace(ev.UsageSource)
	ev.ReasoningEffort = strings.TrimSpace(ev.ReasoningEffort)
	ev.ReasoningApplied = strings.TrimSpace(ev.ReasoningApplied)
	ev.ReasoningSource = strings.TrimSpace(ev.ReasoningSource)
	ev.ReasoningNote = strings.TrimSpace(ev.ReasoningNote)
	if ev.UsageSource == "" {
		// 未声明来源但带了数字：按“调用方估算(estimated)”落账，不冒充 provider 精确值；
		// 无数字（0/0）才是 unknown。真实上游 usage 必须显式标 provider（聊天/流式路径已自动标注）。
		if ev.InputTokens > 0 || ev.OutputTokens > 0 {
			ev.UsageSource = "estimated"
		} else {
			ev.UsageSource = "unknown"
		}
	}
	if ev.Truncated {
		ev.Success = false
	}
	now := s.clock()
	if ev.At == 0 {
		ev.At = now.UnixMilli()
	}
	// 时间戳只接受合理范围：2000 年后、未来不超过一天（容忍时钟偏差），防脏数据撑爆按天序列。
	if !usageValid(ev) || ev.At < time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() ||
		ev.At > now.Add(24*time.Hour).UnixMilli() {
		return usageEvent{}, errUsageInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return usageEvent{}, e
	}
	all = append(all, ev)
	sort.SliceStable(all, func(i, j int) bool { return all[i].At < all[j].At })
	if over := len(all) - s.cap(); over > 0 {
		all = append([]usageEvent{}, all[over:]...)
	}
	if e := s.write(all); e != nil {
		return usageEvent{}, e
	}
	return ev, nil
}

// list 返回最近 limit 条事件，新到旧。
func (s *usageStore) list(limit int) ([]usageEvent, error) {
	if limit < 0 {
		return nil, errUsageInvalid
	}
	if limit == 0 {
		limit = usageDefaultListLimit
	}
	if limit > usageMaxListLimit {
		limit = usageMaxListLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return nil, e
	}
	out := []usageEvent{}
	for i := len(all) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, all[i])
	}
	return out, nil
}

func usageBucketAdd(m map[string]*usageBucket, name string, e usageEvent) {
	if name == "" {
		name = usageUnlabeled
	}
	b := m[name]
	if b == nil {
		b = &usageBucket{Name: name}
		m[name] = b
	}
	b.Requests++
	b.add(e, b.Requests)
	if e.Success {
		b.Success++
	} else {
		b.Failed++
	}
	b.InputTokens += e.InputTokens
	b.OutputTokens += e.OutputTokens
	b.TotalTokens += e.totalTokens()
	b.DurationMS += e.DurationMS
	switch e.UsageSource {
	case "provider":
		b.ProviderRequests++
	case "estimated":
		b.EstimatedRequests++
	default:
		b.UnknownRequests++
	}
}

// usageBuckets 把聚合 map 转成切片：按总 token 降序、请求数降序、名称升序；空返回 []。
func usageBuckets(m map[string]*usageBucket) []usageBucket {
	out := []usageBucket{}
	for _, b := range m {
		if b.Requests > 0 {
			b.AvgDuration = b.DurationMS / b.Requests
		}
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// summary 按时间范围聚合。fromMS 含、toMS 不含，0 为不限；days>0 表示最近 N 个自然日（含今天），与 from/to 互斥。
func (s *usageStore) summary(fromMS, toMS int64, days int) (usageSummary, error) {
	return s.summaryFiltered(fromMS, toMS, days, "", "", "", "")
}

// summaryFiltered 在 summary 基础上按模型/供应商通道/智能体/任务做精确过滤聚合。
func (s *usageStore) summaryFiltered(fromMS, toMS int64, days int, fModel, fChannel, fAgent, fTask string) (usageSummary, error) {
	now := s.clock()
	loc := now.Location()
	if days < 0 || days > usageMaxRangeDays || fromMS < 0 || toMS < 0 ||
		(days > 0 && (fromMS != 0 || toMS != 0)) ||
		(fromMS > 0 && toMS > 0 && fromMS > toMS) {
		return usageSummary{}, errUsageInvalid
	}
	if days > 0 {
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		fromMS = today.AddDate(0, 0, -(days - 1)).UnixMilli()
		toMS = today.AddDate(0, 0, 1).UnixMilli()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return usageSummary{}, e
	}
	sum := usageSummary{FromMS: fromMS, ToMS: toMS,
		ByModel: []usageBucket{}, ByChannel: []usageBucket{}, ByAgent: []usageBucket{}, ByTask: []usageBucket{}, ByDay: []usageDay{},
		Filters: usageFilters{Model: fModel, Channel: fChannel, Agent: fAgent, Task: fTask}}
	byModel := map[string]*usageBucket{}
	byChannel := map[string]*usageBucket{}
	byAgent := map[string]*usageBucket{}
	byTask := map[string]*usageBucket{}
	type dayAgg struct {
		day     usageDay
		byModel map[string]*usageBucket
	}
	dayMap := map[string]*dayAgg{}
	var firstAt, lastAt int64
	for _, ev := range all {
		if (fromMS > 0 && ev.At < fromMS) || (toMS > 0 && ev.At >= toMS) {
			continue
		}
		if fModel != "" && ev.Model != fModel {
			continue
		}
		if fChannel != "" && ev.Channel != fChannel {
			continue
		}
		if fAgent != "" && ev.Agent != fAgent {
			continue
		}
		if fTask != "" && ev.Task != fTask {
			continue
		}
		if firstAt == 0 || ev.At < firstAt {
			firstAt = ev.At
		}
		if ev.At > lastAt {
			lastAt = ev.At
		}
		sum.Requests++
		sum.add(ev, sum.Requests)
		if ev.Success {
			sum.Success++
		} else {
			sum.Failed++
		}
		sum.InputTokens += ev.InputTokens
		sum.OutputTokens += ev.OutputTokens
		sum.TotalTokens += ev.totalTokens()
		sum.DurationMS += ev.DurationMS
		switch ev.UsageSource {
		case "provider":
			sum.ProviderRequests++
		case "estimated":
			sum.EstimatedRequests++
		default:
			sum.UnknownRequests++
		}
		usageBucketAdd(byModel, ev.Model, ev)
		usageBucketAdd(byChannel, ev.Channel, ev)
		usageBucketAdd(byAgent, ev.Agent, ev)
		usageBucketAdd(byTask, ev.Task, ev)
		date := time.UnixMilli(ev.At).In(loc).Format("2006-01-02")
		d := dayMap[date]
		if d == nil {
			d = &dayAgg{day: usageDay{Date: date, ByModel: []usageBucket{}}, byModel: map[string]*usageBucket{}}
			dayMap[date] = d
		}
		d.day.Requests++
		d.day.add(ev, d.day.Requests)
		if ev.Success {
			d.day.Success++
		} else {
			d.day.Failed++
		}
		d.day.InputTokens += ev.InputTokens
		d.day.OutputTokens += ev.OutputTokens
		d.day.TotalTokens += ev.totalTokens()
		usageBucketAdd(d.byModel, ev.Model, ev)
	}
	if sum.Requests > 0 {
		sum.AvgDuration = sum.DurationMS / sum.Requests
	}
	sum.ByModel = usageBuckets(byModel)
	sum.ByChannel = usageBuckets(byChannel)
	sum.ByAgent = usageBuckets(byAgent)
	sum.ByTask = usageBuckets(byTask)

	// 按天序列范围：显式范围按范围补零；不限范围按首末事件日补零；跨度过大只给有数据的天。
	dayStart := func(ms int64) time.Time {
		t := time.UnixMilli(ms).In(loc)
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
	var start, end time.Time // end 为最后一天（含）
	haveRange := false
	switch {
	case fromMS > 0 && toMS == fromMS:
		// 显式空范围：无按天序列
	case fromMS > 0 && toMS > fromMS:
		start, end, haveRange = dayStart(fromMS), dayStart(toMS-1), true
	case fromMS > 0:
		start, haveRange = dayStart(fromMS), true
		end = dayStart(now.UnixMilli())
		if lastAt > 0 && dayStart(lastAt).After(end) {
			end = dayStart(lastAt)
		}
		if end.Before(start) {
			end = start
		}
	case toMS > 0 && firstAt > 0:
		start, end, haveRange = dayStart(firstAt), dayStart(toMS-1), true
	case firstAt > 0:
		start, end, haveRange = dayStart(firstAt), dayStart(lastAt), true
	}
	if haveRange {
		span := int(end.Sub(start).Hours()/24) + 1
		if span > usageMaxRangeDays {
			if days > 0 || (fromMS > 0 && toMS > 0) {
				return usageSummary{}, errUsageInvalid
			}
			haveRange = false // 历史跨度过大：下面只输出有数据的天，不补零
		} else {
			for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
				date := d.Format("2006-01-02")
				if agg := dayMap[date]; agg != nil {
					agg.day.ByModel = usageBuckets(agg.byModel)
					sum.ByDay = append(sum.ByDay, agg.day)
				} else {
					sum.ByDay = append(sum.ByDay, usageDay{Date: date, ByModel: []usageBucket{}})
				}
			}
		}
	}
	if !haveRange && len(dayMap) > 0 {
		dates := make([]string, 0, len(dayMap))
		for date := range dayMap {
			dates = append(dates, date)
		}
		sort.Strings(dates)
		for _, date := range dates {
			agg := dayMap[date]
			agg.day.ByModel = usageBuckets(agg.byModel)
			sum.ByDay = append(sum.ByDay, agg.day)
		}
	}
	return sum, nil
}

// middleware 处理 POST /migration/usage，动作 record / summary / list。
func (s *usageStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/usage" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var q usageRequest
		switch r.Method {
		case "GET":
			q.Action = "summary"
			values, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				http.Error(w, "invalid query", 400)
				return
			}
			for k, vs := range values {
				if len(vs) != 1 {
					http.Error(w, "duplicate parameter", 400)
					return
				}
				v := vs[0]
				switch k {
				case "action":
					if v != "summary" {
						http.Error(w, "summary only", 400)
						return
					}
				case "period":
					q.Period = v
				case "days":
					n, e := strconv.Atoi(v)
					if e != nil {
						http.Error(w, "invalid days", 400)
						return
					}
					q.Days = &n
				case "from_ms", "to_ms":
					n, e := strconv.ParseInt(v, 10, 64)
					if e != nil {
						http.Error(w, "invalid range", 400)
						return
					}
					if k == "from_ms" {
						q.FromMS = &n
					} else {
						q.ToMS = &n
					}
				case "model":
					q.Model = v
				case "channel":
					q.Channel = v
				case "agent":
					q.Agent = v
				case "task":
					q.Task = v
				default:
					http.Error(w, "unknown parameter", 400)
					return
				}
			}
		case "POST":
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
			d.DisallowUnknownFields()
			if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if q.Period != "" && (q.Action != "summary" || q.Days != nil || q.FromMS != nil || q.ToMS != nil) {
			http.Error(w, "period conflicts with range", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(e error) {
			if errors.Is(e, errUsageInvalid) {
				http.Error(w, "invalid usage fields", 400)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(500)
			body := map[string]any{"error": "usage storage unavailable"}
			for k, v := range s.recoveryStatus() {
				body[k] = v
			}
			_ = json.NewEncoder(w).Encode(body)
		}
		switch q.Action {
		case "record":
			success := true
			if q.Success != nil {
				success = *q.Success
			}
			truncated := false
			if q.Truncated != nil {
				truncated = *q.Truncated
			}
			ev, e := s.record(usageEvent{At: q.At, Model: q.Model, Channel: q.Channel, Agent: q.Agent, Task: q.Task,
				InputTokens: q.InputTokens, OutputTokens: q.OutputTokens, DurationMS: q.DurationMS,
				Success: success, Truncated: truncated, ErrorKind: q.ErrorKind, UsageSource: q.UsageSource,
				ReasoningEffort: q.ReasoningEffort, ReasoningApplied: q.ReasoningApplied,
				ReasoningSource: q.ReasoningSource, ReasoningNote: q.ReasoningNote})
			if e != nil {
				fail(e)
				return
			}
			emit(map[string]any{"ok": true, "event": ev})
		case "summary":
			var from, to int64
			days := 0
			if q.FromMS != nil {
				from = *q.FromMS
			}
			if q.ToMS != nil {
				to = *q.ToMS
			}
			if q.Days != nil {
				days = *q.Days
			}
			now := s.clock()
			start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			switch q.Period {
			case "", "all":
			case "day":
				from, to = start.UnixMilli(), start.AddDate(0, 0, 1).UnixMilli()
			case "week":
				start = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
				from, to = start.UnixMilli(), start.AddDate(0, 0, 7).UnixMilli()
			case "month":
				start = start.AddDate(0, 0, 1-start.Day())
				from, to = start.UnixMilli(), start.AddDate(0, 1, 0).UnixMilli()
			default:
				fail(errUsageInvalid)
				return
			}
			sum, e := s.summaryFiltered(from, to, days, strings.TrimSpace(q.Model), strings.TrimSpace(q.Channel), strings.TrimSpace(q.Agent), strings.TrimSpace(q.Task))
			if e != nil {
				fail(e)
				return
			}
			sum.Period = q.Period
			emit(sum)
		case "list":
			out, e := s.list(q.Limit)
			if e != nil {
				fail(e)
				return
			}
			emit(out)
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
