package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpPath       = "/mcp"
	maxMCPRequest = 256 << 10
)

// A handler is constructed for exactly one catalog. A request cannot select a
// different role, tenant, session or database using credentials or parameters.
func mcpHTTP(s *mcp.Server) http.Handler {
	backend := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	slots := make(chan struct{}, 16)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		if r.URL.RequestURI() != mcpPath {
			http.NotFound(w, r)
			return
		}
		// Native clients omit Origin. In-page WebMCP uses the board's own
		// origin. A local admin connection has already rejected all origins.
		if !validMCPOrigin(r) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			h.Set("Allow", "POST")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			h.Set("Retry-After", "1")
			http.Error(w, "Busy", http.StatusTooManyRequests)
			return
		}
		// Enforce one UTF-8 JSON object per request even for older protocol
		// versions that supported batches. Never execute part of a batch.
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPRequest))
		if _, tooBig := err.(*http.MaxBytesError); tooBig {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil || !utf8.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		for _, field := range []string{"Authorization", "Proxy-Authorization", "Cookie", "X-Threadpaste-Peer"} {
			r.Header.Del(field)
		}
		backend.ServeHTTP(&privateResponse{ResponseWriter: w}, r)
	})
}

func validMCPOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 || r.Host == "" {
		return false
	}
	if strings.EqualFold(values[0], "https://"+r.Host) {
		return true
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	local := host == "localhost" || net.ParseIP(host).IsLoopback() || strings.HasSuffix(host, ".onion")
	return local && r.TLS == nil && strings.EqualFold(values[0], "http://"+r.Host)
}

// The SDK sets no-cache just before writing the response. Include no-store
// for both explicit headers and the implicit 200 on a JSON body.
type privateResponse struct {
	http.ResponseWriter
	sent bool
}

func (w *privateResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *privateResponse) WriteHeader(status int) {
	if !w.sent {
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.sent = true
		w.ResponseWriter.WriteHeader(status)
	}
}
func (w *privateResponse) Write(p []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}
