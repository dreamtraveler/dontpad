package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"iter"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

var errConflict = errors.New("page version conflict")
var errNoFile = errors.New("attachment not found")
var pages = []byte("pages")

type page struct {
	Text     string   `json:"text"`
	Version  uint64   `json:"version"`
	Children []string `json:"children"`
	Files    []string `json:"files"`
	File     bool     `json:"file,omitempty"`
}

type store struct {
	*bolt.DB
	uploads *os.Root
}

func (s *store) Close() error {
	return errors.Join(s.DB.Close(), s.uploads.Close())
}

func openStore(file string) (*store, error) {
	db, err := bolt.Open(file, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(file), "uploads")
	if err := os.MkdirAll(dir, 0700); err != nil {
		db.Close()
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &store{DB: db, uploads: root}
	err = db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(pages)
		return err
	})
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// A positive version prefixes text. Zero prefixes attachment metadata.
const fileHeader uint64 = 0

func isFile(data []byte) bool {
	return len(data) >= 8 && binary.BigEndian.Uint64(data) == fileHeader
}

func decodePage(data []byte) (page, error) {
	if data == nil {
		return page{}, nil
	}
	if len(data) < 8 {
		return page{}, errors.New("invalid page record")
	}
	if isFile(data) {
		return page{File: true}, nil
	}
	return page{Version: binary.BigEndian.Uint64(data), Text: string(data[8:])}, nil
}

func descendants(b *bolt.Bucket, name string) iter.Seq2[string, []byte] {
	return func(yield func(string, []byte) bool) {
		prefix := []byte(name + "/")
		c := b.Cursor()
		for k, v := c.Seek(prefix); bytes.HasPrefix(k, prefix); k, v = c.Next() {
			if !yield(string(k[len(prefix):]), v) {
				return
			}
		}
	}
}

func loadPage(b *bolt.Bucket, name string) (page, error) {
	p, err := decodePage(b.Get([]byte(name)))
	if err != nil {
		return page{}, err
	}
	p.Children, p.Files = []string{}, []string{}
	seen := make(map[string]bool)
	for rel, data := range descendants(b, name) {
		child, _, nested := strings.Cut(rel, "/")
		if !nested && isFile(data) {
			p.Files = append(p.Files, child)
			continue
		}
		if !seen[child] {
			p.Children = append(p.Children, child)
			seen[child] = true
		}
	}
	slices.Sort(p.Children)
	return p, nil
}

func hasFileParent(b *bolt.Bucket, name string) bool {
	for parent := path.Dir(name); parent != "." && parent != "/"; parent = path.Dir(parent) {
		if isFile(b.Get([]byte(parent))) {
			return true
		}
	}
	return false
}

func hasChildren(b *bolt.Bucket, name string) bool {
	prefix := []byte(name + "/")
	k, _ := b.Cursor().Seek(prefix)
	return bytes.HasPrefix(k, prefix)
}

func (s *store) upload(name string, data []byte, text bool) error {
	if !text {
		return s.uploadAttachment(name, bytes.NewReader(data))
	}
	return s.insertUpload(name, data, "", 0)
}

// Keep large writes outside bbolt. Publish the finished file only after the
// create-only name check, in the same transaction as the metadata.
func (s *store) insertUpload(name string, data []byte, temp string, size int64) error {
	published := false
	err := s.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pages)
		if b.Get([]byte(name)) != nil || hasFileParent(b, name) || hasChildren(b, name) {
			return errConflict
		}
		if temp != "" {
			if err := s.publish(temp, name); err != nil {
				return err
			}
			published = true
			return putAttachment(b, name, size)
		}
		version, err := b.NextSequence()
		if err != nil {
			return err
		}
		return b.Put([]byte(name), append(binary.BigEndian.AppendUint64(nil, version), data...))
	})
	if err != nil && published {
		s.uploads.Remove(name)
	}
	return err
}

func (s *store) read(name string) (page, error) {
	var p page
	err := s.View(func(tx *bolt.Tx) error {
		var err error
		p, err = loadPage(tx.Bucket(pages), name)
		return err
	})
	return p, err
}

func (s *store) save(name, text string, version uint64) (page, error) {
	var p page
	err := s.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(pages)
		var err error
		p, err = loadPage(b, name)
		if err != nil {
			return err
		}
		if p.File || hasFileParent(b, name) {
			return errConflict
		}
		if p.Text == text {
			return nil
		}
		if p.Version != version {
			return errConflict
		}
		p.Text = text
		if text == "" {
			p.Version = 0
			return b.Delete([]byte(name))
		}
		// A recreated page must not accept edits based on a deleted version.
		p.Version, err = b.NextSequence()
		if err != nil {
			return err
		}
		data := make([]byte, 8+len(text))
		binary.BigEndian.PutUint64(data, p.Version)
		copy(data[8:], text)
		return b.Put([]byte(name), data)
	})
	return p, err
}

func (s *store) export(w io.Writer, name string) error {
	z := zip.NewWriter(w)
	var files []attachment
	err := s.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(pages)
		base := path.Base(name)
		used := make(map[string]bool)
		writePage := func(file, key string, data []byte) error {
			if len(data) < 8 {
				return errors.New("invalid page record")
			}
			if isFile(data) {
				meta, err := readAttachment(key, data)
				if err != nil {
					return err
				}
				files = append(files, meta)
				return nil
			}
			if path.Ext(file) == "" || hasChildren(b, key) {
				suffix := ".md"
				for used[file+suffix] || b.Get([]byte(key+suffix)) != nil || hasChildren(b, key+suffix) {
					suffix += ".md"
				}
				file += suffix
			}
			used[file] = true
			entry, err := z.Create(file)
			if err != nil {
				return err
			}
			_, err = entry.Write(data[8:])
			return err
		}
		if data := b.Get([]byte(name)); data != nil {
			if err := writePage(base, name, data); err != nil {
				return err
			}
		}
		for rel, data := range descendants(b, name) {
			if err := writePage(base+"/"+rel, name+"/"+rel, data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Stream file contents after releasing the database snapshot.
	parent, _ := path.Split(name)
	for _, meta := range files {
		entry, err := z.Create(strings.TrimPrefix(meta.Path, parent))
		if err != nil {
			return err
		}
		if err := s.copyAttachment(meta, entry); err != nil {
			return err
		}
	}
	return z.Close()
}
