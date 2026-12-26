package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const wordFixtureBody = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Research &amp; notes</w:t></w:r></w:p><w:p><w:r><w:t>Second</w:t><w:tab/><w:t>row</w:t></w:r></w:p></w:body></w:document>`

func wordFixtureZip(parts ...string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, p := range parts {
		f, _ := z.Create("word/document.xml")
		_, _ = f.Write([]byte(p))
	}
	_ = z.Close()
	return b.Bytes()
}
func TestChatDocxBodyOnlyAndFailure(t *testing.T) {
	text, e := docxText(wordFixtureZip(wordFixtureBody))
	if e != nil || text != "Research & notes\nSecond\trow" {
		t.Fatal(text, e)
	}
	for _, bad := range [][]byte{[]byte("PK corrupt"), wordFixtureZip(wordFixtureBody, wordFixtureBody),
		wordFixtureZip("<!DOCTYPE doc>" + wordFixtureBody), wordFixtureZip(strings.Replace(wordFixtureBody, "Second", strings.Repeat("x", 7000), 1)),
		wordFixtureZip("<document><body><p>brief</p></body></document>")} {
		if _, e = docxText(bad); e == nil {
			t.Fatal("bad Word input accepted")
		}
	}
	h := chatDocx(http.NotFoundHandler())
	call := func(data []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/migration/chat-docx", bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/octet-stream")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call(wordFixtureZip(wordFixtureBody))
	var got map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["text"] != text {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call([]byte("broken")); w.Code != 422 {
		t.Fatal(w.Code)
	}
}
