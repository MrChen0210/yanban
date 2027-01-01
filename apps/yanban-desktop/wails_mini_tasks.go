package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
)

type miniTaskAttachment struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	FileID string `json:"file_id,omitempty"`
}
type miniTaskRecord struct {
	Seconds int64  `json:"seconds"`
	FileID  string `json:"file_id,omitempty"`
}
type miniTaskSchedule struct {
	Cron    string `json:"cron"`
	Enabled bool   `json:"enabled"`
}
type miniTaskEvent struct {
	Type   string `json:"type"`
	AtMS   int64  `json:"at_ms"`
	Detail string `json:"detail,omitempty"`
}
type miniTaskSummary struct {
	ID               string               `json:"task_id"`
	Title            string               `json:"title"`
	Content          string               `json:"content"`
	ProjectSyncID    string               `json:"project_sync_id"`
	Status           string               `json:"status"`
	Result           string               `json:"result"`
	Truncated        bool                 `json:"result_truncated"`
	Model            string               `json:"model"`
	Thinking         string               `json:"thinking"`
	ServiceTier      string               `json:"service_tier,omitempty"`
	Permission       string               `json:"permission"`
	ConversationSync string               `json:"conversation_sync_id"`
	TaskKind         string               `json:"task_kind"`
	Experts          []string             `json:"experts"`
	Skills           []string             `json:"skills"`
	Connectors       []string             `json:"connectors"`
	Attachments      []miniTaskAttachment `json:"attachments"`
	Record           *miniTaskRecord      `json:"record"`
	Schedule         *miniTaskSchedule    `json:"schedule"`
	NotifyTemplateID []string             `json:"notify_template_ids"`
	Adopted          map[string]any       `json:"adopted"`
	Events           []miniTaskEvent      `json:"events"`
}
type miniTaskList struct {
	Items []miniTaskSummary `json:"items"`
}
type miniTaskDownload struct {
	FileID     string `json:"file_id"`
	Name       string `json:"name"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	DataBase64 string `json:"data_base64"`
}

// BATCH15: 超过 4MiB 附件/录音的云存储临时直链响应。
type miniTaskFileLink struct {
	FileID      string `json:"file_id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	MaxAgeSec   int    `json:"max_age_sec"`
	ExpiresAtMS int64  `json:"expires_at_ms"`
}

// miniTaskLinkService 是可选扩展接口：旧测试/旧服务不实现时大附件路径明确报 link_unavailable，不退化为假下载。
type miniTaskLinkService interface {
	fileLink(ctx context.Context, token, taskID, fileID string) (miniTaskFileLink, error)
}
type miniTaskReader interface {
	listTasks(context.Context, string) (miniTaskList, error)
}
type miniTaskService interface {
	miniTaskReader
	claimTasks(context.Context, string, string) (miniTaskList, error)
	updateTask(context.Context, string, map[string]any) (miniTaskSummary, error)
	downloadTaskFile(context.Context, string, string, string) (miniTaskDownload, error)
}

func (c *miniQRClient) listTasks(ctx context.Context, token string) (miniTaskList, error) {
	var data miniTaskList
	if token == "" || len(token) > 4096 {
		return data, errors.New("invalid session")
	}
	err := c.call(ctx, map[string]string{"action": "mtask_list", "access_token": token, "limit": "25"}, &data)
	if err != nil {
		return miniTaskList{}, err
	}
	if len(data.Items) > 25 {
		return miniTaskList{}, errors.New("task list exceeded limit")
	}
	if data.Items == nil {
		data.Items = []miniTaskSummary{}
	}
	return data, nil
}

// BATCH14: 复用云函数既有 mtask_poll 原子认领入口 + mtask_update 回写 + mtask_file_download 附件下载。
func (c *miniQRClient) claimTasks(ctx context.Context, token, device string) (miniTaskList, error) {
	var data miniTaskList
	if token == "" || len(token) > 4096 {
		return data, errors.New("invalid session")
	}
	err := c.callJSON(ctx, map[string]any{"action": "mtask_poll", "access_token": token, "device": device}, &data)
	if err != nil {
		return miniTaskList{}, err
	}
	if len(data.Items) > 20 {
		return miniTaskList{}, errors.New("claimed task list exceeded limit")
	}
	if data.Items == nil {
		data.Items = []miniTaskSummary{}
	}
	return data, nil
}

func (c *miniQRClient) updateTask(ctx context.Context, token string, payload map[string]any) (miniTaskSummary, error) {
	var out struct {
		Task miniTaskSummary `json:"task"`
	}
	if token == "" || len(token) > 4096 {
		return miniTaskSummary{}, errors.New("invalid session")
	}
	fields := make(map[string]any, len(payload)+2)
	for k, v := range payload {
		if k == "action" || k == "access_token" {
			continue
		}
		fields[k] = v
	}
	fields["action"] = "mtask_update"
	fields["access_token"] = token
	if err := c.callJSON(ctx, fields, &out); err != nil {
		return miniTaskSummary{}, err
	}
	if strings.TrimSpace(out.Task.ID) == "" {
		return miniTaskSummary{}, errors.New("invalid mtask_update response")
	}
	return out.Task, nil
}

func (c *miniQRClient) downloadTaskFile(ctx context.Context, token, taskID, fileID string) (miniTaskDownload, error) {
	var out miniTaskDownload
	if token == "" || len(token) > 4096 || taskID == "" || fileID == "" {
		return out, errors.New("invalid download request")
	}
	if err := c.callJSON(ctx, map[string]any{
		"action": "mtask_file_download", "access_token": token, "task_id": taskID, "file_id": fileID,
	}, &out); err != nil {
		return miniTaskDownload{}, err
	}
	return out, nil
}

func (c *miniQRClient) fileLink(ctx context.Context, token, taskID, fileID string) (miniTaskFileLink, error) {
	var out miniTaskFileLink
	if token == "" || len(token) > 4096 || taskID == "" || fileID == "" {
		return out, errors.New("invalid file link request")
	}
	if err := c.callJSON(ctx, map[string]any{
		"action": "mtask_file_link", "access_token": token, "task_id": taskID, "file_id": fileID,
	}, &out); err != nil {
		return miniTaskFileLink{}, err
	}
	if strings.TrimSpace(out.URL) == "" {
		return miniTaskFileLink{}, &miniCloudError{Code: "MTASK_FILE_LINK_FAILED", Message: "云存储临时直链为空"}
	}
	return out, nil
}

func miniTaskDeviceName() string {
	if h, err := os.Hostname(); err == nil {
		if h = strings.TrimSpace(h); h != "" && len(h) <= 120 {
			return h
		}
	}
	return "研伴电脑版"
}

func (d *miniQRDesktop) taskListMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/wechat/tasks/approval" {
			d.handleTaskApproval(w, r)
			return
		}
		if r.URL.Path != "/migration/wechat/tasks" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		service, ok := d.svc.(miniTaskReader)
		var session struct {
			Access string `json:"access_token"`
		}
		d.mu.Lock()
		valid := d.view().State == "confirmed" && json.Unmarshal(d.session, &session) == nil && session.Access != ""
		d.mu.Unlock()
		if !ok || !valid {
			http.Error(w, "login required", 401)
			return
		}
		if r.Method == "GET" {
			data, err := service.listTasks(r.Context(), session.Access)
			if err != nil {
				http.Error(w, "cannot read mobile tasks", 502)
				return
			}
			emitChat(w, data)
			return
		}
		if r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var cmd struct {
			Action string `json:"action"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		if strings.TrimSpace(cmd.Action) != "claim" {
			http.Error(w, "unknown action", 400)
			return
		}
		taskSvc, ok := d.svc.(miniTaskService)
		if !ok || d.executor == nil {
			http.Error(w, "mobile task executor unavailable", 503)
			return
		}
		out, err := d.executor.claimAndExecute(r.Context(), session.Access, taskSvc, miniTaskDeviceName())
		if err != nil {
			http.Error(w, "cannot claim mobile tasks", 502)
			return
		}
		emitChat(w, out)
	})
}
