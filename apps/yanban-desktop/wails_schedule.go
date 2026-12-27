package main

// 定时任务（BATCH7 可靠性增强）：
//   - CRUD + 到期计算，真落盘（durableWriteJSON 原子写），重启保持；
//   - 支持 daily / weekly / interval / cron（5 段：分 时 日 月 周，周 0/7=周日）；
//   - cron 与 daily/weekly 的 next_run 统一按 Asia/Shanghai（UTC+8，无夏令时）计算；
//   - due 领取即持久化 Running/LastScheduledFor，防重复触发同一时刻；重启时把上次
//     未完成的 Running 标为 interrupted 并推进锚点，不重复补跑；
//   - 停机期间错过：只补跑一次并标注 missed=true；不连环补跑（mark-run 以当前时间
//     为新的 LastRun 锚点）；
//   - 上一轮未完成（Running=true）再次到期：不返回任务，持久化记录 skipped_overlap
//     与 skipped_overlap_count；
//   - mark-run 支持 status/error/result 落盘，可查最近结果与失败原因；
//   - 损坏 schedule 文件按第六批策略隔离为 .corrupt-<时间戳>、以空状态恢复，并在
//     status action 返回 recovered/recovered_file 标记。
import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const scheduleTimezoneName = "Asia/Shanghai"

var (
	scheduleLocOnce sync.Once
	scheduleLoc     *time.Location
)

// scheduleLocation 返回 Asia/Shanghai 时区；中国当前无夏令时（固定 UTC+8），
// 若运行环境缺少 tzdata 则退回 FixedZone，保证 next_run 与服务器时区无关。
func scheduleLocation() *time.Location {
	scheduleLocOnce.Do(func() {
		if loc, e := time.LoadLocation(scheduleTimezoneName); e == nil {
			scheduleLoc = loc
			return
		}
		scheduleLoc = time.FixedZone(scheduleTimezoneName, 8*3600)
	})
	return scheduleLoc
}

type scheduledTask struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prompt     string `json:"prompt"`
	Kind       string `json:"kind"`                  // daily | weekly | interval | cron
	TimeOfDay  string `json:"time_of_day,omitempty"` // HH:mm，daily/weekly 用
	Weekday    int    `json:"weekday,omitempty"`     // 0=周日..6=周六，weekly 用
	EveryMin   int    `json:"every_minutes,omitempty"`
	CronExpr   string `json:"cron_expr,omitempty"` // 5 段 cron，kind=cron 用
	Enabled    bool   `json:"enabled"`
	Created    int64  `json:"created_at_ms"`
	Updated    int64  `json:"updated_at_ms"`
	LastRun    int64  `json:"last_run_at_ms,omitempty"`
	NextRun    int64  `json:"next_run_at_ms,omitempty"`
	NextRunISO string `json:"next_run_iso,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	// 执行状态/结果持久化（旧文件缺字段按零值兼容读取）
	LastScheduledFor    int64  `json:"last_scheduled_for_ms,omitempty"`
	Running             bool   `json:"running"`
	Missed              bool   `json:"missed"`
	SkippedOverlap      bool   `json:"skipped_overlap"`
	SkippedOverlapCount int    `json:"skipped_overlap_count"`
	LastSkippedAt       int64  `json:"last_skipped_at_ms,omitempty"`
	LastRunStatus       string `json:"last_run_status,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	LastResult          string `json:"last_result,omitempty"`
	LastFinishedAt      int64  `json:"last_finished_at_ms,omitempty"`
	// BATCH18: 自动调度器真实执行所需的追加字段（旧文件缺失按空值兼容，前端无需填写）。
	// ConversationID 供同一任务复用会话；PendingApprovalID 为 permission=ask 挂起审批记录；
	// LastModel 记录最近一次真实执行的模型 ID。
	ConversationID    string `json:"conversation_id,omitempty"`
	PendingApprovalID string `json:"pending_approval_id,omitempty"`
	LastModel         string `json:"last_model,omitempty"`
}
type scheduleStore struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
	// BATCH18: 主进程自动调度器（只读状态展示/生命周期由 runner 自己管理；nil 表示未装配）。
	runner *scheduleRunner
	// 损坏恢复标记（BATCH6 策略：隔离为 .corrupt-<时间戳> 后空状态启动）
	recovered        bool
	recoveredFile    string
	runtimeRecovered bool // 本实例已完成一次重启中断恢复检查
}
type scheduleRequest struct {
	Action    string `json:"action"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prompt    string `json:"prompt"`
	Kind      string `json:"kind"`
	TimeOfDay string `json:"time_of_day"`
	Weekday   int    `json:"weekday"`
	EveryMin  int    `json:"every_minutes"`
	CronExpr  string `json:"cron_expr"`
	Enabled   *bool  `json:"enabled"`
	// mark-run 可选结果字段：status=success|failed|cancelled
	Status string `json:"status"`
	Error  string `json:"error"`
	Result string `json:"result"`
}

// ---------------- cron 5 段解析 ----------------

type cronSpec struct {
	minute uint64
	hour   uint64
	dom    uint64
	month  uint64
	dow    uint64
	anyDOM bool
	anyDOW bool
}

func cronFieldName(idx int) string {
	return [...]string{"分", "时", "日", "月", "周"}[idx]
}

func cronParseNumber(field, part string, min, max int) (int, error) {
	if part == "" {
		return 0, fmt.Errorf("字段「%s」包含空值", field)
	}
	for _, r := range part {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("字段「%s」的值 %q 不是合法数字", field, part)
		}
	}
	n, e := strconv.Atoi(part)
	if e != nil || n < min || n > max {
		return 0, fmt.Errorf("字段「%s」的值 %q 超出范围 %d-%d", field, part, min, max)
	}
	return n, nil
}

func cronParseField(raw string, idx int) (uint64, bool, error) {
	field := cronFieldName(idx)
	min, max := 0, 59
	switch idx {
	case 1:
		min, max = 0, 23
	case 2:
		min, max = 1, 31
	case 3:
		min, max = 1, 12
	case 4:
		min, max = 0, 7 // 7 也代表周日，统一归一为 0
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, fmt.Errorf("字段「%s」不能为空", field)
	}
	if raw == "?" {
		return 0, false, fmt.Errorf("字段「%s」不支持 ?，请使用 *", field)
	}
	any := raw == "*"
	var mask uint64
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			return 0, false, fmt.Errorf("字段「%s」包含空的列表项", field)
		}
		step := 1
		base := item
		if slash := strings.IndexByte(item, '/'); slash >= 0 {
			base = item[:slash]
			stepStr := item[slash+1:]
			if stepStr == "" {
				return 0, false, fmt.Errorf("字段「%s」的步长 / 后缺少数字", field)
			}
			v, e := strconv.Atoi(stepStr)
			if e != nil || v <= 0 {
				return 0, false, fmt.Errorf("字段「%s」的步长 %q 必须是正整数", field, stepStr)
			}
			step = v
		}
		start, end := min, max
		if base != "*" {
			if dash := strings.IndexByte(base, '-'); dash >= 0 {
				a, e := cronParseNumber(field, base[:dash], min, max)
				if e != nil {
					return 0, false, e
				}
				b, e := cronParseNumber(field, base[dash+1:], min, max)
				if e != nil {
					return 0, false, e
				}
				if a > b {
					return 0, false, fmt.Errorf("字段「%s」范围 %q 起点大于终点", field, base)
				}
				start, end = a, b
			} else {
				v, e := cronParseNumber(field, base, min, max)
				if e != nil {
					return 0, false, e
				}
				start, end = v, max
				if step == 1 {
					end = v
				}
			}
		}
		for v := start; v <= end; v += step {
			vv := v
			if idx == 4 && vv == 7 {
				vv = 0
			}
			mask |= 1 << uint(vv)
		}
	}
	return mask, any, nil
}

func parseCronExpr(expr string) (cronSpec, error) {
	var spec cronSpec
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return spec, fmt.Errorf("需要 5 段（分 时 日 月 周），当前为 %d 段", len(fields))
	}
	var err error
	if spec.minute, _, err = cronParseField(fields[0], 0); err != nil {
		return spec, err
	}
	if spec.hour, _, err = cronParseField(fields[1], 1); err != nil {
		return spec, err
	}
	if spec.dom, spec.anyDOM, err = cronParseField(fields[2], 2); err != nil {
		return spec, err
	}
	if spec.month, _, err = cronParseField(fields[3], 3); err != nil {
		return spec, err
	}
	if spec.dow, spec.anyDOW, err = cronParseField(fields[4], 4); err != nil {
		return spec, err
	}
	if spec.minute == 0 || spec.hour == 0 || spec.month == 0 || spec.dow == 0 {
		return spec, errors.New("cron 字段没有任何有效取值")
	}
	// dom 用 1..31 位，dow 用 0..6 位，均为 0 时表示无匹配（例如 2 月 31 日）
	return spec, nil
}

func validateCronExpr(expr string) error {
	_, e := parseCronExpr(expr)
	return e
}

func (s cronSpec) matches(t time.Time) bool {
	t = t.In(scheduleLocation())
	if s.minute&(1<<uint(t.Minute())) == 0 {
		return false
	}
	if s.hour&(1<<uint(t.Hour())) == 0 {
		return false
	}
	if s.month&(1<<uint(int(t.Month()))) == 0 {
		return false
	}
	domOK := s.dom&(1<<uint(t.Day())) != 0
	dowOK := s.dow&(1<<uint(int(t.Weekday()))) != 0
	if s.anyDOM && s.anyDOW {
		return true
	}
	if s.anyDOM {
		return dowOK
	}
	if s.anyDOW {
		return domOK
	}
	// 标准 crontab 语义：日与周同时受限时，任一匹配即触发。
	return domOK || dowOK
}

// cronNextAfter 返回严格晚于 after 的下一次匹配时间（Asia/Shanghai，无夏令时）。
func cronNextAfter(spec cronSpec, after time.Time) time.Time {
	loc := scheduleLocation()
	start := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	// 搜索上限 12 年（覆盖闰年 2 月 29 日等最长 8 年周期）。
	limit := day.AddDate(12, 0, 0)
	for ; day.Before(limit); day = day.AddDate(0, 0, 1) {
		monthOK := spec.month&(1<<uint(int(day.Month()))) != 0
		domOK := spec.dom&(1<<uint(day.Day())) != 0
		dowOK := spec.dow&(1<<uint(int(day.Weekday()))) != 0
		dayOK := false
		if spec.anyDOM && spec.anyDOW {
			dayOK = true
		} else if spec.anyDOM {
			dayOK = dowOK
		} else if spec.anyDOW {
			dayOK = domOK
		} else {
			dayOK = domOK || dowOK
		}
		if !monthOK || !dayOK {
			continue
		}
		for h := 0; h < 24; h++ {
			if spec.hour&(1<<uint(h)) == 0 {
				continue
			}
			for m := 0; m < 60; m++ {
				if spec.minute&(1<<uint(m)) == 0 {
					continue
				}
				cand := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
				if !cand.Before(start) {
					return cand
				}
			}
		}
	}
	return time.Time{}
}

// ---------------- 校验 / next_run ----------------

func scheduleValidate(t scheduledTask) error {
	if strings.TrimSpace(t.Name) != t.Name || t.Name == "" || utf8.RuneCountInString(t.Name) > 80 ||
		strings.IndexFunc(t.Name, unicode.IsControl) >= 0 || len(t.Prompt) == 0 || len(t.Prompt) > 64*1024 {
		return errors.New("任务名称不能为空、最长 80 字，提示词不能为空且最长 64KB")
	}
	switch t.Kind {
	case "daily":
		if _, e := time.Parse("15:04", t.TimeOfDay); e != nil {
			return errors.New("time_of_day 必须是 HH:mm 格式（例如 09:30）")
		}
	case "weekly":
		if _, e := time.Parse("15:04", t.TimeOfDay); e != nil {
			return errors.New("time_of_day 必须是 HH:mm 格式（例如 09:30）")
		}
		if t.Weekday < 0 || t.Weekday > 6 {
			return errors.New("weekday 必须是 0-6（0=周日，1=周一 … 6=周六）")
		}
	case "interval":
		if t.EveryMin < 1 || t.EveryMin > 7*24*60 {
			return errors.New("every_minutes 必须在 1-10080 之间")
		}
	case "cron":
		if e := validateCronExpr(t.CronExpr); e != nil {
			return fmt.Errorf("cron 表达式不合法：%v", e)
		}
	default:
		return fmt.Errorf("不支持的定时类型 %q（支持 daily / weekly / interval / cron）", t.Kind)
	}
	return nil
}

func scheduleValid(t scheduledTask) bool { return scheduleValidate(t) == nil }

// nextRunAfter 计算严格晚于 after 的下一次触发时间（Asia/Shanghai，UTC+8 无夏令时）。
// BATCH9 时钟异常保护：有效锚点取 max(after, Created, LastRun)：
//   - 系统时钟回拨到 LastRun/Created 之前时，不回退到已执行或任务创建前的槽位；
//   - 系统时钟前跳后计算下一槽位不受影响，不会重复返回同一触发点。
func nextRunAfter(t scheduledTask, after time.Time) time.Time {
	if !t.Enabled {
		return time.Time{}
	}
	effective := after
	if t.Created > 0 {
		if ct := time.UnixMilli(t.Created); ct.After(effective) {
			effective = ct
		}
	}
	if t.LastRun > 0 {
		if lt := time.UnixMilli(t.LastRun); lt.After(effective) {
			effective = lt
		}
	}
	switch t.Kind {
	case "interval":
		base := after
		if t.LastRun > 0 {
			base = time.UnixMilli(t.LastRun)
		} else if t.Created > 0 {
			if ct := time.UnixMilli(t.Created); ct.After(base) {
				base = ct
			}
		}
		if base.After(after) {
			return base.Add(time.Duration(t.EveryMin) * time.Minute)
		}
		// 已过期：从 after 起算一个间隔，避免连环补跑
		return after.Add(time.Duration(t.EveryMin) * time.Minute)
	case "daily", "weekly":
		hm, e := time.Parse("15:04", t.TimeOfDay)
		if e != nil {
			return time.Time{}
		}
		loc := scheduleLocation()
		base := effective.In(loc)
		for d := 0; d <= 8; d++ {
			day := base.AddDate(0, 0, d)
			if t.Kind == "weekly" && int(day.Weekday()) != t.Weekday {
				continue
			}
			cand := time.Date(day.Year(), day.Month(), day.Day(), hm.Hour(), hm.Minute(), 0, 0, loc)
			if cand.After(effective) {
				return cand
			}
		}
	case "cron":
		spec, e := parseCronExpr(t.CronExpr)
		if e != nil {
			return time.Time{}
		}
		return cronNextAfter(spec, effective)
	}
	return time.Time{}
}

func (s *scheduleStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// scheduledSlot 计算基于创建/上次运行锚点的首次到期槽位（早于当前时间时只补跑一次）。
func scheduledSlot(t scheduledTask, now time.Time) (time.Time, bool) {
	if !t.Enabled || t.Created <= 0 {
		return time.Time{}, false
	}
	anchor := time.UnixMilli(t.Created)
	if t.LastRun > 0 {
		anchor = time.UnixMilli(t.LastRun)
	}
	var next time.Time
	if t.Kind == "interval" {
		next = anchor.Add(time.Duration(t.EveryMin) * time.Minute)
	} else {
		probe := t
		probe.Enabled = true
		next = nextRunAfter(probe, anchor)
	}
	if next.IsZero() || next.After(now) {
		return time.Time{}, false
	}
	return next, true
}

// scheduleSlotMissed 判断到期槽位是否属于停机/错过后的补跑：超出 2 分钟宽限，
// 或在该槽位之后还存在另一个已经到期的触发时刻。
func scheduleSlotMissed(t scheduledTask, slot, now time.Time) bool {
	if now.Sub(slot) > 2*time.Minute {
		return true
	}
	if t.Kind == "interval" {
		next := slot.Add(time.Duration(t.EveryMin) * time.Minute)
		return !next.After(now)
	}
	probe := t
	probe.Enabled = true
	next := nextRunAfter(probe, slot)
	return !next.IsZero() && !next.After(now)
}

func (s *scheduleStore) read() ([]scheduledTask, error) {
	var all []scheduledTask
	exists, recovered, backup, e := durableReadJSON(s.path, 8*1024*1024, &all, s.clock)
	if e != nil {
		return nil, e
	}
	if recovered {
		s.recovered = true
		s.recoveredFile = backup
		s.runtimeRecovered = true
		return []scheduledTask{}, nil
	}
	if !exists {
		s.runtimeRecovered = true
		return []scheduledTask{}, nil
	}
	valid := all != nil && len(all) <= 200
	ids := map[string]bool{}
	if valid {
		for _, v := range all {
			if len(v.ID) != 32 || ids[v.ID] || !scheduleValid(v) {
				valid = false
				break
			}
			if _, err := hex.DecodeString(v.ID); err != nil {
				valid = false
				break
			}
			ids[v.ID] = true
		}
	}
	if !valid {
		bp, ie := durableIsolateCorrupt(s.path, s.clock)
		if ie != nil {
			return nil, fmt.Errorf("schedule 文件损坏且隔离备份失败：%v", ie)
		}
		s.recovered = true
		s.recoveredFile = bp
		s.runtimeRecovered = true
		return []scheduledTask{}, nil
	}
	// 进程重启后的首次读取：上一轮遗留 Running=true 不能永远卡死，也不能在同一
	// 时刻重复触发；标记 interrupted 并把 LastRun 推进到当前时刻。
	if !s.runtimeRecovered {
		s.runtimeRecovered = true
		changed := false
		nowMs := s.clock().UnixMilli()
		for i := range all {
			if all[i].Running {
				all[i].Running = false
				all[i].LastRunStatus = "interrupted"
				all[i].LastError = "进程重启时任务执行中断，已跳过该次避免重复触发"
				if all[i].LastRun < nowMs {
					all[i].LastRun = nowMs
				}
				all[i].LastFinishedAt = nowMs
				all[i].Updated = nowMs
				changed = true
			}
		}
		if changed {
			if e := s.write(all); e != nil {
				return nil, e
			}
		}
	}
	return all, nil
}
func (s *scheduleStore) write(all []scheduledTask) error {
	return durableWriteJSON(s.path, all, 0600)
}
func (s *scheduleStore) decorate(all []scheduledTask) []scheduledTask {
	now := s.clock()
	out := make([]scheduledTask, len(all))
	copy(out, all)
	loc := scheduleLocation()
	for i := range out {
		out[i].Timezone = scheduleTimezoneName
		if out[i].NextRun > 0 {
			out[i].NextRunISO = time.UnixMilli(out[i].NextRun).In(loc).Format(time.RFC3339)
		}
		if n := nextRunAfter(out[i], now); !n.IsZero() {
			out[i].NextRun = n.UnixMilli()
			out[i].NextRunISO = n.In(loc).Format(time.RFC3339)
		} else {
			out[i].NextRun = 0
			out[i].NextRunISO = ""
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out
}

func scheduleTruncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := 0
	for i := range s {
		if i > max {
			break
		}
		cut = i
	}
	return s[:cut] + "…(已截断)"
}

// createCronTask 供 BATCH14 小程序定时任务复用既有 cron 校验/时区/原子落盘实现。
// 返回创建后的任务（含 next_run_at_ms / next_run_iso）；cron 非法明确报错且不落盘。
func (s *scheduleStore) createCronTask(name, prompt, cronExpr string, enabled bool) (scheduledTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, e := s.read()
	if e != nil {
		return scheduledTask{}, errors.New("schedule storage unavailable")
	}
	now := s.clock()
	v := scheduledTask{
		Name: strings.TrimSpace(name), Prompt: prompt, Kind: "cron", CronExpr: strings.TrimSpace(cronExpr),
		Enabled: enabled, Updated: now.UnixMilli(), Created: now.UnixMilli(),
	}
	if err := scheduleValidate(v); err != nil {
		return scheduledTask{}, fmt.Errorf("定时任务字段不合法：%w", err)
	}
	if len(all) >= 200 {
		return scheduledTask{}, errors.New("schedule limit reached")
	}
	var id [16]byte
	if _, e := rand.Read(id[:]); e != nil {
		return scheduledTask{}, errors.New("cannot assign schedule id")
	}
	v.ID = hex.EncodeToString(id[:])
	all = append(all, v)
	if e := s.write(all); e != nil {
		return scheduledTask{}, errors.New("could not save scheduled tasks")
	}
	return s.decorate([]scheduledTask{v})[0], nil
}

// scheduleClaimDue 是 HTTP due 与 BATCH18 自动调度器共用的原子领取逻辑：
// 在已加锁读出的 all 上原地标记到期任务 Running/LastScheduledFor 等，返回本次可执行副本。
// 上一轮 Running 未结束时只记录 skipped_overlap（按分钟节流）且不返回任务。
func scheduleClaimDue(all []scheduledTask, now time.Time) ([]scheduledTask, bool) {
	var due []scheduledTask
	changed := false
	nowMs := now.UnixMilli()
	for i := range all {
		t := &all[i]
		if !t.Enabled {
			continue
		}
		slot, isDue := scheduledSlot(*t, now)
		if t.Running {
			if isDue {
				// 重叠记录按分钟节流，避免正常轮询反复累加。
				if t.LastSkippedAt == 0 || nowMs-t.LastSkippedAt >= 60*1000 {
					t.SkippedOverlap = true
					t.SkippedOverlapCount++
					t.LastSkippedAt = nowMs
					t.LastRunStatus = "skipped_overlap"
					t.Updated = nowMs
					changed = true
				}
			}
			continue
		}
		if !isDue {
			continue
		}
		missed := scheduleSlotMissed(*t, slot, now)
		t.Running = true
		t.LastScheduledFor = slot.UnixMilli()
		t.Missed = missed
		t.LastRunStatus = "running"
		t.LastError = ""
		t.Updated = nowMs
		out := *t
		out.NextRun = slot.UnixMilli()
		out.NextRunISO = slot.In(scheduleLocation()).Format(time.RFC3339)
		out.Timezone = scheduleTimezoneName
		due = append(due, out)
		changed = true
	}
	return due, changed
}

func (s *scheduleStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/scheduled-tasks" {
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
		var q scheduleRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
		if e != nil {
			http.Error(w, "schedule storage unavailable", 500)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		now := s.clock()
		switch q.Action {
		case "status":
			emit(map[string]any{
				"ok": true, "timezone": scheduleTimezoneName,
				"missed_policy":     "catch_up_once",
				"overlap_policy":    "skip_and_record",
				"clock_skew_policy": "anchor_at_max_now_created_last_run",
				"recovered":         s.recovered,
				"recovered_file":    s.recoveredFile,
				"runner":            s.runnerView(),
				"tasks":             s.decorate(all),
			})
			return
		case "list":
			emit(s.decorate(all))
			return
		case "due":
			// 返回到期任务并原子领取（持久化 Running/LastScheduledFor），防止重复
			// 触发同一时刻；上一轮 Running 未结束时记录 skipped_overlap 且不返回。
			due, changed := scheduleClaimDue(all, now)
			if changed {
				if e = s.write(all); e != nil {
					http.Error(w, "could not save schedule state", 500)
					return
				}
			}
			if due == nil {
				due = []scheduledTask{}
			}
			emit(due)
			return
		}
		idx := -1
		for n, v := range all {
			if v.ID == q.ID {
				idx = n
				break
			}
		}
		switch q.Action {
		case "create", "update":
			enabled := true
			if q.Enabled != nil {
				enabled = *q.Enabled
			}
			v := scheduledTask{Name: strings.TrimSpace(q.Name), Prompt: q.Prompt, Kind: q.Kind,
				TimeOfDay: q.TimeOfDay, Weekday: q.Weekday, EveryMin: q.EveryMin,
				CronExpr: strings.TrimSpace(q.CronExpr), Enabled: enabled,
				Updated: now.UnixMilli(), Created: now.UnixMilli()}
			if err := scheduleValidate(v); err != nil {
				http.Error(w, "定时任务字段不合法："+err.Error(), 400)
				return
			}
			if q.Action == "create" {
				if len(all) >= 200 {
					http.Error(w, "schedule limit reached", 409)
					return
				}
				var id [16]byte
				if _, e = rand.Read(id[:]); e != nil {
					http.Error(w, "cannot assign schedule id", 500)
					return
				}
				v.ID = hex.EncodeToString(id[:])
				all = append(all, v)
			} else {
				if idx < 0 {
					http.Error(w, "scheduled task not found", 404)
					return
				}
				old := all[idx]
				// 保留执行运行态/结果字段，避免编辑计划时清掉历史与互斥状态。
				v.ID, v.Created, v.LastRun = old.ID, old.Created, old.LastRun
				v.LastScheduledFor = old.LastScheduledFor
				v.Running = old.Running
				v.Missed = old.Missed
				v.SkippedOverlap = old.SkippedOverlap
				v.SkippedOverlapCount = old.SkippedOverlapCount
				v.LastSkippedAt = old.LastSkippedAt
				v.LastRunStatus = old.LastRunStatus
				v.LastError = old.LastError
				v.LastResult = old.LastResult
				v.LastFinishedAt = old.LastFinishedAt
				// BATCH18: 调度器内部字段随编辑保留，避免清掉复用会话/审批挂起/最近模型。
				v.ConversationID = old.ConversationID
				v.PendingApprovalID = old.PendingApprovalID
				v.LastModel = old.LastModel
				all[idx] = v
			}
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]any{"task": s.decorate([]scheduledTask{v})[0], "recovered": s.recovered, "timezone": scheduleTimezoneName, "missed_policy": "catch_up_once"})
		case "delete":
			if idx < 0 {
				http.Error(w, "scheduled task not found", 404)
				return
			}
			all = append(all[:idx], all[idx+1:]...)
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]bool{"ok": true})
		case "mark-run", "record-run":
			if idx < 0 {
				http.Error(w, "scheduled task not found", 404)
				return
			}
			status := strings.TrimSpace(q.Status)
			if status == "" {
				status = "success"
			}
			switch status {
			case "success", "failed", "cancelled":
			default:
				http.Error(w, "status 只支持 success / failed / cancelled", 400)
				return
			}
			all[idx].LastRun = now.UnixMilli()
			all[idx].Updated = now.UnixMilli()
			all[idx].LastFinishedAt = now.UnixMilli()
			all[idx].Running = false
			all[idx].PendingApprovalID = ""
			all[idx].LastRunStatus = status
			all[idx].LastError = scheduleTruncateText(q.Error, 8192)
			all[idx].LastResult = scheduleTruncateText(q.Result, 8192)
			if all[idx].LastScheduledFor == 0 {
				all[idx].LastScheduledFor = now.UnixMilli()
			}
			if e = s.write(all); e != nil {
				http.Error(w, "could not save scheduled tasks", 500)
				return
			}
			emit(map[string]any{"task": s.decorate([]scheduledTask{all[idx]})[0], "recovered": s.recovered, "timezone": scheduleTimezoneName})
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}
