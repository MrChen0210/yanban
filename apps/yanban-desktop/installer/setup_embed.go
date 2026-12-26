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
)

//go:embed payload.bin
var embeddedPayload []byte

// 正式版号，构建时可用 -ldflags -X main.setupVersion=1.3.16 注入。
var setupVersion = "1.3.16"

func hasEmbeddedPayload() bool { return len(embeddedPayload) > 1<<20 }

func runEmbeddedSetup() int {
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
