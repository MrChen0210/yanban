package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeControlDriver 记录每次驱动调用，验证状态机在待命/待确认时零调用。
type fakeControlDriver struct {
	mu       sync.Mutex
	captures int
	actions  []controlAction
	escFn    func()
	escStops int
}

func (f *fakeControlDriver) Available() (bool, string) { return true, "" }
func (f *fakeControlDriver) Capture(context.Context) ([]byte, int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures++
	return []byte{0x89, 'P', 'N', 'G'}, 1920, 1080, nil
}
func (f *fakeControlDriver) Do(_ context.Context, a controlAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, a)
	return nil
}
func (f *fakeControlDriver) WatchEsc(onEsc func()) (func(), error) {
	f.mu.Lock()
	f.escFn = onEsc
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.escStops++
		f.mu.Unlock()
	}, nil
}
func (f *fakeControlDriver) pressEsc() {
	f.mu.Lock()
	fn := f.escFn
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (f *fakeControlDriver) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captures, len(f.actions)
}

func TestControlDefaultOffAndStandbyZeroCapture(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	if snap := s.Snapshot(); snap.Authorized || snap.Phase != controlOff {
		t.Fatalf("default must be off: %+v", snap)
	}
	if _, _, _, err := s.Capture(context.Background()); !errors.Is(err, errControlNotAuthorized) {
		t.Fatalf("capture while off: %v", err)
	}
	if _, err := s.Perform(context.Background(), controlAction{Kind: "click", X: 1, Y: 1}); !errors.Is(err, errControlNotAuthorized) {
		t.Fatalf("perform while off: %v", err)
	}
	if _, err := s.BeginTask("t1"); !errors.Is(err, errControlNotAuthorized) {
		t.Fatalf("begin while off: %v", err)
	}
	// 打开开关只进待命，仍然零捕获、零注入。
	snap := s.SetAuthorized(true)
	if snap.Phase != controlStandby || snap.Capturing {
		t.Fatalf("authorize must enter standby without capturing: %+v", snap)
	}
	if _, _, _, err := s.Capture(context.Background()); !errors.Is(err, errControlZeroCapture) {
		t.Fatalf("standby capture must be refused: %v", err)
	}
	if _, err := s.Perform(context.Background(), controlAction{Kind: "click", X: 1, Y: 1}); !errors.Is(err, errControlNotActive) {
		t.Fatalf("standby perform must be refused: %v", err)
	}
	if c, a := d.counts(); c != 0 || a != 0 {
		t.Fatalf("driver must see zero calls in off/standby, got captures=%d actions=%d", c, a)
	}
}

func TestControlBeginCaptureActEscStop(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	s.SetAuthorized(true)
	snap, err := s.BeginTask("task-1")
	if err != nil || snap.Phase != controlActive || snap.TaskID != "task-1" {
		t.Fatalf("begin: %+v %v", snap, err)
	}
	if _, err := s.BeginTask("task-2"); !errors.Is(err, errControlBusy) {
		t.Fatalf("second begin must be busy: %v", err)
	}
	png, w, h, err := s.Capture(context.Background())
	if err != nil || len(png) == 0 || w != 1920 || h != 1080 {
		t.Fatalf("capture in active: %v %dx%d", err, w, h)
	}
	if _, err := s.Perform(context.Background(), controlAction{Kind: "click", X: 10, Y: 20}); err != nil {
		t.Fatalf("click: %v", err)
	}
	// Esc 立即回待命，之后捕获与动作全部拒绝。
	d.pressEsc()
	if snap := s.Snapshot(); snap.Phase != controlStandby || snap.TaskID != "" {
		t.Fatalf("esc must return to standby: %+v", snap)
	}
	if _, _, _, err := s.Capture(context.Background()); !errors.Is(err, errControlZeroCapture) {
		t.Fatalf("capture after esc: %v", err)
	}
	if c, a := d.counts(); c != 1 || a != 1 {
		t.Fatalf("driver calls captures=%d actions=%d, want 1/1", c, a)
	}
}

func TestControlDangerousNeedsConfirmation(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	s.SetAuthorized(true)
	if _, err := s.BeginTask("t"); err != nil {
		t.Fatal(err)
	}
	// 危险组合键：先确认，驱动零调用。
	pending, err := s.Perform(context.Background(), controlAction{Kind: "key", Key: "alt+f4"})
	if !errors.Is(err, errControlNeedsConfirm) || pending == nil {
		t.Fatalf("alt+f4 must need confirmation: %v %+v", err, pending)
	}
	if _, a := d.counts(); a != 0 {
		t.Fatalf("driver called before confirmation")
	}
	// 拒绝：仍然零调用。
	if err := s.Confirm(context.Background(), pending.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, a := d.counts(); a != 0 {
		t.Fatalf("driver called after rejection")
	}
	// 疑似命令文本同样进确认门；批准后才执行一次。
	pending, err = s.Perform(context.Background(), controlAction{Kind: "type", Text: "shutdown /s"})
	if !errors.Is(err, errControlNeedsConfirm) {
		t.Fatalf("shutdown text must need confirmation: %v", err)
	}
	if err := s.Confirm(context.Background(), pending.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, a := d.counts(); a != 1 {
		t.Fatalf("approved action must execute once, got %d", a)
	}
	// 普通文本不进确认门，审计不回显全文。
	if _, err := s.Perform(context.Background(), controlAction{Kind: "type", Text: "你好世界"}); err != nil {
		t.Fatal(err)
	}
	for _, ev := range s.Snapshot().Audit {
		if strings.Contains(ev.Detail, "你好世界") || strings.Contains(ev.Detail, "shutdown /s") {
			t.Fatalf("audit leaked typed text: %+v", ev)
		}
	}
}

func TestControlConfirmExpiryAndEscClearsPending(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	now := time.Now()
	s.now = func() time.Time { return now }
	s.SetAuthorized(true)
	if _, err := s.BeginTask("t"); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.Perform(context.Background(), controlAction{Kind: "key", Key: "win+r"})
	now = now.Add(61 * time.Second)
	if err := s.Confirm(context.Background(), pending.ID, true); !errors.Is(err, errControlExpired) {
		t.Fatalf("expired confirmation: %v", err)
	}
	if _, a := d.counts(); a != 0 {
		t.Fatalf("expired action executed")
	}
	// Esc 后 pending 被清，旧 id 不能再批准。
	pending, _ = s.Perform(context.Background(), controlAction{Kind: "key", Key: "alt+f4"})
	d.pressEsc()
	if err := s.Confirm(context.Background(), pending.ID, true); !errors.Is(err, errControlNoPending) {
		t.Fatalf("confirm after esc: %v", err)
	}
	if _, a := d.counts(); a != 0 {
		t.Fatalf("action executed after esc")
	}
}

func TestControlRevokeWhileActiveStopsImmediately(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	s.SetAuthorized(true)
	if _, err := s.BeginTask("t"); err != nil {
		t.Fatal(err)
	}
	snap := s.SetAuthorized(false)
	if snap.Authorized || snap.Phase != controlOff {
		t.Fatalf("revoke: %+v", snap)
	}
	if _, err := s.Perform(context.Background(), controlAction{Kind: "click", X: 1, Y: 1}); !errors.Is(err, errControlNotAuthorized) {
		t.Fatalf("perform after revoke: %v", err)
	}
	d.mu.Lock()
	stops := d.escStops
	d.mu.Unlock()
	if stops != 1 {
		t.Fatalf("esc watcher must be stopped on revoke, stops=%d", stops)
	}
}

func TestControlUnavailableDriverRefusesBegin(t *testing.T) {
	s := newControlService(unavailableControlDriver{reason: "test"})
	s.SetAuthorized(true)
	if _, err := s.BeginTask("t"); !errors.Is(err, errControlDriverDown) {
		t.Fatalf("begin with down driver: %v", err)
	}
	if snap := s.Snapshot(); snap.Phase != controlStandby || snap.DriverAvailable {
		t.Fatalf("must stay standby and report driver down: %+v", snap)
	}
}

func TestControlClassifyAndValidate(t *testing.T) {
	for _, a := range []controlAction{
		{Kind: "key", Key: "Alt + F4"},
		{Kind: "type", Text: "rm -rf /tmp/x"},
		{Kind: "type", Text: "powershell -enc AAAA"},
	} {
		if bad, _ := classifyDangerous(a); !bad {
			t.Fatalf("must be dangerous: %+v", a)
		}
	}
	for _, a := range []controlAction{
		{Kind: "key", Key: "ctrl+s"},
		{Kind: "type", Text: "今天天气不错"},
		{Kind: "click", X: 5, Y: 5, Button: "right"},
	} {
		if bad, why := classifyDangerous(a); bad {
			t.Fatalf("must be normal: %+v (%s)", a, why)
		}
	}
	if err := validateControlAction(controlAction{Kind: "click", X: -1}); err == nil {
		t.Fatal("negative coordinates accepted")
	}
	if err := validateControlAction(controlAction{Kind: "shell"}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestControlMiddlewareFlow(t *testing.T) {
	d := &fakeControlDriver{}
	s := newControlService(d)
	h := s.middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "next", http.StatusTeapot)
	}))
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/migration/computer-control", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(`{"action":"state"}`); !strings.Contains(rec.Body.String(), `"phase":"off"`) {
		t.Fatalf("state: %s", rec.Body.String())
	}
	post(`{"action":"authorize","enabled":true}`)
	if rec := post(`{"action":"capture"}`); !strings.Contains(rec.Body.String(), "zero capture") {
		t.Fatalf("standby capture via HTTP must be refused: %s", rec.Body.String())
	}
	post(`{"action":"begin","task_id":"t1"}`)
	rec := post(`{"action":"perform","perform":{"kind":"key","key":"alt+f4"}}`)
	if !strings.Contains(rec.Body.String(), `"needs_confirmation":true`) {
		t.Fatalf("dangerous via HTTP: %s", rec.Body.String())
	}
	if _, a := d.counts(); a != 0 {
		t.Fatal("driver called before HTTP confirmation")
	}
	// 其他路径透传。
	req := httptest.NewRequest(http.MethodGet, "/other", nil)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusTeapot {
		t.Fatalf("passthrough: %d", rec2.Code)
	}
}
