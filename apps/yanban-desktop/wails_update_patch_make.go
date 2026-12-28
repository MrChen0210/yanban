package main

// Go 重写 crates/yanban-core/src/bin/yanban-patch.rs（B 类：差分补丁生成）。
// 与 Rust 版相同契约：以上一版主程序为 zstd 原始字典（dict id 0）、窗口
// 2^27、带帧校验和，生成后立即用同一字典还原并逐字节比对；超过上限
// 返回 errUpdatePatchTooLarge（Rust 版退出码 3，流水线改发组件包）。
// 补丁是标准 zstd 帧，现有 Go 还原路径（wails_update_online.go 的
// WithDecoderDictRaw(0, base) + 最大窗口 2^27）与 Rust restore_patch
// 均可还原。压缩等级：Rust 用 zstd 19 级，klauspost 只有分档等级，
// 这里用 SpeedBestCompression，压缩率可能略有差异，格式兼容不变。
// 已接线：桌面程序 `yanban-patch` 子命令（wails_update_wire.go）。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
)

var errUpdatePatchTooLarge = errors.New("patch exceeds limit; ship component package instead")

type updatePatchSummary struct {
	PatchSize    int    `json:"patch_size"`
	PatchSHA256  string `json:"patch_sha256"`
	BaseSHA256   string `json:"base_sha256"`
	TargetSHA256 string `json:"target_sha256"`
	TargetSize   int    `json:"target_size"`
}

// makeUpdatePatch 生成差分补丁并自检还原。maxBytes>0 时补丁超过上限
// 返回 errUpdatePatchTooLarge（仍返回 summary 供流水线记录大小）。
func makeUpdatePatch(base, target []byte, maxBytes uint64) ([]byte, updatePatchSummary, error) {
	summary := updatePatchSummary{
		BaseSHA256:   updateProtocolHashBytes(base),
		TargetSHA256: updateProtocolHashBytes(target),
		TargetSize:   len(target),
	}
	var buf bytes.Buffer
	opts := []zstd.EOption{
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(1 << 27),
		zstd.WithEncoderCRC(true),
		zstd.WithEncoderConcurrency(1),
	}
	if len(base) > 0 {
		opts = append(opts, zstd.WithEncoderDictRaw(0, base))
	}
	enc, err := zstd.NewWriter(&buf, opts...)
	if err != nil {
		return nil, summary, fmt.Errorf("compressor with dictionary: %w", err)
	}
	if _, err := enc.Write(target); err != nil {
		enc.Close()
		return nil, summary, fmt.Errorf("compress patch: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, summary, fmt.Errorf("compress patch: %w", err)
	}
	patch := buf.Bytes()
	// 还原自检：与客户端同一条字典还原路径，逐字节比对。
	restored, err := restoreUpdatePatch(base, patch, uint64(len(target)))
	if err != nil {
		return nil, summary, err
	}
	if !bytes.Equal(restored, target) {
		return nil, summary, errors.New("restored bytes differ from target")
	}
	summary.PatchSize = len(patch)
	patchHash := sha256.Sum256(patch)
	summary.PatchSHA256 = hex.EncodeToString(patchHash[:])
	if maxBytes > 0 && uint64(len(patch)) > maxBytes {
		return patch, summary, fmt.Errorf("%w: patch %d bytes exceeds limit %d bytes",
			errUpdatePatchTooLarge, len(patch), maxBytes)
	}
	return patch, summary, nil
}

// restoreUpdatePatch 对齐 Rust update::auto::restore_patch：字典还原、
// 窗口上限 2^27、还原长度必须与清单 target_size 一致。
func restoreUpdatePatch(base, patch []byte, targetSize uint64) ([]byte, error) {
	opts := []zstd.DOption{zstd.WithDecoderMaxWindow(1 << 27)}
	if len(base) > 0 {
		opts = append(opts, zstd.WithDecoderDictRaw(0, base))
	}
	dec, err := zstd.NewReader(bytes.NewReader(patch), opts...)
	if err != nil {
		return nil, fmt.Errorf("补丁还原初始化失败：%w", err)
	}
	defer dec.Close()
	restored, err := io.ReadAll(io.LimitReader(dec, int64(targetSize)+1))
	if err != nil {
		return nil, fmt.Errorf("补丁还原失败：%w", err)
	}
	if uint64(len(restored)) != targetSize {
		return nil, errors.New("补丁还原长度与清单不一致，已拒绝")
	}
	return restored, nil
}
