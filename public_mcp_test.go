package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPublicCatalogAndBoardIsolation(t *testing.T) {
	config, root, d := tenantsFixture(t)
	d.Boards[0].MCPHosts = []string{"guide.example"}
	d.Boards[0].WebHosts = []string{"mirror.example"}
	writeFixture(t, config, d)
	h := tenantsHandler(t, config, root)
	const home = "one.example"
	sensitive := func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer fake")
		r.Header.Set("X-Threadpaste-Peer", "127.0.0.1")
		r.Header.Set("X-Forwarded-Host", "two.example")
	}
	args := arguments{"protocolVersion": "2025-11-25", "capabilities": arguments{}, "clientInfo": arguments{"name": "test", "version": "1"}}
	first := rpc(t, h, mcpPath, home, "initialize", args, 200, sensitive)
	info := first["serverInfo"].(arguments)
	if info["name"] != "threadpaste" || info["title"] != d.Boards[0].Name || info["version"] != version() {
		t.Fatal(info)
	}
	catalog := rpc(t, h, mcpPath, home, "tools/list", arguments{}, 200, nil)
	all := catalog["tools"].([]any)
	want := map[string]bool{"list_boards": true, "board_status": true, "list_threads": true, "search_posts": true, "read_entry": true, "create_thread": false, "reply": false}
	for _, item := range all {
		tool := item.(arguments)
		name := tool["name"].(string)
		read, ok := want[name]
		ann := tool["annotations"].(arguments)
		if !ok || ann["readOnlyHint"] != read || ann["destructiveHint"] != !read || ann["idempotentHint"] != true {
			t.Fatalf("bad annotation %s %v", name, ann)
		}
		delete(want, name)
		schema := tool["inputSchema"].(arguments)
		if schema["additionalProperties"] != false || tool["outputSchema"] == nil {
			t.Fatal(schema)
		}
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	raw, _ := json.Marshal([]any{first, catalog})
	for _, private := range []string{"board_id", "set_board", "set_thread", "as_admin", "search_all_boards", "securitySchemes", "admin.example", "two.example", "mirror.example", "fake", "oauth"} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatalf("private marker %q", private)
		}
	}
	for _, alias := range []string{"mirror.example", "guide.example", "two.example"} {
		got := rpc(t, h, mcpPath, alias, "tools/list", arguments{}, 200, sensitive)
		if !reflect.DeepEqual(catalog, got) {
			t.Fatal("different public tools on alias", alias)
		}
	}
	for _, path := range []string{"/", "/new", "/p/1", "/mcp/guide/", "/mcp/", "/mcp?x=1", "/webmcp.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://guide.example"+path, nil))
		if w.Code != 404 {
			t.Fatalf("MCP-only alias %s returned %d", path, w.Code)
		}
	}
	rpc(t, h, mcpPath, "unknown.example", "tools/list", arguments{}, 404, nil)
	for _, path := range []string{"/mcp/", "/mcp?board_id=b", "/%6dcp", "/bbs/a/mcp", "/oauth/mcp", "/ip/mcp", "/.well-known/oauth-protected-resource/mcp"} {
		rpc(t, h, path, home, "tools/list", arguments{}, 404, nil)
	}
	status := invoke(t, h, home, "board_status", arguments{}, false)
	if status["board_id"] != nil || status["name"] != d.Boards[0].Name {
		t.Fatal(status)
	}
	post := arguments{"request_id": "public-post-1", "title": " A ", "body": "投稿\r\n本文", "format": "markdown", "image_url": "https://images.example/a.png"}
	for _, host := range []string{home, "mirror.example", "guide.example"} {
		if p := invoke(t, h, host, "create_thread", post, false); p["permalink"] != "/p/1#r1" {
			t.Fatal(p)
		}
	}
	reply := arguments{"thread_id": 1, "request_id": "public-reply-2", "body": ">>1\n返信", "name": " 読者 ", "sage": true}
	if r := invoke(t, h, "guide.example", "reply", reply, false); r["number"] != float64(2) {
		t.Fatal(r)
	}
	r := invoke(t, h, home, "read_entry", arguments{"thread_id": 1, "number": 2}, false)
	if r["name"] != "読者" || r["by_admin"] != false || r["sage"] != true || r["permalink"] != "/p/1#r2" {
		t.Fatal(r)
	}
	if r := invoke(t, h, home, "read_entry", arguments{"thread_id": 1, "number": 1}, false); r["title"] != "A" || r["body"] != "投稿\n本文" || r["format"] != "markdown" || r["by_admin"] != false || r["image_url"] != post["image_url"] {
		t.Fatal(r)
	}
	if r := invoke(t, h, home, "search_posts", arguments{"query": "返信"}, false); r["total"] != float64(1) {
		t.Fatal(r)
	}
	if r := invoke(t, h, "two.example", "list_threads", arguments{}, false); len(r["threads"].([]any)) != 0 {
		t.Fatal("cross-board data")
	}
	if r := invoke(t, h, home, "list_threads", arguments{}, false); len(r["threads"].([]any)) != 1 {
		t.Fatal("bad replay")
	}
	view := do(t, h, "GET", "https://mirror.example/p/1", nil, 200).Body.String()
	mustContain(t, view, "読者", "返信", "/webmcp.js", "/mcp/guide/")
	if strings.Contains(view, `class="staff"`) {
		t.Fatal("admin badge")
	}
}

func TestPublicPermissionsAndReplay(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	const host = "one.example"
	post := arguments{"request_id": "same-submission", "body": "初回"}
	invoke(t, h, host, "create_thread", post, false)
	post["body"] = "変更"
	invoke(t, h, host, "create_thread", post, true)
	post["body"] = "初回"
	for _, name := range []string{"管理人", " ★", "★ 管理人", "bad\nname"} {
		invoke(t, h, host, "reply", arguments{"thread_id": 1, "request_id": "reserved-name", "name": name, "body": "不可"}, true)
	}
	for _, raw := range []string{"", " ", strings.Repeat("文", maxText+1)} {
		invoke(t, h, host, "create_thread", arguments{"request_id": "invalid-body", "body": raw}, true)
	}
	reply := arguments{"thread_id": 1, "request_id": "same-response", "body": "一般返信"}
	invoke(t, h, host, "reply", reply, false)
	if _, err := b.adminPost(t.Context(), postInput{Request: "same-submission", Body: "管理人専用"}); err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := b.setThread(t.Context(), 1, nil, &yes); err != nil {
		t.Fatal(err)
	}
	invoke(t, h, host, "reply", reply, false)
	reply["request_id"] = "blocked-reply"
	invoke(t, h, host, "reply", reply, true)
	if _, err := b.configure(t.Context(), nil, &yes); err != nil {
		t.Fatal(err)
	}
	post["request_id"] = "blocked-create"
	invoke(t, h, host, "create_thread", post, true)
	if s, err := b.status(t.Context(), struct{}{}); err != nil || s.Threads != 2 || s.Replies != 1 || !s.Settings.Paused {
		t.Fatal(s, err)
	}
}

func TestPublicRejectsAdminAndExtraFields(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	for _, name := range []string{"set_board", "set_thread", "post_as_admin", "reply_as_admin", "search_all_boards", "list_boards", "create_thread", "reply", "board_status", "search_posts"} {
		fields := arguments{"request_id": "invalid-privilege", "body": "no", "by_admin": true, "admin": true, "pinned": true, "locked": false, "board_id": "x"}
		switch name {
		case "set_board":
			fields = arguments{"paused": true}
		case "post_as_admin":
			fields = arguments{"request_id": "should-never-work", "body": "no"}
		case "list_boards":
			fields = arguments{"board_id": "b"}
		}
		data, _ := json.Marshal(arguments{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": arguments{"name": name, "arguments": fields}})
		req := httptest.NewRequest("POST", "https://one.example/mcp", bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-Threadpaste-Peer", "127.0.0.1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var msg struct {
			Error  *struct{ Code int }
			Result struct{ IsError bool }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &msg) != nil || (msg.Error == nil && !msg.Result.IsError) {
			t.Fatalf("accepted %s: %d %s", name, w.Code, w.Body)
		}
	}
	if s, err := b.status(t.Context(), struct{}{}); err != nil || s.Threads != 0 || s.Replies != 0 || s.Settings.Paused {
		t.Fatal(s, err)
	}
}

func TestPublicMCPTransport(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	for _, host := range []string{"one.example", "127.0.0.1:1234", "localhost:1234", "[::1]:1234", "mirror.onion"} {
		scheme := "http://"
		if host == "one.example" {
			scheme = "https://"
		}
		rpc(t, h, mcpPath, host, "tools/list", arguments{}, 200, func(r *http.Request) {
			r.Header.Set("Origin", scheme+host)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		})
		for _, origin := range []string{"", "null", "https://other.example", scheme + host + "/"} {
			rpc(t, h, mcpPath, host, "tools/list", arguments{}, 403, func(r *http.Request) {
				r.Header.Set("Origin", origin)
				r.Header.Set("Sec-Fetch-Site", "same-origin")
			})
		}
	}
	rpc(t, h, mcpPath, "one.example", "tools/list", arguments{}, 403, func(r *http.Request) {
		r.Header.Add("Origin", "https://one.example")
		r.Header.Add("Origin", "https://one.example")
	})
	for _, tc := range []struct {
		method, body string
		status       int
	}{
		{"GET", "", 405}, {"DELETE", "", 405}, {"POST", strings.Repeat(" ", maxMCPRequest+1), 413},
		{"POST", "\xff", 400}, {"POST", `[{"id":1,"jsonrpc":"2.0","method":"ping"}]`, 400},
	} {
		req := httptest.NewRequest(tc.method, mcpPath, strings.NewReader(tc.body))
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Fatalf("got %d expected %d", res.Code, tc.status)
		}
	}
}
