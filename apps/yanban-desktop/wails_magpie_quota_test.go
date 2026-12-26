package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMagpieQuotaScopes(t *testing.T) {
	var requests []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/v1/magpie/quotas/cards", "/v1/magpie/quotas/refresh":
			switch r.Header.Get("Authorization") {
			case "Bearer fixture-restricted":
				http.Error(w, "held", 403)
			case "Bearer fixture-invalid":
				http.Error(w, "unauthorized", 401)
			case "Bearer fixture-full":
				_, _ = io.WriteString(w, `{"data":[{"name":"Fixture","asOf":"2026-12-25T13:00:00Z","windows":[{"name":"pool","pool":"shared","used":25,"resetsAt":"2026-12-26T13:00:00Z"},{"name":"a","pool":"shared","family":"a","used":25},{"name":"unknown"},{"name":"zero","used":0}]}]}`)
			default:
				t.Error("missing fixture authorization")
			}
		case "/v1/magpie/limit":
			if r.Header.Get("Authorization") != "Bearer fixture-restricted" {
				t.Error("wrong key for own limit")
			}
			_, _ = io.WriteString(w, `{"limited":true,"limits":[{"period":"daily","calls":2,"tokensLeft":1000}]}`)
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	}))
	defer srv.Close()
	create := func(variant string) *magpieQuotaClient {
		m, e := newMagpieQuotaClient(srv.URL+"/v1", "fixture-"+variant)
		if e != nil {
			t.Fatal(e)
		}
		m.client.Transport = srv.Client().Transport
		return m
	}
	ctx := context.Background()
	full := create("full")
	data, e := full.quota(ctx, false)
	if e != nil || len(data.Cards) != 1 || len(data.Cards[0].Windows) != 3 || data.Cards[0].Windows[1].Used != nil ||
		data.Cards[0].Windows[2].Used == nil || *data.Cards[0].Windows[2].Used != 0 {
		t.Fatal(data, e)
	}
	if _, e = full.quota(ctx, true); e != nil {
		t.Fatal(e)
	}
	key, e := create("restricted").quota(ctx, false)
	if e != nil || key.Scope != "key_only" || key.KeyLimited == nil || !*key.KeyLimited || len(key.Cards) != 0 {
		t.Fatal(key, e)
	}
	if _, e = create("invalid").quota(ctx, false); e == nil {
		t.Fatal("401 mistaken for a usable key")
	}
	want := "[GET /v1/magpie/quotas/cards POST /v1/magpie/quotas/refresh GET /v1/magpie/quotas/cards GET /v1/magpie/limit GET /v1/magpie/quotas/cards]"
	if actual := fmt.Sprint(requests); actual != want {
		t.Fatal(actual)
	}
	if _, e = newMagpieQuotaClient("http://example.invalid", "not-sent"); e == nil {
		t.Fatal("allowed plaintext remote authorization")
	}
}
