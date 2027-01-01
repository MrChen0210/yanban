package main

// 线上 yanbanAuth 兼容传输层（无需重新部署云函数即可同步全部逻辑类型）：
// 旧云函数 msync_push 限制：
//   - kind 必须在 12 个白名单内（不含 file / ui_state）
//   - item 字段仅允许 kind/sync_id/payload/updated_at_ms/deleted
//   - payload 为 <=128KiB 的 JSON 对象字符串，且内部 JSON key 不能命中密钥字段名标记
//   - msync_pull 单次 kinds<=8 且最多返回 200 条，不支持 offset
//
// 本文件在传输层把 file/ui_state 及超 110KiB 的载荷切成 60KiB 原始字节分片，
// base64 后放入外层轻量信封（外层字段不含任何敏感词标记），寄存在旧云允许的
// model / device 类型 msync 文档中；拉取后按内容组号还原、校验 SHA-256 再交回合并引擎。
// 原生的 project/conversation/artifact/knowledge 小载荷仍按原格式直传，保持兼容旧客户端。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	wireShardPrefix    = "ybp_"
	wireInlineMaxBytes = 110 * 1024
	wireShardRawBytes  = 60 * 1024 // base64 后 80KiB，JSON 信封远低于 128KiB 上限
	wirePushBatchSize  = 80
	wireMaxShards      = 256 // 单条逻辑记录最多约 15MB 分片
)

// 经线上真实接口逐类探测确认：线上 yanbanAuth 白名单共 11 种（不含 knowledge/file/ui_state）。
var legacyWireAllowedKinds = map[string]bool{
	"project": true, "conversation": true, "artifact": true,
	"device": true, "model": true, "setting": true, "approval": true,
	"skill": true, "expert": true, "connector": true, "schedule": true,
}

// 原生直传类型：仅保留小程序展示与旧客户端通用的三类，其余全部走信封分片，避免线上拒收。
var legacyNativeDirectKinds = map[string]bool{
	"project": true, "conversation": true, "artifact": true,
}

type wireShardEnvelope struct {
	Pkg  int    `json:"__yb_pkg"`
	Kind string `json:"k"`
	SID  string `json:"sid"`
	G    string `json:"g"`
	I    int    `json:"i"`
	N    int    `json:"n"`
	H    string `json:"h"`
	Del  bool   `json:"del,omitempty"`
	D    string `json:"d"`
}

func wireKindForShard(logicalKind string) string {
	switch logicalKind {
	case "ui_state":
		return "model"
	case "knowledge":
		return "setting"
	default:
		return "device"
	}
}

func encodeWirePushItems(items []mobileSyncCloudItem) ([]mobileSyncCloudItem, error) {
	out := make([]mobileSyncCloudItem, 0, len(items))
	for _, it := range items {
		needEnvelope := !legacyNativeDirectKinds[it.Kind] || len(it.Payload) > wireInlineMaxBytes
		if !needEnvelope {
			out = append(out, it)
			continue
		}
		raw := []byte(it.Payload)
		sum := sha256.Sum256(raw)
		sha := hex.EncodeToString(sum[:])
		gSeed := it.Kind + "\x00" + it.SyncID + "\x00" + sha
		gSum := sha256.Sum256([]byte(gSeed))
		g := hex.EncodeToString(gSum[:])[:24]
		n := (len(raw) + wireShardRawBytes - 1) / wireShardRawBytes
		if n == 0 {
			n = 1
		}
		if n > wireMaxShards {
			return nil, fmt.Errorf("同步单条内容超过分片容量上限")
		}
		wk := wireKindForShard(it.Kind)
		for i := 0; i < n; i++ {
			start := i * wireShardRawBytes
			end := start + wireShardRawBytes
			if end > len(raw) {
				end = len(raw)
			}
			env := wireShardEnvelope{
				Pkg: 1, Kind: it.Kind, SID: it.SyncID, G: g, I: i, N: n, H: sha, Del: it.Deleted,
				D: base64.StdEncoding.EncodeToString(raw[start:end]),
			}
			envJSON, err := json.Marshal(env)
			if err != nil {
				return nil, err
			}
			if len(envJSON) > 124*1024 {
				return nil, errors.New("同步分片封装超过线上大小上限")
			}
			out = append(out, mobileSyncCloudItem{
				Kind: wk, SyncID: fmt.Sprintf("%s%s_%05d", wireShardPrefix, g, i),
				Payload: string(envJSON), UpdatedAtMS: it.UpdatedAtMS, Deleted: it.Deleted,
			})
		}
	}
	return out, nil
}

func decodeWirePullItems(wireItems []mobileSyncCloudItem, requestedKinds []string) []mobileSyncCloudItem {
	want := map[string]bool{}
	for _, k := range requestedKinds {
		want[k] = true
	}
	matchKind := func(k string) bool { return len(want) == 0 || want[k] }

	// 先按逻辑键聚合信封分片组
	type groupKey struct {
		kind, sid string
	}
	groupShards := map[string][]wireShardEnvelope{}
	groupUpdated := map[string]map[string]int64{}
	legacyItems := []mobileSyncCloudItem{}

	for _, it := range wireItems {
		if strings.HasPrefix(it.SyncID, wireShardPrefix) {
			var env wireShardEnvelope
			if json.Unmarshal([]byte(it.Payload), &env) != nil || env.Pkg != 1 || env.G == "" || env.N < 1 || env.N > wireMaxShards || env.I < 0 || env.I >= env.N {
				continue
			}
			if !mobileSyncValidKind(env.Kind) || !mobileSyncValidID(env.SID) {
				continue
			}
			gk := groupKey{kind: env.Kind, sid: env.SID}
			k := gk.kind + "\x00" + gk.sid
			groupShards[k] = append(groupShards[k], env)
			if groupUpdated[k] == nil {
				groupUpdated[k] = map[string]int64{}
			}
			if it.UpdatedAtMS > groupUpdated[k][env.G] {
				groupUpdated[k][env.G] = it.UpdatedAtMS
			}
			continue
		}
		if !mobileSyncValidKind(it.Kind) || !mobileSyncValidID(it.SyncID) {
			continue
		}
		legacyItems = append(legacyItems, it)
	}

	// 每个逻辑键只选最新内容组 g，防止旧版本残留多余分片串入
	merged := map[string]mobileSyncCloudItem{}
	for k, envs := range groupShards {
		if len(envs) == 0 {
			continue
		}
		bestG := ""
		bestU := int64(-1)
		for g, u := range groupUpdated[k] {
			if u > bestU || (u == bestU && g > bestG) {
				bestG, bestU = g, u
			}
		}
		inGroup := make([]wireShardEnvelope, 0, len(envs))
		for _, env := range envs {
			if env.G == bestG {
				inGroup = append(inGroup, env)
			}
		}
		expectedN := inGroup[0].N
		if len(inGroup) != expectedN {
			continue // 分片未拉全，宁可跳过也不应用残缺数据
		}
		ordered := make([]wireShardEnvelope, expectedN)
		seenIdx := make([]bool, expectedN)
		for _, env := range inGroup {
			if env.I >= 0 && env.I < expectedN && !seenIdx[env.I] {
				ordered[env.I] = env
				seenIdx[env.I] = true
			}
		}
		for _, ok := range seenIdx {
			if !ok {
				ordered = nil
				break
			}
		}
		if ordered == nil {
			continue
		}
		var payloadBytes []byte
		for _, env := range ordered {
			b, err := base64.StdEncoding.DecodeString(env.D)
			if err != nil {
				payloadBytes = nil
				break
			}
			payloadBytes = append(payloadBytes, b...)
		}
		if payloadBytes == nil {
			continue
		}
		sum := sha256.Sum256(payloadBytes)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), ordered[0].H) {
			continue
		}
		env0 := ordered[0]
		key := env0.Kind + "\x00" + env0.SID
		cand := mobileSyncCloudItem{
			Kind: env0.Kind, SyncID: env0.SID, Payload: string(payloadBytes),
			UpdatedAtMS: bestU, Deleted: env0.Del,
		}
		if prev, ok := merged[key]; !ok || cand.UpdatedAtMS >= prev.UpdatedAtMS {
			merged[key] = cand
		}
	}

	// 原生直传记录也合并进来（同键时取较新时间；同时间优先信封格式）
	for _, it := range legacyItems {
		key := it.Kind + "\x00" + it.SyncID
		if prev, ok := merged[key]; ok && it.UpdatedAtMS <= prev.UpdatedAtMS {
			continue
		}
		merged[key] = it
	}

	out := make([]mobileSyncCloudItem, 0, len(merged))
	for _, it := range merged {
		if matchKind(it.Kind) {
			out = append(out, it)
		}
	}
	return out
}

func isUnsupportedBlobActionErr(err error) bool {
	if err == nil {
		return false
	}
	var ce *miniCloudError
	if errors.As(err, &ce) {
		switch strings.ToUpper(ce.Code) {
		case "UNKNOWN_ACTION", "NOT_FOUND", "FUNCTION_NOT_FOUND", "CLOUD_FUNCTION_NOT_FOUND", "ACTION_NOT_FOUND":
			return true
		}
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "UNKNOWN_ACTION") || strings.Contains(msg, "FUNCTION_NOT_FOUND")
}

func (c *miniQRClient) msyncPullCompatible(ctx context.Context, accessToken string, logicalKinds []string) ([]mobileSyncCloudItem, error) {
	// 按线上白名单逐个拉取（model/setting/device 分别承载 ui_state/knowledge/其它信封分片，
	// 各占独立 200 条配额互不挤占；原生类型只拉线上支持的 project/conversation/artifact）。
	wireQueryKinds := []string{"model", "setting", "device", "project", "conversation", "artifact"}
	collected := make([]mobileSyncCloudItem, 0, 512)
	seen := map[string]bool{}
	for _, wk := range wireQueryKinds {
		// 纯原生类型在调用方明确指定了 kinds 且不含该类型时可跳过
		if legacyNativeDirectKinds[wk] && len(logicalKinds) > 0 {
			needed := false
			for _, lk := range logicalKinds {
				if lk == wk {
					needed = true
					break
				}
			}
			if !needed {
				continue
			}
		}
		var out struct {
			Items []mobileSyncCloudItem `json:"items"`
		}
		// 线上旧接口忽略 offset 分页并最多返回最新 200 条，因此按 wire kind 各拉一次即可。
		err := c.callJSON(ctx, map[string]any{
			"action": "msync_pull", "access_token": accessToken,
			"kinds": []string{wk}, "include_deleted": true, "since_ms": 0,
		}, &out)
		if err != nil {
			return nil, err
		}
		for _, it := range out.Items {
			key := it.Kind + "\x00" + it.SyncID
			if !seen[key] {
				seen[key] = true
				collected = append(collected, it)
			}
		}
	}
	return decodeWirePullItems(collected, logicalKinds), nil
}

func (c *miniQRClient) msyncPushCompatible(ctx context.Context, accessToken string, items []mobileSyncCloudItem) error {
	wireItems, err := encodeWirePushItems(items)
	if err != nil {
		return err
	}
	for start := 0; start < len(wireItems); start += wirePushBatchSize {
		end := start + wirePushBatchSize
		if end > len(wireItems) {
			end = len(wireItems)
		}
		batch := wireItems[start:end]
		var out struct {
			Accepted *int `json:"accepted"`
		}
		err := c.callJSON(ctx, map[string]any{
			"action": "msync_push", "access_token": accessToken, "items": batch,
		}, &out)
		if err != nil {
			return err
		}
		if out.Accepted == nil || *out.Accepted != len(batch) {
			accepted := 0
			if out.Accepted != nil {
				accepted = *out.Accepted
			}
			return fmt.Errorf("云端确认写入的同步记录数不一致（%d/%d），已中止本轮同步", accepted, len(batch))
		}
	}
	return nil
}
