package main

// 协作/对话附件落盘：POST /migration/attachment-add {name, base64}
// 文件按内容哈希存到状态目录 attachments/（同内容去重），返回
// {name, kind, path, text, deduplicated}。文本类提取正文（与知识库
// 同一解析器），图片 kind=image 只给本机路径——当前模型通道不直接
// 看图，界面文案如实说明发送时带路径。单文件上限 32MB。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const attachmentAddMaxBytes = 32 * 1024 * 1024

var attachmentImageExts = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp",
}

func attachmentAddMiddleware(dir string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/migration/attachment-add" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			fail := func(status int, msg string) {
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
			}
			if r.Method != http.MethodPost {
				fail(405, "POST required")
				return
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				fail(403, "forbidden")
				return
			}
			if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
				fail(415, "expected JSON")
				return
			}
			var q struct {
				Name   string `json:"name"`
				Base64 string `json:"base64"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 48*1024*1024))
			dec.DisallowUnknownFields()
			if dec.Decode(&q) != nil {
				fail(400, "请求格式不正确")
				return
			}
			name := knowledgeCleanName(q.Name)
			if name == "" {
				fail(400, "附件名不能为空")
				return
			}
			data, err := base64.StdEncoding.DecodeString(q.Base64)
			if err != nil {
				data, err = base64.RawStdEncoding.DecodeString(q.Base64)
			}
			if err != nil || len(data) == 0 {
				fail(400, "附件内容为空或编码不正确")
				return
			}
			if len(data) > attachmentAddMaxBytes {
				fail(413, "附件超过 32MB 上限，请压缩或拆分后再添加")
				return
			}
			sum := sha256.Sum256(data)
			hash := hex.EncodeToString(sum[:])
			ext := strings.ToLower(filepath.Ext(name))
			attachDir := filepath.Join(dir, "attachments")
			if err := os.MkdirAll(attachDir, 0700); err != nil {
				fail(500, "附件目录不可用")
				return
			}
			target := filepath.Join(attachDir, hash[:16]+"-"+name)
			deduplicated := false
			if st, err := os.Stat(target); err == nil && st.Size() == int64(len(data)) {
				deduplicated = true
			} else if err := durableAtomicWrite(target, data, 0600); err != nil {
				fail(500, "附件保存失败")
				return
			}
			out := map[string]any{
				"ok": true, "name": name, "path": target,
				"deduplicated": deduplicated, "size_bytes": len(data),
			}
			if _, isImage := attachmentImageExts[ext]; isImage {
				out["kind"] = "image"
				out["text"] = ""
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			text := ""
			switch ext {
			case ".txt", ".md", ".markdown", ".csv", ".json", ".log":
				text = string(data)
			default:
				parsed, parseErr := knowledgeParseInput(name, data)
				if parseErr != nil {
					fail(415, "不支持的附件类型（支持 txt/md/csv/json/log/docx/xlsx/pptx/pdf 与常见图片）")
					return
				}
				var b strings.Builder
				for _, block := range parsed.Blocks {
					b.WriteString(block.Text)
					b.WriteString("\n")
				}
				text = b.String()
			}
			text = strings.TrimSpace(text)
			if text == "" {
				fail(422, "附件没有提取到文本内容")
				return
			}
			// 协作消息正文有界：提取文本截到 60000 字并如实标注。
			if runes := []rune(text); len(runes) > 60000 {
				text = string(runes[:60000]) + "\n（附件较长，以上为前 60000 字；全文在本机路径）"
				out["truncated"] = true
			}
			out["kind"] = "text"
			out["text"] = text
			_ = json.NewEncoder(w).Encode(out)
		})
	}
}
