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
	"os"
	"path/filepath"
	"sort"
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
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	DurationMS   int64  `json:"duration_ms"`
	Success      bool   `json:"success"`
	ErrorKind    string `json:"error_kind,omitempty"` // 失败分类短码，不放错误原文
}

func (e usageEvent) totalTokens() int64 { return e.InputTokens + e.OutputTokens }

// usageBucket 是按某个维度（模型/通道/智能体）聚合的一桶。
type usageBucket struct {
	Name         string `json:"name"`
	Requests     int64  `json:"requests"`
	Success      int64  `json:"success_requests"`
	Failed       int64  `json:"failed_requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
	DurationMS   int64  `json:"duration_ms"`
	AvgDuration  int64  `json:"avg_duration_ms"`
}

// usageDay 是按天序列的一天，ByModel 供堆叠柱按模型堆叠；无调用的天零值补齐。
type usageDay struct {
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
	FromMS       int64         `json:"from_ms"` // 聚合范围起（含），0 表示不限
	ToMS         int64         `json:"to_ms"`   // 聚合范围止（不含），0 表示不限
	Requests     int64         `json:"total_requests"`
	Success      int64         `json:"success_requests"`
	Failed       int64         `json:"failed_requests"`
	InputTokens  int64         `json:"input_tokens"`
	OutputTokens int64         `json:"output_tokens"`
	TotalTokens  int64         `json:"total_tokens"`
	DurationMS   int64         `json:"duration_ms"`
	AvgDuration  int64         `json:"avg_duration_ms"`
	ByModel      []usageBucket `json:"by_model"`
	ByChannel    []usageBucket `json:"by_channel"`
	ByAgent      []usageBucket `json:"by_agent"`
	ByDay        []usageDay    `json:"by_day"`
}

type usageStore struct {
	path      string
	mu        sync.Mutex
	now       func() time.Time
	maxEvents int // 0 用默认值；测试可调小验证裁剪
}

type usageRequest struct {
	Action       string `json:"action"`
	At           int64  `json:"at_ms"`
	Model        string `json:"model"`
	Channel      string `json:"channel"`
	Agent        string `json:"agent"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	DurationMS   int64  `json:"duration_ms"`
	Success      *bool  `json:"success"` // 省略按成功记；失败必须显式传 false
	ErrorKind    string `json:"error_kind"`
	FromMS       int64  `json:"from_ms"`
	ToMS         int64  `json:"to_ms"`
	Days         int    `json:"days"`  // summary：最近 N 个自然日（含今天），与 from/to 互斥
	Limit        int    `json:"limit"` // list：最近 N 条，0 用默认，上限 usageMaxListLimit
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
	return e.At > 0 && usageNameValid(e.Model, true) && usageNameValid(e.Channel, false) &&
		usageNameValid(e.Agent, false) && usageNameValid(e.ErrorKind, false) &&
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
	if len(data) > 64*1024*1024 || json.Unmarshal(data, &all) != nil || all == nil || len(all) > usageHardMaxEvents {
		return nil, bad
	}
	for _, v := range all {
		if !usageValid(v) {
			return nil, bad
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].At < all[j].At })
	return all, nil
}

// write 原子写：临时文件写满同步后改名覆盖，崩溃不留半截文件。
func (s *usageStore) write(all []usageEvent) error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".usage-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(all); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}

// record 记一条事件并落盘；超上限裁剪最旧。字段非法返回 errUsageInvalid。
func (s *usageStore) record(ev usageEvent) (usageEvent, error) {
	ev.Model = strings.TrimSpace(ev.Model)
	ev.Channel = strings.TrimSpace(ev.Channel)
	ev.Agent = strings.TrimSpace(ev.Agent)
	ev.ErrorKind = strings.TrimSpace(ev.ErrorKind)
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
	if e.Success {
		b.Success++
	} else {
		b.Failed++
	}
	b.InputTokens += e.InputTokens
	b.OutputTokens += e.OutputTokens
	b.TotalTokens += e.totalTokens()
	b.DurationMS += e.DurationMS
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
		ByModel: []usageBucket{}, ByChannel: []usageBucket{}, ByAgent: []usageBucket{}, ByDay: []usageDay{}}
	byModel := map[string]*usageBucket{}
	byChannel := map[string]*usageBucket{}
	byAgent := map[string]*usageBucket{}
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
		if firstAt == 0 || ev.At < firstAt {
			firstAt = ev.At
		}
		if ev.At > lastAt {
			lastAt = ev.At
		}
		sum.Requests++
		if ev.Success {
			sum.Success++
		} else {
			sum.Failed++
		}
		sum.InputTokens += ev.InputTokens
		sum.OutputTokens += ev.OutputTokens
		sum.TotalTokens += ev.totalTokens()
		sum.DurationMS += ev.DurationMS
		usageBucketAdd(byModel, ev.Model, ev)
		usageBucketAdd(byChannel, ev.Channel, ev)
		usageBucketAdd(byAgent, ev.Agent, ev)
		date := time.UnixMilli(ev.At).In(loc).Format("2006-01-02")
		d := dayMap[date]
		if d == nil {
			d = &dayAgg{day: usageDay{Date: date, ByModel: []usageBucket{}}, byModel: map[string]*usageBucket{}}
			dayMap[date] = d
		}
		d.day.Requests++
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
		var q usageRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(e error) {
			if errors.Is(e, errUsageInvalid) {
				http.Error(w, "invalid usage fields", 400)
			} else {
				http.Error(w, "usage storage unavailable", 500)
			}
		}
		switch q.Action {
		case "record":
			success := true
			if q.Success != nil {
				success = *q.Success
			}
			ev, e := s.record(usageEvent{At: q.At, Model: q.Model, Channel: q.Channel, Agent: q.Agent,
				InputTokens: q.InputTokens, OutputTokens: q.OutputTokens, DurationMS: q.DurationMS,
				Success: success, ErrorKind: q.ErrorKind})
			if e != nil {
				fail(e)
				return
			}
			emit(map[string]any{"ok": true, "event": ev})
		case "summary":
			sum, e := s.summary(q.FromMS, q.ToMS, q.Days)
			if e != nil {
				fail(e)
				return
			}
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
