package main

// 浏览器文本后端（Bing 搜索 + 页面正文提取，纯标准库 DOM、无截图）：
//   - browser_search：向 Bing 搜索页发真实 HTTPS 请求，解析 <li class="b_algo">
//     的标题/链接/摘要；不走截图/DOM 渲染，不伪造结果。
//   - browser_read_page：抓取 http/https 页面 HTML，用标准库手写 HTML DOM 抽取
//     title/meta description/正文文本，限长并复用 Redact 脱敏敏感信息；不返回截图。
//   - 编码：支持 UTF-8 / GBK / GB18030（golang.org/x/text/encoding/simplifiedchinese，
//     BSD-3-Clause）；charset 优先级 HTTP 头 > <meta charset> > 内容嗅探；转码后含
//     U+FFFD 替换符则拒绝返回，不把乱码冒充成功。
//   - SSRF：拒绝云元数据/link-local、内网私有地址、组播/未指定地址；逐跳校验重定向
//     Location 且最多 5 跳；本机回环仅在 YANBAN_BROWSER_ALLOW_LOCAL=1 时允许；
//     输入 URL 的 userinfo 继续剥离。
// 局限：HTML 解析为轻量容错 DOM（非完整 WHATWG 解析器）；不支持 JS 渲染页面、
// Big5/Shift_JIS/UTF-16 等编码与 PDF/图片；Bing 页面结构变化或验证码拦截时如实报错或返回空结果提示。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const (
	browserMaxHTMLBytes      = 2 << 20
	browserDefaultMaxChars   = 4000
	browserMaxCharsLimit     = 20000
	browserDefaultSearchHits = 8
	browserMaxSearchHits     = 20
)

type browserBackend struct {
	client  *http.Client
	bingURL string
	timeout time.Duration
	// BATCH11: 状态目录（调用账本落盘用；由 ecosystemService 注入，直接 newBrowserBackend 可为空）。
	stateDir string
	// BATCH12: 幂等 GET 有界重试（默认最多 3 次尝试、120ms 起始退避；测试可缩短）。
	retryMaxAttempts int
	retryBackoff     time.Duration
	// BATCH7: DNS 解析-校验-拨号一致性测试接缝；生产默认走 net.DefaultResolver /
	// net.Dialer，自定义 DialContext 会在每次拨号前重新解析并校验全部 A/AAAA。
	resolver func(ctx context.Context, host string) ([]net.IPAddr, error)
	dialer   func(ctx context.Context, network, addr string) (net.Conn, error)
}

func browserRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func browserRetryableTransportErr(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	msg := err.Error()
	// 安全策略拒绝、URL 非法、构造请求失败均不是可重试网络错误。
	if strings.Contains(msg, "SSRF") || strings.Contains(msg, "重定向") || strings.Contains(msg, "禁止访问") ||
		strings.Contains(msg, "不合法") || strings.Contains(msg, "不允许") {
		return false
	}
	return true
}

// doBrowserGET 对幂等 GET 做有界重试：仅网络传输错误或 429/5xx（500/502/503/504）重试，
// 4xx 业务错误与安全策略拒绝不重试；返回实际发出的 HTTP 尝试次数，供调用账本如实记录 attempts/retries。
func (b *browserBackend) doBrowserGET(ctx context.Context, client *http.Client, target string, headers map[string]string) (*http.Response, int, error) {
	maxAttempts := b.retryMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	if maxAttempts > 5 {
		maxAttempts = 5
	}
	backoff := b.retryBackoff
	if backoff <= 0 {
		backoff = 120 * time.Millisecond
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, attempt, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, doErr := client.Do(req)
		if doErr == nil && !browserRetryableStatus(resp.StatusCode) {
			return resp, attempt, nil
		}
		if doErr != nil && !browserRetryableTransportErr(ctx, doErr) {
			return nil, attempt, doErr
		}
		lastErr = doErr
		if attempt == maxAttempts {
			if doErr == nil {
				return resp, attempt, nil
			}
			return nil, attempt, doErr
		}
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
		}
		timer := time.NewTimer(backoff * time.Duration(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, attempt, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, maxAttempts, lastErr
}

func (b *browserBackend) recordBrowserLedger(tool string, started time.Time, callErr error, attempts int) {
	if b == nil || b.stateDir == "" {
		return
	}
	if attempts < 0 {
		attempts = 0
	}
	upstream := attempts > 0
	code := ""
	if callErr != nil {
		var br *browserBadRequestError
		if errors.As(callErr, &br) {
			code = "invalid_args"
		} else {
			_, code = browserHTTPFailureInfo(callErr)
			if strings.Contains(callErr.Error(), "安全策略拒绝") || strings.Contains(callErr.Error(), "不能为空") || strings.Contains(callErr.Error(), "不合法") {
				// 预检拒绝发生在发出网络请求之前；若已尝试过上游（attempts>0）仍保留真实次数。
				if attempts == 0 {
					upstream = false
				}
			}
		}
	}
	status, final := "success", "success"
	success := callErr == nil
	if callErr != nil {
		status, final = "failed", "failed"
	}
	errMsg := ""
	if callErr != nil {
		errMsg = callErr.Error()
	}
	callLedgerRecord(b.stateDir, "browser", "bing", "", tool, "", status, final, code, errMsg,
		started, time.Now(), success, upstream, attempts)
}

func defaultBingURL() string {
	if v := strings.TrimSpace(os.Getenv("YANBAN_BING_URL")); v != "" {
		return v
	}
	return "https://www.bing.com/search"
}

func newBrowserBackend() *browserBackend {
	return &browserBackend{
		client:  &http.Client{Timeout: 15 * time.Second},
		bingURL: defaultBingURL(),
		timeout: 15 * time.Second,
	}
}

func (s *ecosystemService) browserService() *browserBackend {
	if s.browser != nil {
		if s.browser.stateDir == "" {
			s.browser.stateDir = filepath.Dir(s.path)
		}
		return s.browser
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.browser == nil {
		s.browser = newBrowserBackend()
	}
	return s.browser
}

func (b *browserBackend) httpClient() *http.Client {
	if b.client != nil {
		return b.client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (b *browserBackend) searchURLValue() string {
	if v := strings.TrimSpace(b.bingURL); v != "" {
		return v
	}
	return defaultBingURL()
}

func (b *browserBackend) requestContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := b.timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

type browserBadRequestError struct{ msg string }

func (e *browserBadRequestError) Error() string { return e.msg }

func browserBadRequest(msg string) error { return &browserBadRequestError{msg: msg} }

// ---------------- 轻量 HTML DOM（标准库手写，无第三方依赖） ----------------

type browserHTMLNode struct {
	tag      string // 小写标签名；#document 根，#text 文本节点
	attrs    map[string]string
	text     string
	children []*browserHTMLNode
}

func (n *browserHTMLNode) attr(name string) string {
	if n == nil || n.attrs == nil {
		return ""
	}
	return n.attrs[strings.ToLower(name)]
}

func (n *browserHTMLNode) hasAttr(name string) bool {
	if n == nil || n.attrs == nil {
		_, ok := n.attrs[strings.ToLower(name)]
		return ok
	}
	return false
}

func (n *browserHTMLNode) hasClass(class string) bool {
	for _, f := range strings.Fields(n.attr("class")) {
		if strings.EqualFold(f, class) {
			return true
		}
	}
	return false
}

func browserVoidTag(tag string) bool {
	switch tag {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	}
	return false
}

func browserRawSkipTag(tag string) bool {
	switch tag {
	case "script", "style", "noscript", "template":
		return true
	}
	return false
}

func browserIsBlockTag(tag string) bool {
	switch tag {
	case "p", "div", "br", "li", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6",
		"section", "article", "header", "footer", "nav", "aside", "main", "table",
		"thead", "tbody", "tr", "td", "th", "pre", "blockquote", "hr", "figure",
		"figcaption", "form", "fieldset", "dl", "dt", "dd":
		return true
	}
	return false
}

func browserParseTagInside(inside string) (string, map[string]string) {
	i := 0
	for i < len(inside) && (inside[i] == ' ' || inside[i] == '\t' || inside[i] == '\n' || inside[i] == '\r' || inside[i] == '/') {
		i++
	}
	start := i
	for i < len(inside) && inside[i] != ' ' && inside[i] != '\t' && inside[i] != '\n' && inside[i] != '\r' && inside[i] != '/' && inside[i] != '>' {
		i++
	}
	if start == i {
		return "", nil
	}
	tag := strings.ToLower(inside[start:i])
	attrs := map[string]string{}
	for i < len(inside) {
		for i < len(inside) && (inside[i] == ' ' || inside[i] == '\t' || inside[i] == '\n' || inside[i] == '\r' || inside[i] == '/') {
			i++
		}
		if i >= len(inside) {
			break
		}
		ns := i
		for i < len(inside) && inside[i] != '=' && inside[i] != ' ' && inside[i] != '\t' && inside[i] != '\n' && inside[i] != '\r' && inside[i] != '/' && inside[i] != '>' {
			i++
		}
		if ns == i {
			i++
			continue
		}
		name := strings.ToLower(inside[ns:i])
		for i < len(inside) && (inside[i] == ' ' || inside[i] == '\t' || inside[i] == '\n' || inside[i] == '\r') {
			i++
		}
		val := ""
		if i < len(inside) && inside[i] == '=' {
			i++
			for i < len(inside) && (inside[i] == ' ' || inside[i] == '\t' || inside[i] == '\n' || inside[i] == '\r') {
				i++
			}
			if i < len(inside) && (inside[i] == '"' || inside[i] == '\'') {
				q := inside[i]
				i++
				vs := i
				for i < len(inside) && inside[i] != q {
					i++
				}
				val = inside[vs:i]
				if i < len(inside) {
					i++
				}
			} else {
				vs := i
				for i < len(inside) && inside[i] != ' ' && inside[i] != '\t' && inside[i] != '\n' && inside[i] != '\r' && inside[i] != '>' {
					i++
				}
				val = inside[vs:i]
			}
		}
		attrs[name] = html.UnescapeString(val)
	}
	return tag, attrs
}

// parseBrowserHTML 容错解析 HTML 为轻量 DOM；跳过 script/style/noscript/template 内容；
// 限制节点数/嵌套深度，异常 HTML 不 panic。
func parseBrowserHTML(raw []byte) *browserHTMLNode {
	s := string(raw)
	root := &browserHTMLNode{tag: "#document", attrs: map[string]string{}}
	stack := []*browserHTMLNode{root}
	nodeCount := 0
	const maxNodes = 120000
	const maxDepth = 220
	addChild := func(parent *browserHTMLNode, n *browserHTMLNode) {
		if parent == nil || nodeCount >= maxNodes {
			return
		}
		nodeCount++
		parent.children = append(parent.children, n)
	}
	appendText := func(t string) {
		if t == "" || nodeCount >= maxNodes {
			return
		}
		parent := stack[len(stack)-1]
		if parent.tag == "#text" || len(parent.children) == 0 || parent.children[len(parent.children)-1].tag != "#text" {
			addChild(parent, &browserHTMLNode{tag: "#text", text: html.UnescapeString(t)})
			return
		}
		parent.children[len(parent.children)-1].text += html.UnescapeString(t)
	}
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			appendText(s[i:])
			break
		}
		lt += i
		if lt > i {
			appendText(s[i:lt])
		}
		rest := s[lt:]
		if strings.HasPrefix(rest, "<!--") {
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				break
			}
			i = lt + 4 + end + 3
			continue
		}
		if strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?") {
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				break
			}
			i = lt + end + 1
			continue
		}
		// 找到标签结束 >（忽略引号内的 >）
		j := lt + 1
		var quote byte
		for j < len(s) {
			c := s[j]
			if quote != 0 {
				if c == quote {
					quote = 0
				}
			} else if c == '"' || c == '\'' {
				quote = c
			} else if c == '>' {
				break
			}
			j++
		}
		if j >= len(s) {
			appendText(s[lt:])
			break
		}
		inside := strings.TrimSpace(s[lt+1 : j])
		i = j + 1
		if inside == "" {
			continue
		}
		if strings.HasPrefix(inside, "/") {
			name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(inside, "/")))
			if f := strings.Fields(name); len(f) > 0 {
				name = f[0]
			}
			for k := len(stack) - 1; k > 0; k-- {
				if stack[k].tag == name {
					stack = stack[:k]
					break
				}
			}
			continue
		}
		selfClosing := strings.HasSuffix(inside, "/")
		if selfClosing {
			inside = strings.TrimSpace(strings.TrimSuffix(inside, "/"))
		}
		tag, attrs := browserParseTagInside(inside)
		if tag == "" {
			continue
		}
		node := &browserHTMLNode{tag: tag, attrs: attrs}
		parent := stack[len(stack)-1]
		addChild(parent, node)
		if browserRawSkipTag(tag) {
			// 跳过原始文本内容直到对应结束标签。
			lowerRest := strings.ToLower(s[i:])
			if idx := strings.Index(lowerRest, "</"+tag); idx >= 0 {
				after := s[i+idx:]
				if gt := strings.IndexByte(after, '>'); gt >= 0 {
					i = i + idx + gt + 1
				} else {
					i = len(s)
				}
			} else {
				i = len(s)
			}
			continue
		}
		if browserVoidTag(tag) || selfClosing {
			continue
		}
		if len(stack) < maxDepth {
			stack = append(stack, node)
		}
	}
	return root
}

func browserWalk(n *browserHTMLNode, fn func(*browserHTMLNode) bool) bool {
	if n == nil {
		return true
	}
	if !fn(n) {
		return false
	}
	for _, c := range n.children {
		if !browserWalk(c, fn) {
			return false
		}
	}
	return true
}

func browserFindFirst(n *browserHTMLNode, pred func(*browserHTMLNode) bool) *browserHTMLNode {
	var found *browserHTMLNode
	browserWalk(n, func(cur *browserHTMLNode) bool {
		if found != nil {
			return false
		}
		if pred(cur) {
			found = cur
			return false
		}
		return true
	})
	return found
}

func browserRawText(n *browserHTMLNode) string {
	var b strings.Builder
	var walk func(*browserHTMLNode)
	walk = func(cur *browserHTMLNode) {
		if cur == nil {
			return
		}
		if cur.tag == "#text" {
			b.WriteString(cur.text)
			return
		}
		if browserRawSkipTag(cur.tag) || cur.tag == "svg" || cur.tag == "canvas" || cur.tag == "iframe" {
			return
		}
		if cur.tag == "br" {
			b.WriteByte('\n')
			return
		}
		block := browserIsBlockTag(cur.tag)
		if block {
			b.WriteByte('\n')
		}
		for _, c := range cur.children {
			walk(c)
		}
		if block {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return b.String()
}

func browserCollapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func browserCleanText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	raw = strings.ReplaceAll(raw, "\t", " ")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

func browserTruncateRunes(s string, max int) (string, bool, int) {
	if max <= 0 {
		max = browserDefaultMaxChars
	}
	rr := []rune(s)
	total := len(rr)
	if total <= max {
		return s, false, total
	}
	if max <= 1 {
		return string(rr[:max]), true, total
	}
	return string(rr[:max-1]) + "…", true, total
}

type browserSearchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type browserSearchResponse struct {
	OK      bool               `json:"ok"`
	Engine  string             `json:"engine"`
	Query   string             `json:"query"`
	Count   int                `json:"count"`
	Results []browserSearchHit `json:"results"`
	Note    string             `json:"note,omitempty"`
}

type browserPageResponse struct {
	OK          bool   `json:"ok"`
	URL         string `json:"url"`
	FinalURL    string `json:"final_url"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Text        string `json:"text"`
	Chars       int    `json:"chars"`
	TotalChars  int    `json:"total_chars"`
	Truncated   bool   `json:"truncated"`
	ContentType string `json:"content_type"`
	Charset     string `json:"charset,omitempty"`
	Redacted    bool   `json:"redacted"`
	Warning     string `json:"warning,omitempty"`
}

func browserDecodeBingRedirect(rawURL string) string {
	rawURL = strings.TrimSpace(html.UnescapeString(rawURL))
	u, e := url.Parse(rawURL)
	if e != nil || u.Scheme == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(u.Hostname()), "bing.com") && u.Path == "/ck/a" {
		uv := u.Query().Get("u")
		if strings.HasPrefix(uv, "a1") {
			enc := uv[2:]
			for _, dec := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
				if b, de := dec.DecodeString(enc); de == nil {
					if target := strings.TrimSpace(string(b)); strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
						return browserNormalizeLink(target)
					}
				}
			}
		}
	}
	return browserNormalizeLink(rawURL)
}

func browserNormalizeLink(rawURL string) string {
	u, e := url.Parse(strings.TrimSpace(html.UnescapeString(rawURL)))
	if e != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	if u.Host == "" {
		return ""
	}
	u.User = nil
	u.Fragment = ""
	return u.String()
}

func browserRedactOutput(s string) (string, bool, error) {
	if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
		return "", false, errors.New("内容包含非法编码或 NUL 字符，已拒绝返回")
	}
	if strings.ContainsRune(s, '\uFFFD') {
		return "", false, errors.New("内容包含乱码替换符 U+FFFD，已拒绝返回")
	}
	if chatRedact == nil {
		return "", false, errors.New("内容脱敏失败，已拒绝返回原文")
	}
	masked, mapping, e := chatRedact(s)
	if e != nil {
		return "", false, errors.New("内容脱敏失败，已拒绝返回原文")
	}
	return masked, len(mapping) > 0, nil
}

// ---------------- SSRF 防护（初始目标 + 逐跳重定向） ----------------

const browserMaxRedirects = 5

func browserAllowLocalLoopback() bool {
	return strings.TrimSpace(os.Getenv("YANBAN_BROWSER_ALLOW_LOCAL")) == "1"
}

func browserCheckDestinationIP(ip net.IP, allowLocal bool) error {
	if ip == nil {
		return errors.New("无法识别的 IP 地址")
	}
	if v4 := ip.To4(); v4 != nil {
		// 云元数据/厂商保留地址：即使显式允许本机回环也一律拒绝。
		meta := [][4]byte{
			{169, 254, 169, 254}, // AWS/GCP/Azure/阿里云通用元数据
			{169, 254, 169, 253}, // AWS DNS
			{169, 254, 169, 123}, // AWS 时间同步
			{100, 100, 100, 200}, // 阿里云元数据
			{168, 63, 129, 16},   // Azure WireServer
		}
		for _, m := range meta {
			if v4[0] == m[0] && v4[1] == m[1] && v4[2] == m[2] && v4[3] == m[3] {
				return errors.New("云元数据地址禁止访问")
			}
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return errors.New("CGNAT/云内网保留地址禁止访问")
		}
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return errors.New("链路本地(localhost/link-local)地址禁止访问")
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return errors.New("未指定/组播地址禁止访问")
	}
	if ip.IsLoopback() {
		if allowLocal {
			return nil
		}
		return errors.New("本机回环地址默认禁止访问；仅当显式设置 YANBAN_BROWSER_ALLOW_LOCAL=1 时允许")
	}
	if ip.IsPrivate() {
		return errors.New("内网/私有地址禁止访问")
	}
	return nil
}

// browserResolveHostIPs 解析主机为 IP 列表；localhost 固定回环，字面 IP 直接返回，
// 其余走 backend 注入的 resolver 或系统默认解析器（会返回全部 A/AAAA）。
func (b *browserBackend) browserResolveHostIPs(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.TrimSpace(host)
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	if host == "" {
		return nil, errors.New("目标主机为空")
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var addrs []net.IPAddr
	var e error
	if b != nil && b.resolver != nil {
		addrs, e = b.resolver(rctx, host)
	} else {
		addrs, e = net.DefaultResolver.LookupIPAddr(rctx, host)
	}
	if e != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("无法解析目标主机 %q：%v", host, e)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if a.IP != nil {
			ips = append(ips, a.IP)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("目标主机 %q 没有可用 IP 地址", host)
	}
	return ips, nil
}

// browserValidateURLWithResolver 校验并规范化目标 URL，使用解析器解析全部 A/AAAA
// 并逐个校验；任何一个地址不合法即拒绝整个主机（多 IP 含内网时采用全拒绝策略，
// 不做“只用公网地址”的降级，避免混合 DNS 应答绕过）。实际拨号还会在 DialContext
// 内再次解析+校验并只拨验证过的 IP，防止校验与连接之间的 DNS 重绑定（TOCTOU）。
func browserValidateURLWithResolver(ctx context.Context, rawURL string, allowLocal bool, b *browserBackend) (string, error) {
	link := browserNormalizeLink(rawURL)
	if link == "" {
		return "", browserBadRequest("url 必须是合法的 http/https 地址（不允许其他协议或内嵌凭据）")
	}
	u, e := url.Parse(link)
	if e != nil || u.Hostname() == "" {
		return "", browserBadRequest("url 主机不合法")
	}
	u.User = nil
	u.Fragment = ""
	host := u.Hostname()
	if strings.Contains(host, "%") {
		return "", fmt.Errorf("目标地址 %q 含 zone 标识，已拒绝", host)
	}
	ips, e := b.browserResolveHostIPs(ctx, host)
	if e != nil {
		return "", e
	}
	for _, ip := range ips {
		if ce := browserCheckDestinationIP(ip, allowLocal); ce != nil {
			return "", fmt.Errorf("目标地址 %s 被 SSRF 防护拒绝：%v", ip.String(), ce)
		}
	}
	return link, nil
}

// browserValidateURL 校验并规范化目标 URL（剥离 userinfo/fragment），解析主机 IP
// 并执行 SSRF 策略；allowLocal 仅豁免回环地址，云元数据/link-local/内网始终拒绝。
func browserValidateURL(ctx context.Context, rawURL string, allowLocal bool) (string, error) {
	return browserValidateURLWithResolver(ctx, rawURL, allowLocal, &browserBackend{})
}

func (b *browserBackend) validateURL(ctx context.Context, rawURL string, allowLocal bool) (string, error) {
	return browserValidateURLWithResolver(ctx, rawURL, allowLocal, b)
}

// pinnedDialContext 返回解析-校验-拨号一致的 DialContext：每次拨号先解析全部
// A/AAAA 并逐个执行 SSRF 校验（任一个不合规即拒绝，绝不拨号），只连接校验通过的
// IP 字面量。addr 中的原始主机名不被替换到 HTTP 请求 URL，因此 Host 头、TLS SNI/
// ServerName 与证书主机名校验仍按原始域名进行。
func (b *browserBackend) pinnedDialContext(allowLocal bool, baseDial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	if baseDial == nil {
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		baseDial = d.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(addr)
		if e != nil {
			return nil, fmt.Errorf("拨号地址不合法：%v", e)
		}
		ips, e := b.browserResolveHostIPs(ctx, host)
		if e != nil {
			return nil, e
		}
		// 严格全量校验：任一 A/AAAA 命中元数据/link-local/CGNAT/内网/回环（未显式
		// 允许）即拒绝整个主机，不拨任何地址，避免混合应答/重绑定绕过。
		for _, ip := range ips {
			if ce := browserCheckDestinationIP(ip, allowLocal); ce != nil {
				return nil, fmt.Errorf("目标地址 DNS 解析 %s 被 SSRF 防护拒绝：%v", ip.String(), ce)
			}
		}
		var lastErr error
		for _, ip := range ips {
			target := net.JoinHostPort(ip.String(), port)
			conn, de := baseDial(ctx, network, target)
			if de == nil {
				return conn, nil
			}
			lastErr = de
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, fmt.Errorf("连接目标 %s 失败：%v", host, lastErr)
	}
}

// browserHTTPClientWithPolicy 复制既有 client（保留测试 TLS Transport），挂载
// 逐跳重定向校验（最多 5 跳，剥离 userinfo，校验目标 IP/协议）和解析-校验-拨号
// 一致的自定义 DialContext（防 DNS 重绑定）；普通 *http.Transport 会被 Clone 后
// 包装，原 client/Transport 不被修改。
func (b *browserBackend) httpClientWithPolicy(allowLocal bool) *http.Client {
	base := b.httpClient()
	c := *base
	baseCheck := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > browserMaxRedirects {
			return fmt.Errorf("重定向次数超过上限（%d 跳），已停止", browserMaxRedirects)
		}
		if req == nil || req.URL == nil {
			return errors.New("重定向目标为空")
		}
		req.URL.User = nil
		link, e := b.validateURL(req.Context(), req.URL.String(), allowLocal)
		if e != nil {
			return fmt.Errorf("重定向目标被拒绝：%w", e)
		}
		if nu, pe := url.Parse(link); pe == nil {
			req.URL = nu
		}
		if baseCheck != nil {
			return baseCheck(req, via)
		}
		return nil
	}
	tr := base.Transport
	if tr == nil {
		tr = http.DefaultTransport
	}
	if t, ok := tr.(*http.Transport); ok {
		clone := t.Clone()
		baseDial := clone.DialContext
		if b.dialer != nil {
			baseDial = b.dialer
		}
		if baseDial == nil {
			d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
			baseDial = d.DialContext
		}
		clone.DialContext = b.pinnedDialContext(allowLocal, baseDial)
		c.Transport = clone
	}
	return &c
}

// ---------------- 页面字符集识别与 GBK/GB18030 转码 ----------------

var browserMetaCharsetRe = regexp.MustCompile(`(?is)<meta[^>]*\bcharset\s*=\s*["']?\s*([a-z0-9][a-z0-9_-]*)`)

func browserCharsetFromContentType(ct string) string {
	if strings.TrimSpace(ct) == "" {
		return ""
	}
	_, params, e := mime.ParseMediaType(ct)
	if e != nil {
		// 容错：解析失败时尝试简单匹配 charset=
		low := strings.ToLower(ct)
		if i := strings.Index(low, "charset="); i >= 0 {
			v := strings.TrimSpace(low[i+len("charset="):])
			if j := strings.IndexAny(v, "; \t\r\n"); j >= 0 {
				v = v[:j]
			}
			return strings.Trim(v, `"'`)
		}
		return ""
	}
	return strings.ToLower(strings.TrimSpace(params["charset"]))
}

func browserSniffMetaCharset(raw []byte) string {
	head := raw
	if len(head) > 8192 {
		head = head[:8192]
	}
	m := browserMetaCharsetRe.FindSubmatch(head)
	if len(m) < 2 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(m[1])))
}

func browserNormalizeCharsetName(cs string) string {
	low := strings.ToLower(strings.TrimSpace(strings.Trim(cs, `"'`)))
	switch low {
	case "utf-8", "utf8", "utf_8", "us-ascii", "ascii":
		return "UTF-8"
	case "gbk", "gb2312", "gb_2312", "gb_2312-80", "gb-2312", "x-gbk", "cp936", "windows-936", "ms936":
		return "GBK"
	case "gb18030", "gb-18030", "gb_18030":
		return "GB18030"
	default:
		return low
	}
}

type browserDecodedBody struct {
	UTF8    []byte
	Charset string // UTF-8 / GBK / GB18030
	Source  string // http_header / meta_charset / content_sniff
}

// browserDecodeBody 按优先级 HTTP 头 > <meta charset> > 内容嗅探解码页面字节。
// 转码后若仍含 U+FFFD 替换符直接报错，绝不把乱码当成功返回。
func browserDecodeBody(raw []byte, contentType string, isHTML bool) (browserDecodedBody, error) {
	var out browserDecodedBody
	if bytes.IndexByte(raw, 0) >= 0 {
		return out, errors.New("页面包含 NUL 字节（疑似二进制），无法作为 HTML/文本解析")
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		return out, errors.New("页面为 UTF-16 编码，当前浏览器文本后端不支持自动转码")
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		raw = raw[3:]
		if utf8.Valid(raw) {
			return browserDecodedBody{UTF8: raw, Charset: "UTF-8", Source: "utf8_bom"}, nil
		}
	}
	headerCS := browserCharsetFromContentType(contentType)
	metaCS := ""
	if isHTML {
		metaCS = browserSniffMetaCharset(raw)
	}
	chosen := headerCS
	source := "http_header"
	if chosen == "" && metaCS != "" {
		chosen = metaCS
		source = "meta_charset"
	}
	if chosen == "" || (source == "http_header" && browserNormalizeCharsetName(chosen) == "UTF-8" && !utf8.Valid(raw) && metaCS != "") {
		// HTTP 头缺省才回退 meta；若 HTTP 头明确声明 UTF-8 但字节非法，保持严格报错不擅自改写来源。
		if chosen == "" {
			if utf8.Valid(raw) {
				chosen, source = "utf-8", "content_sniff"
			} else {
				chosen, source = "gb18030", "content_sniff"
			}
		}
	}
	norm := browserNormalizeCharsetName(chosen)
	switch norm {
	case "UTF-8":
		if !utf8.Valid(raw) {
			return out, fmt.Errorf("页面声明为 UTF-8（来源 %s）但内容不是合法 UTF-8 字节", source)
		}
		out = browserDecodedBody{UTF8: raw, Charset: "UTF-8", Source: source}
	case "GBK":
		dec := simplifiedchinese.GBK.NewDecoder()
		conv, _, e := transform.Bytes(dec, raw)
		if e != nil {
			return out, fmt.Errorf("GBK 页面转码失败（来源 %s）：%v", source, e)
		}
		if !utf8.Valid(conv) || bytes.Contains(conv, []byte("\uFFFD")) {
			return out, fmt.Errorf("GBK 页面转码后包含乱码替换符 U+FFFD（来源 %s），已拒绝返回", source)
		}
		out = browserDecodedBody{UTF8: conv, Charset: "GBK", Source: source}
	case "GB18030":
		dec := simplifiedchinese.GB18030.NewDecoder()
		conv, _, e := transform.Bytes(dec, raw)
		if e != nil {
			return out, fmt.Errorf("GB18030 页面转码失败（来源 %s）：%v", source, e)
		}
		if !utf8.Valid(conv) || bytes.Contains(conv, []byte("\uFFFD")) {
			return out, fmt.Errorf("GB18030 页面转码后包含乱码替换符 U+FFFD（来源 %s），已拒绝返回", source)
		}
		out = browserDecodedBody{UTF8: conv, Charset: "GB18030", Source: source}
	default:
		return out, fmt.Errorf("不支持的页面编码 %q（来源 %s，仅支持 UTF-8 / GBK / GB2312 / GB18030）", chosen, source)
	}
	return out, nil
}

func (b *browserBackend) Search(ctx context.Context, query string, limit int) (result browserSearchResponse, err error) {
	started := time.Now()
	attempts := 0
	defer func() { b.recordBrowserLedger("browser_search", started, err, attempts) }()
	query = strings.TrimSpace(query)
	if query == "" {
		return browserSearchResponse{}, browserBadRequest("搜索词 query 不能为空")
	}
	if len(query) > 500 || strings.IndexFunc(query, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return browserSearchResponse{}, browserBadRequest("搜索词过长（上限 500 字节）或包含控制字符")
	}
	if limit <= 0 {
		limit = browserDefaultSearchHits
	}
	if limit > browserMaxSearchHits {
		limit = browserMaxSearchHits
	}
	base := b.searchURLValue()
	u, e := url.Parse(base)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return browserSearchResponse{}, errors.New("Bing 搜索地址不合法（请检查 YANBAN_BING_URL 配置）")
	}
	u.User = nil
	qs := u.Query()
	qs.Set("q", query)
	if qs.Get("setlang") == "" {
		qs.Set("setlang", "zh-Hans")
	}
	u.RawQuery = qs.Encode()
	rctx, cancel := b.requestContext(ctx)
	defer cancel()
	allowLocal := browserAllowLocalLoopback()
	target, ve := b.validateURL(rctx, u.String(), allowLocal)
	if ve != nil {
		return browserSearchResponse{}, fmt.Errorf("Bing 搜索目标被安全策略拒绝：%w", ve)
	}
	headers := map[string]string{
		"User-Agent":      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36 YanbanBrowserText/1.0",
		"Accept":          "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.7",
	}
	resp, nAttempts, e := b.doBrowserGET(rctx, b.httpClientWithPolicy(allowLocal), target, headers)
	attempts = nAttempts
	if e != nil {
		if rctx.Err() != nil {
			return browserSearchResponse{}, fmt.Errorf("Bing 搜索请求超时或已取消：%v", rctx.Err())
		}
		if strings.Contains(e.Error(), "SSRF") || strings.Contains(e.Error(), "重定向") || strings.Contains(e.Error(), "禁止访问") {
			return browserSearchResponse{}, fmt.Errorf("Bing 搜索被安全策略拒绝：%v", e)
		}
		return browserSearchResponse{}, fmt.Errorf("Bing 搜索网络请求失败：%v", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return browserSearchResponse{}, fmt.Errorf("Bing 搜索失败：上游返回 HTTP %d", resp.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, browserMaxHTMLBytes+1))
	if e != nil {
		return browserSearchResponse{}, fmt.Errorf("读取 Bing 响应失败：%v", e)
	}
	if len(body) > browserMaxHTMLBytes {
		return browserSearchResponse{}, errors.New("Bing 响应超过 2MB 上限，已拒绝解析")
	}
	decoded, de := browserDecodeBody(body, resp.Header.Get("Content-Type"), true)
	if de != nil {
		return browserSearchResponse{}, fmt.Errorf("Bing 返回页面解码失败：%v", de)
	}
	lower := strings.ToLower(string(decoded.UTF8))
	root := parseBrowserHTML(decoded.UTF8)
	var items []*browserHTMLNode
	browserWalk(root, func(n *browserHTMLNode) bool {
		if len(items) >= 64 {
			return false
		}
		if n.tag == "li" && n.hasClass("b_algo") {
			items = append(items, n)
		}
		return true
	})
	if len(items) == 0 && (strings.Contains(lower, "b_captcha") || strings.Contains(lower, "captcha")) {
		return browserSearchResponse{}, errors.New("Bing 搜索被反爬/验证码页面拦截，未获取搜索结果；请稍后重试或更换网络")
	}
	out := browserSearchResponse{OK: true, Engine: "bing", Query: query, Results: []browserSearchHit{}}
	seen := map[string]bool{}
	for _, li := range items {
		if len(out.Results) >= limit {
			break
		}
		h2 := browserFindFirst(li, func(n *browserHTMLNode) bool { return n.tag == "h2" })
		var a *browserHTMLNode
		if h2 != nil {
			a = browserFindFirst(h2, func(n *browserHTMLNode) bool { return n.tag == "a" && strings.TrimSpace(n.attr("href")) != "" })
		}
		if a == nil {
			a = browserFindFirst(li, func(n *browserHTMLNode) bool { return n.tag == "a" && strings.TrimSpace(n.attr("href")) != "" })
		}
		if a == nil {
			continue
		}
		title := browserCollapseSpace(browserRawText(h2))
		if title == "" {
			title = browserCollapseSpace(browserRawText(a))
		}
		link := browserDecodeBingRedirect(a.attr("href"))
		if title == "" || link == "" || seen[link] {
			continue
		}
		seen[link] = true
		snippetNode := browserFindFirst(li, func(n *browserHTMLNode) bool {
			return n.tag == "div" && n.hasClass("b_caption")
		})
		if snippetNode != nil {
			snippetNode = browserFindFirst(snippetNode, func(n *browserHTMLNode) bool { return n.tag == "p" })
		}
		if snippetNode == nil {
			snippetNode = browserFindFirst(li, func(n *browserHTMLNode) bool { return n.tag == "p" })
		}
		snippet := ""
		if snippetNode != nil {
			snippet = browserCollapseSpace(browserRawText(snippetNode))
			snippet = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(snippet), "阅读更多"))
		}
		snippet, _, se := browserRedactOutput(snippet)
		if se != nil {
			return browserSearchResponse{}, se
		}
		title, _, te := browserRedactOutput(title)
		if te != nil {
			return browserSearchResponse{}, te
		}
		ts, truncTitle, _ := browserTruncateRunes(title, 200)
		title = ts
		_ = truncTitle
		snippet, _, _ = browserTruncateRunes(snippet, 320)
		out.Results = append(out.Results, browserSearchHit{Title: title, URL: link, Snippet: snippet})
	}
	out.Count = len(out.Results)
	if out.Count == 0 {
		out.Note = "Bing 返回页面中未解析到 b_algo 搜索结果（可能确实无结果、页面结构变化或被风控拦截）"
	}
	return out, nil
}

func browserHiddenNode(n *browserHTMLNode) bool {
	if n == nil {
		return false
	}
	if n.hasAttr("hidden") || strings.EqualFold(strings.TrimSpace(n.attr("aria-hidden")), "true") {
		return true
	}
	style := strings.ToLower(strings.ReplaceAll(n.attr("style"), " ", ""))
	if strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden") {
		return true
	}
	switch n.tag {
	case "script", "style", "noscript", "template", "svg", "canvas", "iframe", "nav", "footer", "aside", "form", "button", "select", "option", "textarea":
		return true
	}
	cls := strings.ToLower(n.attr("class") + " " + n.attr("id"))
	for _, bad := range []string{"cookie", "advert", "adsbygoogle", "share-button", "comment-list"} {
		if strings.Contains(cls, bad) {
			return true
		}
	}
	return false
}

func browserVisibleText(n *browserHTMLNode) string {
	var b strings.Builder
	var walk func(*browserHTMLNode)
	walk = func(cur *browserHTMLNode) {
		if cur == nil || browserHiddenNode(cur) {
			return
		}
		if cur.tag == "#text" {
			b.WriteString(cur.text)
			return
		}
		if cur.tag == "br" {
			b.WriteByte('\n')
			return
		}
		block := browserIsBlockTag(cur.tag)
		if block {
			b.WriteByte('\n')
		}
		for _, c := range cur.children {
			walk(c)
		}
		if block {
			b.WriteByte('\n')
		}
	}
	walk(n)
	return browserCleanText(b.String())
}

func (b *browserBackend) ReadPage(ctx context.Context, rawURL string, maxChars int) (result browserPageResponse, err error) {
	started := time.Now()
	attempts := 0
	defer func() { b.recordBrowserLedger("browser_read_page", started, err, attempts) }()
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || len(rawURL) > 2048 {
		return browserPageResponse{}, browserBadRequest("url 必填且长度不超过 2048")
	}
	target := browserNormalizeLink(rawURL)
	if target == "" {
		return browserPageResponse{}, browserBadRequest("url 必须是合法的 http/https 地址（不允许其他协议或内嵌凭据）")
	}
	if maxChars <= 0 {
		maxChars = browserDefaultMaxChars
	}
	if maxChars > browserMaxCharsLimit {
		maxChars = browserMaxCharsLimit
	}
	if maxChars < 200 {
		maxChars = 200
	}
	rctx, cancel := b.requestContext(ctx)
	defer cancel()
	allowLocal := browserAllowLocalLoopback()
	target, ve := b.validateURL(rctx, target, allowLocal)
	if ve != nil {
		return browserPageResponse{}, ve
	}
	headers := map[string]string{
		"User-Agent":      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36 YanbanBrowserText/1.0",
		"Accept":          "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.7",
	}
	resp, nAttempts, e := b.doBrowserGET(rctx, b.httpClientWithPolicy(allowLocal), target, headers)
	attempts = nAttempts
	if e != nil {
		if rctx.Err() != nil {
			return browserPageResponse{}, fmt.Errorf("页面读取超时或已取消：%v", rctx.Err())
		}
		if strings.Contains(e.Error(), "SSRF") || strings.Contains(e.Error(), "重定向") || strings.Contains(e.Error(), "禁止访问") {
			return browserPageResponse{}, fmt.Errorf("页面读取被安全策略拒绝：%v", e)
		}
		return browserPageResponse{}, fmt.Errorf("页面读取网络失败：%v", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return browserPageResponse{}, fmt.Errorf("页面读取失败：上游返回 HTTP %d", resp.StatusCode)
	}
	finalURL := target
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	ctypeRaw := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ctypeRaw)
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" {
		mediaType = "text/html"
	}
	isPlain := mediaType == "text/plain"
	if !isPlain && mediaType != "text/html" && mediaType != "application/xhtml+xml" {
		return browserPageResponse{}, fmt.Errorf("页面不是可提取正文的 HTML/纯文本（Content-Type: %s，不支持图片/PDF/二进制）", mediaType)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, browserMaxHTMLBytes+1))
	if e != nil {
		return browserPageResponse{}, fmt.Errorf("读取页面响应失败：%v", e)
	}
	if len(body) > browserMaxHTMLBytes {
		return browserPageResponse{}, errors.New("页面响应超过 2MB 上限，已拒绝解析")
	}
	decoded, de := browserDecodeBody(body, ctypeRaw, !isPlain)
	if de != nil {
		return browserPageResponse{}, fmt.Errorf("页面编码处理失败：%v", de)
	}
	body = decoded.UTF8
	text := ""
	title := ""
	desc := ""
	warning := ""
	if isPlain {
		text = browserCleanText(string(body))
	} else {
		root := parseBrowserHTML(body)
		if tn := browserFindFirst(root, func(n *browserHTMLNode) bool { return n.tag == "title" }); tn != nil {
			title = browserCollapseSpace(browserRawText(tn))
		}
		if meta := browserFindFirst(root, func(n *browserHTMLNode) bool {
			if n.tag != "meta" {
				return false
			}
			name := strings.ToLower(strings.TrimSpace(n.attr("name")))
			prop := strings.ToLower(strings.TrimSpace(n.attr("property")))
			return name == "description" || prop == "og:description"
		}); meta != nil {
			desc = browserCollapseSpace(meta.attr("content"))
		}
		bodyNode := browserFindFirst(root, func(n *browserHTMLNode) bool { return n.tag == "body" })
		scope := root
		if bodyNode != nil {
			scope = bodyNode
		}
		// 优先 article/main 中正文最长的容器。
		var best *browserHTMLNode
		bestLen := 0
		browserWalk(scope, func(n *browserHTMLNode) bool {
			if n.tag == "article" || n.tag == "main" {
				if l := len(browserVisibleText(n)); l > bestLen {
					best, bestLen = n, l
				}
			}
			return true
		})
		if best != nil && bestLen >= 80 {
			text = browserVisibleText(best)
		} else {
			text = browserVisibleText(scope)
		}
		if text == "" {
			warning = "页面中没有提取到可见正文（可能为纯脚本渲染页面、空页面或内容被隐藏）"
		}
	}
	title, titleRedacted, e := browserRedactOutput(title)
	if e != nil {
		return browserPageResponse{}, e
	}
	desc, descRedacted, e := browserRedactOutput(desc)
	if e != nil {
		return browserPageResponse{}, e
	}
	text, textRedacted, e := browserRedactOutput(text)
	if e != nil {
		return browserPageResponse{}, e
	}
	limited, truncated, total := browserTruncateRunes(text, maxChars)
	ms := mediaType
	resp2 := browserPageResponse{
		OK: true, URL: target, FinalURL: finalURL,
		Title: title, Description: desc, Text: limited, Chars: len([]rune(limited)),
		TotalChars: total, Truncated: truncated, ContentType: ms, Charset: decoded.Charset,
		Redacted: titleRedacted || descRedacted || textRedacted,
		Warning:  warning,
	}
	return resp2, nil
}

// ---------------- ecosystem actions & HTTP route ----------------

func browserResponseMap(v any) map[string]any {
	raw, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func (s *ecosystemService) actionBrowserSearch(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	resp, e := s.browserService().Search(context.Background(), in.Query, in.Limit)
	if e != nil {
		return nil, true, e
	}
	return browserResponseMap(resp), true, nil
}

func (s *ecosystemService) actionBrowserReadPage(raw json.RawMessage) (any, bool, error) {
	var in struct {
		URL      string `json:"url"`
		MaxChars int    `json:"max_chars"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	resp, e := s.browserService().ReadPage(context.Background(), in.URL, in.MaxChars)
	if e != nil {
		return nil, true, e
	}
	return browserResponseMap(resp), true, nil
}

func browserHTTPFail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "error": msg})
}

func browserHTTPFailureInfo(e error) (int, string) {
	msg := e.Error()
	var br *browserBadRequestError
	if errors.As(e, &br) {
		return http.StatusBadRequest, "bad_request"
	}
	switch {
	case strings.Contains(msg, "重定向"):
		return http.StatusForbidden, "redirect_blocked"
	case strings.Contains(msg, "SSRF") || strings.Contains(msg, "回环") || strings.Contains(msg, "云元数据") || strings.Contains(msg, "内网") || strings.Contains(msg, "禁止访问"):
		return http.StatusForbidden, "ssrf_blocked"
	case strings.Contains(msg, "不支持") && strings.Contains(msg, "编码"):
		return http.StatusBadGateway, "unsupported_charset"
	case strings.Contains(msg, "编码") || strings.Contains(msg, "UTF-8") || strings.Contains(msg, "U+FFFD"):
		return http.StatusBadGateway, "encoding_error"
	case strings.Contains(msg, "不是可提取正文"):
		return http.StatusBadGateway, "unsupported_content_type"
	case strings.Contains(msg, "超过 2MB"):
		return http.StatusBadGateway, "response_too_large"
	case strings.Contains(msg, "超时") || strings.Contains(msg, "已取消"):
		return http.StatusGatewayTimeout, "timeout"
	case strings.Contains(msg, "HTTP "):
		return http.StatusBadGateway, "upstream_http_error"
	// BATCH6 结构的边界保持；DNS 解析/重绑定失败归入网络错误或 ssrf_blocked。
	case strings.Contains(msg, "DNS") && strings.Contains(msg, "SSRF"):
		return http.StatusForbidden, "ssrf_blocked"
	case strings.Contains(msg, "无法解析目标主机") || strings.Contains(msg, "DNS"):
		return http.StatusBadGateway, "network_error"
	case strings.Contains(msg, "网络"):
		return http.StatusBadGateway, "network_error"
	default:
		return http.StatusBadGateway, "browser_error"
	}
}

func (s *ecosystemService) handleBrowserHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		browserHTTPFail(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		browserHTTPFail(w, http.StatusUnsupportedMediaType, "expected_json", "expected JSON")
		return
	}
	var in struct {
		Action   string `json:"action"`
		Query    string `json:"query"`
		URL      string `json:"url"`
		Limit    int    `json:"limit"`
		MaxChars int    `json:"max_chars"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		browserHTTPFail(w, http.StatusBadRequest, "invalid_request", "invalid request")
		return
	}
	b := s.browserService()
	var resp any
	var e error
	switch strings.TrimSpace(in.Action) {
	case "search":
		resp, e = b.Search(r.Context(), in.Query, in.Limit)
	case "read_page", "read":
		resp, e = b.ReadPage(r.Context(), in.URL, in.MaxChars)
	default:
		browserHTTPFail(w, http.StatusBadRequest, "unknown_action", "unknown browser action (支持 search / read_page)")
		return
	}
	if e != nil {
		status, code := browserHTTPFailureInfo(e)
		browserHTTPFail(w, status, code, privacyRedactForLog(e.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
