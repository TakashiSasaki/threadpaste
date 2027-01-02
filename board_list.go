package main

import (
	"context"
	"fmt"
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

// Each registered hostname has its own immutable list, even when several
// names reach the same board. An empty list must serialize as [].
type boardIndex map[string][]publicBoard

func buildBoardIndex(boards []tenant, owners map[string]string) (boardIndex, error) {
	index := make(boardIndex, len(owners))
	for host := range owners {
		index[host] = []publicBoard{}
	}
	for i, t := range boards {
		// Default to an exact self-link on each of the board's own Web
		// hosts. An explicit list_on replaces these defaults in full.
		self := make(map[string]string, len(t.WebHosts))
		for _, host := range t.WebHosts {
			self[host] = host
		}
		listings := t.ListOn
		if listings == nil {
			listings = self
		}
		for host, target := range listings {
			if owners[host] == "" {
				return nil, fmt.Errorf("unregistered list_on host for board %d", i+1)
			}
			if _, ok := self[target]; !ok {
				return nil, fmt.Errorf("list_on target must be a web host of board %d", i+1)
			}
			// Transport only constrains links. It never grants membership.
			onion := strings.HasSuffix(target, ".onion")
			if onion != strings.HasSuffix(host, ".onion") {
				return nil, fmt.Errorf("list_on link crosses between Web and Onion for board %d", i+1)
			}
			scheme := "https://"
			if onion {
				scheme = "http://"
			}
			base := scheme + target
			index[host] = append(index[host], publicBoard{
				Name: t.Name, Subtitle: t.Subtitle, URL: base + "/", MCPURL: base + mcpPath,
				Current: owners[host] == t.ID,
			})
		}
	}
	return index, nil
}

type boardLinksKey struct{}

// The caller has matched this exact hostname against the routing table.
func (index boardIndex) attach(r *http.Request, host string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), boardLinksKey{}, index[host]))
}

func (b *board) publicBoards(ctx context.Context) []publicBoard {
	if links, ok := ctx.Value(boardLinksKey{}).([]publicBoard); ok {
		return links
	}
	// A standalone listener has no trusted public hostname.
	return []publicBoard{{Name: b.tenant.Name, Subtitle: b.tenant.Subtitle, URL: "/", MCPURL: mcpPath, Current: true}}
}

func (b *board) publicListBoards(ctx context.Context, _ struct{}) (publicBoardList, error) {
	return publicBoardList{Boards: b.publicBoards(ctx)}, nil
}
