package main

// 更新签名协议接线（夜里第三轮）：把 wails_update_protocol.go（Rust
// update/protocol.rs 的 Go 重写）接进现有在线更新检查链路。
//
// 行为对齐 Rust update/auto.rs::release_from_bytes：
//   - 清单若是签名形态（manifest+proof），必须用生产信任根验签通过
//     （清单签名、Muse 证明、SSH 证明、构件签名），验不过直接拒绝，
//     绝不降级按简单清单解析（防篡改降级）。
//   - 简单清单（schema_version/version/windows）维持原有校验。
// 生产公钥逐字复制自 Rust update/client.rs 的 PRODUCTION_*_PUBLIC_KEY。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const updateProductionReleasePublicKey = "c29b95791ab1a39fd5500150063ceff313f814b8bb75c856966ed09651a95719"
const updateProductionMusePublicKey = "f920df0505ee4ceb2d50774de9acb092972b202145559d7ecd15217c81207bf7"
const updateProductionSSHPublicKey = "304dfb73324a1e34b333ebb81bce6b74cc95feca78d7e5d8cdb6a4e2f244d16c"

func updateProductionTrust() updateProtocolTrust {
	return updateProtocolTrust{
		ReleasePublicKey:        updateProductionReleasePublicKey,
		MusePublicKey:           updateProductionMusePublicKey,
		SSHAttestationPublicKey: updateProductionSSHPublicKey,
	}
}

// looksLikeSignedRelease 判断清单是否为签名形态：顶层同时有 manifest 与
// proof 两个对象键。简单清单没有这两个键。
func looksLikeSignedRelease(raw []byte) bool {
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil {
		return false
	}
	_, hasManifest := probe["manifest"]
	_, hasProof := probe["proof"]
	return hasManifest && hasProof
}

// parseOnlineManifestBytes 解析检查更新拉到的清单字节：签名形态走协议
// 验签后转换为在线清单；简单形态走原有解析。loopbackTest 表示清单来自
// 本机回环测试地址（资产地址只许回环）。nowMs 供验签时间窗判断。
// 返回的清单仍须经 validateOnlineManifest 校验（调用方负责）。
func parseOnlineManifestBytes(raw []byte, loopbackTest bool, nowMs uint64) (onlineUpdateManifest, error) {
	if looksLikeSignedRelease(raw) {
		release, err := decodeUpdateProtocolRelease(raw)
		if err != nil {
			return onlineUpdateManifest{}, fmt.Errorf("更新清单签名校验失败：%w", err)
		}
		trust := updateProductionTrust()
		if err := updateProtocolValidateRelease(&release, &trust, nowMs, false); err != nil {
			return onlineUpdateManifest{}, fmt.Errorf("更新清单签名校验失败：%w", err)
		}
		return onlineManifestFromSigned(release.Manifest.Payload)
	}
	var m onlineUpdateManifest
	if json.Unmarshal(raw, &m) != nil {
		return onlineUpdateManifest{}, errors.New("更新信息格式不对，已拒绝，请稍后再试")
	}
	m.Windows.SHA256 = strings.ToLower(m.Windows.SHA256)
	if m.Windows.Delta != nil {
		m.Windows.Delta.SHA256 = strings.ToLower(m.Windows.Delta.SHA256)
		m.Windows.Delta.BaseSHA256 = strings.ToLower(m.Windows.Delta.BaseSHA256)
		m.Windows.Delta.TargetSHA256 = strings.ToLower(m.Windows.Delta.TargetSHA256)
	}
	_ = loopbackTest // 简单清单的回环判定在 validateOnlineManifest
	return m, nil
}

// onlineManifestFromSigned 把已验签的协议清单转成在线更新清单：Windows
// 构件即 setup，名称取 URL 末段，更新说明优先分段版。
func onlineManifestFromSigned(p updateProtocolManifest) (onlineUpdateManifest, error) {
	artifact, ok := p.Artifacts["windows"]
	if !ok {
		return onlineUpdateManifest{}, errors.New("更新清单缺少 Windows 安装包")
	}
	name := path.Base(strings.SplitN(artifact.URL, "?", 2)[0])
	if name == "" || name == "." || name == "/" {
		return onlineUpdateManifest{}, errors.New("更新清单里的安装包名称不对，已拒绝")
	}
	m := onlineUpdateManifest{
		SchemaVersion: 1,
		Version:       p.Version,
		PublishedAt:   time.UnixMilli(int64(p.PublishedAtMs)).UTC().Format("2006-01-02"),
	}
	if p.ReleaseNotesSections != nil {
		m.ReleaseNotes = onlineReleaseNotes{
			New:      p.ReleaseNotesSections.New,
			Improved: p.ReleaseNotesSections.Improved,
			Fixed:    p.ReleaseNotesSections.Fixed,
		}
	}
	if p.FullChangelogURL != nil && strings.TrimSpace(*p.FullChangelogURL) != "" {
		m.FullChangelog = *p.FullChangelogURL
	} else {
		m.FullChangelog = "https://github.com/" + yanbanReleaseRepo + "/releases/tag/v" + p.Version
	}
	m.Windows.Name = name
	m.Windows.URL = artifact.URL
	m.Windows.Size = int64(artifact.Size)
	m.Windows.SHA256 = strings.ToLower(artifact.SHA256)
	return m, nil
}

// runUpdatePatchCLI 是 Rust yanban-patch 的 Go 入口（发布流水线差分补丁
// 生成）：yanban-patch <base.exe> <target.exe> <out.patch> [max_bytes]。
// 退出码与 Rust 版一致：参数不足 2、补丁超上限 3（不写文件）、成功 0
// 并向 stdout 打印一行 JSON 摘要（键名与 Rust 版逐字一致）。
func runUpdatePatchCLI(args []string) int {
	if len(args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: yanban-patch <base.exe> <target.exe> <out.patch> [max_bytes]")
		return 2
	}
	base, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "read base:", err)
		return 1
	}
	target, err := os.ReadFile(args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "read target:", err)
		return 1
	}
	var maxBytes uint64
	if len(args) > 3 {
		maxBytes, _ = strconv.ParseUint(args[3], 10, 64)
	}
	patch, summary, err := makeUpdatePatch(base, target, maxBytes)
	if err != nil {
		if errors.Is(err, errUpdatePatchTooLarge) {
			fmt.Fprintf(os.Stderr, "patch %d bytes exceeds limit %d bytes; ship component package instead\n",
				summary.PatchSize, maxBytes)
			return 3
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.WriteFile(args[2], patch, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write patch:", err)
		return 1
	}
	out, _ := json.Marshal(summary)
	fmt.Println(string(bytes.TrimSpace(out)))
	return 0
}
