package main

// 本地预测模型服务层与 HTTP 缝：语义对齐 Rust apps/yanban-desktop/src/
// task17_ipc.rs 的 local_model_* 命令（档位持久化在 preferences 的
// pers_local_model_tier、下载一键同时装引擎、切换档位删旧下新等）。
// UI 经 wails-task-bridge 的 invoke 映射到 POST /migration/local-model；
// 下载进度由桥轮询 local_model_status 合成 yanban://local-model/progress
// 事件（轮询的是真实状态、不伪造进度）。

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

type localModelService struct {
	manager *localModelManager
	prefs   *preferences
}

func newLocalModelService(dir string, prefs *preferences) *localModelService {
	tier := "2b"
	service := &localModelService{prefs: prefs}
	if saved, err := service.savedTier(); err == nil && saved != "" {
		tier = saved
	}
	service.manager = newLocalModelManager(dir, tier, nil)
	service.manager.spawnIdleMonitor()
	return service
}

func (s *localModelService) savedTier() (string, error) {
	if s.prefs == nil {
		return "2b", nil
	}
	s.prefs.mu.Lock()
	defer s.prefs.mu.Unlock()
	settings, err := s.prefs.read()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(settings.PersLocalModelTier) == "" {
		return "2b", nil
	}
	return normalizeLocalModelTier(settings.PersLocalModelTier)
}

func (s *localModelService) saveTier(tier string) error {
	if s.prefs == nil {
		return nil
	}
	s.prefs.mu.Lock()
	defer s.prefs.mu.Unlock()
	settings, err := s.prefs.read()
	if err != nil {
		return err
	}
	settings.PersLocalModelTier = tier
	return s.prefs.write(settings)
}

// statusWithPrefs 对齐 task17_ipc::status_with_prefs：先把 manager 档位
// 同步到持久化档位再读状态。
func (s *localModelService) statusWithPrefs() (localModelStatus, error) {
	tier, err := s.savedTier()
	if err != nil {
		return localModelStatus{}, err
	}
	if s.manager.currentTier() != tier {
		if _, err := s.manager.setTier(tier); err != nil {
			return localModelStatus{}, err
		}
	}
	return s.manager.status()
}

func (s *localModelService) download(tierArg string) (localModelStatus, error) {
	tier, err := s.savedTier()
	if err != nil {
		return localModelStatus{}, err
	}
	if strings.TrimSpace(tierArg) != "" {
		requested, err := normalizeLocalModelTier(tierArg)
		if err != nil {
			return localModelStatus{}, err
		}
		if tier != requested {
			oldStatus, err := s.manager.status()
			if err != nil {
				return localModelStatus{}, err
			}
			for _, item := range oldStatus.Tiers {
				if item.ID == tier && item.Downloaded {
					return localModelStatus{}, errors.New("切换档位前请先删除已下载的「" + oldStatus.TierLabel + "」（" + oldStatus.SizeLabel + "）")
				}
			}
			if err := s.saveTier(requested); err != nil {
				return localModelStatus{}, err
			}
			tier = requested
		}
	}
	if _, err := s.manager.setTier(tier); err != nil {
		return localModelStatus{}, err
	}
	// 一键同时安装模型与官方 llama.cpp Windows CPU 引擎，各自断点续传+校验。
	status, err := s.manager.status()
	if err != nil {
		return localModelStatus{}, err
	}
	if !status.EngineAvailable {
		if _, err := s.manager.startEngineDownload(); err != nil {
			return localModelStatus{}, err
		}
	}
	return s.manager.startDownload(tier)
}

func (s *localModelService) setTier(tierArg string, deleteOld bool) (localModelStatus, error) {
	tier, err := normalizeLocalModelTier(tierArg)
	if err != nil {
		return localModelStatus{}, err
	}
	old, err := s.savedTier()
	if err != nil {
		return localModelStatus{}, err
	}
	if old == tier {
		return s.manager.status()
	}
	status, err := s.manager.status()
	if err != nil {
		return localModelStatus{}, err
	}
	var oldTier *localModelTierView
	targetDownloaded := false
	for i := range status.Tiers {
		if status.Tiers[i].ID == old && status.Tiers[i].Downloaded {
			oldTier = &status.Tiers[i]
		}
		if status.Tiers[i].ID == tier && status.Tiers[i].Downloaded {
			targetDownloaded = true
		}
	}
	if oldTier != nil {
		if !deleteOld {
			return localModelStatus{}, errors.New("切换档位前需删除已下载的旧模型「" + oldTier.Label + "」（" + oldTier.SizeLabel + "）以释放空间")
		}
		if _, err := s.manager.delete(old); err != nil {
			return localModelStatus{}, err
		}
	}
	if err := s.saveTier(tier); err != nil {
		return localModelStatus{}, err
	}
	if _, err := s.manager.setTier(tier); err != nil {
		return localModelStatus{}, err
	}
	if oldTier != nil && !targetDownloaded {
		// 删旧下新：显式删除旧模型后立即开始下载新档位（对齐 Rust）。
		return s.manager.startDownload(tier)
	}
	return s.manager.status()
}

func (s *localModelService) delete(tierArg string) (localModelStatus, error) {
	target := ""
	if strings.TrimSpace(tierArg) != "" {
		normalized, err := normalizeLocalModelTier(tierArg)
		if err != nil {
			return localModelStatus{}, err
		}
		target = normalized
	} else {
		saved, err := s.savedTier()
		if err != nil {
			return localModelStatus{}, err
		}
		target = saved
	}
	return s.manager.delete(target)
}

type localModelRequest struct {
	Action         string `json:"action"`
	Tier           string `json:"tier,omitempty"`
	DeleteOld      *bool  `json:"deleteOld,omitempty"`
	DeleteOldSnake *bool  `json:"delete_old,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
}

func (s *localModelService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/local-model" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fail := func(status int, message string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": message})
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			fail(http.StatusMethodNotAllowed, "只接受 POST 请求")
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			fail(http.StatusUnsupportedMediaType, "请求必须是 JSON")
			return
		}
		var request localModelRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		if err := decoder.Decode(&request); err != nil {
			fail(http.StatusBadRequest, "请求格式不正确")
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			fail(http.StatusBadRequest, "请求格式不正确")
			return
		}
		deleteOld := false
		if request.DeleteOld != nil {
			deleteOld = *request.DeleteOld
		}
		if request.DeleteOldSnake != nil {
			deleteOld = *request.DeleteOldSnake
		}
		var result any
		var err error
		switch request.Action {
		case "local_model_status":
			result, err = s.statusWithPrefs()
		case "local_model_download":
			result, err = s.download(request.Tier)
		case "local_engine_download":
			result, err = s.manager.startEngineDownload()
		case "local_engine_cancel":
			result, err = s.manager.cancelEngine()
		case "local_engine_delete":
			result, err = s.manager.deleteEngine()
		case "local_model_warm":
			if err = s.manager.warmEngine(); err == nil {
				result = true
			}
		case "local_model_cancel":
			result, err = s.manager.cancel()
		case "local_model_delete":
			result, err = s.delete(request.Tier)
		case "local_model_set_tier":
			result, err = s.setTier(request.Tier, deleteOld)
		case "personal_local_model_tier_get":
			result, err = s.savedTier()
		case "local_model_predict":
			// Rust manager.predict 的直通口（验收/冒烟用；产品续写推荐
			// 还需 recommendations 的 prompt 组装与清洗，属另一组）。
			var text string
			text, err = s.manager.predict(request.Prompt)
			if err == nil {
				result = map[string]any{"ok": true, "content": text}
			}
		default:
			fail(http.StatusBadRequest, "未知的本地模型操作："+request.Action)
			return
		}
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}
