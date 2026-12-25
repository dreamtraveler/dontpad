package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTP(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	handler := newHandler(s)
	request := func(method, target, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %.200s", method, target, w.Code, want, w.Body.String())
		}
		return w
	}

	for _, url := range []string{"/", "/team/会议", "/team/index.html"} {
		w := request("GET", url, "", 200)
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Body.Len() == 0 {
			t.Errorf("expected HTML at %s", url)
		}
	}

	const api = "/_/page/team/会议"
	const note = "# 会议记录\n\n**周五**"
	readPage := func(w *httptest.ResponseRecorder) page {
		t.Helper()
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := readPage(request("GET", api, "", 200)); p.Version != 0 || p.Text != "" {
		t.Fatalf("expected empty page, got %+v", p)
	}
	saved := readPage(request("PUT", api+"?version=0", note, 200))
	if saved.Version == 0 || saved.Text != note {
		t.Fatalf("unexpected save response: %+v", saved)
	}
	conflict := readPage(request("PUT", api+"?version=0", "另一份记录", 409))
	current := readPage(request("GET", api, "", 200))
	for _, p := range []page{conflict, current} {
		if p.Text != note || p.Version != saved.Version {
			t.Fatalf("expected saved page after conflict, got %+v", p)
		}
	}
	updated := readPage(request("PUT", fmt.Sprintf("%s?version=%d", api, saved.Version), "周六", 200))
	if updated.Version <= saved.Version || updated.Text != "周六" {
		t.Fatalf("unexpected update response: %+v", updated)
	}
	if p := readPage(request("GET", "/_/page/team", "", 200)); len(p.Children) != 1 || p.Children[0] != "会议" {
		t.Fatalf("unexpected subpages: %v", p.Children)
	}

	if p := readPage(request("GET", "/_/page/team?version=0", "", 200)); len(p.Children) != 1 {
		t.Fatalf("missing child after poll: %v", p)
	}
	if p := readPage(request("GET", fmt.Sprintf("%s?version=%d", api, saved.Version), "", 200)); p.Text != updated.Text {
		t.Fatalf("poll missed updated page: %+v", p)
	}

	w := request("GET", "/team.zip", "", 200)
	if !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Error("expected a downloadable archive")
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "team/会议.md" {
		t.Fatalf("expected an archive containing team/会议.md, got %v, %v", z, err)
	}

	md := "| 表头 |\n| --- |\n| 内容 |\n\n<script>alert(1)</script>"
	html := request("POST", "/_/preview", md, 200).Body.String()
	if !strings.Contains(html, "<table>") || !strings.Contains(html, "内容") || strings.Contains(html, "<script") {
		t.Errorf("unexpected Markdown output: %s", html)
	}
	request("GET", "/_/page/team/%2e%2e/test", "", 400)
	request("GET", "/_/page/team%5Ctest", "", 400)
	request("PUT", api, "没有版本", 400)
	request("PUT", api+"?version=0", "\xff", 400)
	request("PUT", api+"?version=0", strings.Repeat("x", (1<<20)+1), 413)
}
