// Package webui embeds the built web console (web/ builds into dist/).
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

const placeholder = `<!doctype html><meta charset="utf-8"><title>Forest MDM</title>
<body style="font:16px/1.5 system-ui;max-width:40rem;margin:4rem auto;padding:0 1rem">
<h1>Forest MDM</h1>
<p>The server is running, but this build does not include the web console.</p>
<p>Build it with <code>make ui</code> and rebuild the server, or use the API: <a href="/api/v1/openapi.json">/api/v1/openapi.json</a>.</p>`

// Handler serves the console: real files from the build, index.html for every
// other path (the console is a single-page app with client-side routes).
func Handler() http.Handler {
	sub, _ := fs.Sub(dist, "dist")
	index, _ := fs.ReadFile(sub, "index.html")
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if f, err := sub.Open(name); err == nil {
				st, _ := f.Stat()
				f.Close()
				if st != nil && !st.IsDir() {
					if strings.HasPrefix(name, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					files.ServeHTTP(w, r)
					return
				}
			}
			if path.Ext(name) != "" { // a missing asset is a 404, not the app shell
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if index == nil {
			_, _ = w.Write([]byte(placeholder))
			return
		}
		_, _ = w.Write(index)
	})
}
