package main

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func do(t *testing.T, h http.Handler, method, path string, form url.Values, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		origin := "http://" + req.Host
		if req.TLS != nil {
			origin = "https://" + req.Host
		}
		req.Header.Set("Origin", origin)
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %.260s", method, path, res.Code, status, res.Body.String())
	}
	if res.Header().Get("Set-Cookie") != "" || !strings.Contains(res.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("unexpected cookie or missing CSP")
	}
	return res
}

func mustContain(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(body, part) {
			t.Errorf("missing %q", part)
		}
	}
}

func formKey(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	body := do(t, h, "GET", path, nil, 200).Body.String()
	match := regexp.MustCompile(`name="key" type="hidden" value="([A-Z2-7]+)"`).FindStringSubmatch(body)
	if match == nil {
		t.Fatal("missing submit key")
	}
	return match[1]
}

func TestAnonymousPosting(t *testing.T) {
	h := testBoard(t).handler()
	mustContain(t, do(t, h, "GET", "/", nil, 200).Body.String(), "まだ投稿がありません")
	key := formKey(t, h, "/new")
	raw := "\n  <b>こんにちは</b>\r\n改行\t空白  \n"
	form := url.Values{"body": {raw}, "format": {"code"}, "key": {key}}
	for range 2 {
		if got := do(t, h, "POST", "/new", form, 303).Header().Get("Location"); got != "/p/1" {
			t.Fatalf("post URL %s", got)
		}
	}
	index := do(t, h, "GET", "/", nil, 200).Body.String()
	mustContain(t, index, `href="/p/1"`, "&lt;b&gt;こんにちは&lt;/b&gt;")
	plain := do(t, h, "GET", "/p/1/raw", nil, 200)
	if plain.Header().Get("Content-Type") != "text/plain; charset=utf-8" || plain.Body.String() != cleanLines(raw) {
		t.Fatal("raw post changed")
	}
	one := do(t, h, "GET", "/p/1", nil, 200).Body.String()
	mustContain(t, one, `id="r1"`, "<code>\n  &lt;b&gt;", "名無しさん", "削除はできません")
	ck := formKey(t, h, "/p/1")
	reply := url.Values{"key": {ck}, "body": {">>1\r\n引用します <img> >>5"}}
	for range 2 {
		got := do(t, h, "POST", "/p/1/comments", reply, 303).Header().Get("Location")
		if got != "/p/1#r2" {
			t.Fatalf("comment URL %s", got)
		}
	}
	page := do(t, h, "GET", "/p/1?to=2", nil, 200).Body.String()
	mustContain(t, page, `id="r2"`, `class="ref" href="/p/1#r1"`, "&gt;&gt;2\n</textarea>", "引用します &lt;img&gt; &gt;&gt;5")
	for _, bad := range []string{`id="r3"`, `href="/p/1#r5"`, "<script>", "<img", ck, key, `name="visibility"`, `name="delete"`} {
		if strings.Contains(page, bad) {
			t.Fatalf("unexpected %q", bad)
		}
	}
	reply.Set("body", "changed")
	do(t, h, "POST", "/p/1/comments", reply, 422)
	form.Set("body", "changed")
	do(t, h, "POST", "/new", form, 422)
	do(t, h, "DELETE", "/p/1", nil, 405)
	do(t, h, "PUT", "/p/1", nil, 405)
	do(t, h, "POST", "/p/1/delete", nil, 404)
	if got := do(t, h, "GET", "/p/1/raw", nil, 200).Body.String(); got != cleanLines(raw) {
		t.Fatal("post changed")
	}
}

func TestReplyAcrossPages(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	id := addPost(t, b, post{Title: "ページ", Body: "本文", Format: "text"})
	for i := 0; i < repliesPerPage; i++ {
		if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	loc := do(t, h, "POST", "/p/1/comments", url.Values{"body": {"＞＞２ >>５1 >>9999999999999999999999999"}, "key": {rand.Text()}}, 303).Header().Get("Location")
	if loc != "/p/1?page=2#r52" {
		t.Fatal(loc)
	}
	page := do(t, h, "GET", "/p/1?page=2", nil, 200).Body.String()
	mustContain(t, page, `id="r1"`, `id="r52"`, `class="ref" href="/p/1#r2"`, `class="ref" href="/p/1#r51"`)
	if strings.Contains(page, `id="r51"`) {
		t.Fatal("comment appears on two pages")
	}
	prev := do(t, h, "GET", "/p/1", nil, 200).Body.String()
	mustContain(t, prev, `id="r51"`, `href="/p/1?page=2#r52"`)
	do(t, h, "GET", "/p/1?page=3", nil, 404)
}

func TestRendering(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	body := "**太字**\n\n[x](https://example.org) ![画像](https://example.com/i) <https://example.com/>\n\n<script>alert(1)</script>\n\n```html\n<img>\n```"
	addPost(t, b, post{Title: "</title><script>", Body: body, Format: "markdown"})
	got := do(t, h, "GET", "/p/1", nil, 200).Body.String()
	mustContain(t, got, "<strong>太字</strong>", "&lt;img&gt;", "&lt;/title&gt;", "画像")
	if strings.Count(got, "<script") != 2 || !strings.Contains(got, `src="/webmcp.js" defer></script>`) || !strings.Contains(got, `src="/thread.js"></script>`) {
		t.Fatal("only the built-in viewer and WebMCP scripts are allowed")
	}
	for _, bad := range []string{"alert(1)", "<img", `href="http`, `src="http`, "ZgotmplZ"} {
		if strings.Contains(got, bad) {
			t.Errorf("found unsafe markup: %q", bad)
		}
	}
}

func TestValidation(t *testing.T) {
	h := testBoard(t).handler()
	do(t, h, "GET", "/p/42", nil, 404)
	do(t, h, "GET", "/?page=0", nil, 400)
	do(t, h, "GET", "/?page=2", nil, 404)
	do(t, h, "POST", "/new", nil, 415)
	for _, body := range []string{"", "　\t", "xx\n\t", strings.Repeat("字", maxText+1)} {
		f := url.Values{"body": {body}, "format": {"text"}, "key": {rand.Text()}}
		if body == "xx\n\t" {
			f.Set("title", "two\nlines")
		}
		do(t, h, "POST", "/new", f, 422)
	}
	f := url.Values{"key": {rand.Text()}, "format": {"text"}, "body": {"test"}}
	req := httptest.NewRequest("POST", "/new", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("cross-origin form accepted")
	}
	f.Set("body", "\x00")
	do(t, h, "POST", "/new", f, 400)
	f.Set("body", strings.Repeat("x", 500<<10))
	do(t, h, "POST", "/new", f, 413)
	f.Set("body", strings.Repeat("文", maxText))
	if path := do(t, h, "POST", "/new", f, 303).Header().Get("Location"); path != "/p/1" {
		t.Fatal(path)
	}
	do(t, h, "GET", "/p/1?to=2", nil, 400)
	do(t, h, "POST", "/p/1/comments", url.Values{"body": {strings.Repeat("い", maxComment+1)}, "key": {rand.Text()}}, 422)
	do(t, h, "POST", "/p/2/comments", url.Values{"body": {"text"}, "key": {rand.Text()}}, 404)
}
