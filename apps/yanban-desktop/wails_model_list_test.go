package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestModelListUsesReadOnlyEndpoint(t *testing.T) {
	var total atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("wrong listing request")
		}
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"z"},{"id":"a"},{"id":"a"},{"id":""},{"id":"bad\nname"}]}`)
		case "/auth/models":
			http.Error(w, "upstream", 401)
		case "/redirect/models":
			http.Redirect(w, r, "/api/v1/models", 302)
		case "/redirect-loop/models":
			http.Redirect(w, r, "/redirect-loop/models", 302)
		default:
			http.Error(w, "upstream", 404)
		}
	}))
	defer srv.Close()
	m, e := newCompatibleModel(srv.URL+"/api/v1/chat/completions", "test-only", "test")
	if e != nil {
		t.Fatal(e)
	}
	m.client.Transport = srv.Client().Transport
	ids, e := m.listModels(context.Background())
	if e != nil || !reflect.DeepEqual(ids, []string{"a", "z"}) {
		t.Fatal(ids, e)
	}
	for _, x := range []struct {
		path     string
		expected error
	}{
		{"/auth/chat/completions", errModelListAuth},
		{"/missing/chat/completions", errModelListPath},
		// 重定向循环超过手动跟随上限（3 跳）→ 通用不可用错误，不无限跟随。
		{"/redirect-loop/chat/completions", errModelList},
		{"/custom/nonstandard", errModelListPath},
	} {
		m.endpoint = srv.URL + x.path
		if _, e = m.listModels(context.Background()); !errors.Is(e, x.expected) {
			t.Fatal(x.path, e)
		}
	}
	// 同主机重定向按现行规格手动跟随到最终目录（厂商 /models 301 常见），
	// 且保留鉴权头（handler 已断言每跳 Authorization）；跨主机摘 Key 见
	// TestModelListCrossHostRedirectDropsKey。旧版测试期望重定向直接报错，
	// 与夜里一轮 DeepSeek 修复定版的跟随规格矛盾，故改此断言。
	m.endpoint = srv.URL + "/redirect/chat/completions"
	ids, e = m.listModels(context.Background())
	if e != nil || !reflect.DeepEqual(ids, []string{"a", "z"}) {
		t.Fatal("same-host redirect", ids, e)
	}
	// 请求数：直达 1 + 鉴权 1 + 缺失 1 + 循环 4（首发+3 跳）+ 非标准补 /models 1 + 重定向 2。
	if total.Load() != 10 {
		t.Fatal("unexpected request count", total.Load())
	}
}

// 跨主机重定向必须摘掉 API Key，绝不把密钥发给跳转目标。
func TestModelListCrossHostRedirectDropsKey(t *testing.T) {
	var targetAuth string
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"data":[{"id":"cross"}]}`)
	}))
	defer target.Close()
	src := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/models", 302)
	}))
	defer src.Close()
	m, e := newCompatibleModel(src.URL+"/v1/chat/completions", "test-only", "test")
	if e != nil {
		t.Fatal(e)
	}
	m.client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // 测试回环自签证书
	ids, e := m.listModels(context.Background())
	if e != nil || !reflect.DeepEqual(ids, []string{"cross"}) {
		t.Fatal(ids, e)
	}
	if targetAuth != "" {
		t.Fatalf("cross-host redirect leaked Authorization: %q", targetAuth)
	}
}
