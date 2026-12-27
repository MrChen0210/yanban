package main

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Robust installer for the official Antigravity CLI (agy).
//
// The official install.ps1 downloads a ~335MB binary with a single
// Invoke-WebRequest, which repeatedly timed out on this network. This path
// keeps the same official manifest (version/url/sha512) and install location
// (%LOCALAPPDATA%\agy\bin\agy.exe) and native `agy install` step, while doing
// a verified parallel range download with retries and cleanup. Every child
// process runs hidden; nothing is written outside LOCALAPPDATA/agy and temp.

const (
	agyManifestURL = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/windows_amd64.json"
)

type agyManifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA512  string `json:"sha512"`
}

type agyInstallDeps struct {
	manifestURL string
	client      *http.Client
	targetDir   string
	workers     int
	chunkBytes  int64
	skipSetup   bool // tests may skip executing agy.exe install
}

func defaultAgyInstallDeps() agyInstallDeps {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		if home, e := os.UserCacheDir(); e == nil {
			local = home
		}
	}
	return agyInstallDeps{
		manifestURL: agyManifestURL,
		client:      &http.Client{Timeout: 0},
		targetDir:   filepath.Join(local, "agy", "bin"),
		workers:     16,
		chunkBytes:  2 << 20,
	}
}

func validHTTPSURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	return strings.HasPrefix(raw, "https://") && len(raw) < 2048 && !strings.ContainsAny(raw, " \r\n\t")
}

func fetchAgyManifest(ctx context.Context, d agyInstallDeps) (agyManifest, error) {
	var m agyManifest
	mctx, mcancel := context.WithTimeout(ctx, 30*time.Second)
	defer mcancel()
	req, e := http.NewRequestWithContext(mctx, "GET", d.manifestURL, nil)
	if e != nil {
		return m, errors.New("无法构造版本清单请求")
	}
	req.Header.Set("Accept", "application/json")
	r, e := d.client.Do(req)
	if e != nil {
		return m, fmt.Errorf("无法获取 Antigravity 版本清单：%v", e)
	}
	defer r.Body.Close()
	body, e := io.ReadAll(io.LimitReader(r.Body, 65537))
	if e != nil || len(body) > 65536 || r.StatusCode != 200 {
		return m, fmt.Errorf("Antigravity 版本清单请求失败（HTTP %d）", r.StatusCode)
	}
	if json.Unmarshal(body, &m) != nil || !validHTTPSURL(m.URL) || len(m.SHA512) != 128 || strings.TrimSpace(m.Version) == "" {
		return m, errors.New("Antigravity 版本清单格式无效")
	}
	if _, e := hex.DecodeString(m.SHA512); e != nil {
		return m, errors.New("Antigravity 版本清单校验值无效")
	}
	return m, nil
}

// downloadVerifiedFile downloads url into dest atomically using parallel range
// requests when supported, retries failed chunks, and verifies sha512.
func downloadVerifiedFile(ctx context.Context, client *http.Client, url, sha512Hex, dest string, workers int, chunkBytes int64) (int64, error) {
	if workers < 1 {
		workers = 1
	}
	if workers > 24 {
		workers = 24
	}
	if chunkBytes < 64<<10 {
		chunkBytes = 64 << 10
	}
	hctx, hcancel := context.WithTimeout(ctx, 30*time.Second)
	defer hcancel()
	head, e := http.NewRequestWithContext(hctx, "HEAD", url, nil)
	if e != nil {
		return 0, e
	}
	var size int64 = -1
	rangeOK := false
	if r, err := client.Do(head); err == nil {
		if r.ContentLength > 0 {
			size = r.ContentLength
		}
		if strings.Contains(strings.ToLower(r.Header.Get("Accept-Ranges")), "bytes") {
			rangeOK = true
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1))
		r.Body.Close()
	} else if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	dir := filepath.Dir(dest)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return 0, e
	}
	tmp, e := os.CreateTemp(dir, ".agy-download-*.part")
	if e != nil {
		return 0, e
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	if !rangeOK || size <= 0 {
		// Single stream fallback (server without Range support).
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, fmt.Errorf("下载 Antigravity CLI 失败：%v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return 0, fmt.Errorf("下载 Antigravity CLI 失败（HTTP %d）", resp.StatusCode)
		}
		if err := tmp.Truncate(0); err != nil {
			return 0, err
		}
		if _, err := io.Copy(tmp, resp.Body); err != nil {
			return 0, fmt.Errorf("下载 Antigravity CLI 中断：%v", err)
		}
		size, _ = tmp.Seek(0, io.SeekEnd)
	} else {
		if e := tmp.Truncate(size); e != nil {
			// Truncate on Windows extends sparse or zero-fills; either is fine
			// because every byte is overwritten by range chunks below.
			return 0, e
		}
		type job struct{ start, end int64 }
		jobs := make(chan job)
		var wg sync.WaitGroup
		var mu sync.Mutex
		var firstErr error
		dctx, cancel := context.WithCancel(ctx)
		defer cancel()
		setErr := func(err error) {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
				cancel()
			}
			mu.Unlock()
		}
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buf := make([]byte, 256<<10)
				for j := range jobs {
					if dctx.Err() != nil {
						return
					}
					need := j.end - j.start + 1
					var lastErr error
					for attempt := 0; attempt < 8; attempt++ {
						if dctx.Err() != nil {
							return
						}
						lastErr = func() error {
							actx, acancel := context.WithTimeout(dctx, 60*time.Second)
							defer acancel()
							req, err := http.NewRequestWithContext(actx, "GET", url, nil)
							if err != nil {
								return err
							}
							req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", j.start, j.end))
							resp, err := client.Do(req)
							if err != nil {
								return err
							}
							defer resp.Body.Close()
							if resp.StatusCode != 206 {
								return fmt.Errorf("range request rejected（HTTP %d）", resp.StatusCode)
							}
							var off int64
							for off < need {
								n := int64(len(buf))
								if need-off < n {
									n = need - off
								}
								r, er := resp.Body.Read(buf[:n])
								if r > 0 {
									if _, werr := tmp.WriteAt(buf[:r], j.start+off); werr != nil {
										return werr
									}
									off += int64(r)
								}
								if er == io.EOF {
									break
								}
								if er != nil {
									return er
								}
							}
							if off != need {
								return fmt.Errorf("分块下载不完整（%d/%d）", off, need)
							}
							return nil
						}()
						if lastErr == nil {
							break
						}
						select {
						case <-dctx.Done():
							return
						case <-time.After(time.Duration(attempt+1) * 300 * time.Millisecond):
						}
					}
					if lastErr != nil {
						setErr(fmt.Errorf("下载 Antigravity CLI 分块失败：%v", lastErr))
						return
					}
				}
			}()
		}
		var dispatchErr error
		for start := int64(0); start < size; start += chunkBytes {
			end := start + chunkBytes - 1
			if end >= size {
				end = size - 1
			}
			select {
			case jobs <- job{start, end}:
			case <-dctx.Done():
				dispatchErr = dctx.Err()
			}
			if dispatchErr != nil {
				break
			}
		}
		close(jobs)
		wg.Wait()
		if firstErr != nil {
			return 0, firstErr
		}
		if dispatchErr != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, dispatchErr
		}
	}
	if _, e := tmp.Seek(0, io.SeekStart); e != nil {
		return 0, e
	}
	h := sha512.New()
	if _, e := io.Copy(h, tmp); e != nil {
		return 0, e
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, sha512Hex) {
		return 0, errors.New("Antigravity CLI 下载完成但 SHA-512 校验失败")
	}
	if e := tmp.Sync(); e != nil {
		return 0, e
	}
	if e := tmp.Close(); e != nil {
		return 0, e
	}
	if e := os.Rename(tmpName, dest); e != nil {
		return 0, e
	}
	return size, nil
}

// installAntigravityCLI is the Windows product installer path used by
// cliInstall: manifest -> verified parallel download -> LOCALAPPDATA install
// -> hidden `agy install` handoff. No console window is shown.
func installAntigravityCLI(ctx context.Context, d agyInstallDeps) (string, error) {
	m, e := fetchAgyManifest(ctx, d)
	if e != nil {
		return "", e
	}
	if e := os.MkdirAll(d.targetDir, 0700); e != nil {
		return "", fmt.Errorf("无法创建安装目录：%v", e)
	}
	target := filepath.Join(d.targetDir, "agy.exe")
	if _, statErr := os.Stat(target); statErr == nil {
		return "Antigravity CLI 已安装：" + target, nil
	}
	part := target + ".download"
	defer os.Remove(part)
	size, e := downloadVerifiedFile(ctx, d.client, m.URL, m.SHA512, part, d.workers, d.chunkBytes)
	if e != nil {
		return "", e
	}
	if e := os.Rename(part, target); e != nil {
		return "", fmt.Errorf("无法写入 agy.exe：%v", e)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Antigravity CLI %s 已下载并校验（%s 字节，SHA-512 通过），安装到 %s\n", m.Version, strconv.FormatInt(size, 10), target)
	if d.skipSetup {
		return strings.TrimSpace(b.String()), nil
	}
	// Native environment setup. Official script treats setup warnings as
	// non-fatal once the binary is in place; run hidden with a bounded timeout.
	sctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	setupOut, setupCode, setupErr := runHiddenOutput(sctx, target, []string{"install"}, nil, d.targetDir, 90*time.Second)
	if strings.TrimSpace(setupOut) != "" {
		b.WriteString("agy install 输出：" + strings.TrimSpace(limitRunes(setupOut, 1000)) + "\n")
	}
	if setupErr != nil || setupCode != 0 {
		b.WriteString("agy install 环境设置未完成（二进制已安装）：" + fmt.Sprintf("exit=%d err=%v", setupCode, setupErr) + "\n")
	} else {
		b.WriteString("agy install 环境设置完成\n")
	}
	return strings.TrimSpace(b.String()), nil
}

// Test hook: allow unit tests to avoid touching the real LOCALAPPDATA.
var antigravityInstallDeps = defaultAgyInstallDeps

func cliInstallAntigravity(ctx context.Context) (string, error) {
	if runtime.GOOS == "windows" {
		return installAntigravityCLI(ctx, antigravityInstallDeps())
	}
	// Non-Windows keeps the official script (unchanged behavior).
	return runInstallCommand(ctx, "bash", "-c", "curl -fsSL https://antigravity.google/cli/install.sh | bash")
}
