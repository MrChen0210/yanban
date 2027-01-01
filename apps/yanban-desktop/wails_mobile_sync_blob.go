package main

// 桌面端与 yanbanAuth 私有云存储块接口对接：
// 原始字节分块上传（每块 384KiB，base64 后 512KiB），云端合并并校验 SHA-256；
// 下载经归属校验后的临时签名 URL 直接拉取，绕过云函数响应 4MB 上限。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	syncBlobPartSize     = 384 * 1024
	syncBlobMaxParts     = 64
	syncBlobMaxBytes     = syncBlobPartSize * syncBlobMaxParts
	syncInlineLimitBytes = 90 * 1024
)

type mobileSyncBlobTransport interface {
	msyncUploadBlob(ctx context.Context, accessToken, expectedSHA, ext string, data []byte) (string, error)
	msyncDownloadBlob(ctx context.Context, accessToken, fileID, expectedSHA string) ([]byte, error)
}

func cleanSyncExt(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch ext {
	case "json", "md", "txt", "csv", "tsv", "html", "htm", "py", "js", "ts", "css", "log", "xml", "yaml", "yml",
		"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "png", "jpg", "jpeg", "webp", "gif", "zip", "svg", "bin":
		return ext
	}
	return "bin"
}

func (c *miniQRClient) msyncUploadBlob(ctx context.Context, accessToken, expectedSHA, ext string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > syncBlobMaxBytes {
		return "", errors.New("同步文件为空或超过 32MB 上限")
	}
	sum := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(sum[:])
	if expectedSHA != "" && !strings.EqualFold(expectedSHA, actualSHA) {
		return "", errors.New("本地同步文件哈希计算不一致")
	}
	ext = cleanSyncExt(ext)
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return "", err
	}
	uploadID := "up_" + hex.EncodeToString(idBytes[:])
	partCount := (len(data) + syncBlobPartSize - 1) / syncBlobPartSize
	partIDs := make([]string, 0, partCount)
	for i := 0; i < partCount; i++ {
		start := i * syncBlobPartSize
		end := start + syncBlobPartSize
		if end > len(data) {
			end = len(data)
		}
		var out struct {
			FileID string `json:"file_id"`
		}
		err := c.callJSON(ctx, map[string]any{
			"action": "sync_blob_part", "access_token": accessToken,
			"upload_id": uploadID, "sha256": actualSHA,
			"part_index": i, "part_count": partCount, "ext": ext,
			"bytes_base64": base64.StdEncoding.EncodeToString(data[start:end]),
		}, &out)
		if err != nil {
			return "", err
		}
		if out.FileID == "" {
			return "", errors.New("云端未返回分块文件标识")
		}
		partIDs = append(partIDs, out.FileID)
	}
	var finished struct {
		FileID string `json:"file_id"`
	}
	err := c.callJSON(ctx, map[string]any{
		"action": "sync_blob_finish", "access_token": accessToken,
		"upload_id": uploadID, "sha256": actualSHA, "part_count": partCount,
		"part_file_ids": partIDs, "ext": ext,
	}, &finished)
	if err != nil {
		return "", err
	}
	if finished.FileID == "" {
		return "", errors.New("云端文件合并失败")
	}
	return finished.FileID, nil
}

func (c *miniQRClient) msyncDownloadBlob(ctx context.Context, accessToken, fileID, expectedSHA string) ([]byte, error) {
	if strings.TrimSpace(fileID) == "" {
		return nil, errors.New("缺少云端文件标识")
	}
	var signed struct {
		URL string `json:"url"`
	}
	if err := c.callJSON(ctx, map[string]any{
		"action": "sync_blob_url", "access_token": accessToken, "file_id": fileID,
	}, &signed); err != nil {
		return nil, err
	}
	u, err := url.Parse(signed.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, errors.New("云端临时下载地址不安全或无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载云端文件失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载云端文件返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, syncBlobMaxBytes+1))
	if err != nil || len(data) > syncBlobMaxBytes {
		return nil, errors.New("云端文件读取超限")
	}
	if expectedSHA != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), expectedSHA) {
			return nil, errors.New("云端文件哈希校验失败")
		}
	}
	return data, nil
}
