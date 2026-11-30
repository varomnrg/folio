package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

//go:embed static
var staticFS embed.FS

// assetVersion is a content hash over every embedded static file; asset URLs carry it so they can
// be cached forever and change whenever any file changes.
var assetVersion = func() string {
	h := sha256.New()
	fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := staticFS.ReadFile(p)
		h.Write([]byte(p))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

func init() {
	mime.AddExtensionType(".woff2", "font/woff2")
	mime.AddExtensionType(".js", "text/javascript; charset=utf-8")
	mime.AddExtensionType(".svg", "image/svg+xml")
}

// assetURL returns the cache-busting URL of a file under static/.
func assetURL(name string) string {
	return "/static/" + assetVersion + "/" + strings.TrimPrefix(name, "/")
}

// serveStatic serves /static/<version>/<path> from the embedded files with immutable caching.
// Any other version, a missing file or a directory is 404.
func serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("version") != assetVersion {
		http.NotFound(w, r)
		return
	}
	name := path.Clean("/" + r.PathValue("path"))
	b, err := staticFS.ReadFile("static" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(b)
}
