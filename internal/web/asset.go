package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// gzipFrom is the size from which an answer is worth compressing (the Python version's figure).
const gzipFrom = 2000

// The files the page is made of. Named here, not asked from the system, so every machine answers alike.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
}

// asset is a file that never changes while the program runs: its bytes, a compressed copy when
// that is worth it, and a tag so a browser that already has it is told "unchanged".
type asset struct {
	body        []byte
	compressed  []byte
	tag         string
	contentType string
}

func newAsset(name string, body []byte) (asset, error) {
	contentType, known := contentTypes[path.Ext(name)]
	if !known {
		contentType = "application/octet-stream"
	}
	sum := sha256.Sum256(body)
	made := asset{body: body, tag: `"` + hex.EncodeToString(sum[:12]) + `"`, contentType: contentType}
	if len(body) < gzipFrom {
		return made, nil
	}
	packed, err := compressAt(body, gzip.BestCompression) // once, at start: worth the best
	if err != nil {
		return asset{}, fmt.Errorf("compressing %s: %w", name, err)
	}
	made.compressed = packed
	return made, nil
}

// newAnswer is an API answer made once and sent to everyone who asks for the same thing: compressed
// fast rather than small, and tagged so a browser that already has it is told "unchanged".
func newAnswer(body []byte) (asset, error) {
	sum := sha256.Sum256(body)
	made := asset{body: body, tag: `"` + hex.EncodeToString(sum[:12]) + `"`, contentType: contentTypes[".json"]}
	if len(body) < gzipFrom {
		return made, nil
	}
	packed, err := compress(body)
	if err != nil {
		return asset{}, fmt.Errorf("compressing an answer: %w", err)
	}
	made.compressed = packed
	return made, nil
}

// compress is for answers made per request: fast rather than small.
func compress(body []byte) ([]byte, error) {
	return compressAt(body, gzip.BestSpeed)
}

func compressAt(body []byte, level int) ([]byte, error) {
	var packed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&packed, level)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(body); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return packed.Bytes(), nil
}

// loadAssets reads every file in files, by its path.
func loadAssets(files fs.FS) (map[string]asset, error) {
	found := map[string]asset{}
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		made, err := newAsset(name, body)
		if err != nil {
			return err
		}
		found[name] = made
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading the page's files: %w", err)
	}
	return found, nil
}

func acceptsGzip(request *http.Request) bool {
	for _, part := range strings.Split(request.Header.Get("Accept-Encoding"), ",") {
		name, quality, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") && strings.TrimSpace(quality) != "q=0" {
			return true
		}
	}
	return false
}

// serve writes the asset, or "unchanged" when the browser's copy carries the same tag.
func (a asset) serve(w http.ResponseWriter, request *http.Request, cacheControl string) {
	header := w.Header()
	header.Set("Cache-Control", cacheControl)
	header.Set("ETag", a.tag)
	header.Set("Vary", "Accept-Encoding")
	if match := request.Header.Get("If-None-Match"); match != "" && strings.Contains(match, a.tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	header.Set("Content-Type", a.contentType)
	body := a.body
	if a.compressed != nil && acceptsGzip(request) {
		header.Set("Content-Encoding", "gzip")
		body = a.compressed
	}
	header.Set("Content-Length", fmt.Sprint(len(body)))
	if request.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(body); err != nil {
		return // the browser went away; there is nobody left to tell
	}
}
