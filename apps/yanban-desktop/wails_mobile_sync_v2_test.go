package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileSyncLiveStoresCrossComputerRestore(t *testing.T) {
	cloud := newFakeMobileSyncCloud()
	cloud.sharedUser = "same-wechat-user"

	dA, _, dirA, hA := setupMobileSyncTestEnv(t, "u-same", "tok-A")
	dA.mobileSync.transport = cloud
	pA := &projects{path: filepath.Join(dirA, "projects.json")}
	cA := &chatStore{path: filepath.Join(dirA, "conversations.json")}
	aA := &artifactStore{path: filepath.Join(dirA, "artifacts.json")}
	kA := &knowledgeStore{path: filepath.Join(dirA, "knowledge.json")}
	dA.mobileSync.stores = &mobileSyncStores{projects: pA, chat: cA, artifacts: aA, knowledge: kA}

	pid := strings.Repeat("a", 32)
	cid := strings.Repeat("b", 32)
	aid := strings.Repeat("c", 32)
	kid := strings.Repeat("d", 32)

	if err := pA.write([]project{{ID: pid, Name: "氟离子迁移研究", Description: "课题主项目", Instructions: "优先核对来源", Created: 1000, Updated: 2000}}); err != nil {
		t.Fatal(err)
	}
	conv := []conversation{{
		ID: cid, Title: "文献综述讨论",
		Messages: []chatMessage{{Role: "user", Content: "总结这篇文献的方法"}, {Role: "assistant", Content: "采用对照实验与吸附等温线模型。"}},
	}}
	if err := cA.write(conv); err != nil {
		t.Fatal(err)
	}
	arts := []artifact{{
		ID: aid, Title: "课题阶段总结.md", Kind: "markdown", Updated: 2200, Created: 2100,
		Versions: []artifactVersion{{Content: "# 阶段总结\n吸附容量显著上升。", Created: 2100, Version: 1}, {Content: "# 阶段总结 v2\n含误差分析。", Created: 2200, Version: 2}},
	}}
	if err := aA.write(arts); err != nil {
		t.Fatal(err)
	}
	kA.mu.Lock()
	err := kA.write([]knowledgeDoc{{
		ID: kid, Name: "文献A.txt", Kind: "text", Status: "ready", Created: 1500, UpdatedAtMS: 2300,
		SizeBytes: 128, Content: "资料库完整正文：地下水中氟离子迁移机理。",
		Chunks: []knowledgeChunk{{ID: kid + ":0", DocID: kid, Index: 0, Text: "资料库完整正文：地下水中氟离子迁移机理。"}},
	}})
	kA.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	outDir := filepath.Join(projectRoot, "out")
	if err := os.MkdirAll(outDir, 0700); err != nil {
		t.Fatal(err)
	}
	reportBody := "跨电脑生成的报告正文：R² = 0.98\n"
	if err := os.WriteFile(filepath.Join(outDir, "report.txt"), []byte(reportBody), 0600); err != nil {
		t.Fatal(err)
	}
	ui := map[string]string{
		"yanban-proj-root-" + pid:  projectRoot,
		"yanban-proj-files-" + pid: `{"files":[{"path":"out/report.txt","windowId":"w1","windowName":"主房间","addedAt":2400}]}`,
		"yanban-local-uploads-v1":  `[{"id":"u-real","name":"实验数据.csv","dataUrl":"data:text/csv;base64,YSxiCjEsMgo="}]`,
		"yanban-orch-bots-" + pid:  `[{"name":"文献助手","apiKey":"SHOULD_NOT_UPLOAD_KEY"}]`,
	}
	bodyRaw, _ := json.Marshal(mobileSyncRequest{Action: "sync-push", UI: ui})
	resA := postMobileSync(t, hA, string(bodyRaw), 200)
	if resA["state"] != "synced" {
		t.Fatalf("A sync failed: %+v", resA)
	}
	uiARes, _ := resA["ui"].(map[string]any)
	for _, v := range uiARes {
		s := v.(string)
		if strings.Contains(s, "SHOULD_NOT_UPLOAD_KEY") || strings.Contains(s, "apiKey") {
			t.Fatalf("UI snapshot leaked secret field: %s", s)
		}
	}

	// 电脑 B：全新空目录 + 不同会话 token，扫码登录同一微信账号后同步。
	dB, _, dirB, hB := setupMobileSyncTestEnv(t, "u-same", "tok-B")
	dB.mobileSync.transport = cloud
	pB := &projects{path: filepath.Join(dirB, "projects.json")}
	cB := &chatStore{path: filepath.Join(dirB, "conversations.json")}
	aB := &artifactStore{path: filepath.Join(dirB, "artifacts.json")}
	kB := &knowledgeStore{path: filepath.Join(dirB, "knowledge.json")}
	dB.mobileSync.stores = &mobileSyncStores{projects: pB, chat: cB, artifacts: aB, knowledge: kB}

	resB := postMobileSync(t, hB, `{"action":"sync-push"}`, 200)
	if resB["state"] != "synced" {
		t.Fatalf("B initial sync returned conflicts/errors: %+v", resB)
	}
	projsB, err := pB.read()
	if err != nil || len(projsB) != 1 || projsB[0].Name != "氟离子迁移研究" {
		t.Fatalf("B projects.read mismatch: %+v err=%v resB=%+v cloudBuckets=%+v", projsB, err, resB, cloud.byUser)
	}
	convsB, err := cB.read()
	if err != nil || len(convsB) != 1 || convsB[0].Messages[1].Content != "采用对照实验与吸附等温线模型。" {
		t.Fatalf("B chat.read mismatch: %+v err=%v", convsB, err)
	}
	artsB, err := aB.read()
	if err != nil || len(artsB) != 1 || len(artsB[0].Versions) != 2 || !strings.Contains(artsB[0].Versions[1].Content, "误差分析") {
		t.Fatalf("B artifact.read mismatch: %+v err=%v", artsB, err)
	}
	docB, knowFound, err := kB.libraryByID(kid)
	if err != nil || !knowFound || len(docB.Chunks) != 1 || !strings.Contains(docB.Content, "氟离子迁移机理") {
		t.Fatalf("B knowledge full content mismatch: %+v err=%v", docB, err)
	}
	restoredFile, err := os.ReadFile(filepath.Join(dirB, "synced-files", pid, "out", "report.txt"))
	if err != nil || string(restoredFile) != reportBody {
		t.Fatalf("B generated project file mismatch: %q err=%v", string(restoredFile), err)
	}
	uiB, _ := resB["ui"].(map[string]any)
	if _, ok := uiB["yanban-local-uploads-v1"]; !ok {
		t.Fatal("B missing restored local uploads")
	}

	// B 再同步一次：同一文件不能因路径不同而重复生成云端 file 记录。
	resB2 := postMobileSync(t, hB, `{"action":"sync-push"}`, 200)
	projFileCount, uploadCount := 0, 0
	for _, item := range cloud.byUser[cloud.sharedUser] {
		if item.Kind == "file" {
			var w struct {
				Summary map[string]any `json:"summary"`
			}
			_ = json.Unmarshal([]byte(item.Payload), &w)
			if w.Summary["source"] == "upload" {
				uploadCount++
			} else {
				projFileCount++
			}
		}
	}
	if projFileCount != 1 || uploadCount != 1 {
		t.Fatalf("expected 1 project file + 1 upload record without duplicates, got proj=%d upload=%d (second sync=%+v)", projFileCount, uploadCount, resB2)
	}
}

func TestMobileSyncSwitchesAccountsWithoutLeakingWorkspace(t *testing.T) {
	d, cloud, dir, h := setupMobileSyncTestEnv(t, "u-acc-1", "tok-1")
	pid1 := strings.Repeat("1", 32)
	pid2 := strings.Repeat("2", 32)
	_ = d

	writeSyncJSONList(filepath.Join(dir, "projects.json"), []syncProjectItem{{ID: pid1, Name: "账号一专属项目", Updated: 1000}})
	r1 := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if r1["state"] != "synced" {
		t.Fatalf("account 1 initial sync failed: %+v", r1)
	}

	// 切到账号 2：账号 1 的项目先被备份并移出活动根，账号 2 拉不到账号 1 的数据。
	raw2, _ := json.Marshal(miniSavedSession{Access: "tok-2", Expiry: 9999999999999, User: &miniAuthUser{ID: "u-acc-2", Nickname: "二号"}})
	d.mu.Lock()
	d.session = raw2
	d.mu.Unlock()
	r2 := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if r2["state"] != "synced" {
		t.Fatalf("account 2 initial sync failed: %+v", r2)
	}
	for _, it := range cloud.byUser["tok-2"] {
		if it.Kind == "project" {
			t.Fatalf("account 1 project leaked into account 2 cloud: %+v", it)
		}
	}
	rows, _ := readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	for _, row := range rows {
		if row.ID == pid1 || strings.Contains(row.Name, "账号一") {
			t.Fatalf("account 1 project remained active under account 2: %+v", rows)
		}
	}

	// 切回账号 1：本地缓存先恢复，随后与云端合并，pid1 立即回到根目录。
	raw1, _ := json.Marshal(miniSavedSession{Access: "tok-1", Expiry: 9999999999999, User: &miniAuthUser{ID: "u-acc-1", Nickname: "一号"}})
	d.mu.Lock()
	d.session = raw1
	d.mu.Unlock()
	r3 := postMobileSync(t, h, `{"action":"sync-push","kinds":["project"]}`, 200)
	if r3["state"] != "synced" {
		t.Fatalf("switch back sync failed: %+v", r3)
	}
	rows, _ = readSyncJSONList[syncProjectItem](filepath.Join(dir, "projects.json"))
	found := false
	for _, row := range rows {
		if row.ID == pid1 {
			found = true
		}
		if row.ID == pid2 {
			t.Fatalf("account 2 item present in account 1")
		}
	}
	if !found {
		t.Fatalf("switching back failed to restore account 1 project: %+v", rows)
	}
}
