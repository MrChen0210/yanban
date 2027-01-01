package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileSyncWindowMessagesConnectorsAndTombstonesCrossComputer(t *testing.T) {
	cloud := newFakeMobileSyncCloud()
	cloud.sharedUser = "u-window-sync"
	pid := strings.Repeat("1", 32)

	dA, _, dirA, hA := setupMobileSyncTestEnv(t, "u-window-sync", "tok-wA")
	dA.mobileSync.transport = cloud
	pA := &projects{path: filepath.Join(dirA, "projects.json")}
	dA.mobileSync.stores = &mobileSyncStores{projects: pA, chat: &chatStore{path: filepath.Join(dirA, "conversations.json")}, artifacts: &artifactStore{path: filepath.Join(dirA, "artifacts.json")}, knowledge: &knowledgeStore{path: filepath.Join(dirA, "knowledge.json")}}

	wins := []projectWindow{
		{ID: "w-main", Name: "主窗口", GroupEnabled: true, BotIDs: []string{}, Connectors: []string{"github", "github", "not-a-conn"}, IsMain: true, ExplicitMembers: true, CreatedAt: 100},
		{ID: "w-normal", Name: "资料讨论", GroupEnabled: false, BotIDs: []string{"bot-1"}, Connectors: []string{}, CreatedAt: 110},
	}
	if err := pA.write([]project{{
		ID: pid, Name: "窗口同步课题", Description: "测试窗口同步", Created: 90, Updated: 2000,
		Windows: wins,
		Bots: []map[string]any{
			{"id": "bot-1", "name": "文献Bot", "skills": []any{"检索"}, "expertType": "expert", "api_key": "SECRET_SHOULD_STRIP", "token": "TOK_SHOULD_STRIP"},
		},
		Tombstones: []projectWindowTombstone{{ID: "w-gone", Name: "已删房间", DeletedAt: 1500}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := pA.writeMessages(map[string][]projectMessage{
		pid: {
			{ID: "m1", From: "主人", Text: "主窗口第一条", WindowID: "w-main", TS: 1000},
			{ID: "m2", From: "bot-1", Text: "文献Bot回复", WindowID: "w-main", Role: "assistant", TS: 1010},
			{ID: "m3", From: "主人", Text: "已删窗口里的历史", WindowID: "w-gone", TS: 1020},
		},
	}); err != nil {
		t.Fatal(err)
	}
	uiA := map[string]string{
		"yanban-proj-window-tombstones-" + pid: `[{"id":"w-gone","name":"已删房间","deletedAt":1500}]`,
		"yanban-orch-rec-" + pid:               `{"w-main":["bot-1"]}`,
		"yanban-proj-folders-" + pid:           `["D:/课题/附加目录"]`,
		"yanban-pinned-projects":               `["` + pid + `"]`,
		"yanban-orch-recent-windows":           `[{"pid":"` + pid + `","wid":"w-main"}]`,
	}
	bodyA, _ := json.Marshal(mobileSyncRequest{Action: "sync-push", UI: uiA})
	resA := postMobileSync(t, hA, string(bodyA), 200)
	if resA["state"] != "synced" {
		t.Fatalf("A push failed: %+v", resA)
	}
	// 上传的云端项目条目不含 Bot 密钥字段
	cloudItem, _ := cloud.get("tok-wA", "project", pid)
	if strings.Contains(cloudItem.Payload, "SECRET_SHOULD_STRIP") || strings.Contains(cloudItem.Payload, "TOK_SHOULD_STRIP") || strings.Contains(cloudItem.Payload, "api_key") {
		t.Fatalf("project payload leaked bot secrets: %s", cloudItem.Payload)
	}

	// B 电脑：本地已有一条未同步的窗口消息 m-local，并且本地独立删除过另一个窗口 w-other。
	dB, _, dirB, hB := setupMobileSyncTestEnv(t, "u-window-sync", "tok-wB")
	dB.mobileSync.transport = cloud
	pB := &projects{path: filepath.Join(dirB, "projects.json")}
	dB.mobileSync.stores = &mobileSyncStores{projects: pB, chat: &chatStore{path: filepath.Join(dirB, "conversations.json")}, artifacts: &artifactStore{path: filepath.Join(dirB, "artifacts.json")}, knowledge: &knowledgeStore{path: filepath.Join(dirB, "knowledge.json")}}

	if err := pB.write([]project{{
		ID: pid, Name: "窗口同步课题", Created: 90, Updated: 1800,
		Windows: []projectWindow{
			{ID: "w-main", Name: "主窗口", GroupEnabled: true, BotIDs: []string{}, Connectors: []string{}, IsMain: true, ExplicitMembers: true, CreatedAt: 100},
		},
		Tombstones: []projectWindowTombstone{{ID: "w-other", Name: "B端已删窗口", DeletedAt: 1600}},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := pB.writeMessages(map[string][]projectMessage{
		pid: {{ID: "m-local", From: "主人", Text: "B电脑本地产生的消息", WindowID: "w-main", TS: 1050}},
	}); err != nil {
		t.Fatal(err)
	}

	uiB := map[string]string{
		"yanban-proj-window-tombstones-" + pid: `[{"id":"w-other","name":"B端已删窗口","deletedAt":1600}]`,
	}
	bodyB, _ := json.Marshal(mobileSyncRequest{Action: "sync-push", UI: uiB})
	resB := postMobileSync(t, hB, string(bodyB), 200)
	if resB["state"] == "conflict" {
		// B 本地存在分歧修改，应如实报告冲突；选择远端决议触发本地+远端窗口/墓碑/消息合并。
		confRaw, _ := json.Marshal(resB["conflicts"])
		var confs []map[string]any
		_ = json.Unmarshal(confRaw, &confs)
		resolutions := make([]map[string]any, 0, len(confs))
		for _, c := range confs {
			resolutions = append(resolutions, map[string]any{
				"kind": c["kind"], "sync_id": c["sync_id"], "choice": "remote", "revision": c["revision"],
			})
		}
		resBody, _ := json.Marshal(map[string]any{"action": "sync-push", "resolutions": resolutions})
		resB = postMobileSync(t, hB, string(resBody), 200)
	}
	if resB["state"] != "synced" {
		t.Fatalf("B pull failed: %+v", resB)
	}

	// 1) 真实后端 Store 能直接读回，绝不报 invalid project database
	projsB, err := pB.read()
	if err != nil || len(projsB) != 1 {
		t.Fatalf("B projects.read failed after sync: %+v err=%v", projsB, err)
	}
	pb := projsB[0]
	if len(pb.Windows) != 2 {
		t.Fatalf("B windows mismatch (tombstoned w-gone should not resurrect, w-normal should sync): %+v", pb.Windows)
	}
	for _, w := range pb.Windows {
		if w.ID == "w-main" {
			if w.BotIDs == nil || len(w.BotIDs) != 0 {
				t.Fatalf("explicit 0-member botIds was refilled or nil: %+v", w.BotIDs)
			}
			if len(w.Connectors) != 1 || w.Connectors[0] != "github" {
				t.Fatalf("connectors not filtered/preserved: %+v", w.Connectors)
			}
		}
		if w.ID == "w-normal" && (w.GroupEnabled || len(w.BotIDs) != 1 || w.Connectors == nil || len(w.Connectors) != 0) {
			t.Fatalf("w-normal window fields mismatch: %+v", w)
		}
	}
	tombIDs := map[string]bool{}
	for _, t := range pb.Tombstones {
		tombIDs[t.ID] = true
	}
	if !tombIDs["w-gone"] || !tombIDs["w-other"] {
		t.Fatalf("tombstones not union-merged: %+v", pb.Tombstones)
	}
	if len(pb.Bots) != 1 || pb.Bots[0]["api_key"] != nil || pb.Bots[0]["token"] != nil || pb.Bots[0]["expertType"] != "expert" {
		t.Fatalf("B bots scrub or fields mismatch: %+v", pb.Bots)
	}

	// 2) 窗口群聊消息合并后写回后端 .messages.json，双方消息都在且 windowId 正确
	msgsB, err := pB.readMessages()
	if err != nil {
		t.Fatalf("B readMessages failed: %v", err)
	}
	gotIDs := map[string]projectMessage{}
	for _, m := range msgsB[pid] {
		gotIDs[m.ID] = m
	}
	for _, want := range []string{"m1", "m2", "m3", "m-local"} {
		if _, ok := gotIDs[want]; !ok {
			t.Fatalf("B missing merged message %s: %+v", want, msgsB[pid])
		}
	}
	if gotIDs["m3"].WindowID != "w-gone" || gotIDs["m-local"].WindowID != "w-main" {
		t.Fatalf("message windowId lost: %+v", gotIDs)
	}

	// 3) 前端 localStorage 白名单包含新增键，删除墓碑也并集合并
	appliedUI := resB["ui"].(map[string]any)
	if appliedUI["yanban-orch-rec-"+pid] == nil || appliedUI["yanban-proj-folders-"+pid] == nil || appliedUI["yanban-pinned-projects"] == nil {
		t.Fatalf("new localStorage keys missing from sync ui payload: %+v", appliedUI)
	}
	var tombArr []projectWindowTombstone
	_ = json.Unmarshal([]byte(appliedUI["yanban-proj-window-tombstones-"+pid].(string)), &tombArr)
	if len(tombArr) != 2 {
		t.Fatalf("ui tombstone key did not union merge: %+v", tombArr)
	}

	// 4) B 把合并后的结果推回云端，再同步回 A：A 也能收到 B 本地的 m-local，墓碑不回弹
	resB2 := postMobileSync(t, hB, `{"action":"sync-push","kinds":["project"]}`, 200)
	if resB2["state"] != "synced" {
		t.Fatalf("B push of merged project failed: %+v", resB2)
	}
	resA2 := postMobileSync(t, hA, `{"action":"sync-push","kinds":["project"]}`, 200)
	if resA2["state"] != "synced" {
		t.Fatalf("A second sync failed: %+v", resA2)
	}
	msgsA2, _ := pA.readMessages()
	foundLocalOnA := false
	for _, m := range msgsA2[pid] {
		if m.ID == "m-local" {
			foundLocalOnA = true
		}
	}
	if !foundLocalOnA {
		t.Fatal("B-originated window message did not converge back to A")
	}
	_ = dirB
}

func TestMobileSyncInvalidRemoteProjectsNeverCorruptStore(t *testing.T) {
	dB, cloud, dirB, hB := setupMobileSyncTestEnv(t, "u-guard", "tok-guard")
	pidOK := strings.Repeat("2", 32)
	pidOK2 := strings.Repeat("3", 32)
	pidDup := strings.Repeat("4", 32)

	pB := &projects{path: filepath.Join(dirB, "projects.json")}
	if err := pB.write([]project{{ID: pidOK, Name: "本机已有项目", Created: 100, Updated: 100}}); err != nil {
		t.Fatal(err)
	}
	dB.mobileSync.stores = &mobileSyncStores{projects: pB}

	// 远端包含：正常项目、非 32 hex ID 的坏项目、同名大小写冲突项目、含敏感连接器名的项目。
	items := []struct {
		id, name, conn string
	}{
		{pidOK2, "远端正常项目", "github"},
		{"short-id", "非法ID项目", ""},
		{pidDup, "本机已有项目", ""}, // 与本机名字大小写不敏感冲突
	}
	for i, it := range items {
		si, _ := json.Marshal(syncProjectItem{ID: it.id, Name: it.name, Updated: int64(1000 + i)})
		cloud.put("tok-guard", mobileSyncCloudItem{Kind: "project", SyncID: it.id, Payload: string(si), UpdatedAtMS: int64(1000 + i)})
	}

	res := postMobileSync(t, hB, `{"action":"sync-push","kinds":["project"]}`, 200)
	if res["state"] != "synced" {
		t.Fatalf("sync failed: %+v", res)
	}
	rows, err := pB.read()
	if err != nil {
		t.Fatalf("projects.json became unreadable by projects.read(): %v", err)
	}
	names := map[string]bool{}
	for _, r := range rows {
		names[strings.ToLower(r.Name)] = true
	}
	if !names["本机已有项目"] || !names["远端正常项目"] || names["非法id项目"] || len(rows) != 2 {
		t.Fatalf("unexpected filtered store projects: %+v", rows)
	}

	// 缓存目录中也不存在把 messages 文件误写为 [] 的情况。
	if _, err := os.Stat(filepath.Join(dirB, "projects.json.messages.json")); err == nil {
		raw, _ := os.ReadFile(filepath.Join(dirB, "projects.json.messages.json"))
		if strings.TrimSpace(string(raw)) == "[]" {
			t.Fatal("projects.json.messages.json was written as JSON array []")
		}
	}
}

func TestMobileSyncAccountSwitchBacksUpAndRestoresWindowMessages(t *testing.T) {
	d, _, dir, _ := setupMobileSyncTestEnv(t, "u-first", "tok-first")
	s := d.mobileSync

	keyUserA := accountKeyForTest("u-a")
	keyUserB := accountKeyForTest("u-b")
	if err := os.MkdirAll(s.cacheDir(keyUserA), 0700); err != nil {
		t.Fatal(err)
	}
	// 已在用账号 A 工作区
	if err := durableAtomicWrite(s.activeAccountFile(), []byte(keyUserA), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeSyncJSONList(filepath.Join(dir, "projects.json"), []project{{ID: strings.Repeat("5", 32), Name: "A的项目"}}); err != nil {
		t.Fatal(err)
	}
	if err := durableWriteJSON(filepath.Join(dir, "projects.json.messages.json"), map[string][]projectMessage{
		strings.Repeat("5", 32): {{ID: "mA", Text: "A的窗口群聊", WindowID: "w-main", TS: 1}},
	}, 0600); err != nil {
		t.Fatal(err)
	}

	// 切到 B：A 的消息文件进缓存，B 的活动目录不再残留 A 的群聊消息文件
	s.prepareAccountWorkspace(keyUserB)
	if _, err := os.Stat(filepath.Join(dir, "projects.json.messages.json")); !os.IsNotExist(err) {
		t.Fatalf("B live dir still contains A window messages file (err=%v)", err)
	}
	cachedA, err := os.ReadFile(filepath.Join(s.cacheDir(keyUserA), "projects.json.messages.json"))
	if err != nil || !strings.Contains(string(cachedA), "A的窗口群聊") {
		t.Fatalf("A window messages not cached: %s err=%v", cachedA, err)
	}

	// B 期间产生自己的窗口消息，再切回 A：A 恢复自己的消息，B 缓存自己的消息，互不串号
	if err := durableWriteJSON(filepath.Join(dir, "projects.json.messages.json"), map[string][]projectMessage{
		strings.Repeat("6", 32): {{ID: "mB", Text: "B的窗口群聊", WindowID: "w-main", TS: 2}},
	}, 0600); err != nil {
		t.Fatal(err)
	}
	s.prepareAccountWorkspace(keyUserA)
	restoredA, _ := os.ReadFile(filepath.Join(dir, "projects.json.messages.json"))
	cachedB, _ := os.ReadFile(filepath.Join(s.cacheDir(keyUserB), "projects.json.messages.json"))
	if !strings.Contains(string(restoredA), "A的窗口群聊") || strings.Contains(string(restoredA), "B的窗口群聊") {
		t.Fatalf("switch back to A leaked or lost messages: %s", restoredA)
	}
	if !strings.Contains(string(cachedB), "B的窗口群聊") {
		t.Fatalf("B messages not preserved in B cache: %s", cachedB)
	}
}
