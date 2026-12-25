package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentUploads(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "test.db"))
	const name = "团队/data.bin"
	var wg sync.WaitGroup
	var errs [2]error
	for i := range errs {
		wg.Go(func() { errs[i] = s.upload(name, []byte{byte(i)}, false) })
	}
	wg.Wait()
	winner := slices.Index(errs[:], nil)
	if winner < 0 || errs[1-winner] != errConflict {
		t.Fatalf("expected one success and one conflict, got %v", errs)
	}
	var buf bytes.Buffer
	if err := s.download(name, &buf); err != nil || !bytes.Equal(buf.Bytes(), []byte{byte(winner)}) {
		t.Fatalf("expected file %d, got %v, %v", winner, buf.Bytes(), err)
	}
}

func TestUploadHTTP(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s := testStore(t, db)
	handler := newHandler(s)
	request := func(method, target, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, target, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %.160s", method, target, w.Code, want, w.Body.String())
		}
		return w
	}
	upload := func(name, body string, want int) {
		t.Helper()
		request("POST", "/_/upload/团队?name="+url.QueryEscape(name), body, want)
	}
	const api = "/_/page/团队"
	read := func(target string) page {
		t.Helper()
		var p page
		if err := json.NewDecoder(request("GET", target, "", 200).Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	notes := map[string]string{"周会 #1.md": "# 会议记录\n\n**待办**", "README": "介绍", "空.txt": ""}
	files := map[string]string{
		"截图.png":  "\x89PNG\r\n\x1a\n",
		"资料.zip":  "PK\x05\x06" + strings.Repeat("\x00", 18),
		"raw.bin": strings.Repeat("a", 700) + "\x00b",
		"bad.txt": "abc\xff",
	}
	for name, data := range notes {
		upload(name, data, 201)
		upload(name, "\x00\x01", 409)
	}
	for name, data := range files {
		upload(name, data, 201)
		upload(name, "不会覆盖", 409)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	handler = newHandler(testStore(t, db))
	parent := read(api + "?version=0")
	if len(parent.Children) != len(notes) || len(parent.Files) != len(files) {
		t.Fatalf("unexpected children %q, files %q", parent.Children, parent.Files)
	}
	for name, data := range notes {
		target := api + "/" + url.PathEscape(name)
		p := read(target)
		if !slices.Contains(parent.Children, name) || p.Text != data || p.Version == 0 {
			t.Fatalf("missing or incorrect text page %q: %+v", name, p)
		}
		request("PUT", fmt.Sprintf("%s?version=%d", target, p.Version), "已修改", 200)
		if read(target).Text != "已修改" {
			t.Errorf("edit lost for %q", name)
		}
	}

	if p := read(api + "/raw.bin"); !p.File || p.Text != "" {
		t.Errorf("expected a download-only file: %+v", p)
	}
	request("PUT", api+"/raw.bin?version=0", "不能修改附件", 409)
	request("PUT", api+"/raw.bin/其他?version=0", "不能在附件下写入", 409)
	request("GET", "/_/file/团队/README", "", 404)
	// A generated Markdown filename must not collide with an uploaded name or directory.
	upload("README.md", "说明", 201)
	request("POST", "/_/upload/团队/README.md?name=图.bin", "\x00", 201)
	w := request("GET", "/团队.zip", "", 200)
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, f := range z.File {
		if seen[f.Name] {
			t.Fatalf("duplicate ZIP entry: %s", f.Name)
		}
		seen[f.Name] = true
	}
	if got, err := fs.ReadFile(z, "团队/周会 #1.md"); err != nil || string(got) != "已修改" {
		t.Fatalf("missing edited Markdown file: %q, %v", got, err)
	}
	for name, data := range files {
		w := request("GET", "/_/file/团队/"+url.PathEscape(name), "", 200)
		kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != name {
			t.Errorf("incorrect download header for %q: %v", name, w.Header())
		}
		if !slices.Contains(parent.Files, name) || w.Body.String() != data {
			t.Errorf("missing or incorrect download for %q", name)
		}
		if got, err := fs.ReadFile(z, "团队/"+name); err != nil || string(got) != data {
			t.Errorf("incorrect archive entry for %q: %v", name, err)
		}
	}
	for _, name := range []string{"", "../test", "dir/file", "dir\\file"} {
		upload(name, "test", 400)
	}
	upload("large.txt", strings.Repeat("x", (1<<20)+1), 413)
	large := httptest.NewRequest("POST", "/_/upload/团队?name=large.bin", nil)
	large.ContentLength = maxUploadSize + 1
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, large)
	if rec.Code != 413 {
		t.Fatalf("oversize file: got %d, want 413", rec.Code)
	}
	request("PUT", api+"/原有页面?version=0", "保留原笔记", 200)
	upload("原有页面", "新内容", 409)
	if p := read(api + "/原有页面"); p.Text != "保留原笔记" {
		t.Fatal("upload replaced an existing page")
	}
}

func TestUploadedText(t *testing.T) {
	for _, tc := range []struct {
		input string
		text  string
		ok    bool
	}{
		{"\xef\xbb\xbf# 中文", "# 中文", true},
		{"\xff\xfe#\x00 \x00\x2d\x4e", "# 中", true},
		{"\xfe\xff\x00#\x00 \x4e\x2d", "# 中", true},
		{"\xff\xfe\x00\xd8", "", false},
		{"%PDF-1.7\n", "", false},
		{"hello\x00", "", false},
	} {
		text, ok := uploadedText([]byte(tc.input))
		if ok != tc.ok || string(text) != tc.text {
			t.Errorf("uploadedText(%q) = %q, %v", tc.input, text, ok)
		}
	}
}
