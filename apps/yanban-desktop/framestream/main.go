// framestream: Freefall 式变化帧采样（Windows 版）
// 开关默认关：进程启动只监听本地 HTTP，收到 /start 才采集，/stop 立停。
// 画面静止零帧：降采样灰度差分门控，变化超过阈值才出帧落盘。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetDC             = user32.NewProc("GetDC")
	procReleaseDC         = user32.NewProc("ReleaseDC")
	procGetSystemMetrics  = user32.NewProc("GetSystemMetrics")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject      = gdi32.NewProc("SelectObject")
	procBitBlt            = gdi32.NewProc("BitBlt")
	procGetDIBits         = gdi32.NewProc("GetDIBits")
	procDeleteObject      = gdi32.NewProc("DeleteObject")
	procDeleteDC          = gdi32.NewProc("DeleteDC")
	procGetCurrentProcessId = kernel32.NewProc("GetCurrentProcessId")
	procProcessIdToSessionId = kernel32.NewProc("ProcessIdToSessionId")
)

const (
	smCXScreen = 0
	smCYScreen = 1
	srccopy    = 0x00CC0020
	captureBlt = 0x40000000
	dibRGB     = 0
	biRGB      = 0
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

func sessionID() uint32 {
	pid, _, _ := procGetCurrentProcessId.Call()
	var sid uint32
	procProcessIdToSessionId.Call(pid, uintptr(unsafe.Pointer(&sid)))
	return sid
}

// capture 抓主屏一帧，返回 RGBA 图像。无交互桌面（session 0）时报错。
func capture() (*image.RGBA, error) {
	if sessionID() == 0 {
		return nil, fmt.Errorf("当前在 session 0（无交互桌面），请用计划任务在交互会话运行")
	}
	w, _, _ := procGetSystemMetrics.Call(smCXScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYScreen)
	if w == 0 || h == 0 {
		return nil, fmt.Errorf("取不到屏幕尺寸（无交互桌面？）")
	}
	width, height := int(w), int(h)
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer procReleaseDC.Call(0, hdc)
	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	defer procDeleteDC.Call(memDC)
	bmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(width), uintptr(height))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(memDC, bmp)
	defer procSelectObject.Call(memDC, old)
	r, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(width), uintptr(height), hdc, 0, 0, srccopy|captureBlt)
	if r == 0 {
		return nil, fmt.Errorf("BitBlt 失败（桌面锁定或无交互会话？）")
	}
	bi := bitmapInfoHeader{Size: 40, Width: int32(width), Height: -int32(height), Planes: 1, BitCount: 32, Compression: biRGB}
	buf := make([]byte, width*height*4)
	r, _, _ = procGetDIBits.Call(memDC, bmp, 0, uintptr(height), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), dibRGB)
	if r == 0 {
		return nil, fmt.Errorf("GetDIBits 失败")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < width*height; i++ {
		img.Pix[i*4+0] = buf[i*4+2] // BGR -> RGB
		img.Pix[i*4+1] = buf[i*4+1]
		img.Pix[i*4+2] = buf[i*4+0]
		img.Pix[i*4+3] = 255
	}
	return img, nil
}

// signature 降采样灰度签名（64x36），用于差分门控。
func signature(img *image.RGBA) []byte {
	const sw, sh = 64, 36
	b := img.Bounds()
	sig := make([]byte, sw*sh)
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			px := b.Dx() * x / sw
			py := b.Dy() * y / sh
			i := img.PixOffset(px, py)
			sig[y*sw+x] = byte((int(img.Pix[i])*30 + int(img.Pix[i+1])*59 + int(img.Pix[i+2])*11) / 100)
		}
	}
	return sig
}

func sigDiff(a, b []byte) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 1
	}
	changed := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		if d > 12 {
			changed++
		}
	}
	return float64(changed) / float64(len(a))
}

type frameMeta struct {
	Seq   int       `json:"seq"`
	Time  time.Time `json:"time"`
	File  string    `json:"file"`
	Bytes int       `json:"bytes"`
	Diff  float64   `json:"diff"`
	Hash  string    `json:"hash"`
}

type sampler struct {
	mu       sync.Mutex
	running  bool
	stopCh   chan struct{}
	dir      string
	interval time.Duration
	quality  int
	seq      int
	frames   []frameMeta
	lastSig  []byte
	lastErr  string
	started  time.Time
	captures int
}

func (s *sampler) start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return
	}
	s.running = true
	s.stopCh = make(chan struct{})
	s.started = time.Now()
	s.lastSig = nil
	go s.loop(s.stopCh)
}

func (s *sampler) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return
	}
	s.running = false
	close(s.stopCh)
}

func (s *sampler) loop(stopCh chan struct{}) {
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-t.C:
			s.tick()
		}
	}
}

func (s *sampler) tick() {
	img, err := capture()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.captures++
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	s.lastErr = ""
	sig := signature(img)
	diff := sigDiff(sig, s.lastSig)
	if s.lastSig != nil && diff < 0.005 {
		return // 静止：零帧
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: s.quality}); err != nil {
		s.lastErr = err.Error()
		return
	}
	s.seq++
	now := time.Now()
	name := fmt.Sprintf("frame-%06d-%s.jpg", s.seq, now.Format("20060102-150405.000"))
	path := filepath.Join(s.dir, name)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		s.lastErr = err.Error()
		return
	}
	h := fnv.New64a()
	h.Write(buf.Bytes())
	s.frames = append(s.frames, frameMeta{Seq: s.seq, Time: now, File: name, Bytes: buf.Len(), Diff: diff, Hash: fmt.Sprintf("%016x", h.Sum64())})
	s.lastSig = sig
	// 只保留最近 500 帧元数据，文件由调用方清理
	if len(s.frames) > 500 {
		s.frames = s.frames[len(s.frames)-500:]
	}
}

func (s *sampler) status() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := map[string]any{
		"running": s.running, "session": sessionID(), "seq": s.seq,
		"captures": s.captures, "last_error": s.lastErr, "frames_total": s.seq,
	}
	if s.running {
		st["started"] = s.started
		st["uptime_sec"] = time.Since(s.started).Seconds()
	}
	if n := len(s.frames); n > 0 {
		st["latest"] = s.frames[n-1]
	}
	return st
}

func main() {
	dir := flag.String("dir", `D:\yanban\framestream\frames`, "帧落盘目录")
	addr := flag.String("addr", "127.0.0.1:18765", "本地 HTTP 监听（仅回环）")
	interval := flag.Int("interval", 100, "采样间隔毫秒")
	quality := flag.Int("quality", 70, "JPEG 质量")
	autostart := flag.Bool("autostart", false, "启动即采集（默认关，验收用）")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	s := &sampler{dir: *dir, interval: time.Duration(*interval) * time.Millisecond, quality: *quality}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.status()) })
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) { s.start(); writeJSON(w, s.status()) })
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) { s.stop(); writeJSON(w, s.status()) })
	mux.HandleFunc("/frames", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		frames := append([]frameMeta{}, s.frames...)
		s.mu.Unlock()
		sort.Slice(frames, func(i, j int) bool { return frames[i].Seq < frames[j].Seq })
		writeJSON(w, frames)
	})
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if len(s.frames) == 0 {
			s.mu.Unlock()
			http.Error(w, "暂无帧（先 /start 采集）", http.StatusNotFound)
			return
		}
		latest := s.frames[len(s.frames)-1]
		s.mu.Unlock()
		http.ServeFile(w, r, filepath.Join(s.dir, latest.File))
	})
	if *autostart {
		s.start()
	}
	fmt.Printf("framestream 监听 http://%s 帧目录 %s session=%d running=%v\n", *addr, *dir, sessionID(), s.running)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
