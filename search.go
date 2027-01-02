package main

import (
	"context"
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	hitsPerPage = 20
	queryLimit  = 128
	termLimit   = 8
)

// Each Unicode character becomes one ASCII token. FTS5 can then search a
// phrase of any length, even a single kanji or punctuation in a code sample.
// Keep one rune per input rune so excerpts can highlight the original spelling.
func foldRune(r rune) rune {
	if r >= '！' && r <= '～' {
		r -= '！' - '!'
	}
	return unicode.ToLower(r)
}

func tokens(s string) string {
	buf := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if len(buf) > 0 {
			buf = append(buf, ' ')
		}
		buf = strconv.AppendInt(buf, int64(foldRune(r)), 16)
	}
	return string(buf)
}

// The t prefix never occurs in hex-encoded text. FTS can intersect the
// thread and text posting lists before fetching any document metadata.
func threadToken(id int64) string { return "t" + strconv.FormatInt(id, 10) }

// Only postings and the two location fields are retained. The original
// title and body are always read from their owning tables.
const searchDDL = `CREATE VIRTUAL TABLE search_v2 USING fts5(
	title,body,thread,post_id UNINDEXED,number UNINDEXED,
	content='', contentless_unindexed=1, tokenize='ascii'
)`

func indexEntry(ctx context.Context, tx *sql.Tx, id int64, number int, title, body string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO search_v2(title,body,thread,post_id,number) VALUES (?,?,?,?,?)`, tokens(title), tokens(body), threadToken(id), id, number)
	return err
}

// Build the entire index in one transaction on first use, including older
// boards. The source tables are append-only and each write updates the index
// before commit. Compare counts to catch writes made by pre-search binaries.
func initSearch(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='search_v2')`).Scan(&exists)
	if err != nil {
		return err
	}
	if exists {
		var current bool
		err = tx.QueryRow(`SELECT (SELECT count(*) FROM posts)+(SELECT count(*) FROM comments)
			=coalesce((SELECT rowid FROM search_v2 ORDER BY rowid DESC LIMIT 1),0)`).Scan(&current)
		if err != nil {
			return err
		}
		if current {
			return tx.Commit()
		}
		if _, err = tx.Exec("INSERT INTO search_v2(search_v2) VALUES ('delete-all')"); err != nil {
			return err
		}
	} else if _, err = tx.Exec(searchDDL); err != nil {
		return err
	}
	// Sort only the keys, then read one body at a time.
	rows, err := tx.Query(`WITH items AS (
		SELECT id,1 AS n,created FROM posts
		UNION ALL SELECT post_id,number,created FROM comments
	)
	SELECT id,n FROM items ORDER BY created,id,n`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return err
		}
		var title, body string
		if n == 1 {
			err = tx.QueryRow("SELECT title,body FROM posts WHERE id=?", id).Scan(&title, &body)
		} else {
			err = tx.QueryRow("SELECT body FROM comments WHERE post_id=? AND number=?", id, n).Scan(&body)
		}
		if err != nil {
			return err
		}
		if err = indexEntry(context.Background(), tx, id, n, title, body); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// Retire only the obsolete, derived index. Source rows are immutable.
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema
        WHERE name='search_v1' AND sql LIKE 'CREATE VIRTUAL TABLE search_v1 USING fts5(%')`).Scan(&exists); err != nil {
		return err
	}
	if exists {
		if _, err = tx.Exec("DROP TABLE search_v1"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type searchOptions struct {
	Query, Scope string
	Thread       int64
	ThreadTitle  string
	Terms        []string
}

func (s *searchOptions) validate() string {
	if !utf8.ValidString(s.Query) || strings.ContainsRune(s.Query, 0) || utf8.RuneCountInString(s.Query) > queryLimit {
		return "検索語は128文字以内で入力してください。"
	}
	switch s.Scope {
	case "", "all", "title", "body", "comments":
	default:
		return "検索対象を選んでください。"
	}
	s.Query = strings.TrimSpace(s.Query)
	s.Terms = strings.Fields(s.Query)
	if len(s.Terms) > termLimit {
		return "検索語は8個までにしてください。"
	}
	return ""
}

func (s searchOptions) expr() string {
	var phrases []string
	if s.Thread > 0 {
		phrases = append(phrases, "thread : "+threadToken(s.Thread))
	}
	for _, word := range s.Terms {
		phrase := `"` + tokens(word) + `"`
		if s.Scope == "title" || s.Scope == "body" {
			phrase = s.Scope + " : " + phrase
		}
		phrases = append(phrases, phrase)
	}
	return strings.Join(phrases, " AND ")
}

type highlight struct {
	Text  string
	Match bool
}

type searchHit struct {
	ID             int64
	Number         int
	Created        int64
	Title, Snippet []highlight
}

var errSearchBusy = errors.New("search slots busy")

func (b *board) find(ctx context.Context, s searchOptions, page int) ([]searchHit, int, error) {
	if len(s.Terms) == 0 {
		return nil, 0, nil
	}
	select {
	case b.searchSlots <- struct{}{}:
		defer func() { <-b.searchSlots }()
	default:
		return nil, 0, errSearchBusy
	}
	filter := ""
	switch s.Scope {
	case "title", "body":
		filter = " AND number=1"
	case "comments":
		filter = " AND number>1"
	}
	// Materialize only matching document keys before fetching the current page.
	rows, err := b.read.QueryContext(ctx, `WITH matches AS (
		SELECT rowid AS seq,post_id,number,count(*) OVER () AS total
		FROM search_v2 WHERE search_v2 MATCH ?`+filter+`
		ORDER BY seq DESC LIMIT ? OFFSET ?
	)
	SELECT p.id,m.number,p.title,coalesce(c.body,p.body),coalesce(c.created,p.created),m.total
	FROM matches m JOIN posts p ON p.id=m.post_id
	LEFT JOIN comments c ON c.post_id=p.id AND c.number=m.number
	ORDER BY m.seq DESC`, s.expr(), hitsPerPage, (page-1)*hitsPerPage)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var found []searchHit
	var total int
	for rows.Next() {
		var h searchHit
		var title, body string
		if err = rows.Scan(&h.ID, &h.Number, &title, &body, &h.Created, &total); err != nil {
			return nil, 0, err
		}
		titleTerms, bodyTerms := s.Terms, s.Terms
		if h.Number > 1 || s.Scope == "body" {
			titleTerms = nil
		}
		if s.Scope == "title" {
			bodyTerms = nil
		}
		h.Title = excerpt(title, titleTerms)
		h.Snippet = excerpt(body, bodyTerms)
		found = append(found, h)
	}
	return found, total, rows.Err()
}

// The template escapes every fragment, including excerpts from Markdown and code.
func excerpt(source string, terms []string) []highlight {
	const width = 160
	original := []rune(source)
	folded := strings.Map(foldRune, source)
	first := len(original)
	for _, term := range terms {
		if pos := strings.Index(folded, strings.Map(foldRune, term)); pos >= 0 {
			first = min(first, utf8.RuneCountInString(folded[:pos]))
		}
	}
	if first == len(original) {
		first = 0
	}
	start := 0
	if len(original) > width {
		start = max(first-28, 0)
	}
	end := min(len(original), start+width)
	window := original[start:end]
	target := strings.Map(foldRune, string(window))
	mask := make([]bool, len(window))
	for _, term := range terms {
		term = strings.Map(foldRune, term)
		for off := 0; off < len(target); {
			i := strings.Index(target[off:], term)
			if i < 0 {
				break
			}
			i += off
			r := utf8.RuneCountInString(target[:i])
			for j := range utf8.RuneCountInString(term) {
				mask[r+j] = true
			}
			off = i + len(term)
		}
	}
	var parts []highlight
	if start > 0 {
		parts = append(parts, highlight{"…", false})
	}
	for i := 0; i < len(window); {
		j := i + 1
		for j < len(window) && mask[j] == mask[i] {
			j++
		}
		parts = append(parts, highlight{string(window[i:j]), mask[i]})
		i = j
	}
	if end < len(original) {
		parts = append(parts, highlight{"…", false})
	}
	return parts
}

func (b *board) search(w http.ResponseWriter, r *http.Request) {
	v := view{Screen: "search", Title: "検索", Page: 1}
	var f url.Values
	var err error
	if r.Method == http.MethodPost {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/x-www-form-urlencoded" {
			fail(w, 415, "検索フォームを使ってください。")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		err = r.ParseForm()
		f = r.PostForm
	} else {
		f, err = url.ParseQuery(r.URL.RawQuery)
	}
	if err != nil {
		fail(w, 400, "検索条件を読み取れませんでした。")
		return
	}
	v.Search = searchOptions{Query: f.Get("q"), Scope: f.Get("scope")}
	if f.Get("thread") != "" {
		id, err := strconv.ParseInt(f.Get("thread"), 10, 64)
		if err != nil || id < 1 {
			fail(w, 400, "投稿番号が正しくありません。")
			return
		}
		v.Search.Thread = id
		err = b.read.QueryRowContext(r.Context(), "SELECT title FROM posts WHERE id=?", id).Scan(&v.Search.ThreadTitle)
		if err != nil {
			problem(w, err)
			return
		}
	}
	v.Page = pageNumber(f.Get("page"))
	if v.Page < 1 {
		fail(w, 400, "ページ番号が正しくありません。")
		return
	}
	if msg := v.Search.validate(); msg != "" {
		v.Error = msg
		b.page(w, r, 400, v)
		return
	}
	if len(v.Search.Terms) > 0 {
		if !admit(r.Context(), searchRequest) {
			w.Header().Set("Retry-After", "1")
			v.Error = searchLimitMessage
			b.page(w, r, http.StatusTooManyRequests, v)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		v.Hits, v.Count, err = b.find(ctx, v.Search, v.Page)
		if err != nil {
			if errors.Is(err, errSearchBusy) {
				w.Header().Set("Retry-After", "2")
				fail(w, 503, "検索が混み合っています。少し待ってからもう一度お試しください。")
				return
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				fail(w, 503, "検索に時間がかかっています。検索語を絞ってください。")
				return
			}
			problem(w, err)
			return
		}
		if len(v.Hits) == 0 && v.Page > 1 {
			fail(w, 404, "このページはありません。")
			return
		}
		v.Title = "検索結果"
		v.TotalPages = (v.Count + hitsPerPage - 1) / hitsPerPage
		if v.Page > 1 {
			v.Prev = strconv.Itoa(v.Page - 1)
		}
		if v.Page < v.TotalPages {
			v.Next = strconv.Itoa(v.Page + 1)
		}
	} else if r.Method == http.MethodPost {
		v.Error = "検索語を入力してください。"
	}
	b.page(w, r, 200, v)
}
