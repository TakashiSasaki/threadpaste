package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	allPath      = "/mcp"
	metadataPath = "/.well-known/oauth-protected-resource"
	adminScope   = "threadpaste:admin"
)

type allAccess struct {
	Loopback bool         `json:"allow_loopback,omitempty"`
	OAuth    *oauthConfig `json:"oauth,omitempty"`
}

type oauthConfig struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Socket  string `json:"jwks_socket,omitempty"`
}

func (a allAccess) valid() bool {
	cfg := a.OAuth
	if cfg == nil {
		return a.Loopback
	}
	return strings.HasPrefix(cfg.Issuer, "https://") && validHost(strings.TrimPrefix(cfg.Issuer, "https://")) &&
		cfg.Subject != "" && labelOK(cfg.Subject, 255) &&
		(cfg.Socket == "" || filepath.IsAbs(cfg.Socket) && filepath.Clean(cfg.Socket) == cfg.Socket)
}

// The owner-only Unix socket is the trust boundary. Caddy overwrites the
// peer header with its TCP peer, independent of any forwarding headers.
func localPeer(r *http.Request) bool {
	values := r.Header.Values("X-Threadpaste-Peer")
	if len(values) != 1 {
		return false
	}
	peer, err := netip.ParseAddr(values[0])
	return err == nil && peer.IsLoopback()
}

func (a allAccess) mount(routes map[string]http.Handler, host string, boards managedBoards) {
	resource := "https://" + host + allPath
	var verifier *accessVerifier
	var schemes []map[string]any
	if a.Loopback {
		schemes = append(schemes, map[string]any{"type": "noauth"})
	}
	if a.OAuth != nil {
		schemes = append(schemes, map[string]any{"type": "oauth2", "scopes": []string{adminScope}})
		verifier = newAccessVerifier(*a.OAuth, resource)
		info := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Cache-Control", "no-store")
			if !strings.EqualFold(r.Host, host) {
				http.Error(w, "Forbidden", 403)
				return
			}
			if r.Method != "GET" && r.Method != "HEAD" {
				h.Set("Allow", "GET, HEAD")
				http.Error(w, "Method not allowed", 405)
				return
			}
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource": resource, "resource_name": "Threadpaste",
				"authorization_servers": []string{a.OAuth.Issuer},
				"scopes_supported":      []string{adminScope}, "bearer_methods_supported": []string{"header"},
			})
		})
		routes[metadataPath], routes[metadataPath+allPath] = info, info
	}
	s := boards.server(mcp.Meta{"securitySchemes": schemes})
	routes[allPath] = operatorHTTP(host, allPath, s, func(w http.ResponseWriter, r *http.Request) bool {
		auth := r.Header.Values("Authorization")
		if len(auth) == 0 && a.Loopback && localPeer(r) {
			return true
		}
		if verifier == nil {
			http.Error(w, "Forbidden", 403)
			return false
		}
		challenge := `Bearer resource_metadata="https://` + host + metadataPath + allPath + `", scope="` + adminScope + `"`
		if len(auth) == 0 {
			w.Header().Set("WWW-Authenticate", challenge)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return false
		}
		scheme, token, ok := strings.Cut(auth[0], " ")
		err := errInvalidToken
		if len(auth) == 1 && ok && strings.EqualFold(scheme, "Bearer") {
			err = verifier.verify(token)
		}
		switch {
		case err == nil:
			return true
		case errors.Is(err, errNoKeys):
			w.Header().Set("Retry-After", "15")
			http.Error(w, "Key service unavailable", 503)
		case errors.Is(err, errWrongOwner):
			http.Error(w, "Forbidden", 403)
		case errors.Is(err, errWrongScope):
			w.Header().Set("WWW-Authenticate", challenge+`, error="insufficient_scope"`)
			http.Error(w, "Insufficient scope", 403)
		default:
			w.Header().Set("WWW-Authenticate", challenge+`, error="invalid_token"`)
			http.Error(w, "Invalid token", 401)
		}
		return false
	})
}
