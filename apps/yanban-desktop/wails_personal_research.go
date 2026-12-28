package main

// Go 重写 crates/yanban-core/src/{research,analysis}.rs
// （B 类：来源记录/定位、统计/SVG 图表）。
//
// 现有覆盖：knowledge 有本地库引用定位（《名》页码），但无 Crossref/Bing
// 检索、无公网原文抓取为 Citation、无 BibTeX/段落定位 URL；artifacts 有
// CSV 导出与 PNG 图，但无列统计与 SVG 图表。本文件只补这些缺口。
// PDF 段落复用现有 pdfReadPages（逐页文本），不重复造解析器。

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------- research.rs ----------

type personalCtxCitation struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	URL           string   `json:"url"`
	DOI           *string  `json:"doi"`
	Authors       []string `json:"authors"`
	Year          *int64   `json:"year"`
	RetrievedAtMS uint64   `json:"retrieved_at_ms"`
	SHA256        string   `json:"sha256"`
	Paragraphs    []string `json:"paragraphs"`
}

// personalCtxSafeURL 对齐 safe_url：仅无凭据 HTTPS 公网域名（非 IP、非
// localhost/.local、端口仅 443），剥 fragment，拒绝凭据 query 参数
// （Go 版对参数名大小写不敏感，比 Rust 更严）。
func personalCtxSafeURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil ||
		(u.Port() != "" && u.Port() != "443") {
		return nil, errors.New("引用仅支持无凭据HTTPS公网地址")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("引用缺少域名")
	}
	if host == "localhost" || !strings.Contains(host, ".") ||
		strings.HasSuffix(host, ".local") || net.ParseIP(host) != nil {
		return nil, errors.New("引用不可访问本机/内网地址")
	}
	u.Fragment = ""
	u.RawFragment = ""
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "key", "token", "api_key", "access_token":
			return nil, errors.New("引用URL禁止包含凭据")
		}
	}
	return u, nil
}

func personalCtxIPIsPublic(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || (v4[0] == 255 && v4[1] == 255 && v4[2] == 255 && v4[3] == 255) {
			return false
		}
	}
	return true
}

// personalCtxFetch 对齐 fetch：逐跳校验 URL、DNS 全部地址须公网、拨号钉住
// 已校验 IP（TLS SNI/校验仍用域名，防 DNS rebinding）、手动跟随 ≤4 跳、
// 响应体上限。代理不走环境变量（钉 IP 与代理互斥，如实不用）。
func personalCtxFetch(ctx context.Context, raw string, limit int) ([]byte, error) {
	next := raw
	for hop := 0; hop <= 4; hop++ {
		u, err := personalCtxSafeURL(next)
		if err != nil {
			return nil, err
		}
		host := u.Hostname()
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(addrs) == 0 {
			return nil, errors.New("引用DNS失败")
		}
		for _, addr := range addrs {
			if !personalCtxIPIsPublic(addr.IP) {
				return nil, errors.New("引用DNS指向非公网地址")
			}
		}
		pinned := addrs[0].IP
		dialer := &net.Dialer{Timeout: 4 * time.Second}
		transport := &http.Transport{
			Proxy: nil,
			DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(dctx, network, net.JoinHostPort(pinned.String(), "443"))
			},
			TLSClientConfig:     &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 4 * time.Second,
		}
		client := &http.Client{
			Transport: transport,
			Timeout:   18 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, errors.New("引用URL无效")
		}
		req.Header.Set("User-Agent", "Yanban/1.0 research (local user request)")
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("引用请求失败/超时")
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			location := resp.Header.Get("Location")
			resp.Body.Close()
			if hop == 4 {
				return nil, errors.New("引用跳转超过4次")
			}
			if location == "" {
				return nil, errors.New("引用跳转无有效Location")
			}
			redirected, err := u.Parse(location)
			if err != nil {
				return nil, errors.New("引用跳转地址无效")
			}
			if _, err := personalCtxSafeURL(redirected.String()); err != nil {
				return nil, err
			}
			next = redirected.String()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, fmt.Errorf("引用HTTP %d；登录页不当原文", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		resp.Body.Close()
		if err != nil {
			return nil, errors.New("引用下载中断")
		}
		if len(body) > limit {
			return nil, errors.New("引用响应超过上限")
		}
		return body, nil
	}
	return nil, errors.New("引用跳转失败")
}

func personalCtxCitationID(url string) string {
	return sha256Hex([]byte(url))[:16]
}

// personalCtxSource 对齐 source：22 秒总超时；PDF 逐页段落带 [page=N]，
// HTML 提取标题与段落。
func personalCtxSource(ctx context.Context, raw string) (personalCtxCitation, error) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	u, err := personalCtxSafeURL(raw)
	if err != nil {
		return personalCtxCitation{}, err
	}
	body, err := personalCtxFetch(ctx, u.String(), 2*1024*1024)
	if err != nil {
		if ctx.Err() != nil {
			return personalCtxCitation{}, errors.New("引用抓取超过22秒")
		}
		return personalCtxCitation{}, err
	}
	now := uint64(time.Now().UnixMilli())
	if bytes.HasPrefix(body, []byte("%PDF-")) {
		pages, _, err := pdfReadPages(body)
		if err != nil {
			return personalCtxCitation{}, err
		}
		paragraphs := make([]string, 0, len(pages))
		for i, page := range pages {
			paragraphs = append(paragraphs, fmt.Sprintf("[page=%d] %s", i+1, page))
		}
		title := u.Hostname()
		if title == "" {
			title = "PDF"
		}
		return personalCtxCitation{
			ID: personalCtxCitationID(u.String()), Title: title, URL: u.String(),
			Authors: []string{}, RetrievedAtMS: now,
			SHA256: sha256Hex(body), Paragraphs: paragraphs,
		}, nil
	}
	if !utf8.Valid(body) {
		return personalCtxCitation{}, errors.New("网页需UTF-8；不支持此编码")
	}
	title, paragraphs := personalCtxHTMLText(string(body))
	if len(paragraphs) == 0 {
		return personalCtxCitation{}, errors.New("网页没有可定位文字；脚本页面需其他来源")
	}
	return personalCtxCitation{
		ID: personalCtxCitationID(u.String()), Title: title, URL: u.String(),
		Authors: []string{}, RetrievedAtMS: now,
		SHA256: sha256Hex(body), Paragraphs: paragraphs,
	}, nil
}

// personalCtxHTMLText 对齐 html_text：剥 script/style/noscript、抽 title、
// 块级标签断行、实体解码、空白折叠、至多 2000 段。
func personalCtxHTMLText(doc string) (string, []string) {
	var out, tag, title strings.Builder
	inside, suppress, titleOn := false, false, false
	for _, c := range doc {
		switch {
		case c == '<':
			inside = true
			tag.Reset()
		case c == '>' && inside:
			inside = false
			name := strings.ToLower(strings.Fields(tag.String() + " ")[0])
			switch name {
			case "script", "style", "noscript":
				suppress = true
			case "/script", "/style", "/noscript":
				suppress = false
			case "title":
				titleOn = true
			case "/title":
				titleOn = false
			case "p", "/p", "br", "/div", "/section", "/h1", "/h2", "/h3", "/li", "/tr":
				out.WriteByte('\n')
			}
		case inside:
			tag.WriteRune(c)
		case !suppress:
			if titleOn {
				title.WriteRune(c)
			} else {
				out.WriteRune(c)
			}
		}
	}
	paragraphs := []string{}
	for _, line := range strings.Split(out.String(), "\n") {
		collapsed := strings.Join(strings.Fields(html.UnescapeString(line)), " ")
		if collapsed == "" {
			continue
		}
		paragraphs = append(paragraphs, collapsed)
		if len(paragraphs) >= 2000 {
			break
		}
	}
	return html.UnescapeString(strings.TrimSpace(title.String())), paragraphs
}

// personalCtxSearch 对齐 search：literature 走 Crossref，web 走 Bing RSS。
func personalCtxSearch(ctx context.Context, query, kind string) ([]personalCtxCitation, error) {
	if strings.TrimSpace(query) == "" || len(query) > 300 {
		return nil, errors.New("检索词为空或超过300字节")
	}
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	now := uint64(time.Now().UnixMilli())
	switch kind {
	case "literature":
		u, _ := url.Parse("https://api.crossref.org/works")
		q := u.Query()
		q.Set("query.bibliographic", query)
		q.Set("rows", "8")
		u.RawQuery = q.Encode()
		body, err := personalCtxFetch(ctx, u.String(), 2*1024*1024)
		if err != nil {
			return nil, personalCtxSearchErr(ctx, err)
		}
		var v struct {
			Message struct {
				Items []struct {
					DOI    string   `json:"DOI"`
					Title  []string `json:"title"`
					Author []struct {
						Given  string `json:"given"`
						Family string `json:"family"`
					} `json:"author"`
					Issued struct {
						DateParts [][]int64 `json:"date-parts"`
					} `json:"issued"`
				} `json:"items"`
			} `json:"message"`
		}
		if json.Unmarshal(body, &v) != nil {
			return nil, errors.New("Crossref响应无效")
		}
		refs := []personalCtxCitation{}
		for _, item := range v.Message.Items {
			doi := item.DOI
			link := "https://doi.org/" + doi
			if _, err := personalCtxSafeURL(link); err != nil {
				continue
			}
			title := "未命名"
			if len(item.Title) > 0 && item.Title[0] != "" {
				title = item.Title[0]
			}
			authors := []string{}
			for _, a := range item.Author {
				authors = append(authors, a.Given+" "+a.Family)
			}
			var year *int64
			if len(item.Issued.DateParts) > 0 && len(item.Issued.DateParts[0]) > 0 {
				y := item.Issued.DateParts[0][0]
				year = &y
			}
			doiCopy := doi
			rawItem, _ := json.Marshal(item)
			refs = append(refs, personalCtxCitation{
				ID: personalCtxCitationID(link), Title: title, URL: link,
				DOI: &doiCopy, Authors: authors, Year: year,
				RetrievedAtMS: now, SHA256: sha256Hex(rawItem), Paragraphs: []string{},
			})
		}
		return refs, nil
	case "web":
		u, _ := url.Parse("https://www.bing.com/search")
		q := u.Query()
		q.Set("q", query)
		q.Set("format", "rss")
		u.RawQuery = q.Encode()
		body, err := personalCtxFetch(ctx, u.String(), 1024*1024)
		if err != nil {
			return nil, personalCtxSearchErr(ctx, err)
		}
		if !utf8.Valid(body) {
			return nil, errors.New("检索结果编码无效")
		}
		return personalCtxParseBingRSS(string(body), now)
	}
	return nil, errors.New("检索类型无效")
}

func personalCtxSearchErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.New("检索超过22秒")
	}
	return err
}

func personalCtxParseBingRSS(doc string, now uint64) ([]personalCtxCitation, error) {
	decoder := xml.NewDecoder(strings.NewReader(doc))
	refs := []personalCtxCitation{}
	active := false
	key := ""
	var title, link, desc strings.Builder
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("检索RSS无效")
		}
		switch tok := token.(type) {
		case xml.StartElement:
			key = tok.Name.Local
			if key == "item" {
				active = true
				title.Reset()
				link.Reset()
				desc.Reset()
			}
		case xml.CharData:
			if !active {
				continue
			}
			switch key {
			case "title":
				title.WriteString(string(tok))
			case "link":
				link.WriteString(string(tok))
			case "description":
				desc.WriteString(string(tok))
			}
		case xml.EndElement:
			if tok.Name.Local != "item" {
				continue
			}
			active = false
			if _, err := personalCtxSafeURL(link.String()); err != nil {
				continue
			}
			refs = append(refs, personalCtxCitation{
				ID: personalCtxCitationID(link.String()), Title: title.String(),
				URL: link.String(), Authors: []string{}, RetrievedAtMS: now,
				SHA256:     sha256Hex([]byte(desc.String())),
				Paragraphs: []string{"[检索摘要，未核对原文] " + desc.String()},
			})
		}
	}
	return refs, nil
}

func personalCtxBibEscape(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\textbackslash{}")
	s = strings.ReplaceAll(s, "{", "\\{")
	s = strings.ReplaceAll(s, "}", "\\}")
	return strings.ReplaceAll(s, "\n", " ")
}

// personalCtxBibtex 对齐 bibtex。
func personalCtxBibtex(refs []personalCtxCitation) string {
	parts := make([]string, 0, len(refs))
	for _, r := range refs {
		year := ""
		if r.Year != nil {
			year = strconv.FormatInt(*r.Year, 10)
		}
		doi := ""
		if r.DOI != nil {
			doi = *r.DOI
		}
		parts = append(parts, fmt.Sprintf(
			"@article{yb%s,\n title = {%s},\n author = {%s},\n year = {%s},\n doi = {%s},\n url = {%s}\n}",
			r.ID, personalCtxBibEscape(r.Title),
			personalCtxBibEscape(strings.Join(r.Authors, " and ")),
			year, personalCtxBibEscape(doi), personalCtxBibEscape(r.URL)))
	}
	return strings.Join(parts, "\n\n")
}

// personalCtxParagraphURL 对齐 paragraph_url。
func personalCtxParagraphURL(c personalCtxCitation, index int) (string, error) {
	if index < 0 || index >= len(c.Paragraphs) {
		return "", errors.New("引用段落不存在")
	}
	text := c.Paragraphs[index]
	u, err := personalCtxSafeURL(c.URL)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(text, "[page=") {
		rest := strings.TrimPrefix(text, "[page=")
		page := strings.SplitN(rest, "]", 2)[0]
		u.Fragment = "page=" + page
	} else {
		escaped := strings.ReplaceAll(url.QueryEscape(personalCtxTakeChars(text, 100)), "+", "%20")
		u.Fragment = ":~:text=" + escaped
	}
	return u.String(), nil
}

// ---------- analysis.rs ----------

const personalCtxCSVLimit = 16 * 1024 * 1024

// personalCtxParseCSV 对齐 parse_csv：16MiB、至多 100000 单元格、灵活列数、
// 剥每格起始 BOM。
func personalCtxParseCSV(data []byte) ([][]string, error) {
	if len(data) > personalCtxCSVLimit {
		return nil, errors.New("CSV超过16MiB")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	rows := [][]string{}
	cells := 0
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("CSV需UTF-8，双引号/换行格式无效")
		}
		cells += len(record)
		if cells > 100000 {
			return nil, errors.New("CSV超过100000单元格")
		}
		row := make([]string, len(record))
		for i, v := range record {
			row[i] = strings.TrimLeft(v, "\ufeff")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

type personalCtxStats struct {
	Count        int      `json:"count"`
	Missing      int      `json:"missing"`
	Invalid      int      `json:"invalid"`
	Sum          float64  `json:"sum"`
	Mean         *float64 `json:"mean"`
	Min          *float64 `json:"min"`
	Max          *float64 `json:"max"`
	Median       *float64 `json:"median"`
	SampleStddev *float64 `json:"sample_stddev"`
}

// personalCtxColumnStats 对齐 stats。
func personalCtxColumnStats(rows [][]string, column int, header bool) personalCtxStats {
	nums := []float64{}
	missing, invalid := 0, 0
	start := 0
	if header {
		start = 1
	}
	for _, row := range rows[min(start, len(rows)):] {
		if column < 0 || column >= len(row) || strings.TrimSpace(row[column]) == "" {
			missing++
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(row[column]), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			invalid++
			continue
		}
		nums = append(nums, n)
	}
	sort.Float64s(nums)
	stats := personalCtxStats{Count: len(nums), Missing: missing, Invalid: invalid}
	for _, n := range nums {
		stats.Sum += n
	}
	if len(nums) > 0 {
		mean := stats.Sum / float64(len(nums))
		stats.Mean = &mean
		minV, maxV := nums[0], nums[len(nums)-1]
		stats.Min, stats.Max = &minV, &maxV
		var median float64
		if len(nums)%2 == 1 {
			median = nums[len(nums)/2]
		} else {
			median = (nums[len(nums)/2-1] + nums[len(nums)/2]) / 2
		}
		stats.Median = &median
		if len(nums) > 1 {
			var acc float64
			for _, n := range nums {
				acc += (n - mean) * (n - mean)
			}
			sd := math.Sqrt(acc / float64(len(nums)-1))
			stats.SampleStddev = &sd
		}
	}
	return stats
}

func personalCtxXMLEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func personalCtxFloatDisplay(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// personalCtxChart 对齐 chart：bar/line/scatter SVG，1–100 个有效点。
func personalCtxChart(rows [][]string, x, y int, kind string, header bool) (string, error) {
	if kind != "bar" && kind != "line" && kind != "scatter" {
		return "", errors.New("图表类型须为bar/line/scatter")
	}
	type point struct {
		label string
		value float64
	}
	points := []point{}
	start := 0
	if header {
		start = 1
	}
	for _, row := range rows[min(start, len(rows)):] {
		if x < 0 || y < 0 || x >= len(row) || y >= len(row) {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(row[y]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		points = append(points, point{row[x], v})
		if len(points) > 100 {
			break
		}
	}
	if len(points) == 0 || len(points) > 100 {
		return "", errors.New("图表需1–100个有效数值点")
	}
	numeric := make([]float64, len(points))
	for i, p := range points {
		v, err := strconv.ParseFloat(strings.TrimSpace(p.label), 64)
		if kind == "scatter" && (err != nil || math.IsNaN(v) || math.IsInf(v, 0)) {
			return "", errors.New("散点图X列必须为数值")
		}
		numeric[i] = v
	}
	low, high := 0.0, 0.0
	for _, p := range points {
		low = math.Min(low, p.value)
		high = math.Max(high, p.value)
	}
	rangeV := math.Max(high-low, 1e-9)
	yy := func(v float64) float64 { return 320.0 - 260.0*(v-low)/rangeV }
	xmin, xmax := math.Inf(1), math.Inf(-1)
	for _, v := range numeric {
		xmin = math.Min(xmin, v)
		xmax = math.Max(xmax, v)
	}
	xx := func(i int) float64 {
		if kind == "scatter" {
			return 60.0 + 600.0*(numeric[i]-xmin)/math.Max(xmax-xmin, 1e-9)
		}
		return 60.0 + 600.0*(float64(i)+0.5)/float64(len(points))
	}
	var svg strings.Builder
	fmt.Fprintf(&svg, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"720\" height=\"400\" viewBox=\"0 0 720 400\" role=\"img\" aria-label=\"数据图表\"><rect width=\"720\" height=\"400\" fill=\"#eff6ff\"/><g font-family=\"sans-serif\" font-size=\"12\" fill=\"#243650\"><path d=\"M60 40V320H680\" fill=\"none\" stroke=\"#8da8ca\"/><text x=\"8\" y=\"60\">%.3f</text><text x=\"8\" y=\"320\">%.3f</text>", high, low)
	if kind == "line" {
		coords := make([]string, len(points))
		for i, p := range points {
			coords[i] = fmt.Sprintf("%.2f,%.2f", xx(i), yy(p.value))
		}
		fmt.Fprintf(&svg, "<polyline fill=\"none\" stroke=\"#2875d5\" stroke-width=\"3\" points=\"%s\"/>", strings.Join(coords, " "))
	}
	for i, p := range points {
		cx, cy := xx(i), yy(p.value)
		if kind == "bar" {
			width := 480.0 / float64(len(points))
			fmt.Fprintf(&svg, "<rect x=\"%.2f\" y=\"%.2f\" width=\"%.2f\" height=\"%.2f\" fill=\"#2875d5\"><title>%s: %s</title></rect>",
				cx-width/2, math.Min(cy, yy(0)), width, math.Abs(yy(0)-cy),
				personalCtxXMLEscape(p.label), personalCtxFloatDisplay(p.value))
		} else {
			fmt.Fprintf(&svg, "<circle cx=\"%.2f\" cy=\"%.2f\" r=\"4\" fill=\"#2875d5\"><title>%s: %s</title></circle>",
				cx, cy, personalCtxXMLEscape(p.label), personalCtxFloatDisplay(p.value))
		}
		if len(points) <= 20 {
			fmt.Fprintf(&svg, "<text x=\"%.2f\" y=\"345\" text-anchor=\"middle\">%s</text>",
				cx, personalCtxXMLEscape(personalCtxTakeChars(p.label, 12)))
		}
	}
	svg.WriteString("</g></svg>")
	return svg.String(), nil
}

// ---------- action 接线 ----------

func (s *ecosystemService) personalCtxResearchAction(name string, raw json.RawMessage) (any, bool, error) {
	switch name {
	case "search_references":
		var in struct {
			Query string `json:"query"`
			Kind  string `json:"kind"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		refs, err := personalCtxSearch(context.Background(), in.Query, in.Kind)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "citations": refs, "count": len(refs)}, true, nil
	case "read_reference_source":
		var in struct {
			URL string `json:"url"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		citation, err := personalCtxSource(context.Background(), in.URL)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "citation": citation}, true, nil
	case "query_bibtex":
		var in struct {
			Citations []personalCtxCitation `json:"citations"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "bibtex": personalCtxBibtex(in.Citations)}, true, nil
	case "query_citation_target":
		var in struct {
			Citation personalCtxCitation `json:"citation"`
			Index    int                 `json:"index"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		target, err := personalCtxParagraphURL(in.Citation, in.Index)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true, "url": target}, true, nil
	case "query_data_analysis":
		var in struct {
			Rows   [][]string `json:"rows"`
			CSV    string     `json:"csv"`
			X      int        `json:"x"`
			Y      int        `json:"y"`
			Kind   string     `json:"kind"`
			Header bool       `json:"header"`
		}
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
		rows := in.Rows
		if in.CSV != "" {
			parsed, err := personalCtxParseCSV([]byte(in.CSV))
			if err != nil {
				return nil, true, err
			}
			rows = parsed
		}
		cells := 0
		for _, row := range rows {
			cells += len(row)
		}
		if cells > 100000 {
			return nil, true, errors.New("表格超过100000单元格")
		}
		kind := in.Kind
		if kind == "" {
			kind = "bar"
		}
		svg, err := personalCtxChart(rows, in.X, in.Y, kind, in.Header)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true,
			"stats": personalCtxColumnStats(rows, in.Y, in.Header), "svg": svg}, true, nil
	}
	return nil, false, nil
}
