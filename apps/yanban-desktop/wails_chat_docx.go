package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"
)

const maxDocxBytes = 4 << 20
const maxDocxXML = 1 << 20

func wordNS(s string) bool {
	return s == "http://schemas.openxmlformats.org/wordprocessingml/2006/main" || s == "http://purl.oclc.org/ooxml/wordprocessingml/main"
}
func docxText(data []byte) (string, error) {
	if len(data) == 0 || len(data) > maxDocxBytes {
		return "", errors.New("invalid DOCX size")
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) > 1024 {
		return "", errors.New("invalid DOCX archive")
	}
	var part *zip.File
	for _, f := range z.File {
		if f.Name == "word/document.xml" {
			if part != nil {
				return "", errors.New("duplicate DOCX main part")
			}
			part = f
		}
	}
	if part == nil || part.UncompressedSize64 > maxDocxXML {
		return "", errors.New("invalid DOCX main part")
	}
	r, e := part.Open()
	if e != nil {
		return "", e
	}
	defer r.Close()
	raw, e := io.ReadAll(io.LimitReader(r, maxDocxXML+1))
	if e != nil || len(raw) > maxDocxXML {
		return "", errors.New("invalid DOCX XML size")
	}
	d := xml.NewDecoder(bytes.NewReader(raw))
	var out strings.Builder
	depth, body, textDepth := 0, 0, 0
	seenBody := false
	for {
		token, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return "", errors.New("invalid DOCX XML")
		}
		switch t := token.(type) {
		case xml.Directive:
			return "", errors.New("unsupported DOCX XML directive")
		case xml.StartElement:
			depth++
			if depth > 128 {
				return "", errors.New("DOCX XML nesting exceeds limit")
			}
			if depth == 1 && (!wordNS(t.Name.Space) || t.Name.Local != "document") {
				return "", errors.New("invalid Word document root")
			}
			if depth == 2 && wordNS(t.Name.Space) && t.Name.Local == "body" {
				if seenBody {
					return "", errors.New("duplicate body")
				}
				seenBody = true
				body = depth
			}
			if body == 0 || !wordNS(t.Name.Space) {
				break
			}
			switch t.Name.Local {
			case "t":
				textDepth = depth
			case "tab":
				out.WriteByte('\t')
			case "br", "cr":
				out.WriteByte('\n')
			}
		case xml.CharData:
			if body != 0 && textDepth > 0 && depth == textDepth {
				out.Write(t)
			}
		case xml.EndElement:
			if wordNS(t.Name.Space) && body != 0 && t.Name.Local == "p" {
				out.WriteByte('\n')
			}
			if textDepth == depth {
				textDepth = 0
			}
			if body == depth {
				body = 0
			}
			depth--
		}
		if out.Len() > 6000 {
			return "", errors.New("extracted Word text is too long")
		}
	}
	text := strings.TrimSpace(out.String())
	if !seenBody || depth != 0 || text == "" {
		return "", errors.New("Word body has no readable text")
	}
	return text, nil
}
func chatDocx(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/chat-docx" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/octet-stream" {
			http.Error(w, "POST binary required", 405)
			return
		}
		data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDocxBytes))
		if e != nil {
			http.Error(w, "Word attachment too large", 413)
			return
		}
		t, e := docxText(data)
		if e != nil {
			http.Error(w, "Word attachment could not be read", 422)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": t})
	})
}
