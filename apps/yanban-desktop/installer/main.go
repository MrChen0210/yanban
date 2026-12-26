// 研伴安装器命令行入口。同一程序三种身份：
//   - 安装器：plan / install / scopes
//   - 卸载程序（装入为 Uninstall.exe）：--uninstall
//   - 受限更新服务（计划任务激活）：--update-service
//
// 退出码：0 成功；2 陌生目录拦截；3 需要管理员确认/待确认；
// 4 研伴正在运行且未能自动关闭（手动退出后重试）；1 其他失败。
// 本核心从不返回 -1：向导若显示代码 -1，说明核心进程被外部终止
// （如杀软拦截未签名程序），不是核心正常报错；NSIS ExecWait 启动失败时
// 退出码变量为空并置错误标志，向导单独处理。失败原因见日志文件
// %TEMP%\yanban-install.log 与同目录 yanban-install-error.txt。
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	// 旧版注册表/计划任务的调用形式兼容。
	for _, a := range args {
		if a == "--silent-update" {
			return runSilentUpdate(args)
		}
		if a == "--uninstall" {
			return cmdUninstall(removeArg(args, "--uninstall"))
		}
		if a == "--update-service" {
			return cmdUpdateService(removeArg(args, "--update-service"))
		}
	}
	if len(args) == 0 {
		if hasEmbeddedPayload() {
			return runEmbeddedSetup()
		}
		// 双击 Uninstall.exe：直接走卸载（带确认弹窗），不能无声退出。
		if self, err := os.Executable(); err == nil &&
			strings.EqualFold(filepath.Base(self), UninstallerExe) {
			return cmdUninstall(nil)
		}
		usage()
		return 1
	}
	switch args[0] {
	case "scopes":
		return cmdScopes(args[1:])
	case "plan":
		return cmdPlan(args[1:])
	case "install":
		return cmdInstall(args[1:])
	case "uninstall":
		return cmdUninstall(args[1:])
	case "update-apply":
		return cmdUpdateApply(args[1:])
	case "update-service":
		return cmdUpdateService(args[1:])
	case "task-xml":
		return cmdTaskXML(args[1:])
	default:
		usage()
		return 1
	}
}

func usage() {
	fmt.Println(`研伴安装器
  scopes                          列出安装范围（所有用户默认在上）
  plan    --payload <exe> --version <x.y.z> [--scope all-users|current-user] [--target <目录>] [--json]
  install --payload <exe> --version <x.y.z> [--scope ...] [--target <目录>]
          [--desktop=true] [--start=true] [--register-update-task] [--json]
          [--log-file <路径>] 目标已有研伴时自动覆盖升级（保留数据，先自动
          关闭运行中的研伴）；陌生非空目录拦截。日志默认在 TEMP 目录 yanban-install.log。
  uninstall --target <目录> [--delete-data] [--json]
          默认保留项目/设置数据并明示路径；--delete-data 才删。
  update-apply --pending <json> [--pubkey <hex>] [--json]
  update-service [--pending <json>] [--result <json>]
  task-xml --target <目录>        打印受限更新计划任务 XML（不注册）`)
}

func removeArg(args []string, drop string) []string {
	out := args[:0:0]
	for _, a := range args {
		if a != drop {
			out = append(out, a)
		}
	}
	return out
}

func emit(jsonOut bool, v any, human func()) {
	if jsonOut {
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(raw))
		return
	}
	human()
}

func exitFor(err error) int {
	switch {
	case errors.Is(err, ErrStrangerDir):
		return 2
	case errors.Is(err, ErrNeedsAdmin):
		return 3
	case errors.Is(err, ErrAppRunning):
		return 4
	default:
		return 1
	}
}

type installFlags struct {
	scope, target, payload, version string
	desktop, start                  bool
	desktopDir, startDir            string
	dataDir                         string
	noRegistry                      bool
	registrySuffix                  string
	registerTask                    bool
	taskName                        string
	noSelf                          bool
	keepRunning                     bool
	restart                         bool
	resultFile                      string
	logFile                         string
	jsonOut                         bool
	extra                           multiFlag
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func parseInstallFlags(args []string) (installFlags, error) {
	var f installFlags
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.StringVar(&f.scope, "scope", string(ScopeAllUsers), "all-users（默认，所有用户）| current-user（仅为我）")
	fs.StringVar(&f.target, "target", "", "安装目录（空则按范围默认）")
	fs.StringVar(&f.payload, "payload", "", "主程序 exe 路径")
	fs.StringVar(&f.version, "version", "", "版本号 x.y.z")
	fs.BoolVar(&f.desktop, "desktop", true, "桌面快捷方式")
	fs.BoolVar(&f.start, "start", true, "开始菜单快捷方式")
	fs.StringVar(&f.desktopDir, "desktop-dir", "", "快捷方式目录覆盖（测试）")
	fs.StringVar(&f.startDir, "start-dir", "", "开始菜单目录覆盖（测试）")
	fs.StringVar(&f.dataDir, "data-dir", "", "数据目录覆盖（测试，明示保留用）")
	fs.BoolVar(&f.noRegistry, "no-registry", false, "不写卸载注册表")
	fs.StringVar(&f.registrySuffix, "registry-suffix", "", "卸载注册表键名覆盖（测试）")
	fs.BoolVar(&f.registerTask, "register-update-task", false, "注册受限更新服务（仅所有用户档，需管理员）")
	fs.StringVar(&f.taskName, "update-task-name", "", "更新任务名覆盖（测试）")
	fs.BoolVar(&f.noSelf, "no-self", false, "不把自身装为 Uninstall.exe")
	fs.BoolVar(&f.keepRunning, "keep-running", false, "不自动关闭运行中的研伴（测试）")
	fs.BoolVar(&f.restart, "restart", false, "装完自动重启研伴（差分更新用）")
	fs.StringVar(&f.resultFile, "result-file", "", "更新结果 JSON 路径（差分更新用）")
	fs.StringVar(&f.logFile, "log-file", "", "安装日志路径（空则 %TEMP%\\yanban-install.log）")
	fs.BoolVar(&f.jsonOut, "json", false, "JSON 输出")
	fs.Var(&f.extra, "extra-file", "额外程序文件 src=相对路径，可重复")
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	return f, nil
}

func (f installFlags) options() (InstallOptions, error) {
	scope, err := ParseScope(f.scope)
	if err != nil {
		return InstallOptions{}, err
	}
	o := InstallOptions{
		Scope: scope, Target: f.target, Version: f.version, Payload: f.payload,
		DesktopShortcut: f.desktop, StartShortcut: f.start,
		DesktopDir: f.desktopDir, StartDir: f.startDir,
		NoRegistry:     f.noRegistry || runtime.GOOS != "windows",
		RegistrySuffix: f.registrySuffix, RegisterUpdateTask: f.registerTask,
		UpdateTaskName: f.taskName, KeepRunning: f.keepRunning, LogPath: f.logFile,
	}
	if f.dataDir != "" {
		o.DataDirs = []string{f.dataDir}
	}
	if !f.noSelf {
		if self, err := os.Executable(); err == nil {
			o.SelfExe = self
		}
	}
	for _, e := range f.extra {
		src, rel, ok := strings.Cut(e, "=")
		if !ok {
			return o, fmt.Errorf("--extra-file 需 src=相对路径：%s", e)
		}
		o.ExtraFiles = append(o.ExtraFiles, PayloadFile{Source: src, Rel: rel})
	}
	return o, nil
}

func cmdScopes(args []string) int {
	jsonOut := len(args) > 0 && args[0] == "--json"
	opts := ScopeOptions()
	emit(jsonOut, opts, func() {
		for _, o := range opts {
			mark := ""
			if o.Default {
				mark = "（默认）"
			}
			admin := ""
			if o.RequiresAdmin {
				admin = "，需管理员确认一次，之后更新走受限更新服务不反复弹"
			}
			fmt.Printf("%s%s：%s%s\n", o.Label, mark, o.DefaultTarget, admin)
		}
	})
	return 0
}

func cmdPlan(args []string) int {
	f, err := parseInstallFlags(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	o, err := f.options()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	plan, err := NewInstaller().Plan(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFor(err)
	}
	emit(f.jsonOut, plan, func() {
		fmt.Printf("安装范围：%s\n目标目录：%s\n判定：%s\n", plan.Scope, plan.Target, plan.Classification.Reason)
		if plan.Classification.ExistingVersion != "" {
			fmt.Printf("现有版本：%s -> 新版本：%s（覆盖升级）\n", plan.Classification.ExistingVersion, plan.Version)
		}
		fmt.Printf("需要空间：%s；目标磁盘可用：%s（真实读取）\n", plan.RequiredHuman, plan.AvailableHuman)
		fmt.Printf("数据目录（升级保留）：%s\n", strings.Join(plan.DataDirs, "、"))
	})
	if plan.Action == "blocked" {
		return 2
	}
	if !plan.EnoughSpace {
		return 1
	}
	return 0
}

func cmdInstall(args []string) (code int) {
	f, err := parseInstallFlags(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	o, err := f.options()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// 全程日志（1.3.17）：进程被杀/崩溃时已写日志不丢，向导弹窗给日志路径。
	logger := openInstallLog(f.logFile)
	defer logger.close()
	logger.clearSummary()
	logger.logf("==== 安装核心启动：install %s", strings.Join(args, " "))
	defer func() {
		if r := recover(); r != nil {
			logger.fail(fmt.Errorf("安装核心内部错误：%v", r))
			fmt.Fprintln(os.Stderr, "安装未完成：内部错误，详见日志 "+logger.path)
			code = 1
		}
	}()
	inst := NewInstaller()
	inst.Logf = logger.logf
	prev := ClassifyTarget(o.Target).ExistingVersion
	res, err := inst.Install(o)
	if err != nil {
		logger.fail(err)
		if f.resultFile != "" {
			writeSilentResult(f.resultFile, UpdateResult{Status: "failed", Version: o.Version, Previous: prev,
				Reason: "更新没装上，旧版本已保留：" + err.Error(), At: timeNowRFC3339()})
		}
		if f.restart && prev != "" {
			_ = platformLaunchApp(filepath.Join(o.Target, MainExe))
		}
		fmt.Fprintln(os.Stderr, "安装未完成："+err.Error())
		fmt.Fprintln(os.Stderr, "日志："+logger.path)
		return exitFor(err)
	}
	if f.resultFile != "" {
		writeSilentResult(f.resultFile, UpdateResult{Status: "ok", Version: o.Version, Previous: prev,
			Reason: fmt.Sprintf("已从 %s 更新到 %s，项目和设置已保留", prev, o.Version), At: timeNowRFC3339()})
	}
	if f.restart {
		if err := platformLaunchApp(filepath.Join(o.Target, MainExe)); err != nil {
			logger.logf("警告：自动重启失败：%v", err)
		}
	}
	logger.clearSummary()
	emit(f.jsonOut, res, func() {
		if res.Action == "upgrade" {
			fmt.Printf("覆盖升级完成：%s -> %s（%s）\n", res.PreviousVersion, res.Version, res.Target)
		} else {
			fmt.Printf("安装完成：研伴 %s（%s）\n", res.Version, res.Target)
		}
		for _, n := range res.Notes {
			fmt.Println(n)
		}
	})
	return 0
}

func cmdUninstall(args []string) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	target := fs.String("target", "", "安装目录")
	deleteData := fs.Bool("delete-data", false, "同时删除项目和设置数据（默认保留）")
	keepData := fs.Bool("keep-data", false, "保留数据（默认行为，兼容旧版 QuietUninstallString）")
	silent := fs.Bool("silent", false, "静默（兼容旧版）")
	dataDir := fs.String("data-dir", "", "数据目录覆盖（测试）")
	registrySuffix := fs.String("registry-suffix", "", "卸载注册表键名覆盖（测试）")
	taskName := fs.String("update-task-name", "", "更新任务名覆盖（测试）")
	noRegistry := fs.Bool("no-registry", false, "不删卸载注册表")
	jsonOut := fs.Bool("json", false, "JSON 输出")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	interactive := !*silent && !*jsonOut
	if interactive && !platformConfirmUninstall() {
		fmt.Println("已取消卸载，什么都没有删除。")
		return 0
	}
	if *target == "" {
		// 作为 Uninstall.exe 运行时，安装目录即自身所在目录。
		if self, err := os.Executable(); err == nil {
			*target = filepath.Dir(self)
		}
	}
	o := UninstallOptions{
		Target: *target, DeleteData: *deleteData && !*keepData,
		RegistrySuffix: *registrySuffix, UpdateTaskName: *taskName,
		NoRegistry: *noRegistry || runtime.GOOS != "windows",
	}
	if *dataDir != "" {
		o.DataDirs = []string{*dataDir}
	}
	logger := openInstallLog("")
	defer logger.close()
	logger.logf("==== 安装核心启动：uninstall %s", strings.Join(args, " "))
	inst := NewInstaller()
	inst.Logf = logger.logf
	res, err := inst.Uninstall(o)
	if err != nil {
		logger.fail(err)
		fmt.Fprintln(os.Stderr, "卸载未完成："+err.Error())
		if interactive {
			platformNotify("卸载研伴", "卸载未完成："+err.Error()+"\n\n日志："+logger.path)
		}
		return exitFor(err)
	}
	if interactive {
		msg := "研伴已卸载。"
		if len(res.KeptData) > 0 {
			msg += "\n\n项目和设置数据已保留在：\n" + strings.Join(res.KeptData, "\n") +
				"\n重新安装研伴后可继续使用。"
		}
		platformNotify("卸载研伴", msg)
	}
	emit(*jsonOut, res, func() {
		fmt.Printf("卸载完成：已删除程序文件 %d 个、快捷方式 %d 个\n", len(res.RemovedFiles), len(res.RemovedLinks))
		if len(res.KeptData) > 0 {
			fmt.Println("已保留项目/设置数据：" + strings.Join(res.KeptData, "、"))
		}
		if len(res.DeletedData) > 0 {
			fmt.Println("已删除数据：" + strings.Join(res.DeletedData, "、"))
		}
		for _, n := range res.Notes {
			fmt.Println(n)
		}
	})
	return 0
}

func updateServiceFromFlags(pubkeyHex, allowedDir string) (*UpdateService, error) {
	svc := &UpdateService{Installer: NewInstaller(), AllowedPackageDir: allowedDir}
	if pubkeyHex != "" {
		raw, err := hex.DecodeString(pubkeyHex)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("--pubkey 不是有效的 Ed25519 公钥（64 位 hex）")
		}
		svc.Verifier = Ed25519Verifier{PublicKey: ed25519.PublicKey(raw)}
	}
	return svc, nil
}

func cmdUpdateApply(args []string) int {
	fs := flag.NewFlagSet("update-apply", flag.ContinueOnError)
	pending := fs.String("pending", "", "更新请求 JSON 路径")
	pubkey := fs.String("pubkey", "", "Ed25519 公钥 hex（测试/注入）")
	allowed := fs.String("allowed-package-dir", "", "更新包白名单目录")
	jsonOut := fs.Bool("json", false, "JSON 输出")
	if err := fs.Parse(args); err != nil || *pending == "" {
		fmt.Fprintln(os.Stderr, "需要 --pending <json>")
		return 1
	}
	svc, err := updateServiceFromFlags(*pubkey, *allowed)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	raw, err := os.ReadFile(*pending)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var p UpdatePending
	if json.Unmarshal(trimBOM(raw), &p) != nil {
		fmt.Fprintln(os.Stderr, "更新请求格式无效，已保留旧版本")
		return 1
	}
	res := svc.Apply(p)
	emit(*jsonOut, res, func() { fmt.Printf("%s：%s\n", res.Status, res.Reason) })
	switch res.Status {
	case "ok":
		return 0
	case "pending_confirmation":
		return 3
	default:
		return 1
	}
}

func cmdUpdateService(args []string) int {
	fs := flag.NewFlagSet("update-service", flag.ContinueOnError)
	pending := fs.String("pending", filepath.Join(UpdateDataDir(), "update-pending.json"), "待处理请求")
	result := fs.String("result", filepath.Join(UpdateDataDir(), "update-result.json"), "结果写回")
	pubkey := fs.String("pubkey", "", "Ed25519 公钥 hex（测试/注入）")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	svc, err := updateServiceFromFlags(*pubkey, filepath.Join(UpdateDataDir(), "updates"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res, err := RunUpdateService(svc, *pending, *result)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("%s：%s\n", res.Status, res.Reason)
	if res.Status == "ok" {
		return 0
	}
	if res.Status == "pending_confirmation" {
		return 3
	}
	return 1
}

func cmdTaskXML(args []string) int {
	fs := flag.NewFlagSet("task-xml", flag.ContinueOnError)
	target := fs.String("target", DefaultTarget(ScopeAllUsers), "安装目录")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print(TaskXML(*target))
	return 0
}
