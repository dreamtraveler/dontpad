package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
)

//go:embed web/*.js web/*.css web/*.svg
var web embed.FS

//go:embed web/index.html
var indexHTML []byte

const maxPageSize = 1 << 20

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	file := flag.String("db", "dontpad.db", "database file")
	flag.Parse()
	if err := os.MkdirAll(filepath.Dir(*file), 0700); err != nil {
		log.Fatal(err)
	}
	s, err := openStore(*file)
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	server := http.Server{
		Addr: *addr, Handler: newHandler(s),
		ReadTimeout: 90 * time.Second, WriteTimeout: 120 * time.Second,
		IdleTimeout: 90 * time.Second, ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Dontpad listening on %s (database: %s)", *addr, *file)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// Page names double as paths in ZIP downloads.
var invalidPart = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)|[\x00-\x1f\x7f\\:*?"<>|]|\.$`)

func validPart(part string) bool {
	return part != "" && len(part) <= 128 && utf8.ValidString(part) && part == strings.TrimSpace(part) && !invalidPart.MatchString(part)
}

func validName(name string) bool {
	first, _, _ := strings.Cut(name, "/")
	if len(name) > 512 || first == "_" || first == "uploads" {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if !validPart(part) || strings.EqualFold(path.Ext(part), ".zip") {
			return false
		}
	}
	return true
}

func newHandler(s *store) http.Handler {
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		h.Set("Cache-Control", "no-store")
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/_/upload/") && r.Method == "POST":
			s.serveUpload(w, r, strings.TrimPrefix(p, "/_/upload/"))
		case strings.HasPrefix(p, "/_/page/"):
			s.servePage(w, r, strings.TrimPrefix(p, "/_/page/"))
		case p == "/_/preview" && r.Method == "POST":
			preview(w, r)
		case r.Method != "GET" && r.Method != "HEAD":
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		case p == "/uploads":
			http.NotFound(w, r)
		case strings.HasPrefix(p, "/uploads/"):
			s.serveStatic(w, r, strings.TrimPrefix(p, "/uploads/"))
		case strings.HasPrefix(p, "/_/file/"):
			s.serveFile(w, r, strings.TrimPrefix(p, "/_/file/"))
		case strings.HasPrefix(p, "/_/"):
			asset := strings.TrimPrefix(p, "/_/")
			if asset == "" || asset == "." || asset == ".." || strings.Contains(asset, "/") {
				http.NotFound(w, r)
				return
			}
			h.Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, web, "web/"+asset)
		default:
			name := strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
			base, download := strings.CutSuffix(name, ".zip")
			if p != "/" && !validName(base) {
				http.Error(w, "无效的页面名称", http.StatusBadRequest)
				return
			}
			if download {
				h.Set("Content-Type", "application/zip")
				h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
				if err := s.export(w, base); err != nil {
					log.Printf("ZIP export: %v", err)
				}
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(indexHTML)
		}
	}))
}

func readText(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPageSize))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "单页内容不能超过 1 MiB", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	if err != nil || !utf8.Valid(data) {
		http.Error(w, "需要 UTF-8 文本", http.StatusBadRequest)
		return nil, false
	}
	return data, true
}

func (s *store) servePage(w http.ResponseWriter, r *http.Request, name string) {
	if !validName(name) {
		http.Error(w, "无效的页面名称", http.StatusBadRequest)
		return
	}
	var p page
	var err error
	version, parseErr := strconv.ParseUint(r.URL.Query().Get("version"), 10, 64)
	switch r.Method {
	case "GET":
		p, err = s.read(name)
		// A poll still needs the list of children, even when the text is unchanged.
		if parseErr == nil && version == p.Version {
			p.Text = ""
		}
	case "PUT":
		if parseErr != nil {
			http.Error(w, "缺少有效的版本号", http.StatusBadRequest)
			return
		}
		data, ok := readText(w, r)
		if !ok {
			return
		}
		p, err = s.save(name, string(data), version)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err != nil && !errors.Is(err, errConflict) {
		log.Printf("database: %v", err)
		http.Error(w, "存储出错", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if errors.Is(err, errConflict) {
		w.WriteHeader(http.StatusConflict)
	}
	json.NewEncoder(w).Encode(p)
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(html.WithXHTML()))

func preview(w http.ResponseWriter, r *http.Request) {
	data, ok := readText(w, r)
	if !ok {
		return
	}
	var out bytes.Buffer
	if err := markdown.Convert(data, &out); err != nil {
		http.Error(w, "无法渲染 Markdown", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(out.Bytes())
}
