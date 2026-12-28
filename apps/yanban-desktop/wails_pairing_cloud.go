package main

// Go 重写 crates/yanban-core/src/pairing/cloud.rs（B 类：CloudBase
// HTTP 信箱中继）。JSON 动作与字段逐字对齐 Rust 版：
// relay_claim/ping/poll/ack/put、mcp_route_register/bind/revoke；
// 信箱帧 data 为标准 base64，poll 结果按 (sid, seq) 排序。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const pairingCloudDefaultRelay = "https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth"
const pairingCloudChunk = 24 * 1024
const pairingCloudPollInterval = 140 * time.Millisecond

func pairingCloudIsCloud(address string) bool {
	return strings.HasPrefix(address, "https://")
}

func pairingCloudBoxID(tag [16]byte) string {
	return hex.EncodeToString(tag[:])
}

type pairingCloudClient struct {
	http *http.Client
	// endpointOverride 供测试把 https 地址映射到本机 httptest；
	// 生产为空，地址原样使用。
	endpointOverride string
}

func newPairingCloudClient() *pairingCloudClient {
	return &pairingCloudClient{http: &http.Client{Timeout: 15 * time.Second}}
}

func (c *pairingCloudClient) call(ctx context.Context, address string, body map[string]any) (json.RawMessage, error) {
	endpoint := address
	if c.endpointOverride != "" {
		endpoint = c.endpointOverride
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("中继不可达：云端中继连接失败（%v）", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.http
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("中继不可达：云端中继连接失败（%v）", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, errors.New("中继不可达：云端中继返回格式无效")
	}
	var envelope struct {
		OK    *bool           `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return nil, errors.New("中继不可达：云端中继返回格式无效")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (envelope.OK != nil && !*envelope.OK) {
		message := "云端中继拒绝了本次请求"
		if envelope.Error != nil && envelope.Error.Message != "" {
			message = envelope.Error.Message
		} else if envelope.Message != "" {
			message = envelope.Message
		}
		return nil, fmt.Errorf("云端中继失败：%s", message)
	}
	if len(envelope.Data) == 0 {
		return json.RawMessage("null"), nil
	}
	return envelope.Data, nil
}

type pairingCloudFrame struct {
	ID   string `json:"id"`
	Data string `json:"data"`
	SID  string `json:"sid"`
	Seq  uint64 `json:"seq"`
}

func (c *pairingCloudClient) claim(ctx context.Context, address, boxHex, side string) (bool, error) {
	data, err := c.call(ctx, address, map[string]any{"action": "relay_claim", "box": boxHex, "side": side})
	if err != nil {
		return false, err
	}
	var out struct {
		PeerOnline bool `json:"peer_online"`
	}
	_ = json.Unmarshal(data, &out)
	return out.PeerOnline, nil
}

func (c *pairingCloudClient) ping(ctx context.Context, address, boxHex, side string) (bool, error) {
	data, err := c.call(ctx, address, map[string]any{"action": "relay_ping", "box": boxHex, "side": side})
	if err != nil {
		return false, err
	}
	var out struct {
		PeerOnline bool `json:"peer_online"`
	}
	_ = json.Unmarshal(data, &out)
	return out.PeerOnline, nil
}

func (c *pairingCloudClient) poll(ctx context.Context, address, boxHex, side string) ([]pairingCloudFrame, error) {
	data, err := c.call(ctx, address, map[string]any{"action": "relay_poll", "box": boxHex, "side": side})
	if err != nil {
		return nil, err
	}
	var out struct {
		Frames []pairingCloudFrame `json:"frames"`
	}
	if json.Unmarshal(data, &out) != nil {
		return nil, nil
	}
	frames := make([]pairingCloudFrame, 0, len(out.Frames))
	for _, f := range out.Frames {
		if f.ID == "" && f.Data == "" {
			continue
		}
		frames = append(frames, f)
	}
	sort.SliceStable(frames, func(i, j int) bool {
		if frames[i].SID != frames[j].SID {
			return frames[i].SID < frames[j].SID
		}
		return frames[i].Seq < frames[j].Seq
	})
	return frames, nil
}

func (c *pairingCloudClient) ack(ctx context.Context, address, boxHex string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := c.call(ctx, address, map[string]any{"action": "relay_ack", "box": boxHex, "ids": ids})
	return err
}

func (c *pairingCloudClient) put(ctx context.Context, address, boxHex, side, sid string, seq uint64, chunk []byte) error {
	_, err := c.call(ctx, address, map[string]any{
		"action": "relay_put",
		"box":    boxHex,
		"from":   side,
		"sid":    sid,
		"seq":    seq,
		"data":   base64.StdEncoding.EncodeToString(chunk),
	})
	return err
}

func (c *pairingCloudClient) routeRegister(ctx context.Context, address, routeHash, boxHex string, expires uint64, bound bool, assistant string) error {
	body := map[string]any{"action": "mcp_route_register", "route_hash": routeHash, "box": boxHex, "bound": bound}
	if bound {
		body["assistant"] = assistant
	} else {
		body["expires"] = expires
	}
	_, err := c.call(ctx, address, body)
	return err
}

func (c *pairingCloudClient) routeBind(ctx context.Context, address, routeHash, boxHex, assistant string) error {
	_, err := c.call(ctx, address, map[string]any{
		"action": "mcp_route_bind", "route_hash": routeHash, "box": boxHex, "assistant": assistant,
	})
	return err
}

func (c *pairingCloudClient) routeRevoke(ctx context.Context, address, routeHash, boxHex string) error {
	_, err := c.call(ctx, address, map[string]any{
		"action": "mcp_route_revoke", "route_hash": routeHash, "box": boxHex,
	})
	return err
}

// pairingCloudStream 把信箱轮询泵成字节流（对齐 CloudStream）：
// 写出按 24 KiB 分片 relay_put（失败重试一次、seq 递增），
// 读入按 sid 过滤 poll 帧并 ack。
type pairingCloudStream struct {
	reader  *io.PipeReader
	writer  *io.PipeWriter
	mu      sync.Mutex
	written uint64
	flushed uint64
	notify  chan struct{}
	cancel  context.CancelFunc
}

func (c *pairingCloudClient) stream(ctx context.Context, address, boxHex, side, sid string, initial []pairingCloudFrame) *pairingCloudStream {
	ctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	s := &pairingCloudStream{reader: pr, writer: pw, notify: make(chan struct{}, 1), cancel: cancel}
	// 出站泵：从 pipe 读、relay_put 写
	outR, outW := io.Pipe()
	s.writer = outW
	go func() {
		var seq uint64
		buf := make([]byte, pairingCloudChunk)
		for {
			n, err := outR.Read(buf)
			if n > 0 {
				seq++
				chunk := append([]byte{}, buf[:n]...)
				if c.put(ctx, address, boxHex, side, sid, seq, chunk) != nil {
					time.Sleep(120 * time.Millisecond)
					seq++
					if c.put(ctx, address, boxHex, side, sid, seq, chunk) != nil {
						return
					}
				}
				s.mu.Lock()
				s.flushed += uint64(n)
				s.mu.Unlock()
				select {
				case s.notify <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// 入站泵：initial 帧 + poll
	go func() {
		defer pw.Close()
		for _, frame := range initial {
			if frame.SID != sid {
				continue
			}
			if decoded, err := base64.StdEncoding.DecodeString(frame.Data); err == nil {
				if _, err := pw.Write(decoded); err != nil {
					return
				}
			}
		}
		for {
			if ctx.Err() != nil {
				return
			}
			frames, err := c.poll(ctx, address, boxHex, side)
			if err == nil {
				var ids []string
				for _, frame := range frames {
					if frame.SID != sid {
						continue
					}
					decoded, decErr := base64.StdEncoding.DecodeString(frame.Data)
					if decErr == nil {
						if _, err := pw.Write(decoded); err != nil {
							return
						}
					}
					ids = append(ids, frame.ID)
				}
				if len(ids) > 0 {
					_ = c.ack(ctx, address, boxHex, ids)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(pairingCloudPollInterval):
				}
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(300 * time.Millisecond):
				}
			}
		}
	}()
	return s
}

func (s *pairingCloudStream) Read(p []byte) (int, error) { return s.reader.Read(p) }

func (s *pairingCloudStream) Write(p []byte) (int, error) {
	n, err := s.writer.Write(p)
	if n > 0 {
		s.mu.Lock()
		s.written += uint64(n)
		s.mu.Unlock()
	}
	return n, err
}

func (s *pairingCloudStream) Close() error {
	s.cancel()
	_ = s.writer.Close()
	return s.reader.Close()
}

// flushCloud 等已写字节全部落入云信箱（对齐 flush_cloud）。
func (s *pairingCloudStream) flushCloud(limit time.Duration) error {
	s.mu.Lock()
	target := s.written
	s.mu.Unlock()
	deadline := time.Now().Add(limit)
	for {
		s.mu.Lock()
		flushed := s.flushed
		s.mu.Unlock()
		if flushed >= target {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("云端中继发送超时")
		}
		select {
		case <-s.notify:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// connect 对齐 cloud::connect：清旧帧、claim 确认对端在线、
// 开一条 Noise 通道。
func (c *pairingCloudClient) connect(ctx context.Context, address string, tag [16]byte, key [32]byte) (*pairingChannel, *pairingCloudStream, error) {
	boxHex := pairingCloudBoxID(tag)
	if frames, err := c.poll(ctx, address, boxHex, "c"); err == nil {
		ids := make([]string, 0, len(frames))
		for _, f := range frames {
			ids = append(ids, f.ID)
		}
		_ = c.ack(ctx, address, boxHex, ids)
	}
	online := false
	for attempt := 0; attempt < 10; attempt++ {
		peer, err := c.claim(ctx, address, boxHex, "c")
		if err == nil && peer {
			online = true
			break
		}
		if err != nil && strings.HasPrefix(err.Error(), "中继不可达") {
			return nil, nil, err
		}
		if attempt < 9 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(320 * time.Millisecond):
			}
		}
	}
	if !online {
		return nil, nil, errors.New("中继已连接，但对端不在线")
	}
	sidBytes := make([]byte, 8)
	if _, err := rand.Read(sidBytes); err != nil {
		return nil, nil, err
	}
	sid := hex.EncodeToString(sidBytes)
	stream := c.stream(ctx, address, boxHex, "c", sid, nil)
	channel, err := openPairingChannel(stream, key, true)
	if err != nil {
		stream.Close()
		return nil, nil, err
	}
	return channel, stream, nil
}
