package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testInstaller 平台动作全部打桩，文件操作走真实磁盘（t.TempDir）。
func testInstaller() *Installer {
	in := NewInstaller()
	in.WriteRegistry = func(Scope, string, string, string, int64) error { return nil }
	in.DeleteRegistry = func(Scope, string) error { return nil }
	in.RegisterTask = func(string, string) error { return nil }
	in.DeleteTask = func(string) error { return nil }
	in.IsAdmin = func() bool { return true }
	return in
}

func testOptions(t *testing.T, target, version, payloadContent string) InstallOptions {
	t.Helper()
	root := filepath.Dir(target)
	payload := filepath.Join(root, "payload-"+version+".exe")
	writeFile(t, payload, payloadContent)
	self := filepath.Join(root, "setup.exe")
	writeFile(t, self, "installer-bytes")
	return InstallOptions{
		Scope: ScopeCurrentUser, Target: target, Version: version,
		Payload: payload, SelfExe: self,
		DesktopShortcut: true, StartShortcut: true,
		DesktopDir: filepath.Join(root, "Desktop"),
		StartDir:   filepath.Join(root, "StartMenu"),
		DataDirs:   []string{filepath.Join(root, "data-roaming")},
		NoRegistry: true,
	}
}

func TestScopeOrderAllUsersDefaultFirst(t *testing.T) {
	opts := ScopeOptions()
	if len(opts) != 2 || opts[0].Scope != ScopeAllUsers || !opts[0].Default || opts[1].Scope != ScopeCurrentUser {
		t.Fatalf("所有用户必须默认在上：%+v", opts)
	}
	if !strings.Contains(opts[0].DefaultTarget, "Yanban") || !strings.Contains(opts[1].DefaultTarget, "Yanban") {
		t.Fatalf("默认目录异常：%+v", opts)
	}
}

func TestFreshInstallThenOverwriteUpgradePreservesData(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()

	res, err := in.Install(testOptions(t, target, "0.0.15", "workbench-v15"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != "install" {
		t.Fatalf("action=%s", res.Action)
	}
	// 用户数据：安装目录内 data/projects + 外部数据目录 + 未知文件。
	writeFile(t, filepath.Join(target, "data", "marker.txt"), "keep-data")
	writeFile(t, filepath.Join(target, "projects", "p1", "note.md"), "keep-project")
	writeFile(t, filepath.Join(target, "settings", "settings.json"), `{"theme":"light"}`)
	writeFile(t, filepath.Join(target, "models", "bge", "model.onnx"), "big-model")
	writeFile(t, filepath.Join(root, "data-roaming", "projects.json"), "keep-roaming")
	writeFile(t, filepath.Join(target, "user-note.txt"), "keep-unknown")

	// 覆盖升级：旧版 bug 场景——目录非空、没传任何 upgrade 标志，必须不拦截。
	res, err = in.Install(testOptions(t, target, "0.0.16", "workbench-v16-longer"))
	if err != nil {
		t.Fatalf("覆盖升级被拦截（1.3.14 bug 复现）：%v", err)
	}
	if res.Action != "upgrade" || res.PreviousVersion != "0.0.15" || res.Version != "0.0.16" {
		t.Fatalf("升级结果异常：%+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(target, MainExe)); string(got) != "workbench-v16-longer" {
		t.Fatalf("主程序未替换：%s", got)
	}
	m, ok := readManifest(target)
	if !ok || m.Version != "0.0.16" {
		t.Fatalf("清单版本号未变：%+v", m)
	}
	for path, want := range map[string]string{
		filepath.Join(target, "data", "marker.txt"):          "keep-data",
		filepath.Join(target, "projects", "p1", "note.md"):   "keep-project",
		filepath.Join(target, "settings", "settings.json"):   `{"theme":"light"}`,
		filepath.Join(target, "models", "bge", "model.onnx"): "big-model",
		filepath.Join(root, "data-roaming", "projects.json"): "keep-roaming",
		filepath.Join(target, "user-note.txt"):               "keep-unknown",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("数据未保留 %s：%q %v", path, got, err)
		}
	}
	if len(res.Preserved) == 0 {
		t.Fatal("升级结果应明示保留项")
	}
	// 快捷方式仍在。
	if _, err := os.Stat(filepath.Join(root, "Desktop", ProductName+shortcutExt())); err != nil {
		t.Fatal("桌面快捷方式丢失")
	}
}

func TestStrangerNonEmptyDirBlockedNothingWritten(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "SomeoneElse")
	writeFile(t, filepath.Join(target, "important.docx"), "not ours")
	in := testInstaller()
	_, err := in.Install(testOptions(t, target, "0.0.16", "x"))
	if !errors.Is(err, ErrStrangerDir) {
		t.Fatalf("陌生非空目录必须拦截：%v", err)
	}
	if !strings.Contains(err.Error(), "important.docx") {
		t.Fatalf("拦截要说清里面有什么：%v", err)
	}
	entries, _ := os.ReadDir(target)
	if len(entries) != 1 {
		t.Fatalf("拦截后不许写入任何东西：%v", entries)
	}
	// 只有一个同名 exe、没有清单/卸载程序：不冒认研伴安装。
	target2 := filepath.Join(root, "Fake")
	writeFile(t, filepath.Join(target2, MainExe), "fake")
	if cls := ClassifyTarget(target2); cls.Kind != TargetStranger {
		t.Fatalf("单 exe 不应判定为研伴安装：%+v", cls)
	}
}

func TestReinstallAfterUninstallLeftoverAllowed(t *testing.T) {
	// 卸载保留数据 + Uninstall.exe 自删未完成时重装同一目录：必须放行
	// （1.3.17 完整用户路径验收真逮到曾被误判陌生目录）。
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	writeFile(t, filepath.Join(target, "data", "keep.txt"), "keep")
	writeFile(t, filepath.Join(target, UninstallerExe), "old-uninstaller")
	if cls := ClassifyTarget(target); cls.Kind != TargetFresh {
		t.Fatalf("卸载残留目录应放行全新安装：%+v", cls)
	}
	if _, err := testInstaller().Install(testOptions(t, target, "1.3.17", "x")); err != nil {
		t.Fatalf("卸载后重装失败：%v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "data", "keep.txt")); string(got) != "keep" {
		t.Fatal("保留数据丢失")
	}
}

func TestLegacyInstallDetectedAndUpgraded(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	// 1.3.14 旧安装形态：install.json 只有旧字段 + 主程序 + Uninstall.exe。
	writeFile(t, filepath.Join(target, "install.json"), `{"scope":"Machine","desktop":true,"start":true}`)
	writeFile(t, filepath.Join(target, MainExe), "rust-1.3.14")
	writeFile(t, filepath.Join(target, UninstallerExe), "old-setup")
	writeFile(t, filepath.Join(target, "models", "bge-small-zh-v1.5", "model.onnx"), "model")

	cls := ClassifyTarget(target)
	if cls.Kind != TargetExisting || !cls.Legacy {
		t.Fatalf("旧版安装未识别：%+v", cls)
	}
	o := testOptions(t, target, "0.0.16", "go-workbench")
	o.Scope = ScopeAllUsers
	res, err := testInstaller().Install(o)
	if err != nil {
		t.Fatalf("旧版覆盖升级失败：%v", err)
	}
	if res.Action != "upgrade" {
		t.Fatalf("action=%s", res.Action)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "models", "bge-small-zh-v1.5", "model.onnx")); string(got) != "model" {
		t.Fatal("旧版模型目录未保留")
	}
	// 清单升级为超集，旧字段 scope 仍是 Machine（旧卸载程序可读）。
	m, _ := readManifest(target)
	if m.Scope != "Machine" || m.Version != "0.0.16" || m.Product != ProductName {
		t.Fatalf("清单异常：%+v", m)
	}
}

func TestPlanRealFreeSpaceAndInsufficient(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	o := testOptions(t, target, "0.0.16", strings.Repeat("x", 100000))
	plan, err := testInstaller().Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if plan.AvailableBytes <= 0 || plan.RequiredBytes <= 100000 || !plan.EnoughSpace {
		t.Fatalf("可用空间应为真实读取：%+v", plan)
	}
	if plan.AvailableHuman == "" || plan.RequiredHuman == "" {
		t.Fatal("空间要有人话显示")
	}
	// 空间不足：注入极小可用空间，安装前拦截、什么都不写。
	in := testInstaller()
	in.FreeSpace = func(string) (int64, error) { return 1024, nil }
	if _, err := in.Install(o); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("空间不足必须拦截：%v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("空间不足时不许建目录")
	}
}

func TestAllUsersWithoutAdminPendingNotSilent(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	o := testOptions(t, target, "0.0.16", "x")
	o.Scope = ScopeAllUsers
	in := testInstaller()
	in.IsAdmin = func() bool { return false }
	// 仅 Windows 档位才要求管理员；非 Windows 平台 Plan.RequiresAdmin=false，
	// 本测试只在 Windows 上有意义，其余平台跳过断言。
	plan, _ := in.Plan(o)
	if !plan.RequiresAdmin {
		t.Skip("非 Windows 平台不走 UAC 判定")
	}
	if _, err := in.Install(o); !errors.Is(err, ErrNeedsAdmin) {
		t.Fatalf("无管理员权限必须明示待确认：%v", err)
	}
}

func TestUpgradeRollbackOnFailure(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	if _, err := in.Install(testOptions(t, target, "0.0.15", "v15")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "data", "marker.txt"), "keep")
	in.FailHook = func(stage string) error {
		if stage == "placed" {
			return errors.New("simulated crash")
		}
		return nil
	}
	if _, err := in.Install(testOptions(t, target, "0.0.16", "v16")); err == nil {
		t.Fatal("注入失败应报错")
	}
	if got, _ := os.ReadFile(filepath.Join(target, MainExe)); string(got) != "v15" {
		t.Fatalf("回滚失败，主程序=%s", got)
	}
	if m, _ := readManifest(target); m.Version != "0.0.15" {
		t.Fatalf("回滚后清单版本=%s", m.Version)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "data", "marker.txt")); string(got) != "keep" {
		t.Fatal("回滚动了数据")
	}
}

func TestObsoleteProgramFileRemovedDataKept(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	o := testOptions(t, target, "0.0.15", "v15")
	extra := filepath.Join(root, "helper.exe")
	writeFile(t, extra, "helper")
	o.ExtraFiles = []PayloadFile{{Source: extra, Rel: "helper.exe"}}
	if _, err := in.Install(o); err != nil {
		t.Fatal(err)
	}
	// 新版不再带 helper.exe：清单内旧程序文件应删除。
	if _, err := in.Install(testOptions(t, target, "0.0.16", "v16")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "helper.exe")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("过时程序文件未删除")
	}
}

func TestUninstallKeepsDataByDefaultAndDeleteData(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	if _, err := in.Install(testOptions(t, target, "0.0.16", "v16")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "data", "marker.txt"), "keep")
	writeFile(t, filepath.Join(root, "data-roaming", "projects.json"), "keep")

	res, err := in.Uninstall(UninstallOptions{Target: target, NoRegistry: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{
		filepath.Join(target, MainExe),
		filepath.Join(target, UninstallerExe),
		filepath.Join(target, ManifestName),
		filepath.Join(root, "Desktop", ProductName+shortcutExt()),
		filepath.Join(root, "StartMenu", ProductName+shortcutExt()),
	} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("卸载未删干净：%s", gone)
		}
	}
	if len(res.KeptData) == 0 {
		t.Fatal("默认保留数据必须明示路径")
	}
	if got, _ := os.ReadFile(filepath.Join(target, "data", "marker.txt")); string(got) != "keep" {
		t.Fatal("默认卸载删了数据")
	}
	if got, _ := os.ReadFile(filepath.Join(root, "data-roaming", "projects.json")); string(got) != "keep" {
		t.Fatal("默认卸载删了外部数据")
	}

	// 显式删数据：重装后 --delete-data 全清，安装目录消失。
	if _, err := in.Install(testOptions(t, target, "0.0.16", "v16")); err != nil {
		t.Fatal(err)
	}
	res, err = in.Uninstall(UninstallOptions{Target: target, NoRegistry: true, DeleteData: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "data-roaming")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("显式删数据未删外部数据目录")
	}
	if !res.TargetRemoved {
		t.Fatalf("删数据后安装目录应消失：%+v", res)
	}
}

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.0.16", "0.0.15", 1}, {"1.3.14", "1.3.14", 0}, {"v2.0.0", "1.9.9", 1},
		{"1.0.0-beta", "1.0.0", -1}, {"0.0.9", "0.0.10", -1},
	}
	for _, c := range cases {
		got, err := CompareVersion(c.a, c.b)
		if err != nil || got != c.want {
			t.Fatalf("CompareVersion(%s,%s)=%d,%v want %d", c.a, c.b, got, err, c.want)
		}
	}
}

// ---- 受限更新服务 ----

func installOldForUpdate(t *testing.T) (root, target string, in *Installer) {
	t.Helper()
	root = t.TempDir()
	target = filepath.Join(root, "Yanban")
	in = testInstaller()
	if _, err := in.Install(testOptions(t, target, "0.0.15", "v15")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, "data", "marker.txt"), "keep")
	return root, target, in
}

func signedPackage(t *testing.T, root, version, content string) (UpdatePending, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "updates", "yanban-"+version+".exe")
	writeFile(t, pkg, content)
	sum, size, err := sha256File(pkg)
	if err != nil {
		t.Fatal(err)
	}
	manifest := SignedManifest{Repo: ReleaseRepo, Version: version, Asset: filepath.Base(pkg), SHA256: sum, Bytes: size}
	raw, _ := json.Marshal(manifest)
	manifestPath := pkg + ".manifest.json"
	sigPath := pkg + ".sig"
	writeFile(t, manifestPath, string(raw))
	if err := os.WriteFile(sigPath, ed25519.Sign(priv, raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return UpdatePending{
		Version: version, PackagePath: pkg, SHA256: sum,
		ManifestPath: manifestPath, SignaturePath: sigPath,
	}, pub
}

func TestUpdateServiceSignedPackageApplies(t *testing.T) {
	root, target, in := installOldForUpdate(t)
	p, pub := signedPackage(t, root, "0.0.16", "v16-signed")
	p.InstallDir = target
	svc := &UpdateService{Installer: in, Verifier: Ed25519Verifier{PublicKey: pub},
		AllowedPackageDir: filepath.Join(root, "updates")}
	res := svc.Apply(p)
	if res.Status != "ok" {
		t.Fatalf("签名包更新应成功：%+v", res)
	}
	if m, _ := readManifest(target); m.Version != "0.0.16" {
		t.Fatalf("版本未变：%s", m.Version)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "data", "marker.txt")); string(got) != "keep" {
		t.Fatal("更新动了数据")
	}
}

func TestUpdateServiceRejectsBadHashBadSigDowngradeNoKey(t *testing.T) {
	root, target, in := installOldForUpdate(t)
	p, pub := signedPackage(t, root, "0.0.16", "v16")
	p.InstallDir = target
	allowed := filepath.Join(root, "updates")

	// 哈希不一致
	bad := p
	bad.SHA256 = strings.Repeat("0", 64)
	svc := &UpdateService{Installer: in, Verifier: Ed25519Verifier{PublicKey: pub}, AllowedPackageDir: allowed}
	if res := svc.Apply(bad); res.Status != "rejected" {
		t.Fatalf("坏哈希应拒绝：%+v", res)
	}
	// 签名无效（换一把钥匙）
	otherPub, _, _ := ed25519.GenerateKey(nil)
	svc.Verifier = Ed25519Verifier{PublicKey: otherPub}
	if res := svc.Apply(p); res.Status != "rejected" {
		t.Fatalf("坏签名应拒绝：%+v", res)
	}
	// 无签名配置：待确认、保留旧版、不静默
	svc.Verifier = nil // DefaultVerifier：未注入公钥/证书
	if res := svc.Apply(p); res.Status != "pending_confirmation" {
		t.Fatalf("无签名配置应待确认：%+v", res)
	}
	// 降级拒绝
	down, downPub := signedPackage(t, root, "0.0.14", "old")
	down.InstallDir = target
	svc.Verifier = Ed25519Verifier{PublicKey: downPub}
	if res := svc.Apply(down); res.Status != "rejected" {
		t.Fatalf("降级应拒绝：%+v", res)
	}
	// 包不在白名单目录
	outside, outPub := signedPackage(t, filepath.Join(root, "elsewhere"), "0.0.16", "v16")
	outside.InstallDir = target
	svc.Verifier = Ed25519Verifier{PublicKey: outPub}
	if res := svc.Apply(outside); res.Status != "rejected" {
		t.Fatalf("白名单外包应拒绝：%+v", res)
	}
	// 全部拒绝后旧版原样
	if m, _ := readManifest(target); m.Version != "0.0.15" {
		t.Fatalf("拒绝后旧版被动了：%s", m.Version)
	}
	if got, _ := os.ReadFile(filepath.Join(target, MainExe)); string(got) != "v15" {
		t.Fatalf("拒绝后主程序被动了：%s", got)
	}
}

func TestUpdateServiceRollbackOnInstallFailure(t *testing.T) {
	root, target, in := installOldForUpdate(t)
	p, pub := signedPackage(t, root, "0.0.16", "v16")
	p.InstallDir = target
	in.FailHook = func(stage string) error {
		if stage == "placed" {
			return errors.New("simulated")
		}
		return nil
	}
	svc := &UpdateService{Installer: in, Verifier: Ed25519Verifier{PublicKey: pub},
		AllowedPackageDir: filepath.Join(root, "updates")}
	res := svc.Apply(p)
	if res.Status != "rolled_back" {
		t.Fatalf("失败应回滚并明示：%+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(target, MainExe)); string(got) != "v15" {
		t.Fatalf("回滚后主程序=%s", got)
	}
}

func TestTaskXMLRestricted(t *testing.T) {
	xml := TaskXML(filepath.Join("C:", "Program Files", "Yanban"))
	for _, want := range []string{"S-1-5-18", "HighestAvailable", "2099-01-01", "AllowStartOnDemand>true", "--update-service", UninstallerExe} {
		if !strings.Contains(xml, want) {
			t.Fatalf("任务 XML 缺 %s", want)
		}
	}
	if strings.Contains(xml, "powershell") || strings.Contains(xml, "cmd.exe") {
		t.Fatal("任务动作不许是任意 shell")
	}
}

func TestAuthenticodeVerifierNoCertRefuses(t *testing.T) {
	v := AuthenticodeVerifier{}
	if err := v.Verify(UpdatePending{}); !errors.Is(err, ErrNoSigningKey) {
		t.Fatalf("无证书必须拒绝：%v", err)
	}
	// 指纹不符拒绝（注入假的系统检查结果，验判定逻辑本身）
	root := t.TempDir()
	pkg := filepath.Join(root, "pkg.exe")
	writeFile(t, pkg, "x")
	sum, _, _ := sha256File(pkg)
	v = AuthenticodeVerifier{Thumbprint: "AA11", Run: func(string) (string, string, error) {
		return "Valid", "BB22", nil
	}}
	if err := v.Verify(UpdatePending{PackagePath: pkg, SHA256: sum}); !errors.Is(err, ErrRejected) {
		t.Fatalf("签名者不符必须拒绝：%v", err)
	}
}

func TestPendingWithUTF8BOMAccepted(t *testing.T) {
	// Windows PowerShell Set-Content -Encoding UTF8 写 BOM，服务必须容忍。
	root, target, in := installOldForUpdate(t)
	p, pub := signedPackage(t, root, "0.0.16", "v16")
	p.InstallDir = target
	raw, _ := json.Marshal(p)
	pendingPath := filepath.Join(root, "update-pending.json")
	resultPath := filepath.Join(root, "update-result.json")
	if err := os.WriteFile(pendingPath, append([]byte{0xEF, 0xBB, 0xBF}, raw...), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &UpdateService{Installer: in, Verifier: Ed25519Verifier{PublicKey: pub},
		AllowedPackageDir: filepath.Join(root, "updates")}
	res, err := RunUpdateService(svc, pendingPath, resultPath)
	if err != nil || res.Status != "ok" {
		t.Fatalf("BOM pending 应正常处理：%+v %v", res, err)
	}
	if _, err := os.Stat(resultPath); err != nil {
		t.Fatal("result 未写回")
	}
}

// 1.3.17：快捷方式失败不回滚整个安装（程序装好 + 明说警告）。
func TestShortcutFailureDoesNotRollbackInstall(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	in.MakeShortcut = func(string, string, string) error { return errors.New("快捷方式被策略拦截（模拟）") }
	res, err := in.Install(testOptions(t, target, "1.3.17", "payload"))
	if err != nil {
		t.Fatalf("快捷方式失败不应让安装失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(target, MainExe)); err != nil {
		t.Fatalf("主程序应已装好：%v", err)
	}
	joined := strings.Join(res.Notes, "\n")
	if !strings.Contains(joined, "快捷方式失败") {
		t.Fatalf("应明说快捷方式警告：%v", res.Notes)
	}
}

// 1.3.17：运行中研伴关不掉 -> ErrAppRunning（退出码 4），旧版原样保留。
func TestCloseRunningFailureBlocksUpgrade(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	if _, err := in.Install(testOptions(t, target, "1.3.16", "old")); err != nil {
		t.Fatal(err)
	}
	in.CloseRunning = func(string) ([]string, error) {
		return nil, errors.New("进程未能关闭（模拟）")
	}
	_, err := in.Install(testOptions(t, target, "1.3.17", "new"))
	if !errors.Is(err, ErrAppRunning) {
		t.Fatalf("应返回 ErrAppRunning，实际 %v", err)
	}
	if exitFor(err) != 4 {
		t.Fatalf("ErrAppRunning 退出码应为 4，实际 %d", exitFor(err))
	}
	raw, _ := os.ReadFile(filepath.Join(target, MainExe))
	if string(raw) != "old" {
		t.Fatalf("关不掉时旧版应原样保留，实际 %q", raw)
	}
}

// 1.3.17：上次失败残留的 .yanban-backup-*/.yanban-staging-* 在重试时清理。
func TestStaleStagingBackupCleanedOnRetry(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	if _, err := in.Install(testOptions(t, target, "1.3.16", "old")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(target, ".yanban-backup-abc", MainExe), "leftover")
	writeFile(t, filepath.Join(target, ".yanban-staging-abc", MainExe), "leftover")
	if _, err := in.Install(testOptions(t, target, "1.3.17", "new")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".yanban-backup-abc", ".yanban-staging-abc"} {
		if _, err := os.Stat(filepath.Join(target, d)); !os.IsNotExist(err) {
			t.Fatalf("残留目录 %s 应被清理", d)
		}
	}
}

// 更新服务以 Uninstall.exe 身份运行、SelfExe 为空时，卸载程序
// 不得被当作过时文件删掉（自删 bug 回归）。
func TestUpdateServicePathKeepsUninstaller(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Yanban")
	in := testInstaller()
	if _, err := in.Install(testOptions(t, target, "1.3.18", "app-v18")); err != nil {
		t.Fatal(err)
	}
	opts := testOptions(t, target, "1.3.19", "app-v19")
	opts.SelfExe = "" // 更新服务路径：不替换自身
	if _, err := in.Install(opts); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(target, UninstallerExe))
	if err != nil || string(raw) != "installer-bytes" {
		t.Fatalf("Uninstall.exe 被删或被改：%q err=%v", raw, err)
	}
	manifest, ok := readManifest(target)
	if !ok || manifest.Version != "1.3.19" {
		t.Fatalf("清单异常：%+v ok=%v", manifest, ok)
	}
	found := false
	for _, f := range manifest.Files {
		if f.Path == UninstallerExe && f.SHA256 != "" && f.Size == int64(len("installer-bytes")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("新清单未记录保留的 Uninstall.exe：%+v", manifest.Files)
	}
}

func TestParseSilentUpdateFlags(t *testing.T) {
	f, err := parseSilentUpdateFlags([]string{"--silent-update", "--target", `C:\Program Files\Yanban`,
		"--scope", "all-users", "--restart", "--result-file", `C:\x\update-result.json`})
	if err != nil || f.target != `C:\Program Files\Yanban` || f.scope != "all-users" || !f.restart ||
		f.resultFile != `C:\x\update-result.json` {
		t.Fatalf("解析异常：%+v err=%v", f, err)
	}
	if _, err := parseSilentUpdateFlags([]string{"--silent-update"}); err == nil {
		t.Fatal("缺 --target 必须报错")
	}
	if _, err := parseSilentUpdateFlags([]string{"--silent-update", "--target", "x", "--bogus"}); err == nil {
		t.Fatal("未知参数必须报错")
	}
}
