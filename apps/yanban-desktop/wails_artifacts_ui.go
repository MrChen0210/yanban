package main

// 产物主页面（artifacts.js）接线：补主页面需要的动作：
// 重命名/复制/清空回收站/恢复旧版本/收藏显式设置/产物位置/在文件夹
// 中显示/多格式导出/CloudBase 分享。列表与增删改查复用既有动作。
import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// artifactBlankTemplate 与前端 artBlankTemplate / Rust blank_template 一致：
// 新建时前端只传 kind+title，模板正文由后端填。
func artifactBlankTemplate(kind string) string {
	switch kind {
	case "doc", "markdown", "text":
		return "# 未命名文档\n\n在这里写正文。支持标题、列表、引用和表格，切到「预览」看排版效果。\n\n## 第一节\n\n- 要点一\n- 要点二\n"
	case "sheet", "csv":
		return "项目\t内容\t备注\n示例行\t在这里填\t可增删行列\n第二行\t\t"
	case "chart", "json":
		return "{\n  \"title\": \"未命名图表\",\n  \"unit\": \"\",\n  \"threshold\": null,\n  \"thresholdLabel\": \"\",\n  \"data\": [[\"类别一\", 12], [\"类别二\", 26], [\"类别三\", 18], [\"类别四\", 31]]\n}"
	case "web", "html":
		return "<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\">\n<title>未命名网页</title>\n<style>body{font-family:\"PingFang SC\",\"Microsoft YaHei\",sans-serif;margin:40px auto;max-width:560px;padding:0 20px;color:#1F1F1F}p{color:#555;line-height:1.7}</style>\n</head><body>\n<h1>未命名网页</h1>\n<p>在这里写网页内容。切到「源码」改这里，预览会实时更新。</p>\n</body></html>"
	case "code":
		return "# 未命名脚本\n# 切到「编辑」写代码，保存后生成新版本\n\ndef main():\n    print(\"你好，研伴\")\n\nif __name__ == \"__main__\":\n    main()\n"
	case "slides":
		return "演示文稿\n# 未命名演示\n副标题写在这里\n---\n第一部分\n## 这一页讲什么\n- 要点一\n- 要点二\n---\n总结\n## 结论\n- 结论一\n- 下一步"
	}
	return ""
}

// ---- 产物位置（root） ----

type artifactRootConfig struct {
	Base string `json:"base"`
}

func (s *artifactStore) rootConfigPath() string {
	return filepath.Join(filepath.Dir(s.path), "artifacts-root.json")
}

func (s *artifactStore) rootInfo() map[string]any {
	base := filepath.Dir(s.path)
	if data, err := os.ReadFile(s.rootConfigPath()); err == nil {
		var cfg artifactRootConfig
		if json.Unmarshal(data, &cfg) == nil && strings.TrimSpace(cfg.Base) != "" {
			base = cfg.Base
		}
	}
	return map[string]any{
		"base": base, "artifacts_dir": filepath.Join(base, "Artifacts"),
		"configurable": true,
	}
}

func (s *artifactStore) artifactsDir() string {
	dir, _ := s.rootInfo()["artifacts_dir"].(string)
	return dir
}

func (s *artifactStore) setRoot(base string) (map[string]any, error) {
	base = strings.TrimSpace(base)
	if base == "" || strings.ContainsRune(base, 0) {
		return nil, errors.New("产物位置不能为空")
	}
	abs, err := filepath.Abs(base)
	if err != nil {
		return nil, errors.New("产物位置不合法")
	}
	if err := os.MkdirAll(filepath.Join(abs, "Artifacts"), 0700); err != nil {
		return nil, fmt.Errorf("无法在该位置创建 Artifacts 文件夹：%w", err)
	}
	// 已有导出文件复制到新位置，原位置保留（与界面文案一致）。
	oldDir := s.artifactsDir()
	newDir := filepath.Join(abs, "Artifacts")
	if oldDir != newDir {
		if entries, err := os.ReadDir(oldDir); err == nil {
			for _, e := range entries {
				if !e.Type().IsRegular() {
					continue
				}
				dst := filepath.Join(newDir, e.Name())
				if _, err := os.Stat(dst); err == nil {
					continue
				}
				if data, err := os.ReadFile(filepath.Join(oldDir, e.Name())); err == nil {
					_ = os.WriteFile(dst, data, 0600)
				}
			}
		}
	}
	if err := durableWriteJSON(s.rootConfigPath(), artifactRootConfig{Base: abs}, 0600); err != nil {
		return nil, err
	}
	return s.rootInfo(), nil
}

// writeArtifactFile 把字节写进产物目录，重名自动加序号绝不覆盖。
func (s *artifactStore) writeArtifactFile(title, ext string, data []byte) (string, error) {
	dir := s.artifactsDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	stem := artifactSanitizeFilename(title, "artifact")
	for i := 0; i < 1000; i++ {
		name := stem + ext
		if i > 0 {
			name = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		cand := filepath.Join(dir, name)
		f, err := os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if _, se := os.Stat(cand); se == nil {
				continue
			}
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(cand)
			return "", err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(cand)
			return "", err
		}
		return cand, nil
	}
	return "", errors.New("同名文件过多，无法分配新文件名")
}

// revealArtifactFile 在系统文件管理器中定位文件（真打开，不假装）。
func revealArtifactFile(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,"+path)
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(path))
	}
	noConsoleWindow(cmd) // GUI 文件管理器：只禁控制台黑框，不 HideWindow（会把文件夹窗口一起藏掉）
	// explorer.exe 定位成功也常返回非零退出码，只看能否启动。
	return cmd.Start()
}

// ---- CloudBase 分享（协议与 Rust artifact_share_* 一致） ----

func artifactShareCode4() string {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "AB12"
	}
	out := make([]byte, 4)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

func (s *artifactStore) shareCredentials() (endpoint, token string, loggedIn bool) {
	if s.shareCreds != nil {
		return s.shareCreds()
	}
	return wechatAuthEndpoint(), "", false
}

func (s *artifactStore) shareRequest(ctx context.Context, action string, body map[string]any) (map[string]any, error) {
	endpoint, token, loggedIn := s.shareCredentials()
	if v := strings.TrimSpace(os.Getenv("YANBAN_SHARE_ENDPOINT")); v != "" {
		endpoint = v
	}
	if endpoint == "" {
		return nil, errors.New("CloudBase 分享中继未开通：未配置登录/分享服务地址，不生成链接")
	}
	if !loggedIn || token == "" {
		return nil, errors.New("请先在研伴登录账号后再分享；分享走 CloudBase 中转")
	}
	body["action"] = action
	body["access_token"] = token
	body["token"] = token
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("创建分享请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("CloudBase 分享中继连接失败，请检查网络后重试")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.New("CloudBase 分享中继返回读取失败")
	}
	var value map[string]any
	if json.Unmarshal(data, &value) != nil {
		return nil, errors.New("CloudBase 分享中继返回格式无效")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || value["ok"] == false {
		msg := ""
		if e, ok := value["error"].(map[string]any); ok {
			msg, _ = e["message"].(string)
		}
		if msg == "" {
			msg, _ = value["message"].(string)
		}
		if msg == "" {
			msg = "CloudBase 分享中继拒绝了本次请求"
		}
		return nil, errors.New(msg)
	}
	if d, ok := value["data"].(map[string]any); ok {
		return d, nil
	}
	return value, nil
}
