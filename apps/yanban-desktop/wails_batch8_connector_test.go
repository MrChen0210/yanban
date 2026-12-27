package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBatch8ConnectorTimeoutRetryCircuitTruncateRedaction(t *testing.T) {
	dir := t.TempDir()

	// 1) 单次调用硬超时：上游阻塞超过上限必须被 context 取消并返回 timeout。
	slowSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(3 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	slow := &connectorStore{path: filepath.Join(dir, "slow.json"), getenv: func(string) string { return "" }, httpClient: slowSrv.Client(), githubAPIBase: slowSrv.URL, callTimeout: 120 * time.Millisecond, maxRetriesSet: true, maxRetries: 2, retryBackoff: 10 * time.Millisecond}
	if w := connectorCall(t, slow, `{"action":"configure","id":"github","values":{"token":"ghp_slow_secret_token"}}`); w.Code != 200 {
		t.Fatalf("configure slow: %d %s", w.Code, w.Body)
	}
	enableFixtureConnector(t, slow, "github")
	start := time.Now()
	resp, _ := slow.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if resp["status"] != "failed" || resp["reason"] != "timeout" || resp["error_code"] != "timeout" || resp["executed"] != false {
		t.Fatalf("timeout response wrong: %+v", resp)
	}
	if time.Since(start) > 900*time.Millisecond {
		t.Fatalf("hard timeout not enforced promptly: %s", time.Since(start))
	}
	if resp["attempts"] != 1 {
		t.Fatalf("timeout should not loop retry: attempts=%v", resp["attempts"])
	}

	// 2) 有限重试：幂等只读工具网络/503 重试最多 maxRetries 次，退避有界；成功后熔断关闭。
	var hits int32
	retrySrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"message":"temporary unavailable"}`)
			return
		}
		fmt.Fprint(w, `{"login":"retry-ok"}`)
	}))
	defer retrySrv.Close()
	retryStore := &connectorStore{path: filepath.Join(dir, "retry.json"), getenv: func(string) string { return "" }, httpClient: retrySrv.Client(), githubAPIBase: retrySrv.URL, callTimeout: 5 * time.Second, maxRetriesSet: true, maxRetries: 2, retryBackoff: 5 * time.Millisecond}
	connectorCall(t, retryStore, `{"action":"configure","id":"github","values":{"token":"ghp_retry_secret_token"}}`)
	enableFixtureConnector(t, retryStore, "github")
	resp, _ = retryStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if resp["status"] != "executed" || resp["attempts"] != 3 || atomic.LoadInt32(&hits) != 3 || resp["circuit_state"] != "closed" {
		t.Fatalf("retry success wrong: %+v hits=%d", resp, hits)
	}
	// 重试次数封顶：始终 503 时尝试 1+maxRetries=3 次后停止。
	var failHits int32
	failSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&failHits, 1)
		w.WriteHeader(503)
		fmt.Fprint(w, `{"message":"down"}`)
	}))
	defer failSrv.Close()
	failStore := &connectorStore{path: filepath.Join(dir, "fail.json"), getenv: func(string) string { return "" }, httpClient: failSrv.Client(), githubAPIBase: failSrv.URL, callTimeout: 5 * time.Second, maxRetriesSet: true, maxRetries: 2, retryBackoff: 5 * time.Millisecond, circuitThreshold: 99, circuitOpenFor: time.Minute}
	connectorCall(t, failStore, `{"action":"configure","id":"github","values":{"token":"ghp_fail_secret_token"}}`)
	enableFixtureConnector(t, failStore, "github")
	resp, _ = failStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if resp["status"] != "failed" || resp["attempts"] != 3 || atomic.LoadInt32(&failHits) != 3 {
		t.Fatalf("retry cap wrong: %+v hits=%d", resp, failHits)
	}

	// 3) 非幂等写工具不自动重试：腾讯文档 create_doc 503 只尝试一次。
	var writeHits int32
	writeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&writeHits, 1)
		w.WriteHeader(503)
		fmt.Fprint(w, `{"ret":400009,"msg":"service unavailable"}`)
	}))
	defer writeSrv.Close()
	writeStore := &connectorStore{path: filepath.Join(dir, "write.json"), getenv: func(string) string { return "" }, httpClient: writeSrv.Client(), tencentDocsAPIBase: writeSrv.URL, callTimeout: 5 * time.Second, maxRetriesSet: true, maxRetries: 2, retryBackoff: 5 * time.Millisecond, circuitThreshold: 99}
	connectorCall(t, writeStore, `{"action":"configure","id":"tencent-docs","values":{"app_id":"app-1","open_id":"open-1","access_token":"token-write"}}`)
	enableFixtureConnector(t, writeStore, "tencent-docs")
	resp, _ = writeStore.executeTool(context.Background(), "tencent-docs", "create_doc", json.RawMessage(`{"title":"文档","type":"doc"}`))
	if resp["executed"] != false || resp["attempts"] != 1 || atomic.LoadInt32(&writeHits) != 1 || (resp["status"] != "failed" && resp["status"] != "upstream_busy") {
		t.Fatalf("non-idempotent tool retried unexpectedly: %+v hits=%d", resp, writeHits)
	}

	// 4) 熔断：连续失败达到阈值打开，拒绝时明确 circuit_open 且不打上游；半开探测成功后自动恢复。
	var cbHits int32
	var cbDown int32 = 1
	cbSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&cbHits, 1)
		w.Header().Set("Content-Type", "application/json")
		if atomic.LoadInt32(&cbDown) == 1 {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"message":"circuit down"}`)
			return
		}
		fmt.Fprint(w, `{"login":"recovered"}`)
	}))
	defer cbSrv.Close()
	cbStore := &connectorStore{path: filepath.Join(dir, "cb.json"), getenv: func(string) string { return "" }, httpClient: cbSrv.Client(), githubAPIBase: cbSrv.URL, callTimeout: 2 * time.Second, maxRetriesSet: true, maxRetries: 0, circuitThreshold: 2, circuitOpenFor: 150 * time.Millisecond}
	connectorCall(t, cbStore, `{"action":"configure","id":"github","values":{"token":"ghp_cb_secret_token"}}`)
	enableFixtureConnector(t, cbStore, "github")
	for i := 0; i < 2; i++ {
		r, _ := cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
		if r["status"] != "failed" {
			t.Fatalf("pre-open call %d wrong: %+v", i, r)
		}
	}
	beforeOpenHits := atomic.LoadInt32(&cbHits)
	openResp, _ := cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if openResp["status"] != "circuit_open" || openResp["reason"] != "circuit_open" || openResp["error_code"] != "circuit_open" || openResp["circuit_open"] != true || openResp["executed"] != false || atomic.LoadInt32(&cbHits) != beforeOpenHits {
		t.Fatalf("circuit open wrong: %+v hits=%d/%d", openResp, cbHits, beforeOpenHits)
	}
	if ra, _ := openResp["retry_after_seconds"].(int); ra < 1 {
		t.Fatalf("circuit_open missing retry_after_seconds: %+v", openResp)
	}
	// 超过打开期后自动半开探测：上游已恢复 → 成功并关闭熔断。
	atomic.StoreInt32(&cbDown, 0)
	time.Sleep(180 * time.Millisecond)
	halfResp, _ := cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if halfResp["status"] != "executed" || halfResp["circuit_state"] != "closed" || atomic.LoadInt32(&cbHits) != beforeOpenHits+1 {
		t.Fatalf("half-open probe recovery wrong: %+v hits=%d", halfResp, cbHits)
	}
	// 半开探测失败会重新打开熔断。
	atomic.StoreInt32(&cbDown, 1)
	for i := 0; i < 2; i++ {
		_, _ = cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	}
	time.Sleep(180 * time.Millisecond)
	reopen, _ := cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if reopen["status"] != "failed" {
		t.Fatalf("half-open failing probe should fail: %+v", reopen)
	}
	afterProbeHits := atomic.LoadInt32(&cbHits)
	blocked, _ := cbStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if blocked["status"] != "circuit_open" || atomic.LoadInt32(&cbHits) != afterProbeHits {
		t.Fatalf("failed half-open probe should reopen circuit: %+v hits=%d/%d", blocked, cbHits, afterProbeHits)
	}

	// 5) 响应体大小上限：超限截断并明确 response_truncated 标记。
	bigBody := strings.Repeat("A", 300)
	truncSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"login":"%s"}`, bigBody)
	}))
	defer truncSrv.Close()
	truncStore := &connectorStore{path: filepath.Join(dir, "trunc.json"), getenv: func(string) string { return "" }, httpClient: truncSrv.Client(), githubAPIBase: truncSrv.URL, callTimeout: 2 * time.Second, maxRetriesSet: true, maxRetries: 0, maxResponseBytes: 64}
	connectorCall(t, truncStore, `{"action":"configure","id":"github","values":{"token":"ghp_trunc_secret_token"}}`)
	enableFixtureConnector(t, truncStore, "github")
	truncResp, _ := truncStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if truncResp["status"] != "executed" {
		t.Fatalf("truncated response should still return bounded result: %+v", truncResp)
	}
	resMap, _ := truncResp["result"].(map[string]any)
	if resMap == nil || resMap["response_truncated"] != true {
		t.Fatalf("missing response_truncated marker: %+v", truncResp)
	}
	if dataStr, ok := resMap["data"].(string); ok && len(dataStr) > 64 {
		t.Fatalf("response not bounded to limit: len=%d", len(dataStr))
	}

	// 6) 错误脱敏：上游错误体含 token/手机号/邮箱不得原样出现在响应或错误信息中。
	secret := "ghp_error_secret_9876"
	var gotAuthErr string
	errSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthErr = r.Header.Get("Authorization")
		w.WriteHeader(500)
		fmt.Fprintf(w, `{"message":"upstream failed token=%s phone=13800138000 email=alice@example.com"}`, secret)
	}))
	defer errSrv.Close()
	errStore := &connectorStore{path: filepath.Join(dir, "err.json"), getenv: func(string) string { return "" }, httpClient: errSrv.Client(), githubAPIBase: errSrv.URL, callTimeout: 2 * time.Second, maxRetriesSet: true, maxRetries: 0, circuitThreshold: 99}
	connectorCall(t, errStore, `{"action":"configure","id":"github","values":{"token":"`+secret+`"}}`)
	enableFixtureConnector(t, errStore, "github")
	errResp, _ := errStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	errJSON := mustJSONString(errResp)
	if errResp["status"] != "failed" || gotAuthErr != "Bearer "+secret {
		t.Fatalf("secret error test setup wrong: %+v auth=%q", errResp, gotAuthErr)
	}
	for _, raw := range []string{secret, "13800138000", "alice@example.com"} {
		if strings.Contains(errJSON, raw) {
			t.Fatalf("error response leaked %q: %s", raw, errJSON)
		}
	}
}
