package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func providerIconMIME(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		size, e := png.DecodeConfig(bytes.NewReader(data))
		if e == nil && size.Width > 0 && size.Height > 0 && size.Width <= 512 && size.Height <= 512 {
			return "image/png"
		}
	}
	if len(data) >= 22 && data[0] == 0 && data[1] == 0 && data[2] == 1 && data[3] == 0 {
		count := int(binary.LittleEndian.Uint16(data[4:6]))
		if count < 1 || count > 32 || 6+count*16 > len(data) {
			return ""
		}
		for i := 0; i < count; i++ {
			entry := data[6+i*16:]
			n := uint64(binary.LittleEndian.Uint32(entry[8:12]))
			at := uint64(binary.LittleEndian.Uint32(entry[12:16]))
			if n == 0 || at < uint64(6+count*16) || at+n > uint64(len(data)) {
				return ""
			}
		}
		return "image/x-icon"
	}
	return ""
}
func fetchProviderIcon(ctx context.Context, endpoint string, client *http.Client) (string, error) {
	u, e := url.Parse(strings.TrimSpace(endpoint))
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("invalid provider origin")
	}
	c := http.Client{Timeout: 4 * time.Second}
	if client != nil {
		c = *client
	}
	if c.Timeout <= 0 || c.Timeout > 4*time.Second {
		c.Timeout = 4 * time.Second
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	origin := url.URL{Scheme: u.Scheme, Host: u.Host}
	for _, p := range []string{"/favicon.ico", "/favicon.png"} {
		origin.Path = p
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, origin.String(), nil)
		if e != nil {
			return "", e
		}
		req.Header.Set("Accept", "image/png, image/x-icon")
		resp, e := c.Do(req)
		if e != nil {
			continue
		}
		const cap = 128 << 10
		data, e := io.ReadAll(io.LimitReader(resp.Body, cap+1))
		resp.Body.Close()
		if resp.StatusCode != 200 || e != nil || len(data) > cap {
			continue
		}
		mime := providerIconMIME(data)
		if mime == "" {
			continue
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	}
	return "", errors.New("provider has no supported icon")
}
func providerIcons(next http.Handler, client *http.Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/provider-icon" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "POST JSON required", 405)
			return
		}
		var q struct {
			Endpoint string `json:"endpoint"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid icon request", 400)
			return
		}
		icon, e := fetchProviderIcon(r.Context(), q.Endpoint, client)
		w.Header().Set("Content-Type", "application/json")
		if e != nil {
			icon = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"icon": icon})
	})
}
