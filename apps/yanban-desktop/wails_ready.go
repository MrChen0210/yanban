package main

import (
	"net/http"
)

func updateReadyRoute(next http.Handler, eligible func() bool, emit func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/app-ready" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "POST JSON required", 405)
			return
		}
		if eligible() != true {
			http.Error(w, "application not ready", 503)
			return
		}
		emit()
		w.WriteHeader(http.StatusNoContent)
	})
}
