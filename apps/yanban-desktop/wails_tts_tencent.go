package main

// BATCH15: 腾讯云 TTS（TextToVoice，TC3-HMAC-SHA256 签名）+ 大肥鱼本地语音统一流式接口。
// 密钥仅通过 DPAPI 加密落盘（密码学保护由 providerProtect 提供），不回显、不入日志、不入账本。
// 无真实密钥时仅能用本地 mock 上游验证协议；真实听验需主人领取免费资源包并配置密钥后验证。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	tencentTTSEndpointDefault = "https://tts.tencentcloudapi.com"
	tencentTTSService         = "tts"
	tencentTTSVersion         = "2019-08-23"
	tencentTTSTimeout         = 20 * time.Second
	tencentTTSDefaultVoice    = 101001 // 智瑜（基础音色）
	tencentTTSDefaultRegion   = "ap-guangzhou"
	tencentTTSDefaultCodec    = "mp3"
	tencentTTSDefaultLimit    = 500000 // 本地保守记账上限（字/月），不等同腾讯官方免费额度
	tencentTTSMaxLimit        = 50000000
	tencentTTSMaxTextRunes    = 2000
	tencentTTSMaxChunks       = 40
	tencentTTSMaxChunkRunes   = 80
	tencentTTSMaxResponse     = 16 << 20

	ttsStateConfigFile = "tencent-tts-config.dpapi"
	ttsStateUsageFile  = "voice-tts-usage.json"
)

type tencentTTSConfig struct {
	SecretID         string `json:"secret_id"`
	SecretKey        string `json:"secret_key"`
	Region           string `json:"region"`
	VoiceType        int    `json:"voice_type"`
	Codec            string `json:"codec"`
	SampleRate       int    `json:"sample_rate"`
	MonthlyCharLimit int    `json:"monthly_char_limit"`
	UpdatedAtMS      int64  `json:"updated_at_ms"`
}

type ttsUsageLedger struct {
	Month              string `json:"month"`
	MonthChars         int    `json:"month_chars"`
	MonthRequests      int    `json:"month_requests"`
	MonthFailures      int    `json:"month_failures"`
	TotalChars         int    `json:"total_chars"`
	TotalRequests      int    `json:"total_requests"`
	LocalMonthChars    int    `json:"local_month_chars"`
	LocalMonthRequests int    `json:"local_month_requests"`
	LocalTotalChars    int    `json:"local_total_chars"`
	LastProvider       string `json:"last_provider,omitempty"`
	LastUsedAtMS       int64  `json:"last_used_at_ms"`
	UpdatedAtMS        int64  `json:"updated_at_ms"`
}

type voiceGPUInfo struct {
	Available bool   `json:"available"`
	Name      string `json:"name,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type ttsChunk struct {
	Index          int     `json:"index"`
	Text           string  `json:"text"`
	Audio          []byte  `json:"-"`
	AudioBase64    string  `json:"audio_base64"`
	Codec          string  `json:"codec"`
	Bytes          int     `json:"bytes"`
	ElapsedMS      int64   `json:"elapsed_ms"`
	AudioMS        int64   `json:"audio_ms,omitempty"`
	RealtimeFactor float64 `json:"realtime_factor,omitempty"`
	Realtime       *bool   `json:"realtime,omitempty"`
	RequestID      string  `json:"request_id,omitempty"`
}

type ttsStreamSummary struct {
	Provider       string          `json:"provider"`
	Chunks         int             `json:"chunks"`
	Chars          int             `json:"chars"`
	Codec          string          `json:"codec"`
	AudioBase64    string          `json:"audio_base64,omitempty"`
	ElapsedMS      int64           `json:"elapsed_ms"`
	AudioMS        int64           `json:"audio_ms,omitempty"`
	RealtimeFactor float64         `json:"realtime_factor,omitempty"`
	Realtime       *bool           `json:"realtime,omitempty"`
	GPU            *voiceGPUInfo   `json:"gpu,omitempty"`
	Usage          *ttsUsageLedger `json:"usage,omitempty"`
	Note           string          `json:"note,omitempty"`
}

type ttsStatusView struct {
	TencentConfigured bool           `json:"tencent_configured"`
	SecretIDMasked    string         `json:"secret_id_masked,omitempty"`
	Region            string         `json:"region,omitempty"`
	VoiceType         int            `json:"voice_type,omitempty"`
	Codec             string         `json:"codec,omitempty"`
	SampleRate        int            `json:"sample_rate,omitempty"`
	MonthlyCharLimit  int            `json:"monthly_char_limit"`
	Usage             ttsUsageLedger `json:"usage"`
	QuotaExhausted    bool           `json:"quota_exhausted"`
	DafeiyuSpeaking   bool           `json:"dafeiyu_speaking_ready"`
	DafeiyuGPU        voiceGPUInfo   `json:"dafeiyu_gpu"`
	Providers         []string       `json:"providers"`
	Note              string         `json:"note,omitempty"`
}

func (s *voiceService) ttsClock() time.Time {
	if s.ttsNow != nil {
		return s.ttsNow()
	}
	return time.Now()
}

func (s *voiceService) ttsConfigPath() string {
	return filepath.Join(s.root, ttsStateConfigFile)
}
func (s *voiceService) ttsUsagePath() string {
	return filepath.Join(s.root, ttsStateUsageFile)
}

func (s *voiceService) loadTencentTTSConfigLocked() (tencentTTSConfig, error) {
	var cfg tencentTTSConfig
	enc, err := os.ReadFile(s.ttsConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	plain, err := providerProtect(enc, false)
	if err != nil {
		return cfg, errors.New("腾讯云 TTS 配置解密失败（DPAPI），请重新保存配置")
	}
	if json.Unmarshal(plain, &cfg) != nil {
		return cfg, errors.New("腾讯云 TTS 配置损坏，请重新保存配置")
	}
	return cfg, nil
}

func (s *voiceService) saveTencentTTSConfigLocked(cfg tencentTTSConfig) error {
	cfg.SecretID = strings.TrimSpace(cfg.SecretID)
	cfg.SecretKey = strings.TrimSpace(cfg.SecretKey)
	plain, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	enc, err := providerProtect(plain, true)
	if err != nil {
		return errors.New("腾讯云 TTS 密钥加密失败（DPAPI 不可用），配置未保存")
	}
	if err := os.MkdirAll(s.root, 0700); err != nil {
		return err
	}
	return durableAtomicWrite(s.ttsConfigPath(), enc, 0600)
}

func (s *voiceService) loadTTSUsageLocked() ttsUsageLedger {
	var u ttsUsageLedger
	raw, err := os.ReadFile(s.ttsUsagePath())
	if err == nil && len(raw) > 0 && len(raw) <= 1<<20 {
		_ = json.Unmarshal(raw, &u)
	}
	// 本地账本损坏时不崩溃：按空账本开始，但写回新账本覆盖前不伪造历史。
	key := s.ttsMonthKey()
	if u.Month != key {
		u = ttsUsageLedger{Month: key}
	}
	return u
}

func (s *voiceService) saveTTSUsageLocked(u ttsUsageLedger) error {
	u.Month = s.ttsMonthKey()
	u.UpdatedAtMS = s.ttsClock().UnixMilli()
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return durableAtomicWrite(s.ttsUsagePath(), raw, 0600)
}

func (s *voiceService) ttsMonthKey() string {
	loc := time.FixedZone("CST", 8*3600)
	return s.ttsClock().In(loc).Format("2006-01")
}

func maskTencentSecretID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 4 {
		return "****"
	}
	if len(id) <= 8 {
		return id[:2] + "****"
	}
	return id[:4] + "****" + id[len(id)-4:]
}

func (s *voiceService) detectGPU() voiceGPUInfo {
	s.gpuOnce.Do(func() {
		path, err := exec.LookPath("nvidia-smi")
		if err != nil {
			s.gpuCache = voiceGPUInfo{Available: false, Reason: "未找到 nvidia-smi，未检测到可用的 NVIDIA CUDA 显卡"}
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "--query-gpu=name", "--format=csv,noheader")
		hideConsole(cmd)
		out, err := cmd.Output()
		if err != nil {
			s.gpuCache = voiceGPUInfo{Available: false, Reason: "nvidia-smi 调用失败，按无可用显卡处理"}
			return
		}
		name := strings.TrimSpace(strings.Split(string(out), "\n")[0])
		if name == "" {
			s.gpuCache = voiceGPUInfo{Available: false, Reason: "nvidia-smi 未返回显卡型号"}
			return
		}
		s.gpuCache = voiceGPUInfo{Available: true, Name: name}
	})
	return s.gpuCache
}

func (s *voiceService) TTSStatus() ttsStatusView {
	s.ttsMu.Lock()
	defer s.ttsMu.Unlock()
	cfg, cfgErr := s.loadTencentTTSConfigLocked()
	usage := s.loadTTSUsageLocked()
	st := ttsStatusView{
		TencentConfigured: cfgErr == nil && cfg.SecretID != "" && cfg.SecretKey != "",
		SecretIDMasked:    maskTencentSecretID(cfg.SecretID),
		Region:            cfg.Region,
		VoiceType:         cfg.VoiceType,
		Codec:             cfg.Codec,
		SampleRate:        cfg.SampleRate,
		MonthlyCharLimit:  cfg.MonthlyCharLimit,
		Usage:             usage,
		Providers:         []string{"tencent", "dafeiyu"},
	}
	if st.MonthlyCharLimit <= 0 {
		st.MonthlyCharLimit = tencentTTSDefaultLimit
	}
	st.QuotaExhausted = usage.MonthChars >= st.MonthlyCharLimit
	st.DafeiyuSpeaking = s.Status().Speaking.Ready
	st.DafeiyuGPU = s.detectGPU()
	if cfgErr != nil {
		st.TencentConfigured = false
		st.Note = cfgErr.Error()
	}
	return st
}

// ConfigureTencentTTS 保存/更新腾讯云 TTS 配置；密钥 DPAPI 加密落盘，绝不回显。
func (s *voiceService) ConfigureTencentTTS(secretID, secretKey, region string, voiceType, sampleRate, monthlyLimit int, codec string, clear bool) (ttsStatusView, error) {
	s.ttsMu.Lock()
	defer s.ttsMu.Unlock()
	if clear {
		if err := os.Remove(s.ttsConfigPath()); err != nil && !os.IsNotExist(err) {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_save_failed", NextAction: "retry", NextStep: "无法清除腾讯云 TTS 配置，请检查目录权限后重试", Err: err}
		}
		return s.ttsStatusLockedView(), nil
	}
	cfg, err := s.loadTencentTTSConfigLocked()
	if err != nil {
		cfg = tencentTTSConfig{}
	}
	secretID = strings.TrimSpace(secretID)
	secretKey = strings.TrimSpace(secretKey)
	if secretID != "" || secretKey != "" {
		if secretID == "" || secretKey == "" {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "secret_id 与 secret_key 必须同时提供"}
		}
		if len(secretID) < 8 || len(secretID) > 128 || len(secretKey) < 8 || len(secretKey) > 128 || strings.ContainsAny(secretID+secretKey, "\r\n\t ") {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "secret_id/secret_key 格式不正确（8–128 位且不含空白）"}
		}
		cfg.SecretID, cfg.SecretKey = secretID, secretKey
	}
	if cfg.SecretID == "" || cfg.SecretKey == "" {
		return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "首次配置必须同时提供 secret_id 与 secret_key（腾讯云访问管理 API 密钥）"}
	}
	if strings.TrimSpace(region) != "" {
		region = strings.TrimSpace(region)
		if len(region) > 40 || strings.ContainsAny(region, "\r\n\t ") {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "region 格式不正确"}
		}
		cfg.Region = region
	}
	if cfg.Region == "" {
		cfg.Region = tencentTTSDefaultRegion
	}
	if voiceType > 0 {
		if voiceType < 100000 || voiceType > 9999999 {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "voice_type 不合法"}
		}
		cfg.VoiceType = voiceType
	}
	if cfg.VoiceType == 0 {
		cfg.VoiceType = tencentTTSDefaultVoice
	}
	if sampleRate > 0 {
		if sampleRate != 8000 && sampleRate != 16000 && sampleRate != 24000 {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "sample_rate 仅支持 8000/16000/24000"}
		}
		cfg.SampleRate = sampleRate
	}
	if cfg.SampleRate == 0 {
		cfg.SampleRate = 16000
	}
	codec = strings.ToLower(strings.TrimSpace(codec))
	if codec != "" {
		switch codec {
		case "mp3", "wav", "pcm":
			cfg.Codec = codec
		default:
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "codec 仅支持 mp3/wav/pcm"}
		}
	}
	if cfg.Codec == "" {
		cfg.Codec = tencentTTSDefaultCodec
	}
	if monthlyLimit != 0 {
		if monthlyLimit < 0 || monthlyLimit > tencentTTSMaxLimit {
			return ttsStatusView{}, &voiceStateError{Code: "tts_config_invalid", NextAction: "configure_tts", NextStep: "monthly_char_limit 须在 1–50000000 之间"}
		}
		cfg.MonthlyCharLimit = monthlyLimit
	}
	if cfg.MonthlyCharLimit <= 0 {
		cfg.MonthlyCharLimit = tencentTTSDefaultLimit
	}
	cfg.UpdatedAtMS = s.ttsClock().UnixMilli()
	if err := s.saveTencentTTSConfigLocked(cfg); err != nil {
		return ttsStatusView{}, &voiceStateError{Code: "tts_config_save_failed", NextAction: "retry", NextStep: "腾讯云 TTS 配置保存失败：" + limitRunes(err.Error(), 200), Err: err}
	}
	return s.ttsStatusLockedView(), nil
}

func (s *voiceService) ttsStatusLockedView() ttsStatusView {
	cfg, cfgErr := s.loadTencentTTSConfigLocked()
	usage := s.loadTTSUsageLocked()
	st := ttsStatusView{
		TencentConfigured: cfgErr == nil && cfg.SecretID != "" && cfg.SecretKey != "",
		SecretIDMasked:    maskTencentSecretID(cfg.SecretID),
		Region:            cfg.Region, VoiceType: cfg.VoiceType, Codec: cfg.Codec, SampleRate: cfg.SampleRate,
		MonthlyCharLimit: cfg.MonthlyCharLimit, Usage: usage, Providers: []string{"tencent", "dafeiyu"},
	}
	if st.MonthlyCharLimit <= 0 {
		st.MonthlyCharLimit = tencentTTSDefaultLimit
	}
	st.QuotaExhausted = usage.MonthChars >= st.MonthlyCharLimit
	st.DafeiyuSpeaking = s.Status().Speaking.Ready
	if cfgErr != nil {
		st.Note = cfgErr.Error()
	}
	return st
}

// splitTTSSentences 按中英文句末标点/换行分句，过长句在逗号顿号或硬上限处再切，保持原文顺序与标点。
func splitTTSSentences(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = tencentTTSMaxChunkRunes
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var out []string
	var cur []rune
	flush := func() {
		s := strings.TrimSpace(string(cur))
		if s != "" {
			out = append(out, s)
		}
		cur = cur[:0]
	}
	strong := func(r rune) bool {
		switch r {
		case '。', '！', '？', '!', '?', '；', ';', '…', '\n':
			return true
		}
		return false
	}
	soft := func(r rune) bool {
		switch r {
		case '，', ',', '、', '：', ':':
			return true
		}
		return false
	}
	for _, r := range text {
		if r == '\n' {
			flush()
			continue
		}
		cur = append(cur, r)
		if strong(r) {
			flush()
			continue
		}
		if len(cur) >= maxRunes {
			if soft(r) {
				flush()
				continue
			}
			// 超长句：回退到最近软标点，没有则硬切。
			cut := -1
			for i := len(cur) - 1; i >= maxRunes/2; i-- {
				if soft(cur[i]) {
					cut = i
					break
				}
			}
			if cut > 0 {
				head := strings.TrimSpace(string(cur[:cut+1]))
				tail := append([]rune{}, cur[cut+1:]...)
				cur = cur[:0]
				if head != "" {
					out = append(out, head)
				}
				cur = append(cur, tail...)
			} else {
				flush()
			}
		}
	}
	flush()
	// 纯标点/空白分句：不能丢字，并入上一句（如硬切后紧跟的句号）；首段纯标点丢弃。
	final := out[:0]
	for _, s := range out {
		has := false
		for _, r := range s {
			if !unicode.IsSpace(r) && !unicode.IsPunct(r) {
				has = true
				break
			}
		}
		if has {
			final = append(final, s)
		} else if len(final) > 0 {
			final[len(final)-1] += s
		}
	}
	return final
}

func tencentHMACSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func sha256HexString(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// tencentTC3Authorization 生成腾讯云 API 3.0 TC3-HMAC-SHA256 Authorization 头。
func tencentTC3Authorization(secretID, secretKey, service, host, contentType, payload string, timestamp int64) string {
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\n"
	signedHeaders := "content-type;host"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256HexString(payload)
	credentialScope := date + "/" + service + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + fmt.Sprintf("%d", timestamp) + "\n" + credentialScope + "\n" + sha256HexString(canonicalRequest)
	secretDate := tencentHMACSHA256([]byte("TC3"+secretKey), date)
	secretService := tencentHMACSHA256(secretDate, service)
	secretSigning := tencentHMACSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(tencentHMACSHA256(secretSigning, stringToSign))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + credentialScope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

func (s *voiceService) tencentHTTPClient() *http.Client {
	if s.ttsHTTPClient != nil {
		return s.ttsHTTPClient
	}
	return &http.Client{Timeout: tencentTTSTimeout + 5*time.Second}
}

func (s *voiceService) tencentEndpoint() string {
	if v := strings.TrimSpace(s.ttsEndpoint); v != "" {
		return v
	}
	return tencentTTSEndpointDefault
}

func (s *voiceService) synthesizeTencentChunk(ctx context.Context, cfg tencentTTSConfig, text string, seq int) ([]byte, string, error) {
	endpoint := s.tencentEndpoint()
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, "", &voiceStateError{Code: "tts_endpoint_invalid", NextAction: "retry", NextStep: "腾讯云 TTS 接口地址无效"}
	}
	payloadObj := map[string]any{
		"Text": text, "SessionId": fmt.Sprintf("yanban-%d-%d", s.ttsClock().UnixMilli(), seq),
		"VoiceType": cfg.VoiceType, "Codec": cfg.Codec, "SampleRate": cfg.SampleRate,
		"Speed": 0, "Volume": 0, "PrimaryLanguage": 1, "ModelType": 1,
	}
	raw, err := json.Marshal(payloadObj)
	if err != nil {
		return nil, "", err
	}
	reqCtx, cancel := context.WithTimeout(ctx, tencentTTSTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "POST", endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	ct := "application/json; charset=utf-8"
	ts := s.ttsClock().Unix()
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Host", u.Host)
	req.Host = u.Host
	req.Header.Set("X-TC-Action", "TextToVoice")
	req.Header.Set("X-TC-Version", tencentTTSVersion)
	req.Header.Set("X-TC-Timestamp", fmt.Sprintf("%d", ts))
	if cfg.Region != "" {
		req.Header.Set("X-TC-Region", cfg.Region)
	}
	req.Header.Set("Authorization", tencentTC3Authorization(cfg.SecretID, cfg.SecretKey, tencentTTSService, u.Host, ct, string(raw), ts))
	resp, err := s.tencentHTTPClient().Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return nil, "", &voiceStateError{Code: "tts_canceled", NextAction: "retry", NextStep: "语音合成已取消，未继续请求", Err: err}
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || os.IsTimeout(err) {
			return nil, "", &voiceStateError{Code: "tts_timeout", NextAction: "retry", NextStep: "腾讯云 TTS 请求超时，请检查网络后重试", Err: err}
		}
		return nil, "", &voiceStateError{Code: "tts_network_error", NextAction: "retry", NextStep: "无法连接腾讯云 TTS 服务，请检查网络后重试", Err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, tencentTTSMaxResponse+1))
	if err != nil {
		return nil, "", &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "读取腾讯云 TTS 响应失败，请重试", Err: err}
	}
	if len(body) > tencentTTSMaxResponse {
		return nil, "", &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "腾讯云 TTS 响应超过大小上限，已拒绝", Err: errors.New("response too large")}
	}
	if resp.StatusCode != 200 {
		return nil, "", &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "腾讯云 TTS 返回 HTTP " + fmt.Sprintf("%d", resp.StatusCode) + "，请稍后重试", Err: errors.New("upstream http status")}
	}
	var env struct {
		Response struct {
			Audio     string `json:"Audio"`
			RequestId string `json:"RequestId"`
			Error     *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, "", &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "腾讯云 TTS 响应格式无法解析", Err: err}
	}
	if env.Response.Error != nil {
		code := strings.TrimSpace(env.Response.Error.Code)
		msg := limitRunes(strings.TrimSpace(env.Response.Error.Message), 160)
		return nil, env.Response.RequestId, &voiceStateError{Code: "tts_upstream_error", NextAction: "check_tts_config", NextStep: "腾讯云 TTS 返回错误 " + code + "：" + msg + "（请检查密钥权限/音色/配额）", Err: errors.New("upstream tts error " + code)}
	}
	if strings.TrimSpace(env.Response.Audio) == "" {
		return nil, env.Response.RequestId, &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "腾讯云 TTS 未返回音频数据", Err: errors.New("empty audio")}
	}
	audio, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.Response.Audio))
	if err != nil || len(audio) == 0 {
		return nil, env.Response.RequestId, &voiceStateError{Code: "tts_upstream_error", NextAction: "retry", NextStep: "腾讯云 TTS 返回的音频无法解码", Err: errors.New("bad audio base64")}
	}
	return audio, env.Response.RequestId, nil
}

func (s *voiceService) checkTTSChatInput(text string) ([]string, error) {
	if !utf8.ValidString(text) {
		return nil, &voiceStateError{Code: "tts_text_invalid", NextAction: "edit_text", NextStep: "文本不是有效的 UTF-8，无法合成语音"}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, &voiceStateError{Code: "tts_text_invalid", NextAction: "edit_text", NextStep: "请输入要朗读或通话播报的文本"}
	}
	if utf8.RuneCountInString(text) > tencentTTSMaxTextRunes {
		return nil, &voiceStateError{Code: "tts_text_too_long", NextAction: "shorten_text", NextStep: fmt.Sprintf("文本超过 %d 字上限，请分句/分段发送", tencentTTSMaxTextRunes)}
	}
	sentences := splitTTSSentences(text, tencentTTSMaxChunkRunes)
	if len(sentences) == 0 {
		return nil, &voiceStateError{Code: "tts_text_invalid", NextAction: "edit_text", NextStep: "没有可合成的有效文本"}
	}
	if len(sentences) > tencentTTSMaxChunks {
		return nil, &voiceStateError{Code: "tts_text_too_long", NextAction: "shorten_text", NextStep: fmt.Sprintf("分句超过 %d 段上限，请缩短文本", tencentTTSMaxChunks)}
	}
	return sentences, nil
}

// StreamSpeech 统一腾讯云 TTS 与大肥鱼本地语音的分句流式合成接口（通话与朗读共用）。
func (s *voiceService) StreamSpeech(ctx context.Context, provider, text string, onChunk func(ttsChunk) error) (ttsStreamSummary, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		provider = "tencent"
	}
	sentences, err := s.checkTTSChatInput(text)
	if err != nil {
		return ttsStreamSummary{}, err
	}
	switch provider {
	case "tencent":
		return s.streamTencentSpeech(ctx, sentences, onChunk)
	case "dafeiyu":
		return s.streamDafeiyuSpeech(ctx, sentences, onChunk)
	default:
		return ttsStreamSummary{}, &voiceStateError{Code: "tts_provider_invalid", NextAction: "choose_provider", NextStep: "provider 仅支持 tencent 或 dafeiyu"}
	}
}

func (s *voiceService) recordTTSUsage(provider string, chars int, ok bool) ttsUsageLedger {
	s.ttsMu.Lock()
	defer s.ttsMu.Unlock()
	u := s.loadTTSUsageLocked()
	nowMS := s.ttsClock().UnixMilli()
	if provider == "tencent" {
		if ok {
			u.MonthChars += chars
			u.MonthRequests++
			u.TotalChars += chars
			u.TotalRequests++
		} else {
			u.MonthFailures++
		}
	} else {
		if ok {
			u.LocalMonthChars += chars
			u.LocalMonthRequests++
			u.LocalTotalChars += chars
		}
	}
	u.LastProvider = provider
	u.LastUsedAtMS = nowMS
	_ = s.saveTTSUsageLocked(u)
	return u
}

func (s *voiceService) streamTencentSpeech(ctx context.Context, sentences []string, onChunk func(ttsChunk) error) (ttsStreamSummary, error) {
	s.ttsMu.Lock()
	cfg, cfgErr := s.loadTencentTTSConfigLocked()
	usage := s.loadTTSUsageLocked()
	limit := cfg.MonthlyCharLimit
	if limit <= 0 {
		limit = tencentTTSDefaultLimit
	}
	s.ttsMu.Unlock()
	if cfgErr != nil || cfg.SecretID == "" || cfg.SecretKey == "" {
		return ttsStreamSummary{}, &voiceStateError{Code: "tts_not_configured", NextAction: "configure_tts", NextStep: "未配置腾讯云 TTS 密钥，未调用任何上游；请先在语音设置填写 SecretId/SecretKey，或改用大肥鱼本地语音包"}
	}
	totalChars := 0
	for _, x := range sentences {
		totalChars += utf8.RuneCountInString(x)
	}
	if usage.MonthChars+totalChars > limit {
		return ttsStreamSummary{}, &voiceStateError{Code: "tts_quota_exhausted", NextAction: "adjust_limit_or_wait", NextStep: fmt.Sprintf("本月本地记账额度不足：已用 %d / %d 字，本次需 %d 字，未调用腾讯云（不会静默扣费）；请等待下月重置或调整月度额度", usage.MonthChars, limit, totalChars)}
	}
	summary := ttsStreamSummary{Provider: "tencent", Codec: cfg.Codec, Chars: totalChars}
	start := s.ttsClock()
	var combined bytes.Buffer
	for i, sentence := range sentences {
		if ctx.Err() != nil {
			return summary, &voiceStateError{Code: "tts_canceled", NextAction: "retry", NextStep: "语音合成已取消", Err: ctx.Err()}
		}
		t0 := s.ttsClock()
		audio, reqID, err := s.synthesizeTencentChunk(ctx, cfg, sentence, i)
		elapsed := s.ttsClock().Sub(t0).Milliseconds()
		if err != nil {
			_ = s.recordTTSUsage("tencent", 0, false)
			return summary, err
		}
		chars := utf8.RuneCountInString(sentence)
		u := s.recordTTSUsage("tencent", chars, true)
		summary.Usage = &u
		combined.Write(audio)
		summary.Chunks++
		summary.AudioMS += approxCodecDurationMS(audio, cfg.Codec, cfg.SampleRate)
		chunk := ttsChunk{
			Index: i, Text: sentence, Audio: audio, AudioBase64: base64.StdEncoding.EncodeToString(audio),
			Codec: cfg.Codec, Bytes: len(audio), ElapsedMS: elapsed, RequestID: reqID,
		}
		if onChunk != nil {
			if err := onChunk(chunk); err != nil {
				return summary, &voiceStateError{Code: "tts_stream_aborted", NextAction: "retry", NextStep: "流式输出中断（客户端可能已断开）", Err: err}
			}
		}
	}
	summary.ElapsedMS = s.ttsClock().Sub(start).Milliseconds()
	summary.AudioBase64 = base64.StdEncoding.EncodeToString(combined.Bytes())
	if cfg.Codec == "mp3" {
		summary.Note = "腾讯云 mp3 音频时长未返回，speed 仅记录实测请求耗时，不据此宣称实时倍率"
	}
	return summary, nil
}

// approxCodecDurationMS 仅对 wav（可解析头部）给出真实时长；mp3/pcm 不编造时长。
func approxCodecDurationMS(audio []byte, codec string, sampleRate int) int64 {
	if codec != "wav" || len(audio) < 44 {
		return 0
	}
	// 标准 PCM WAV 头部：byteRate @28, data size @40（仅用于粗略估算，绝不用于计费）。
	byteRate := int64(audio[28]) | int64(audio[29])<<8 | int64(audio[30])<<16 | int64(audio[31])<<24
	dataSize := int64(audio[40]) | int64(audio[41])<<8 | int64(audio[42])<<16 | int64(audio[43])<<24
	if byteRate > 0 && dataSize > 0 && dataSize <= int64(len(audio)) {
		return dataSize * 1000 / byteRate
	}
	return 0
}

func (s *voiceService) streamDafeiyuSpeech(ctx context.Context, sentences []string, onChunk func(ttsChunk) error) (ttsStreamSummary, error) {
	st := s.Status()
	if !st.Speaking.Ready {
		base := fmt.Errorf("%w (speaking): missing %s", errVoiceNotReady, strings.Join(st.Speaking.Missing, "; "))
		return ttsStreamSummary{}, voiceErrorFromPack("speaking", st.Packs["speaking"], base)
	}
	gpu := s.detectGPU()
	summary := ttsStreamSummary{Provider: "dafeiyu", Codec: "wav", GPU: &gpu}
	for _, sentence := range sentences {
		summary.Chars += utf8.RuneCountInString(sentence)
	}
	tmpDir, err := os.MkdirTemp("", "yanban-dafeiyu-tts-")
	if err != nil {
		return summary, &voiceStateError{Code: "tts_temp_failed", NextAction: "retry", NextStep: "无法创建语音临时目录：" + limitRunes(err.Error(), 120), Err: err}
	}
	defer os.RemoveAll(tmpDir)
	start := s.ttsClock()
	var combined bytes.Buffer
	allAudioMS := int64(0)
	for i, sentence := range sentences {
		if ctx.Err() != nil {
			return summary, &voiceStateError{Code: "tts_canceled", NextAction: "retry", NextStep: "语音合成已取消", Err: ctx.Err()}
		}
		outPath := filepath.Join(tmpDir, fmt.Sprintf("chunk-%03d.wav", i))
		t0 := s.ttsClock()
		if err := s.Speak(ctx, sentence, outPath); err != nil {
			return summary, err
		}
		elapsed := s.ttsClock().Sub(t0).Milliseconds()
		audio, rerr := os.ReadFile(outPath)
		if rerr != nil || len(audio) == 0 {
			return summary, &voiceStateError{Code: "tts_output_invalid", NextAction: "retry", NextStep: "本地语音推理未产出有效音频，请检查语音运行时日志", Err: rerr}
		}
		info, perr := parseWAVHeader(outPath)
		var audioMS int64
		realtimeFactor := 0.0
		var realtime *bool
		if perr == nil && info != nil && info.DurationS > 0 {
			audioMS = int64(info.DurationS * 1000)
			realtimeFactor = float64(elapsed) / float64(audioMS)
			rt := realtimeFactor <= 1.0
			realtime = &rt
		}
		allAudioMS += audioMS
		summary.Chunks++
		summary.AudioMS = allAudioMS
		u := s.recordTTSUsage("dafeiyu", utf8.RuneCountInString(sentence), true)
		summary.Usage = &u
		chunk := ttsChunk{
			Index: i, Text: sentence, Audio: audio, AudioBase64: base64.StdEncoding.EncodeToString(audio),
			Codec: "wav", Bytes: len(audio), ElapsedMS: elapsed, AudioMS: audioMS,
			RealtimeFactor: realtimeFactor, Realtime: realtime,
		}
		if onChunk != nil {
			if err := onChunk(chunk); err != nil {
				return summary, &voiceStateError{Code: "tts_stream_aborted", NextAction: "retry", NextStep: "流式输出中断（客户端可能已断开）", Err: err}
			}
		}
		if summary.Chunks == 1 {
			summary.AudioBase64 = chunk.AudioBase64
		} else {
			// 多句本地 WAV 不伪造合并音频，前端按 chunks 顺序播放。
			summary.AudioBase64 = ""
		}
	}
	summary.ElapsedMS = s.ttsClock().Sub(start).Milliseconds()
	summary.AudioMS = allAudioMS
	if allAudioMS > 0 {
		summary.RealtimeFactor = float64(summary.ElapsedMS) / float64(allAudioMS)
		rt := summary.RealtimeFactor <= 1.0
		summary.Realtime = &rt
	}
	if summary.Chunks > 1 {
		summary.Note = "大肥鱼本地多句音频按 chunks 顺序播放，不返回合并音频；realtime_factor 为实测耗时/音频时长"
	}
	_ = combined
	return summary, nil
}

func ttsErrorEnvelope(err error) map[string]any {
	out := map[string]any{"ok": false, "error": err.Error()}
	var ve *voiceStateError
	if errors.As(err, &ve) {
		out["error_code"] = ve.Code
		out["next_action"] = ve.NextAction
		out["next_step"] = ve.NextStep
		out["message"] = ve.Error()
		if ve.NextStep != "" {
			out["error"] = ve.NextStep
		}
	} else {
		out["error_code"] = "tts_failed"
		out["next_action"] = "retry"
		out["next_step"] = "语音合成失败，请稍后重试"
		out["message"] = err.Error()
	}
	return out
}
