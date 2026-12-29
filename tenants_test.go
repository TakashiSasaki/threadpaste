package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tenantsFixture(t *testing.T) (string, string, directory) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	d := directory{AdminHost: "admin.example", Boards: []tenant{
		{ID: "a", Name: "第一掲示板", Mark: "甲", WebHost: "one.example", Admin: true},
		{ID: "b", Name: "第二掲示板", Mark: "乙", WebHost: "two.example", Admin: true},
	}}
	return filepath.Join(dir, "boards.json"), filepath.Join(dir, "state"), d
}

func writeFixture(t *testing.T, path string, d directory) {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, b := range d.Boards {
		if err = os.WriteFile(filepath.Join(filepath.Dir(path), b.ID+".token"), []byte(strings.Repeat(b.ID, 64)), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func tenantsHandler(t *testing.T, config, root string, admin bool) http.Handler {
	t.Helper()
	h, closeAll, err := openTenants(config, root, admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	return h
}

func TestTenantBoundaries(t *testing.T) {
	config, root, d := tenantsFixture(t)
	writeFixture(t, config, d)
	op := tenantsHandler(t, config, root, true)
	web := tenantsHandler(t, config, root, false)
	call := func(id, tool string, args arguments, bad bool) arguments {
		t.Helper()
		return invoke(t, op, id, strings.Repeat(id, 64), tool, args, bad)
	}
	for _, b := range d.Boards {
		id := b.ID
		args := arguments{"request_id": "shared_test_id", "title": "記録", "body": "本文 " + b.Name, "image_url": "https://" + id + ".example/view"}
		for range 2 {
			p := call(id, "post_as_admin", args, false)
			if p["thread_id"] != float64(1) || p["number"] != float64(1) {
				t.Fatal(p)
			}
			r := call(id, "reply_as_admin", arguments{"request_id": "shared_response", "thread_id": 1, "body": "返信 " + b.Name, "sage": true}, false)
			if r["number"] != float64(2) {
				t.Fatal(r)
			}
		}
		args["body"] = "書き換え"
		call(id, "post_as_admin", args, true)
		call(id, "reply_as_admin", arguments{"request_id": "shared_response", "thread_id": 1, "body": "違う返信"}, true)
	}
	call("a", "set_board", arguments{"notice": "本日休業", "paused": true}, false)
	call("a", "set_thread", arguments{"thread_id": 1, "pinned": true, "locked": true}, false)
	for i, b := range d.Boards {
		other := d.Boards[1-i]
		id := b.ID
		status := call(id, "board_status", arguments{}, false)
		if status["board_id"] != id || status["name"] != b.Name || status["threads"] != float64(1) || status["replies"] != float64(1) || status["settings"].(arguments)["paused"] != (i == 0) {
			t.Fatal(status)
		}
		entry := call(id, "read_entry", arguments{"thread_id": 1, "number": 1}, false)
		if entry["body"] != "本文 "+b.Name || entry["image_url"] != "https://"+id+".example/view" || entry["by_admin"] != true {
			t.Fatal(entry)
		}
		reply := call(id, "read_entry", arguments{"thread_id": 1, "number": 2}, false)
		if reply["body"] != "返信 "+b.Name || reply["sage"] != true || reply["by_admin"] != true {
			t.Fatal(reply)
		}
		list := call(id, "list_threads", arguments{}, false)["threads"].([]any)
		if len(list) != 1 || list[0].(arguments)["locked"] != (i == 0) || list[0].(arguments)["pinned"] != (i == 0) {
			t.Fatal(list)
		}
		if r := call(id, "search_posts", arguments{"query": other.Name}, false); r["total"] != float64(0) {
			t.Fatal("cross-board search", r)
		}
		if r := call(id, "search_posts", arguments{"query": b.Name, "scope": "comments", "thread_id": 1}, false); r["total"] != float64(1) {
			t.Fatal(r)
		}
		rpc(t, op, b.endpoint(), strings.Repeat(other.ID, 64), "tools/call", arguments{"name": "set_board", "arguments": arguments{"paused": i != 0}}, 401, nil)
		req := httptest.NewRequest("GET", "https://"+strings.ToUpper(b.WebHost)+"/p/1?board="+other.ID, nil)
		req.Header.Set("X-Forwarded-Host", other.WebHost)
		res := httptest.NewRecorder()
		web.ServeHTTP(res, req)
		body := res.Body.String()
		mustContain(t, body, b.Name, "返信 "+b.Name, "★ 管理人", "https://"+id+".example/view")
		if strings.Contains(body, other.Name) || strings.Contains(body, "本日休業") != (i == 0) || strings.Contains(body, `id="write"`) != (i != 0) {
			t.Fatal("wrong board or state")
		}
		do(t, web, "GET", "https://"+b.WebHost+b.endpoint(), nil, 404)
	}
	for _, path := range []string{"/bbs/a/mcp?board=b", "/bbs/a/mcp/", "/bbs/c/mcp", "/bbs/%61/mcp", "/bbs/../a/mcp", "/mcp"} {
		rpc(t, op, path, strings.Repeat("a", 64), "tools/list", arguments{}, 404, nil)
	}
	for _, host := range []string{"admin.example", "unknown.example", "one.example.evil.example", "one.example:9999"} {
		res := httptest.NewRecorder()
		web.ServeHTTP(res, httptest.NewRequest("GET", "https://"+host+"/", nil))
		if res.Code != 404 || strings.Contains(res.Body.String(), "掲示板") {
			t.Fatal("unexpected default board", host)
		}
	}
	for _, test := range []struct {
		name string
		args arguments
	}{
		{"post_as_admin", arguments{"request_id": "bad", "body": "NG"}},
		{"post_as_admin", arguments{"request_id": "test-post", "body": "", "format": "code"}},
		{"post_as_admin", arguments{"request_id": "test-post", "body": "test", "image_url": "file:///x"}},
		{"reply_as_admin", arguments{"request_id": "test-reply", "thread_id": 99, "body": "不明"}},
		{"read_entry", arguments{"thread_id": 1, "number": 3}},
		{"search_posts", arguments{"query": ""}},
		{"set_board", arguments{}},
		{"set_board", arguments{"notice": strings.Repeat("あ", 513)}},
		{"set_thread", arguments{"thread_id": 1}},
		{"set_thread", arguments{"thread_id": 99, "locked": true}},
	} {
		call("a", test.name, test.args, true)
	}
}

func TestTenantConfiguration(t *testing.T) {
	config, root, d := tenantsFixture(t)
	for _, bad := range []string{
		"{}", `{"boards":[{"id":"..","name":"bbs","web_host":"one.example"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"*.example"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example","db":"/tmp/x"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example"}]} {}`,
		`{"boards":[{"id":"a","name":"bbs","admin":true}]}`,
		`{"boards":[{"id":"a","name":"bbs"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example"},{"id":"a","name":"x","web_host":"two.example"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example"},{"id":"b","name":"x","web_host":"one.example"}]}`,
		`{"admin_host":"admin.example","boards":[{"id":"a","name":"bbs","web_host":"admin.example"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_hosts":[]}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_hosts":["one.example",""]}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_hosts":["one.example","*.example"]}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_hosts":["one.example","one.example"]}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example","web_hosts":["one.example"]}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_hosts":["one.example","two.example"]},{"id":"b","name":"x","web_host":"two.example"}]}`,
		`{"boards":[{"id":"a","name":"bbs","web_host":"one.example"},{"id":"b","name":"x","web_hosts":["two.example","one.example"]}]}`,
		`{"admin_host":"admin.example","boards":[{"id":"a","name":"bbs","web_hosts":["one.example","admin.example"]}]}`,
	} {
		if err := os.WriteFile(config, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadDirectory(config); err == nil {
			t.Fatal("accepted bad config", bad)
		}
	}
	reject := func(admin bool) {
		t.Helper()
		if _, closeAll, err := openTenants(config, root, admin); err == nil {
			closeAll()
			t.Fatal("unsafe configuration accepted")
		}
	}
	writeFixture(t, config, d)
	if err := os.WriteFile(filepath.Join(filepath.Dir(config), "b.token"), []byte(strings.Repeat("a", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	reject(true)
	d.Boards[0].WebHost = ""
	d.Boards[1].Admin = false
	writeFixture(t, config, d)
	web := tenantsHandler(t, config, root, false)
	res := httptest.NewRecorder()
	web.ServeHTTP(res, httptest.NewRequest("GET", "https://one.example/", nil))
	if res.Code != 404 {
		t.Fatal("an admin-only board became visible")
	}
	op := tenantsHandler(t, config, root, true)
	rpc(t, op, "/bbs/b/mcp", strings.Repeat("b", 64), "tools/list", arguments{}, 404, nil)
	d.Boards = d.Boards[:1]
	writeFixture(t, config, d)
	reject(false)
	if err := os.Chmod(config, 0644); err != nil {
		t.Fatal(err)
	}
	reject(true)
}

func TestBoardIdentitySurvivesRenaming(t *testing.T) {
	file := filepath.Join(t.TempDir(), "board.db")
	old := openTest(t, file)
	addPost(t, old, post{Format: "text", Title: "旧データ", Body: "旧スレ"})
	old.Close()
	for _, name := range []string{"名前", "改名後"} {
		b, err := openTenant(file, tenant{ID: "a", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if p, err := b.get(t.Context(), 1); err != nil || p.Body != "旧スレ" {
			t.Fatal(p, err)
		}
		b.Close()
	}
	for _, id := range []string{"b", ""} {
		if b, err := openTenant(file, tenant{ID: id}); err == nil {
			b.Close()
			t.Fatal("reassigned database")
		}
	}
}

func TestTenantHostAliases(t *testing.T) {
	config, root, d := tenantsFixture(t)
	alias := strings.Repeat("a", 56) + ".onion"
	d.Boards[0].WebHost = ""
	d.Boards[0].WebHosts = []string{"one.example", alias}
	d.Boards[1].WebHosts = []string{"extra.example"}
	writeFixture(t, config, d)
	web := tenantsHandler(t, config, root, false)
	admin := tenantsHandler(t, config, root, true)
	const primary = "https://one.example"
	alternate := "http://" + alias
	post := url.Values{"key": {formKey(t, web, primary+"/new")}, "format": {"text"}, "body": {"共通の本文"}}
	for _, base := range []string{primary, alternate} {
		// A retry through another host must point to the same thread.
		if loc := do(t, web, "POST", base+"/new", post, 303).Header().Get("Location"); loc != "/p/1" {
			t.Fatalf("wrong redirect: %q", loc)
		}
	}
	reply := url.Values{"key": {formKey(t, web, alternate+"/p/1")}, "body": {">>1\n共通のレス"}}
	if loc := do(t, web, "POST", alternate+"/p/1/comments", reply, 303).Header().Get("Location"); loc != "/p/1#r2" {
		t.Fatal(loc)
	}
	invoke(t, admin, "a", strings.Repeat("a", 64), "set_thread", arguments{"thread_id": 1, "locked": true}, false)
	for _, base := range []string{primary, alternate} {
		thread := do(t, web, "GET", base+"/p/1", nil, 200).Body.String()
		mustContain(t, thread, "共通の本文", "共通のレス", "書き込み停止", `href="/p/1#r2"`)
		search := do(t, web, "POST", base+"/search", url.Values{"q": {"共通のレス"}}, 200).Body.String()
		mustContain(t, search, `href="/p/1#r2"`)
		for _, host := range []string{"one.example", alias, "two.example", d.AdminHost} {
			if strings.Contains(thread+search, host) {
				t.Fatal("rendered a deployment hostname")
			}
		}
		do(t, web, "POST", base+"/bbs/a/mcp", nil, 404)
	}
	for _, base := range []string{"https://two.example", "https://extra.example"} {
		do(t, web, "GET", base+"/p/1", nil, 404)
		mustContain(t, do(t, web, "GET", base+"/", nil, 200).Body.String(), "第二掲示板", "まだ投稿がありません")
	}
	// Aliases share board data, but browsers must still post to their own origin.
	req := httptest.NewRequest("POST", primary+"/new", strings.NewReader(post.Encode()))
	req.Header.Set("Origin", alternate)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res := httptest.NewRecorder()
	web.ServeHTTP(res, req)
	if res.Code != 403 {
		t.Fatalf("cross-origin submission returned %d", res.Code)
	}
}
