package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// static holds the stylesheets, fonts and scripts every page loads.
//
//go:embed static
var static embed.FS

// asset is one file of static, ready to serve.
type asset struct {
	body  []byte
	ctype string
	etag  string // quoted: the first 16 hex characters of the SHA-256
}

// contentTypes are the types of the files in static, by extension.
var contentTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".txt":   "text/plain; charset=utf-8",
	".woff2": "font/woff2",
}

// assets serves GET /static/{path...} from static: every file with its
// content type, no-cache and an ETag, so a browser asks again but gets 304
// while the file is unchanged. Directories and unknown paths are not found.
var assets = sync.OnceValue(func() http.Handler {
	files := map[string]asset{}
	err := fs.WalkDir(static, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := static.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		ctype, ok := contentTypes[path.Ext(name)]
		if !ok {
			ctype = "application/octet-stream"
		}
		files[strings.TrimPrefix(name, "static/")] = asset{body: body, ctype: ctype, etag: `"` + hex.EncodeToString(sum[:])[:16] + `"`}
		return nil
	})
	if err != nil {
		panic("web: read static files: " + err.Error())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.PathValue("path")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", f.ctype)
		h.Set("Cache-Control", "no-cache")
		h.Set("ETag", f.etag)
		h.Set("X-Content-Type-Options", "nosniff")
		if unchanged(r.Header.Get("If-None-Match"), f.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		h.Set("Content-Length", strconv.Itoa(len(f.body)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			w.Write(f.body)
		}
	})
})

// Assets serves the stylesheets, fonts and scripts at GET
// /static/{path...}, for a page outside a Server.
func Assets() http.Handler { return assets() }

// unchanged reports whether an If-None-Match header names etag.
func unchanged(header, etag string) bool {
	for tag := range strings.SplitSeq(header, ",") {
		tag = strings.TrimPrefix(strings.TrimSpace(tag), "W/")
		if tag == etag || tag == "*" {
			return true
		}
	}
	return false
}
