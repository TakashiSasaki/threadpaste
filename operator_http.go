package main

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var secretPattern = regexp.MustCompile("^[0-9a-f]{64}$")

func ownedPrivate(st os.FileInfo, mode os.FileMode) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && st.Mode() == mode && (st.IsDir() || stat.Nlink == 1)
}

func privateDirectory(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && ownedPrivate(st, os.ModeDir|0700)
}

// Validate the opened file itself. Never read special files, hard links or
// symlinks as configuration or credentials.
func privateFile(path string, limit int64) ([]byte, error) {
	bad := errors.New("use an absolute path to an owner-only regular file (0600)")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !ownedPrivate(st, 0600) {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, bad
	}
	return data, nil
}

func readToken(path string) (string, error) {
	data, err := privateFile(path, 65)
	token := strings.TrimSuffix(string(data), "\n")
	if err != nil || !secretPattern.MatchString(token) {
		return "", errors.New("invalid admin token")
	}
	return token, nil
}

// Public pages and operator RPC never share a listener. Only the owner's
// reverse proxy can reach this private Unix socket. It enforces the source ACL.
func (b *board) operatorHTTP(host, token string) http.Handler {
	s := b.operatorServer()
	backend := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	expected := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store, no-transform")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		if host == "" || !strings.EqualFold(r.Host, host) || r.URL.RequestURI() != b.tenant.endpoint() || len(r.Header.Values("Origin")) != 0 {
			http.Error(w, "Forbidden", 403)
			return
		}
		if r.Method != http.MethodPost {
			h.Set("Allow", "POST")
			http.Error(w, "Method not allowed", 405)
			return
		}
		auth := r.Header.Values("Authorization")
		if !secretPattern.MatchString(token) || len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), expected) != 1 {
			h.Set("WWW-Authenticate", `Bearer realm="threadpaste-admin"`)
			http.Error(w, "Unauthorized", 401)
			return
		}
		r.Header.Del("Authorization")
		r.Header.Del("Cookie")
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		backend.ServeHTTP(&privateResponse{ResponseWriter: w}, r)
	})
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
