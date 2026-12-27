package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func batch7ResolveAll(ips ...string) func(context.Context, string) ([]net.IPAddr, error) {
	out := make([]net.IPAddr, 0, len(ips))
	for _, s := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(s)})
	}
	return func(context.Context, string) ([]net.IPAddr, error) { return out, nil }
}

func TestBatch7BrowserDNSRebindNoInternalDial(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	eco, _, _, _, _, _ := newTestEcosystem(t)
	var calls int
	var mu sync.Mutex
	var dialed []string
	b := &browserBackend{
		client:  &http.Client{Timeout: 3 * time.Second},
		timeout: 3 * time.Second,
		resolver: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				// 第一次解析：公网地址，允许通过预校验
				return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
			}
			// 第二次解析（真正拨号前）：被重绑定到本机回环
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		},
		dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			return nil, fmt.Errorf("unexpected dial %s", addr)
		},
	}
	eco.browser = b
	if _, e := ecoAction(t, eco, "browser_read_page", `{"url":"http://rebind.example.test/page"}`); e == nil {
		t.Fatal("DNS rebinding to loopback must be rejected")
	} else if !strings.Contains(e.Error(), "SSRF") && !strings.Contains(e.Error(), "回环") && !strings.Contains(e.Error(), "禁止访问") {
		t.Fatalf("rebinding error not clear: %v", e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) != 0 {
		t.Fatalf("rebound loopback address was dialed: %v", dialed)
	}
	if calls < 2 {
		t.Fatalf("expected re-resolution before dial, calls=%d", calls)
	}
}

func TestBatch7BrowserDNSMultiIPPolicy(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	var dialed []string
	b := &browserBackend{
		client:   &http.Client{Timeout: 2 * time.Second},
		timeout:  2 * time.Second,
		resolver: batch7ResolveAll("93.184.216.34", "10.0.0.5"),
		dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return nil, errors.New("should not dial")
		},
	}
	if _, e := b.ReadPage(context.Background(), "http://mixed.example.test/", 1000); e == nil {
		t.Fatal("multi-IP answer containing a private address must be rejected")
	} else if !strings.Contains(e.Error(), "内网") && !strings.Contains(e.Error(), "SSRF") && !strings.Contains(e.Error(), "禁止访问") {
		t.Fatalf("multi-IP rejection unclear: %v", e)
	}
	if len(dialed) != 0 {
		t.Fatalf("multi-IP mixed answer dialed despite private IP: %v", dialed)
	}
	// 直接调用 pinnedDialContext 同样全量校验，不拨任何地址。
	fn := b.pinnedDialContext(false, b.dialer)
	if _, e := fn(context.Background(), "tcp", "mixed.example.test:80"); e == nil || len(dialed) != 0 {
		t.Fatalf("pinned dial must reject mixed IP without dialing: err=%v dialed=%v", e, dialed)
	}
}

func TestBatch7BrowserDNSPinDialsValidatedIPAndKeepsHost(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	// 公网假 IP 通过测试 dialer 映射到本机 HTTP 服务；验证只拨校验后的 IP。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "public.example.test:80" && !strings.HasPrefix(r.Host, "public.example.test") {
			http.Error(w, "bad host "+r.Host, 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>公网直连标题</title></head><body><article><p>保留Host头且只拨校验IP的正文内容。</p></article></body></html>`)
	}))
	defer srv.Close()
	srvAddr := strings.TrimPrefix(srv.URL, "http://")
	var dialed []string
	b := &browserBackend{
		client:   &http.Client{Timeout: 3 * time.Second},
		timeout:  3 * time.Second,
		resolver: batch7ResolveAll("93.184.216.34"),
		dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
		},
	}
	resp, e := b.ReadPage(context.Background(), "http://public.example.test/", 1000)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(resp.Text, "保留Host头") || resp.Title != "公网直连标题" {
		t.Fatalf("unexpected page: %+v", resp)
	}
	if len(dialed) == 0 || !strings.HasPrefix(dialed[0], "93.184.216.34:") {
		t.Fatalf("dialer did not receive validated IP literal: %v", dialed)
	}
}

func TestBatch7BrowserDNSLocalMockExplicitAllowNotRegressed(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>本地允许标题</title></head><body><article><p>显式允许回环的本地 mock 仍可用。</p></article></body></html>`)
	}))
	defer srv.Close()
	eco, _, _, _, _, _ := newTestEcosystem(t)
	eco.browser = &browserBackend{client: srv.Client(), bingURL: srv.URL + "/search", timeout: 5 * time.Second}
	resp := mustEcoAction(t, eco, "browser_read_page", mustJSONString(map[string]any{"url": srv.URL + "/"}))
	if resp["title"] != "本地允许标题" || !strings.Contains(fmt.Sprint(resp["text"]), "显式允许回环") {
		t.Fatalf("local mock explicit allow regressed: %v", resp)
	}
}

func TestBatch7BrowserDNSRedirectRebindingRejected(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "0")
	// 本地服务仅作为重定向上游；dress 成 public.example.test
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://rebind.example.test:12345/secret", http.StatusFound)
	}))
	defer redirectSrv.Close()
	redirectAddr := strings.TrimPrefix(redirectSrv.URL, "http://")
	var mu sync.Mutex
	counts := map[string]int{}
	var dialed []string
	b := &browserBackend{
		client:  &http.Client{Timeout: 3 * time.Second},
		timeout: 3 * time.Second,
		resolver: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			mu.Lock()
			counts[host]++
			n := counts[host]
			mu.Unlock()
			if host == "public.example.test" {
				return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
			}
			if host == "rebind.example.test" {
				if n == 1 {
					return []net.IPAddr{{IP: net.ParseIP("93.184.216.35")}}, nil
				}
				return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
			}
			return nil, fmt.Errorf("unexpected host %s", host)
		},
		dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			if strings.HasPrefix(addr, "93.184.216.34:") {
				return (&net.Dialer{}).DialContext(ctx, network, redirectAddr)
			}
			return nil, fmt.Errorf("unexpected dial %s", addr)
		},
	}
	if _, e := b.ReadPage(context.Background(), "http://public.example.test/start", 1000); e == nil {
		t.Fatal("redirect rebinding to loopback must be rejected")
	} else if !(strings.Contains(e.Error(), "SSRF") || strings.Contains(e.Error(), "回环") || strings.Contains(e.Error(), "禁止访问")) {
		t.Fatalf("redirect rebinding error unclear: %v", e)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, d := range dialed {
		if strings.HasPrefix(d, "127.0.0.1:") {
			t.Fatalf("redirect rebound loopback was dialed: %v", dialed)
		}
	}
	if len(dialed) != 1 {
		t.Fatalf("expected only first validated public dial, got %v", dialed)
	}
}

// 自签证书（仅测试）：DNS SAN 为 public.example.test，用于验证拨号虽连到 IP 字面量，
// TLS SNI / 证书域名仍按原始域名校验，Host 头也保持原域名。
func batch7SelfSignedCert(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, e := x509.MarshalECPrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, e := tls.X509KeyPair(certPEM, keyPEM)
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	return cert, pool
}

func TestBatch7BrowserDNSTLSKeepsSNIAndHost(t *testing.T) {
	t.Setenv("YANBAN_BROWSER_ALLOW_LOCAL", "1")
	cert, pool := batch7SelfSignedCert(t, "public.example.test")
	var mu sync.Mutex
	var sawHost, sawSNI string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawHost = r.Host
		if r.TLS != nil {
			sawSNI = r.TLS.ServerName
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>SNI标题</title></head><body><article><p>TLS ServerName 与 Host 头都按原域名保留。</p></article></body></html>`)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	b := &browserBackend{
		client:   &http.Client{Transport: tr, Timeout: 5 * time.Second},
		timeout:  5 * time.Second,
		resolver: batch7ResolveAll("127.0.0.1"),
	}
	resp, e := b.ReadPage(context.Background(), "https://public.example.test:"+port+"/", 1000)
	if e != nil {
		t.Fatalf("TLS pinned dial failed: %v", e)
	}
	if resp.Title != "SNI标题" || !strings.Contains(resp.Text, "TLS ServerName") {
		t.Fatalf("unexpected response: %+v", resp)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(sawHost, "public.example.test") || sawSNI != "public.example.test" {
		t.Fatalf("Host/SNI not preserved: host=%q sni=%q", sawHost, sawSNI)
	}
	t.Logf("tls_sni=%s host=%s dialed_validated_ip=127.0.0.1", sawSNI, sawHost)
}
