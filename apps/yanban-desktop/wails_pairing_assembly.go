package main

// pairing Host 装配分工（安卓删除后定版）：
//   - room 控制器是助理接入的产品路径（邀请/审批/协作群），独占
//     room-bindings.dpapi 与其邀请生成的 route/box。
//   - pairingHost 只恢复旧 Rust 版绑定（pairing-bindings.dpapi，
//     与 room 分文件），轮询的 box 来自旧绑定自身的 route，与 room
//     的 box 不重叠，不抢帧；不再经它发新邀请。
//   - 工具分发与 room 同一套：windows / tasks / ecosystem / collab。

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
)

// startLegacyPairingHost 装配并启动旧绑定 Host；无旧绑定时空转等待，
// 不生成新邀请、不占信箱。存储不可用时返回 nil（调用方记日志）。
func startLegacyPairingHost(ctx context.Context, dir string, room *roomPairController) (*pairingHost, error) {
	handler := func(ctx context.Context, method string, args map[string]any, caller *string) (any, error) {
		name := ""
		if caller != nil {
			name = *caller
		}
		if room == nil {
			return nil, errors.New("助理协作尚未就绪")
		}
		raw, _ := json.Marshal(args)
		switch method {
		case "status":
			return map[string]any{
				"assistant": name, "bound": true,
				"tools":        []string{"pair", "status", "list_windows", "new_window", "send_instruction", "read_result", "wait_complete", "collab_message_send", "collab_message_list", "collab_status", "list_actions", "action"},
				"note":         "旧版绑定通道；新助理接入走研伴助理页连接。",
				"collab_rules": roomCollabRules,
			}, nil
		case "list_actions":
			actions := roomTaskActionCatalog()
			if room.ecosystem != nil {
				actions = append(actions, room.ecosystem.actions()...)
			}
			return map[string]any{"actions": actions}, nil
		case "collab_status":
			return room.collabStatus(name)
		case "action":
			var a struct {
				Action string          `json:"action"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, err
			}
			switch a.Action {
			case "collab_message_send", "collab_message_list", "collab_progress_update":
				return room.room.invoke(name, "", a.Action, a.Params)
			case "collab_memory_write", "collab_memory_read":
				return room.memoryAction(name, a.Action, a.Params)
			}
			if room.tasks != nil {
				if v, handled, err := room.tasks.invoke(roomActor{ID: name}, "action", raw); handled {
					return v, err
				}
			}
			if room.ecosystem != nil {
				if v, handled, err := room.ecosystem.actionForRoom(name, a.Action, a.Params); handled {
					return v, err
				}
			}
			return nil, errors.New("unsupported action: see list_actions")
		}
		if room.windows != nil {
			if v, handled, err := room.windows.invokeFor(name, method, raw); handled {
				return v, err
			}
		}
		if room.tasks != nil {
			if v, handled, err := room.tasks.invoke(roomActor{ID: name}, method, raw); handled {
				return v, err
			}
		}
		return room.room.invoke(name, "", method, raw)
	}
	host, err := newPairingHost(
		pairingFileVault{Path: filepath.Join(dir, "pairing-v1", "binding.bin")},
		pairingLocalPort, nil, handler)
	if err != nil {
		return nil, err
	}
	// box 交集自检：与 room 共用同一 box 会双执行并互删帧，拒绝启动。
	if room != nil {
		roomBoxes := map[string]bool{}
		room.mu.Lock()
		for _, b := range room.routes {
			roomBoxes[b.Box] = true
		}
		room.mu.Unlock()
		host.mu.Lock()
		for _, l := range host.state.links() {
			if l.Remote != nil && roomBoxes[l.Remote.BoxHex] {
				host.mu.Unlock()
				return nil, errors.New("旧配对绑定与协作通道信箱冲突，已拒绝启动旧通道")
			}
		}
		host.mu.Unlock()
	}
	go host.Start(ctx)
	return host, nil
}
