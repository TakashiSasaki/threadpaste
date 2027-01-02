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
// An explicit, separate configuration selects the local admin catalog.
type directory struct {
	PublicBoardList bool     `json:"public_board_list,omitempty"`
	AdminLocal      string   `json:"admin_local,omitempty"`
	AdminStdio      string   `json:"admin_stdio,omitempty"`
	RequireExisting bool     `json:"require_existing,omitempty"`
	Boards          []tenant `json:"boards"`
	index           boardIndex
}

type tenant struct {
	ID       string            `json:"id"`
	WebHost  string            `json:"web_host,omitempty"` // Single-host configurations remain valid.
	WebHosts []string          `json:"web_hosts,omitempty"`
	MCPHosts []string          `json:"mcp_hosts,omitempty"` // Optional MCP-only aliases for this board.
	ListOn   map[string]string `json:"list_on,omitzero"`    // Listing host -> this board's Web host. Empty means unlisted.
	Name     string            `json:"name"`
	Subtitle string            `json:"subtitle,omitempty"`
	Tagline  string            `json:"tagline,omitempty"`
	Mark     string            `json:"mark,omitempty"`
	SVGIcon  bool              `json:"svg_icon,omitempty"`
	PWAHosts []string          `json:"pwa_hosts,omitempty"`
	icons    map[string][]byte
}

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
	if d.AdminLocal != "" && d.AdminStdio != "" {
		return d, errors.New("choose one local admin configuration")
	}
	scope := d.AdminLocal
	if scope == "" {
		scope = d.AdminStdio // Legacy grants remain stdio-only.
	}
	if scope != "" && scope != "all" && !(scope == "board" && len(d.Boards) == 1) {
		return d, errors.New("admin scope must be all or board (exactly one board)")
	}
	if scope != "" && d.PublicBoardList {
		return d, errors.New("public_board_list is only for a web configuration")
	}
	if scope == "" && d.RequireExisting {
		return d, errors.New("require_existing is only for local administration")
	}
	ids := map[string]bool{}
	owners := map[string]string{}
	for i := range d.Boards {
		t := &d.Boards[i]
		if t.WebHost != "" {
			t.WebHosts = append(t.WebHosts, t.WebHost)
			t.WebHost = ""
		}
		if scope != "" && (len(t.MCPHosts) != 0 || len(t.WebHosts) != 0 || t.SVGIcon || len(t.PWAHosts) != 0) {
			return d, errors.New("local admin entries cannot enable public access")
		}
		if t.ListOn != nil && !d.PublicBoardList {
			return d, fmt.Errorf("list_on requires public_board_list in the web configuration (board %d)", i+1)
		}
		if !tenantID.MatchString(t.ID) || ids[t.ID] ||
			t.Name == "" || !labelOK(t.Name, 48) || !labelOK(t.Subtitle, 48) ||
			!labelOK(t.Tagline, 100) || !labelOK(t.Mark, 2) ||
			scope == "" && len(t.WebHosts) == 0 {
			return d, fmt.Errorf("invalid or conflicting board at position %d", i+1)
		}
		ids[t.ID] = true
		for _, host := range slices.Concat(t.WebHosts, t.MCPHosts) {
			if !validHost(host) || owners[host] != "" {
				return d, fmt.Errorf("invalid or duplicate web host for board %d", i+1)
			}
			owners[host] = t.ID
		}
		for j, host := range t.PWAHosts {
			if !t.SVGIcon || !slices.Contains(t.WebHosts, host) || slices.Contains(t.PWAHosts[:j], host) {
				return d, fmt.Errorf("invalid PWA hostname for board %d", i+1)
			}
		}
	}
	if d.PublicBoardList {
		// Resolve references only after all hosts, including later boards, are known.
		d.index, err = buildBoardIndex(d.Boards, owners)
		if err != nil {
			return d, err
		}
	}
	return d, nil
}

// Only IDs validated by loadDirectory are used as paths. Web and both MCP
// transports share the same storage and board identity checks.
func openConfiguredBoard(root string, t tenant, requireExisting bool) (*board, error) {
	dir := filepath.Join(root, t.ID)
	for _, path := range []string{root, dir} {
		if (!requireExisting && os.MkdirAll(path, 0700) != nil) || !privateDirectory(path) {
			return nil, errors.New("board state directories must be absolute and owner-only (0700)")
		}
	}
	path := filepath.Join(dir, "board.db")
	if requireExisting {
		st, err := os.Lstat(path)
		if err != nil || !ownedPrivate(st, 0600) || st.Size() == 0 {
			return nil, errors.New("expected an existing owner-only board database (0600)")
		}
		return openTenantStore(path, t, true)
	}
	if !privateDatabase(path) {
		return nil, errors.New("need an owner-only regular database (0600)")
	}
	return openTenant(path, t)
}

func (all managedBoards) close() {
	for _, b := range all {
		b.Close()
	}
}

func openTenants(config, root string) (http.Handler, func(), error) {
	d, err := loadDirectory(config)
	if err != nil {
		return nil, nil, err
	}
	if d.AdminStdio != "" || d.AdminLocal != "" {
		return nil, nil, errors.New("web requires a dedicated configuration with public hosts")
	}
	index := d.index
	var opened managedBoards
	routes := map[string]http.Handler{}
	for i, t := range d.Boards {
		if t.SVGIcon {
			if err = t.loadIcons(filepath.Dir(config)); err != nil {
				opened.close()
				return nil, nil, fmt.Errorf("board %d: %w", i+1, err)
			}
		}
		b, err := openConfiguredBoard(root, t, false)
		if err != nil {
			opened.close()
			return nil, nil, fmt.Errorf("open board %d: %w", i+1, err)
		}
		opened = append(opened, b)
		// Sharing the handler also shares search slots and the MCP concurrency limit.
		h := b.handler()
		for _, host := range t.WebHosts {
			routes[host] = h
		}
		for _, host := range t.MCPHosts {
			routes[host] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RequestURI() != mcpPath {
					http.NotFound(w, r)
					return
				}
				h.ServeHTTP(w, r)
			})
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		h := routes[host]
		if h == nil {
			http.NotFound(w, r)
			return
		}
		if index != nil && (r.URL.Path == "/" || r.URL.Path == mcpPath) {
			r = index.attach(r, host)
		}
		h.ServeHTTP(w, r)
	}), opened.close, nil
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
