// Package webui embeds the compiled Svelte Web UI assets and serves them with SPA fallback.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler returns an HTTP handler serving embedded Web UI assets with SPA fallback to index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return newFSHandler(sub)
}

func newFSHandler(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		clean := path.Clean("/" + r.URL.Path)
		if clean == "/api" || strings.HasPrefix(clean, "/api/") ||
			strings.HasPrefix(clean, "/openapi") ||
			clean == "/docs" || strings.HasPrefix(clean, "/docs/") ||
			clean == "/schemas" || strings.HasPrefix(clean, "/schemas/") {
			http.NotFound(w, r)
			return
		}

		rel := strings.TrimPrefix(clean, "/")
		if rel == "" {
			rel = "index.html"
		}

		if info, statErr := fs.Stat(assets, rel); statErr == nil && !info.IsDir() {
			if strings.HasPrefix(rel, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFileFS(w, r, assets, rel)
			return
		}

		// Missing asset with a file extension should 404 rather than return HTML.
		if path.Ext(rel) != "" {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, assets, "index.html")
	})
}
