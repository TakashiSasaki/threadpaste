package main

import (
	"context"
	"net/http"
	"strings"
)

// The public index is built exclusively from the web configuration. It
// contains no admin grants, database handles, counters or user submissions.
type publicBoard struct {
	Name     string `json:"name"`
	Subtitle string `json:"subtitle,omitempty"`
	URL      string `json:"url" jsonschema:"板のトップページ。相対パスは接続先を基準に解決"`
	MCPURL   string `json:"mcp_url" jsonschema:"この板の公開 MCP エンドポイント"`
	Current  bool   `json:"current" jsonschema:"現在接続している板なら true"`
}

type publicBoardList struct {
	Boards []publicBoard `json:"boards"`
}

type destination struct {
	id   string
	link publicBoard
}

type boardIndex struct {
	web, onion []destination
}

func (d directory) boardIndex() boardIndex {
	if !d.PublicBoardList {
		return boardIndex{}
	}
	return boardIndex{web: d.boardLinks(false), onion: d.boardLinks(true)}
}

func (d directory) boardLinks(onion bool) []destination {
	scheme := "https://"
	if onion {
		scheme = "http://"
	}
	var links []destination
	for _, t := range d.Boards {
		// The first matching Web host represents the board. A guide's
		// MCP-only alias cannot become a board navigation target.
		for _, host := range t.WebHosts {
			if strings.HasSuffix(host, ".onion") != onion {
				continue
			}
			base := scheme + host
			links = append(links, destination{t.ID, publicBoard{
				Name: t.Name, Subtitle: t.Subtitle, URL: base + "/", MCPURL: base + mcpPath,
			}})
			break
		}
	}
	return links
}

type boardLinksKey struct{}

// host has already matched the exact route. Do not inspect forwarded headers
// or place a request-supplied string in a URL.
func (index boardIndex) attach(r *http.Request, host string) *http.Request {
	links := index.web
	if strings.HasSuffix(host, ".onion") {
		links = index.onion
	}
	return r.WithContext(context.WithValue(r.Context(), boardLinksKey{}, links))
}

func (b *board) publicBoards(ctx context.Context) []publicBoard {
	links, shared := ctx.Value(boardLinksKey{}).([]destination)
	if !shared {
		// A standalone listener has no trusted public hostname. Do not
		// infer a directory from the Host header or from the database root.
		return []publicBoard{{Name: b.tenant.Name, Subtitle: b.tenant.Subtitle, URL: "/", MCPURL: mcpPath, Current: true}}
	}
	out := make([]publicBoard, 0, len(links))
	for _, dst := range links {
		item := dst.link
		item.Current = dst.id == b.tenant.ID
		out = append(out, item)
	}
	return out
}

func (b *board) publicListBoards(ctx context.Context, _ struct{}) (publicBoardList, error) {
	return publicBoardList{Boards: b.publicBoards(ctx)}, nil
}
