// 研伴 Go 安装器核心（第三阶段子任务3）。
//
// 修复旧版 1.3.14 的遗留 bug：旧向导 validate() 只认调用方传入的
// options.upgrade 标志，用户手动选到已有研伴的目录时 upgrade=false，
// 非空目录被一律拦截（"安装目录必须为空"），覆盖升级走不通。
// 本实现改为按目标目录的实际内容自动判定：
//   - 空目录/不存在          -> 全新安装
//   - 已有研伴安装           -> 覆盖升级（不拦截，保留数据）
//   - 陌生非空目录           -> 拦截并说清原因，什么都不写
//
// 与旧版保持一致的落盘约定（保证能认出并升级 1.3.14 旧安装）：
//   - 主程序名 yanban-desktop.exe，卸载程序 Uninstall.exe，记录 install.json
//   - 安装目录名 Yanban；所有用户 %ProgramFiles%\Yanban，
//     仅为我 %LOCALAPPDATA%\Programs\Yanban
//   - 数据目录 %APPDATA%\cn.yanban.app 与 %LOCALAPPDATA%\cn.yanban.app
//   - 卸载注册表 Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app
//   - 更新计划任务名 YanbanUpdateService（见 update_service.go）
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	ProductName    = "研伴"
	ProductID      = "cn.yanban.app"
	DirName        = "Yanban"
	MainExe        = "yanban-desktop.exe"
	UninstallerExe = "Uninstall.exe"
	ManifestName   = "install.json"
	UpdateTaskName = "YanbanUpdateService"

	// 安装目录内属于用户数据/大体积组件、覆盖升级与默认卸载都保留的子目录。
	// models/voice-engine 是旧版落盘的组件目录，升级包没带时不许删。
	spaceMargin = 8 << 20
)

var preservedDirs = []string{"data", "projects", "settings", "models", "voice-engine"}

// Scope 安装范围。顺序即界面顺序：所有用户在上（默认），仅为我在下。
type Scope string

const (
	ScopeAllUsers    Scope = "all-users"
	ScopeCurrentUser Scope = "current-user"
)

// ScopeOption 界面展示用：顺序、文案、默认目录、是否需要管理员授权。
type ScopeOption struct {
	Scope         Scope  `json:"scope"`
	Label         string `json:"label"`
	DefaultTarget string `json:"default_target"`
	RequiresAdmin bool   `json:"requires_admin"`
	Default       bool   `json:"default"`
}

// ScopeOptions 返回两种安装范围，所有用户默认在上。
func ScopeOptions() []ScopeOption {
	return []ScopeOption{
		{Scope: ScopeAllUsers, Label: "为所有用户安装", DefaultTarget: DefaultTarget(ScopeAllUsers), RequiresAdmin: runtime.GOOS == "windows", Default: true},
		{Scope: ScopeCurrentUser, Label: "仅为我安装", DefaultTarget: DefaultTarget(ScopeCurrentUser), RequiresAdmin: false},
	}
}

func ParseScope(s string) (Scope, error) {
	switch Scope(s) {
	case ScopeAllUsers, ScopeCurrentUser:
		return Scope(s), nil
	case "machine": // 旧版 install.json 的写法
		return ScopeAllUsers, nil
	case "user":
		return ScopeCurrentUser, nil
	}
	return "", fmt.Errorf("未知安装范围 %q（可选 all-users / current-user）", s)
}

// DefaultTarget 某范围的默认安装目录（环境变量缺失时退回相对名，仅供展示）。
func DefaultTarget(scope Scope) string {
	if scope == ScopeAllUsers {
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			return filepath.Join(pf, DirName)
		}
		if runtime.GOOS == "windows" {
			return filepath.Join(`C:\Program Files`, DirName)
		}
		return filepath.Join("/opt", DirName)
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		return filepath.Join(la, "Programs", DirName)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "Programs", DirName)
}

// DefaultDataDirs 用户数据目录（项目/设置），与安装目录分离，升级永不触碰。
func DefaultDataDirs() []string {
	var out []string
	if v := os.Getenv("APPDATA"); v != "" {
		out = append(out, filepath.Join(v, ProductID))
	}
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		out = append(out, filepath.Join(v, ProductID))
	}
	if len(out) == 0 {
		if cfg, err := os.UserConfigDir(); err == nil {
			out = append(out, filepath.Join(cfg, ProductID))
		}
	}
	return out
}

// TargetKind 目标目录判定结果。
type TargetKind string

const (
	TargetFresh    TargetKind = "fresh"    // 不存在或空目录：全新安装
	TargetExisting TargetKind = "existing" // 已有研伴：覆盖升级
	TargetStranger TargetKind = "stranger" // 陌生非空：拦截
)

type Classification struct {
	Kind            TargetKind `json:"kind"`
	ExistingVersion string     `json:"existing_version,omitempty"`
	Legacy          bool       `json:"legacy,omitempty"` // 旧版（无本安装器清单字段）安装
	Entries         []string   `json:"entries,omitempty"`
	Reason          string     `json:"reason"`
}

// Manifest install.json 内容。是旧版 Record{scope,desktop,start,portable}
// 的超集：旧字段保留同名（scope 用旧写法 Machine/User 兼容旧卸载程序读），
// 新字段全部可选，旧程序忽略未知字段。
type Manifest struct {
	Scope       string         `json:"scope"` // "Machine" | "User"（旧版写法）
	Desktop     bool           `json:"desktop"`
	Start       bool           `json:"start"`
	Portable    bool           `json:"portable,omitempty"`
	Product     string         `json:"product,omitempty"`
	Version     string         `json:"version,omitempty"`
	InstalledAt string         `json:"installed_at,omitempty"`
	Files       []ManifestFile `json:"files,omitempty"`
	Shortcuts   []string       `json:"shortcuts,omitempty"`
	DataDirs    []string       `json:"data_dirs,omitempty"`
	UpdateTask  string         `json:"update_task,omitempty"`
}

type ManifestFile struct {
	Path   string `json:"path"` // 相对安装目录，斜杠分隔
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func scopeToLegacy(s Scope) string {
	if s == ScopeAllUsers {
		return "Machine"
	}
	return "User"
}

func readManifest(dir string) (Manifest, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return Manifest{}, false
	}
	var m Manifest
	if json.Unmarshal(trimBOM(raw), &m) != nil {
		return Manifest{}, false
	}
	return m, true
}

// trimBOM 容忍 Windows 工具（PowerShell Set-Content -Encoding UTF8）写的 UTF-8 BOM。
func trimBOM(raw []byte) []byte {
	return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
}

// ClassifyTarget 按目录实际内容判定，不依赖调用方传的 upgrade 标志——
// 这正是 1.3.14 覆盖升级被拦的修复点。
func ClassifyTarget(dir string) Classification {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Classification{Kind: TargetFresh, Reason: "目标目录不存在，将新建后全新安装"}
	}
	if err != nil {
		return Classification{Kind: TargetStranger, Reason: fmt.Sprintf("无法读取目标目录：%v", err)}
	}
	if len(entries) == 0 {
		return Classification{Kind: TargetFresh, Reason: "目标目录为空，全新安装"}
	}
	names := make([]string, 0, len(entries))
	has := map[string]bool{}
	for _, e := range entries {
		names = append(names, e.Name())
		has[strings.ToLower(e.Name())] = true
	}
	sort.Strings(names)

	if m, ok := readManifest(dir); ok && (m.Product == ProductName || m.Product == "" && (has[strings.ToLower(MainExe)] || m.Scope != "")) {
		// 本安装器或旧版的 install.json 都算已有研伴。
		return Classification{
			Kind: TargetExisting, ExistingVersion: m.Version, Legacy: m.Product == "",
			Entries: names,
			Reason:  "目标目录已有研伴安装，将覆盖升级（保留项目/设置数据，不拦截）",
		}
	}
	// 无清单但主程序+卸载程序都在：旧版安装记录损坏时的兜底识别。
	if has[strings.ToLower(MainExe)] && has[strings.ToLower(UninstallerExe)] {
		return Classification{
			Kind: TargetExisting, Legacy: true, Entries: names,
			Reason: "目标目录有研伴主程序与卸载程序（旧版安装），将覆盖升级（保留项目/设置数据，不拦截）",
		}
	}
	// 只剩保留数据目录（卸载时保留数据、之后重装同一目录）：放行全新安装，
	// 数据原样保留。只往里加程序文件、不删任何东西，无覆盖陌生文件之虞。
	// 卸载后残留的 Uninstall.exe（自删排队未完成）同样放行并被新版替换——
	// 1.3.17 验收真机路径逮到：卸载→重装同目录曾被误判陌生目录拦截。
	onlyPreserved := true
	for _, e := range entries {
		if e.IsDir() && isPreservedRel(e.Name()) {
			continue
		}
		if !e.IsDir() && strings.EqualFold(e.Name(), UninstallerExe) {
			continue
		}
		onlyPreserved = false
		break
	}
	if onlyPreserved {
		return Classification{
			Kind: TargetFresh, Entries: names,
			Reason: "目标目录只有保留的项目/设置数据（" + strings.Join(names, "、") + "），将全新安装并保留这些数据",
		}
	}
	shown := names
	if len(shown) > 8 {
		shown = append(shown[:8], fmt.Sprintf("…共 %d 项", len(names)))
	}
	return Classification{
		Kind: TargetStranger, Entries: names,
		Reason: fmt.Sprintf("目标目录不是空目录，也不是研伴的安装目录，里面有：%s。为避免覆盖别人的文件已拦截，什么都没有写入。请选一个空目录，或选研伴原来的安装目录做覆盖升级。", strings.Join(shown, "、")),
	}
}

// PayloadFile 一个要装入的程序文件。
type PayloadFile struct {
	Source string // 本机源文件路径
	Rel    string // 相对安装目录的目标路径（斜杠分隔）
}

type InstallOptions struct {
	Scope   Scope
	Target  string
	Version string
	// Payload 主程序（workbench exe），装入为 yanban-desktop.exe。
	Payload string
	// ExtraFiles 额外程序文件（如 voice-engine/*），可空。
	ExtraFiles []PayloadFile
	// SelfExe 复制为 Uninstall.exe 的源（默认当前程序）；空字符串表示不装卸载程序。
	SelfExe string

	DesktopShortcut bool
	StartShortcut   bool
	// 快捷方式目录覆盖（隔离测试用）；空则按范围取系统默认。
	DesktopDir string
	StartDir   string
	// 数据目录（仅记录与卸载明示用，安装不写）；空则 DefaultDataDirs。
	DataDirs []string

	NoRegistry bool
	// RegistrySuffix 卸载注册表键名覆盖（隔离测试用），默认 cn.yanban.app。
	RegistrySuffix string
	// RegisterUpdateTask 首次授权时注册受限更新计划任务（仅所有用户档）。
	RegisterUpdateTask bool
	UpdateTaskName     string // 覆盖任务名（隔离测试用）
	// KeepRunning 跳过「关闭目标目录里运行中的研伴」（默认自动关闭后继续；
	// 1.3.16 运行中覆盖装会残留 .yanban-backup-* 且旧进程继续跑）。
	KeepRunning bool
	// LogPath 安装日志路径（空则 %TEMP%\yanban-install.log），仅记录/明示用。
	LogPath string
}

type Plan struct {
	Scope          Scope          `json:"scope"`
	Target         string         `json:"target"`
	Version        string         `json:"version"`
	Classification Classification `json:"classification"`
	Action         string         `json:"action"` // install | upgrade | blocked
	RequiredBytes  int64          `json:"required_bytes"`
	AvailableBytes int64          `json:"available_bytes"`
	RequiredHuman  string         `json:"required_human"`
	AvailableHuman string         `json:"available_human"`
	EnoughSpace    bool           `json:"enough_space"`
	RequiresAdmin  bool           `json:"requires_admin"`
	DataDirs       []string       `json:"data_dirs"`
}

func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// Installer 核心执行器，平台相关动作可注入以便测试。
type Installer struct {
	FreeSpace      func(dir string) (int64, error)
	IsAdmin        func() bool
	MakeShortcut   func(linkPath, targetExe, workDir string) error
	WriteRegistry  func(scope Scope, suffix, target, version string, sizeKB int64) error
	DeleteRegistry func(scope Scope, suffix string) error
	RegisterTask   func(name, target string) error
	DeleteTask     func(name string) error
	// CloseRunning 关闭目标目录里运行中的研伴进程（先 WM_CLOSE 优雅退出，
	// 超时再终止），返回已关闭进程描述；关不掉返回错误（退出码 4）。
	CloseRunning func(target string) ([]string, error)
	// Logf 安装全程日志（cmd 层接文件日志）；nil 时静默。
	Logf func(format string, args ...any)
	// FailHook 测试注入：非 nil 且返回错误时在对应阶段中止（验回滚）。
	FailHook func(stage string) error
	Now      func() time.Time
}

func NewInstaller() *Installer {
	return &Installer{
		FreeSpace: platformFreeSpace, IsAdmin: platformIsAdmin,
		MakeShortcut: platformMakeShortcut, WriteRegistry: platformWriteRegistry,
		DeleteRegistry: platformDeleteRegistry, RegisterTask: platformRegisterTask,
		DeleteTask: platformDeleteTask, CloseRunning: platformCloseRunning, Now: time.Now,
	}
}

func (in *Installer) logf(format string, args ...any) {
	if in.Logf != nil {
		in.Logf(format, args...)
	}
}

func (in *Installer) fail(stage string) error {
	if in.FailHook != nil {
		return in.FailHook(stage)
	}
	return nil
}

var (
	// ErrStrangerDir 陌生非空目录拦截。
	ErrStrangerDir = errors.New("目标目录不是研伴安装目录")
	// ErrNeedsAdmin 无权限：保留旧版/未安装，提示待管理员确认，不静默、不绕 UAC。
	ErrNeedsAdmin = errors.New("需要管理员确认")
	// ErrNoSpace 可用空间不足。
	ErrNoSpace = errors.New("可用空间不足")
	// ErrAppRunning 研伴正在运行且未能自动关闭（退出码 4）：请手动退出后重试。
	ErrAppRunning = errors.New("研伴正在运行且未能自动关闭")
)

func (o InstallOptions) payloadFiles() []PayloadFile {
	files := []PayloadFile{{Source: o.Payload, Rel: MainExe}}
	files = append(files, o.ExtraFiles...)
	if o.SelfExe != "" {
		files = append(files, PayloadFile{Source: o.SelfExe, Rel: UninstallerExe})
	}
	return files
}

func (o InstallOptions) dataDirs() []string {
	if len(o.DataDirs) > 0 {
		return o.DataDirs
	}
	return DefaultDataDirs()
}

func (o InstallOptions) taskName() string {
	if o.UpdateTaskName != "" {
		return o.UpdateTaskName
	}
	return UpdateTaskName
}

func (o InstallOptions) registrySuffix() string {
	if o.RegistrySuffix != "" {
		return o.RegistrySuffix
	}
	return ProductID
}

// Plan 只读预检：分类、真实可用空间、所需空间，不写任何东西。
func (in *Installer) Plan(o InstallOptions) (Plan, error) {
	if o.Target == "" {
		o.Target = DefaultTarget(o.Scope)
	}
	cls := ClassifyTarget(o.Target)
	var required int64 = spaceMargin
	for _, f := range o.payloadFiles() {
		fi, err := os.Stat(f.Source)
		if err != nil {
			return Plan{}, fmt.Errorf("安装包文件不可用 %s：%w", f.Source, err)
		}
		required += fi.Size()
	}
	avail, err := in.FreeSpace(nearestExisting(o.Target))
	if err != nil {
		return Plan{}, fmt.Errorf("无法读取目标磁盘可用空间：%w", err)
	}
	action := map[TargetKind]string{TargetFresh: "install", TargetExisting: "upgrade", TargetStranger: "blocked"}[cls.Kind]
	return Plan{
		Scope: o.Scope, Target: o.Target, Version: o.Version, Classification: cls,
		Action: action, RequiredBytes: required, AvailableBytes: avail,
		RequiredHuman: HumanBytes(required), AvailableHuman: HumanBytes(avail),
		EnoughSpace: avail >= required, RequiresAdmin: o.Scope == ScopeAllUsers && runtime.GOOS == "windows",
		DataDirs: o.dataDirs(),
	}, nil
}

func nearestExisting(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

type InstallResult struct {
	Action          string   `json:"action"`
	Target          string   `json:"target"`
	Version         string   `json:"version"`
	PreviousVersion string   `json:"previous_version,omitempty"`
	Scope           Scope    `json:"scope"`
	InstalledFiles  []string `json:"installed_files"`
	Shortcuts       []string `json:"shortcuts,omitempty"`
	Preserved       []string `json:"preserved,omitempty"` // 升级时保留的数据/未知文件
	RegistryWritten bool     `json:"registry_written"`
	UpdateTask      string   `json:"update_task,omitempty"`
	Notes           []string `json:"notes,omitempty"`
}

// Install 全新安装或覆盖升级（自动判定）。失败时回滚到安装前状态：
// 全新安装删掉已写文件；覆盖升级从备份恢复旧程序文件，数据从未触碰。
func (in *Installer) Install(o InstallOptions) (InstallResult, error) {
	if o.Target == "" {
		o.Target = DefaultTarget(o.Scope)
	}
	if o.Version == "" {
		return InstallResult{}, errors.New("缺少版本号")
	}
	plan, err := in.Plan(o)
	if err != nil {
		return InstallResult{}, err
	}
	if plan.Action == "blocked" {
		return InstallResult{}, fmt.Errorf("%w：%s", ErrStrangerDir, plan.Classification.Reason)
	}
	if !plan.EnoughSpace {
		return InstallResult{}, fmt.Errorf("%w：需要 %s，目标磁盘可用 %s，请清理空间或换一个位置", ErrNoSpace, plan.RequiredHuman, plan.AvailableHuman)
	}
	// 所有用户档无管理员权限：明确提示待确认，旧版原样保留，不绕 UAC、不静默失败。
	if plan.RequiresAdmin && !in.IsAdmin() {
		return InstallResult{}, fmt.Errorf("%w：为所有用户安装需要管理员确认，当前未获授权，%s。请选择「仅为我安装」，或以管理员身份重新运行安装程序。",
			ErrNeedsAdmin, map[string]string{"install": "尚未安装任何文件", "upgrade": "已保留旧版本，未做任何更改"}[plan.Action])
	}

	upgrade := plan.Action == "upgrade"
	in.logf("安装开始：版本 %s，范围 %s，目标 %s，判定 %s（现有版本 %q）",
		o.Version, o.Scope, o.Target, plan.Action, plan.Classification.ExistingVersion)

	// 覆盖升级前先关闭目标目录里运行中的研伴（项目/设置保留，优雅退出优先）。
	// 1.3.16 不关：改名替换虽能成功，但旧进程继续运行、备份目录残留删不掉，
	// 真机上还可能因文件占用在后续步骤失败且无日志可查。
	if !o.KeepRunning && in.CloseRunning != nil {
		closed, err := in.CloseRunning(o.Target)
		for _, c := range closed {
			in.logf("已关闭运行中的研伴进程：%s", c)
		}
		if err != nil {
			return InstallResult{}, fmt.Errorf("%w：%v。请先完全退出研伴（包括托盘图标），再点「重试」；项目和设置不会丢失。", ErrAppRunning, err)
		}
	}
	// 清理上次失败/被杀残留的暂存与备份目录，避免重试时越积越多。
	if entries, err := os.ReadDir(o.Target); err == nil {
		for _, e := range entries {
			if e.IsDir() && (strings.HasPrefix(e.Name(), ".yanban-staging-") || strings.HasPrefix(e.Name(), ".yanban-backup-")) {
				stale := filepath.Join(o.Target, e.Name())
				if err := os.RemoveAll(stale); err != nil {
					in.logf("警告：残留目录 %s 未能清理：%v", stale, err)
				} else {
					in.logf("已清理上次残留目录：%s", stale)
				}
			}
		}
	}

	prevManifest, _ := readManifest(o.Target)
	createdTarget := false
	if _, err := os.Stat(o.Target); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(o.Target, 0o755); err != nil {
			return InstallResult{}, wrapPerm(err, o, upgrade)
		}
		createdTarget = true
	}

	// 1) 新文件先落到安装目录内的暂存区并校验哈希，全部就绪才动旧文件。
	stamp := strconv.FormatInt(in.Now().UnixNano(), 36)
	staging := filepath.Join(o.Target, ".yanban-staging-"+stamp)
	backup := filepath.Join(o.Target, ".yanban-backup-"+stamp)
	cleanup := func() {
		for _, d := range []string{staging, backup} {
			if err := os.RemoveAll(d); err != nil {
				in.logf("警告：清理 %s 失败（下次安装会自动清理）：%v", d, err)
			}
		}
	}
	defer cleanup()

	files := o.payloadFiles()
	staged := make([]ManifestFile, 0, len(files))
	for _, f := range files {
		dst := filepath.Join(staging, filepath.FromSlash(f.Rel))
		sum, size, err := copyFileVerified(f.Source, dst)
		if err != nil {
			if createdTarget {
				_ = os.RemoveAll(o.Target)
			}
			return InstallResult{}, wrapPerm(fmt.Errorf("准备安装文件 %s 失败：%w", f.Rel, err), o, upgrade)
		}
		staged = append(staged, ManifestFile{Path: f.Rel, SHA256: sum, Size: size})
	}
	in.logf("新文件已暂存并校验哈希：%d 个", len(staged))
	if err := in.fail("staged"); err != nil {
		if createdTarget {
			_ = os.RemoveAll(o.Target)
		}
		return InstallResult{}, err
	}

	// 2) 备份将被替换/删除的旧程序文件（仅清单内文件+主程序/卸载/清单本身）。
	newRels := map[string]bool{}
	for _, f := range staged {
		newRels[strings.ToLower(f.Path)] = true
	}
	var obsolete []string // 旧清单里有、新包里没有的程序文件，升级后删除
	for _, f := range prevManifest.Files {
		// 主程序与卸载程序永不按"过时文件"删除：更新服务以
		// Uninstall.exe 身份运行时 SelfExe 为空，新包清单里没有它，
		// 旧逻辑会把正在运行的更新服务自身改名进备份并删掉，
		// 导致卸载程序与更新任务一起失效（自删 bug）。
		if strings.EqualFold(f.Path, UninstallerExe) || strings.EqualFold(f.Path, MainExe) {
			continue
		}
		if !newRels[strings.ToLower(f.Path)] && !isPreservedRel(f.Path) {
			obsolete = append(obsolete, f.Path)
		}
	}
	// 本次没带卸载程序（更新服务路径）但目录里已有：保留原文件，
	// 并把它的真实哈希/大小补进新清单，卸载与更新任务继续有效。
	manifestFiles := staged
	if !newRels[strings.ToLower(UninstallerExe)] {
		if sum, size, err := sha256File(filepath.Join(o.Target, UninstallerExe)); err == nil {
			manifestFiles = append(append([]ManifestFile{}, staged...),
				ManifestFile{Path: UninstallerExe, SHA256: sum, Size: size})
			newRels[strings.ToLower(UninstallerExe)] = true
		}
	}
	backedUp := []string{}
	backupOne := func(rel string) error {
		src := filepath.Join(o.Target, filepath.FromSlash(rel))
		if _, err := os.Stat(src); err != nil {
			return nil
		}
		dst := filepath.Join(backup, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			// 跨卷/占用时退回复制+删除；运行中的 exe 在 Windows 上可改名不可删，
			// 改名通常成功，复制删除失败则明确报错并回滚。
			if _, _, err := copyFileVerified(src, dst); err != nil {
				return err
			}
			if err := os.Remove(src); err != nil {
				return err
			}
		}
		backedUp = append(backedUp, rel)
		return nil
	}
	rollback := func() {
		// 删掉已就位的新文件，把备份改回去。
		for _, f := range staged {
			_ = os.Remove(filepath.Join(o.Target, filepath.FromSlash(f.Path)))
		}
		for _, rel := range backedUp {
			dst := filepath.Join(o.Target, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			_ = os.Rename(filepath.Join(backup, filepath.FromSlash(rel)), dst)
		}
		if createdTarget {
			_ = os.RemoveAll(o.Target)
		}
	}
	for _, f := range staged {
		if err := backupOne(f.Path); err != nil {
			rollback()
			return InstallResult{}, wrapPerm(fmt.Errorf("备份旧文件 %s 失败，已回滚：%w", f.Path, err), o, upgrade)
		}
	}
	for _, rel := range obsolete {
		if err := backupOne(rel); err != nil {
			rollback()
			return InstallResult{}, wrapPerm(fmt.Errorf("备份旧文件 %s 失败，已回滚：%w", rel, err), o, upgrade)
		}
	}
	if err := backupOne(ManifestName); err != nil {
		rollback()
		return InstallResult{}, wrapPerm(err, o, upgrade)
	}

	// 3) 新文件就位（同目录改名，原子性好）。
	for _, f := range staged {
		dst := filepath.Join(o.Target, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			rollback()
			return InstallResult{}, wrapPerm(err, o, upgrade)
		}
		src := filepath.Join(staging, filepath.FromSlash(f.Path))
		if err := os.Rename(src, dst); err != nil {
			if _, _, err := copyFileVerified(src, dst); err != nil {
				rollback()
				return InstallResult{}, wrapPerm(fmt.Errorf("写入 %s 失败，已回滚到旧版本：%w", f.Path, err), o, upgrade)
			}
		}
	}
	in.logf("新文件已就位（旧文件备份于 %s）", backup)
	if err := in.fail("placed"); err != nil {
		rollback()
		return InstallResult{}, fmt.Errorf("安装中断，已回滚到旧版本：%w", err)
	}

	// 4) 快捷方式（升级时沿用旧记录的开关，避免重复/丢失）。
	desktop, start := o.DesktopShortcut, o.StartShortcut
	if upgrade && prevManifest.Product != "" {
		desktop, start = prevManifest.Desktop, prevManifest.Start
	}
	// 快捷方式失败不回滚整个安装（1.3.17）：程序已装好时因快捷方式被
	// 策略/杀软拦下就整包回滚，正是真机失败面之一；明说警告即可。
	var shortcuts []string
	var shortcutWarnings []string
	mainExe := filepath.Join(o.Target, MainExe)
	makeLink := func(dir, label string) {
		link := filepath.Join(dir, ProductName+shortcutExt())
		if err := in.MakeShortcut(link, mainExe, o.Target); err != nil {
			in.logf("警告：创建%s快捷方式失败（程序已装好，可从安装目录启动）：%v", label, err)
			shortcutWarnings = append(shortcutWarnings,
				fmt.Sprintf("警告：创建%s快捷方式失败（程序已装好，可从 %s 启动）：%v", label, mainExe, err))
			return
		}
		in.logf("快捷方式已创建：%s", link)
		shortcuts = append(shortcuts, link)
	}
	if desktop {
		dir := o.DesktopDir
		if dir == "" {
			dir = defaultDesktopDir(o.Scope)
		}
		makeLink(dir, "桌面")
	}
	if start {
		dir := o.StartDir
		if dir == "" {
			dir = defaultStartDir(o.Scope)
		}
		makeLink(dir, "开始菜单")
	}

	// 5) 写清单（最后写：清单版本号变了才算升级完成）。
	manifest := Manifest{
		Scope: scopeToLegacy(o.Scope), Desktop: desktop, Start: start,
		Product: ProductName, Version: o.Version,
		InstalledAt: in.Now().UTC().Format(time.RFC3339),
		Files:       manifestFiles, Shortcuts: shortcuts, DataDirs: o.dataDirs(),
	}
	if o.RegisterUpdateTask && o.Scope == ScopeAllUsers {
		manifest.UpdateTask = o.taskName()
	} else if prevManifest.UpdateTask != "" {
		manifest.UpdateTask = prevManifest.UpdateTask
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := writeFileAtomic(filepath.Join(o.Target, ManifestName), append(raw, '\n')); err != nil {
		rollback()
		return InstallResult{}, wrapPerm(fmt.Errorf("写入安装记录失败，已回滚：%w", err), o, upgrade)
	}

	result := InstallResult{
		Action: plan.Action, Target: o.Target, Version: o.Version,
		PreviousVersion: plan.Classification.ExistingVersion, Scope: o.Scope,
		Shortcuts: shortcuts,
	}
	for _, f := range staged {
		result.InstalledFiles = append(result.InstalledFiles, f.Path)
	}
	result.Notes = append(result.Notes, shortcutWarnings...)
	result.Preserved = preservedEntries(o.Target, newRels)
	if len(result.Preserved) > 0 {
		result.Notes = append(result.Notes, "已保留原有内容："+strings.Join(result.Preserved, "、"))
	}
	if upgrade {
		result.Notes = append(result.Notes, "项目/设置数据目录未触碰："+strings.Join(o.dataDirs(), "、"))
	}

	// 6) 注册表卸载项 + 受限更新任务。失败不回滚程序文件，但必须明说。
	if !o.NoRegistry {
		var sizeKB int64
		for _, f := range staged {
			sizeKB += f.Size / 1024
		}
		if err := in.WriteRegistry(o.Scope, o.registrySuffix(), o.Target, o.Version, sizeKB); err != nil {
			in.logf("警告：写入卸载注册表失败：%v", err)
			result.Notes = append(result.Notes, "警告：写入 Windows 卸载注册表失败（程序已装好，可用安装目录里的 Uninstall.exe 卸载）："+err.Error())
		} else {
			result.RegistryWritten = true
			in.logf("卸载注册表已写入（%s）", o.registrySuffix())
		}
	}
	if o.RegisterUpdateTask {
		if o.Scope != ScopeAllUsers {
			result.Notes = append(result.Notes, "仅为我安装不需要更新服务：更新直接写自己的目录，不弹管理员确认")
		} else if err := in.RegisterTask(o.taskName(), o.Target); err != nil {
			in.logf("警告：注册受限更新服务失败：%v", err)
			result.Notes = append(result.Notes, "警告：注册受限更新服务失败，今后更新将提示管理员确认（不静默失败）："+err.Error())
		} else {
			result.UpdateTask = o.taskName()
			in.logf("受限更新服务计划任务已注册：%s", o.taskName())
		}
	}
	in.logf("安装完成：%s -> %s（%s）", plan.Classification.ExistingVersion, o.Version, o.Target)
	return result, nil
}

func wrapPerm(err error, o InstallOptions, upgrade bool) error {
	if errors.Is(err, os.ErrPermission) {
		state := "尚未安装任何文件"
		if upgrade {
			state = "已保留旧版本"
		}
		return fmt.Errorf("%w：无权限写入 %s，%s，未做静默处理。请以管理员身份重试，或改选「仅为我安装」。原始错误：%v",
			ErrNeedsAdmin, o.Target, state, err)
	}
	return err
}

func isPreservedRel(rel string) bool {
	first := strings.Split(filepath.ToSlash(rel), "/")[0]
	for _, d := range preservedDirs {
		if strings.EqualFold(first, d) {
			return true
		}
	}
	return false
}

// preservedEntries 升级后仍在的保留项（数据子目录与未知文件），用于明示。
func preservedEntries(target string, newRels map[string]bool) []string {
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".yanban-") || name == ManifestName {
			continue
		}
		if newRels[strings.ToLower(name)] {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func copyFileVerified(src, dst string) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", 0, err
	}
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, h), in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".part"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// ---- 卸载 ----

type UninstallOptions struct {
	Target string
	Scope  Scope // 空则从清单读
	// DeleteData 默认 false：保留项目/设置数据并明示路径；true 才删。
	DeleteData     bool
	DataDirs       []string
	RegistrySuffix string
	UpdateTaskName string
	NoRegistry     bool
}

type UninstallResult struct {
	Target            string   `json:"target"`
	RemovedFiles      []string `json:"removed_files"`
	RemovedLinks      []string `json:"removed_shortcuts,omitempty"`
	RegistryRemoved   bool     `json:"registry_removed"`
	UpdateTaskRemoved bool     `json:"update_task_removed"`
	KeptData          []string `json:"kept_data,omitempty"`
	DeletedData       []string `json:"deleted_data,omitempty"`
	KeptUnknown       []string `json:"kept_unknown,omitempty"`
	TargetRemoved     bool     `json:"target_removed"`
	Notes             []string `json:"notes,omitempty"`
}

// Uninstall 删程序文件+快捷方式+更新任务+注册表项；数据默认保留并明示，
// 只有显式 DeleteData 才删。陌生文件不强删，留在原地并列出。
func (in *Installer) Uninstall(o UninstallOptions) (UninstallResult, error) {
	cls := ClassifyTarget(o.Target)
	if cls.Kind != TargetExisting {
		return UninstallResult{}, fmt.Errorf("目标目录不是研伴安装目录，不卸载：%s", cls.Reason)
	}
	// 卸载前同样先关闭运行中的研伴，避免删主程序失败。
	if in.CloseRunning != nil {
		closed, err := in.CloseRunning(o.Target)
		for _, c := range closed {
			in.logf("卸载前已关闭运行中的研伴进程：%s", c)
		}
		if err != nil {
			return UninstallResult{}, fmt.Errorf("%w：%v。请先完全退出研伴再卸载。", ErrAppRunning, err)
		}
	}
	manifest, _ := readManifest(o.Target)
	scope := o.Scope
	if scope == "" {
		scope, _ = ParseScope(strings.ToLower(manifest.Scope))
		if scope == "" {
			scope = ScopeCurrentUser
		}
	}
	result := UninstallResult{Target: o.Target}

	// 程序文件：清单记录的 + 固定三件套。
	rels := map[string]bool{MainExe: true, UninstallerExe: true, ManifestName: true}
	for _, f := range manifest.Files {
		if !isPreservedRel(f.Path) {
			rels[f.Path] = true
		}
	}
	self, _ := os.Executable()
	for rel := range rels {
		path := filepath.Join(o.Target, filepath.FromSlash(rel))
		if samePath(path, self) {
			// 正在运行的卸载程序删不掉自己：排队在退出后删（Windows），其余平台直接删。
			if err := platformQueueSelfRemoval(path); err != nil {
				result.Notes = append(result.Notes, "卸载程序自身将在退出后删除："+path)
			}
			result.RemovedFiles = append(result.RemovedFiles, rel+"（退出后删除）")
			continue
		}
		if err := os.Remove(path); err == nil {
			result.RemovedFiles = append(result.RemovedFiles, rel)
		} else if !errors.Is(err, os.ErrNotExist) {
			return result, wrapPerm(fmt.Errorf("删除程序文件 %s 失败（请先完全退出研伴再卸载）：%w", rel, err), InstallOptions{Target: o.Target}, true)
		}
	}
	sort.Strings(result.RemovedFiles)

	// 快捷方式：清单记录的 + 两个默认位置兜底。
	links := append([]string{}, manifest.Shortcuts...)
	links = append(links,
		filepath.Join(defaultDesktopDir(scope), ProductName+shortcutExt()),
		filepath.Join(defaultStartDir(scope), ProductName+shortcutExt()))
	seen := map[string]bool{}
	for _, link := range links {
		if seen[link] {
			continue
		}
		seen[link] = true
		if err := os.Remove(link); err == nil {
			result.RemovedLinks = append(result.RemovedLinks, link)
		}
	}

	// 更新服务计划任务。
	task := o.UpdateTaskName
	if task == "" {
		task = manifest.UpdateTask
	}
	if task == "" && scope == ScopeAllUsers {
		task = UpdateTaskName
	}
	if task != "" {
		if err := in.DeleteTask(task); err == nil {
			result.UpdateTaskRemoved = true
		} else {
			result.Notes = append(result.Notes, "更新服务计划任务 "+task+" 未删除或不存在："+err.Error())
		}
	}

	// 注册表卸载项。
	if !o.NoRegistry {
		suffix := o.RegistrySuffix
		if suffix == "" {
			suffix = ProductID
		}
		if err := in.DeleteRegistry(scope, suffix); err == nil {
			result.RegistryRemoved = true
		} else {
			result.Notes = append(result.Notes, "卸载注册表项未删除或不存在："+err.Error())
		}
	}

	// 数据：明示保留或删除。
	dataDirs := o.DataDirs
	if len(dataDirs) == 0 {
		dataDirs = manifest.DataDirs
	}
	if len(dataDirs) == 0 {
		dataDirs = DefaultDataDirs()
	}
	// 安装目录内的数据子目录同样算数据。
	var inInstallData []string
	for _, d := range preservedDirs {
		p := filepath.Join(o.Target, d)
		if _, err := os.Stat(p); err == nil {
			inInstallData = append(inInstallData, p)
		}
	}
	if o.DeleteData {
		for _, d := range append(dataDirs, inInstallData...) {
			if err := os.RemoveAll(d); err == nil {
				result.DeletedData = append(result.DeletedData, d)
			} else {
				result.Notes = append(result.Notes, "数据目录删除失败 "+d+"："+err.Error())
			}
		}
	} else {
		result.KeptData = append(dataDirs, inInstallData...)
		result.Notes = append(result.Notes, "已保留项目/设置数据（重装后可继续使用）："+strings.Join(result.KeptData, "、")+"。如需彻底删除，请勾选「同时删除我的项目和设置数据」后重新卸载。")
	}

	// 清理空子目录；目录空了才删安装目录，陌生文件保留并列出。
	entries, _ := os.ReadDir(o.Target)
	for _, e := range entries {
		if e.IsDir() {
			_ = os.Remove(filepath.Join(o.Target, e.Name())) // 仅空目录成功
		}
	}
	entries, _ = os.ReadDir(o.Target)
	if len(entries) == 0 {
		if err := os.Remove(o.Target); err == nil {
			result.TargetRemoved = true
		}
	} else {
		for _, e := range entries {
			result.KeptUnknown = append(result.KeptUnknown, e.Name())
		}
		sort.Strings(result.KeptUnknown)
		result.Notes = append(result.Notes, "安装目录里还有非程序文件，已保留未强删："+strings.Join(result.KeptUnknown, "、"))
	}
	return result, nil
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(aa, bb)
	}
	return aa == bb
}

// CompareVersion 比较 x.y.z（可带 v 前缀与 -后缀，后缀版小于正式版）。
// 返回 -1/0/1；无法解析返回 error。
func CompareVersion(a, b string) (int, error) {
	pa, sa, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	pb, sb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	switch {
	case sa == sb:
		return 0, nil
	case sa == "":
		return 1, nil
	case sb == "":
		return -1, nil
	case sa < sb:
		return -1, nil
	default:
		return 1, nil
	}
}

func parseVersion(v string) ([3]int, string, error) {
	var out [3]int
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	core, suffix, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return out, "", fmt.Errorf("版本号无法解析：%q", v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, "", fmt.Errorf("版本号无法解析：%q", v)
		}
		out[i] = n
	}
	return out, suffix, nil
}
