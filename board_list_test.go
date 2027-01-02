package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestPublicBoardListByHost(t *testing.T) {
	config, root, _ := tenantsFixture(t)
	d := directory{PublicBoardList: true, Boards: []tenant{
		{ID: "shared-id", Name: "総合", Subtitle: "本日 <開店> & 受付中",
			WebHosts: []string{"alpha.onion", "alpha.example", "other.example", "other.onion"},
			MCPHosts: []string{"guide.example", "guide.onion"}},
		{ID: "hidden-id", Name: "匿名板", WebHosts: []string{"beta.onion"}},
		{ID: "web-id", Name: "読書会", WebHost: "books.example"},
		{ID: "empty-id", Name: "空の板", WebHosts: []string{"empty.example", "empty.onion"}},
	}}
	writeFixture(t, config, d)
	h := tenantsHandler(t, config, root)
	for _, tc := range []struct {
		host        string
		names, urls []string
		current     int
		excluded    []string
	}{
		{"other.example", []string{"総合", "読書会", "空の板"}, []string{"https://alpha.example/", "https://books.example/", "https://empty.example/"}, 0, []string{"匿名板", ".onion"}},
		{"OTHER.ONION", []string{"総合", "匿名板", "空の板"}, []string{"http://alpha.onion/", "http://beta.onion/", "http://empty.onion/"}, 0, []string{"読書会", ".example"}},
		{"books.example", []string{"総合", "読書会", "空の板"}, []string{"https://alpha.example/", "https://books.example/", "https://empty.example/"}, 1, []string{"匿名板", ".onion"}},
		{"beta.onion", []string{"総合", "匿名板", "空の板"}, []string{"http://alpha.onion/", "http://beta.onion/", "http://empty.onion/"}, 1, []string{"読書会", ".example"}},
	} {
		t.Run(tc.host, func(t *testing.T) {
			actual := invoke(t, h, tc.host, "list_boards", arguments{}, false)
			items := actual["boards"].([]any)
			if len(items) != len(tc.names) {
				t.Fatal(items)
			}
			for i, item := range items {
				want := arguments{"name": tc.names[i], "url": tc.urls[i], "mcp_url": tc.urls[i] + "mcp", "current": i == tc.current}
				if i == 0 {
					want["subtitle"] = d.Boards[0].Subtitle
				}
				if !reflect.DeepEqual(item, want) {
					t.Fatalf("got %v want %v", item, want)
				}
			}
			reply := rpc(t, h, mcpPath, tc.host, "tools/call", arguments{"name": "list_boards", "arguments": arguments{}}, 200, func(r *http.Request) {
				r.Header.Set("X-Forwarded-Host", "fake.example")
				r.Header.Set("Forwarded", "host=beta.onion")
			})
			if !reflect.DeepEqual(reply["structuredContent"], actual) {
				t.Fatal("untrusted headers affected directory")
			}
			if tc.current == 0 {
				alias := "guide.example"
				if strings.HasSuffix(strings.ToLower(tc.host), ".onion") {
					alias = "guide.onion"
				}
				if !reflect.DeepEqual(actual, invoke(t, h, alias, "list_boards", arguments{}, false)) {
					t.Fatal("MCP alias mismatch")
				}
			}
			html := do(t, h, "GET", "https://"+tc.host+"/?sort=new", nil, 200).Body.String()
			mustContain(t, html, `class="board-list"`, "板一覧", "現在の板", "スレッド一覧", "本日 &lt;開店&gt; &amp; 受付中")
			if strings.Count(html, `class="board-name"`) != len(tc.names) || strings.Count(html, `class="here"`) != 1 {
				t.Fatal("wrong number of boards or current markers")
			}
			for i, url := range tc.urls {
				if i == tc.current {
					mustContain(t, html, `href="/" rel="noreferrer" aria-current="page"`)
					continue
				}
				mustContain(t, html, `href="`+url+`" rel="noreferrer"`, tc.names[i])
			}
			raw, _ := json.Marshal(reply)
			for _, s := range append(tc.excluded, "other.onion", "other.example", "guide.", "board_id", "shared-id", "web-id", "hidden-id", "empty-id", "fake.example", "<開店>") {
				if strings.Contains(html, s) || strings.Contains(string(raw), s) {
					t.Fatal("unexpected value", s)
				}
			}
			for _, path := range []string{"/new", "/search", "/webmcp.js"} {
				raw := do(t, h, "GET", "https://"+tc.host+path, nil, 200).Body.String()
				if strings.Contains(raw, `class="board-list"`) || strings.Contains(raw, "empty.example") || strings.Contains(raw, "empty.onion") {
					t.Fatal("directory data outside index", path)
				}
			}
		})
	}
	admin := localHandler(t, root, "all", d.Boards...)
	all := invoke(t, admin, localHost, "list_boards", arguments{}, false)["boards"].([]any)
	if len(all) != len(d.Boards) {
		t.Fatal("admin must include all boards")
	}
	for i, row := range all {
		v := row.(arguments)
		if v["board_id"] != d.Boards[i].ID || v["name"] != d.Boards[i].Name || v["url"] != nil {
			t.Fatal(v)
		}
	}
}

func TestSingleAndUnlistedBoards(t *testing.T) {
	config, root, d := tenantsFixture(t)
	d.Boards[0].WebHosts = []string{"mirror.example", "first.onion", "alternate.onion"}
	writeFixture(t, config, d)
	private := tenantsHandler(t, config, root)
	if html := do(t, private, "GET", "https://one.example/", nil, 200).Body.String(); strings.Contains(html, "板一覧") || strings.Contains(html, d.Boards[1].Name) {
		t.Fatal("legacy sites linked by default")
	}
	entries := invoke(t, private, "one.example", "list_boards", arguments{}, false)["boards"].([]any)
	if len(entries) != 1 || entries[0].(arguments)["url"] != "/" {
		t.Fatal(entries)
	}
	d.PublicBoardList = true
	writeFixture(t, config, d)
	web := tenantsHandler(t, config, root)
	for _, host := range []string{"first.onion", "alternate.onion"} {
		html := do(t, web, "GET", "http://"+host+"/", nil, 200).Body.String()
		if strings.Contains(html, "板一覧") || strings.Contains(html, ".example") {
			t.Fatal("aliases counted as boards or mixed routes")
		}
		got := invoke(t, web, host, "list_boards", arguments{}, false)["boards"].([]any)
		if len(got) != 1 || got[0].(arguments)["url"] != "http://first.onion/" || got[0].(arguments)["current"] != true {
			t.Fatal(got)
		}
	}
	h := testBoard(t).handler()
	got := invoke(t, h, "untrusted.example", "list_boards", arguments{}, false)["boards"].([]any)
	if len(got) != 1 || got[0].(arguments)["url"] != "/" || got[0].(arguments)["mcp_url"] != "/mcp" {
		t.Fatal(got)
	}
	writeFixture(t, config, directory{PublicBoardList: true, AdminLocal: "all", Boards: []tenant{{ID: "x", Name: "X"}}})
	if _, err := loadDirectory(config); err == nil {
		t.Fatal("public setting leaked into admin profile")
	}
}
