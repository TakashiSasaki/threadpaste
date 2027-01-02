package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const localHost = "127.0.0.1:18788"

func rpc(t *testing.T, h http.Handler, endpoint, host, method string, params any, status int, change func(*http.Request)) map[string]any {
	t.Helper()
	msg, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", endpoint, bytes.NewReader(msg))
	req.Host = host
	if host == localHost {
		req.RemoteAddr = "127.0.0.1:54321"
		req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 18788}))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	if change != nil {
		change(req)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("RPC %s: %d, want %d: %.220s", method, res.Code, status, res.Body.String())
	}
	if res.Header().Get("WWW-Authenticate") != "" || res.Header().Get("Set-Cookie") != "" {
		t.Fatal("unexpected challenge or cookie")
	}
	if status != 200 {
		return nil
	}
	if !strings.Contains(res.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("cacheable response")
	}
	var response struct {
		Result map[string]any `json:"result"`
		Error  any            `json:"error"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil || response.Error != nil || response.Result == nil {
		t.Fatalf("RPC %s failed: %v %.300s", method, err, res.Body.String())
	}
	return response.Result
}

type arguments = map[string]any

func invoke(t *testing.T, h http.Handler, host, name string, args arguments, bad bool) arguments {
	t.Helper()
	r := rpc(t, h, mcpPath, host, "tools/call", arguments{"name": name, "arguments": args}, 200, nil)
	isError, _ := r["isError"].(bool)
	if isError != bad {
		t.Fatalf("%s unexpected error flag: %v", name, r)
	}
	if bad {
		return nil
	}
	return r["structuredContent"].(map[string]any)
}

func TestOperatorSearchPages(t *testing.T) {
	b := testBoard(t)
	b.tenant = tenant{ID: "demo", Name: "案内所"}
	h := adminHTTP(b.operatorServer())
	search := func(page int, bad bool) arguments {
		t.Helper()
		return invoke(t, h, localHost, "search_posts", arguments{"query": "検索", "page": page}, bad)
	}
	if r := search(1, false); r["total"] != float64(0) || len(r["results"].([]any)) != 0 {
		t.Fatal(r)
	}
	id := addPost(t, b, post{Title: "検索", Body: "本文", Format: "text"})
	for range hitsPerPage {
		if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: "検索"}); err != nil {
			t.Fatal(err)
		}
	}
	for page, want := range map[int]int{1: hitsPerPage, 2: 1} {
		r := search(page, false)
		if r["total"] != float64(hitsPerPage+1) || len(r["results"].([]any)) != want {
			t.Fatalf("page %d: %v", page, r)
		}
	}
	search(3, true)
}

func TestOperatorTransport(t *testing.T) {
	b := testBoard(t)
	b.tenant = tenant{ID: "demo", Name: "案内所"}
	h := adminHTTP(b.operatorServer())
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "public.example" },
		func(r *http.Request) { r.Host = "localhost:18787" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.5:1234" },
		func(r *http.Request) { r.RemoteAddr = "bad" },
		func(r *http.Request) { *r = *r.WithContext(context.Background()) },
		func(r *http.Request) {
			*r = *r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4zero, Port: 18788}))
		},
		func(r *http.Request) { r.Header.Add("Origin", "") },
		func(r *http.Request) { r.Header.Add("Origin", "http://"+localHost) },
	} {
		rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 403, change)
	}
	for _, key := range []string{"X-Threadpaste-Peer", "X-Real-IP", "Forwarded", "X-Forwarded-Host", "X-Forwarded-For", "X-Mcp-Peer", "Via", "Sec-Fetch-Mode", "Sec-Fetch-Site"} {
		rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 403, func(r *http.Request) { r.Header.Set(key, "127.0.0.1") })
	}
	for _, path := range []string{"/", "/mcp/", "/mcp?board=a", "/m%63p", "/bbs/demo/mcp", "/.well-known/oauth-protected-resource"} {
		rpc(t, h, path, localHost, "tools/list", arguments{}, 404, nil)
	}
	rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 405, func(r *http.Request) { r.Method = "GET" })
	rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 200, func(r *http.Request) { r.Host = "localhost:18788" })
	args := arguments{"protocolVersion": "2025-11-25", "capabilities": arguments{}, "clientInfo": arguments{"name": "test", "version": "1"}}
	info := rpc(t, h, mcpPath, localHost, "initialize", args, 200, nil)["serverInfo"].(arguments)
	if info["name"] != "threadpaste-demo" || info["title"] != "案内所 管理" || info["version"] != version() {
		t.Fatal(info)
	}
	catalog := rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 200, nil)["tools"].([]any)
	if len(catalog) != 8 {
		t.Fatal("unexpected operator catalog")
	}
	for _, item := range catalog {
		tool := item.(arguments)
		ann := tool["annotations"].(arguments)
		read, _ := ann["readOnlyHint"].(bool)
		want := map[string]bool{"list_threads": true, "board_status": true, "read_entry": true, "search_posts": true}[tool["name"].(string)]
		if read != want || ann["destructiveHint"] != !read {
			t.Fatal(ann)
		}
	}
}

func TestBoardControls(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "board.db")
	b, op := openTest(t, file), openTest(t, file)
	h := b.handler()
	key := rand.Text()
	postForm := url.Values{"key": {key}, "body": {"本文"}, "format": {"text"}, "admin": {"true"}, "pinned": {"1"}}
	replyForm := url.Values{"key": {rand.Text()}, "body": {"コメント"}, "admin": {"1"}}
	do(t, h, "POST", "/new", postForm, 303)
	do(t, h, "POST", "/p/1/comments", replyForm, 303)
	for _, name := range []string{"管理人", "★ 管理人", "★"} {
		do(t, h, "POST", "/p/1/comments", url.Values{"key": {rand.Text()}, "body": {"a"}, "name": {name}}, 422)
	}
	if strings.Contains(do(t, h, "GET", "/p/1", nil, 200).Body.String(), `class="staff"`) {
		t.Fatal("public form can claim admin badge")
	}
	addPost(t, b, post{Title: "新着", Body: "テスト", Format: "text"})
	ctx := t.Context()
	on, off := true, false
	state, err := op.setThread(ctx, 1, &on, &on)
	if err != nil || !state.Pinned || !state.Locked {
		t.Fatal(state, err)
	}
	for _, newest := range []bool{false, true} {
		list, _, err := b.list(ctx, newest, 1)
		if err != nil || len(list) != 2 || (list[0].ID == 2) != newest {
			t.Fatal(list, err)
		}
	}
	locked := do(t, h, "GET", "/p/1", nil, 200).Body.String()
	mustContain(t, locked, "このスレは書き込みを停止")
	top, _, _ := strings.Cut(locked, `<section id="comments"`)
	mustContain(t, top, "固定", `class="lock">書き込み停止`)
	if strings.Contains(locked, `id="write"`) {
		t.Fatal("locked form visible")
	}
	do(t, h, "POST", "/p/1/comments", replyForm, 303)
	draft := url.Values{"key": {rand.Text()}, "body": {"大事な下書き"}, "format": {"text"}}
	mustContain(t, do(t, h, "POST", "/p/1/comments", draft, 409).Body.String(), "大事な下書き", "disabled")
	// Check the board-wide pause from a second reader with a fresh quota.
	first := h
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.0.2.8:8000"
		first.ServeHTTP(w, r)
	})
	note := "<b>お知らせ</b>"
	if _, err := op.configure(ctx, &note, &on); err != nil {
		t.Fatal(err)
	}
	mustContain(t, do(t, h, "GET", "/", nil, 200).Body.String(), "&lt;b&gt;お知らせ", "休止")
	do(t, h, "POST", "/new", postForm, 303)
	mustContain(t, do(t, h, "POST", "/new", draft, 409).Body.String(), "大事な下書き", "disabled")
	do(t, h, "POST", "/p/2/comments", draft, 409)
	if _, err := op.adminReply(ctx, replyInput{Request: "test-admin", ID: 1, Body: "管理返信"}); err != nil {
		t.Fatal(err)
	}
	mustContain(t, do(t, h, "GET", "/p/1", nil, 200).Body.String(), `class="staff"`, "★ 管理人", "管理返信")
	if s, err := op.configure(ctx, nil, &off); err != nil || s.Notice != note || s.Paused {
		t.Fatal(s, err)
	}
	if s, err := op.setThread(ctx, 1, nil, &off); err != nil || s.Locked || !s.Pinned {
		t.Fatal(s, err)
	}
	do(t, h, "POST", "/p/1/comments", draft, 303)
	if s, err := op.status(ctx, struct{}{}); err != nil || s.Threads != 2 || s.Replies != 3 {
		t.Fatal(s, err)
	}
}

func TestPrivateConfigurationFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := privateFile(file, 4); err != nil || string(got) != "data" {
		t.Fatal(err)
	}
	if err := os.Symlink(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := privateFile(file+".link", 4); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err := privateFile(file, 3); err == nil {
		t.Fatal("read too much data")
	}
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := privateFile(file, 4); err == nil {
		t.Fatal("group-readable config accepted")
	}
}
