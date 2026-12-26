package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testManifest(version, url string, size int64, sum string) onlineUpdateManifest {
	var m onlineUpdateManifest
	m.SchemaVersion = 1
	m.Version = version
	m.Windows.Name = "yanban-" + version + "-setup.exe"
	m.Windows.URL = url
	m.Windows.Size = size
	m.Windows.SHA256 = sum
	return m
}

func TestValidateOnlineManifestOfficialOnly(t *testing.T) {
	sum := strings.Repeat("a", 64)
	good := testManifest("1.3.20",
		"https://github.com/MrChen0210/yanban/releases/download/v1.3.20/yanban-1.3.20-setup.exe",
		1234, sum)
	if err := validateOnlineManifest(good, false); err != nil {
		t.Fatalf("官方清单应通过：%v", err)
	}
	tampered := good
	tampered.Windows.URL = "https://evil.example.com/yanban-1.3.20-setup.exe"
	if err := validateOnlineManifest(tampered, false); err == nil {
		t.Fatal("非官方下载地址必须拒绝")
	}
	badHash := good
	badHash.Windows.SHA256 = ""
	if err := validateOnlineManifest(badHash, false); err == nil {
		t.Fatal("缺校验值必须拒绝")
	}
	loop := testManifest("1.3.20", "http://127.0.0.1:9/yanban-1.3.20-setup.exe", 1234, sum)
	if err := validateOnlineManifest(loop, true); err != nil {
		t.Fatalf("回环测试清单应通过：%v", err)
	}
	if err := validateOnlineManifest(loop, false); err == nil {
		t.Fatal("非测试模式回环地址必须拒绝")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.3.19", "1.3.18", 1}, {"1.3.19", "1.3.19", 0},
		{"v1.3.19", "1.4.0", -1}, {"1.3.19", "1.3.19-beta", 1},
	}
	for _, c := range cases {
		got, err := compareVersions(c.a, c.b)
		if err != nil || got != c.want {
			t.Fatalf("compareVersions(%s,%s)=%d,%v want %d", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := compareVersions("x", "1.0.0"); err == nil {
		t.Fatal("非法版本必须报错")
	}
	if currentVersion() == "" {
		t.Fatal("version.txt 单一来源为空")
	}
}

// 本机回环服务器模拟 GitHub Release：检查 -> 下载 -> 验哈希 -> 待重启。
func TestOnlineCheckDownloadVerify(t *testing.T) {
	setupBytes := []byte("fake-setup-bytes-for-test")
	sum := sha256.Sum256(setupBytes)
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/update-stable.json", func(w http.ResponseWriter, r *http.Request) {
		m := testManifest("9.9.9", srv.URL+"/yanban-9.9.9-setup.exe",
			int64(len(setupBytes)), hex.EncodeToString(sum[:]))
		m.ReleaseNotes.New = []string{"测试新功能"}
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/yanban-9.9.9-setup.exe", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "setup.exe", time.Now(), strings.NewReader(string(setupBytes)))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	u := newOnlineUpdater(t.TempDir())
	u.manifestURL = func() string { return srv.URL + "/update-stable.json" }
	u.currentVer = func() string { return "1.3.19" }
	u.check(context.Background())
	if s := u.status(); s.Phase != "available" || s.AvailableVersion != "9.9.9" {
		t.Fatalf("检查后应发现新版本：%+v", s)
	}
	u.download()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if u.status().Phase == "pending_restart" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	s := u.status()
	if s.Phase != "pending_restart" || s.Downloaded != int64(len(setupBytes)) {
		t.Fatalf("下载校验后应待重启：%+v", s)
	}
	if _, err := os.Stat(filepath.Join(u.updatesDir(), "yanban-9.9.9-setup.exe")); err != nil {
		t.Fatalf("setup 未落盘：%v", err)
	}
}

func TestOnlineChecksumMismatchRejected(t *testing.T) {
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/update-stable.json", func(w http.ResponseWriter, r *http.Request) {
		m := testManifest("9.9.9", srv.URL+"/yanban-9.9.9-setup.exe", 4, strings.Repeat("b", 64))
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("/yanban-9.9.9-setup.exe", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	u := newOnlineUpdater(t.TempDir())
	u.manifestURL = func() string { return srv.URL + "/update-stable.json" }
	u.currentVer = func() string { return "1.3.19" }
	u.check(context.Background())
	u.download()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && u.status().Phase != "failed" {
		time.Sleep(20 * time.Millisecond)
	}
	s := u.status()
	if s.Phase != "failed" || s.ErrorKind != "checksum_mismatch" ||
		!strings.Contains(s.Error, "拒绝安装") {
		t.Fatalf("哈希不符必须拒绝并人话报错：%+v", s)
	}
	if _, err := os.Stat(filepath.Join(u.updatesDir(), "yanban-9.9.9-setup.exe")); !os.IsNotExist(err) {
		t.Fatal("校验失败的包不得保留为可安装文件")
	}
}

func TestOnlineInstallLaunchArgsAndElevate(t *testing.T) {
	state := t.TempDir()
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "install.json"),
		[]byte(`{"scope":"Machine","version":"1.3.19"}`), 0644); err != nil {
		t.Fatal(err)
	}
	u := newOnlineUpdater(state)
	u.currentVer = func() string { return "1.3.19" }
	u.executable = func() (string, error) {
		return filepath.Join(installDir, "yanban-desktop.exe"), nil
	}
	u.isElevated = func() bool { return false }
	setupBytes := []byte("setup")
	sum := sha256.Sum256(setupBytes)
	m := testManifest("9.9.9", "http://127.0.0.1/x", int64(len(setupBytes)), hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(u.updatesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	setupPath := filepath.Join(u.updatesDir(), m.Windows.Name)
	if err := os.WriteFile(setupPath, setupBytes, 0600); err != nil {
		t.Fatal(err)
	}
	u.manifest = &m
	u.setupPath = setupPath
	u.phase = "pending_restart"
	var gotArgs []string
	var gotElevate bool
	u.launchSetup = func(path string, args []string, elevate bool) error {
		gotArgs, gotElevate = args, elevate
		if path != setupPath {
			return fmt.Errorf("setup path %s", path)
		}
		return nil
	}
	if err := u.install(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, " ")
	if !gotElevate || !strings.Contains(joined, "--silent-update") ||
		!strings.Contains(joined, "--target "+installDir) ||
		!strings.Contains(joined, "--scope all-users") ||
		!strings.Contains(joined, "--restart") {
		t.Fatalf("启动参数异常：elevate=%v args=%v", gotElevate, gotArgs)
	}
	if u.status().Phase != "installing" {
		t.Fatalf("启动后应 installing：%+v", u.status())
	}
}

func TestOnlineInstallWithoutInstallRecordRefuses(t *testing.T) {
	u := newOnlineUpdater(t.TempDir())
	u.currentVer = func() string { return "1.3.19" }
	u.executable = func() (string, error) {
		return filepath.Join(t.TempDir(), "yanban-desktop.exe"), nil
	}
	setupBytes := []byte("setup")
	sum := sha256.Sum256(setupBytes)
	m := testManifest("9.9.9", "http://127.0.0.1/x", int64(len(setupBytes)), hex.EncodeToString(sum[:]))
	_ = os.MkdirAll(u.updatesDir(), 0700)
	setupPath := filepath.Join(u.updatesDir(), m.Windows.Name)
	_ = os.WriteFile(setupPath, setupBytes, 0600)
	u.manifest, u.setupPath, u.phase = &m, setupPath, "pending_restart"
	err := u.install()
	if err == nil || !strings.Contains(err.Error(), "不是正式安装版") {
		t.Fatalf("无安装记录必须人话拒绝：%v", err)
	}
}

func TestWhatsNewOnlyOnceAfterUpgrade(t *testing.T) {
	state := t.TempDir()
	u := newOnlineUpdater(state)
	u.currentVer = func() string { return "1.3.19" }
	if u.status().WhatsNew != nil {
		t.Fatal("首次运行不得弹更新日志")
	}
	// 模拟已下载 9.9.9 并升级重启：新进程 seen=旧版、pending 说明在。
	m := testManifest("9.9.9", "http://127.0.0.1/x", 1, strings.Repeat("a", 64))
	m.ReleaseNotes.New = []string{"新功能甲"}
	if err := u.savePendingNotes(m); err != nil {
		t.Fatal(err)
	}
	u2 := newOnlineUpdater(state)
	u2.currentVer = func() string { return "9.9.9" }
	wn := u2.status().WhatsNew
	if wn == nil || wn.Version != "9.9.9" || len(wn.Notes.New) != 1 {
		t.Fatalf("升级后首次打开应弹更新日志：%+v", wn)
	}
	u2.ackWhatsNew()
	u3 := newOnlineUpdater(state)
	u3.currentVer = func() string { return "9.9.9" }
	if u3.status().WhatsNew != nil {
		t.Fatal("同版本关闭后不得再弹")
	}
}

func TestDeltaManifestValidation(t *testing.T) {
	m := testManifest("1.3.21", "https://github.com/MrChen0210/yanban/releases/download/v1.3.21/yanban-1.3.21-setup.exe", 8000000, strings.Repeat("a", 64))
	m.Windows.Delta = &onlineDelta{
		FromVersion: "1.3.20", BaseSHA256: strings.Repeat("b", 64),
		Name: "yanban-1.3.20-to-1.3.21.delta",
		URL:  "https://github.com/MrChen0210/yanban/releases/download/v1.3.21/yanban-1.3.20-to-1.3.21.delta",
		Size: 900000, SHA256: strings.Repeat("c", 64),
		TargetSize: 23000000, TargetSHA256: strings.Repeat("d", 64),
	}
	if err := validateOnlineManifest(m, false); err != nil {
		t.Fatal(err)
	}
	m.Windows.Delta.URL = "https://evil.example.com/yanban-1.3.20-to-1.3.21.delta"
	if err := validateOnlineManifest(m, false); err == nil {
		t.Fatal("evil delta url accepted")
	}
}
