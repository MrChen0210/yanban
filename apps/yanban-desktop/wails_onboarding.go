package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// 新手引导状态（登录 → 连接助理 → 设置模型）。
//
// /migration/onboarding 提供引导状态读写，前端桥见 ui/wails-guide.js。
//
// 状态单独存 onboarding.json，不并进 preferences.json：外观/字号的
// PUT /migration/preferences 只带 appearance/font_scale，并进去会被
// 每次改主题/字号时冲掉。
type onboardingState struct {
	LoginDone     bool     `json:"login_done"`
	AssistantDone bool     `json:"assistant_done"`
	ModelDone     bool     `json:"model_done"`
	Skipped       []string `json:"skipped"`
}

type onboardingStore struct {
	path string
	mu   sync.Mutex
}

var onboardingStages = []string{"login", "assistant", "model"}

func freshOnboarding() onboardingState {
	return onboardingState{Skipped: []string{}}
}

// read 返回已存状态；文件不存在即首次启动，返回全未完成。
// 文件损坏时报错且不覆盖（与 preferences 的处置一致），前端收到
// 错误仍会把引导页打开，不会再静默消失。
func (s *onboardingStore) read() (onboardingState, error) {
	data, e := os.ReadFile(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return freshOnboarding(), nil
	}
	if e != nil {
		return freshOnboarding(), e
	}
	var v onboardingState
	if e = json.Unmarshal(data, &v); e != nil {
		return freshOnboarding(), errors.New("invalid onboarding data")
	}
	skipped := []string{}
	for _, stage := range v.Skipped {
		if slices.Contains(onboardingStages, stage) && !slices.Contains(skipped, stage) {
			skipped = append(skipped, stage)
		}
	}
	v.Skipped = skipped
	return v, nil
}

func (s *onboardingStore) write(v onboardingState) error {
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".onboarding-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(v); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
}

func (v *onboardingState) apply(action, stage string) bool {
	switch action {
	case "restart":
		*v = freshOnboarding()
		return true
	case "mark", "skip":
		if !slices.Contains(onboardingStages, stage) {
			return false
		}
		if action == "mark" {
			switch stage {
			case "login":
				v.LoginDone = true
			case "assistant":
				v.AssistantDone = true
			case "model":
				v.ModelDone = true
			}
			v.Skipped = slices.DeleteFunc(v.Skipped, func(x string) bool { return x == stage })
		} else if !slices.Contains(v.Skipped, stage) {
			v.Skipped = append(v.Skipped, stage)
		}
		return true
	}
	return false
}

func (s *onboardingStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/onboarding" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		s.mu.Lock()
		defer s.mu.Unlock()
		var v onboardingState
		var e error
		switch r.Method {
		case "GET":
			v, e = s.read()
		case "POST":
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			defer r.Body.Close()
			var req struct {
				Action string `json:"action"`
				Stage  string `json:"stage"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
			d.DisallowUnknownFields()
			if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid onboarding request", 400)
				return
			}
			if v, e = s.read(); e == nil {
				if !v.apply(req.Action, req.Stage) {
					http.Error(w, "invalid onboarding request", 400)
					return
				}
				e = s.write(v)
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if e != nil {
			http.Error(w, "onboarding storage unavailable", 500)
			return
		}
		if v.Skipped == nil {
			v.Skipped = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}
