package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// This listener is never a proxy upstream. Verify both ends of the actual
// connection. A client header is not evidence of a local peer.
func directLoopback(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if !ok || local == nil || !local.IP.IsLoopback() || err != nil || !peer.Addr().IsLoopback() {
		return false
	}
	_, port, err := net.SplitHostPort(local.String())
	if err != nil || (r.Host != local.String() && !strings.EqualFold(r.Host, "localhost:"+port)) {
		return false
	}
	for name := range r.Header {
		name = strings.ToLower(name)
		switch name {
		case "forwarded", "via", "x-real-ip", "x-threadpaste-peer", "x-mcp-peer", "origin":
			return false
		}
		if strings.HasPrefix(name, "x-forwarded-") || strings.HasPrefix(name, "sec-fetch-") {
			return false
		}
	}
	return true
}

func adminHTTP(server *mcp.Server) http.Handler {
	rpc := mcpHTTP(server)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !directLoopback(r) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		rpc.ServeHTTP(w, r)
	})
}
