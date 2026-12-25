package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	bolt "go.etcd.io/bbolt"
)

type attachment struct {
	Name string `json:"name"`
	Path string `json:"path"` // slash-separated, relative to uploads
	Size int64  `json:"size"`
}

func putAttachment(b *bolt.Bucket, name string, size int64) error {
	meta, err := json.Marshal(attachment{Name: path.Base(name), Path: name, Size: size})
	if err != nil {
		return err
	}
	return b.Put([]byte(name), append(binary.BigEndian.AppendUint64(nil, fileHeader), meta...))
}

func readAttachment(name string, data []byte) (attachment, error) {
	var meta attachment
	if !isFile(data) {
		return meta, errNoFile
	}
	if err := json.Unmarshal(data[8:], &meta); err != nil || meta.Path != name || meta.Name != path.Base(name) || meta.Size < 0 {
		return meta, fmt.Errorf("invalid attachment metadata for %q", name)
	}
	return meta, nil
}

const tempPrefix = ".dontpad-part-"

func validDiskPath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:") &&
		!(strings.HasPrefix(name, tempPrefix) && !strings.Contains(name, "/"))
}

// Staging at the root keeps incomplete files out of the static namespace.
func (s *store) stage(r io.Reader) (string, int64, error) {
	tmp := tempPrefix + rand.Text()
	f, err := s.uploads.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		s.uploads.Remove(tmp)
		return "", 0, err
	}
	return tmp, n, nil
}

func (s *store) publish(temp, name string) error {
	if !validDiskPath(name) {
		return fs.ErrInvalid
	}
	if err := s.uploads.MkdirAll(path.Dir(name), 0700); err != nil {
		return err
	}
	// Unlike Rename, Link cannot replace an existing destination. The staging
	// name is removed after publication, leaving only the original filename.
	err := s.uploads.Link(temp, name)
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return errConflict
	}
	// Shared drives and restricted environments may not support hard links.
	// Copy with exclusive creation and remove incomplete output on failure.
	src, err := s.uploads.Open(temp)
	if err != nil {
		return err
	}
	defer src.Close()
	reserved, err := s.uploads.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		return errConflict
	}
	if err != nil {
		return err
	}
	if _, err = io.Copy(reserved, src); err == nil {
		err = reserved.Sync()
	}
	if err = errors.Join(err, reserved.Close()); err != nil {
		s.uploads.Remove(name)
	}
	return err
}

func (s *store) uploadAttachment(name string, r io.Reader) error {
	tmp, size, err := s.stage(r)
	if err != nil {
		return err
	}
	defer s.uploads.Remove(tmp)
	return s.insertUpload(name, nil, tmp, size)
}

func (s *store) openFile(name string) (*os.File, fs.FileInfo, error) {
	if !validDiskPath(name) {
		return nil, nil, errNoFile
	}
	f, err := s.uploads.Open(name)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, errNoFile
	}
	return f, info, nil
}

func (s *store) copyAttachment(meta attachment, w io.Writer) error {
	f, info, err := s.openFile(meta.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if info.Size() != meta.Size {
		return fmt.Errorf("attachment size changed: %s", meta.Path)
	}
	_, err = io.Copy(w, f)
	return err
}

func (s *store) download(name string, w io.Writer) error {
	var meta attachment
	err := s.View(func(tx *bolt.Tx) error {
		var err error
		meta, err = readAttachment(name, tx.Bucket(pages).Get([]byte(name)))
		return err
	})
	if err != nil {
		return err
	}
	return s.copyAttachment(meta, w)
}
