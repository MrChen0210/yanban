package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Only stages bytes: this code does not stop the app, write the installation,
// request administrator rights, or launch anything.
type updateStaging struct {
	mu      sync.Mutex
	dir     string
	network *http.Client
}

func officialUpdateURL(tag, asset string) (string, error) {
	if !updateVersion.MatchString(tag) || !updateAsset.MatchString(asset) || strings.Contains(asset, "..") {
		return "", errors.New("invalid release download identity")
	}
	return "https://github.com/" + yanbanReleaseRepo + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(asset), nil
}
func releaseAssetRedirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	if len(via) > 3 || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" ||
		(u.Hostname() != "release-assets.githubusercontent.com" && u.Hostname() != "objects.githubusercontent.com") {
		return errors.New("unexpected release redirect")
	}
	return nil
}
func plainStagedFile(path string) (os.FileInfo, error) {
	info, e := os.Lstat(path)
	if e == nil && !info.Mode().IsRegular() {
		return nil, errors.New("update staging file is not regular")
	}
	return info, e
}
func verifyStagedFile(b updateBlob, path string) error {
	if _, e := plainStagedFile(path); e != nil {
		return e
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return checkUpdateBlob(b, f)
}
func (s *updateStaging) stage(ctx context.Context, tag string, b updateBlob) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validUpdateHash(b.SHA256) || b.Bytes <= 0 || b.Bytes > updateMaxBytes {
		return "", errors.New("invalid release file")
	}
	source, e := officialUpdateURL(tag, b.Asset)
	if e != nil {
		return "", e
	}
	if !filepath.IsAbs(s.dir) {
		return "", errors.New("staging directory must be absolute")
	}
	if e = os.MkdirAll(s.dir, 0700); e != nil {
		return "", e
	}
	dir, e := os.Lstat(s.dir)
	if e != nil || !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("invalid staging directory")
	}
	verified := filepath.Join(s.dir, b.SHA256+".verified")
	if e = verifyStagedFile(b, verified); e == nil {
		return verified, nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", errors.New("existing verified artifact is unusable")
	}
	partial := filepath.Join(s.dir, b.SHA256+".part")
	offset := int64(0)
	if p, e := plainStagedFile(partial); e == nil {
		offset = p.Size()
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	if offset > b.Bytes {
		return "", errors.New("partial artifact has invalid size")
	}
	if offset < b.Bytes {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if e != nil {
			return "", e
		}
		req.Header.Set("Accept-Encoding", "identity")
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		c := http.Client{Timeout: 3 * time.Minute}
		if s.network != nil {
			c = *s.network
		}
		if c.Timeout <= 0 || c.Timeout > 3*time.Minute {
			c.Timeout = 3 * time.Minute
		}
		c.CheckRedirect = releaseAssetRedirect
		res, e := c.Do(req)
		if e != nil {
			return "", errors.New("release download interrupted")
		}
		defer res.Body.Close()
		if v := res.Header.Get("Content-Encoding"); v != "" && v != "identity" {
			return "", errors.New("compressed update transport rejected")
		}
		remain := b.Bytes - offset
		if offset == 0 && res.StatusCode != 200 {
			return "", fmt.Errorf("release HTTP %d", res.StatusCode)
		}
		if offset > 0 && (res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, b.Bytes-1, b.Bytes)) {
			return "", errors.New("server did not confirm the requested resume range")
		}
		if res.ContentLength >= 0 && res.ContentLength != remain {
			return "", errors.New("incorrect release transfer length")
		}
		f, e := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			return "", e
		}
		info, e := f.Stat()
		if e != nil || info.Size() != offset || !info.Mode().IsRegular() {
			f.Close()
			return "", errors.New("partial artifact changed")
		}
		n, e := io.Copy(f, io.LimitReader(res.Body, remain))
		if e == nil {
			e = f.Sync()
		}
		if closeErr := f.Close(); e == nil {
			e = closeErr
		}
		if e != nil || n != remain {
			return "", errors.New("release download interrupted; partial file retained")
		}
		extra, e := io.Copy(io.Discard, io.LimitReader(res.Body, 1))
		if e != nil || extra != 0 {
			_ = os.Remove(partial)
			return "", errors.New("release transfer exceeded signed size")
		}
	}
	if e = verifyStagedFile(b, partial); e != nil {
		_ = os.Remove(partial)
		return "", e
	}
	if e = os.Rename(partial, verified); e != nil {
		return "", e
	}
	return verified, nil
}
