package main

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxText    = 32768
	maxComment = 2048
)

func (b *board) handler() http.Handler {
	mux := http.NewServeMux()
	b.publicMCP(mux)
	guideRoutes(mux)
	mux.HandleFunc("GET /{$}", b.index)
	mux.HandleFunc("GET /search", b.search)
	mux.HandleFunc("POST /search", b.search)
	mux.HandleFunc("GET /new", b.compose)
	mux.HandleFunc("POST /new", b.compose)
	mux.HandleFunc("GET /p/{id}", b.thread)
	mux.HandleFunc("POST /p/{id}", b.reveal)
	mux.HandleFunc("GET /p/{id}/raw", b.raw)
	mux.HandleFunc("POST /p/{id}/comments", b.write)
	b.tenant.brandRoutes(mux)
	mux.HandleFunc("GET /thread.js", func(w http.ResponseWriter, r *http.Request) {
		js, _ := assets.ReadFile("web/thread.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(js)
	})
	mux.HandleFunc("GET /board.css", func(w http.ResponseWriter, r *http.Request) {
		css, _ := assets.ReadFile("web/board.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(css)
	})
	protect := http.NewCrossOriginProtection()
	protect.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail(w, 403, "投稿画面から送信してください。")
	}))
	checked := newTraffic().wrap(protect.Handler(mux))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Cache-Control", "no-store")
		checked.ServeHTTP(w, r)
	})
}

func requestID(r *http.Request) int64 {
	n, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != r.PathValue("id") {
		return 0
	}
	return n
}

func pageNumber(s string) int {
	if s == "" {
		return 1
	}
	n, err := strconv.ParseInt(s, 10, 31)
	if err != nil || n < 1 {
		return 0
	}
	return int(n)
}

func problem(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404, "投稿が見つかりません。")
	} else {
		fail(w, 500, "読み書きに失敗しました。しばらくしてからお試しください。")
	}
}

func (b *board) index(w http.ResponseWriter, r *http.Request) {
	page := pageNumber(r.URL.Query().Get("page"))
	if page == 0 {
		fail(w, 400, "ページ番号が正しくありません。")
		return
	}
	newest := r.URL.Query().Get("sort") == "new"
	items, more, err := b.list(r.Context(), newest, page)
	if err != nil {
		problem(w, err)
		return
	}
	if len(items) == 0 && page > 1 {
		fail(w, 404, "このページはありません。")
		return
	}
	v := view{Screen: "index", Title: "投稿一覧", Page: page, Items: items, Newest: newest}
	if page == 1 {
		v.Boards = b.publicBoards(r.Context())
	}
	href := func(n int) string {
		link := "/?page=" + strconv.Itoa(n)
		if newest {
			return link + "&sort=new"
		}
		return link
	}
	if page > 1 {
		v.Prev = href(page - 1)
	}
	if more {
		v.Next = href(page + 1)
	}
	b.page(w, r, 200, v)
}

var validKey = regexp.MustCompile(`^[A-Z2-7]{26,80}$`)

func parse(w http.ResponseWriter, r *http.Request, limit int64) bool {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/x-www-form-urlencoded" {
		fail(w, 415, "テキストの投稿フォームを使ってください。")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err = r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(w, 413, "送信したデータが大きすぎます。")
		} else {
			fail(w, 400, "フォームを読み取れませんでした。")
		}
		return false
	}
	if !validKey.MatchString(r.PostForm.Get("key")) {
		fail(w, 400, "フォームを開き直してください。")
		return false
	}
	for _, vs := range r.PostForm {
		if len(vs) != 1 || !utf8.ValidString(vs[0]) || strings.ContainsRune(vs[0], 0) {
			fail(w, 400, "入力に使用できない文字または重複した項目があります。")
			return false
		}
	}
	return true
}

func (b *board) compose(w http.ResponseWriter, r *http.Request) {
	v := view{Screen: "new", Title: "新規投稿", Key: rand.Text(), Post: post{Format: "text"}}
	if r.Method != http.MethodPost {
		b.page(w, r, 200, v)
		return
	}
	if !parse(w, r, 420<<10) {
		return
	}
	f := r.PostForm
	p := post{Title: strings.TrimSpace(f.Get("title")), Body: cleanLines(f.Get("body")), Format: f.Get("format"), Image: strings.TrimSpace(f.Get("image_url"))}
	v.Error = preparePost(&p)
	if v.Error == "" {
		if !admit(r.Context(), writeRequest) {
			w.Header().Set("Retry-After", "5")
			v.Post, v.Error = p, writeLimitMessage
			b.page(w, r, http.StatusTooManyRequests, v)
			return
		}
		id, err := b.create(r.Context(), f.Get("key"), p)
		if err == nil {
			http.Redirect(w, r, threadURL(id, 1), http.StatusSeeOther)
			return
		}
		if errors.Is(err, errClosed) {
			v.Post = p
			v.Error = closedMessage
			b.page(w, r, 409, v)
			return
		}
		if !errors.Is(err, errReused) {
			problem(w, err)
			return
		}
		v.Error = "送信済みのフォームです。別の投稿として公開する場合はもう一度送信してください。"
	}
	v.Post = p
	b.page(w, r, 422, v)
}

func (b *board) raw(w http.ResponseWriter, r *http.Request) {
	p, err := b.get(r.Context(), requestID(r))
	if err != nil {
		problem(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(p.Body))
}

func (b *board) thread(w http.ResponseWriter, r *http.Request) {
	b.showThread(w, r, comment{}, "")
}

func (b *board) showThread(w http.ResponseWriter, r *http.Request, draft comment, message string) {
	p, err := b.get(r.Context(), requestID(r))
	if err != nil {
		problem(w, err)
		return
	}
	q := r.URL.Query()
	page := pageNumber(q.Get("page"))
	last := pageOf(p.Replies + 1)
	if page == 0 || page > last {
		fail(w, 404, "このページはありません。")
		return
	}
	v := view{Screen: "thread", Title: p.Title, Post: p, Page: page, TotalPages: last,
		Error: message, Draft: draft, Key: rand.Text(), Pictures: &pictureChoice{PostID: p.ID, Page: page}}
	if r.Method == http.MethodPost && message == "" {
		v.Pictures.Selected = r.PostForm.Get("image")
	}
	status := http.StatusOK
	if message != "" {
		status = 422
		if message == closedMessage {
			status = 409
		} else if message == writeLimitMessage {
			status = http.StatusTooManyRequests
		}
	} else if q.Has("to") {
		n, err := strconv.Atoi(q.Get("to"))
		if err != nil || n < 1 || n > p.Replies+1 {
			fail(w, 400, "返信先が見つかりません。")
			return
		}
		v.Draft.Body = fmt.Sprintf(">>%d\n", n)
	}
	if page > 1 {
		v.Prev = threadURL(p.ID, page-1) + "#comments"
	}
	if page < last {
		v.Next = threadURL(p.ID, page+1) + "#comments"
	}
	v.Replies, err = b.comments(r.Context(), p, page)
	if err != nil {
		problem(w, err)
		return
	}
	b.page(w, r, status, v)
}

func (b *board) write(w http.ResponseWriter, r *http.Request) {
	if !parse(w, r, 32<<10) {
		return
	}
	f := r.PostForm
	c := comment{Name: strings.TrimSpace(f.Get("name")), Body: cleanLines(f.Get("body")), Sage: f.Get("sage") == "1", Image: strings.TrimSpace(f.Get("image_url"))}
	message := validateComment(c)
	if message == "" {
		if !admit(r.Context(), writeRequest) {
			w.Header().Set("Retry-After", "5")
			b.showThread(w, r, c, writeLimitMessage)
			return
		}
		id := requestID(r)
		n, err := b.reply(r.Context(), id, f.Get("key"), c)
		if err == nil {
			http.Redirect(w, r, permalink(id, n), http.StatusSeeOther)
			return
		}
		if errors.Is(err, errClosed) {
			b.showThread(w, r, c, closedMessage)
			return
		}
		if !errors.Is(err, errReused) {
			problem(w, err)
			return
		}
		message = "送信済みのフォームです。別のコメントとして書き込む場合はもう一度送信してください。"
	}
	b.showThread(w, r, c, message)
}

const closedMessage = "書き込みは停止中です。内容は保存されていません。"

func preparePost(p *post) string {
	switch {
	case !validOptionalImage(p.Image):
		return imageHint
	case p.Format != "text" && p.Format != "code" && p.Format != "markdown":
		p.Format = "text"
		return "形式を選んでください。"
	case strings.ContainsAny(p.Title, "\r\n") || utf8.RuneCountInString(p.Title) > 100:
		return "タイトルは1行、100文字以内で入力してください。"
	case strings.TrimSpace(p.Body) == "":
		return "本文を入力してください。"
	case utf8.RuneCountInString(p.Body) > maxText:
		return "本文は32,768文字以内で入力してください。"
	}
	if p.Title == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(p.Body), "\n")
		p.Title = strings.TrimSpace(first)
		if title := []rune(p.Title); len(title) > 56 {
			p.Title = string(title[:55]) + "…"
		}
	}
	return ""
}

func validateComment(c comment) string {
	switch {
	case !validOptionalImage(c.Image):
		return imageHint
	case strings.ContainsAny(c.Name, "\r\n") || utf8.RuneCountInString(c.Name) > 32:
		return "名前は1行、32文字以内で入力してください。"
	case !c.Admin && (strings.Contains(c.Name, "★") || c.Name == "管理人"):
		return "「★」と「管理人」は管理人用の表示です。ほかの名前を入力してください。"
	case strings.TrimSpace(c.Body) == "":
		return "コメントを入力してください。"
	case utf8.RuneCountInString(c.Body) > maxComment:
		return "コメントは2,048文字以内で入力してください。"
	}
	return ""
}

func (b *board) page(w http.ResponseWriter, r *http.Request, status int, v view) {
	cfg, err := b.settings(r.Context())
	if err != nil {
		problem(w, err)
		return
	}
	v.Brand = b.tenant
	v.PWA = b.tenant.installable(r.Host)
	if v.Pictures == nil || v.Pictures.Selected == "" {
		v.Nonce = rand.Text()
	}
	v.Settings = cfg
	v.Closed = cfg.Paused || v.Post.Locked
	render(w, status, v)
}
