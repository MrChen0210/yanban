//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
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
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW：全程无黑框
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// platformMakeShortcut 真 .lnk（IShellLink COM 直调）。
// 1.3.16 用 powershell -ExecutionPolicy Bypass + WScript.Shell 创建快捷方式，
// 未签名安装核心 spawn PowerShell 是杀软启发式拦截的典型触发面（真机核心
// 被杀、向导只看到代码 -1 且无日志）；1.3.17 起安装路径不再 spawn PowerShell。
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	ole32            = syscall.NewLazyDLL("ole32.dll")
	coInitializeEx   = ole32.NewProc("CoInitializeEx")
	coUninitialize   = ole32.NewProc("CoUninitialize")
	coCreateInstance = ole32.NewProc("CoCreateInstance")
	clsidShellLink   = guid{0x00021401, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIShellLinkW   = guid{0x000214F9, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidIPersistFile  = guid{0x0000010B, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// comCall 调用 COM 接口虚表第 idx 个方法，返回 HRESULT。
func comCall(this unsafe.Pointer, idx int, args ...uintptr) uintptr {
	vtable := *(*unsafe.Pointer)(this)
	method := *(*uintptr)(unsafe.Add(vtable, uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	all := append([]uintptr{uintptr(this)}, args...)
	r, _, _ := syscall.SyscallN(method, all...)
	return r
}

func comRelease(this unsafe.Pointer) {
	if this != nil {
		comCall(this, 2) // IUnknown::Release
	}
}

func platformMakeShortcut(linkPath, targetExe, workDir string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	// COINIT_APARTMENTTHREADED=2；RPC_E_CHANGED_MODE 时沿用已有套间。
	hr, _, _ := coInitializeEx.Call(0, 2)
	initialized := hr == 0 || hr == 1 // S_OK / S_FALSE
	if initialized {
		defer coUninitialize.Call()
	}
	var link unsafe.Pointer
	hr, _, _ = coCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&link)))
	if hr != 0 || link == nil {
		return fmt.Errorf("创建快捷方式失败：CoCreateInstance ShellLink HRESULT 0x%08X", uint32(hr))
	}
	defer comRelease(link)
	// IShellLinkW 虚表：SetDescription=7 SetWorkingDirectory=9 SetIconLocation=17 SetPath=20
	setStr := func(idx int, v string) error {
		p, err := syscall.UTF16PtrFromString(v)
		if err != nil {
			return err
		}
		if r := comCall(link, idx, uintptr(unsafe.Pointer(p))); r != 0 {
			return fmt.Errorf("快捷方式设置失败（方法 %d）：HRESULT 0x%08X", idx, uint32(r))
		}
		return nil
	}
	if err := setStr(20, targetExe); err != nil {
		return err
	}
	if err := setStr(9, workDir); err != nil {
		return err
	}
	if err := setStr(7, ProductName); err != nil {
		return err
	}
	if p, err := syscall.UTF16PtrFromString(targetExe); err == nil {
		comCall(link, 17, uintptr(unsafe.Pointer(p)), 0) // 图标失败不致命
	}
	var persist unsafe.Pointer
	if r := comCall(link, 0, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&persist))); r != 0 || persist == nil {
		return fmt.Errorf("创建快捷方式失败：IPersistFile HRESULT 0x%08X", uint32(r))
	}
	defer comRelease(persist)
	lp, err := syscall.UTF16PtrFromString(linkPath)
	if err != nil {
		return err
	}
	// IPersistFile::Save=6
	if r := comCall(persist, 6, uintptr(unsafe.Pointer(lp)), 1); r != 0 {
		return fmt.Errorf("保存快捷方式 %s 失败：HRESULT 0x%08X", linkPath, uint32(r))
	}
	if _, err := os.Stat(linkPath); err != nil {
		return fmt.Errorf("快捷方式未生成：%s", linkPath)
	}
	return nil
}

func runHidden(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW：全程无黑框
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// 注册表直调 advapi32（1.3.16 每写一个值 spawn 一次 reg.exe，共 10 次；
// 减少未签名核心的子进程 spawn 面，降低被杀软拦截概率）。
var (
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	regCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	regSetValueExW  = advapi32.NewProc("RegSetValueExW")
	regDeleteTreeW  = advapi32.NewProc("RegDeleteTreeW")
	regCloseKey     = advapi32.NewProc("RegCloseKey")
)

const (
	hkeyCurrentUser  = uintptr(0x80000001)
	hkeyLocalMachine = uintptr(0x80000002)
	keySetValue      = 0x0002
	regSZ            = 1
	regDWORD         = 4
)

func registryHiveHandle(scope Scope) uintptr {
	if scope == ScopeAllUsers {
		return hkeyLocalMachine
	}
	return hkeyCurrentUser
}

func registrySubKey(suffix string) string {
	return `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + suffix
}

func platformWriteRegistry(scope Scope, suffix, target, version string, sizeKB int64) error {
	sub, err := syscall.UTF16PtrFromString(registrySubKey(suffix))
	if err != nil {
		return err
	}
	var key uintptr
	var disp uint32
	r, _, _ := regCreateKeyExW.Call(registryHiveHandle(scope), uintptr(unsafe.Pointer(sub)),
		0, 0, 0, keySetValue, 0, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disp)))
	if r != 0 {
		return fmt.Errorf("打开卸载注册表项失败：错误码 %d", r)
	}
	defer regCloseKey.Call(key)
	uninstall := fmt.Sprintf(`"%s" --uninstall --target "%s"`, filepath.Join(target, UninstallerExe), target)
	strValues := [][2]string{
		{"DisplayName", ProductName},
		{"DisplayVersion", version},
		{"Publisher", ProductName},
		{"InstallLocation", target},
		{"DisplayIcon", filepath.Join(target, MainExe)},
		{"UninstallString", uninstall},
		{"QuietUninstallString", uninstall + " --silent --keep-data"},
	}
	for _, v := range strValues {
		name, _ := syscall.UTF16PtrFromString(v[0])
		data, _ := syscall.UTF16FromString(v[1])
		r, _, _ := regSetValueExW.Call(key, uintptr(unsafe.Pointer(name)), 0, regSZ,
			uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
		if r != 0 {
			return fmt.Errorf("写注册表 %s 失败：错误码 %d", v[0], r)
		}
	}
	dwords := [][2]any{{"EstimatedSize", uint32(sizeKB)}, {"NoModify", uint32(1)}, {"NoRepair", uint32(1)}}
	for _, v := range dwords {
		name, _ := syscall.UTF16PtrFromString(v[0].(string))
		val := v[1].(uint32)
		r, _, _ := regSetValueExW.Call(key, uintptr(unsafe.Pointer(name)), 0, regDWORD,
			uintptr(unsafe.Pointer(&val)), 4)
		if r != 0 {
			return fmt.Errorf("写注册表 %s 失败：错误码 %d", v[0], r)
		}
	}
	return nil
}

func platformDeleteRegistry(scope Scope, suffix string) error {
	sub, err := syscall.UTF16PtrFromString(registrySubKey(suffix))
	if err != nil {
		return err
	}
	r, _, _ := regDeleteTreeW.Call(registryHiveHandle(scope), uintptr(unsafe.Pointer(sub)))
	if r != 0 {
		return fmt.Errorf("删除卸载注册表项失败：错误码 %d", r)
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

// ---- 卸载确认/完成弹窗（双击 Uninstall.exe 与系统设置卸载都要有反馈，
// 不能无声退出；--silent 时不弹）----

var messageBoxW = user32MessageBox()

func user32MessageBox() *syscall.LazyProc {
	return syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
}

func platformMessageBox(title, text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	r, _, _ := messageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}

// platformConfirmUninstall 弹确认框，用户点「是」返回 true。
func platformConfirmUninstall() bool {
	const mbYesNo, mbIconQuestion, mbSetForeground, idYes = 0x04, 0x20, 0x10000, 6
	return platformMessageBox("卸载研伴",
		"确定要卸载研伴吗？\n\n程序文件将被删除，项目和设置数据会保留，重新安装后可继续使用。",
		mbYesNo|mbIconQuestion|mbSetForeground) == idYes
}

// platformNotify 弹完成/结果提示框。
func platformNotify(title, text string) {
	const mbOK, mbIconInfo, mbSetForeground = 0x00, 0x40, 0x10000
	platformMessageBox(title, text, mbOK|mbIconInfo|mbSetForeground)
}

// platformQueueSelfRemoval 运行中的 Uninstall.exe 自身删除排队。
// 1.3.21 改：不再 spawn 隐藏 PowerShell 轮询删文件（安全中心启发式典型
// 触发面：未签名程序+隐藏脚本+自删）。改用系统标准 MoveFileEx
// MOVEFILE_DELAY_UNTIL_REBOOT，下次重启时由系统删除；目录同法排队
// （重启时若目录已空则一并删）。无子进程、无隐藏窗口、无脚本。
var moveFileExW = kernel32.NewProc("MoveFileExW")

func platformQueueSelfRemoval(path string) error {
	const movefileDelayUntilReboot = 0x4
	queue := func(target string) error {
		p, err := syscall.UTF16PtrFromString(target)
		if err != nil {
			return err
		}
		r, _, e := moveFileExW.Call(uintptr(unsafe.Pointer(p)), 0, movefileDelayUntilReboot)
		if r == 0 {
			return e
		}
		return nil
	}
	if err := queue(path); err != nil {
		return err
	}
	_ = queue(filepath.Dir(path)) // 目录非空则重启时保留，不强删
	return nil
}

// ---- 关闭目标目录里运行中的研伴（覆盖升级/卸载前）----

var (
	createToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	process32FirstW          = kernel32.NewProc("Process32FirstW")
	process32NextW           = kernel32.NewProc("Process32NextW")
	openProcess              = kernel32.NewProc("OpenProcess")
	queryFullProcessImage    = kernel32.NewProc("QueryFullProcessImageNameW")
	getExitCodeProcess       = kernel32.NewProc("GetExitCodeProcess")
	terminateProcess         = kernel32.NewProc("TerminateProcess")
	closeHandle              = kernel32.NewProc("CloseHandle")
	user32                   = syscall.NewLazyDLL("user32.dll")
	enumWindows              = user32.NewProc("EnumWindows")
	getWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	postMessageW             = user32.NewProc("PostMessageW")
)

type processEntry32W struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriorityClass   int32
	Flags           uint32
	ExeFile         [260]uint16
}

type runningProc struct {
	pid  uint32
	path string
}

// processesUnderTarget 列出镜像路径在目标目录内、且不是自身的进程。
func processesUnderTarget(target string) []runningProc {
	snap, _, _ := createToolhelp32Snapshot.Call(0x2, 0) // TH32CS_SNAPPROCESS
	if snap == uintptr(^uintptr(0)) || snap == 0 {
		return nil
	}
	defer closeHandle.Call(snap)
	prefix := strings.ToLower(filepath.Clean(target)) + string(filepath.Separator)
	self := uint32(os.Getpid())
	var out []runningProc
	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))
	r, _, _ := process32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for r != 0 {
		pid := entry.ProcessID
		if pid != 0 && pid != self {
			if path := processImagePath(pid); path != "" &&
				strings.HasPrefix(strings.ToLower(filepath.Clean(path)), prefix) {
				out = append(out, runningProc{pid: pid, path: path})
			}
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		r, _, _ = process32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return out
}

func processImagePath(pid uint32) string {
	const processQueryLimited = 0x1000
	h, _, _ := openProcess.Call(processQueryLimited, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer closeHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := queryFullProcessImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

func processAlive(pid uint32) bool {
	const processQueryLimited = 0x1000
	h, _, _ := openProcess.Call(processQueryLimited, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer closeHandle.Call(h)
	var code uint32
	r, _, _ := getExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	return r != 0 && code == 259 // STILL_ACTIVE
}

// closeWindowsOf 给该进程的顶层窗口发 WM_CLOSE（优雅退出，给应用保存机会）。
func closeWindowsOf(pid uint32) {
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wpid uint32
		getWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if wpid == pid {
			postMessageW.Call(hwnd, 0x0010, 0, 0) // WM_CLOSE
		}
		return 1
	})
	enumWindows.Call(cb, 0)
}

func waitGone(pids []uint32, timeout time.Duration) []uint32 {
	deadline := time.Now().Add(timeout)
	for {
		var alive []uint32
		for _, pid := range pids {
			if processAlive(pid) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 || time.Now().After(deadline) {
			return alive
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// platformCloseRunning 先 WM_CLOSE 等 6 秒，再 TerminateProcess 等 3 秒；
// 仍关不掉返回错误（退出码 4，向导提示手动退出后重试），不带病覆盖。
func platformCloseRunning(target string) ([]string, error) {
	procs := processesUnderTarget(target)
	if len(procs) == 0 {
		return nil, nil
	}
	var pids []uint32
	byPID := map[uint32]string{}
	for _, p := range procs {
		pids = append(pids, p.pid)
		byPID[p.pid] = p.path
		closeWindowsOf(p.pid)
	}
	alive := waitGone(pids, 6*time.Second)
	if len(alive) > 0 {
		const processTerminate = 0x0001
		for _, pid := range alive {
			if h, _, _ := openProcess.Call(processTerminate, 0, uintptr(pid)); h != 0 {
				terminateProcess.Call(h, 0)
				closeHandle.Call(h)
			}
		}
		alive = waitGone(alive, 3*time.Second)
	}
	aliveSet := map[uint32]bool{}
	for _, pid := range alive {
		aliveSet[pid] = true
	}
	var closed []string
	for _, p := range procs {
		if !aliveSet[p.pid] {
			closed = append(closed, fmt.Sprintf("%s (PID %d)", p.path, p.pid))
		}
	}
	if len(alive) > 0 {
		var names []string
		for _, pid := range alive {
			names = append(names, fmt.Sprintf("%s (PID %d)", byPID[pid], pid))
		}
		return closed, fmt.Errorf("以下进程未能关闭：%s", strings.Join(names, "、"))
	}
	return closed, nil
}

// platformLaunchApp 分离启动主程序（静默更新装完自动重启/失败重开旧版），
// 无黑框，setup 退出不牵连新进程。
func platformLaunchApp(exe string) error {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000200 | 0x00000008, // CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS
	}
	return cmd.Start()
}
