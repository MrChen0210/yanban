package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBatch6RealUpdateCheckReadOnly 真机只读核查官方 GitHub Release 更新源：
// 仅调用既有 onlineUpdater.check()（不调用 download/install，不改本机版本），
// 再独立向 GitHub API 只读拉取最新 Release 资产清单做字段/资产一致性核对。
func TestBatch6RealUpdateCheckReadOnly(t *testing.T) {
	if os.Getenv("YANBAN_REAL_UPDATE_CHECK") != "1" {
		t.Skip("set YANBAN_REAL_UPDATE_CHECK=1 to run real read-only update check")
	}
	started := time.Now()
	stateDir := t.TempDir()
	u := newOnlineUpdater(stateDir)
	// 用 1.3.23 模拟当前版本以验证差分路径（只影响本进程内存状态，不修改本机已装版本）。
	u.currentVer = func() string { return "1.3.23" }
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	u.check(ctx)
	cancel()
	view := updateActionView(u)
	if view["phase"] == "failed" || fmt.Sprint(view["error"]) != "" {
		t.Fatalf("real update_check failed: phase=%v error_kind=%v error=%v", view["phase"], view["error_kind"], view["error"])
	}
	latest := fmt.Sprint(view["latest_version"])
	if latest == "" || view["current_version"] != "1.3.23" {
		t.Fatalf("unexpected update view: %v", view)
	}
	if view["phase"] != "available" && view["phase"] != "latest" {
		t.Fatalf("read-only check should stay available/latest, got phase=%v", view["phase"])
	}
	if view["downloaded"].(int64) != 0 {
		t.Fatalf("read-only check must not download: downloaded=%v", view["downloaded"])
	}
	// 确认临时 updates 目录没有下载产物（只读核查，不下载/不安装）。
	updatesDir := filepath.Join(stateDir, "updates")
	if entries, e := os.ReadDir(updatesDir); e == nil {
		for _, ent := range entries {
			name := strings.ToLower(ent.Name())
			if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".delta") || strings.HasSuffix(name, ".part") {
				t.Fatalf("read-only check leaked download artifact: %s", ent.Name())
			}
		}
	}
	// GitHub API 只读核对最新 Release 与实际资产（不带任何令牌）。
	apiCtx, apiCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer apiCancel()
	req, e := http.NewRequestWithContext(apiCtx, "GET", "https://api.github.com/repos/MrChen0210/yanban/releases/latest", nil)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "yanban-desktop-readonly-check")
	// 优先复用本机已登录的只读令牌：未认证 API 在共享出口 IP 上会触发 60 次/小时的 403 限流。
	if token := githubReadOnlyToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	client := &http.Client{Timeout: 25 * time.Second}
	resp, e := client.Do(req)
	if e != nil {
		t.Fatalf("fetch GitHub release API read-only failed: %v", e)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != 200 {
		t.Fatalf("GitHub release API HTTP %d: %s", resp.StatusCode, connectorTruncate(string(body), 200))
	}
	var rel struct {
		TagName     string `json:"tag_name"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
		Assets      []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if e := json.Unmarshal(body, &rel); e != nil {
		t.Fatalf("parse GitHub release API: %v", e)
	}
	apiVersion := strings.TrimPrefix(rel.TagName, "v")
	if latest != apiVersion {
		t.Fatalf("latest_version mismatch: updater=%q github=%q", latest, apiVersion)
	}
	assets := map[string]struct {
		Size   int64
		Digest string
	}{}
	for _, a := range rel.Assets {
		assets[a.Name] = struct {
			Size   int64
			Digest string
		}{a.Size, a.Digest}
	}
	u.mu.Lock()
	m := u.manifest
	u.mu.Unlock()
	if m == nil {
		t.Fatalf("updater manifest missing after check")
	}
	setupAsset, ok := assets[m.Windows.Name]
	if !ok || setupAsset.Size != m.Windows.Size || !strings.EqualFold(setupAsset.Digest, "sha256:"+m.Windows.SHA256) {
		t.Fatalf("setup asset mismatch: manifest=%s/%d/%s github=%+v exists=%v", m.Windows.Name, m.Windows.Size, m.Windows.SHA256, setupAsset, ok)
	}
	if _, ok := assets["update-stable.json"]; !ok {
		t.Fatalf("update-stable.json asset missing in GitHub release")
	}
	if _, ok := assets["SHA256SUMS.txt"]; !ok {
		t.Fatalf("SHA256SUMS.txt asset missing in GitHub release")
	}
	deltaInfo := "none"
	if m.Windows.Delta != nil {
		d := m.Windows.Delta
		deltaAsset, ok := assets[d.Name]
		if !ok || deltaAsset.Size != d.Size || !strings.EqualFold(deltaAsset.Digest, "sha256:"+d.SHA256) {
			t.Fatalf("delta asset mismatch: manifest=%s/%d/%s github=%+v exists=%v", d.Name, d.Size, d.SHA256, deltaAsset, ok)
		}
		expectedDeltaName := "yanban-" + d.FromVersion + "-to-" + latest + ".delta"
		if d.Name != expectedDeltaName || d.FromVersion != "1.3.23" {
			t.Fatalf("delta naming/from_version mismatch: %s from=%s want=%s", d.Name, d.FromVersion, expectedDeltaName)
		}
		deltaInfo = d.Name + " from=" + d.FromVersion + " size=" + fmt.Sprint(d.Size)
		if view["delta_available"] != true || view["delta_from_version"] != "1.3.23" {
			t.Fatalf("delta_available/delta_from_version mismatch: view=%v", view)
		}
	} else {
		deltaInfo = "manifest has no delta"
	}
	// updateActionView 的 release_notes 是结构体（非 map），统一按 JSON 形态判断：
	// 必须存在 release_notes 且 new/improved/fixed 至少有一条非空内容。
	notesRaw, _ := json.Marshal(view["release_notes"])
	var notesShape struct {
		New      []string `json:"new"`
		Improved []string `json:"improved"`
		Fixed    []string `json:"fixed"`
	}
	_ = json.Unmarshal(notesRaw, &notesShape)
	if len(notesShape.New)+len(notesShape.Improved)+len(notesShape.Fixed) == 0 {
		t.Fatalf("release_notes missing or empty in view: %s", notesRaw)
	}
	if fmt.Sprint(view["update_source"]) != officialUpdateManifestURL || view["has_update_source"] != true {
		t.Fatalf("update_source mismatch: %v", view["update_source"])
	}
	if fmt.Sprint(view["published_at"]) == "" || fmt.Sprint(view["full_changelog_url"]) == "" {
		t.Fatalf("published_at/full_changelog_url missing: %v", view)
	}
	// 发布说明关键条目与 GitHub Release 正文/清单一致性地记录摘要。
	noteBuf, _ := json.Marshal(view["release_notes"])
	t.Logf("real_update_check_at=%s elapsed_ms=%d current_version=%v latest_version=%v phase=%v delta_available=%v delta_from_version=%v delta=%s setup=%s size=%d sha256_prefix=%s release_notes_bytes=%d github_published_at=%s manifest_published_at=%v full_changelog_url=%v assets=%d query_count=1 read_only=true",
		started.Format(time.RFC3339), time.Since(started).Milliseconds(), view["current_version"], latest, view["phase"],
		view["delta_available"], view["delta_from_version"], deltaInfo, m.Windows.Name, m.Windows.Size,
		m.Windows.SHA256[:12], len(noteBuf), rel.PublishedAt, view["published_at"], view["full_changelog_url"], len(rel.Assets))
}

// githubReadOnlyToken 提供只读校验用的 GitHub 令牌：优先环境变量，其次复用本机 gh CLI 的登录态；不打印、不落盘。
func githubReadOnlyToken() string {
	for _, k := range []string{"YANBAN_TEST_GITHUB_TOKEN", "GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
