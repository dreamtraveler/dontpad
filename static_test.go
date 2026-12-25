package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestAttachmentStorage(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "notes.db")
	s := testStore(t, db)
	const name = "docs/资料/releases 1.bin"
	data := bytes.Repeat([]byte{0, 1, 2, 0xff}, 1<<20)
	if err := s.receiveUpload(name, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := s.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(pages).Get([]byte(name))
		meta, err := readAttachment(name, raw)
		if err != nil || len(raw) >= 512 || meta.Path != name || meta.Size != int64(len(data)) || meta.Name != "releases 1.bin" {
			t.Errorf("expected only metadata, got %d bytes, %+v, %v", len(raw), meta, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, db)
	var out bytes.Buffer
	if err := s.download(name, &out); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("download after reopening DB: %v", err)
	}
	// A path already used by a manually placed file must not be overwritten.
	existing := filepath.Join(dir, "uploads", "docs", "same.bin")
	if err := os.WriteFile(existing, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.upload("docs/same.bin", []byte{0}, false); !errors.Is(err, errConflict) {
		t.Fatalf("expected disk conflict, got %v", err)
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatalf("existing file changed: %q, %v", got, err)
	}
	if err := s.download("docs/same.bin", io.Discard); !errors.Is(err, errNoFile) {
		t.Fatalf("unexpected database entry after failed upload: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "uploads"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "docs" {
		t.Fatalf("unexpected storage layout: %+v, %v", entries, err)
	}
}

func TestStaticUploads(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, filepath.Join(dir, "notes.db"))
	handler := newHandler(s)
	request := func(method, target, body, byteRange string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	get := func(target string) *httptest.ResponseRecorder {
		return request("GET", target, "", "")
	}
	const parent = "团队/周会"
	const image = "截图 #1.png"
	const png = "\x89PNG\r\n\x1a\n"
	const note = "说明.md"
	const static = "/uploads/" + parent + "/"
	root := filepath.Join(dir, "uploads")
	files := map[string]string{image: png, "资料.zip": "PK\x05\x06" + strings.Repeat("\x00", 18), note: "# 会议"}
	for name, data := range files {
		w := request("POST", "/_/upload/"+parent+"?name="+url.QueryEscape(name), data, "")
		if w.Code != 201 {
			t.Fatalf("upload %s: %d %s", name, w.Code, w.Body)
		}
		onDisk, err := os.ReadFile(filepath.Join(root, parent, name))
		link := parent + "/" + url.PathEscape(name)
		w = get("/uploads/" + link)
		if name == note {
			p, readErr := s.read(parent + "/" + note)
			if readErr != nil || p.Text != data || !os.IsNotExist(err) || w.Code < 400 {
				t.Errorf("text must stay in DB: page %q, read %v, disk %v, HTTP %d", p.Text, readErr, err, w.Code)
			}
			continue
		}
		if err != nil || string(onDisk) != data {
			t.Fatalf("wrong file on disk %s: %v", name, err)
		}
		if w.Code != 200 || w.Body.String() != data {
			t.Errorf("static response %s: %d %v", name, w.Code, w.Header())
		}
		if name == image && (w.Header().Get("Content-Type") != "image/png" || strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment")) {
			t.Errorf("expected inline PNG: %v", w.Header())
		}
		w = get("/_/file/" + link)
		kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if err != nil || kind != "attachment" || params["filename"] != name || w.Body.String() != data {
			t.Errorf("download %s: %d %v", name, w.Code, w.Header())
		}
	}
	target := static + url.PathEscape(image)
	if w := request("HEAD", target, "", ""); w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "8" {
		t.Errorf("HEAD: %d %v", w.Code, w.Header())
	}
	if w := request("GET", target, "", "bytes=1-3"); w.Code != 206 || w.Body.String() != "PNG" {
		t.Errorf("range: %d %q", w.Code, w.Body)
	}
	if w := get(static); w.Code < 400 {
		t.Errorf("directory listing returned %d", w.Code)
	}
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("public"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := get("/uploads/shared.txt"); w.Code != 200 || w.Body.String() != "public" {
		t.Errorf("static file outside DB: %d %q", w.Code, w.Body)
	}
	w := get("/团队.zip")
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if got, err := fs.ReadFile(z, parent+"/"+name); err != nil || string(got) != data {
			t.Errorf("archive entry %s: %v", name, err)
		}
	}
}
