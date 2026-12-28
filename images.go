package main

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"
)

const imageLimit = 2048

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
	Nonce            string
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
	if p.Selected == "" && p.Nonce == "" {
		p.Nonce = rand.Text()
	}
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
	b.showThread(w, r, comment{}, "")
}

// Standalone image URLs in plain text and comments become opt-in controls.
// Code blocks remain literal. Ordinal zero is reserved for the URL field.
func (p *pictureChoice) Split(c comment) []fragment {
	var parts []fragment
	from, index := 0, 0
	text := func(s string) {
		if s == "" {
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
	for at := 0; at < len(c.Body); {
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
		index++
		pic := p.make(1, index, string(img.Destination), string(img.Text(source)))
		if pic == nil {
			return ast.WalkContinue, nil
		}
		var out bytes.Buffer
		if err := pages.ExecuteTemplate(&out, "picture", pic); err != nil {
			return ast.WalkStop, err
		}
		_, err := w.Write(out.Bytes())
		return ast.WalkSkipChildren, err
	}
}
