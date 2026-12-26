package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestYanbanUpdatePlanAndIntegrity(t *testing.T) {
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	artifact := func(name, content string) updateBlob {
		h := sha256.Sum256([]byte(content))
		return updateBlob{name, hex.EncodeToString(h[:]), int64(len(content))}
	}
	old := artifact("old.exe", "old content")
	full := artifact("yanban.exe", "new binary content")
	diff := artifact("old-to-new.patch", "delta")
	manifest := updateManifest{Repo: yanbanReleaseRepo, Channel: "dev", Platform: "windows-amd64", Revision: 7, Version: "2.0.0-rc.1",
		Components: []updateComponent{{ID: "desktop", Full: full, Deltas: []updateDelta{{From: old.SHA256, Blob: diff}}}}}
	makeSigned := func(m updateManifest) ([]byte, []byte) {
		raw, e := json.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		return raw, ed25519.Sign(priv, raw)
	}
	raw, sig := makeSigned(manifest)
	m, e := verifyYanbanUpdate(raw, sig, pub, "dev", "windows-amd64", 6)
	if e != nil {
		t.Fatal(e)
	}
	find, e := m.plan(map[string]string{"desktop": old.SHA256}, false)
	if e != nil || len(find) != 1 || find[0].Kind != "delta" || find[0].Target != full || find[0].Fetch != diff {
		t.Fatalf("unexpected plan %v %v", find, e)
	}
	if _, e = m.plan(map[string]string{}, false); e == nil {
		t.Fatal("silent full download")
	}
	if plan, e := m.plan(map[string]string{}, true); e != nil || len(plan) != 1 || plan[0].Kind != "component" {
		t.Fatalf("component fallback %v %v", plan, e)
	}
	if plan, e := m.plan(map[string]string{"desktop": full.SHA256}, false); e != nil || len(plan) != 0 {
		t.Fatalf("unchanged component not skipped %v %v", plan, e)
	}
	if e = checkUpdateBlob(full, strings.NewReader("new binary content")); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"new binary conten", "new binary content!", "NEW binary content"} {
		if e = checkUpdateBlob(full, strings.NewReader(bad)); e == nil {
			t.Fatal("accepted incorrect artifact")
		}
	}
	if _, e = verifyYanbanUpdate(append(append([]byte{}, raw...), ' '), sig, pub, "dev", "windows-amd64", 6); e == nil {
		t.Fatal("mutated payload accepted")
	}
	for _, target := range []struct {
		channel, platform string
		floor             uint64
	}{{"stable", "windows-amd64", 6}, {"dev", "windows-arm64", 6}, {"dev", "windows-amd64", 7}} {
		if _, e = verifyYanbanUpdate(raw, sig, pub, target.channel, target.platform, target.floor); e == nil {
			t.Fatalf("invalid target %v", target)
		}
	}
	manifest.Components[0].Full.Asset = "../escape.exe"
	bad, badSig := makeSigned(manifest)
	if _, e = verifyYanbanUpdate(bad, badSig, pub, "dev", "windows-amd64", 6); e == nil {
		t.Fatal("unsafe artifact name")
	}
}
