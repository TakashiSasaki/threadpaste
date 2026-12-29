package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"image/png"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
)

func (t tenant) installable(host string) bool {
	return slices.Contains(t.PWAHosts, strings.ToLower(host))
}

// Only the Web process reads these operator-provided, public assets. No
// request controls a filesystem path or injects markup into a board page.
func (t *tenant) loadIcons(dir string) error {
	base := filepath.Join(dir, t.ID)
	raw, err := privateFile(base+".svg", 64<<10)
	var root struct {
		XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
	}
	if err != nil || xml.Unmarshal(raw, &root) != nil {
		return errors.New("expected an owner-only SVG (0600, up to 64 KiB)")
	}
	t.icons = map[string][]byte{"/icon.svg": raw}
	if len(t.PWAHosts) == 0 {
		return nil
	}
	for suffix, size := range map[string]int{"-192.png": 192, "-512.png": 512, "-maskable.png": 512} {
		raw, err = privateFile(base+suffix, 1<<20)
		cfg, decodeErr := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || decodeErr != nil || cfg.Width != size || cfg.Height != size {
			return errors.New("missing or invalid owner-only PWA icon " + suffix)
		}
		t.icons["/icon"+suffix] = raw
	}
	return nil
}

func (t tenant) brandRoutes(mux *http.ServeMux) {
	if !t.SVGIcon {
		return
	}
	for path, data := range t.icons {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if path != "/icon.svg" && !t.installable(r.Host) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("Content-Type", "image/png")
			if path == "/icon.svg" {
				w.Header().Set("Content-Type", "image/svg+xml")
				w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
			}
			_, _ = w.Write(data)
		})
	}
	if len(t.PWAHosts) == 0 {
		return
	}
	for _, path := range []string{"/manifest.webmanifest", "/install.js", "/sw.js"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if !t.installable(r.Host) {
				http.NotFound(w, r)
				return
			}
			if path == "/manifest.webmanifest" {
				w.Header().Set("Content-Type", "application/manifest+json")
				_, _ = w.Write(t.appManifest(strings.ToLower(r.Host)))
				return
			}
			if path == "/sw.js" {
				w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'")
			}
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			js, _ := assets.ReadFile("web" + path)
			_, _ = w.Write(js)
		})
	}
}

// Desktop browsers match the absolute web app ID when checking installation.
// The host is an exact match from this board's HTTPS allowlist. A mirror
// should never learn another configured origin from its own manifest.
func (t tenant) appManifest(host string) []byte {
	manifest, _ := json.Marshal(map[string]any{
		"id": "/", "start_url": "/", "scope": "/", "lang": "ja", "display": "standalone",
		"name": t.Name, "short_name": t.Name, "description": strings.TrimSpace(t.Subtitle + " " + t.Tagline),
		"background_color": "#f6f7f4", "theme_color": "#004c3a",
		"icons": []map[string]string{
			{"src": "/icon-192.png", "type": "image/png", "sizes": "192x192"},
			{"src": "/icon-512.png", "type": "image/png", "sizes": "512x512"},
			{"src": "/icon-maskable.png", "type": "image/png", "sizes": "512x512", "purpose": "maskable"},
		},
		"related_applications":        []map[string]string{{"platform": "webapp", "url": "/manifest.webmanifest", "id": "https://" + host + "/"}},
		"prefer_related_applications": false,
	})
	return manifest
}
