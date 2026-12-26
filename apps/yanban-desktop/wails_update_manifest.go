package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
)

const yanbanReleaseRepo = "MrChen0210/yanban"

type updateBlob struct {
	Asset  string `json:"asset"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}
type updateDelta struct {
	From string     `json:"from_sha256"`
	Blob updateBlob `json:"blob"`
}
type updateComponent struct {
	ID     string        `json:"id"`
	Full   updateBlob    `json:"full"`
	Deltas []updateDelta `json:"deltas"`
}
type updateManifest struct {
	Repo       string            `json:"repo"`
	Channel    string            `json:"channel"`
	Platform   string            `json:"platform"`
	Revision   uint64            `json:"revision"`
	Version    string            `json:"version"`
	Components []updateComponent `json:"components"`
}
type updateChoice struct {
	Component     string
	Kind          string
	Fetch, Target updateBlob
	Base          string
}

var updateAsset = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var updateVersion = regexp.MustCompile(`^v?[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}(?:-[A-Za-z0-9.]{1,40})?$`)

const updateMaxBytes int64 = 512 << 20

func verifyYanbanUpdate(raw, sig []byte, key ed25519.PublicKey, channel, platform string, floor uint64) (updateManifest, error) {
	var m updateManifest
	if len(raw) == 0 || len(raw) > 256<<10 || len(key) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, raw, sig) {
		return m, errors.New("invalid release manifest signature")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF {
		return updateManifest{}, errors.New("invalid release manifest")
	}
	if (channel != "dev" && channel != "stable") || m.Channel != channel || m.Repo != yanbanReleaseRepo || m.Platform != platform || (platform != "windows-amd64" && platform != "windows-arm64") || m.Revision <= floor || !updateVersion.MatchString(m.Version) || (channel == "stable" && strings.Contains(m.Version, "-")) {
		return updateManifest{}, errors.New("release identity or revision rejected")
	}
	if len(m.Components) == 0 || len(m.Components) > 32 {
		return updateManifest{}, errors.New("invalid release component count")
	}
	ids, assets := map[string]bool{}, map[string]bool{}
	check := func(b updateBlob) bool {
		a := strings.ToLower(b.Asset)
		if !updateAsset.MatchString(b.Asset) || strings.Contains(b.Asset, "..") || assets[a] || !validUpdateHash(b.SHA256) || b.Bytes <= 0 || b.Bytes > updateMaxBytes {
			return false
		}
		assets[a] = true
		return true
	}
	for _, c := range m.Components {
		id := strings.ToLower(c.ID)
		if !updateAsset.MatchString(c.ID) || strings.Contains(c.ID, "..") || ids[id] || !check(c.Full) || len(c.Deltas) > 32 {
			return updateManifest{}, errors.New("invalid release artifact")
		}
		ids[id] = true
		bases := map[string]bool{}
		for _, p := range c.Deltas {
			if !validUpdateHash(p.From) || p.From == c.Full.SHA256 || bases[p.From] || !check(p.Blob) || p.Blob.Bytes >= c.Full.Bytes {
				return updateManifest{}, errors.New("invalid update delta")
			}
			bases[p.From] = true
		}
	}
	return m, nil
}
func validUpdateHash(v string) bool {
	raw, e := hex.DecodeString(v)
	return e == nil && len(raw) == sha256.Size && v == strings.ToLower(v)
}

// Plan structural changes only. A matching content hash, not a displayed
// version number, selects a delta. A missing delta needs explicit consent.
func (m updateManifest) plan(installed map[string]string, allowComponent bool) ([]updateChoice, error) {
	out := make([]updateChoice, 0, len(m.Components))
	for _, c := range m.Components {
		base := installed[c.ID]
		if base == c.Full.SHA256 {
			continue
		}
		found := false
		for _, p := range c.Deltas {
			if base == p.From {
				out = append(out, updateChoice{c.ID, "delta", p.Blob, c.Full, base})
				found = true
				break
			}
		}
		if found {
			continue
		}
		if !allowComponent {
			return nil, errors.New("matching delta unavailable; component download requires approval")
		}
		out = append(out, updateChoice{c.ID, "component", c.Full, c.Full, base})
	}
	return out, nil
}
func checkUpdateBlob(b updateBlob, reader io.Reader) error {
	if b.Bytes <= 0 || b.Bytes > updateMaxBytes || !validUpdateHash(b.SHA256) {
		return errors.New("invalid update artifact declaration")
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(reader, b.Bytes+1))
	if e != nil || n != b.Bytes || hex.EncodeToString(h.Sum(nil)) != b.SHA256 {
		return errors.New("update artifact did not match signed metadata")
	}
	return nil
}
