package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rpc(t *testing.T, h http.Handler, endpoint string, token string, method string, params any, status int, change func(*http.Request)) map[string]any {
	t.Helper()
	msg, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "https://admin.example"+endpoint, bytes.NewReader(msg))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if change != nil {
		change(req)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("RPC %s: %d, want %d: %.220s", method, res.Code, status, res.Body.String())
	}
	if token != "" && strings.Contains(res.Body.String(), token) {
		t.Fatal("credential included in response")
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

func invoke(t *testing.T, h http.Handler, id, token, name string, args arguments, bad bool) arguments {
	t.Helper()
	r := rpc(t, h, "/bbs/"+id+"/mcp", token, "tools/call", arguments{"name": name, "arguments": args}, 200, nil)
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
	token := strings.Repeat("a", 64)
	h := b.operatorHTTP("admin.example", token)
	search := func(page int, bad bool) arguments {
		t.Helper()
		return invoke(t, h, "demo", token, "search_posts", arguments{"query": "検索", "page": page}, bad)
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
	endpoint := b.tenant.endpoint()
	token := strings.Repeat("a", 64)
	h := b.operatorHTTP("admin.example", token)
	for _, test := range []struct {
		want   int
		token  string
		change func(*http.Request)
	}{
		{401, "", nil},
		{401, strings.Repeat("b", 64), nil},
		{403, token, func(r *http.Request) { r.Host = "public.example" }},
		{403, token, func(r *http.Request) { r.Header.Add("Origin", "") }},
		{403, token, func(r *http.Request) { r.Header.Add("Origin", "https://admin.example") }},
		{403, token, func(r *http.Request) { r.URL.RawQuery = "board=x" }},
		{403, token, func(r *http.Request) { r.URL.Path = "/" }},
		{405, token, func(r *http.Request) { r.Method = "GET" }},
		{401, token, func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+token) }},
	} {
		rpc(t, h, endpoint, test.token, "tools/list", arguments{}, test.want, test.change)
	}
	do(t, b.handler(), "POST", endpoint, nil, 404)
	args := arguments{"protocolVersion": "2025-11-25", "capabilities": arguments{}, "clientInfo": arguments{"name": "test", "version": "1"}}
	info := rpc(t, h, endpoint, token, "initialize", args, 200, nil)["serverInfo"].(arguments)
	if info["name"] != "threadpaste-demo" || info["title"] != "案内所 管理" || info["version"] != version() {
		t.Fatal(info)
	}
	catalog := rpc(t, h, endpoint, token, "tools/list", arguments{}, 200, nil)["tools"].([]any)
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

func TestTokenFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "private")
	valid := strings.Repeat("c", 64)
	for _, data := range []string{"", "short", strings.ToUpper(valid), valid + "\n\n", valid + " "} {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readToken(file); err == nil {
			t.Fatal("bad token accepted")
		}
	}
	if err := os.WriteFile(file, []byte(valid+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readToken(file); got != valid || err != nil {
		t.Fatal("valid token rejected")
	}
	if err := os.Symlink(file, file+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := readToken(file + ".link"); err == nil {
		t.Fatal("followed symlink")
	}
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err := readToken(file); err == nil {
		t.Fatal("group-readable token accepted")
	}
}
