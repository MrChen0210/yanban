package main

// IMAP 收件箱读取（list_emails / read_email）：
// 支持 QQ 邮箱、腾讯企业邮箱（imap.exmail.qq.com）、163/126（imap.163.com）等开启 SSL:993 的邮箱。
// 只用标准库 + golang.org/x/text（项目已有直接依赖）。正文使用 BODY.PEEK[] 读取，读取后显式打 \Seen。

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/transform"
)

type imapResponse struct {
	data string // 所有非字面量行拼接，字面量位置用 \x00LIT:<idx>\x00 代替
	lits [][]byte
}

type imapSession struct {
	conn   net.Conn
	br     *bufio.Reader
	tagNum int
	pass   string
	exists int
	box    string
	host   string
}

func (s *imapSession) close() {
	if s == nil || s.conn == nil {
		return
	}
	tag := fmt.Sprintf("x%d", s.tagNum+1)
	_, _ = io.WriteString(s.conn, tag+" LOGOUT\r\n")
	_ = s.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = s.br.ReadString('\n')
	_ = s.conn.Close()
}

func (s *imapSession) command(cmd string) (*imapResponse, error) {
	s.tagNum++
	tag := fmt.Sprintf("c%d", s.tagNum)
	_ = s.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(s.conn, tag+" "+cmd+"\r\n"); err != nil {
		return nil, err
	}
	out := &imapResponse{}
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		line, err := s.br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		// Literal suffix {n}
		n := 0
		hasLit := false
		if strings.HasSuffix(line, "}") {
			if idx := strings.LastIndex(line, "{"); idx >= 0 && idx < len(line)-2 {
				if v, e := strconv.Atoi(line[idx+1 : len(line)-1]); e == nil && v >= 0 && v <= 8<<20 {
					n, hasLit = v, true
					line = line[:idx]
				}
			}
		}
		if hasLit {
			b.WriteString(line)
			b.WriteString("\x00LIT:" + strconv.Itoa(len(out.lits)) + "\x00")
			b.WriteByte('\n')
			buf := make([]byte, n)
			if n > 0 {
				if _, err = io.ReadFull(s.br, buf); err != nil {
					return nil, err
				}
			}
			out.lits = append(out.lits, buf)
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.HasPrefix(line, tag+" ") {
			out.data = b.String()
			rest := strings.TrimSpace(strings.TrimPrefix(line, tag+" "))
			if strings.HasPrefix(strings.ToUpper(rest), "OK") {
				return out, nil
			}
			msg := strings.TrimSpace(rest[2:])
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(rest)), "NO") {
				msg = strings.TrimSpace(rest[2:])
			}
			return out, &imapCommandError{msg: connectorTruncate(connectorRedact(msg, s.pass), 200)}
		}
	}
	return nil, errors.New("IMAP 响应行数过多")
}

type imapCommandError struct{ msg string }

func (e *imapCommandError) Error() string { return e.msg }

func openIMAPSession(s *connectorStore, st connectorState, creds map[string]string, mailbox string) (*imapSession, error) {
	user := strings.TrimSpace(st.Values["email"])
	pass := creds["auth_code"]
	if user == "" || pass == "" {
		return nil, connectorToolFail("pending_authorization", "邮箱缺少地址或授权码", "在连接器配置中填写 email 与 auth_code 后重试")
	}
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if strings.IndexFunc(mailbox, unicode.IsControl) >= 0 || len(mailbox) > 200 {
		return nil, connectorToolFail("invalid_args", "mailbox 参数不合法", "使用 INBOX 或其他邮箱文件夹名")
	}
	qUser, e := imapQuote(user)
	if e != nil {
		return nil, connectorToolFail("invalid_config", e.Error(), "检查 email 配置")
	}
	qPass, e := imapQuote(pass)
	if e != nil {
		return nil, connectorToolFail("invalid_config", e.Error(), "检查邮箱授权码")
	}
	qBox, _ := imapQuote(mailbox)
	host := strings.TrimSpace(st.Values["imap_host"])
	if host == "" {
		host = "imap.qq.com"
	}
	addr, hostOnly := connectorHostPort(host, "993")
	var conn net.Conn
	if s.imapDial != nil {
		conn, e = s.imapDial(host)
	} else {
		conn, e = s.dialConnectorTLS(addr, hostOnly)
	}
	if e != nil || conn == nil {
		if e == nil {
			e = errors.New("empty connection")
		}
		return nil, connectorToolFail("network_error", "无法连接 IMAP 服务器 "+addr+"："+connectorRedact(e.Error(), pass), "检查网络或 imap_host 配置后重试")
	}
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	br := bufio.NewReader(conn)
	greeting, e := br.ReadString('\n')
	if e != nil || !strings.HasPrefix(greeting, "* OK") {
		_ = conn.Close()
		return nil, connectorToolFail("imap_error", "IMAP 服务器问候异常："+connectorTruncate(strings.TrimSpace(connectorRedact(greeting, pass)), 160), "检查 imap_host 与网络")
	}
	sess := &imapSession{conn: conn, br: br, tagNum: 10, pass: pass, box: mailbox, host: addr}
	if _, err := sess.command("LOGIN "+qUser+" "+qPass); err != nil {
		_ = conn.Close()
		return nil, connectorToolFail("imap_auth_failed", "IMAP 登录失败（请检查邮箱授权码）："+err.Error(), "确认邮箱已开启 IMAP/SMTP 服务并使用授权码（非登录密码）")
	}
	r, err := sess.command("SELECT " + qBox)
	if err != nil {
		_ = conn.Close()
		return nil, connectorToolFail("imap_error", "IMAP 打开文件夹失败："+err.Error(), "检查 mailbox 名称是否存在")
	}
	for _, ln := range strings.Split(r.data, "\n") {
		var n int
		if _, e := fmt.Sscanf(ln, "* %d EXISTS", &n); e == nil && n >= 0 {
			sess.exists = n
		}
	}
	return sess, nil
}

func decodeCharsetBytes(b []byte, charset string) string {
	r, err := decodeCharsetStream(bytes.NewReader(b), charset)
	if err != nil {
		return strings.ToValidUTF8(string(b), "")
	}
	out, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return strings.ToValidUTF8(string(out), "")
	}
	return strings.ToValidUTF8(string(out), "")
}

func decodeCharsetStream(r io.Reader, charset string) (io.Reader, error) {
	cs := strings.ToLower(strings.Trim(strings.TrimSpace(charset), `"`))
	if cs == "" || cs == "us-ascii" || cs == "ascii" || cs == "utf-8" || cs == "utf8" {
		return transform.NewReader(r, transform.Nop), nil
	}
	enc, err := ianaindex.IANA.Encoding(cs)
	if err != nil || enc == nil {
		return transform.NewReader(r, transform.Nop), nil
	}
	return transform.NewReader(r, enc.NewDecoder()), nil
}

var mimeWordDecoder = mime.WordDecoder{CharsetReader: func(charset string, r io.Reader) (io.Reader, error) {
	return decodeCharsetStream(r, charset)
}}

func decodeMimeHeader(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if s, err := mimeWordDecoder.DecodeHeader(v); err == nil {
		return s
	}
	return v
}

func decodeTransferBody(raw []byte, cte string) []byte {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "base64":
		clean := strings.Join(strings.Fields(string(raw)), "")
		b, err := base64.StdEncoding.DecodeString(clean)
		if err == nil {
			return b
		}
		// 容错忽略非法字符
		dec := base64.NewDecoder(base64.StdEncoding, strings.NewReader(clean))
		b, _ = io.ReadAll(dec)
		return b
	case "quoted-printable":
		b, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
		if err == nil {
			return b
		}
		return raw
	default:
		return raw
	}
}

func headerCharset(ct string) string {
	_, params, err := mime.ParseMediaType(ct)
	if err == nil && params["charset"] != "" {
		return params["charset"]
	}
	return "utf-8"
}

func walkMIMEMessage(hdr mail.Header, body []byte, textBuf, htmlBuf *strings.Builder, atts *[]map[string]any, depth int) {
	if depth > 8 {
		return
	}
	ct := hdr.Get("Content-Type")
	if ct == "" {
		ct = "text/plain; charset=utf-8"
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		mt = "text/plain"
	}
	mt = strings.ToLower(mt)
	cte := hdr.Get("Content-Transfer-Encoding")
	disp := strings.ToLower(hdr.Get("Content-Disposition"))
	filename := ""
	if _, dp, derr := mime.ParseMediaType(hdr.Get("Content-Disposition")); derr == nil && dp["filename"] != "" {
		filename = decodeMimeHeader(dp["filename"])
	}
	if fn := params["name"]; fn != "" && filename == "" {
		filename = decodeMimeHeader(fn)
	}
	if strings.HasPrefix(disp, "attachment") {
		if filename == "" {
			filename = "attachment.bin"
		}
		if len(*atts) < 20 {
			*atts = append(*atts, map[string]any{"name": filename, "type": mt})
		}
		return
	}
	if strings.HasPrefix(mt, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return
		}
		mr := multipart.NewReader(bytes.NewReader(body), boundary)
		for i := 0; i < 40; i++ {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			pb, _ := io.ReadAll(io.LimitReader(part, 4<<20))
			ph := mail.Header(part.Header)
			// 标准库 NextPart 已解码 quoted-printable 并移除对应 CTE 头，其余 CTE 递归内处理。
			walkMIMEMessage(ph, pb, textBuf, htmlBuf, atts, depth+1)
		}
		return
	}
	decoded := decodeTransferBody(body, cte)
	switch mt {
	case "text/plain":
		textBuf.WriteString(decodeCharsetBytes(decoded, headerCharset(ct)))
		textBuf.WriteString("\n")
	case "text/html":
		htmlBuf.WriteString(decodeCharsetBytes(decoded, headerCharset(ct)))
	}
}

var (
	reIMAPUID     = regexp.MustCompile(`\bUID\s+(\d+)\b`)
	reIMAPFetchLn = regexp.MustCompile(`(?m)^\* (\d+) FETCH`)
	reIMAPLitRef  = regexp.MustCompile(`\x00LIT:(\d+)\x00`)
	reIMAPFlags   = regexp.MustCompile(`\bFLAGS \(([^)]*)\)`)
)

func extractBlockLiteral(blk string, lits [][]byte) []byte {
	m := reIMAPLitRef.FindStringSubmatchIndex(blk)
	if m == nil {
		return nil
	}
	idx, _ := strconv.Atoi(blk[m[2]:m[3]])
	if idx < 0 || idx >= len(lits) {
		return nil
	}
	return lits[idx]
}

func (s *imapSession) listEmails(args map[string]any) (any, error) {
	limit := intArgDefault(args["limit"], 20)
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	offset := intArgDefault(args["offset"], 0)
	if offset < 0 {
		offset = 0
	}
	kw := strings.ToLower(strings.TrimSpace(connectorStringArg(args, "keyword", "query")))
	unreadOnly := args["unread_only"] == true || args["unread_only"] == "true"

	// 未读数（SEARCH UNSEEN）
	unreadCount := 0
	if ur, err := s.command("UID SEARCH UNSEEN"); err == nil {
		for _, m := range regexp.MustCompile(`(?m)^\* SEARCH (.*)$`).FindAllStringSubmatch(ur.data, -1) {
			fields := strings.Fields(m[1])
			for _, f := range fields {
				if _, e := strconv.Atoi(f); e == nil {
					unreadCount++
				}
			}
		}
	}

	items := []map[string]any{}
	if s.exists > 0 {
		endSeq := s.exists - offset
		fetchCount := limit
		if kw != "" {
			fetchCount = limit * 5
			if fetchCount > 150 {
				fetchCount = 150
			}
		}
		startSeq := endSeq - fetchCount + 1
		if startSeq < 1 {
			startSeq = 1
		}
		if endSeq >= startSeq {
			rng := fmt.Sprintf("%d:%d", startSeq, endSeq)
			resp, err := s.command("FETCH " + rng + " (UID FLAGS BODY.PEEK[HEADER.FIELDS (FROM TO SUBJECT DATE)])")
			if err != nil {
				return nil, connectorToolFail("imap_error", "读取收件箱列表失败："+err.Error(), "稍后重试或检查邮箱网络")
			}
			// 按每个 * <seq> FETCH 位置切分（保留起始序列号）
			matches := reIMAPFetchLn.FindAllStringSubmatchIndex(resp.data, -1)
			for mi, loc := range matches {
				seq, _ := strconv.Atoi(resp.data[loc[2]:loc[3]])
				end := len(resp.data)
				if mi+1 < len(matches) {
					end = matches[mi+1][0]
				}
				blk := resp.data[loc[1]:end]
				uidM := reIMAPUID.FindStringSubmatch(blk)
				uid := ""
				if len(uidM) > 1 {
					uid = uidM[1]
				}
				readFlag := false
				if fm := reIMAPFlags.FindStringSubmatch(blk); len(fm) > 1 {
					readFlag = strings.Contains(fm[1], `\Seen`)
				}
				subject, from, to, dateStr, ts := "", "", "", "", int64(0)
				if hdrBytes := extractBlockLiteral(blk, resp.lits); len(hdrBytes) > 0 {
					if m, e := mail.ReadMessage(bytes.NewReader(hdrBytes)); e == nil {
						subject = decodeMimeHeader(m.Header.Get("Subject"))
						from = formatDecodedAddresses(m.Header.Get("From"))
						to = formatDecodedAddresses(m.Header.Get("To"))
						dateStr = m.Header.Get("Date")
						if t, e := m.Header.Date(); e == nil {
							ts = t.UnixMilli()
							dateStr = t.Format(time.RFC3339)
						}
					}
				}
				if unreadOnly && readFlag {
					continue
				}
				if kw != "" && !strings.Contains(strings.ToLower(subject+" "+from), kw) {
					continue
				}
				items = append(items, map[string]any{
					"id": uid, "uid": uid, "seq": seq, "from": from, "to": to,
					"subject": subject, "snippet": "", "date": dateStr, "receivedAtMs": ts,
					"read": readFlag, "attachmentCount": 0, "hasHtml": false,
				})
			}
		}
	}
	// 新邮件在前（IMAP 序号越大越新）
	for l, r := 0, len(items)-1; l < r; l, r = l+1, r-1 {
		items[l], items[r] = items[r], items[l]
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return map[string]any{"mailbox": s.box, "total": s.exists, "unread": unreadCount, "count": len(items), "items": items}, nil
}

func intArgDefault(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		if x, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return x
		}
	}
	return def
}

func formatDecodedAddresses(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	decoded := decodeMimeHeader(raw)
	if list, err := mail.ParseAddressList(decoded); err == nil && len(list) > 0 {
		parts := make([]string, 0, len(list))
		for _, a := range list {
			if a.Name != "" {
				parts = append(parts, a.Name+" <"+a.Address+">")
			} else {
				parts = append(parts, a.Address)
			}
		}
		return strings.Join(parts, ", ")
	}
	return decoded
}

func (s *imapSession) readEmail(uid string, markSeen bool) (any, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil, connectorToolFail("invalid_args", "缺少邮件 uid/id", "先调用 list_emails 获取邮件 uid")
	}
	for _, r := range uid {
		if r < '0' || r > '9' {
			return nil, connectorToolFail("invalid_args", "邮件 uid 必须是纯数字", "传入 list_emails 返回的 uid")
		}
	}
	resp, err := s.command("UID FETCH " + uid + " (FLAGS BODY.PEEK[])")
	if err != nil {
		return nil, connectorToolFail("imap_error", "读取邮件失败："+err.Error(), "检查邮件是否已被删除")
	}
	raw := extractBlockLiteral(resp.data, resp.lits)
	if len(raw) == 0 {
		return nil, connectorToolFail("not_found", "未找到该邮件或正文为空", "刷新收件箱列表后重试")
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, connectorToolFail("imap_error", "解析邮件头失败："+err.Error(), "稍后重试")
	}
	var tb, hb strings.Builder
	atts := []map[string]any{}
	bodyBytes, _ := io.ReadAll(io.LimitReader(m.Body, 8<<20))
	walkMIMEMessage(m.Header, bodyBytes, &tb, &hb, &atts, 0)
	ts := int64(0)
	dateStr := m.Header.Get("Date")
	if t, e := m.Header.Date(); e == nil {
		ts = t.UnixMilli()
		dateStr = t.Format(time.RFC3339)
	}
	if markSeen {
		_, _ = s.command("UID STORE " + uid + " +FLAGS (\\Seen)")
	}
	text := tb.String()
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	return map[string]any{
		"item": map[string]any{
			"id": uid, "uid": uid, "from": formatDecodedAddresses(m.Header.Get("From")),
			"to": formatDecodedAddresses(m.Header.Get("To")), "subject": decodeMimeHeader(m.Header.Get("Subject")),
			"text": text, "html": hb.String(), "attachments": atts,
			"receivedAtMs": ts, "date": dateStr, "read": true,
		},
	}, nil
}

func (s *connectorStore) callIMAPReceiveTool(st connectorState, creds map[string]string, tool string, args map[string]any) (any, error) {
	mailbox := connectorStringArg(args, "mailbox", "folder")
	sess, err := openIMAPSession(s, st, creds, mailbox)
	if err != nil {
		return nil, err
	}
	defer sess.close()
	switch tool {
	case "list_emails", "list", "inbox", "search_emails", "search_mail", "search":
		return sess.listEmails(args)
	case "read_email", "read", "get_email":
		uid := strings.TrimSpace(connectorStringArg(args, "uid", "id"))
		return sess.readEmail(uid, true)
	default:
		return nil, connectorToolFail("unsupported_tool", "不支持的 IMAP 收信工具 "+tool, "可用收信工具：list_emails、read_email")
	}
}
