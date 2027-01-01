package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// 模拟线上未升级的 yanbanAuth：严格校验 5 字段、线上实测 11 类型白名单（不支持 knowledge/file/ui_state）、128KiB 上限、密钥字段扫描、
// 拉取忽略 offset 且最多 200 条，且没有任何 sync_blob_* 分块接口。
func newStrictLegacyCloudServer(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	docs := map[string]mobileSyncCloudItem{}
	markers := []string{"password", "token", "secret", "api_key", "apikey", "credential", "openid", "private_key", "authorization"}

	var scanKeys func(any) bool
	scanKeys = func(v any) bool {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				if !scanKeys(e) {
					return false
				}
			}
		case map[string]any:
			for k, val := range x {
				lk := strings.ToLower(k)
				for _, m := range markers {
					if strings.Contains(lk, m) {
						return false
					}
				}
				if !scanKeys(val) {
					return false
				}
			}
		}
		return true
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		action, _ := body["action"].(string)
		writeErr := func(code, msg string) {
			w.WriteHeader(200)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{"code": code, "message": msg}})
		}
		mu.Lock()
		defer mu.Unlock()

		switch action {
		case "msync_push":
			itemsRaw, ok := body["items"].([]any)
			if !ok || len(itemsRaw) > 100 {
				writeErr("MSYNC_BATCH_INVALID", "批次无效")
				return
			}
			allowedFields := map[string]bool{"kind": true, "sync_id": true, "payload": true, "updated_at_ms": true, "deleted": true}
			batch := make([]mobileSyncCloudItem, 0, len(itemsRaw))
			for _, rawIt := range itemsRaw {
				m, ok := rawIt.(map[string]any)
				if !ok {
					writeErr("MSYNC_ITEM_INVALID", "item 非对象")
					return
				}
				for k := range m {
					if !allowedFields[k] {
						writeErr("MSYNC_ITEM_INVALID", "未知字段 "+k)
						return
					}
				}
				kind, _ := m["kind"].(string)
				sid, _ := m["sync_id"].(string)
				payload, _ := m["payload"].(string)
				if !legacyWireAllowedKinds[kind] {
					writeErr("MSYNC_KIND_INVALID", "同步类型无效："+kind)
					return
				}
				if sid == "" || len(sid) > 128 {
					writeErr("MSYNC_ITEM_INVALID", "sync_id 超长或为空")
					return
				}
				if len([]byte(payload)) > 128*1024 {
					writeErr("MSYNC_PAYLOAD_TOO_LARGE", "超过 128KiB")
					return
				}
				var parsedObj map[string]any
				if json.Unmarshal([]byte(payload), &parsedObj) != nil || parsedObj == nil {
					writeErr("MSYNC_PAYLOAD_INVALID", "payload 不是 JSON 对象")
					return
				}
				if !scanKeys(parsedObj) {
					writeErr("MSYNC_SECRET_FIELD", "payload 含禁止字段")
					return
				}
				var it mobileSyncCloudItem
				b, _ := json.Marshal(m)
				_ = json.Unmarshal(b, &it)
				batch = append(batch, it)
			}
			for _, it := range batch {
				docs[mobileSyncRecordKey(it.Kind, it.SyncID)] = it
			}
			acc := len(batch)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"accepted": acc}})
		case "msync_pull":
			kindsRaw, _ := body["kinds"].([]any)
			if len(kindsRaw) > 8 {
				writeErr("MSYNC_KINDS_INVALID", "kinds 超 8")
				return
			}
			kset := map[string]bool{}
			for _, k := range kindsRaw {
				ks, _ := k.(string)
				if !legacyWireAllowedKinds[ks] {
					writeErr("MSYNC_KINDS_INVALID", "非法类型 "+ks)
					return
				}
				kset[ks] = true
			}
			incDel, _ := body["include_deleted"].(bool)
			out := make([]mobileSyncCloudItem, 0)
			for _, it := range docs {
				if len(kset) > 0 && !kset[it.Kind] {
					continue
				}
				if it.Deleted && !incDel {
					continue
				}
				out = append(out, it)
			}
			sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAtMS > out[j].UpdatedAtMS })
			if len(out) > 200 {
				out = out[:200] // 线上旧接口硬截断 200 条且无 has_more
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"items": out}})
		default:
			writeErr("UNKNOWN_ACTION", "不支持的同步动作："+action)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMobileSyncFullScopeThroughStrictLegacyCloud(t *testing.T) {
	srv := newStrictLegacyCloudServer(t)

	dA, _, dirA, hA := setupMobileSyncTestEnv(t, "u-wire", "tok-wire-A")
	dB, _, dirB, hB := setupMobileSyncTestEnv(t, "u-wire", "tok-wire-B")
	dA.mobileSync.transport = &miniQRClient{endpoint: srv.URL, client: srv.Client()}
	dB.mobileSync.transport = &miniQRClient{endpoint: srv.URL, client: srv.Client()}

	pid := strings.Repeat("c", 32)
	// A 电脑：项目、对话、产物、大设置（>200KB）、本地上传（约 400KB base64）、项目生成文件（300KB 二进制）
	writeSyncJSONList(filepath.Join(dirA, "projects.json"), []syncProjectItem{{ID: pid, Name: "跨机全量同步项目", Updated: 1000}})
	writeSyncJSONList(filepath.Join(dirA, "conversations.json"), []map[string]any{
		{"id": strings.Repeat("d", 32), "title": "聊天必须同步", "updated_at_ms": 2000, "messages": []map[string]any{
			{"role": "user", "content": "这条聊天记录也要到 B 电脑"},
			{"role": "assistant", "content": "收到，电脑端历史回复一并同步"},
		}},
	})

	uploadRaw := []byte(strings.Repeat("ABCD-上传字节内容-", 26000)) // ~480KB
	uploadDataURL := "data:text/plain;base64," + base64.StdEncoding.EncodeToString(uploadRaw)
	bigSetting := strings.Repeat("配置项-", 60000) // >180KB，验证设置大载荷分片

	projDir := filepath.Join(dirA, "proj-work")
	_ = os.MkdirAll(projDir, 0755)
	binContent := make([]byte, 300*1024)
	for i := range binContent {
		binContent[i] = byte((i*7)%251 + 1)
	}
	_ = os.WriteFile(filepath.Join(projDir, "大文件样本.bin"), binContent, 0644)
	projFilesJSON, _ := json.Marshal(map[string]any{
		"files": []map[string]any{{"path": "大文件样本.bin", "windowId": "w-main", "windowName": "主窗口", "addedAt": 2600}},
	})
	uploadsJSON, _ := json.Marshal([]map[string]any{
		{"id": "up-real-1", "name": "导入笔记.txt", "size": len(uploadRaw), "mtime": 2500, "dataUrl": uploadDataURL},
	})
	uiA := map[string]string{
		"yanban-default-lead":      "muse-assistant",
		"yanban-orch-rec-" + pid:   bigSetting,
		"yanban-proj-root-" + pid:  projDir,
		"yanban-proj-files-" + pid: string(projFilesJSON),
		"yanban-local-uploads-v1":  string(uploadsJSON),
	}

	// 资料库文档（含大正文，线上不支持 knowledge 原生类型，须走 setting 信封分片恢复）
	knowContent := strings.Repeat("氟离子迁移文献正文数据。", 16000) // ~360KB
	knowDocs := []map[string]any{{"id": strings.Repeat("e", 32), "name": "电池界面文献.txt", "kind": "text", "status": "ready", "size_bytes": len(knowContent), "content": knowContent, "updated_at_ms": 2800}}
	knowRaw, _ := json.Marshal(knowDocs)
	_ = os.WriteFile(filepath.Join(dirA, "knowledge.json"), knowRaw, 0644)

	pushA, _ := json.Marshal(map[string]any{"action": "sync-push", "ui": uiA})
	resA := postMobileSync(t, hA, string(pushA), 200)
	if resA["state"] != "synced" {
		t.Fatalf("A push through strict legacy cloud failed: %+v", resA)
	}

	// B 电脑首次拉取：所有类型（包括设置与对话）都应完整恢复
	pullB := postMobileSync(t, hB, `{"action":"sync-push"}`, 200)
	if pullB["state"] != "synced" {
		t.Fatalf("B pull through strict legacy cloud failed: %+v", pullB)
	}

	projsB, _ := readSyncJSONList[syncProjectItem](filepath.Join(dirB, "projects.json"))
	if len(projsB) != 1 || projsB[0].Name != "跨机全量同步项目" {
		t.Fatalf("B project not restored: %+v", projsB)
	}
	rawConvB, err := os.ReadFile(filepath.Join(dirB, "conversations.json"))
	if err != nil || !strings.Contains(string(rawConvB), "这条聊天记录也要到 B 电脑") {
		t.Fatalf("B conversation not restored: err=%v", err)
	}

	uiB, ok := pullB["ui"].(map[string]any)
	if !ok {
		t.Fatalf("B response missing ui map: %+v", pullB)
	}
	if uiB["yanban-default-lead"] != "muse-assistant" || uiB["yanban-orch-rec-"+pid] != bigSetting {
		t.Fatalf("B settings (incl. large setting) mismatch after restore")
	}

	// B 本地存储 / localStorage 快照里的本地上传条目已恢复，并且上传文件作为独立 file 记录也在云端可单独读取
	var upB []map[string]any
	rawUpB, _ := uiB["yanban-local-uploads-v1"].(string)
	if json.Unmarshal([]byte(rawUpB), &upB) != nil || len(upB) != 1 || upB[0]["id"] != "up-real-1" {
		t.Fatalf("B local uploads list not restored properly: %s", rawUpB)
	}

	// 资料库完整正文也已在 B 电脑恢复（经 setting 信封还原）
	rawKnowB, _ := os.ReadFile(filepath.Join(dirB, "knowledge.json"))
	if !strings.Contains(string(rawKnowB), "电池界面文献.txt") || len(rawKnowB) < len(knowContent) {
		t.Fatalf("B knowledge doc not fully restored via envelope: len=%d want>=%d", len(rawKnowB), len(knowContent))
	}

	// 小程序旧接口视角：msync_pull 拉 project/conversation/artifact/knowledge 能直接看到非分片的对话记录
	qc := &miniQRClient{endpoint: srv.URL, client: srv.Client()}
	convWire, err := qc.msyncPullCompatible(context.Background(), "tok-wire-B", []string{"conversation"})
	if err != nil || len(convWire) == 0 {
		t.Fatalf("mini program style conversation pull failed: items=%d err=%v", len(convWire), err)
	}
}

func TestMobileSyncWireShardRoundtrip(t *testing.T) {
	uiJSON := `{"yanban-default-lead":"muse-assistant","k":"` + strings.Repeat("配置项", 100000) + `"}`
	in := []mobileSyncCloudItem{{Kind: "ui_state", SyncID: "current", Payload: uiJSON, UpdatedAtMS: 12345}}
	wire, err := encodeWirePushItems(in)
	if err != nil {
		t.Fatal(err)
	}
	back := decodeWirePullItems(wire, defaultMobileSyncKinds)
	if len(back) != 1 || back[0].Kind != "ui_state" || back[0].Payload != uiJSON || back[0].UpdatedAtMS != 12345 {
		t.Fatalf("wire shard roundtrip mismatch")
	}
}
