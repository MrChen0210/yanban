package main

// CLI 提供方实例配置（设置·模型高级设置）：显示名称、可执行文件路径、
// 环境变量。真落盘（providerProtect 加密，与模型密钥同一凭据保护）、
// 真生效：路径覆盖参与 probe/login/chat 的命令查找，环境变量在
// isolatedEnv 注入子进程。密钥类环境变量值不回显给界面（只回
// secret 标记与空值，保存时空值=保留原值），避免明文进 WebView。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type cliEnvEntry struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

type cliProviderConfig struct {
	Label      string        `json:"label,omitempty"`
	Executable string        `json:"executable,omitempty"`
	Env        []cliEnvEntry `json:"env,omitempty"`
}

type cliConfigFile struct {
	Providers map[string]cliProviderConfig `json:"providers"`
}

var cliEnvKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// 不许覆盖隔离授权目录与进程关键变量，否则会挤掉本机登录或破坏子进程。
var cliEnvBlocked = map[string]bool{
	"CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true, "YANBAN_CLI_ISOLATED": true,
	"HOME": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
	"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true,
}

func cliEnvIsSecret(key string) bool {
	k := strings.ToUpper(key)
	for _, marker := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "PRIVATE"} {
		if strings.Contains(k, marker) {
			return true
		}
	}
	return false
}

func (m *cliManager) cliConfigPath() string {
	return filepath.Join(m.authRoot, "provider-config.dpapi")
}

func (m *cliManager) readCLIConfigs() (cliConfigFile, error) {
	out := cliConfigFile{Providers: map[string]cliProviderConfig{}}
	raw, err := os.ReadFile(m.cliConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	plain, err := providerProtect(raw, false)
	if err != nil {
		return out, err
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &out); err != nil {
		return out, err
	}
	if out.Providers == nil {
		out.Providers = map[string]cliProviderConfig{}
	}
	return out, nil
}

func (m *cliManager) cliConfig(id string) cliProviderConfig {
	all, err := m.readCLIConfigs()
	if err != nil {
		return cliProviderConfig{}
	}
	return all.Providers[id]
}

// cliConfigView 是给界面的形状：密钥值不回显。
func cliConfigView(cfg cliProviderConfig) cliProviderConfig {
	view := cliProviderConfig{Label: cfg.Label, Executable: cfg.Executable}
	for _, e := range cfg.Env {
		entry := cliEnvEntry{Key: e.Key, Secret: e.Secret || cliEnvIsSecret(e.Key)}
		if !entry.Secret {
			entry.Value = e.Value
		}
		view.Env = append(view.Env, entry)
	}
	return view
}

type cliConfigPatch struct {
	Label      *string        `json:"label"`
	Executable *string        `json:"executable"`
	Env        *[]cliEnvEntry `json:"env"`
}

// updateCLIConfig 合并保存一个 CLI 的配置；env 给出即整表替换，
// 其中密钥条目空值表示保留原值（界面不回显密钥）。
func (m *cliManager) updateCLIConfig(id string, patch cliConfigPatch) (cliProviderConfig, error) {
	if _, ok := cliSpecByID(id); !ok {
		return cliProviderConfig{}, errors.New("不支持的 CLI 提供方：" + id)
	}
	all, err := m.readCLIConfigs()
	if err != nil {
		return cliProviderConfig{}, errors.New("提供方配置存储不可用，未保存")
	}
	cfg := all.Providers[id]
	if patch.Label != nil {
		label := strings.TrimSpace(*patch.Label)
		if label == "" || len([]rune(label)) > 60 {
			return cliProviderConfig{}, errors.New("显示名称不能为空且最长 60 字")
		}
		cfg.Label = label
	}
	if patch.Executable != nil {
		exe := strings.TrimSpace(*patch.Executable)
		if exe != "" {
			if !filepath.IsAbs(exe) {
				return cliProviderConfig{}, errors.New("可执行文件路径须填完整路径（例如 C:\\Tools\\codex.cmd），或留空自动发现")
			}
			if st, err := os.Stat(exe); err != nil || st.IsDir() {
				return cliProviderConfig{}, errors.New("可执行文件不存在：" + exe + "，请检查路径或留空自动发现")
			}
		}
		cfg.Executable = exe
	}
	if patch.Env != nil {
		old := map[string]cliEnvEntry{}
		for _, e := range cfg.Env {
			old[strings.ToUpper(e.Key)] = e
		}
		env := []cliEnvEntry{}
		seen := map[string]bool{}
		for _, e := range *patch.Env {
			key := strings.TrimSpace(e.Key)
			if key == "" {
				continue
			}
			if !cliEnvKeyRe.MatchString(key) {
				return cliProviderConfig{}, errors.New("环境变量名不合法：" + key + "（只能字母、数字、下划线且不以数字开头）")
			}
			upper := strings.ToUpper(key)
			if cliEnvBlocked[upper] {
				return cliProviderConfig{}, errors.New("环境变量 " + key + " 由研伴隔离授权管理，不能覆盖")
			}
			if seen[upper] {
				return cliProviderConfig{}, errors.New("环境变量重复：" + key)
			}
			seen[upper] = true
			value := e.Value
			secret := e.Secret || cliEnvIsSecret(key)
			if secret && value == "" {
				if prev, ok := old[upper]; ok {
					value = prev.Value
				}
			}
			if len(value) > 4096 || strings.ContainsAny(value, "\r\n\x00") {
				return cliProviderConfig{}, errors.New("环境变量 " + key + " 的值过长或含换行")
			}
			env = append(env, cliEnvEntry{Key: key, Value: value, Secret: secret})
		}
		if len(env) > 32 {
			return cliProviderConfig{}, errors.New("环境变量最多 32 个")
		}
		cfg.Env = env
	}
	all.Providers[id] = cfg
	raw, err := json.Marshal(all)
	if err != nil {
		return cliProviderConfig{}, err
	}
	defer clear(raw)
	protected, err := providerProtect(raw, true)
	if err != nil {
		return cliProviderConfig{}, errors.New("提供方配置加密存储失败，未保存")
	}
	if err := os.MkdirAll(m.authRoot, 0700); err != nil {
		return cliProviderConfig{}, err
	}
	if err := durableAtomicWrite(m.cliConfigPath(), protected, 0600); err != nil {
		return cliProviderConfig{}, err
	}
	m.invalidate()
	return cliConfigView(cfg), nil
}

// resolvePath 优先用用户配置的可执行文件路径（文件还在才用），
// 否则走自动发现。
func (m *cliManager) resolvePath(spec cliSpec) (string, error) {
	if exe := strings.TrimSpace(m.cliConfig(spec.id).Executable); exe != "" {
		if st, err := os.Stat(exe); err == nil && !st.IsDir() {
			return exe, nil
		}
		return "", errors.New("配置的可执行文件不存在：" + exe)
	}
	return m.look(spec.cmd)
}
