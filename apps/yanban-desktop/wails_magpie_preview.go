package main

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
)

func magpiePreview(next http.Handler) http.Handler {
	return magpiePreviewWith(next, newMagpieQuotaClient)
}
func magpiePreviewWith(next http.Handler, open func(string, string) (*magpieQuotaClient, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/magpie-models" {
			magpieModelsHandler(w, r)
			return
		}
		if r.URL.Path != "/migration/magpie-quota" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var input struct {
			Mode     string `json:"mode"`
			Endpoint string `json:"endpoint"`
			Key      string `json:"key"`
			Refresh  bool   `json:"refresh"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || len(input.Key) > 4096 || len(input.Endpoint) > 2048 {
			http.Error(w, "invalid input", 400)
			return
		}
		if input.Mode == "local" {
			input.Endpoint = "http://127.0.0.1:3425"
		} else if input.Mode != "remote" || !strings.HasPrefix(strings.TrimSpace(input.Endpoint), "https://") {
			http.Error(w, "remote requires HTTPS", 400)
			return
		}
		c, e := open(input.Endpoint, input.Key)
		if e != nil {
			http.Error(w, "invalid Magpie address", 400)
			return
		}
		result, e := c.quota(r.Context(), input.Refresh)
		if e != nil {
			http.Error(w, e.Error(), 502)
			return
		}
		emitChat(w, result)
	})
}
