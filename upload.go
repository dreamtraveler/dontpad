package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const maxUploadSize = 32 << 20

var errLargeText = errors.New("文本文件不能超过 1 MiB")

// Known binary types go straight to disk. For ambiguous input, keep only
// enough bytes to recognize an editable page (including UTF-16 with BOM).
func (s *store) receiveUpload(name string, body io.Reader) error {
	r := bufio.NewReader(body)
	head, err := r.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	kind := http.DetectContentType(head)
	if strings.EqualFold(path.Ext(name), ".zip") ||
		(!strings.HasPrefix(kind, "text/") && !strings.HasPrefix(kind, "application/xml")) {
		return s.uploadAttachment(name, r)
	}
	limit := int64(maxPageSize + 4)
	if strings.Contains(kind, "utf-16") {
		limit = 2*maxPageSize + 2
	}
	data, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil {
		return err
	}
	probe := data
	if int64(len(data)) == limit && limit == maxPageSize+4 {
		// A limited read may cut the last UTF-8 character in half.
		start := len(data) - 1
		for start > len(data)-utf8.UTFMax && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			probe = data[:start]
		}
	}
	text, editable := uploadedText(probe)
	if !editable {
		return s.uploadAttachment(name, io.MultiReader(bytes.NewReader(data), r))
	}
	if len(text) > maxPageSize {
		return errLargeText
	}
	if _, err := r.Peek(1); err == nil {
		return errLargeText
	} else if !errors.Is(err, io.EOF) {
		return err
	}
	return s.upload(name, text, true)
}

// Detect from the contents, even when the browser supplies no MIME type.
// Only convert UTF-16 with a BOM. Unrecognized encodings stay byte-for-byte intact.
func uploadedText(data []byte) ([]byte, bool) {
	if bytes.HasPrefix(data, []byte("\xff\xfe")) || bytes.HasPrefix(data, []byte("\xfe\xff")) {
		if len(data)%2 != 0 || len(data) > 2*maxPageSize+2 {
			return nil, false
		}
		var order binary.ByteOrder = binary.LittleEndian
		if data[0] == 0xfe {
			order = binary.BigEndian
		}
		units := make([]uint16, len(data)/2-1)
		for i := range units {
			units[i] = order.Uint16(data[2+i*2:])
		}
		runes := utf16.Decode(units)
		if !slices.Equal(utf16.Encode(runes), units) {
			return nil, false
		}
		data = []byte(string(runes))
	} else {
		data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	}
	if !utf8.Valid(data) {
		return nil, false
	}
	kind := http.DetectContentType(data)
	if !strings.HasPrefix(kind, "text/") && !strings.HasPrefix(kind, "application/xml") {
		return nil, false
	}
	// MIME sniffing only checks the first 512 bytes.
	for _, c := range data {
		if c == 127 || (c < 32 && c != '\t' && c != '\n' && c != '\r' && c != '\f') {
			return nil, false
		}
	}
	return data, true
}

func (s *store) serveUpload(w http.ResponseWriter, r *http.Request, parent string) {
	file := r.URL.Query().Get("name")
	name := parent + "/" + file
	if !validName(parent) || !validPart(file) || strings.Contains(file, "/") || len(name) > 512 {
		http.Error(w, "文件名无效或路径过长", http.StatusBadRequest)
		return
	}
	if r.ContentLength > maxUploadSize {
		http.Error(w, "单个文件不能超过 32 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	err := s.receiveUpload(name, http.MaxBytesReader(w, r.Body, maxUploadSize))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		http.Error(w, "单个文件不能超过 32 MiB", http.StatusRequestEntityTooLarge)
	case errors.Is(err, errLargeText):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, errConflict):
		http.Error(w, "已存在同名页面或文件，请改名后上传", http.StatusConflict)
	case err != nil:
		log.Printf("upload: %v", err)
		http.Error(w, "上传存储失败", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusCreated)
	}
}

func (s *store) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
	if err := s.download(name, w); errors.Is(err, errNoFile) || errors.Is(err, fs.ErrNotExist) {
		w.Header().Del("Content-Disposition")
		http.NotFound(w, r)
	} else if err != nil {
		log.Printf("download: %v", err)
		w.Header().Del("Content-Disposition")
		http.Error(w, "附件读取失败", http.StatusInternalServerError)
	}
}

func (s *store) serveStatic(w http.ResponseWriter, r *http.Request, name string) {
	f, info, err := s.openFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, path.Base(name), info.ModTime(), f)
}
