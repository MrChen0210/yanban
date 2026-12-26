package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderIconSameOriginNoCredentials(t *testing.T) {
	var picture bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 2, 2))
	im.Set(1, 1, color.White)
	if e := png.Encode(&picture, im); e != nil {
		t.Fatal(e)
	}
	outside := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("followed icon redirect")
		http.Error(w, "unexpected", 500)
	}))
	defer outside.Close()
	calls := 0
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("icon request contained credentials or used wrong method")
		}
		switch r.URL.Path {
		case "/favicon.ico":
			http.Redirect(w, r, outside.URL, 302)
		case "/favicon.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(picture.Bytes())
		default:
			t.Error("icon requested the API path")
		}
	}))
	defer endpoint.Close()
	out, e := fetchProviderIcon(context.Background(), endpoint.URL+"/v1/chat/completions", endpoint.Client())
	if e != nil || !strings.HasPrefix(out, "data:image/png;base64,") || calls != 2 {
		t.Fatal(out, e, calls)
	}
	if providerIconMIME([]byte("<svg></svg>")) != "" || providerIconMIME([]byte("<html></html>")) != "" {
		t.Fatal("active or non-image document accepted")
	}
	if _, e = fetchProviderIcon(context.Background(), "http://example.invalid/v1", nil); e == nil {
		t.Fatal("unencrypted URL accepted")
	}
}
