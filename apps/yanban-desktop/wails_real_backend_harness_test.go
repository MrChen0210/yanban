package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealBackendHarnessServer 仅用于手动验收脚本：设置 YANBAN_HARNESS=1 时启动
// 一套真实 Go 中间件 + 假模型上游 + 静态 UI 的 HTTP 服务；默认跳过，不影响单测。
func TestRealBackendHarnessServer(t *testing.T) {
	if os.Getenv("YANBAN_HARNESS") != "1" {
		t.Skip("set YANBAN_HARNESS=1 to run the browser acceptance harness")
	}
	state := os.Getenv("YANBAN_HARNESS_STATE")
	if state == "" {
		state = t.TempDir()
	}
	if e := os.MkdirAll(state, 0700); e != nil {
		t.Fatal(e)
	}
	port := os.Getenv("YANBAN_HARNESS_PORT")
	if port == "" {
		port = "8799"
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[
				{"id":"demo","name":"Demo Model","reasoning_levels":["low","high"],"context_window":1000000,"max_input_tokens":900000,"supported_context_windows":[200000,1000000]},
				{"id":"demo2","name":"Demo Model 2","reasoning_levels":["low","high"],"context_window":1000000,"max_input_tokens":900000,"supported_context_windows":[200000,1000000]}
			]}`)
		case "/v1/chat/completions":
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			var req struct {
				Messages []chatMessage `json:"messages"`
				Stream   bool          `json:"stream"`
			}
			_ = json.Unmarshal(body, &req)
			last := ""
			for _, m := range req.Messages {
				if m.Role == "user" {
					last = m.Content
				}
			}
			reply := "# 任务产出\n\n已基于请求生成内容。\n\n请求摘要：" + last
			if len(runeSlice(reply)) > 400 {
				reply = string(runeSlice(reply)[:400])
			}
			if req.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": reply}}}})
				io.WriteString(w, "data: "+string(chunk)+"\n\n")
				io.WriteString(w, "data: {\"choices\":[{\"delta\":{}}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":8}}\n\n")
				io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}}},
				"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 8},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	store := &preferences{path: filepath.Join(state, "preferences.json")}
	projectStore := &projects{path: filepath.Join(state, "projects.json")}
	chat := newChatStore(filepath.Join(state, "conversations.json"))
	presets := newPresetStore(filepath.Join(state, "provider-presets.json"))
	magpie := newMagpieGateway()
	magpie.key = func() string { return "magpie" }
	magpie.candidates = func() []magpieCandidate { return []magpieCandidate{{Label: "harness", Base: upstream.URL + "/v1"}} }
	hub := newModelHub(nil, presets, magpie, nil)
	chat.hub = hub
	chat.prefs = store
	experts := &expertStore{path: filepath.Join(state, "experts-state.json")}
	connectors := &connectorStore{path: filepath.Join(state, "connectors-state.json"), getenv: func(string) string { return "" }}
	knowledge := &knowledgeStore{path: filepath.Join(state, "knowledge.json")}
	skills := &skillInstallStore{root: filepath.Join(state, "installed-skills")}
	eco := newEcosystemService(state, experts, connectors, knowledge, skills)
	artifacts := &artifactStore{path: filepath.Join(state, "artifacts.json")}
	eco.artifacts = artifacts
	eco.prefs = store
	eco.delegation.hub = hub
	projectStore.bots = newProjectBots(state, eco, func() string { return "harness" })
	usage := &usageStore{path: filepath.Join(state, "usage-events.json")}
	chat.usage = usage

	var h http.Handler = http.FileServer(http.Dir("ui"))
	wrap := func(mw func(http.Handler) http.Handler) { h = mw(h) }
	wrap(artifacts.middleware)
	wrap(projectStore.middleware)
	wrap(chat.middleware)
	wrap(eco.middleware)
	wrap(hub.middleware)
	wrap(magpie.middleware)
	wrap(presets.middleware)
	wrap(store.middleware)
	wrap(knowledge.middleware)
	// 页面初始化会探测但这些非本次验收重点的接口，返回空壳避免 404 噪声。
	root := h
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/migration/app-ready":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
			return
		case "/migration/room-pair":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"members":[],"messages":[],"tasks":[],"shared_memory":[],"stopped":false,"collab":null}`)
			return
		case "/migration/mobile/sync-status":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true,"conflicts":[],"summary":{}}`)
			return
		}
		root.ServeHTTP(w, r)
	})

	ln, e := net.Listen("tcp", "127.0.0.1:"+port)
	if e != nil {
		t.Fatal(e)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	log.Printf("HARNESS_READY port=%s state=%s", port, state)

	stopFile := os.Getenv("YANBAN_HARNESS_STOP_FILE")
	if stopFile == "" {
		time.Sleep(20 * time.Second)
	} else {
		deadline := time.Now().Add(10 * time.Minute)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(stopFile); err == nil {
				_ = os.Remove(stopFile)
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func runeSlice(s string) []rune { return []rune(s) }

var _ = strings.TrimSpace
