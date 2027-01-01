package main

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQQMailIMAPListAndReadRealProtocolMock(t *testing.T) {
	hdr1 := "From: Alice <alice@example.com>\r\nTo: me@qq.com\r\nSubject: Ordinary update\r\nDate: Fri, 01 Jan 2027 10:00:00 +0800\r\n\r\n"
	subj2 := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("来自外部合作方的回信")) + "?="
	hdr2 := "From: =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("张三")) + "?= <bob@example.com>\r\nTo: me@qq.com\r\nSubject: " + subj2 + "\r\nDate: Fri, 01 Jan 2027 11:30:00 +0800\r\n\r\n"

	textPart := "你好，这是收到的正文内容。"
	textB64 := base64.StdEncoding.EncodeToString([]byte(textPart))
	htmlQP := "<p>HTML body =E6=AD=A3=E6=96=87</p>"
	fullMsg := "From: =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("张三")) + "?= <bob@example.com>\r\n" +
		"To: me@qq.com\r\nSubject: " + subj2 + "\r\nDate: Fri, 01 Jan 2027 11:30:00 +0800\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"BOUND42\"\r\n\r\n--BOUND42\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + textB64 + "\r\n" +
		"--BOUND42\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n" + htmlQP + "\r\n" +
		"--BOUND42\r\nContent-Type: text/plain; name=\"note.txt\"\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		base64.StdEncoding.EncodeToString([]byte("attachment data")) + "\r\n--BOUND42--\r\n"

	imapAddr := localTLSListener(t, func(c net.Conn) {
		defer c.Close()
		br := bufio.NewReader(c)
		fmt.Fprint(c, "* OK fixture IMAP ready\r\n")
		for {
			line, e := br.ReadString('\n')
			if e != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			tag := strings.SplitN(line, " ", 2)[0]
			switch {
			case strings.Contains(line, " LOGIN "):
				fmt.Fprint(c, tag+" OK LOGIN completed\r\n")
			case strings.HasPrefix(line, tag+" SELECT "):
				fmt.Fprint(c, "* 2 EXISTS\r\n* 1 RECENT\r\n")
				fmt.Fprint(c, tag+" OK [READ-WRITE] SELECT completed\r\n")
			case strings.Contains(line, "UID SEARCH UNSEEN"):
				fmt.Fprint(c, "* SEARCH 2\r\n"+tag+" OK SEARCH done\r\n")
			case strings.Contains(line, "BODY.PEEK[HEADER.FIELDS"):
				sendImapBlock := func(seq int, uid int, hdr string, flags string) {
					fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s) BODY[HEADER.FIELDS (FROM TO SUBJECT DATE)] {%d}\r\n", seq, uid, flags, len(hdr))
					fmt.Fprint(c, hdr)
					fmt.Fprint(c, "\r\n)\r\n")
				}
				sendImapBlock(1, 101, hdr1, `\Seen`)
				sendImapBlock(2, 102, hdr2, ``)
				fmt.Fprint(c, tag+" OK FETCH completed\r\n")
			case strings.Contains(line, "UID FETCH 102 (FLAGS BODY.PEEK[])") || strings.Contains(line, "UID FETCH 102"):
				fmt.Fprintf(c, "* 2 FETCH (UID 102 FLAGS () BODY[] {%d}\r\n", len(fullMsg))
				fmt.Fprint(c, fullMsg)
				fmt.Fprint(c, "\r\n)\r\n"+tag+" OK FETCH done\r\n")
			case strings.Contains(line, "UID STORE"):
				fmt.Fprint(c, tag+" OK STORE done\r\n")
			case strings.Contains(line, " LOGOUT"):
				fmt.Fprint(c, "* BYE\r\n" + tag + " OK LOGOUT done\r\n")
				return
			default:
				fmt.Fprint(c, tag+" BAD unknown cmd\r\n")
			}
		}
	})

	imapDial := func(string) (net.Conn, error) {
		raw, e := net.DialTimeout("tcp", imapAddr, 5*time.Second)
		if e != nil {
			return nil, e
		}
		tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
		if e := tc.Handshake(); e != nil {
			raw.Close()
			return nil, e
		}
		return tc, nil
	}
	s := &connectorStore{path: filepath.Join(t.TempDir(), "connectors-state.json"), getenv: func(string) string { return "" }, imapDial: imapDial}

	if w := connectorCall(t, s, `{"action":"configure","id":"qq-mail","values":{"email":"me@qq.com","auth_code":"auth-code-123","imap_host":"imap.qq.com","smtp_host":"smtp.qq.com"}}`); w.Code != 200 {
		t.Fatalf("configure failed: %s", w.Body.String())
	}
	_ = connectorCall(t, s, `{"action":"toggle","id":"qq-mail","enabled":true}`)

	listOut, err := s.executeTool(t.Context(), "qq-mail", "list_emails", jsonRaw(`{"limit":20}`))
	if err != nil || listOut["status"] != "executed" {
		t.Fatalf("list_emails failed: err=%v out=%#v", err, listOut)
	}
	res, ok := listOut["result"].(map[string]any)
	if !ok || res["total"] != 2 || res["unread"] != 1 {
		t.Fatalf("unexpected list summary: %#v", listOut["result"])
	}
	bb, _ := json.Marshal(res["items"])
	var items []map[string]any
	_ = json.Unmarshal(bb, &items)
	if len(items) != 2 {
		// JSON map wrapper from executeTool keeps []map[string]any
		t.Fatalf("expected 2 items, got %T %#v", res["items"], res["items"])
	}
	// 最新邮件在前：uid 102 在前
	first := items[0]
	if first["uid"] != "102" || first["subject"] != "来自外部合作方的回信" || first["read"] != false {
		t.Fatalf("unexpected first item: %#v", first)
	}
	if !strings.Contains(first["from"].(string), "张三") {
		t.Fatalf("from not RFC2047 decoded: %v", first["from"])
	}

	readOut, err := s.executeTool(t.Context(), "qq-mail", "read_email", jsonRaw(`{"uid":"102"}`))
	if err != nil || readOut["status"] != "executed" {
		t.Fatalf("read_email failed: err=%v out=%#v", err, readOut)
	}
	rres, _ := readOut["result"].(map[string]any)
	item, _ := rres["item"].(map[string]any)
	if item == nil || !strings.Contains(item["text"].(string), textPart) {
		t.Fatalf("body text mismatch: %#v", rres)
	}
	if item["html"] == nil || !strings.Contains(item["html"].(string), "HTML") {
		t.Fatalf("html body missing: %#v", item["html"])
	}
	ab, _ := json.Marshal(item["attachments"])
	var atts []map[string]any
	_ = json.Unmarshal(ab, &atts)
	if len(atts) != 1 || atts[0]["name"] != "note.txt" {
		t.Fatalf("attachments mismatch: %#v", item["attachments"])
	}
}

func jsonRaw(s string) []byte { return []byte(s) }
