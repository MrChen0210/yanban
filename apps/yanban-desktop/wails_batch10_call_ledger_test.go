package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type batch10LedgerModel struct {
	replyText string
	inTok     int64
	outTok    int64
	source    string
	err       error
}

func (m *batch10LedgerModel) reply(context.Context, []chatMessage) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.replyText, nil
}

func (m *batch10LedgerModel) usageDetailed() (int64, int64, string) {
	return m.inTok, m.outTok, m.source
}

func batch10LedgerEntries(t *testing.T, dir string, f callLedgerFilter) []callLedgerEntry {
	t.Helper()
	out, err := queryCallLedger(dir, f)
	if err != nil {
		t.Fatalf("queryCallLedger: %v", err)
	}
	raw, _ := json.Marshal(out["entries"])
	var entries []callLedgerEntry
	if json.Unmarshal(raw, &entries) != nil {
		t.Fatalf("decode ledger entries: %s", raw)
	}
	return entries
}

func TestBatch10CallLedgerConnectorModelAndRotation(t *testing.T) {
	// 1) 连接器成功调用：账本一一对应，不写 token/响应体。
	eco, _, cs, _, _, dir := newTestEcosystem(t)
	const connSecret = "ghp_ledger_secret_token_ABC123"
	okSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"login":"ok-user","secret_echo":"`+connSecret+`"}`)
	}))
	defer okSrv.Close()
	cs.httpClient = okSrv.Client()
	cs.githubAPIBase = okSrv.URL
	if w := connectorCall(t, cs, `{"action":"configure","id":"github","values":{"token":"`+connSecret+`"}}`); w.Code != 200 {
		t.Fatalf("configure github: %d %s", w.Code, w.Body)
	}
	enableFixtureConnector(t, cs, "github")
	resp, err := cs.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{"phone":"13800138000"}`))
	if err != nil || resp["status"] != "executed" {
		t.Fatalf("connector success call failed: resp=%+v err=%v", resp, err)
	}
	entries := batch10LedgerEntries(t, dir, callLedgerFilter{Kind: "connector"})
	if len(entries) != 1 {
		t.Fatalf("connector success ledger count wrong: %+v", entries)
	}
	e := entries[0]
	if e.ID == "" || e.Kind != "connector" || e.Provider != "github" || e.ConnectorID != "github" || e.Tool != "get_user" ||
		e.Status != "success" || e.FinalResult != "success" || !e.Success || e.ErrorCode != "" ||
		e.Attempts != 1 || e.Retries != 0 || !e.UpstreamCalled || e.StartedAtMS <= 0 || e.FinishedAtMS < e.StartedAtMS || e.DurationMS < 0 ||
		e.InputTokens != 0 || e.OutputTokens != 0 || e.UsageSource != "unknown" {
		t.Fatalf("connector success ledger entry wrong: %+v", e)
	}
	rawLedger, _ := os.ReadFile(callLedgerPath(dir))
	if !json.Valid(rawLedger) || strings.Contains(string(rawLedger), connSecret) || strings.Contains(string(rawLedger), "ok-user") ||
		strings.Contains(string(rawLedger), "13800138000") || strings.Contains(string(rawLedger), "secret_echo") {
		t.Fatalf("ledger must not contain secrets/args/response body: %s", rawLedger)
	}
	// 生态 action call_ledger 返回同样真实数据。
	act := mustEcoAction(t, eco, "call_ledger", `{"kind":"connector","provider":"github","limit":10}`)
	rawAct, _ := json.Marshal(act)
	var actOut struct {
		OK      bool              `json:"ok"`
		Entries []callLedgerEntry `json:"entries"`
		Count   int               `json:"count"`
		Total   int               `json:"total"`
		Max     int               `json:"max_entries"`
	}
	if json.Unmarshal(rawAct, &actOut) != nil || !actOut.OK || actOut.Count != 1 || actOut.Total != 1 || actOut.Max != callLedgerMaxEntries ||
		len(actOut.Entries) != 1 || actOut.Entries[0].ID != e.ID {
		t.Fatalf("call_ledger action response wrong: %s", rawAct)
	}

	// 2) 连接器失败重试：上游 503 重试 1 次（2 次尝试），账本 attempts/retries/error_code 与实际调用一致，错误脱敏。
	dirRetry := t.TempDir()
	var failHits int32
	const retrySecret = "ghp_retry_secret_token_XYZ789"
	failSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&failHits, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, `{"message":"upstream down `+retrySecret+`"}`)
	}))
	defer failSrv.Close()
	retryStore := &connectorStore{
		path: filepath.Join(dirRetry, "connectors-state.json"), getenv: func(string) string { return "" },
		httpClient: failSrv.Client(), githubAPIBase: failSrv.URL, callTimeout: 5 * time.Second,
		maxRetriesSet: true, maxRetries: 1, retryBackoff: 5 * time.Millisecond, circuitThreshold: 99, circuitOpenFor: time.Minute,
	}
	if w := connectorCall(t, retryStore, `{"action":"configure","id":"github","values":{"token":"`+retrySecret+`"}}`); w.Code != 200 {
		t.Fatalf("configure retry github: %d %s", w.Code, w.Body)
	}
	enableFixtureConnector(t, retryStore, "github")
	retryResp, _ := retryStore.executeTool(context.Background(), "github", "get_user", json.RawMessage(`{}`))
	if retryResp["status"] != "failed" || retryResp["attempts"] != 2 || atomic.LoadInt32(&failHits) != 2 {
		t.Fatalf("retry connector response wrong: %+v hits=%d", retryResp, failHits)
	}
	retryEntries := batch10LedgerEntries(t, dirRetry, callLedgerFilter{Kind: "connector"})
	if len(retryEntries) != 1 {
		t.Fatalf("retry ledger count wrong: %+v", retryEntries)
	}
	re := retryEntries[0]
	wantCode := fmt.Sprint(retryResp["error_code"])
	if wantCode == "" || wantCode == "<nil>" {
		wantCode = fmt.Sprint(retryResp["reason"])
	}
	if re.Status != "failed" || re.FinalResult != "failed" || re.Success || re.Attempts != 2 || re.Retries != 1 ||
		!re.UpstreamCalled || re.ErrorCode != wantCode || re.Provider != "github" || re.Tool != "get_user" {
		t.Fatalf("retry ledger entry does not match actual call: entry=%+v resp=%+v", re, retryResp)
	}
	rawRetry, _ := os.ReadFile(callLedgerPath(dirRetry))
	if strings.Contains(string(rawRetry), retrySecret) || strings.Contains(string(rawRetry), "Authorization") {
		t.Fatalf("retry ledger leaked secret: %s", rawRetry)
	}

	// 3) 模型调用：真实 provider usage 照实记账；上游未返回 usage 标 unknown、token 为 0 不编造。
	modelDir := t.TempDir()
	chat := newChatStore(filepath.Join(modelDir, "chat.json"))
	chat.usage = &usageStore{path: filepath.Join(modelDir, "usage-events.json")}
	cid := batch7NewConversation(t, chat)
	chat.models["compatible"] = &batch10LedgerModel{replyText: "这是模型回复", inTok: 11, outTok: 7, source: "provider"}
	if _, err := chat.performSend(context.Background(), chatRequest{Action: "send", ID: cid, Model: "compatible", Text: "你好", Task: "task-ledger-13800138000"}); err != nil {
		t.Fatalf("model send with usage failed: %v", err)
	}
	chat.models["compatible"] = &batch10LedgerModel{replyText: "无用量回复", inTok: 0, outTok: 0, source: "unknown"}
	if _, err := chat.performSend(context.Background(), chatRequest{Action: "send", ID: cid, Model: "compatible", Text: "再问一次", Task: "task-no-usage"}); err != nil {
		t.Fatalf("model send without usage failed: %v", err)
	}
	chat.models["compatible"] = &batch10LedgerModel{err: errors.New("boom"), inTok: 0, outTok: 0, source: "unknown"}
	if _, err := chat.performSend(context.Background(), chatRequest{Action: "send", ID: cid, Model: "compatible", Text: "失败调用", Task: "task-fail"}); err == nil {
		t.Fatalf("model failure should return error")
	}
	modelEntries := batch10LedgerEntries(t, modelDir, callLedgerFilter{Kind: "model"})
	if len(modelEntries) != 3 {
		t.Fatalf("model ledger count wrong: %+v", modelEntries)
	}
	var providerEntry, unknownEntry, failEntry *callLedgerEntry
	for i := range modelEntries {
		e := &modelEntries[i]
		switch e.Task {
		case "task-ledger-[手机号_1]", "task-ledger-13800138000":
			providerEntry = e
		case "task-no-usage":
			unknownEntry = e
		case "task-fail":
			failEntry = e
		}
	}
	if providerEntry == nil || providerEntry.Status != "success" || !providerEntry.Success || providerEntry.UsageSource != "provider" ||
		providerEntry.InputTokens != 11 || providerEntry.OutputTokens != 7 || providerEntry.TotalTokens != 18 ||
		providerEntry.Attempts != 1 || providerEntry.Retries != 0 || !providerEntry.UpstreamCalled ||
		providerEntry.Provider != "compatible" || providerEntry.Model != "compatible" || providerEntry.Agent != "chat" {
		t.Fatalf("model provider usage ledger entry wrong: %+v", providerEntry)
	}
	if unknownEntry == nil || unknownEntry.Status != "success" || unknownEntry.UsageSource != "unknown" ||
		unknownEntry.InputTokens != 0 || unknownEntry.OutputTokens != 0 || unknownEntry.TotalTokens != 0 {
		t.Fatalf("model missing usage ledger entry wrong: %+v", unknownEntry)
	}
	if failEntry == nil || failEntry.Status != "failed" || failEntry.FinalResult != "failed" || failEntry.Success ||
		failEntry.ErrorCode != "model_failed" || failEntry.Attempts != 1 || failEntry.UsageSource != "unknown" {
		t.Fatalf("model failed ledger entry wrong: %+v", failEntry)
	}
	rawModelLedger, _ := os.ReadFile(callLedgerPath(modelDir))
	if strings.Contains(string(rawModelLedger), "13800138000") || strings.Contains(string(rawModelLedger), "这是模型回复") {
		t.Fatalf("model ledger leaked raw task/response: %s", rawModelLedger)
	}

	// 4) 账本条数/字节双上限轮转：只保留最新，文件大小受字节上限约束。
	rotDir := t.TempDir()
	for i := 0; i < 25; i++ {
		entry := callLedgerEntry{
			Kind: "model", Provider: "preset", Model: fmt.Sprintf("m-%02d", i), Task: fmt.Sprintf("rotation-task-%02d", i),
			StartedAtMS: int64(1700000000000 + i), FinishedAtMS: int64(1700000000000 + i + 5), DurationMS: 5,
			Status: "success", FinalResult: "success", Success: true, Attempts: 1, UpstreamCalled: true,
			Error: strings.Repeat("err", 80), UsageSource: "unknown",
		}
		if err := appendCallLedger(rotDir, entry, 8, 100000); err != nil {
			t.Fatalf("append rotation entry %d: %v", i, err)
		}
	}
	rotRaw, _ := os.ReadFile(callLedgerPath(rotDir))
	rotEntries := batch10LedgerEntries(t, rotDir, callLedgerFilter{Kind: "model", Limit: 50})
	if len(rotEntries) != 8 {
		t.Fatalf("entry-count rotation wrong: entries=%d", len(rotEntries))
	}
	if rotEntries[0].Model != "m-24" || rotEntries[7].Model != "m-17" {
		t.Fatalf("rotation must keep newest entries: first=%s last=%s", rotEntries[0].Model, rotEntries[7].Model)
	}
	_ = rotRaw
	// 字节上限更小时优先按字节裁剪最旧，文件不超过上限。
	byteDir := t.TempDir()
	for i := 0; i < 12; i++ {
		entry := callLedgerEntry{
			Kind: "model", Provider: "preset", Model: fmt.Sprintf("b-%02d", i), Task: fmt.Sprintf("byte-task-%02d", i),
			StartedAtMS: int64(1700000000000 + i), FinishedAtMS: int64(1700000000000 + i + 5), DurationMS: 5,
			Status: "success", FinalResult: "success", Success: true, Attempts: 1, UpstreamCalled: true,
			Error: strings.Repeat("err", 80), UsageSource: "unknown",
		}
		if err := appendCallLedger(byteDir, entry, 100, 1500); err != nil {
			t.Fatalf("append byte-limit entry %d: %v", i, err)
		}
	}
	byteRaw, _ := os.ReadFile(callLedgerPath(byteDir))
	byteEntries := batch10LedgerEntries(t, byteDir, callLedgerFilter{Kind: "model", Limit: 50})
	if int64(len(byteRaw)) > 1500 || len(byteEntries) == 0 || len(byteEntries) >= 12 || byteEntries[0].Model != "b-11" {
		t.Fatalf("byte-limit rotation wrong: bytes=%d entries=%d first=%+v", len(byteRaw), len(byteEntries), func() string {
			if len(byteEntries) > 0 {
				return byteEntries[0].Model
			}
			return ""
		}())
	}
	// 单条都超过字节上限时仍不得无界落盘。
	rotDir2 := t.TempDir()
	big := callLedgerEntry{Kind: "connector", Provider: "github", Tool: "x", StartedAtMS: 1700000000000, FinishedAtMS: 1700000000001,
		Status: "failed", FinalResult: "failed", Error: strings.Repeat("x", 400), UsageSource: "unknown"}
	if err := appendCallLedger(rotDir2, big, 8, 300); err != nil {
		t.Fatalf("append oversize single entry: %v", err)
	}
	if raw, _ := os.ReadFile(callLedgerPath(rotDir2)); int64(len(raw)) > 300 {
		t.Fatalf("single entry exceeded byte bound: %d", len(raw))
	}
	// 损坏账本按 fail-closed 旁路备份，不覆盖原损坏文件。
	corruptDir := t.TempDir()
	corruptPath := callLedgerPath(corruptDir)
	if err := os.WriteFile(corruptPath, []byte("{broken-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appendCallLedger(corruptDir, big, 8, 300); err == nil {
		t.Fatalf("append to corrupt ledger must fail closed")
	}
	if after, _ := os.ReadFile(corruptPath); string(after) != "{broken-json" {
		t.Fatalf("corrupt ledger file must not be overwritten")
	}
	matches, _ := filepath.Glob(corruptPath + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("corrupt ledger backup missing: %v", matches)
	}
}
