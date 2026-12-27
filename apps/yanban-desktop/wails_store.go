package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
)

type settings struct {
	Appearance string `json:"appearance"`
	FontScale  int    `json:"font_scale"`
	// BATCH16: 全局权限档（allow_all / ask / readonly）；旧文件缺失时按默认 allow_all 读取。
	Permission string `json:"permission"`
	// ECC 内置常驻规则开关（见 wails_ecc_rules.go）。指针区分
	// 「旧存档/旧客户端没带这个字段」（nil = 默认开启）与用户显式关闭。
	ECCSecurity *bool `json:"ecc_security_review"`
	ECCLearning *bool `json:"ecc_continuous_learning"`
	ECCResearch *bool `json:"ecc_research_first"`
}

// normalizeECC 把缺失的 ECC 开关补成默认开启，GET 永远返回明确的
// true/false，设置页不用猜默认态。
func normalizeECC(v *settings) {
	for _, field := range []**bool{&v.ECCSecurity, &v.ECCLearning, &v.ECCResearch} {
		if *field == nil {
			on := true
			*field = &on
		}
	}
}

type preferences struct {
	path string
	mu   sync.Mutex
	// BATCH7: fail-closed 损坏拷贝备份标记。
	recoveredBackup bool
	recoveredFile   string
	backupErr       string
}

func (p *preferences) failCorrupt(primary error) error {
	p.recoveredBackup = false
	p.recoveredFile = ""
	p.backupErr = ""
	bp, be := durableBackupCorrupt(p.path, nil)
	if be != nil {
		p.backupErr = be.Error()
		return fmt.Errorf("%v；损坏文件备份失败：%v", primary, be)
	}
	p.recoveredBackup = true
	p.recoveredFile = bp
	return primary
}

func (p *preferences) recoveryStatus() map[string]any {
	out := map[string]any{"recovered_backup": p.recoveredBackup}
	if p.recoveredFile != "" {
		out["recovered_file"] = p.recoveredFile
	}
	if p.backupErr != "" {
		out["recovered_backup_error"] = p.backupErr
	}
	return out
}

func valid(v settings) bool {
	if v.Appearance != "light" && v.Appearance != "dark" && v.Appearance != "system" {
		return false
	}
	if v.FontScale < 1 || v.FontScale > 6 {
		return false
	}
	if v.Permission == "" {
		return true
	}
	n, ok := normalizePermission(v.Permission)
	return ok && n == v.Permission
}
func (p *preferences) read() (settings, error) {
	var v settings
	data, e := os.ReadFile(p.path)
	if errors.Is(e, os.ErrNotExist) {
		v = settings{Appearance: "system", FontScale: 3, Permission: permAllowAll}
		normalizeECC(&v)
		return v, nil
	}
	if e != nil {
		return v, e
	}
	bad := errors.New("invalid settings data")
	if e = json.Unmarshal(data, &v); e != nil {
		return v, p.failCorrupt(bad)
	}
	if v.Permission == "" {
		v.Permission = permAllowAll
	} else if n, ok := normalizePermission(v.Permission); ok {
		v.Permission = n
	} else {
		return v, p.failCorrupt(bad)
	}
	if !valid(v) {
		return v, p.failCorrupt(bad)
	}
	p.recoveredBackup = false
	p.recoveredFile = ""
	p.backupErr = ""
	normalizeECC(&v)
	return v, nil
}
func (p *preferences) write(v settings) error {
	if v.Permission == "" {
		v.Permission = permAllowAll
	}
	return durableWriteJSON(p.path, v, 0600)
}

// permissionMode 返回当前全局权限档；文件缺失/旧格式默认 allow_all，配置损坏时 fail-closed 为只读。
func (p *preferences) permissionMode() (string, error) {
	if p == nil {
		return permAllowAll, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v, e := p.read()
	if e != nil {
		return permReadonly, e
	}
	n, ok := normalizePermission(v.Permission)
	if !ok {
		return permReadonly, errors.New("invalid permission")
	}
	return n, nil
}

// setPermission 只修改 permission 字段并原子持久化，不动 appearance/font_scale。
func (p *preferences) setPermission(mode string) (string, error) {
	n, ok := normalizePermission(mode)
	if !ok {
		return "", errors.New("invalid permission")
	}
	if p == nil {
		return n, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v, e := p.read()
	if e != nil {
		return "", e
	}
	v.Permission = n
	if e := p.write(v); e != nil {
		return "", e
	}
	return n, nil
}
func (p *preferences) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/permission" {
			w.Header().Set("Cache-Control", "no-store")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", 403)
				return
			}
			switch r.Method {
			case "GET":
				mode, e := p.permissionMode()
				if e != nil {
					presetRecoveryFail(w, "permission storage unavailable", p.recoveryStatus())
					return
				}
				emitChat(w, permissionView(mode))
			case "POST":
				media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if media != "application/json" {
					http.Error(w, "expected JSON", 415)
					return
				}
				defer r.Body.Close()
				var q struct {
					Permission     string `json:"permission"`
					Mode           string `json:"mode"`
					PermissionMode string `json:"permission_mode"`
				}
				d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
				d.DisallowUnknownFields()
				if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
					http.Error(w, "invalid request", 400)
					return
				}
				raw := strings.TrimSpace(q.Permission)
				if raw == "" {
					raw = strings.TrimSpace(q.Mode)
				}
				if raw == "" {
					raw = strings.TrimSpace(q.PermissionMode)
				}
				if _, ok := normalizePermission(raw); !ok {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(400)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": false, "error_code": "invalid_permission", "permission": raw,
						"message":   "权限档仅支持 allow_all（全部允许）、ask（操作前确认）、readonly（只读）",
						"next_step": "请重新选择权限档后重试",
					})
					return
				}
				mode, e := p.setPermission(raw)
				if e != nil {
					presetRecoveryFail(w, "permission storage unavailable", p.recoveryStatus())
					return
				}
				emitChat(w, permissionView(mode))
			default:
				w.Header().Set("Allow", "GET, POST")
				http.Error(w, "method not allowed", 405)
			}
			return
		}
		if r.URL.Path != "/migration/preferences" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		p.mu.Lock()
		defer p.mu.Unlock()
		var v settings
		var e error
		switch r.Method {
		case "GET":
			v, e = p.read()
		case "PUT":
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			defer r.Body.Close()
			var in struct {
				Appearance     string  `json:"appearance"`
				FontScale      int     `json:"font_scale"`
				Permission     *string `json:"permission"`
				PermissionMode *string `json:"permission_mode"`
				ECCSecurity    *bool   `json:"ecc_security_review"`
				ECCLearning    *bool   `json:"ecc_continuous_learning"`
				ECCResearch    *bool   `json:"ecc_research_first"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			d.DisallowUnknownFields()
			if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid settings", 400)
				return
			}
			v = settings{Appearance: in.Appearance, FontScale: in.FontScale, Permission: "", ECCSecurity: in.ECCSecurity, ECCLearning: in.ECCLearning, ECCResearch: in.ECCResearch}
			permRaw := ""
			if in.Permission != nil && strings.TrimSpace(*in.Permission) != "" {
				permRaw = *in.Permission
			} else if in.PermissionMode != nil && strings.TrimSpace(*in.PermissionMode) != "" {
				permRaw = *in.PermissionMode
			}
			if strings.TrimSpace(permRaw) != "" {
				n, ok := normalizePermission(permRaw)
				if !ok {
					http.Error(w, "invalid permission", 400)
					return
				}
				v.Permission = n
			}
			if !valid(v) {
				http.Error(w, "invalid settings", 400)
				return
			}
			old, re := p.read()
			if re != nil {
				e = re
				break
			}
			if strings.TrimSpace(permRaw) == "" {
				// 旧前端只提交外观/字号时保留已持久化的权限档，避免静默重置为 allow_all。
				v.Permission = old.Permission
			}
			if v.ECCSecurity == nil {
				v.ECCSecurity = old.ECCSecurity
			}
			if v.ECCLearning == nil {
				v.ECCLearning = old.ECCLearning
			}
			if v.ECCResearch == nil {
				v.ECCResearch = old.ECCResearch
			}
			e = p.write(v)
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", 405)
			return
		}
		if e != nil {
			presetRecoveryFail(w, "settings storage unavailable", p.recoveryStatus())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// BATCH16: 同时返回 permission（持久字段）与 permission_mode（前端偏好读取别名，与 /migration/permission 对齐）。
		_ = json.NewEncoder(w).Encode(struct {
			Appearance     string `json:"appearance"`
			FontScale      int    `json:"font_scale"`
			Permission     string `json:"permission"`
			PermissionMode string `json:"permission_mode"`
			ECCSecurity    *bool  `json:"ecc_security_review"`
			ECCLearning    *bool  `json:"ecc_continuous_learning"`
			ECCResearch    *bool  `json:"ecc_research_first"`
		}{v.Appearance, v.FontScale, v.Permission, v.Permission, v.ECCSecurity, v.ECCLearning, v.ECCResearch})
	})
}
