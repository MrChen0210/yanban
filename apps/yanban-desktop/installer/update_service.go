// 受限更新服务：首次（所有用户档安装时，管理员授权那一次）注册计划任务
// YanbanUpdateService，以 SYSTEM 运行、平时不常驻、只在应用点击更新时
// 按需激活（schtasks /run），处理完即退出。今后更新不再弹管理员确认，
// 但任务只接受研伴官方签名包：
//
//  1. 待处理请求只能放在 %ProgramData%\Yanban\update-pending.json，
//     更新包只能放在 %ProgramData%\Yanban\updates\ 内（路径白名单）；
//  2. 包的 SHA-256 必须与请求一致，且必须通过签名校验（二选一，
//     构建时注入，见 Verifier）：
//     a. Ed25519 签名的发布清单（与 wails_update_manifest.go 同思路，
//     公钥编译期注入；无公钥时拒绝处理，绝不裸奔）；
//     b. Authenticode 代码签名（证书指纹编译期注入；现无证书，未验）；
//  3. 只许升级不许降级，目标必须是已有研伴安装目录；
//  4. 替换前备份旧 exe+清单，任一步失败回滚旧版；
//  5. 无权限/校验不过：保留旧版，写 update-result.json 明示
//     pending_confirmation / rejected，不静默失败，不绕 UAC。
//
// 签名证书现无：验签接口留真实现路径（Ed25519 全实现可测；
// Authenticode 走 Get-AuthenticodeSignature 真调用），但正式公钥/证书
// 未注入前服务一律拒绝执行更新并明示原因——如实标注未验，见 INSTALLER-NOTES.md。
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 编译期注入（-ldflags -X main.updatePublicKeyHex=...）。
// 为空表示尚未配置正式签名，更新服务拒绝处理并明示，不降级为不验签。
var (
	updatePublicKeyHex     string
	authenticodeThumbprint string
)

// UpdatePending 应用点击更新时写入的待处理请求。
type UpdatePending struct {
	Version     string `json:"version"`
	PackagePath string `json:"package_path"` // 更新包（新版主程序 exe 或安装器 exe）
	SHA256      string `json:"sha256"`
	// 签名清单与分离签名（Ed25519 路径）；与 PackagePath 同目录。
	ManifestPath  string `json:"manifest_path,omitempty"`
	SignaturePath string `json:"signature_path,omitempty"`
	InstallDir    string `json:"install_dir"`
	Scope         string `json:"scope,omitempty"`
}

// SignedManifest 被 Ed25519 签名的发布清单（签名对象为本文件原始字节）。
type SignedManifest struct {
	Repo    string `json:"repo"` // 必须 MrChen0210/yanban
	Version string `json:"version"`
	Asset   string `json:"asset"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
}

const ReleaseRepo = "MrChen0210/yanban"

// UpdateResult 写回 update-result.json，应用据此提示用户。
type UpdateResult struct {
	Status   string `json:"status"` // ok | rolled_back | pending_confirmation | rejected
	Version  string `json:"version,omitempty"`
	Previous string `json:"previous_version,omitempty"`
	Reason   string `json:"reason"`
	At       string `json:"at"`
}

var (
	ErrNoSigningKey = errors.New("尚未配置研伴官方签名（公钥/证书未注入），更新服务拒绝处理")
	ErrRejected     = errors.New("更新包校验未通过")
)

// Verifier 验签接口。实现必须在触碰安装目录之前完成校验。
type Verifier interface {
	Verify(p UpdatePending) error
}

// Ed25519Verifier 真实现：验清单签名 + 清单与包的版本/哈希/大小一致。
type Ed25519Verifier struct {
	PublicKey ed25519.PublicKey
}

func (v Ed25519Verifier) Verify(p UpdatePending) error {
	if len(v.PublicKey) != ed25519.PublicKeySize {
		return ErrNoSigningKey
	}
	if p.ManifestPath == "" || p.SignaturePath == "" {
		return fmt.Errorf("%w：缺少签名清单", ErrRejected)
	}
	raw, err := os.ReadFile(p.ManifestPath)
	if err != nil || len(raw) == 0 || len(raw) > 256<<10 {
		return fmt.Errorf("%w：签名清单不可读", ErrRejected)
	}
	sig, err := os.ReadFile(p.SignaturePath)
	if err != nil {
		return fmt.Errorf("%w：签名文件不可读", ErrRejected)
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(v.PublicKey, raw, sig) {
		return fmt.Errorf("%w：发布清单签名无效", ErrRejected)
	}
	var m SignedManifest
	if json.Unmarshal(raw, &m) != nil {
		return fmt.Errorf("%w：发布清单格式无效", ErrRejected)
	}
	sum, size, err := sha256File(p.PackagePath)
	if err != nil {
		return fmt.Errorf("%w：更新包不可读", ErrRejected)
	}
	if m.Repo != ReleaseRepo || m.Version != p.Version ||
		!strings.EqualFold(m.SHA256, sum) || !strings.EqualFold(m.SHA256, p.SHA256) ||
		m.Bytes != size || filepath.Base(p.PackagePath) != m.Asset {
		return fmt.Errorf("%w：签名清单与更新包不一致（版本/哈希/大小）", ErrRejected)
	}
	return nil
}

// AuthenticodeVerifier Windows 代码签名真实现路径：调用系统
// Get-AuthenticodeSignature，要求状态 Valid 且签名者指纹等于注入值。
// 现无代码签名证书，此路径未验（见 INSTALLER-NOTES.md）。
type AuthenticodeVerifier struct {
	Thumbprint string
	// Run 可注入以便测试命令拼装；默认走 PowerShell。
	Run func(packagePath string) (status, thumbprint string, err error)
}

func (v AuthenticodeVerifier) Verify(p UpdatePending) error {
	if strings.TrimSpace(v.Thumbprint) == "" {
		return ErrNoSigningKey
	}
	run := v.Run
	if run == nil {
		run = platformAuthenticode
	}
	status, thumb, err := run(p.PackagePath)
	if err != nil {
		return fmt.Errorf("%w：代码签名检查失败：%v", ErrRejected, err)
	}
	if !strings.EqualFold(status, "Valid") || !strings.EqualFold(strings.ReplaceAll(thumb, " ", ""), strings.ReplaceAll(v.Thumbprint, " ", "")) {
		return fmt.Errorf("%w：代码签名状态 %s 或签名者不符", ErrRejected, status)
	}
	// 哈希仍须与请求一致，双保险。
	sum, _, err := sha256File(p.PackagePath)
	if err != nil || !strings.EqualFold(sum, p.SHA256) {
		return fmt.Errorf("%w：更新包哈希与请求不一致", ErrRejected)
	}
	return nil
}

// DefaultVerifier 按编译期注入选择验签方式；都没注入则返回拒绝型校验器。
func DefaultVerifier() Verifier {
	if updatePublicKeyHex != "" {
		if raw, err := hex.DecodeString(updatePublicKeyHex); err == nil && len(raw) == ed25519.PublicKeySize {
			return Ed25519Verifier{PublicKey: ed25519.PublicKey(raw)}
		}
	}
	if authenticodeThumbprint != "" {
		return AuthenticodeVerifier{Thumbprint: authenticodeThumbprint}
	}
	return rejectVerifier{}
}

type rejectVerifier struct{}

func (rejectVerifier) Verify(UpdatePending) error { return ErrNoSigningKey }

// UpdateService 受限更新执行器。
type UpdateService struct {
	Installer *Installer
	Verifier  Verifier
	// AllowedPackageDir 更新包白名单目录（%ProgramData%\Yanban\updates）。
	// 空表示不限制（仅测试/仅为我档本地更新）。
	AllowedPackageDir string
	Now               func() time.Time
}

func (s *UpdateService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Apply 处理一次更新请求。任何失败都保留/回滚旧版并给出明确状态。
func (s *UpdateService) Apply(p UpdatePending) UpdateResult {
	res := UpdateResult{Version: p.Version, At: s.now().UTC().Format(time.RFC3339)}
	reject := func(err error) UpdateResult {
		res.Status = "rejected"
		res.Reason = err.Error()
		return res
	}

	// 路径白名单：包必须在 updates 目录内，防任意路径投递。
	if s.AllowedPackageDir != "" {
		absPkg, err1 := filepath.Abs(p.PackagePath)
		absDir, err2 := filepath.Abs(s.AllowedPackageDir)
		if err1 != nil || err2 != nil || !strings.HasPrefix(strings.ToLower(absPkg), strings.ToLower(absDir)+string(filepath.Separator)) {
			return reject(fmt.Errorf("%w：更新包不在允许目录 %s 内", ErrRejected, s.AllowedPackageDir))
		}
	}
	cls := ClassifyTarget(p.InstallDir)
	if cls.Kind != TargetExisting {
		return reject(fmt.Errorf("%w：目标不是已有研伴安装目录：%s", ErrRejected, cls.Reason))
	}
	res.Previous = cls.ExistingVersion
	if cls.ExistingVersion != "" {
		cmp, err := CompareVersion(p.Version, cls.ExistingVersion)
		if err != nil {
			return reject(err)
		}
		if cmp <= 0 {
			return reject(fmt.Errorf("%w：只许升级不许降级/重装同版（当前 %s，请求 %s）", ErrRejected, cls.ExistingVersion, p.Version))
		}
	}
	// 哈希先行（便宜且挡住损坏包），再验签。两者都在动旧版之前。
	sum, _, err := sha256File(p.PackagePath)
	if err != nil {
		return reject(fmt.Errorf("%w：更新包不可读：%v", ErrRejected, err))
	}
	if !strings.EqualFold(sum, p.SHA256) {
		return reject(fmt.Errorf("%w：更新包哈希不一致（可能下载损坏），已保留旧版本", ErrRejected))
	}
	verifier := s.Verifier
	if verifier == nil {
		verifier = DefaultVerifier()
	}
	if err := verifier.Verify(p); err != nil {
		if errors.Is(err, ErrNoSigningKey) {
			res.Status = "pending_confirmation"
			res.Reason = err.Error() + "；已保留旧版本 " + cls.ExistingVersion + "，待正式签名配置后或经管理员确认手动更新"
			return res
		}
		return reject(err)
	}

	scope, _ := ParseScope(p.Scope)
	if scope == "" {
		if m, ok := readManifest(p.InstallDir); ok {
			scope, _ = ParseScope(strings.ToLower(m.Scope))
		}
	}
	if scope == "" {
		scope = ScopeAllUsers
	}
	// 复用安装器覆盖升级：内部已含备份/回滚/数据保留。
	// 更新服务以 SYSTEM 运行不弹 UAC；若仍无权限，Install 返回
	// ErrNeedsAdmin，这里转 pending_confirmation 明示，不静默。
	_, err = s.Installer.Install(InstallOptions{
		Scope: scope, Target: p.InstallDir, Version: p.Version,
		Payload: p.PackagePath, SelfExe: "", // 卸载程序不随更新替换自身
		NoRegistry: false,
	})
	if err != nil {
		if errors.Is(err, ErrNeedsAdmin) {
			res.Status = "pending_confirmation"
			res.Reason = "无更新权限，已保留旧版本 " + cls.ExistingVersion + "，待管理员确认：" + err.Error()
			return res
		}
		res.Status = "rolled_back"
		res.Reason = "更新失败已回滚旧版本 " + cls.ExistingVersion + "：" + err.Error()
		return res
	}
	res.Status = "ok"
	res.Reason = fmt.Sprintf("已从 %s 更新到 %s，项目/设置数据已保留", cls.ExistingVersion, p.Version)
	return res
}

// UpdateDataDir %ProgramData%\Yanban（更新请求/结果/包的落点）。
func UpdateDataDir() string {
	if v := os.Getenv("ProgramData"); v != "" {
		return filepath.Join(v, DirName)
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(`C:\ProgramData`, DirName)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", DirName+"-update")
}

// RunUpdateService 计划任务入口：读 pending -> 处理 -> 写 result -> 退出（不常驻）。
func RunUpdateService(svc *UpdateService, pendingPath, resultPath string) (UpdateResult, error) {
	raw, err := os.ReadFile(pendingPath)
	if err != nil {
		return UpdateResult{}, fmt.Errorf("无待处理更新请求：%w", err)
	}
	var p UpdatePending
	if json.Unmarshal(trimBOM(raw), &p) != nil {
		res := UpdateResult{Status: "rejected", Reason: "更新请求格式无效，已保留旧版本", At: svc.now().UTC().Format(time.RFC3339)}
		_ = writeResult(resultPath, res)
		return res, nil
	}
	res := svc.Apply(p)
	if err := writeResult(resultPath, res); err != nil {
		return res, err
	}
	_ = os.Remove(pendingPath)
	return res, nil
}

func writeResult(path string, res UpdateResult) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	return writeFileAtomic(path, append(raw, '\n'))
}

// TaskXML 受限更新计划任务定义：SYSTEM、最高权限、触发器在 2099 年
// （平时永不自启）、只许按需激活、动作写死为安装目录内
// Uninstall.exe --update-service，不接受任意命令/参数。
// 用 XML 注册避开 schtasks /sd 的区域日期格式问题（旧版 1.3.14 教训）。
func TaskXML(installDir string) string {
	exe := filepath.Join(installDir, UninstallerExe)
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>研伴受限更新服务：仅在点击更新时激活，只处理研伴官方签名包，失败回滚，完成后自动停止。</Description></RegistrationInfo>
  <Triggers><TimeTrigger><StartBoundary>2099-01-01T00:00:00</StartBoundary><Enabled>true</Enabled></TimeTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
  <Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>false</StartWhenAvailable><RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable><AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>false</Hidden><RunOnlyIfIdle>false</RunOnlyIfIdle><WakeToRun>false</WakeToRun><ExecutionTimeLimit>PT1H</ExecutionTimeLimit><Priority>7</Priority></Settings>
  <Actions Context="Author"><Exec><Command>` + esc(exe) + `</Command><Arguments>--update-service</Arguments></Exec></Actions>
</Task>
`
}
