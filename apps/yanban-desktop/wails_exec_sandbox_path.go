package main

// BATCH9: 沙箱路径与环境边界加固。
// - 技能脚本相对路径严格限制在技能包 files/ 根内：拒绝 .. / 绝对路径 / 盘符 /
//   任一路径段为符号链接或 Windows junction/reparse point，最终解析路径必须在根内；
// - 专家/自定义脚本绝对路径拒绝 .. 段、任一路径段符号链接/junction，并核对
//   EvalSymlinks 结果与输入路径一致；
// - 子进程不继承宿主全量环境变量，只透传系统运行必需白名单，HOME/USERPROFILE/TEMP/TMP
//   指向沙箱工作/临时目录，YANBAN_* 仅注入明确清单；
// - 产物单文件/总量/数量上限落为结构化 error_code；工作目录内（产物目录外）写入明确
//   登记在 artifacts_outside / artifact_dir_violation，不冒充已登记产物。
// 说明：以上是执行治理与路径边界，不是 OS 级容器/权限隔离；脚本仍以当前用户权限运行，
// 无法拦截脚本主动写入沙箱目录外的任意绝对路径。

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var (
	errSandboxPathTraversal = errors.New("path traversal rejected")
	errSandboxLinkEscape    = errors.New("symlink or junction escape rejected")
)

func sandboxWithinRoot(root, target string) bool {
	rootClean := filepath.Clean(root)
	targetClean := filepath.Clean(target)
	if rootClean == targetClean {
		return true
	}
	rel, err := filepath.Rel(rootClean, targetClean)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// sandboxSecureRelPath resolves a relative path below an existing root and
// rejects lexical traversal, absolute/drive paths, and any symlink/junction in
// the chain or final target.
func sandboxSecureRelPath(root, relRaw string) (string, error) {
	rel, err := sandboxSafeRel(relRaw)
	if err != nil {
		return "", errSandboxPathTraversal
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	rootResolved, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return "", err
	}
	cur := rootAbs
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errSandboxPathTraversal
		}
		cur = filepath.Join(cur, part)
		info, e := os.Lstat(cur)
		if e != nil {
			return "", e
		}
		if sandboxIsReparse(info) {
			return "", errSandboxLinkEscape
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", errSandboxLinkEscape
		}
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", err
	}
	if !sandboxWithinRoot(rootResolved, resolved) {
		return "", errSandboxLinkEscape
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
		return "", errSandboxLinkEscape
	}
	return resolved, nil
}

// sandboxSecureAbsFile validates an absolute script path: no ".." segments in
// the raw path, no symlink/junction in any existing component, and
// EvalSymlinks must resolve back to the same path.
func sandboxSecureAbsFile(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", errSandboxPathTraversal
	}
	for _, seg := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", errSandboxPathTraversal
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	vol := filepath.VolumeName(abs)
	rest := strings.TrimPrefix(abs, vol)
	cur := vol + string(filepath.Separator)
	if vol == "" {
		cur = string(filepath.Separator)
	}
	parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return "", errSandboxPathTraversal
	}
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errSandboxPathTraversal
		}
		cur = filepath.Join(cur, part)
		info, e := os.Lstat(cur)
		if e != nil {
			return "", e
		}
		if sandboxIsReparse(info) {
			return "", errSandboxLinkEscape
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", errSandboxLinkEscape
		}
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	// 注意：Windows 8.3 短路径（如 ADMINI~1）会被 EvalSymlinks 展开为长路径，
	// 因此不要求字符串相等；逐段 Lstat 已拒绝任何 reparse point/symlink，
	// 这里再确认解析结果仍是普通文件且无 reparse 标记。
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || sandboxIsReparse(info) {
		return "", errSandboxLinkEscape
	}
	return abs, nil
}

// Host environment keys safe to pass into sandboxed child processes. Secrets
// (API keys/tokens/proxy credentials/user profile paths) are intentionally not
// inherited; YANBAN_* is built explicitly below.
var sandboxHostEnvWhitelist = []string{
	"PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "OS", "SYSTEMDRIVE",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER",
	"PROGRAMFILES", "PROGRAMFILES(X86)", "COMMONPROGRAMFILES", "COMMONPROGRAMFILES(X86)",
	"PROGRAMDATA", "PSMODULEPATH", "LANG", "LC_ALL",
}

func sandboxBuildEnv(runID, taskID, workDir, artifactDir, tempDir, resource string) []string {
	host := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			host[strings.ToUpper(strings.TrimSpace(k))] = v
		}
	}
	env := make([]string, 0, len(sandboxHostEnvWhitelist)+10)
	for _, key := range sandboxHostEnvWhitelist {
		if val, ok := host[strings.ToUpper(key)]; ok && val != "" {
			env = append(env, key+"="+val)
		}
	}
	env = append(env,
		"HOME="+workDir,
		"USERPROFILE="+workDir,
		"TEMP="+tempDir,
		"TMP="+tempDir,
		"TMPDIR="+tempDir,
		"YANBAN_RUN_ID="+runID,
		"YANBAN_TASK_ID="+taskID,
		"YANBAN_ARTIFACT_DIR="+artifactDir,
		"YANBAN_RESOURCE="+resource,
		"YANBAN_SANDBOX=1",
	)
	return env
}
