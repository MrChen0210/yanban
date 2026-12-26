//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
	shell32             = syscall.NewLazyDLL("shell32.dll")
	isUserAnAdmin       = shell32.NewProc("IsUserAnAdmin")
)

func platformFreeSpace(dir string) (int64, error) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var available, total, free uint64
	r, _, e := getDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if r == 0 {
		return 0, e
	}
	return int64(available), nil
}

func platformIsAdmin() bool {
	r, _, _ := isUserAnAdmin.Call()
	return r != 0
}

func shortcutExt() string { return ".lnk" }

func defaultDesktopDir(scope Scope) string {
	if scope == ScopeAllUsers {
		if v := os.Getenv("PUBLIC"); v != "" {
			return filepath.Join(v, "Desktop")
		}
		return `C:\Users\Public\Desktop`
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Desktop")
}

func defaultStartDir(scope Scope) string {
	if scope == ScopeAllUsers {
		if v := os.Getenv("ProgramData"); v != "" {
			return filepath.Join(v, "Microsoft", "Windows", "Start Menu", "Programs")
		}
		return `C:\ProgramData\Microsoft\Windows\Start Menu\Programs`
	}
	if v := os.Getenv("APPDATA"); v != "" {
		return filepath.Join(v, "Microsoft", "Windows", "Start Menu", "Programs")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs")
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func runPowerShell(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// platformMakeShortcut 真 .lnk（WScript.Shell），指向主程序。
func platformMakeShortcut(linkPath, targetExe, workDir string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	script := fmt.Sprintf(
		"$s=(New-Object -ComObject WScript.Shell).CreateShortcut(%s);$s.TargetPath=%s;$s.WorkingDirectory=%s;$s.IconLocation=%s;$s.Description='研伴';$s.Save()",
		psQuote(linkPath), psQuote(targetExe), psQuote(workDir), psQuote(targetExe+",0"))
	out, err := runPowerShell(script)
	if err != nil {
		return fmt.Errorf("创建快捷方式失败：%v %s", err, out)
	}
	if _, err := os.Stat(linkPath); err != nil {
		return fmt.Errorf("快捷方式未生成：%s", linkPath)
	}
	return nil
}

func registryHive(scope Scope) string {
	if scope == ScopeAllUsers {
		return "HKLM"
	}
	return "HKCU"
}

func registryKey(scope Scope, suffix string) string {
	return registryHive(scope) + `\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + suffix
}

func runHidden(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func platformWriteRegistry(scope Scope, suffix, target, version string, sizeKB int64) error {
	key := registryKey(scope, suffix)
	uninstall := fmt.Sprintf(`"%s" --uninstall --target "%s"`, filepath.Join(target, UninstallerExe), target)
	values := [][3]string{
		{"DisplayName", "REG_SZ", ProductName},
		{"DisplayVersion", "REG_SZ", version},
		{"Publisher", "REG_SZ", ProductName},
		{"InstallLocation", "REG_SZ", target},
		{"DisplayIcon", "REG_SZ", filepath.Join(target, MainExe)},
		{"UninstallString", "REG_SZ", uninstall},
		{"QuietUninstallString", "REG_SZ", uninstall + " --silent --keep-data"},
		{"EstimatedSize", "REG_DWORD", fmt.Sprint(sizeKB)},
		{"NoModify", "REG_DWORD", "1"},
		{"NoRepair", "REG_DWORD", "1"},
	}
	for _, v := range values {
		out, err := runHidden("reg.exe", "add", key, "/v", v[0], "/t", v[1], "/d", v[2], "/f")
		if err != nil {
			return fmt.Errorf("reg add %s 失败：%v %s", v[0], err, out)
		}
	}
	return nil
}

func platformDeleteRegistry(scope Scope, suffix string) error {
	out, err := runHidden("reg.exe", "delete", registryKey(scope, suffix), "/f")
	if err != nil {
		return fmt.Errorf("reg delete 失败：%v %s", err, out)
	}
	return nil
}

// platformRegisterTask 首次授权注册受限更新任务（XML 方式，UTF-16）。
// 仅所有用户档安装时由管理员授权那一次调用；未在隔离验收中真注册。
func platformRegisterTask(name, target string) error {
	data := UpdateDataDir()
	updates := filepath.Join(data, "updates")
	if err := os.MkdirAll(updates, 0o755); err != nil {
		return err
	}
	// 普通用户需能写 pending 与更新包；服务执行前仍做白名单+验签。
	_, _ = runHidden("icacls.exe", data, "/grant", `BUILTIN\Users:(OI)(CI)M`, "/T", "/Q")
	xml := TaskXML(target)
	units := utf16.Encode([]rune(xml))
	buf := make([]byte, 2+len(units)*2)
	buf[0], buf[1] = 0xFF, 0xFE
	for i, u := range units {
		buf[2+i*2] = byte(u)
		buf[3+i*2] = byte(u >> 8)
	}
	xmlPath := filepath.Join(updates, "update-task.xml")
	if err := os.WriteFile(xmlPath, buf, 0o644); err != nil {
		return err
	}
	defer os.Remove(xmlPath)
	out, err := runHidden("schtasks.exe", "/create", "/tn", name, "/xml", xmlPath, "/f")
	if err != nil {
		return fmt.Errorf("schtasks 注册更新任务失败：%v %s", err, out)
	}
	return nil
}

func platformDeleteTask(name string) error {
	out, err := runHidden("schtasks.exe", "/delete", "/tn", name, "/f")
	if err != nil {
		return fmt.Errorf("schtasks 删除更新任务失败：%v %s", err, out)
	}
	return nil
}

// platformAuthenticode 真调用系统签名检查（现无证书，未验）。
func platformAuthenticode(packagePath string) (string, string, error) {
	script := fmt.Sprintf(
		"$s=Get-AuthenticodeSignature -LiteralPath %s; Write-Output $s.Status; if($s.SignerCertificate){Write-Output $s.SignerCertificate.Thumbprint}",
		psQuote(packagePath))
	out, err := runPowerShell(script)
	if err != nil {
		return "", "", fmt.Errorf("%v %s", err, out)
	}
	lines := strings.Split(out, "\n")
	status := strings.TrimSpace(lines[0])
	thumb := ""
	if len(lines) > 1 {
		thumb = strings.TrimSpace(lines[1])
	}
	return status, thumb, nil
}

// platformQueueSelfRemoval 运行中的 Uninstall.exe 退出后自删（同旧版做法）。
func platformQueueSelfRemoval(path string) error {
	dir := filepath.Dir(path)
	script := fmt.Sprintf(
		"$end=[DateTime]::UtcNow.AddSeconds(90);$f=%s;while([DateTime]::UtcNow -lt $end){try{[IO.File]::Delete($f);break}catch{Start-Sleep -Milliseconds 250}};try{[IO.Directory]::Delete(%s,$false)}catch{}",
		psQuote(path), psQuote(dir))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}
