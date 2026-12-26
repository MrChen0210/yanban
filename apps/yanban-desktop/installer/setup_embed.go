// 自包含安装包入口：构建正式 setup 时把主程序 exe 写入 payload.bin 一并嵌入，
// 双击无参数运行即进入安装（选范围，默认所有用户在上）。
// 仓库内的 payload.bin 为空占位，源码构建的安装器仍走命令行 --payload。
package main

import (
	"bufio"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed payload.bin
var embeddedPayload []byte

// 正式版号单一来源是仓库根 version.txt，构建时注入：
//
//	-ldflags "-X main.setupVersion=$(cat ../version.txt)"
//
// 未注入时为空并拒绝安装，避免装出写死的旧版本号。
var setupVersion = ""

func timeNowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

func hasEmbeddedPayload() bool { return len(embeddedPayload) > 1<<20 }

func runEmbeddedSetup() int {
	if _, _, err := parseVersion(setupVersion); err != nil {
		fmt.Fprintln(os.Stderr, "安装包版本号无效（构建时未注入 version.txt），请重新下载官方安装包。")
		return 1
	}
	fmt.Printf("研伴 %s 安装\n\n", setupVersion)
	fmt.Println("  1. 为所有用户安装（默认，需管理员确认一次）")
	fmt.Println("  2. 仅为我安装")
	fmt.Print("\n请选择 [1/2，直接回车选 1]：")
	scope := ScopeAllUsers
	reader := bufio.NewReader(os.Stdin)
	if line, err := reader.ReadString('\n'); err == nil && strings.TrimSpace(line) == "2" {
		scope = ScopeCurrentUser
	}
	tmp, err := os.MkdirTemp("", "yanban-setup-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "安装未完成："+err.Error())
		return 1
	}
	defer os.RemoveAll(tmp)
	payload := filepath.Join(tmp, "yanban-desktop.exe")
	if err := os.WriteFile(payload, embeddedPayload, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "安装未完成："+err.Error())
		return 1
	}
	self, _ := os.Executable()
	o := InstallOptions{
		Scope: scope, Version: setupVersion, Payload: payload, SelfExe: self,
		DesktopShortcut: true, StartShortcut: true,
		RegisterUpdateTask: scope == ScopeAllUsers,
	}
	res, err := NewInstaller().Install(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "安装未完成："+err.Error())
		if scope == ScopeAllUsers {
			fmt.Println("提示：以管理员身份重新运行，或重新运行选择「仅为我安装」。")
		}
		waitEnter(reader)
		return exitFor(err)
	}
	if res.Action == "upgrade" {
		fmt.Printf("覆盖升级完成：%s -> %s（%s），项目和设置已保留。\n", res.PreviousVersion, res.Version, res.Target)
	} else {
		fmt.Printf("安装完成：研伴 %s（%s）\n", res.Version, res.Target)
	}
	for _, n := range res.Notes {
		fmt.Println(n)
	}
	waitEnter(reader)
	return 0
}

func waitEnter(reader *bufio.Reader) {
	fmt.Print("\n按回车关闭。")
	_, _ = reader.ReadString('\n')
}

// ---- 在线升级静默模式 ----
// 应用下载校验 setup 后以 --silent-update 启动本程序：不提问、不等回车，
// 自动关闭运行中的旧版、覆盖安装到原目录、自动重启新版；失败时写
// result 文件说明人话原因并重新打开旧版，绝不让用户面对"软件没了"。

type silentUpdateFlags struct {
	target, scope, resultFile, logFile string
	restart                            bool
}

func parseSilentUpdateFlags(args []string) (silentUpdateFlags, error) {
	var f silentUpdateFlags
	for i := 0; i < len(args); i++ {
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("参数 %s 缺少值", args[i])
			}
			i++
			return args[i], nil
		}
		var err error
		switch args[i] {
		case "--silent-update":
		case "--restart":
			f.restart = true
		case "--target":
			f.target, err = next()
		case "--scope":
			f.scope, err = next()
		case "--result-file":
			f.resultFile, err = next()
		case "--log-file":
			f.logFile, err = next()
		default:
			return f, fmt.Errorf("未知参数 %s", args[i])
		}
		if err != nil {
			return f, err
		}
	}
	if f.target == "" {
		return f, fmt.Errorf("缺少 --target 安装目录")
	}
	if f.scope == "" {
		f.scope = string(ScopeCurrentUser)
	}
	return f, nil
}

func writeSilentResult(path string, res UpdateResult) {
	if path == "" {
		return
	}
	_ = writeResult(path, res)
}

func runSilentUpdate(args []string) int {
	f, err := parseSilentUpdateFlags(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "更新未开始："+err.Error())
		return 1
	}
	logger := openInstallLog(f.logFile)
	defer logger.close()
	logger.logf("==== 静默更新启动：目标 %s 范围 %s 版本 %s", f.target, f.scope, setupVersion)
	prev := ClassifyTarget(f.target).ExistingVersion
	fail := func(err error) int {
		logger.fail(err)
		writeSilentResult(f.resultFile, UpdateResult{
			Status: "failed", Version: setupVersion,
			Reason: "更新没装上，旧版本已保留：" + err.Error(),
			At:     timeNowRFC3339(),
		})
		// 旧版可能已被关闭：重新打开它（只限已确认的研伴安装目录）。
		if f.restart && prev != "" {
			if exe := filepath.Join(f.target, MainExe); fileExists(exe) {
				if lerr := platformLaunchApp(exe); lerr != nil {
					logger.logf("警告：重新打开旧版失败：%v", lerr)
				}
			}
		}
		fmt.Fprintln(os.Stderr, "更新未完成："+err.Error())
		return exitFor(err)
	}
	if !hasEmbeddedPayload() {
		return fail(fmt.Errorf("这个安装包不完整（缺少主程序），请重新下载"))
	}
	if _, _, verr := parseVersion(setupVersion); verr != nil {
		return fail(fmt.Errorf("安装包版本号无效，请重新下载官方安装包"))
	}
	scope, err := ParseScope(f.scope)
	if err != nil {
		return fail(err)
	}
	tmp, err := os.MkdirTemp("", "yanban-setup-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(tmp)
	payload := filepath.Join(tmp, MainExe)
	if err := os.WriteFile(payload, embeddedPayload, 0o755); err != nil {
		return fail(err)
	}
	self, _ := os.Executable()
	inst := NewInstaller()
	inst.Logf = logger.logf
	res, err := inst.Install(InstallOptions{
		Scope: scope, Target: f.target, Version: setupVersion,
		Payload: payload, SelfExe: self,
		DesktopShortcut: true, StartShortcut: true,
		RegisterUpdateTask: scope == ScopeAllUsers,
		LogPath:            f.logFile,
	})
	if err != nil {
		return fail(err)
	}
	logger.clearSummary()
	writeSilentResult(f.resultFile, UpdateResult{
		Status: "ok", Version: setupVersion, Previous: prev,
		Reason: fmt.Sprintf("已从 %s 更新到 %s，项目和设置已保留", prev, setupVersion),
		At:     timeNowRFC3339(),
	})
	logger.logf("静默更新完成：%s -> %s（%s）", prev, setupVersion, res.Target)
	if f.restart {
		if err := platformLaunchApp(filepath.Join(f.target, MainExe)); err != nil {
			// 装好了但没拉起来：明说，不假装重启成功。
			writeSilentResult(f.resultFile, UpdateResult{
				Status: "failed", Version: setupVersion, Previous: prev,
				Reason: "新版本已装好，但自动重启没成功，请从桌面图标手动打开研伴。",
				At:     timeNowRFC3339(),
			})
			logger.logf("警告：自动重启失败：%v", err)
			return 1
		}
	}
	return 0
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
