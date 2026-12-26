package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

type miniTaskSummary struct {
	ID        string `json:"task_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Result    string `json:"result"`
	Truncated bool   `json:"result_truncated"`
}
type miniTaskList struct {
	Items []miniTaskSummary `json:"items"`
}
type miniTaskReader interface {
	listTasks(context.Context, string) (miniTaskList, error)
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
func (d *miniQRDesktop) taskListMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/wechat/tasks" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method != "GET" {
			http.Error(w, "method not allowed", 405)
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
		data, err := service.listTasks(r.Context(), session.Access)
		if err != nil {
			http.Error(w, "cannot read mobile tasks", 502)
			return
		}
		emitChat(w, data)
	})
}
