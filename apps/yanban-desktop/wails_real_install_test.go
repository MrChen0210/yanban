//go:build windows

package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealAntigravityInstall 是真机人工验收用例：设置 YANBAN_REAL_INSTALL=1 时
// 走产品里的同一个 cliInstall 路径（官方清单 + 校验并行下载 + 隐藏环境设置），
// 成功后真验探测/版本/模型目录/登录授权 URL 生成；不做真人 OAuth，不写假 key。
func TestRealAntigravityInstall(t *testing.T) {
	if os.Getenv("YANBAN_REAL_INSTALL") != "1" {
		t.Skip("set YANBAN_REAL_INSTALL=1 to run real Antigravity install")
	}
	spec, ok := cliSpecByID("antigravity")
	if !ok {
		t.Fatal("antigravity spec missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	start := time.Now()
	out, err := cliInstall(ctx, spec)
	if err != nil {
		t.Fatalf("install failed after %s: %v; output=%s", time.Since(start), err, out)
	}
	t.Logf("INSTALL_OK in %s output=%s", time.Since(start).Round(time.Second), out)
	authRoot := t.TempDir()
	m := newCLIManager(authRoot, nil)
	probeCtx, pcancel := context.WithTimeout(ctx, 60*time.Second)
	defer pcancel()
	row := m.probe(probeCtx, spec)
	t.Logf("PROBE detected=%v installed=%v version=%q login=%q models=%v has_key=%v usable=%v detail=%q",
		row.Detected, row.Installed, row.Version, row.Login, row.Models, row.HasKey, row.Usable, row.Detail)
	if !row.Detected || !row.Installed || strings.TrimSpace(row.Version) == "" {
		t.Fatalf("antigravity installed but probe/version failed: %+v", row)
	}
	// 登录授权 URL 生成（agy login --no-browser，在隔离授权目录里跑；不填真人授权码）
	view, e := m.startLogin(ctx, "antigravity")
	if e != nil {
		t.Fatalf("startLogin: %v", e)
	}
	sid, _ := view["session_id"].(string)
	t.Logf("LOGIN_START session=%q state=%v login_url=%q message=%q", sid, view["state"], view["login_url"], view["message"])
	deadline := time.Now().Add(25 * time.Second)
	loginURL := ""
	lastState := ""
	tail := ""
	for time.Now().Before(deadline) {
		s := m.session("antigravity", sid)
		if s == nil {
			break
		}
		v := s.view()
		if u, _ := v["login_url"].(string); u != "" {
			loginURL = u
			lastState, _ = v["state"].(string)
			tail, _ = v["output_tail"].(string)
			break
		}
		if st, _ := v["state"].(string); st != "pending" {
			lastState = st
			tail, _ = v["output_tail"].(string)
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if s := m.session("antigravity", sid); s != nil {
		v := s.view()
		if loginURL == "" {
			if u, _ := v["login_url"].(string); u != "" {
				loginURL = u
			}
			lastState, _ = v["state"].(string)
			tail, _ = v["output_tail"].(string)
		}
		m.cancelLogin("antigravity", sid)
	}
	t.Logf("LOGIN_URL=%q state=%q tail=%q", loginURL, lastState, limitRunes(tail, 600))
	if loginURL == "" {
		t.Fatalf("real agy login did not print an authorization URL (state=%s tail=%s)", lastState, limitRunes(tail, 600))
	}
	if !strings.HasPrefix(loginURL, "https://") {
		t.Fatalf("unexpected login URL: %q", loginURL)
	}
	// 未完成真人 OAuth：不写假 token，验证回填前 has_key 仍为 false。
	row2 := m.probe(probeCtx, spec)
	if row2.HasKey || row2.KeyBackfilled {
		t.Fatalf("key backfilled without real OAuth: %+v", row2)
	}
	t.Logf("KEY_BACKFILL_NOT_TESTED_WITHOUT_REAL_OAUTH (fixture covers backfill); models=%d", len(row2.Models))
}
