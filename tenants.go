package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The operator keeps the routing table outside the repository and the DBs.
// A public hostname is optional. An omitted hostname never enables a board.
type directory struct {
	AdminHost string     `json:"admin_host"`
	AdminAll  *allAccess `json:"admin_all,omitempty"`
	Boards    []tenant   `json:"boards"`
}

type tenant struct {
	ID       string   `json:"id"`
	WebHost  string   `json:"web_host,omitempty"` // Single-host configurations remain valid.
	WebHosts []string `json:"web_hosts,omitempty"`
	Admin    bool     `json:"admin,omitempty"`
	Name     string   `json:"name"`
	Subtitle string   `json:"subtitle,omitempty"`
	Tagline  string   `json:"tagline,omitempty"`
	Mark     string   `json:"mark,omitempty"`
	SVGIcon  bool     `json:"svg_icon,omitempty"`
	PWAHosts []string `json:"pwa_hosts,omitempty"`
	icons    map[string][]byte
}

func (t tenant) endpoint() string { return "/bbs/" + t.ID + "/mcp" }

var tenantID = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,31}$")

func validHost(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func labelOK(s string, limit int) bool {
	return strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) == -1
}

func loadDirectory(path string) (directory, error) {
	var d directory
	if !privateDirectory(filepath.Dir(path)) {
		return d, errors.New("put the board configuration in an absolute owner-only 0700 directory")
	}
	buf, err := privateFile(path, 1<<20)
	if err != nil || !utf8.Valid(buf) {
		return d, errors.New("use an owner-only 0600 UTF-8 board configuration (up to 1 MiB)")
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || len(d.Boards) == 0 {
		return d, errors.New("invalid board configuration, unknown field or empty board list")
	}
	if d.AdminHost != "" && !validHost(d.AdminHost) {
		return d, errors.New("invalid admin host")
	}
	if d.AdminAll != nil && (d.AdminHost == "" || !d.AdminAll.valid()) {
		return d, errors.New("admin_all needs an admin host and explicit loopback or OAuth access")
	}
	ids := map[string]bool{}
	hosts := map[string]bool{d.AdminHost: true}
	for i := range d.Boards {
		t := &d.Boards[i]
		if t.WebHost != "" {
			t.WebHosts = append(t.WebHosts, t.WebHost)
			t.WebHost = ""
		}
		if !tenantID.MatchString(t.ID) || ids[t.ID] ||
			t.Name == "" || !labelOK(t.Name, 48) || !labelOK(t.Subtitle, 48) ||
			!labelOK(t.Tagline, 100) || !labelOK(t.Mark, 2) ||
			t.Admin && d.AdminHost == "" || !t.Admin && d.AdminAll == nil && len(t.WebHosts) == 0 {
			return d, fmt.Errorf("invalid or conflicting board at position %d", i+1)
		}
		ids[t.ID] = true
		for _, host := range t.WebHosts {
			if !validHost(host) || hosts[host] {
				return d, fmt.Errorf("invalid or duplicate web host for board %d", i+1)
			}
			hosts[host] = true
		}
		for j, host := range t.PWAHosts {
			if !t.SVGIcon || !slices.Contains(t.WebHosts, host) || slices.Contains(t.PWAHosts[:j], host) {
				return d, fmt.Errorf("invalid PWA hostname for board %d", i+1)
			}
		}
	}
	return d, nil
}

// Only configured IDs are ever used as paths. Each board gets its own
// database, WAL, search index, connection pool and independent token.
func openTenants(config, root string, admin bool) (http.Handler, func(), error) {
	d, err := loadDirectory(config)
	if err != nil {
		return nil, nil, err
	}
	var opened []*board
	closeAll := func() {
		for _, b := range opened {
			b.Close()
		}
	}
	ready := false
	defer func() {
		if !ready {
			closeAll()
		}
	}()
	routes := map[string]http.Handler{}
	seen := map[string]bool{}
	for i, t := range d.Boards {
		if (admin && !t.Admin && d.AdminAll == nil) || (!admin && len(t.WebHosts) == 0) {
			continue
		}
		var token string
		if admin && t.Admin {
			token, err = readToken(filepath.Join(filepath.Dir(config), t.ID+".token"))
			if err != nil || seen[token] {
				return nil, nil, fmt.Errorf("board %d needs a unique owner-only token (0600, 64 lowercase hex characters)", i+1)
			}
			seen[token] = true
		} else if !admin && t.SVGIcon {
			if err = t.loadIcons(filepath.Dir(config)); err != nil {
				return nil, nil, fmt.Errorf("board %d: %w", i+1, err)
			}
		}
		dir := filepath.Join(root, t.ID)
		for _, path := range []string{root, dir} {
			if os.MkdirAll(path, 0700) != nil || !privateDirectory(path) {
				return nil, nil, errors.New("board state directories must be absolute and owner-only (0700)")
			}
		}
		path := filepath.Join(dir, "board.db")
		if !privateDatabase(path) {
			return nil, nil, fmt.Errorf("board %d needs an owner-only regular database (0600)", i+1)
		}
		b, err := openTenant(path, t)
		if err != nil {
			return nil, nil, fmt.Errorf("open board %d: %w", i+1, err)
		}
		opened = append(opened, b)
		if admin {
			if t.Admin {
				routes[t.endpoint()] = b.operatorHTTP(d.AdminHost, token)
			}
		} else {
			// All names share the same DB, search capacity and settings.
			h := b.handler()
			for _, host := range t.WebHosts {
				routes[host] = h
			}
		}
	}
	if admin && d.AdminAll != nil {
		d.AdminAll.mount(routes, d.AdminHost, opened)
	}
	if len(routes) == 0 {
		return nil, nil, errors.New("no board enabled for this listener")
	}
	ready = true
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.ToLower(r.Host)
		if admin {
			key = r.URL.RequestURI()
		}
		h := routes[key]
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}), closeAll, nil
}

// Create new files with private permissions even before SQLite opens them.
// Never fix up or follow an existing, unexpectedly shared file.
func privateDatabase(path string) bool {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		return f.Close() == nil
	}
	if !errors.Is(err, os.ErrExist) {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && ownedPrivate(st, 0600)
}
