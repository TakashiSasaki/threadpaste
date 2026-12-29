package main

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The selected board belongs to one call, never a session or a mutable
// "current board". IDs are matched only against boards opened at startup.
type target struct {
	BoardID string `json:"board_id" jsonschema:"list_boards で確認した板 ID。省略・一括指定は不可"`
}

type managedBoards []*board

func onBoard[I, O any](ctx context.Context, all managedBoards, dest target, in I, fn func(*board, context.Context, I) (O, error)) (O, error) {
	for _, b := range all {
		if dest.BoardID == b.tenant.ID {
			return fn(b, ctx, in)
		}
	}
	var empty O
	return empty, inputError("list_boards で対象の board_id を確認してください。")
}

func (all managedBoards) server(meta mcp.Meta) *mcp.Server {
	s := newCatalog("threadpaste-admin", "Threadpaste 全板管理", "最初に list_boards で板 ID と名前を確認してください。スレ番号とレス番号は板ごとに独立しています。")
	s.meta = meta
	register(s, "list_boards", "管理対象の全板の ID、名前、スレ数、レス数、お知らせ、停止状態を取得します。", true, all.list)
	register(s, "search_all_boards", "全板を横断して AND 検索し、総件数と新しい順に最大20件を板 ID 付きで返します。続きは search_posts で板を指定します。", true, all.search)
	register(s, "board_status", "指定した板のお知らせ、書き込み停止状態、スレ数とレス数を確認します。", true,
		func(ctx context.Context, a target) (boardStatus, error) {
			return onBoard(ctx, all, a, struct{}{}, (*board).status)
		})
	register(s, "list_threads", "指定した板のスレを更新順に取得します。固定スレが先頭です。", true,
		func(ctx context.Context, a struct {
			target
			listInput
		}) (threadList, error) {
			return onBoard(ctx, all, a.target, a.listInput, (*board).threads)
		})
	register(s, "read_entry", "指定した板とスレの本文（1番）または返信を画像を開かずに読みます。", true,
		func(ctx context.Context, a struct {
			target
			entryInput
		}) (entryOutput, error) {
			return onBoard(ctx, all, a.target, a.entryInput, (*board).entry)
		})
	register(s, "search_posts", "指定した板全体またはその中の1スレを空白区切りで AND 検索します。", true,
		func(ctx context.Context, a struct {
			target
			lookupInput
		}) (lookupOutput, error) {
			return onBoard(ctx, all, a.target, a.lookupInput, (*board).lookup)
		})
	register(s, "set_board", "指定した板のお知らせを掲載・解除し、一般の書き込みを停止・再開します。未指定項目は維持します。", false,
		func(ctx context.Context, a struct {
			target
			boardInput
		}) (settings, error) {
			return onBoard(ctx, all, a.target, a.boardInput, (*board).setBoard)
		})
	register(s, "set_thread", "指定した板とスレの固定・解除、一般の返信の停止・再開を行います。未指定項目は維持します。", false,
		func(ctx context.Context, a struct {
			target
			threadInput
		}) (threadState, error) {
			return onBoard(ctx, all, a.target, a.threadInput, (*board).changeThread)
		})
	register(s, "post_as_admin", "指定した板に★ 管理人として新しいスレを公開します。停止中も実行でき、取り消せません。", false,
		func(ctx context.Context, a struct {
			target
			postInput
		}) (publication, error) {
			return onBoard(ctx, all, a.target, a.postInput, (*board).adminPost)
		})
	register(s, "reply_as_admin", "指定した板とスレに★ 管理人として返信します。停止中も実行でき、取り消せません。", false,
		func(ctx context.Context, a struct {
			target
			replyInput
		}) (publication, error) {
			return onBoard(ctx, all, a.target, a.replyInput, (*board).adminReply)
		})
	return s.Server
}

type boardList struct {
	Boards []boardStatus `json:"boards"`
}

func (all managedBoards) list(ctx context.Context, _ struct{}) (boardList, error) {
	var out boardList
	for _, b := range all {
		status, err := b.status(ctx, struct{}{})
		if err != nil {
			return boardList{}, err
		}
		out.Boards = append(out.Boards, status)
	}
	return out, nil
}

type acrossInput struct {
	Query string `json:"query" jsonschema:"128文字、8語まで"`
	Scope string `json:"scope,omitempty" jsonschema:"all / title / body / comments"`
}
type acrossHit struct {
	BoardID string `json:"board_id"`
	Created string `json:"created_utc"`
	resultItem
}
type acrossOutput struct {
	Total   int         `json:"total"`
	Results []acrossHit `json:"results"`
}

func (all managedBoards) search(ctx context.Context, a acrossInput) (acrossOutput, error) {
	out := acrossOutput{Results: []acrossHit{}}
	s := searchOptions{Query: a.Query, Scope: a.Scope}
	if msg := s.validate(); msg != "" {
		return out, inputError(msg)
	}
	if len(s.Terms) == 0 {
		return out, inputError("検索語を入力してください。")
	}
	// Read one page per board, sequentially. Never return an incomplete
	// total or open another database in response to a search.
	for _, b := range all {
		hits, total, err := b.find(ctx, s, 1)
		if err != nil {
			return acrossOutput{}, err
		}
		out.Total += total
		for _, h := range hits {
			out.Results = append(out.Results, acrossHit{b.tenant.ID, time.UnixMicro(h.Created).UTC().Format("2006-01-02T15:04:05.000000Z"),
				resultItem{h.ID, h.Number, unmark(h.Title), unmark(h.Snippet)}})
		}
		sort.SliceStable(out.Results, func(i, j int) bool { return out.Results[i].Created > out.Results[j].Created })
		if len(out.Results) > hitsPerPage {
			out.Results = slices.Delete(out.Results, hitsPerPage, len(out.Results))
		}
	}
	return out, nil
}
