package main

// BATCH13: probe_filesystem_write —— 安全边界内的写探针（仅白名单根目录、只写单个普通文件）。
// 安全边界：
//   - 仅允许 s.probeRoots / YANBAN_PROBE_ROOTS / 默认状态目录（与 probe_filesystem 相同白名单）；
//   - 拒绝 UNC/设备路径、.. 穿越、绝对越界、符号链接/junction 逃逸、密钥/凭据类文件名（probeSensitiveName）；
//   - 文件名合法（Windows 保留名/非法字符拒绝），内容上限 4096 字节；
//   - 默认不覆盖已有文件（overwrite=false 用 O_EXCL）；overwrite=true 走临时文件+fsync+原子替换；
//   - 写后回读校验 SHA-256，失败删除半成品并明确报错。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const probeWriteMaxBytes = 4096

func probeValidFilename(name string) error {
	if name == "" || name == "." || name == ".." || len(name) > 120 || !utf8.ValidString(name) {
		return errors.New("文件名不合法")
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return errors.New("文件名不能以空格或句点结尾")
	}
	if strings.ContainsAny(name, `<>:"/\|?*`) || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return errors.New("文件名包含非法字符")
	}
	base := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return errors.New("文件名是系统保留设备名，拒绝写入")
	}
	return nil
}

func (s *ecosystemService) resolveProbeWriteTarget(raw string) (target, root, rootCanonical string, err error) {
	p := strings.TrimSpace(raw)
	if p == "" || len(p) > 1024 || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 }) >= 0 {
		return "", "", "", errors.New("path 必填且必须是合法路径（不含控制字符）")
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return "", "", "", errors.New("不允许写入 UNC/设备路径")
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", "", "", errors.New("路径不允许包含 .. 越界片段")
		}
	}
	if vol := filepath.VolumeName(p); vol != "" && !filepath.IsAbs(p) {
		return "", "", "", errors.New("路径必须是绝对路径，或相对白名单根目录的路径")
	}
	roots := s.probeWhitelistRoots()
	if len(roots) == 0 {
		return "", "", "", errors.New("未配置允许写入的白名单目录")
	}
	candidates := []string{}
	if filepath.IsAbs(p) {
		candidates = append(candidates, filepath.Clean(p))
	} else {
		candidates = append(candidates, filepath.Clean(filepath.Join(filepath.Dir(s.path), p)))
		for _, r := range roots {
			candidates = append(candidates, filepath.Clean(filepath.Join(r, p)))
		}
	}
	matchedRoot := ""
	clean := ""
	for _, c := range candidates {
		for _, r := range roots {
			if pathWithinRoot(r, c) && len(r) > len(matchedRoot) {
				matchedRoot, clean = r, c
			}
		}
		if matchedRoot != "" {
			break
		}
	}
	if matchedRoot == "" {
		return "", "", "", errors.New("路径不在允许写入的白名单目录内")
	}
	rel, relErr := filepath.Rel(matchedRoot, clean)
	if relErr != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
		return "", "", "", errors.New("写入探针只允许在白名单根目录下创建单个文件，不支持嵌套目录")
	}
	if probeSensitiveName(rel) || probeSensitiveName(filepath.Base(clean)) {
		return "", "", "", errors.New("该目标属于密钥或凭据类敏感文件，禁止写入")
	}
	if err := probeValidFilename(filepath.Base(clean)); err != nil {
		return "", "", "", err
	}
	if strings.HasSuffix(strings.ToLower(rel), ".dpapi") || probeSensitiveName(rel) {
		return "", "", "", errors.New("敏感/凭据类文件禁止写入")
	}
	canonicalRoot := matchedRoot
	if r, e := filepath.EvalSymlinks(matchedRoot); e != nil {
		return "", "", "", errors.New("白名单目录不存在或无法访问")
	} else {
		canonicalRoot = filepath.Clean(r)
	}
	parentCanonical, e := filepath.EvalSymlinks(filepath.Dir(clean))
	if e != nil {
		return "", "", "", errors.New("目标父目录不存在或无法访问")
	}
	if !pathWithinRoot(canonicalRoot, filepath.Clean(parentCanonical)) {
		return "", "", "", errors.New("路径通过符号链接/junction 越出白名单目录，已拒绝")
	}
	// 目标已存在时拒绝符号链接/重解析点/目录。
	if info, e := os.Lstat(clean); e == nil {
		if info.Mode()&os.ModeSymlink != 0 || sandboxIsReparse(info) {
			return "", "", "", errors.New("目标为符号链接/重解析点，拒绝写入")
		}
		if !info.Mode().IsRegular() {
			return "", "", "", errors.New("目标不是普通文件，拒绝写入")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", "", "", errors.New("目标路径无法访问")
	}
	return clean, matchedRoot, canonicalRoot, nil
}

func (s *ecosystemService) actionProbeFilesystemWrite(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Path      string `json:"path"`
		Content   string `json:"content"`
		Overwrite bool   `json:"overwrite"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	if len([]byte(in.Content)) > probeWriteMaxBytes {
		return nil, true, errors.New("content 超过写探针上限（4096 字节）")
	}
	target, root, _, err := s.resolveProbeWriteTarget(in.Path)
	if err != nil {
		return nil, true, err
	}
	data := []byte(in.Content)
	sum := sha256.Sum256(data)
	wantSHA := hex.EncodeToString(sum[:])
	_, statErr := os.Lstat(target)
	existed := statErr == nil
	if existed && !in.Overwrite {
		return nil, true, errors.New("目标文件已存在；如需覆盖请显式传 overwrite=true")
	}
	if existed {
		// 覆盖走原子替换；保留原只读权限检查（只读文件替换失败会明确报错）。
		if err := durableAtomicWrite(target, data, 0600); err != nil {
			return nil, true, errors.New("写入探针文件失败：" + err.Error())
		}
	} else {
		f, oe := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if oe != nil {
			if errors.Is(oe, os.ErrExist) {
				return nil, true, errors.New("目标文件已存在；如需覆盖请显式传 overwrite=true")
			}
			return nil, true, errors.New("写入探针文件失败：" + oe.Error())
		}
		_, werr := f.Write(data)
		if werr == nil {
			werr = f.Sync()
		}
		if ce := f.Close(); werr == nil {
			werr = ce
		}
		if werr != nil {
			_ = os.Remove(target)
			return nil, true, errors.New("写入探针文件失败：" + werr.Error())
		}
	}
	got, re := os.ReadFile(target)
	if re != nil || len(got) > probeWriteMaxBytes {
		_ = os.Remove(target)
		return nil, true, errors.New("写探针回读校验失败")
	}
	gotSum := sha256.Sum256(got)
	if hex.EncodeToString(gotSum[:]) != wantSHA {
		_ = os.Remove(target)
		return nil, true, errors.New("写探针回读内容与写入不一致，已清理")
	}
	return map[string]any{
		"ok": true, "written": true, "read_only": false,
		"path": target, "root": root, "bytes": len(data), "sha256": wantSHA,
		"created": !existed, "overwritten": existed, "verified": true,
		"note": "仅白名单根目录单文件写探针（≤4096 字节，禁止敏感文件/链接逃逸）；不提供删除/执行/任意路径写入",
	}, true, nil
}