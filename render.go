package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

//go:embed web/* landing/index.html landing/favicon.svg landing/style.css landing/site.js
var assets embed.FS

// Keep Markdown links inert. The default renderer suppresses raw HTML.
type localOnly struct{ pictures *pictureChoice }

func (l localOnly) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	labelOnly := func(_ util.BufWriter, _ []byte, _ ast.Node, _ bool) (ast.WalkStatus, error) {
		return ast.WalkContinue, nil
	}
	reg.Register(ast.KindLink, labelOnly)
	reg.Register(ast.KindImage, l.pictures.markdownImage())
	reg.Register(ast.KindAutoLink, func(w util.BufWriter, s []byte, n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			_, err := w.Write(util.EscapeHTML(n.(*ast.AutoLink).Label(s)))
			return ast.WalkContinue, err
		}
		return ast.WalkContinue, nil
	})
}

func (p *pictureChoice) Markdown(body string) (template.HTML, error) {
	md := goldmark.New(goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(localOnly{p}, 100))))
	var out bytes.Buffer
	if err := md.Convert([]byte(body), &out); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil
}

func threadURL(id int64, page int) string {
	base := fmt.Sprintf("/p/%d", id)
	if page > 1 {
		return base + "?page=" + strconv.Itoa(page)
	}
	return base
}

func pageOf(n int) int { return max(0, n-2)/repliesPerPage + 1 }

func permalink(id int64, n int) string {
	return threadURL(id, pageOf(n)) + "#r" + strconv.Itoa(n)
}

// Each text fragment remains subject to html/template escaping.
type fragment struct {
	Text, Link string
	Picture    *picture
}

// Japanese input methods can emit full-width digits and brackets. Keep
// the typed text as the label, and use ASCII only to resolve the number.
var reference = regexp.MustCompile(`(?:>>|＞＞)([1-9１-９][0-9０-９]*)`)

func asciiDigit(r rune) rune {
	if r >= '０' && r <= '９' {
		return '0' + r - '０'
	}
	return r
}

func references(id int64, c comment) []fragment {
	var parts []fragment
	at := 0
	for _, pair := range reference.FindAllStringSubmatchIndex(c.Body, -1) {
		raw := c.Body[pair[0]:pair[1]]
		n, err := strconv.Atoi(strings.Map(asciiDigit, c.Body[pair[2]:pair[3]]))
		if err != nil || n >= c.Number {
			continue
		}
		if at < pair[0] {
			parts = append(parts, fragment{Text: c.Body[at:pair[0]]})
		}
		parts = append(parts, fragment{Text: raw, Link: permalink(id, n)})
		at = pair[1]
	}
	if at < len(c.Body) {
		parts = append(parts, fragment{Text: c.Body[at:]})
	}
	return parts
}

type view struct {
	Brand                     tenant
	Boards                    []publicBoard
	PWA                       bool
	Settings                  settings
	Closed                    bool
	Nonce                     string
	Pictures                  *pictureChoice
	Search                    searchOptions
	Hits                      []searchHit
	Count                     int
	Screen, Title, Error, Key string
	Post                      post
	Draft                     comment
	Items                     []post
	Replies                   []comment
	Page, TotalPages          int
	Prev, Next                string
	Newest                    bool
}

var pages = template.Must(template.New("board").Funcs(template.FuncMap{
	"link": permalink,
	"kind": func(s string) string {
		return map[string]string{"text": "テキスト", "code": "コード", "markdown": "Markdown"}[s]
	},
	"inc":      func(n int) int { return n + 1 },
	"datetime": func(t int64) string { return time.UnixMicro(t).UTC().Format(time.RFC3339) },
	"date": func(t int64) string {
		d := time.UnixMicro(t).UTC()
		return d.Format("2006/01/02") + "(" + string([]rune("日月火水木金土")[d.Weekday()]) + ") " + d.Format("15:04:05")
	},
	"short": func(t int64) string { return time.UnixMicro(t).UTC().Format("2006/01/02 15:04") },
}).ParseFS(assets, "web/*.html"))

func render(w http.ResponseWriter, status int, v view) {
	var buf bytes.Buffer
	h := w.Header()
	policy := h.Get("Content-Security-Policy")
	pic := v.Pictures
	var err error
	if pic != nil && pic.Inline {
		if pic.Match != nil {
			err = pages.ExecuteTemplate(&buf, "imageView", pic.Match)
		}
		policy = "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	} else {
		err = pages.ExecuteTemplate(&buf, "page", v)
	}
	if err != nil {
		log.Print("template rendering failed")
		http.Error(w, "表示できませんでした。", 500)
		return
	}
	images := ""
	if v.Brand.SVGIcon && (pic == nil || !pic.Inline) {
		images = " 'self'"
	}
	if pic != nil && pic.Selected != "" {
		if pic.Match == nil {
			fail(w, 404, "指定された画像が見つかりません。")
			return
		}
		images += " " + pic.Origin
	}
	if images != "" {
		policy += "; img-src" + images
	}
	if v.PWA && (pic == nil || !pic.Inline) {
		policy += "; manifest-src 'self'"
		if v.Screen == "index" {
			policy += "; worker-src 'self'"
		}
	}
	if v.Nonce != "" {
		policy += "; connect-src 'self'; script-src 'nonce-" + v.Nonce + "'"
		if pic != nil && pic.HasImages {
			policy += "; frame-src 'self'"
		}
	}
	h.Set("Content-Security-Policy", policy)
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func fail(w http.ResponseWriter, status int, why string) {
	render(w, status, view{Brand: tenant{Name: "掲示板"}, Screen: "error", Title: http.StatusText(status), Error: why})
}

func cleanLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}
