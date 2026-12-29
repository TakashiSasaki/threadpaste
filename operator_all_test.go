package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func loopbackPeer(r *http.Request) { r.Header.Set("X-Threadpaste-Peer", "127.0.0.1") }

func allCall(t *testing.T, h http.Handler, tool string, a arguments, bad bool) arguments {
	t.Helper()
	result := rpc(t, h, allPath, "", "tools/call", arguments{"name": tool, "arguments": a}, 200, loopbackPeer)
	failed, _ := result["isError"].(bool)
	if failed != bad {
		t.Fatalf("%s unexpected error state %v", tool, failed)
	}
	if failed {
		return nil
	}
	return result["structuredContent"].(arguments)
}

func TestAllBoards(t *testing.T) {
	config, root, d := tenantsFixture(t)
	d.AdminAll = &allAccess{Loopback: true}
	d.Boards[1].Admin = false // Managed here without its own endpoint or token.
	writeFixture(t, config, d)
	if err := os.Remove(filepath.Join(filepath.Dir(config), "b.token")); err != nil {
		t.Fatal(err)
	}
	h := tenantsHandler(t, config, root, true)
	web := tenantsHandler(t, config, root, false)
	rpc(t, h, "/bbs/b/mcp", "", "tools/list", arguments{}, 404, loopbackPeer)
	rpc(t, h, "/bbs/a/mcp", "", "tools/list", arguments{}, 401, loopbackPeer)
	rpc(t, h, allPath, strings.Repeat("a", 64), "tools/list", arguments{}, 403, loopbackPeer)
	for _, peer := range []string{"", "bad", "192.0.2.1", "127.0.0.1,192.0.2.1"} {
		rpc(t, h, allPath, "", "tools/list", arguments{}, 403, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			if peer != "" {
				r.Header.Set("X-Threadpaste-Peer", peer)
			}
		})
	}
	rpc(t, h, allPath, "", "tools/list", arguments{}, 403, func(r *http.Request) { loopbackPeer(r); r.Header.Set("Origin", "https://one.example") })
	rpc(t, h, allPath, "", "tools/list", arguments{}, 403, func(r *http.Request) { loopbackPeer(r); r.Host = "one.example" })
	rpc(t, h, allPath, "", "tools/list", arguments{}, 403, func(r *http.Request) { loopbackPeer(r); r.Header.Add("X-Threadpaste-Peer", "::1") })
	for _, path := range []string{"/mcp/", "/mcp?board_id=a", metadataPath, metadataPath + allPath} {
		rpc(t, h, path, "", "tools/list", arguments{}, 404, loopbackPeer)
	}
	do(t, web, "GET", "https://one.example/mcp", nil, 404)
	tools := rpc(t, h, allPath, "", "tools/list", arguments{}, 200, func(r *http.Request) { r.Header.Set("X-Threadpaste-Peer", "::1") })["tools"].([]any)
	if len(tools) != 10 {
		t.Fatal(len(tools))
	}
	for _, raw := range tools {
		tool := raw.(arguments)
		name := tool["name"].(string)
		schema := tool["inputSchema"].(arguments)
		global := name == "list_boards" || name == "search_all_boards"
		required := false
		if fields, ok := schema["required"].([]any); ok {
			for _, key := range fields {
				if key == "board_id" {
					required = true
				}
			}
		}
		if required == global || schema["additionalProperties"] != false {
			t.Fatalf("wrong target schema for %s: %v", name, schema)
		}
		read, _ := tool["annotations"].(arguments)["readOnlyHint"].(bool)
		if read != (global || name == "board_status" || name == "list_threads" || name == "read_entry" || name == "search_posts") {
			t.Fatal(name)
		}
	}
	for _, id := range []string{"", "*", "bad", "../a", "A"} {
		allCall(t, h, "set_board", arguments{"board_id": id, "paused": true}, true)
	}
	for _, id := range []string{"a", "b"} {
		status := allCall(t, h, "board_status", arguments{"board_id": id}, false)
		if status["board_id"] != id || status["settings"].(arguments)["paused"] != false {
			t.Fatal(status)
		}
		post := arguments{"board_id": id, "request_id": "identical-post", "body": "共同 " + id}
		for range 2 {
			p := allCall(t, h, "post_as_admin", post, false)
			if p["number"] != float64(1) {
				t.Fatal(p)
			}
		}
		allCall(t, h, "reply_as_admin", arguments{"board_id": id, "thread_id": 1, "request_id": "identical-reply", "body": "共通 レス " + id}, false)
		entry := allCall(t, h, "read_entry", arguments{"board_id": id, "thread_id": 1, "number": 2}, false)
		if entry["body"] != "共通 レス "+id || entry["by_admin"] != true {
			t.Fatal(entry)
		}
		if s := allCall(t, h, "search_posts", arguments{"board_id": id, "query": "共通"}, false); s["total"] != float64(1) {
			t.Fatal(s)
		}
		allCall(t, h, "search_posts", arguments{"board_id": id, "query": "共通", "page": 2}, true)
	}
	allCall(t, h, "set_board", arguments{"board_id": "a", "paused": true, "notice": "休止中"}, false)
	allCall(t, h, "set_thread", arguments{"board_id": "a", "thread_id": 1, "pinned": true, "locked": true}, false)
	boards := allCall(t, h, "list_boards", arguments{}, false)["boards"].([]any)
	if len(boards) != 2 {
		t.Fatal(boards)
	}
	for _, raw := range boards {
		b := raw.(arguments)
		id := b["board_id"].(string)
		if b["threads"] != float64(1) || b["replies"] != float64(1) || b["settings"].(arguments)["paused"] != (id == "a") {
			t.Fatal(b)
		}
		thread := allCall(t, h, "list_threads", arguments{"board_id": id}, false)["threads"].([]any)[0].(arguments)
		if thread["locked"] != (id == "a") || thread["pinned"] != (id == "a") {
			t.Fatal(thread)
		}
	}
	result := allCall(t, h, "search_all_boards", arguments{"query": "共通 レス", "scope": "comments"}, false)
	hits := result["results"].([]any)
	if result["total"] != float64(2) || len(hits) != 2 || hits[0].(arguments)["board_id"] == hits[1].(arguments)["board_id"] {
		t.Fatal(result)
	}
	if s := allCall(t, h, "search_all_boards", arguments{"query": "共通", "scope": "title"}, false); s["total"] != float64(0) {
		t.Fatal(s)
	}
	allCall(t, h, "search_all_boards", arguments{"query": "   "}, true)
	// A scoped client sees only its own data after the all-board writes.
	if s := invoke(t, h, "a", strings.Repeat("a", 64), "board_status", arguments{}, false); s["settings"].(arguments)["notice"] != "休止中" {
		t.Fatal(s)
	}
}

func TestAdminAllRequiresExplicitPolicy(t *testing.T) {
	path, _, d := tenantsFixture(t)
	for _, access := range []allAccess{{}, {OAuth: &oauthConfig{Issuer: "https://auth.example"}}, {OAuth: &oauthConfig{Issuer: "http://auth.example", Subject: "owner"}}, {OAuth: &oauthConfig{Issuer: "https://auth.example/path", Subject: "owner"}}, {Loopback: true, OAuth: &oauthConfig{Issuer: "https://auth.example", Subject: "owner", Socket: "../private"}}} {
		d.AdminAll = &access
		writeFixture(t, path, d)
		if _, err := loadDirectory(path); err == nil {
			t.Fatal("unusable management policy accepted")
		}
	}
}

func TestAdminOAuth(t *testing.T) {
	const issuer = "https://auth.example"
	const resource = "https://admin.example/mcp"
	config, root, d := tenantsFixture(t)
	sock := filepath.Join(filepath.Dir(config), "keys.sock")
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	keys := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "auth.example" || r.URL.Path != "/.well-known/jwks.json" || r.Header.Get("Authorization") != "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &signing.PublicKey, KeyID: "public", Algorithm: "RS256", Use: "sig"}}})
	})}
	go keys.Serve(listener)
	defer keys.Close()
	d.AdminAll = &allAccess{Loopback: true, OAuth: &oauthConfig{Issuer: issuer, Subject: "owner", Socket: sock}}
	writeFixture(t, config, d)
	h := tenantsHandler(t, config, root, true)
	for _, endpoint := range []string{metadataPath, metadataPath + allPath} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "https://admin.example"+endpoint, nil))
		if rr.Code != 200 || strings.Contains(rr.Body.String(), "owner") {
			t.Fatal("bad metadata")
		}
		mustContain(t, rr.Body.String(), issuer, resource, adminScope)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("POST", resource, nil))
	if rr.Code != 401 {
		t.Fatal(rr.Code)
	}
	mustContain(t, rr.Header().Get("WWW-Authenticate"), "https://admin.example"+metadataPath+allPath, adminScope)
	rpc(t, h, allPath, "malformed", "tools/list", arguments{}, 401, loopbackPeer)
	rpc(t, h, allPath, strings.Repeat("a", 64), "tools/list", arguments{}, 401, nil)
	for _, tc := range []struct {
		typ, iss, aud, sub, scope string
		life                      time.Duration
		code                      int
	}{
		{"at+jwt", issuer, resource, "owner", adminScope, time.Minute, 200},
		{"at+jwt", issuer, resource, "another", adminScope, time.Minute, 403},
		{"at+jwt", issuer, resource, "owner", "unrelated", time.Minute, 403},
		{"at+jwt", issuer, "https://other.example/mcp", "owner", adminScope, time.Minute, 401},
		{"at+jwt", "https://other.example", resource, "owner", adminScope, time.Minute, 401},
		{"at+jwt", issuer, resource, "owner", adminScope, -time.Minute, 401},
		{"JWT", issuer, resource, "owner", adminScope, time.Minute, 401},
	} {
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: signing}, (&jose.SignerOptions{}).WithType(jose.ContentType(tc.typ)).WithHeader("kid", "public"))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		token, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: tc.iss, Audience: jwt.Audience{tc.aud}, Subject: tc.sub, Expiry: jwt.NewNumericDate(now.Add(tc.life)), IssuedAt: jwt.NewNumericDate(now.Add(-2 * time.Minute)), ID: "test"}).Claims(arguments{"client_id": "client", "scope": tc.scope}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		rpc(t, h, allPath, token, "tools/call", arguments{"name": "list_boards", "arguments": arguments{}}, tc.code, nil)
	}
}
