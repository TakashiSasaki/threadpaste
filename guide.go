package main

import "net/http"

// The same four public files work at the board's /mcp/guide/ or on a
// dedicated guide host. Never expose a directory listing or the repository.
func guideRoutes(mux *http.ServeMux) {
	for path, mime := range map[string]string{
		"index.html":  "text/html; charset=utf-8",
		"style.css":   "text/css; charset=utf-8",
		"site.js":     "text/javascript; charset=utf-8",
		"favicon.svg": "image/svg+xml",
	} {
		data, err := assets.ReadFile("landing/" + path)
		if err != nil {
			panic(err)
		}
		if path == "index.html" {
			path = "{$}"
		}
		mux.HandleFunc("GET /mcp/guide/"+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", mime)
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; base-uri 'none'; connect-src 'none'; frame-ancestors 'none'; form-action 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			_, _ = w.Write(data)
		})
	}
}
