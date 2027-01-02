package main

import (
	"crypto/rand"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPictureURL(t *testing.T) {
	onion := strings.Repeat("a", 56) + ".onion"
	for _, raw := range []string{
		"https://example.org/photo.png", "HTTPS://PICTURES.EXAMPLE.ORG/景色.JPG?q=山&n=2",
		"https://example.org/view?id=3", "http://" + onion + "/a.jpg", "https://media." + onion + "/i",
	} {
		if _, ok := pictureURL(raw); !ok {
			t.Errorf("rejected %s", raw)
		}
	}
	for _, raw := range []string{
		"", "/image.jpg", "//example.org/a", "http://example.org/p.png", "data:image/gif;base64,AAAA",
		"javascript:alert(1)", "file:///a", "ftp://example.org/a", "https://example.org:444/a",
		"https://x@example.org/a", "https://example.org@other.org/i", "https://localhost/",
		"https://a.local/", "https://a.localhost/a", "https://a.internal/", "https://router.home.arpa/",
		"https://127.0.0.1/i", "https://[::1]/i", "https://2130706433/i", "https://0x7f.0x01/i",
		"https://other.org\\@localhost/", "https://foo.example/a\nother", "https://a..example/p",
		"https://example.org;img-src/a", "http://notvalid.onion/x", "http://" + onion + ".example.org/a",
		"https://example.org/" + strings.Repeat("x", imageLimit),
	} {
		if u, ok := pictureURL(raw); ok {
			t.Errorf("accepted %q as %q", raw, u)
		}
	}
	if !directPicture("https://example.org/f.JPG?a=3") || directPicture("https://example.org/?p=q.jpg") || directPicture("https://example.org/f.html") {
		t.Fatal("wrong standalone URL detection")
	}
}

func noPicture(t *testing.T, r *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(r.Body.String(), "<img") || strings.Contains(r.Header().Get("Content-Security-Policy"), "img-src") {
		t.Fatal("image enabled before selection")
	}
}

func onePicture(t *testing.T, r *httptest.ResponseRecorder, origin, src string) {
	t.Helper()
	body := r.Body.String()
	if strings.Count(body, "<img ") != 1 {
		t.Fatalf("expected a single image, got %d", strings.Count(body, "<img "))
	}
	mustContain(t, body, `src="`+src+`"`, `referrerpolicy="no-referrer"`)
	policy := r.Header().Get("Content-Security-Policy")
	if !strings.HasSuffix(policy, "; img-src "+origin) || strings.Count(policy, "img-src") != 1 {
		t.Fatalf("wrong CSP: %s", policy)
	}
}

func TestAttachedPicturesAndConsent(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	form := url.Values{"key": {formKey(t, h, "/new")}, "body": {"写真メモ"}, "format": {"text"}, "image_url": {"https://pictures.example.org/get?first=1&n=2"}}
	for range 2 {
		if got := do(t, h, "POST", "/new", form, 303).Header().Get("Location"); got != "/p/1" {
			t.Fatal(got)
		}
	}
	form.Set("image_url", "https://different.example.org/image")
	do(t, h, "POST", "/new", form, 422)
	reply := url.Values{"key": {formKey(t, h, "/p/1")}, "body": {">>1\nhttps://more.example.org/p.png?t=2\n参考資料 ＞＞１"}, "image_url": {"https://photos.example.org/show"}}
	for range 2 {
		if got := do(t, h, "POST", "/p/1/comments", reply, 303).Header().Get("Location"); got != "/p/1#r2" {
			t.Fatal(got)
		}
	}
	reply.Set("image_url", "")
	do(t, h, "POST", "/p/1/comments", reply, 422)
	page := do(t, h, "GET", "/p/1", nil, 200)
	noPicture(t, page)
	mustContain(t, page.Body.String(), `id="image-1-0"`, `id="image-2-0"`, `id="image-2-1"`, `value="2-1"`, "画像を表示", "pictures.example.org", "photos.example.org", "more.example.org", `href="/p/1#r1"`)
	if got := strings.Count(page.Body.String(), `class="ref"`); got != 2 {
		t.Fatalf("reference count: %d", got)
	}
	for _, path := range []string{"/", "/p/1?image=1-0&view=image", "/search?q=参考資料", "/p/1/raw"} {
		noPicture(t, do(t, h, "GET", path, nil, 200))
	}
	for _, tc := range []struct{ id, origin, src string }{
		{"1-0", "https://pictures.example.org", "https://pictures.example.org/get?first=1&amp;n=2"},
		{"2-0", "https://photos.example.org", "https://photos.example.org/show"},
		{"2-1", "https://more.example.org", "https://more.example.org/p.png?t=2"},
	} {
		selected := do(t, h, "POST", "/p/1?page=1&view=image", url.Values{"image": {tc.id}}, 200)
		onePicture(t, selected, tc.origin, tc.src)
		mustContain(t, selected.Body.String(), "画像を隠す", `href="/p/1#image-`+tc.id+`"`)
		noPicture(t, do(t, h, "GET", "/p/1", nil, 200))
	}
	noPicture(t, do(t, h, "POST", "/p/1", url.Values{"image": {"3-1"}}, 404))
	for _, values := range []url.Values{
		{"image": {"1-0", "2-0"}}, {"image": {"1-0"}, "image_url": {"https://different.example.org/image"}}, {"image": {"https://example.org/i.png"}}, {"image": {"-1"}}, {"image": {strings.Repeat("0", 257)}},
	} {
		noPicture(t, do(t, h, "POST", "/p/1", values, 400))
	}
	do(t, h, "POST", "/p/1", nil, 415)
}

func TestImagesInMarkdownAndLiteralCode(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	text := "前\n\n![一枚目](https://a.example.org/1.jpg)\n\n![写真 <b> & \"引用\"](https://b.example.org/picture?x=1&y=2)\n\n後\n\n" +
		"<img src=\"https://raw.example.org/image.png\">\n\n![禁止](javascript:bad)\n\n```md\n![例](https://c.example.org/test.png)\n```"
	addPost(t, b, post{Title: "画像", Body: text, Format: "markdown"})
	page := do(t, h, "GET", "/p/1", nil, 200)
	noPicture(t, page)
	body := page.Body.String()
	mustContain(t, body, "一枚目", "禁止", "!", "後", "前", "&lt;b&gt;", "&#34;引用&#34;")
	for _, bad := range []string{"<b>", "javascript:", "raw.example.org", "ZgotmplZ"} {
		if strings.Contains(body, bad) {
			t.Errorf("unexpected %q", bad)
		}
	}
	if strings.Count(body, `form="show-image"`) != 2 {
		t.Fatal("expected two Markdown image buttons")
	}
	selected := do(t, h, "POST", "/p/1", url.Values{"image": {"1-2"}}, 200)
	onePicture(t, selected, "https://b.example.org", "https://b.example.org/picture?x=1&amp;y=2")
	noPicture(t, do(t, h, "POST", "/p/1", url.Values{"image": {"1-3"}}, 404))
	if original := do(t, h, "GET", "/p/1/raw", nil, 200).Body.String(); original != text {
		t.Fatal("source changed")
	}
	raw := "前\nhttps://example.org/test.PNG?choice=2\n後\n文中の https://example.org/test.jpg はURLのまま"
	addPost(t, b, post{Title: "テキスト", Body: raw, Format: "text"})
	addPost(t, b, post{Title: "コード", Body: raw, Format: "code"})
	plain := do(t, h, "GET", "/p/2", nil, 200).Body.String()
	mustContain(t, plain, "前\n", "\n後", "文中の https://example.org/test.jpg はURLのまま", `id="image-1-1"`)
	code := do(t, h, "GET", "/p/3", nil, 200).Body.String()
	mustContain(t, code, raw)
	if strings.Contains(code, `class="picture"`) {
		t.Fatal("code became an image")
	}
}

func TestImagesOnLaterPages(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	id := addPost(t, b, post{Title: "ページ", Body: "テスト", Format: "text"})
	for range repliesPerPage {
		if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: "返信"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: ">>2\nhttps://example.org/test.jpg"}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"image": {"52-1"}}
	noPicture(t, do(t, h, "POST", "/p/1", form, 404))
	mustContain(t, do(t, h, "GET", "/p/1?page=2", nil, 200).Body.String(), `formaction="/p/1?page=2&amp;view=image#image-52-1"`)
	page := do(t, h, "POST", "/p/1?page=2&view=image", form, 200)
	onePicture(t, page, "https://example.org", "https://example.org/test.jpg")
	mustContain(t, page.Body.String(), `href="/p/1?page=2#image-52-1"`, `href="/p/1#r2"`)
}

func TestInvalidPictureRetainsForm(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	addPost(t, b, post{Title: "画像", Body: "本文", Format: "text"})
	for _, path := range []string{"/new", "/p/1/comments"} {
		form := url.Values{"key": {rand.Text()}, "body": {"書きかけの内容"}, "format": {"text"}, "image_url": {"http://example.org/i.jpg"}}
		page := do(t, h, "POST", path, form, 422)
		noPicture(t, page)
		mustContain(t, page.Body.String(), imageHint, `value="http://example.org/i.jpg"`, "書きかけの内容")
	}
}

func TestIsolatedImageView(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	addPost(t, b, post{Title: "テスト", Body: "文章だけ", Format: "text"})
	addPost(t, b, post{Title: "画像あり", Body: "ここは元の投稿", Format: "text", Image: "https://photos.example.org/1.jpg"})
	plain := do(t, h, "GET", "/p/1", nil, 200)
	if strings.Contains(plain.Header().Get("Content-Security-Policy"), "frame-src") {
		t.Fatal("frame policy on a text-only thread")
	}
	mustContain(t, plain.Body.String(), `src="/thread.js"`)
	var last string
	for range 2 {
		thread := do(t, h, "GET", "/p/2?view=inline&image=1-0", nil, 200)
		noPicture(t, thread)
		policy := thread.Header().Get("Content-Security-Policy")
		mustContain(t, policy, "frame-src 'self'", "frame-ancestors 'none'")
		_, tail, ok := strings.Cut(policy, "script-src 'nonce-")
		nonce, _, done := strings.Cut(tail, "'")
		if !ok || !done || len(nonce) < 20 || nonce == last {
			t.Fatal("missing or repeated nonce")
		}
		mustContain(t, thread.Body.String(), `nonce="`+nonce+`" src="/thread.js"`)
		mustContain(t, thread.Body.String(), `nonce="`+nonce+`" src="/webmcp.js"`)
		if strings.Count(thread.Body.String(), nonce) != 2 {
			t.Fatal("shared script nonce and submission key")
		}
		last = nonce
	}
	js := do(t, h, "GET", "/thread.js", nil, 200)
	if !strings.HasPrefix(js.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(js.Body.String(), "formTarget") {
		t.Fatal("missing viewer script")
	}
	chosen := do(t, h, "POST", "/p/2?page=1&view=inline", url.Values{"image": {"1-0"}}, 200)
	onePicture(t, chosen, "https://photos.example.org", "https://photos.example.org/1.jpg")
	mustContain(t, chosen.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'", "form-action 'none'")
	for _, bad := range []string{"<form", "<script", "ここは元の投稿", "コメントを書く"} {
		if strings.Contains(chosen.Body.String(), bad) {
			t.Errorf("unexpected frame content %q", bad)
		}
	}
}

func TestPictureBudgetAndInlineSelection(t *testing.T) {
	b := testBoard(t)
	h := b.handler()
	raw := "https://images.example.org/a.jpg\n"
	for _, format := range []string{"text", "markdown"} {
		line := raw
		if format == "markdown" {
			line = "![説明](https://images.example.org/a.jpg)\n\n"
		}
		id := addPost(t, b, post{Title: "画像の多いスレ", Format: format, Body: strings.Repeat(line, postPictures+8)})
		if _, err := b.reply(t.Context(), id, rand.Text(), comment{Body: strings.Repeat(raw, commentPictures+6), Image: "https://pictures.example.org?id=1"}); err != nil {
			t.Fatal(err)
		}
		base := threadURL(id, 1)
		thread := do(t, h, "GET", base, nil, 200)
		noPicture(t, thread)
		html := thread.Body.String()
		if strings.Count(html, `class="picture"`) != postPictures+commentPictures+1 {
			t.Fatalf("wrong number of pictures for %s", format)
		}
		mustContain(t, html, "URLを確認", `<code dir="ltr">https://pictures.example.org?id=1</code>`, strings.Repeat(raw, 6))
		for _, tc := range []struct {
			pick string
			want int
		}{
			{"1-16", 200}, {"1-17", 404}, {"2-4", 200}, {"2-5", 404}, {"2-0", 200}, {"3-0", 404}, {"2-00", 404},
		} {
			res := do(t, h, "POST", base+"?view=inline", url.Values{"image": {tc.pick}}, tc.want)
			if tc.want == 404 {
				noPicture(t, res)
				continue
			}
			if strings.Contains(res.Body.String(), "<form") || strings.Count(res.Body.String(), "<img ") != 1 {
				t.Fatal("frame contents")
			}
		}
		noPicture(t, do(t, h, "POST", base+"?page=2&view=inline", url.Values{"image": {"2-0"}}, 404))
		noPicture(t, do(t, h, "POST", base+"?page=2&view=inline", url.Values{"image": {"1-1"}}, 404))
	}
}
