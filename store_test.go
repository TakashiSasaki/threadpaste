package main

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

func openTest(t *testing.T, file string) *board {
	t.Helper()
	b, err := openBoard(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.db.Close() })
	return b
}

func testBoard(t *testing.T) *board {
	t.Helper()
	return openTest(t, filepath.Join(t.TempDir(), "掲示板 #1.db"))
}

func addPost(t *testing.T, b *board, p post) int64 {
	t.Helper()
	id, err := b.create(t.Context(), rand.Text(), p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestWriteRetryAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "永続化 #1.db")
	b := openTest(t, path)
	p := post{Title: "テスト", Body: "a\nb\n", Format: "text"}
	key := rand.Text()
	for i := 0; i < 2; i++ {
		id, err := b.create(ctx, key, p)
		if err != nil || id != 1 {
			t.Fatalf("create: %d %v", id, err)
		}
	}
	p.Body = "他の内容"
	if _, err := b.create(ctx, key, p); !errors.Is(err, errReused) {
		t.Fatal(err)
	}
	commentKey := rand.Text()
	c := comment{Body: ">>1\nここに返信", Name: "名無し", Sage: true}
	for i := 0; i < 2; i++ {
		n, err := b.reply(ctx, 1, commentKey, c)
		if n != 2 || err != nil {
			t.Fatalf("reply: %d %v", n, err)
		}
	}
	c.Sage = false
	if _, err := b.reply(ctx, 1, commentKey, c); !errors.Is(err, errReused) {
		t.Fatal(err)
	}
	if _, err := b.reply(ctx, 42, rand.Text(), c); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := b.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openTest(t, path)
	got, err := reopened.get(ctx, 1)
	if err != nil || got.Body != "a\nb\n" || got.Replies != 1 || got.Bumped != got.Created {
		t.Fatalf("%+v %v", got, err)
	}
	rows, err := reopened.comments(ctx, got, 1)
	if err != nil || len(rows) != 1 || rows[0].Body != c.Body || !rows[0].Sage || rows[0].Name != c.Name {
		t.Fatalf("%+v %v", rows, err)
	}
}

func TestConcurrentCommentNumbers(t *testing.T) {
	b := testBoard(t)
	ctx := t.Context()
	p := post{Title: "テスト", Body: "test", Format: "text"}
	id, other := addPost(t, b, p), addPost(t, b, p)
	const total = 121
	// Retry the same requests in parallel with other clicks.
	var wg sync.WaitGroup
	nums := make(chan int, total*2)
	for i := 0; i < total; i++ {
		key := rand.Text()
		for range 2 {
			wg.Go(func() {
				n, err := b.reply(ctx, id, key, comment{Body: fmt.Sprintf("返信 %d", i)})
				if err != nil {
					t.Error(err)
					return
				}
				nums <- n
			})
		}
	}
	wg.Wait()
	close(nums)
	count := map[int]int{}
	for n := range nums {
		count[n]++
	}
	for n := 2; n <= total+1; n++ {
		if count[n] != 2 {
			t.Fatalf("#%d returned %d times", n, count[n])
		}
	}
	got, err := b.get(ctx, id)
	if err != nil || got.Replies != total {
		t.Fatalf("%+v %v", got, err)
	}
	n := 2
	for page := 1; page <= pageOf(total+1); page++ {
		comments, err := b.comments(ctx, got, page)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range comments {
			if c.Number != n || pageOf(c.Number) != page {
				t.Fatalf("number=%d want=%d on page=%d", c.Number, n, page)
			}
			n++
		}
	}
	if n != total+2 {
		t.Fatalf("missing comments, next=%d", n)
	}
	if n, err := b.reply(ctx, other, rand.Text(), comment{Body: "別スレ"}); n != 2 || err != nil {
		t.Fatalf("other thread: %d %v", n, err)
	}
}

func TestFailedReplyRollsBack(t *testing.T) {
	b := testBoard(t)
	ctx := t.Context()
	id := addPost(t, b, post{Title: "test", Body: "1", Format: "text"})
	if _, err := b.db.Exec("CREATE TRIGGER test_failure BEFORE INSERT ON comments BEGIN SELECT RAISE(ABORT,'test'); END;"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reply(ctx, id, rand.Text(), comment{Body: "test"}); err == nil {
		t.Fatal("expected rejection")
	}
	p, err := b.get(ctx, id)
	if err != nil || p.Replies != 0 || p.Created != p.Bumped {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestSageAndList(t *testing.T) {
	b := testBoard(t)
	ctx := t.Context()
	var last int64
	for i := 0; i < threadsPerPage+1; i++ {
		last = addPost(t, b, post{Title: "テスト", Body: "a", Format: "text"})
	}
	if _, err := b.reply(ctx, 1, rand.Text(), comment{Body: "sage", Sage: true}); err != nil {
		t.Fatal(err)
	}
	items, more, err := b.list(ctx, false, 1)
	if err != nil || !more || len(items) != threadsPerPage || items[0].ID != last {
		t.Fatalf("first page %v, more %v", err, more)
	}
	if _, err := b.reply(ctx, 1, rand.Text(), comment{Body: "age"}); err != nil {
		t.Fatal(err)
	}
	items, _, err = b.list(ctx, false, 1)
	if err != nil || len(items) == 0 || items[0].ID != 1 || items[0].Replies != 2 {
		t.Fatalf("bump %v", err)
	}
	items, more, err = b.list(ctx, true, 2)
	if err != nil || more || len(items) != 1 || items[0].ID != 1 {
		t.Fatalf("second page %v", err)
	}
}
