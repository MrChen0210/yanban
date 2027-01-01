package main

// BATCH8: 连接器运行时健壮性。
//   - 单次调用硬超时（默认 15s，可注入测试缩短）：context.WithTimeout 真取消上游请求；
//   - 有限重试：仅对只读/幂等工具的网络错误、超时、408/5xx 重试，最多 maxRetries 次（默认 2），
//     退避有界且尊重 context；429/4xx/写操作（发邮件/创建文档/导出）绝不自动重试；
//   - 熔断：同一连接器连续失败达到阈值（默认 3）短时打开（默认 30s），期间明确返回
//     circuit_open + retry_after_seconds，不调用上游；打开期过后的首次请求半开探测，成功恢复、失败重新打开；
//   - 响应体大小上限（默认 2MB）：超限截断并标 response_truncated=true，不静默伪装完整；
//   - 错误信息与日志经统一密钥/隐私脱敏后输出，不出现明文 token/key/手机号/邮箱/身份证。

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	connectorDefaultCallTimeout     = 15 * time.Second
	connectorDefaultMaxRetries      = 2
	connectorDefaultRetryBackoff    = 200 * time.Millisecond
	connectorDefaultCircuitFailures = 3
	connectorDefaultCircuitOpenFor  = 30 * time.Second
	connectorDefaultResponseLimit   = int64(2 << 20)
)

type connectorCircuitState struct {
	ConsecutiveFailures int       `json:"consecutive_failures"`
	OpenUntil           time.Time `json:"open_until"`
	HalfOpen            bool      `json:"half_open"`
	ProbeInFlight       bool      `json:"probe_in_flight"`
	LastError           string    `json:"last_error,omitempty"`
	LastFailureAt       time.Time `json:"last_failure_at,omitempty"`
	OpenedCount         int       `json:"opened_count"`
}

func (s *connectorStore) runtimeClock() time.Time {
	if s.runtimeNow != nil {
		return s.runtimeNow()
	}
	return s.clock()
}

func (s *connectorStore) callTimeoutValue() time.Duration {
	if s.callTimeout > 0 {
		return s.callTimeout
	}
	return connectorDefaultCallTimeout
}

func (s *connectorStore) maxRetriesValue() int {
	if s.maxRetriesSet {
		if s.maxRetries < 0 {
			return 0
		}
		if s.maxRetries > 5 {
			return 5
		}
		return s.maxRetries
	}
	return connectorDefaultMaxRetries
}

func (s *connectorStore) retryBackoffValue() time.Duration {
	if s.retryBackoff > 0 {
		return s.retryBackoff
	}
	return connectorDefaultRetryBackoff
}

func (s *connectorStore) circuitThresholdValue() int {
	if s.circuitThreshold > 0 {
		return s.circuitThreshold
	}
	return connectorDefaultCircuitFailures
}

func (s *connectorStore) circuitOpenForValue() time.Duration {
	if s.circuitOpenFor > 0 {
		return s.circuitOpenFor
	}
	return connectorDefaultCircuitOpenFor
}

func (s *connectorStore) responseLimitValue() int64 {
	if s.maxResponseBytes > 0 {
		return s.maxResponseBytes
	}
	return connectorDefaultResponseLimit
}

func (s *connectorStore) runtimeSleep(ctx context.Context, d time.Duration) error {
	if s.sleepFn != nil {
		return s.sleepFn(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// connectorCircuitAllow decides whether a connector call may proceed; circuit_open
// errors are represented as connectorToolFailure so executeTool returns a
// structured truthful response without touching the upstream.
func (s *connectorStore) connectorCircuitAllow(id string) error {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.circuits == nil {
		s.circuits = map[string]*connectorCircuitState{}
	}
	st := s.circuits[id]
	if st == nil {
		return nil
	}
	now := s.runtimeClock()
	if !st.OpenUntil.IsZero() && now.Before(st.OpenUntil) {
		wait := int(st.OpenUntil.Sub(now).Seconds() + 0.999)
		if wait < 1 {
			wait = 1
		}
		return &connectorToolFailure{
			Reason: "circuit_open",
			Message: fmt.Sprintf("连接器 %s 处于熔断状态（连续失败 %d 次），暂不调用上游；请等待 %d 秒后重试",
				id, st.ConsecutiveFailures, wait),
			Next:              "等待 retry_after_seconds 后自动半开探测；若持续失败请检查上游状态与凭据",
			RateLimited:       false,
			CircuitOpen:       true,
			RetryAfterSeconds: wait,
		}
	}
	if !st.OpenUntil.IsZero() && !now.Before(st.OpenUntil) {
		if st.ProbeInFlight {
			return &connectorToolFailure{
				Reason: "circuit_open", Message: "连接器熔断半开探测进行中，暂不并发调用",
				Next: "等待半开探测结束后重试", CircuitOpen: true, RetryAfterSeconds: 1,
			}
		}
		st.HalfOpen = true
		st.ProbeInFlight = true
		st.OpenUntil = time.Time{}
	}
	return nil
}

func (s *connectorStore) connectorCircuitSuccess(id string) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.circuits != nil {
		if _, ok := s.circuits[id]; ok {
			delete(s.circuits, id)
		}
	}
}

func (s *connectorStore) connectorCircuitFailure(id string, retryable bool, err error) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.circuits[id]
	if !retryable {
		// 4xx/参数类错误说明上游可达，不纳入熔断失败计数；若是半开探测则结束探测并关闭熔断。
		if st != nil && (st.HalfOpen || st.ProbeInFlight) {
			delete(s.circuits, id)
		}
		return
	}
	if s.circuits == nil {
		s.circuits = map[string]*connectorCircuitState{}
	}
	if st == nil {
		st = &connectorCircuitState{}
		s.circuits[id] = st
	}
	now := s.runtimeClock()
	st.ConsecutiveFailures++
	st.LastFailureAt = now
	if err != nil {
		st.LastError = privacySanitizeMessage(err.Error())
	}
	halfProbe := st.HalfOpen || st.ProbeInFlight
	st.HalfOpen, st.ProbeInFlight = false, false
	if halfProbe || st.ConsecutiveFailures >= s.circuitThresholdValue() {
		st.OpenUntil = now.Add(s.circuitOpenForValue())
		st.OpenedCount++
	}
}

func (s *connectorStore) connectorCircuitView(id string) map[string]any {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	st := s.circuits[id]
	now := s.runtimeClock()
	if st == nil {
		return map[string]any{"state": "closed", "consecutive_failures": 0}
	}
	if !st.OpenUntil.IsZero() && now.Before(st.OpenUntil) {
		return map[string]any{
			"state": "open", "consecutive_failures": st.ConsecutiveFailures,
			"retry_after_seconds": int(st.OpenUntil.Sub(now).Seconds() + 0.999),
			"opened_count":        st.OpenedCount, "last_error": privacyRedactForLog(st.LastError),
		}
	}
	if st.HalfOpen || st.ProbeInFlight {
		return map[string]any{"state": "half_open", "consecutive_failures": st.ConsecutiveFailures, "opened_count": st.OpenedCount}
	}
	return map[string]any{"state": "closed", "consecutive_failures": st.ConsecutiveFailures, "opened_count": st.OpenedCount}
}

// connectorToolIdempotent marks read-only tools eligible for bounded retries.
func connectorToolIdempotent(connectorID, tool string) bool {
	switch connectorID {
	case "github":
		switch tool {
		case "get_user", "list_repos", "get_repo", "list_issues":
			return true
		}
	case "qq-mail":
		return tool == "check_connection" || tool == "list_emails"
	case "tencent-ses":
		return tool == "check_connection" || tool == "list_emails" || tool == "read_email"
	case "tencent-cloudbase":
		return tool == "describe_env" || tool == "describe_environments"
	case "tencent-docs":
		switch tool {
		case "list_docs", "list", "get_doc_content", "read_doc", "get_document", "get_file_metadata", "file_metadata", "metadata", "export_progress":
			return true
		}
	}
	return false
}

func connectorFailureStatus(tf *connectorToolFailure) (int, bool) {
	if tf.HTTPStatus == 408 || tf.HTTPStatus == 425 || tf.HTTPStatus == 429 ||
		(tf.HTTPStatus >= 500 && tf.HTTPStatus <= 599) {
		return tf.HTTPStatus, true
	}
	switch tf.Reason {
	case "network_error", "upstream_busy", "tencent_docs_upstream_busy", "timeout":
		return tf.HTTPStatus, true
	}
	return tf.HTTPStatus, false
}

func connectorErrRetryable(err error) bool {
	if err == nil {
		return false
	}
	var tf *connectorToolFailure
	if errors.As(err, &tf) {
		_, ok := connectorFailureStatus(tf)
		return ok
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	// 未知 transport/TLS 错误按可重试网络错误处理。
	return true
}

// connectorReadLimited reads at most max bytes and reports
// response_truncated when the body exceeded the cap.
func connectorReadLimited(r io.Reader, max int64) ([]byte, bool, error) {
	if max <= 0 {
		max = connectorDefaultResponseLimit
	}
	data, e := io.ReadAll(io.LimitReader(r, max+1))
	if e != nil {
		return nil, false, e
	}
	if int64(len(data)) > max {
		return data[:max], true, nil
	}
	return data, false, nil
}

// invokeWithRuntime wraps a single connector tool invocation with timeout,
// bounded idempotent retries, circuit breaker and runtime metadata.
func (s *connectorStore) invokeWithRuntime(ctx context.Context, id, tool string, fn func(context.Context) (any, error)) (any, error, map[string]any) {
	meta := map[string]any{}
	if e := s.connectorCircuitAllow(id); e != nil {
		return nil, e, meta
	}
	timeout := s.callTimeoutValue()
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	maxAttempts := 1
	if connectorToolIdempotent(id, tool) {
		maxAttempts += s.maxRetriesValue()
	}
	var lastErr error
	attempts := 0
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if callCtx.Err() != nil {
			lastErr = callCtx.Err()
			break
		}
		attempts++
		res, e := fn(callCtx)
		if e == nil {
			s.connectorCircuitSuccess(id)
			meta["attempts"] = attempts
			meta["circuit_state"] = "closed"
			return res, nil, meta
		}
		lastErr = e
		// 若是因为我们设置的硬超时到期，归一为明确 timeout 错误，不继续重试。
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			lastErr = connectorToolFail("timeout",
				fmt.Sprintf("连接器单次调用超过超时上限（%s），已取消上游请求", timeout.Round(time.Millisecond)),
				"检查网络/上游状态后稍后重试，或缩短查询范围")
			break
		}
		if errors.Is(callCtx.Err(), context.Canceled) {
			lastErr = connectorToolFail("cancelled", "连接器调用已取消", "如需结果请重新发起调用")
			break
		}
		if !connectorToolIdempotent(id, tool) || !connectorErrRetryable(e) {
			break
		}
		var tf *connectorToolFailure
		if errors.As(e, &tf) && tf.RateLimited {
			// 429/限流不自动重试：交给上层按 retry_after_seconds 由用户决定。
			break
		}
		if attempt+1 >= maxAttempts {
			break
		}
		backoff := s.retryBackoffValue() * time.Duration(attempt+1)
		maxBackoff := 2 * time.Second
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		if sleepErr := s.runtimeSleep(callCtx, backoff); sleepErr != nil {
			if errors.Is(sleepErr, context.DeadlineExceeded) {
				lastErr = connectorToolFail("timeout",
					fmt.Sprintf("连接器单次调用超过超时上限（%s），已取消上游请求", timeout.Round(time.Millisecond)),
					"检查网络/上游状态后稍后重试")
			} else {
				lastErr = connectorToolFail("cancelled", "连接器调用已取消", "如需结果请重新发起调用")
			}
			break
		}
	}
	meta["attempts"] = attempts
	retryable := connectorErrRetryable(lastErr)
	var tf *connectorToolFailure
	if errors.As(lastErr, &tf) {
		meta["error_code"] = tf.Reason
	} else if retryable {
		meta["error_code"] = "network_error"
	}
	s.connectorCircuitFailure(id, retryable, lastErr)
	meta["circuit_state"] = s.connectorCircuitView(id)["state"]
	return nil, lastErr, meta
}

// newConnectorTLSClientForTest is a tiny helper used by tests; production
// connectors use their existing HTTP clients (which now flow through invokeWithRuntime).
func newConnectorTLSClientForTest(tlsCfg *tls.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
}

func connectorFailureHasReason(err error, reason string) bool {
	var tf *connectorToolFailure
	return errors.As(err, &tf) && tf.Reason == reason
}

var _ = strings.TrimSpace
