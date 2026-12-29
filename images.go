package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"
)

const (
	imageLimit      = 2048
	postPictures    = 16
	commentPictures = 4
)

var (
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	onionLabel = regexp.MustCompile(`^[a-z2-7]{56}$`)
	imageID    = regexp.MustCompile(`^[1-9][0-9]{0,17}-[0-9]{1,4}$`)
)

// Only the browser loads a selected image. Never resolve a user-provided
// hostname or send a request from the board. The origin is also used in CSP.
func pictureURL(raw string) (*url.URL, bool) {
	if raw == "" || len(raw) > imageLimit || strings.ContainsAny(raw, "\\\r\n\t <>\"`") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" || len(u.Host) > 253 || u.Host != u.Hostname() {
		return nil, false
	}
	u.Host = strings.ToLower(u.Host)
	labels := strings.Split(u.Host, ".")
	if len(labels) < 2 {
		return nil, false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return nil, false
		}
	}
	last := labels[len(labels)-1]
	// Reject local aliases, numeric hosts (including alternate IP notation)
	// and non-default ports. A name alone cannot prove where DNS resolves.
	if last[0] < 'a' || len(last) < 2 {
		return nil, false
	}
	switch last {
	case "local", "localhost", "internal", "intranet", "lan", "home", "arpa", "localdomain":
		return nil, false
	case "onion":
		if !onionLabel.MatchString(labels[len(labels)-2]) {
			return nil, false
		}
		return u, u.Scheme == "http" || u.Scheme == "https"
	}
	return u, u.Scheme == "https"
}

func validOptionalImage(s string) bool {
	if s == "" {
		return true
	}
	_, ok := pictureURL(s)
	return ok
}

const imageHint = "画像には HTTPS または v3 Onion のURLを指定してください。ユーザー情報、ポート番号、IPアドレスは使用できません。"

func directPicture(s string) bool {
	if !strings.Contains(s, "://") {
		return false
	}
	u, ok := pictureURL(s)
	if !ok {
		return false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif", ".apng", ".bmp":
		return true
	}
	return false
}

type pictureChoice struct {
	PostID           int64
	Page             int
	Selected, Origin string
	HasImages        bool
	Inline           bool
	Match            *picture
}

type picture struct {
	ID, Host, URL, Alt, Label, Show, Hide string
	Visible                               bool
}

func (p *pictureChoice) make(number, index int, raw, alt string) *picture {
	u, ok := pictureURL(raw)
	if !ok {
		return nil
	}
	p.HasImages = true
	id := fmt.Sprintf("%d-%d", number, index)
	base := threadURL(p.PostID, p.Page)
	show := fmt.Sprintf("/p/%d?page=%d&view=image", p.PostID, p.Page)
	pic := &picture{ID: id, Host: u.Host, URL: u.String(), Alt: alt, Label: alt, Show: show + "#image-" + id, Hide: base + "#image-" + id}
	if alt == "" {
		pic.Alt = "外部画像（" + u.Host + "）"
	}
	if p.Selected == id {
		pic.Visible = true
		p.Match = pic
		p.Origin = u.Scheme + "://" + u.Host
	}
	return pic
}

// Never accept the image URL from this request. A numbered button chooses
// one of the URLs in an already stored post or comment on the current page.
func (b *board) reveal(w http.ResponseWriter, r *http.Request) {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/x-www-form-urlencoded" {
		fail(w, 415, "画像の表示ボタンを使ってください。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	if err := r.ParseForm(); err != nil || len(r.PostForm) != 1 || len(r.PostForm["image"]) != 1 || !imageID.MatchString(r.PostForm.Get("image")) {
		fail(w, 400, "画像を選び直してください。")
		return
	}
	if r.URL.Query().Get("view") == "inline" {
		b.inlinePicture(w, r)
		return
	}
	b.showThread(w, r, comment{}, "")
}

// Resolve only the selected post or reply. Never render other entries just
// to extract a picture. The same parser and limits apply as on the full page.
func (b *board) inlinePicture(w http.ResponseWriter, r *http.Request) {
	selected := r.PostForm.Get("image")
	ns, ix, _ := strings.Cut(selected, "-")
	n, _ := strconv.Atoi(ns)
	id, page := requestID(r), pageNumber(r.URL.Query().Get("page"))
	choice := &pictureChoice{PostID: id, Page: page, Selected: selected, Inline: true}
	if id == 0 || page == 0 || (n != 1 && page != pageOf(n)) {
		fail(w, 404, "指定された画像が見つかりません。")
		return
	}
	var body, raw, format string
	var err error
	if n == 1 {
		var replies int
		err = b.read.QueryRowContext(r.Context(), `SELECT body,format,replies,coalesce(i.url,'')
            FROM posts p LEFT JOIN image_links i ON i.post_id=p.id AND i.number=1 WHERE p.id=?`, id).Scan(&body, &format, &replies, &raw)
		if err == nil && page > pageOf(replies+1) {
			err = sql.ErrNoRows
		}
	} else {
		err = b.read.QueryRowContext(r.Context(), `SELECT body,coalesce(i.url,'') FROM comments
            LEFT JOIN image_links i USING(post_id,number) WHERE post_id=? AND number=?`, id, n).Scan(&body, &raw)
	}
	if err != nil {
		problem(w, err)
		return
	}
	switch {
	case ix == "0":
		choice.Attached(n, raw)
	case format == "markdown":
		if _, err = choice.Markdown(body); err != nil {
			fail(w, 500, "画像を表示できませんでした。")
			return
		}
	case format != "code":
		choice.Split(comment{Number: n, Body: body})
	}
	render(w, 200, view{Pictures: choice})
}

// Standalone image URLs in plain text and comments become opt-in controls.
// Code blocks remain literal. Ordinal zero is reserved for the URL field.
func (p *pictureChoice) Split(c comment) []fragment {
	var parts []fragment
	from, index := 0, 0
	limit := commentPictures
	if c.Number == 1 {
		limit = postPictures
	}
	text := func(s string) {
		if p.Inline || s == "" {
			return
		}
		if c.Number == 1 {
			parts = append(parts, fragment{Text: s})
			return
		}
		part := c
		part.Body = s
		parts = append(parts, references(p.PostID, part)...)
	}
	for at := 0; at < len(c.Body) && index < limit; {
		line, _, _ := strings.Cut(c.Body[at:], "\n")
		trimmed := strings.TrimSpace(line)
		if directPicture(trimmed) {
			text(c.Body[from:at])
			index++
			parts = append(parts, fragment{Picture: p.make(c.Number, index, trimmed, "")})
			from = at + len(line)
		}
		at += len(line) + 1
	}
	text(c.Body[from:])
	return parts
}

func (p *pictureChoice) Original(s string) []fragment {
	return p.Split(comment{Number: 1, Body: s})
}

func (p *pictureChoice) Attached(n int, raw string) *picture {
	if raw == "" {
		return nil
	}
	return p.make(n, 0, raw, "")
}

// A fresh renderer owns this counter for one document. Do not share
// selection state between readers. Invalid destinations keep their label.
func (p *pictureChoice) markdownImage() func(util.BufWriter, []byte, ast.Node, bool) (ast.WalkStatus, error) {
	index := 0
	return func(w util.BufWriter, source []byte, node ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		img := node.(*ast.Image)
		if index >= postPictures {
			return ast.WalkContinue, nil
		}
		pic := p.make(1, index+1, string(img.Destination), string(img.Text(source)))
		if pic == nil {
			return ast.WalkContinue, nil
		}
		index++
		if p.Inline {
			return ast.WalkSkipChildren, nil
		}
		var out bytes.Buffer
		if err := pages.ExecuteTemplate(&out, "picture", pic); err != nil {
			return ast.WalkStop, err
		}
		_, err := w.Write(out.Bytes())
		return ast.WalkSkipChildren, err
	}
}
