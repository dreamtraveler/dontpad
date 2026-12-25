package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"testing"
)

func testStore(t *testing.T, file string) *store {
	t.Helper()
	s, err := openStore(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStoreVersions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notes.db")
	s := testStore(t, file)
	empty, err := s.read("team")
	if err != nil || empty.Text != "" || empty.Version != 0 || empty.Children == nil {
		t.Fatalf("empty page: %+v, %v", empty, err)
	}
	p, err := s.save("team", "第一版", 0)
	if err != nil || p.Version == 0 {
		t.Fatalf("create: %+v, %v", p, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, file)
	got, err := s.read("team")
	if err != nil || got.Version != p.Version || got.Text != "第一版" {
		t.Fatalf("reopen: %+v, %v", got, err)
	}
	retry, err := s.save("team", "第一版", 0)
	if err != nil || retry.Version != p.Version {
		t.Fatalf("retry: %+v, %v", retry, err)
	}
	cleared, err := s.save("team", "", p.Version)
	if err != nil || cleared.Text != "" || cleared.Version != 0 {
		t.Fatalf("clear: %+v, %v", cleared, err)
	}
	newPage, err := s.save("team", "新页面", 0)
	if err != nil || newPage.Version == p.Version {
		t.Fatalf("recreate: %+v, %v", newPage, err)
	}
	current, err := s.save("team", "迟到的旧编辑", p.Version)
	if !errors.Is(err, errConflict) || current.Text != "新页面" || current.Version != newPage.Version {
		t.Fatalf("stale write: %+v, %v", current, err)
	}
}

func TestConcurrentSaves(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "notes.db"))
	results := make(chan error, 2)
	for _, text := range []string{"one", "two"} {
		go func() {
			_, err := s.save("shared", text, 0)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && b == errConflict || b == nil && a == errConflict) {
		t.Fatalf("expected one successful write and one conflict, got %v and %v", a, b)
	}
}

func TestChildrenAndExport(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "notes.db"))
	for key, text := range map[string]string{
		"folder/team":          "# 工作",
		"folder/team/a":        "A",
		"folder/team/a-b":      "A-B",
		"folder/team/a/nested": "AA",
		"folder/team/资料/星期一":   "B",
		"folder/team2":         "unrelated",
	} {
		if _, err := s.save(key, text, 0); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.read("folder/team")
	if err != nil || !slices.Equal(p.Children, []string{"a", "a-b", "资料"}) {
		t.Fatalf("children: %+v, %v", p, err)
	}
	var buf bytes.Buffer
	if err := s.export(&buf, "folder/team"); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		got[f.Name] = string(data)
	}
	want := map[string]string{
		"team.md": "# 工作", "team/a.md": "A", "team/a-b.md": "A-B",
		"team/a/nested.md": "AA", "team/资料/星期一.md": "B",
	}
	if !maps.Equal(got, want) || len(z.File) != len(want) {
		t.Fatalf("export: %v", got)
	}
	cleared, err := s.save("folder/team", "", p.Version)
	if err != nil || !slices.Equal(cleared.Children, p.Children) {
		t.Fatalf("clear parent: %+v, %v", cleared, err)
	}
}
