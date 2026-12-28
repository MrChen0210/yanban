package main

// llama-server 兼容夹具（tools/llama-server-fixture.rs 的 Go 重写）：
// 本地验收 harness 用，只实现 GET /health 与 POST /completion；生产应用
// 经完全相同的 HTTP 缝与真实 llama.cpp llama-server 对话。入口为桌面
// 二进制子命令 `llama-server-fixture [--port N]`（默认 39377），不启动 GUI。
// 响应体与 Rust 夹具逐字节一致。

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
)

func llamaFixtureHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			llamaFixtureRespond(w, http.StatusNotFound, `{"error":"not found"}`)
			return
		}
		llamaFixtureRespond(w, http.StatusOK, `{"status":"ok"}`)
	})
	mux.HandleFunc("/completion", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			llamaFixtureRespond(w, http.StatusNotFound, `{"error":"not found"}`)
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 16*1024*1024))
		llamaFixtureRespond(w, http.StatusOK, `{"content":"把刚才的结论整理成要点清单"}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		llamaFixtureRespond(w, http.StatusNotFound, `{"error":"not found"}`)
	})
	return mux
}

func llamaFixtureRespond(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// parseLlamaFixturePort 对齐 Rust 参数解析：扫 --port <n>，缺省/无效为 39377。
func parseLlamaFixturePort(args []string) int {
	port := 0
	for i := 0; i < len(args); i++ {
		if args[i] == "--port" && i+1 < len(args) {
			if value, err := strconv.Atoi(args[i+1]); err == nil {
				port = value
			}
			i++
		}
	}
	if port == 0 {
		port = 39377
	}
	return port
}

func runLlamaServerFixtureCLI(args []string) int {
	port := parseLlamaFixturePort(args)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "bind fixture llama-server:", err)
		return 1
	}
	server := &http.Server{Handler: llamaFixtureHandler()}
	if err := server.Serve(listener); err != nil {
		fmt.Fprintln(os.Stderr, "fixture llama-server:", err)
		return 1
	}
	return 0
}
