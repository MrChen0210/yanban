package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// 装配：无旧绑定时 Host 可启动且不生成邀请；handler status/list_actions 真分发。
func TestPairingAssemblyLegacyHostStartsIdle(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	controller := newRoomPairController(newRoomRelay(), room, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := startLegacyPairingHost(ctx, dir, controller)
	if err != nil {
		t.Fatal(err)
	}
	if names := host.BindingNames(); len(names) != 0 {
		t.Fatalf("无旧绑定不应有绑定：%v", names)
	}
	host.mu.Lock()
	invite := host.state.invite
	host.mu.Unlock()
	if invite != nil {
		t.Fatal("装配不应自动生成邀请")
	}
	name := "Dot"
	result, err := host.handler(ctx, "status", map[string]any{}, &name)
	if err != nil || result.(map[string]any)["assistant"] != "Dot" {
		t.Fatalf("status 分发不对：%v %v", result, err)
	}
	result, err = host.handler(ctx, "list_actions", map[string]any{}, &name)
	if err != nil || len(result.(map[string]any)["actions"].([]map[string]any)) == 0 {
		t.Fatalf("list_actions 分发不对：%v %v", result, err)
	}
	// 给 Start 一点时间确认不 panic/不占信箱后取消。
	time.Sleep(50 * time.Millisecond)
}
