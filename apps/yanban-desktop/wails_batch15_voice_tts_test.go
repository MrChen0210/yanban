package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// batch15TTSMock 本地 mock 腾讯云 TTS 上游：校验 TC3 签名/协议并返回可控音频或错误。
type batch15TTSMock struct {
	mu          sync.Mutex
	requests    int
	texts       []string
	authHeaders []string
	badSig      bool
	failCode    string
	httpStatus  int
}

func batch15TC3Expected(secretID, secretKey, service, host, contentType, payload string, ts int64) string {
	// 独立按腾讯云 API 3.0 文档重算 TC3-HMAC-SHA256 签名（不复用生产函数）。
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	h := sha256.Sum256([]byte(payload))
	canonical := "POST\n/\n\ncontent-type:" + contentType + "\nhost:" + host + "\n\ncontent-type;host\n" + hex.EncodeToString(h[:])
	h2 := sha256.Sum256([]byte(canonical))
	scope := date + "/" + service + "/tc3_request"
	sts := "TC3-HMAC-SHA256\n" + fmt.Sprintf("%d", ts) + "\n" + scope + "\n" + hex.EncodeToString(h2[:])
	hm := func(key []byte, data string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(data))
		return m.Sum(nil)
	}
	kd := hm([]byte("TC3"+secretKey), date)
	ks := hm(kd, service)
	ksign := hm(ks, "tc3_request")
	sig := hex.EncodeToString(hm(ksign, sts))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=content-type;host, Signature=" + sig
}

func (m *batch15TTSMock) handler(t *testing.T, secretID, secretKey string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		m.mu.Lock()
		m.requests++
		seq := m.requests
		m.authHeaders = append(m.authHeaders, r.Header.Get("Authorization"))
		m.mu.Unlock()
		if r.Method != "POST" || r.Header.Get("X-TC-Action") != "TextToVoice" || r.Header.Get("X-TC-Version") != "2019-08-23" {
			t.Errorf("protocol headers wrong: method=%s action=%q version=%q", r.Method, r.Header.Get("X-TC-Action"), r.Header.Get("X-TC-Version"))
		}
		ct := r.Header.Get("Content-Type")
		if ct != "application/json; charset=utf-8" {
			t.Errorf("content-type=%q", ct)
		}
		ts := int64(0)
		_, _ = fmt.Sscanf(r.Header.Get("X-TC-Timestamp"), "%d", &ts)
		expected := batch15TC3Expected(secretID, secretKey, "tts", r.Host, ct, string(raw), ts)
		if !m.badSig && r.Header.Get("Authorization") != expected {
			t.Errorf("TC3 signature mismatch:\n got=%s\nwant=%s", r.Header.Get("Authorization"), expected)
		}
		if r.Header.Get("X-TC-Region") != "ap-guangzhou" {
			t.Errorf("region header=%q", r.Header.Get("X-TC-Region"))
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("request body not json: %v", err)
		}
		text, _ := body["Text"].(string)
		m.mu.Lock()
		m.texts = append(m.texts, text)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if m.httpStatus != 0 && m.httpStatus != 200 {
			w.WriteHeader(m.httpStatus)
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"InternalError","Message":"mock http failure"}}}`))
			return
		}
		if m.failCode != "" {
			_, _ = fmt.Fprintf(w, `{"Response":{"Error":{"Code":%q,"Message":"mock upstream rejected"}}}`, m.failCode)
			return
		}
		audio := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("MP3DATA-%d", seq)))
		_, _ = fmt.Fprintf(w, `{"Response":{"Audio":%q,"RequestId":"req-%d","SessionId":"sess-%d"}}`, audio, seq, seq)
	}
}

func batch15NewTTSService(t *testing.T, srv *httptest.Server) (*voiceService, *time.Time) {
	t.Helper()
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	now := time.Unix(1798340000, 0)
	s.ttsNow = func() time.Time { return now }
	if srv != nil {
		s.ttsEndpoint = srv.URL
		s.ttsHTTPClient = srv.Client()
	}
	return s, &now
}

func TestBatch15TTSConfigDPAPIAndUnconfiguredError(t *testing.T) {
	root := t.TempDir()
	s := newVoiceService(root, &fakeVoiceRunner{})
	now := time.Unix(1798340000, 0)
	s.ttsNow = func() time.Time { return now }
	// 未配置：明确报错 tts_not_configured + 下一步，不调用系统音/不回落大肥鱼。
	_, err := s.StreamSpeech(context.Background(), "tencent", "你好。", nil)
	var ve *voiceStateError
	if !errors.As(err, &ve) || ve.Code != "tts_not_configured" || ve.NextAction != "configure_tts" || ve.NextStep == "" {
		t.Fatalf("unconfigured tencent should return tts_not_configured: %v", err)
	}
	if _, err := s.ConfigureTencentTTS("AKIDonly", "", "", 0, 0, 0, "", false); err == nil {
		t.Fatalf("half config should be rejected")
	} else if !strings.Contains(err.Error(), "tts_config_invalid") {
		t.Fatalf("half config error code wrong: %v", err)
	}
	secretID := "AKIDbatch15testsecretid1234567890"
	secretKey := "batch15-super-secret-key-abcdef123456"
	st, err := s.ConfigureTencentTTS(secretID, secretKey, "", 101001, 16000, 12345, "mp3", false)
	if err != nil {
		t.Fatalf("configure failed: %v", err)
	}
	if !st.TencentConfigured || st.MonthlyCharLimit != 12345 || st.VoiceType != 101001 || st.Codec != "mp3" || st.Region != "ap-guangzhou" {
		t.Fatalf("status after configure wrong: %+v", st)
	}
	if strings.Contains(mustJSON(st), secretKey) || strings.Contains(mustJSON(st), secretID) {
		t.Fatalf("status leaked secret: %s", mustJSON(st))
	}
	if st.SecretIDMasked != "AKID****7890" {
		t.Fatalf("secret id mask wrong: %q", st.SecretIDMasked)
	}
	// DPAPI 落盘：文件存在且密文中不含明文密钥。
	raw, rerr := os.ReadFile(filepath.Join(root, ttsStateConfigFile))
	if rerr != nil || len(raw) == 0 {
		t.Fatalf("config file missing: %v", rerr)
	}
	if strings.Contains(string(raw), secretKey) || strings.Contains(string(raw), secretID) {
		t.Fatal("TTS config stored plaintext")
	}
	// 重启（新 service 同目录）仍可读取配置；更新参数不传密钥时保留原密钥。
	s2 := newVoiceService(root, &fakeVoiceRunner{})
	now2 := now.Add(time.Minute)
	s2.ttsNow = func() time.Time { return now2 }
	st2, err := s2.ConfigureTencentTTS("", "", "", 101002, 0, 0, "", false)
	if err != nil || !st2.TencentConfigured || st2.VoiceType != 101002 || st2.MonthlyCharLimit != 12345 || st2.SecretIDMasked != "AKID****7890" {
		t.Fatalf("reloaded config wrong: %+v err=%v", st2, err)
	}
	// HTTP 契约：tts_config 读不回显密钥；tts_status 返回真实状态；clear 清除。
	h := s2.middleware(http.NotFoundHandler())
	post := func(body string) map[string]any {
		r := httptest.NewRequest("POST", "/migration/voice", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	get := post(`{"action":"tts_config"}`)
	if get["ok"] != true || strings.Contains(mustJSON(get), secretKey) || strings.Contains(mustJSON(get), secretID) {
		t.Fatalf("tts_config get leaked or failed: %s", mustJSON(get))
	}
	status := post(`{"action":"tts_status"}`)
	tts, _ := status["tts"].(map[string]any)
	if status["ok"] != true || tts == nil || tts["tencent_configured"] != true || tts["monthly_char_limit"] != float64(12345) {
		t.Fatalf("tts_status wrong: %s", mustJSON(status))
	}
	if _, ok := tts["dafeiyu_gpu"]; !ok {
		t.Fatalf("tts_status missing gpu field: %s", mustJSON(status))
	}
	cleared := post(`{"action":"tts_config","clear":true}`)
	if cleared["ok"] != true {
		t.Fatalf("tts_config clear failed: %s", mustJSON(cleared))
	}
	if s2.TTSStatus().TencentConfigured {
		t.Fatal("clear did not remove config")
	}
}

func TestBatch15TencentTTSStreamSignatureSentencesUsageAndQuota(t *testing.T) {
	secretID := "AKIDbatch15mockid1234567890"
	secretKey := "batch15-mock-secret-key-0987654321"
	mock := &batch15TTSMock{}
	srv := httptest.NewTLSServer(mock.handler(t, secretID, secretKey))
	defer srv.Close()
	s, now := batch15NewTTSService(t, srv)
	if _, err := s.ConfigureTencentTTS(secretID, secretKey, "", 101001, 16000, 1000, "mp3", false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// 分句流式：3 句 → 3 次上游请求，Authorization 每次校验通过，chunk 顺序/内容一致。
	var got []ttsChunk
	sum, err := s.StreamSpeech(ctx, "tencent", "第一句。第二句！还有第三句没有句号", func(c ttsChunk) error {
		got = append(got, c)
		return nil
	})
	if err != nil {
		t.Fatalf("stream tencent failed: %v", err)
	}
	if len(got) != 3 || sum.Chunks != 3 || sum.Provider != "tencent" {
		t.Fatalf("chunks wrong: got=%d summary=%+v", len(got), sum)
	}
	wantTexts := []string{"第一句。", "第二句！", "还有第三句没有句号"}
	for i, c := range got {
		if c.Index != i || c.Text != wantTexts[i] || c.Codec != "mp3" || c.Bytes == 0 {
			t.Fatalf("chunk %d wrong: %+v", i, c)
		}
		dec, derr := base64.StdEncoding.DecodeString(c.AudioBase64)
		if derr != nil || string(dec) != fmt.Sprintf("MP3DATA-%d", i+1) {
			t.Fatalf("chunk %d audio mismatch: %q err=%v", i, dec, derr)
		}
	}
	if mock.requests != 3 {
		t.Fatalf("upstream requests=%d want 3", mock.requests)
	}
	if strings.Join(mock.texts, "|") != strings.Join(wantTexts, "|") {
		t.Fatalf("upstream sentence order wrong: %v", mock.texts)
	}
	combined, _ := base64.StdEncoding.DecodeString(sum.AudioBase64)
	if string(combined) != "MP3DATA-1MP3DATA-2MP3DATA-3" {
		t.Fatalf("combined audio wrong: %q", combined)
	}
	// 账本：只按实际成功分句字数记账，持久化到磁盘；重启后仍可读。
	wantChars := len([]rune("第一句。第二句！还有第三句没有句号"))
	if sum.Usage == nil || sum.Usage.MonthChars != wantChars || sum.Usage.MonthRequests != 3 {
		t.Fatalf("usage summary wrong: %+v", sum.Usage)
	}
	rawUsage, _ := os.ReadFile(filepath.Join(s.root, ttsStateUsageFile))
	if !strings.Contains(string(rawUsage), `"month_requests":3`) {
		t.Fatalf("usage ledger not persisted: %s", rawUsage)
	}
	sReload := newVoiceService(s.root, &fakeVoiceRunner{})
	// 重载服务必须沿用测试时钟，否则跨月运行会按真实月份读不到当月账本。
	sReload.ttsNow = func() time.Time { return *now }
	if u := sReload.TTSStatus().Usage; u.MonthChars != wantChars || u.MonthRequests != 3 {
		t.Fatalf("reloaded usage wrong: %+v", u)
	}

	// HTTP tts_stream：NDJSON（chunk×3 + done），used 记账继续累加。
	h := s.middleware(http.NotFoundHandler())
	r := httptest.NewRequest("POST", "/migration/voice", strings.NewReader(`{"action":"tts_stream","provider":"tencent","text":"甲。乙。丙。"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("tts_stream http wrong: code=%d ct=%q body=%s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	sc := bufio.NewScanner(strings.NewReader(w.Body.String()))
	types := []string{}
	chunkCount := 0
	for sc.Scan() {
		var ev map[string]any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("bad ndjson line: %v %q", err, sc.Text())
		}
		typ, _ := ev["type"].(string)
		types = append(types, typ)
		if typ == "chunk" {
			chunkCount++
			if ev["audio_base64"] == nil || ev["index"] == nil {
				t.Fatalf("chunk event missing fields: %v", ev)
			}
		}
		if typ == "done" {
			if ev["chunks"] != float64(3) || ev["audio_ms"] != nil {
				// mp3 不编造 audio_ms
				if ev["audio_ms"] != nil {
					t.Fatalf("mp3 done must not fabricate audio_ms: %v", ev)
				}
			}
		}
	}
	if strings.Join(types, ",") != "chunk,chunk,chunk,done" || chunkCount != 3 {
		t.Fatalf("ndjson events wrong: %v", types)
	}
	// HTTP tts_synthesize：JSON 汇总 + chunks。
	r = httptest.NewRequest("POST", "/migration/voice", strings.NewReader(`{"action":"tts_synthesize","provider":"tencent","text":"你好。世界。"}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var syn map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &syn)
	if syn["ok"] != true || syn["chunk_count"] != float64(2) || fmt.Sprint(syn["audio_base64"]) == "" || len(syn["chunks"].([]any)) != 2 {
		t.Fatalf("tts_synthesize wrong: %s", w.Body.String())
	}

	// 额度用尽：本地预检直接拒绝，不调用上游、不记账、不静默扣费。
	if _, err := s.ConfigureTencentTTS("", "", "", 0, 0, 12, "", false); err != nil {
		t.Fatal(err)
	}
	beforeRequests := mock.requests
	beforeUsage := s.TTSStatus().Usage
	_, err = s.StreamSpeech(ctx, "tencent", "一二三四五六七八。", nil) // 9 字，当前已用远超 12
	var qe *voiceStateError
	if !errors.As(err, &qe) || qe.Code != "tts_quota_exhausted" || qe.NextAction == "" || !strings.Contains(qe.NextStep, "未调用腾讯云") {
		t.Fatalf("quota exhausted should reject before upstream: %v", err)
	}
	if mock.requests != beforeRequests {
		t.Fatalf("quota exhausted must not call upstream: before=%d after=%d", beforeRequests, mock.requests)
	}
	if after := s.TTSStatus().Usage; after.MonthChars != beforeUsage.MonthChars || after.MonthRequests != beforeUsage.MonthRequests {
		t.Fatalf("quota exhausted must not change usage: before=%+v after=%+v", beforeUsage, after)
	}
	// 清空账本重新验证：limit=8，首句 6 字成功，第二句因 6+4>8 拒绝且只记账首句。
	_ = os.Remove(filepath.Join(s.root, ttsStateUsageFile))
	if _, err := s.ConfigureTencentTTS("", "", "", 0, 0, 8, "", false); err != nil {
		t.Fatal(err)
	}
	req0 := mock.requests
	if _, err := s.StreamSpeech(ctx, "tencent", "一二三四五。", nil); err != nil {
		t.Fatalf("first under quota should succeed: %v", err)
	}
	if mock.requests != req0+1 {
		t.Fatalf("first synthesis requests=%d want %d", mock.requests, req0+1)
	}
	if u := s.TTSStatus().Usage; u.MonthChars != 6 || u.MonthRequests != 1 {
		t.Fatalf("usage after first wrong: %+v", u)
	}
	_, err = s.StreamSpeech(ctx, "tencent", "六七八九。", nil)
	if !errors.As(err, &qe) || qe.Code != "tts_quota_exhausted" {
		t.Fatalf("second over quota should reject: %v", err)
	}
	if mock.requests != req0+1 {
		t.Fatal("over-quota second call must not reach upstream")
	}

	// 上游错误：映射 tts_upstream_error，错误脱敏（不出现 SecretKey），失败计入 failures 不扣字数。
	mock.failCode = "AuthFailure.SignatureFailure"
	mock.badSig = true
	if _, err := s.ConfigureTencentTTS("", "", "", 0, 0, 100000, "", false); err != nil {
		t.Fatal(err)
	}
	usageBefore := s.TTSStatus().Usage
	_, err = s.StreamSpeech(ctx, "tencent", "失败句。", nil)
	if !errors.As(err, &qe) || qe.Code != "tts_upstream_error" || !strings.Contains(qe.NextStep, "AuthFailure.SignatureFailure") {
		t.Fatalf("upstream error not mapped: %v", err)
	}
	if strings.Contains(err.Error(), secretKey) || strings.Contains(qe.NextStep, secretKey) {
		t.Fatal("upstream error leaked secret key")
	}
	usageAfter := s.TTSStatus().Usage
	if usageAfter.MonthFailures != usageBefore.MonthFailures+1 || usageAfter.MonthChars != usageBefore.MonthChars || usageAfter.MonthRequests != usageBefore.MonthRequests {
		t.Fatalf("failed usage accounting wrong: before=%+v after=%+v", usageBefore, usageAfter)
	}
	mock.failCode = ""
	mock.badSig = false
	// 上游 HTTP 500 同样明确报错。
	mock.httpStatus = 500
	_, err = s.StreamSpeech(ctx, "tencent", "再失败。", nil)
	if !errors.As(err, &qe) || qe.Code != "tts_upstream_error" || !strings.Contains(qe.NextStep, "HTTP 500") {
		t.Fatalf("http 500 not mapped: %v", err)
	}
	mock.httpStatus = 0
	// 取消：已取消 context 不再发上游请求，返回 tts_canceled。
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	reqBeforeCancel := mock.requests
	_, err = s.StreamSpeech(cctx, "tencent", "取消。", nil)
	if !errors.As(err, &qe) || qe.Code != "tts_canceled" {
		t.Fatalf("canceled should map tts_canceled: %v", err)
	}
	if mock.requests != reqBeforeCancel {
		t.Fatal("canceled stream must not issue upstream request")
	}
	_ = now
	// 错误注入 HTTP tts_stream：返回 error 事件（非 200 假成功，也不能出现 done）。
	mock.failCode = "InternalError"
	r = httptest.NewRequest("POST", "/migration/voice", strings.NewReader(`{"action":"tts_stream","provider":"tencent","text":"错误。"}`))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	bodyStr := w.Body.String()
	if !strings.Contains(bodyStr, `"type":"error"`) || !strings.Contains(bodyStr, `"tts_upstream_error"`) {
		t.Fatalf("error stream should emit error event: %s", bodyStr)
	}
	if strings.Contains(bodyStr, `"type":"done"`) {
		t.Fatalf("error stream must not contain done: %s", bodyStr)
	}
	mock.failCode = ""
}

func TestBatch15SplitTTSSentencesBoundaries(t *testing.T) {
	// 中英标点、换行、软标点回退、硬切上限、空白/纯标点丢弃。
	got := splitTTSSentences("你好。Hello! 世界？\n第二行；结束", 80)
	want := []string{"你好。", "Hello!", "世界？", "第二行；", "结束"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("split punctuation mismatch: %#v", got)
	}
	long := strings.Repeat("甲", 30) + "，" + strings.Repeat("乙", 30) + "，" + strings.Repeat("丙", 40) + "。"
	parts := splitTTSSentences(long, 40)
	if len(parts) < 3 {
		t.Fatalf("long sentence not split enough: %#v", parts)
	}
	for i, p := range parts {
		if len([]rune(p)) > 41 {
			t.Fatalf("part %d too long (%d runes): %q", i, len([]rune(p)), p)
		}
		if strings.TrimSpace(p) == "" {
			t.Fatalf("empty part generated")
		}
	}
	if joined := strings.Join(parts, ""); joined != long {
		t.Fatalf("split lost characters:\n got=%q\nwant=%q", joined, long)
	}
	hard := strings.Repeat("字", 105) + "。"
	hp := splitTTSSentences(hard, 40)
	for _, p := range hp {
		if len([]rune(p)) > 41 {
			t.Fatalf("hard split exceeds max+punctuation: %d", len([]rune(p)))
		}
	}
	if strings.Join(hp, "") != hard {
		t.Fatalf("hard split lost characters: got=%q want=%q", strings.Join(hp, ""), hard)
	}
	if len(splitTTSSentences("  。！？\n ", 40)) != 0 {
		t.Fatal("punctuation-only text should produce no sentence")
	}
}

type batch15SlowVoiceRunner struct {
	delay time.Duration
	mu    sync.Mutex
	calls int
}

func (r *batch15SlowVoiceRunner) Speak(_ context.Context, _, _, out string) error {
	time.Sleep(r.delay)
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return os.WriteFile(out, minimalWAVBytes(), 0o644)
}
func (r *batch15SlowVoiceRunner) Sing(_ context.Context, _, _, out string, _ int) error {
	return os.WriteFile(out, minimalWAVBytes(), 0o644)
}

func TestBatch15DafeiyuUnifiedStreamSpeedAndNoFallback(t *testing.T) {
	root := t.TempDir()
	runner := &batch15SlowVoiceRunner{delay: 150 * time.Millisecond} // 每句 0.1s 音频耗 150ms → 比实时慢
	s := newVoiceService(root, runner)
	s.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	if err := os.WriteFile(filepath.Join(root, "model.bin"), bytes.Repeat([]byte{1}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	if !s.Status().Speaking.Ready {
		t.Fatalf("fixture speaking should be ready: %+v", s.Status().Speaking)
	}
	var chunks []ttsChunk
	sum, err := s.StreamSpeech(context.Background(), "dafeiyu", "第一句。第二句。", func(c ttsChunk) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("dafeiyu stream failed: %v", err)
	}
	if len(chunks) != 2 || sum.Chunks != 2 || sum.Provider != "dafeiyu" || sum.Codec != "wav" {
		t.Fatalf("dafeiyu chunks wrong: %d %+v", len(chunks), sum)
	}
	if sum.GPU == nil {
		t.Fatal("dafeiyu summary missing gpu info")
	}
	if sum.GPU.Available && sum.GPU.Name == "" {
		t.Fatalf("gpu available without name: %+v", sum.GPU)
	}
	if !sum.GPU.Available && sum.GPU.Reason == "" {
		t.Fatalf("gpu unavailable without reason: %+v", sum.GPU)
	}
	for i, c := range chunks {
		raw, _ := base64.StdEncoding.DecodeString(c.AudioBase64)
		if len(raw) == 0 || string(raw[:4]) != "RIFF" {
			t.Fatalf("chunk %d not wav: %v", i, len(raw))
		}
		if c.AudioMS <= 0 || c.ElapsedMS < 100 || c.Realtime == nil || *c.Realtime {
			t.Fatalf("slow local inference must not be reported as realtime: %+v", c)
		}
	}
	if sum.Realtime == nil || *sum.Realtime || sum.RealtimeFactor <= 1.0 {
		t.Fatalf("summary should truthfully report slower than realtime: %+v", sum)
	}
	if sum.Note == "" {
		t.Fatalf("multi-chunk summary should explain no merged audio: %+v", sum)
	}
	if sum.AudioBase64 != "" {
		t.Fatal("multi-sentence dafeiyu must not fake merged audio")
	}
	t.Logf("dafeiyu measured speed: elapsed_ms=%d audio_ms=%d realtime_factor=%.2f gpu=%+v", sum.ElapsedMS, sum.AudioMS, sum.RealtimeFactor, sum.GPU)
	// 统一 HTTP 接口：tts_stream provider=dafeiyu NDJSON；tts_synthesize 单句带音频。
	h := s.middleware(http.NotFoundHandler())
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/migration/voice", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := post(`{"action":"tts_stream","provider":"dafeiyu","text":"你好。"}`)
	if !strings.Contains(w.Body.String(), `"type":"chunk"`) || !strings.Contains(w.Body.String(), `"type":"done"`) {
		t.Fatalf("dafeiyu tts_stream wrong: %s", w.Body.String())
	}
	w = post(`{"action":"tts_synthesize","provider":"dafeiyu","text":"单句测试。"}`)
	var syn map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &syn)
	if syn["ok"] != true || fmt.Sprint(syn["audio_base64"]) == "" || syn["chunk_count"] != float64(1) {
		t.Fatalf("single dafeiyu synthesize should return audio: %s", w.Body.String())
	}
	// 未就绪的大肥鱼包：明确报错不生成假音频；也不偷偷换成腾讯云或系统音。
	empty := newVoiceService(t.TempDir(), &batch15SlowVoiceRunner{})
	empty.speakingSpecs = []voiceFileSpec{{Rel: "model.bin", MinBytes: 8}}
	_, err = empty.StreamSpeech(context.Background(), "dafeiyu", "你好。", nil)
	if err == nil || !errors.Is(err, errVoiceNotReady) {
		t.Fatalf("not-ready dafeiyu should fail with voice not ready: %v", err)
	}
	// 未指定 provider 默认 tencent；未配置时明确 tts_not_configured，不自动回落大肥鱼。
	_, err = s.StreamSpeech(context.Background(), "", "你好。", nil)
	var ve *voiceStateError
	if !errors.As(err, &ve) || ve.Code != "tts_not_configured" {
		t.Fatalf("default provider should be tencent and fail not_configured: %v", err)
	}
	// 记入本地账本（local_*），重启可见。
	sReload := newVoiceService(root, runner)
	if got := sReload.TTSStatus().Usage; got.LocalMonthRequests == 0 || got.LocalMonthChars == 0 {
		t.Fatalf("local usage not recorded: %+v", got)
	}
}
