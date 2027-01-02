package main

import (
	"testing"
)

func TestAllBoards(t *testing.T) {
	config, root, d := tenantsFixture(t)
	writeFixture(t, config, d)
	tenantsHandler(t, config, root)
	h := localHandler(t, root, "all", d.Boards...)
	tools := rpc(t, h, mcpPath, localHost, "tools/list", arguments{}, 200, nil)["tools"].([]any)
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
		invoke(t, h, localHost, "set_board", arguments{"board_id": id, "paused": true}, true)
	}
	for _, id := range []string{"a", "b"} {
		status := invoke(t, h, localHost, "board_status", arguments{"board_id": id}, false)
		if status["board_id"] != id || status["settings"].(arguments)["paused"] != false {
			t.Fatal(status)
		}
		post := arguments{"board_id": id, "request_id": "identical-post", "body": "共同 " + id}
		for range 2 {
			p := invoke(t, h, localHost, "post_as_admin", post, false)
			if p["number"] != float64(1) {
				t.Fatal(p)
			}
		}
		invoke(t, h, localHost, "reply_as_admin", arguments{"board_id": id, "thread_id": 1, "request_id": "identical-reply", "body": "共通 レス " + id}, false)
		entry := invoke(t, h, localHost, "read_entry", arguments{"board_id": id, "thread_id": 1, "number": 2}, false)
		if entry["body"] != "共通 レス "+id || entry["by_admin"] != true {
			t.Fatal(entry)
		}
		if s := invoke(t, h, localHost, "search_posts", arguments{"board_id": id, "query": "共通"}, false); s["total"] != float64(1) {
			t.Fatal(s)
		}
		invoke(t, h, localHost, "search_posts", arguments{"board_id": id, "query": "共通", "page": 2}, true)
	}
	invoke(t, h, localHost, "set_board", arguments{"board_id": "a", "paused": true, "notice": "休止中"}, false)
	invoke(t, h, localHost, "set_thread", arguments{"board_id": "a", "thread_id": 1, "pinned": true, "locked": true}, false)
	boards := invoke(t, h, localHost, "list_boards", arguments{}, false)["boards"].([]any)
	if len(boards) != 2 {
		t.Fatal(boards)
	}
	for _, raw := range boards {
		b := raw.(arguments)
		id := b["board_id"].(string)
		if b["threads"] != float64(1) || b["replies"] != float64(1) || b["settings"].(arguments)["paused"] != (id == "a") {
			t.Fatal(b)
		}
		thread := invoke(t, h, localHost, "list_threads", arguments{"board_id": id}, false)["threads"].([]any)[0].(arguments)
		if thread["locked"] != (id == "a") || thread["pinned"] != (id == "a") {
			t.Fatal(thread)
		}
	}
	result := invoke(t, h, localHost, "search_all_boards", arguments{"query": "共通 レス", "scope": "comments"}, false)
	hits := result["results"].([]any)
	if result["total"] != float64(2) || len(hits) != 2 || hits[0].(arguments)["board_id"] == hits[1].(arguments)["board_id"] {
		t.Fatal(result)
	}
	if s := invoke(t, h, localHost, "search_all_boards", arguments{"query": "共通", "scope": "title"}, false); s["total"] != float64(0) {
		t.Fatal(s)
	}
	invoke(t, h, localHost, "search_all_boards", arguments{"query": "   "}, true)
	// A scoped client sees only its own data after the all-board writes.
	if s := invoke(t, localHandler(t, root, "board", d.Boards[0]), localHost, "board_status", arguments{}, false); s["settings"].(arguments)["notice"] != "休止中" {
		t.Fatal(s)
	}
}
