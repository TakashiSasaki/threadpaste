package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrandingAndAppScope(t *testing.T) {
	conf, root, d := tenantsFixture(t)
	a := &d.Boards[0]
	a.SVGIcon = true
	a.WebHosts = []string{"mirror.example"}
	a.PWAHosts = []string{"one.example"}
	writeFixture(t, conf, d)
	// A separate admin process needs no access to public image files.
	initial, err := openConfiguredBoard(root, *a, false)
	if err != nil {
		t.Fatal(err)
	}
	initial.Close()
	op := localHandler(t, root, "board", *a)
	invoke(t, op, localHost, "post_as_admin", arguments{"request_id": "app-icon-test", "body": "本文", "image_url": "https://photos.example.org/1.jpg"}, false)
	asset := func(ext string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(filepath.Dir(conf), "a"+ext), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4"/></svg>`
	asset(".svg", []byte(svg))
	for suffix, n := range map[string]int{"-192.png": 192, "-512.png": 512, "-maskable.png": 512} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, n, n))); err != nil {
			t.Fatal(err)
		}
		asset(suffix, buf.Bytes())
	}
	h := tenantsHandler(t, conf, root)
	const home = "https://one.example"
	const mirror = "https://mirror.example"
	const other = "https://two.example"
	for _, base := range []string{home, mirror} {
		icon := do(t, h, "GET", base+"/icon.svg", nil, 200)
		if icon.Body.String() != svg || icon.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(icon.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatal("SVG response")
		}
		for _, path := range []string{"/", "/p/1", "/search", "/new"} {
			r := do(t, h, "GET", base+path, nil, 200)
			mustContain(t, r.Body.String(), `src="/icon.svg"`, `rel="icon"`)
			policy := r.Header().Get("Content-Security-Policy")
			if !strings.Contains(policy, "img-src 'self'") || strings.Contains(policy, "photos.example.org") || strings.Contains(r.Body.String(), "甲</span>") {
				t.Fatal("icon or external image policy")
			}
			if strings.Contains(r.Body.String(), `rel="manifest"`) != (base == home) || strings.Contains(policy, "manifest-src") != (base == home) ||
				strings.Contains(r.Body.String(), `src="/install.js"`) != (base == home && path == "/") {
				t.Fatal("wrong host or screen for installation")
			}
		}
	}
	form := url.Values{"image": {"1-0"}}
	chosen := do(t, h, "POST", home+"/p/1", form, 200)
	p := chosen.Header().Get("Content-Security-Policy")
	if strings.Count(p, "img-src") != 1 || !strings.Contains(p, "img-src 'self' https://photos.example.org") {
		t.Fatal(p)
	}
	frame := do(t, h, "POST", home+"/p/1?view=inline", form, 200)
	onePicture(t, frame, "https://photos.example.org", "https://photos.example.org/1.jpg")
	mustContain(t, do(t, h, "GET", other+"/", nil, 200).Body.String(), "乙</span>")
	do(t, h, "GET", other+"/icon.svg", nil, 404)
	for _, path := range []string{"/install.js", "/sw.js", "/manifest.webmanifest", "/icon-192.png", "/icon-512.png", "/icon-maskable.png"} {
		do(t, h, "GET", home+path, nil, 200)
		do(t, h, "GET", mirror+path, nil, 404)
		do(t, h, "GET", other+path, nil, 404)
		rpc(t, op, path, localHost, "tools/list", arguments{}, 404, nil)
	}
	var manifest struct {
		Name, ID, Display, Scope string
		Icons                    []struct{ Src, Sizes, Purpose string }
		Related                  []struct{ ID, Platform, URL string } `json:"related_applications"`
	}
	res := do(t, h, "GET", home+"/manifest.webmanifest", nil, 200)
	if err := json.Unmarshal(res.Body.Bytes(), &manifest); err != nil || manifest.Name != a.Name || manifest.ID != "/" ||
		len(manifest.Related) != 1 || manifest.Related[0].ID != home+"/" || manifest.Related[0].URL != "/manifest.webmanifest" ||
		manifest.Display != "standalone" || manifest.Scope != "/" || len(manifest.Icons) != 3 || manifest.Icons[2].Purpose != "maskable" {
		t.Fatal("bad manifest", err)
	}
	a.PWAHosts = append(a.PWAHosts, "mirror.example")
	writeFixture(t, conf, d)
	h = tenantsHandler(t, conf, root)
	for _, base := range []string{home, mirror} {
		res := do(t, h, "GET", base+"/manifest.webmanifest", nil, 200)
		if err := json.Unmarshal(res.Body.Bytes(), &manifest); err != nil || len(manifest.Related) != 1 ||
			manifest.Related[0].ID != base+"/" || strings.Count(res.Body.String(), "https://") != 1 {
			t.Fatal("cross-host PWA identity")
		}
	}
}

func TestInvalidIconProfile(t *testing.T) {
	config, root, d := tenantsFixture(t)
	a := &d.Boards[0]
	a.PWAHosts = []string{"one.example"}
	reject := func() {
		t.Helper()
		writeFixture(t, config, d)
		if _, closeAll, err := openTenants(config, root); err == nil {
			closeAll()
			t.Fatal("invalid branding accepted")
		}
	}
	reject()
	a.SVGIcon = true
	a.PWAHosts = []string{"two.example"}
	writeFixture(t, config, d)
	if _, err := loadDirectory(config); err == nil {
		t.Fatal("cross-tenant app hostname")
	}
	a.PWAHosts = nil
	reject()
	path := filepath.Join(filepath.Dir(config), "a.svg")
	for _, body := range []string{"<html/>", `<svg xmlns="http://www.w3.org/2000/svg">`, strings.Repeat("a", 65537)} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		reject()
	}
	if err := os.WriteFile(path, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	reject()
}
