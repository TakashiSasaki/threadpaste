package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSearchTerms(t *testing.T) {
	b := testBoard(t)
	id := addPost(t, b, post{Title: "東京の本屋", Body: "古書店の使い方。Ｃ＋＋を使う_日本語100% 。", Format: "text"})
	other := addPost(t, b, post{Title: "日本語", Body: "Goのテスト", Format: "code"})
	key := rand.Text()
	for range 2 {
		if _, err := b.reply(t.Context(), id, key, comment{Body: ">>1\nＧＯ 日本語😀", Name: "ペンネーム", Sage: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query, scope string
		thread       int64
		want         string
	}{
		{"本屋", "", 0, "1.1"},
		{"本", "all", 0, "1.2 2.1 1.1"},
		{"日本語", "title", 0, "2.1"},
		{"日本語", "body", 0, "1.1"},
		{"日本語", "comments", 0, "1.2"},
		{"日本語", "comments", other, ""},
		{"日本語", "all", id, "1.2 1.1"},
		{"go　日本語", "all", 0, "1.2 2.1"},
		{"古書　東京", "", 0, "1.1"},
		{"古書　東京", "body", 0, ""},
		{"ペンネーム", "", 0, ""},
		{"本屋 GO", "", 0, ""},
		{"C++", "", 0, "1.1"},
		{"％", "", 0, "1.1"},
		{"_", "", 0, "1.1"},
		{"＞＞１", "", 0, "1.2"},
		{"😀", "", 0, "1.2"},
		{"*", "", 0, ""},
		{"OR", "", 0, ""},
		{`" OR "`, "", 0, ""},
		{"東京", "", other, ""},
		{"テスト", "", other, "2.1"},
	} {
		t.Run(tc.query+"-"+tc.scope, func(t *testing.T) {
			opt := searchOptions{Query: tc.query, Scope: tc.scope, Thread: tc.thread}
			if msg := opt.validate(); msg != "" {
				t.Fatal(msg)
			}
			hits, count, err := b.find(t.Context(), opt, 1)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, h := range hits {
				ids = append(ids, fmt.Sprintf("%d.%d", h.ID, h.Number))
			}
			if got := strings.Join(ids, " "); got != tc.want || count != len(ids) {
				t.Fatalf("got %q (total %d), want %q", got, count, tc.want)
			}
		})
	}
}

func TestSearchBackfill(t *testing.T) {
	file := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = old.Exec(schema + `
		INSERT INTO posts VALUES (1,'ex','題名','古い投稿','text',100,200,1);
		INSERT INTO comments VALUES(1,2,'old','','古いコメント',200,0);`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	for i := 0; i < 3; i++ {
		b := openTest(t, file)
		opt := searchOptions{Terms: []string{"古い"}}
		hits, count, err := b.find(t.Context(), opt, 1)
		if err != nil || count != 2 || hits[0].Number != 2 || hits[1].Number != 1 {
			t.Fatalf("round %d got %+v %v", i, hits, err)
		}
		if i == 1 {
			// Simulate a write from the pre-search version.
			if _, err = b.db.Exec("INSERT INTO posts(id,submission,title,body,format,created,bumped,replies) VALUES(2,'ex2','別件','新しい','text',500,500,0)"); err != nil {
				t.Fatal(err)
			}
		}
		if i == 2 {
			hits, count, err = b.find(t.Context(), searchOptions{Terms: []string{"新しい"}}, 1)
			if err != nil || count != 1 || hits[0].ID != 2 {
				t.Fatalf("missing later write: %+v %v", hits, err)
			}
		}
		b.Close()
	}
}

func TestSearchPagesAndEscaping(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	id := addPost(t, b, post{Title: "</span><script>test", Body: strings.Repeat("あ", 330) + "東京<svg>検索", Format: "text"})
	for i := 0; i < 51; i++ {
		if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: fmt.Sprintf("検索 %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	f := url.Values{"q": {"検索"}, "scope": {"comments"}, "thread": {"1"}}
	page := do(t, h, "POST", "/search", f, 200).Body.String()
	mustContain(t, page, `href="/p/1?page=2#r52"`, "<mark>検索</mark>", "51件", "1 / 3 ページ", `name="thread" value="1"`, `name="scope" value="comments"`)
	if strings.Contains(page, "<script>") || strings.Contains(page, "?q=") || strings.Count(page, `class="excerpt"`) != 20 {
		t.Fatal("unescaped or invalid results")
	}
	f.Set("page", "3")
	page = do(t, h, "POST", "/search", f, 200).Body.String()
	mustContain(t, page, `href="/p/1#r2"`, "3 / 3 ページ")
	f.Set("page", "4")
	do(t, h, "POST", "/search", f, 404)
	page = do(t, h, "GET", "/search?scope=body&q="+url.QueryEscape("東京"), nil, 200).Body.String()
	mustContain(t, page, "<mark>東京</mark>&lt;svg&gt;", "1件", "…")
	if strings.Contains(page, strings.Repeat("あ", 50)) || strings.Contains(page, "<svg>検索") {
		t.Fatal("bad excerpt")
	}
	do(t, h, "GET", "/search?thread=999", nil, 404)
	do(t, h, "GET", "/search?scope=invalid", nil, 400)
	do(t, h, "GET", "/search?page=-1", nil, 400)
	for _, s := range []string{"a b c d e f g h i", strings.Repeat("長", 129), "\x00"} {
		do(t, h, "POST", "/search", url.Values{"q": {s}}, 400)
	}
	mustContain(t, do(t, h, "POST", "/search", url.Values{"q": {"　 "}}, 200).Body.String(), "検索語を入力")
	mustContain(t, do(t, h, "POST", "/search", url.Values{"q": {"該当無し"}}, 200).Body.String(), "一致する投稿やコメントはありません")
}

func TestSearchIsolation(t *testing.T) {
	b := testBoard(t)
	id := addPost(t, b, post{Title: "スレ", Body: "日本語", Format: "text"})
	if _, err := b.read.Exec("UPDATE posts SET title='変更'"); err == nil {
		t.Fatal("query pool can write")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// Hold both search slots and snapshots. Normal reads and a write must
	// still have connections, and excess searches must not block them.
	for range cap(b.searchSlots) {
		tx, err := b.read.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var title string
		if err := tx.QueryRowContext(ctx, "SELECT title FROM posts WHERE id=?", id).Scan(&title); err != nil {
			t.Fatal(err)
		}
		b.searchSlots <- struct{}{}
	}
	r := do(t, b.handler(), "GET", "/search?q=日本", nil, 503)
	if r.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry hint")
	}
	if n, err := b.reply(ctx, id, rand.Text(), comment{Body: "まだ書ける"}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if p, err := b.get(ctx, id); err != nil || p.Replies != 1 {
		t.Fatal(p, err)
	}
	<-b.searchSlots
	hits, n, err := b.find(ctx, searchOptions{Thread: id, Terms: []string{"書ける"}}, 1)
	if err != nil || n != 1 || hits[0].Number != 2 {
		t.Fatal(hits, err)
	}
}

func TestMigrateFirstSearchIndex(t *testing.T) {
	file := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(schema + `
        CREATE VIRTUAL TABLE search_v1 USING fts5(title,body,post_id UNINDEXED,number UNINDEXED,content='',contentless_unindexed=1,tokenize='ascii');
        INSERT INTO posts(id,submission,title,body,format,created,bumped,replies) VALUES (1,'a','ABC','あの日','text',100,200,1),(10,'b','あの日','ＢＢＳ','text',250,250,0);
        INSERT INTO comments VALUES (1,2,'c','','あの日のメモ',200,0);
        INSERT INTO image_links VALUES(1,2,'https://example.org/1.jpg');
        INSERT INTO search_v1(title,body,post_id,number) VALUES ('','',1,1);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	b := openTest(t, file)
	for _, tc := range []struct {
		thread      int64
		word, scope string
		want        int
	}{
		{1, "あの日", "all", 2}, {10, "あの日", "all", 1}, {1, "あの日", "comments", 1}, {1, "あの日", "title", 0}, {10, "bbs", "body", 1}, {0, "t1", "all", 0}, {0, "あの日", "all", 3},
	} {
		hits, n, err := b.find(t.Context(), searchOptions{Thread: tc.thread, Terms: []string{tc.word}, Scope: tc.scope}, 1)
		if err != nil || n != tc.want {
			t.Errorf("%+v: %d %v", tc, n, err)
		}
		for _, h := range hits {
			if tc.thread != 0 && tc.thread != h.ID {
				t.Fatal("cross-thread match")
			}
		}
	}
	p, err := b.get(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := b.comments(t.Context(), p, 1)
	if err != nil || len(cs) != 1 || cs[0].Image != "https://example.org/1.jpg" {
		t.Fatal(cs, err)
	}
}
