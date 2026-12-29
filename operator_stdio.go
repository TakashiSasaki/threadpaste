package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The parent process is the principal. A dedicated owner-only file fixes the
// grant before the first request. HTTP tokens and peer headers have no role.
func openStdio(config, root string) (*mcp.Server, func(), error) {
	d, err := loadDirectory(config)
	if err != nil {
		return nil, nil, err
	}
	if d.AdminStdio == "" {
		return nil, nil, errors.New("stdio requires a separate configuration with admin_stdio")
	}
	var boards managedBoards
	for i, t := range d.Boards {
		b, err := openConfiguredBoard(root, t, d.RequireExisting)
		if err != nil {
			boards.close()
			return nil, nil, fmt.Errorf("open board %d: %w", i+1, err)
		}
		boards = append(boards, b)
	}
	if d.AdminStdio == "board" {
		return boards[0].operatorServer(), boards.close, nil
	}
	return boards.server(nil), boards.close, nil
}

func runStdio(ctx context.Context, config, root string) error {
	server, closeAll, err := openStdio(config, root)
	if err != nil {
		return err
	}
	defer closeAll()
	err = server.Run(ctx, &mcp.StdioTransport{MaxLineLength: maxOperatorRequest})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		// Transport errors may include the incoming request. Keep them off both streams.
		return errors.New("MCP stdio transport ended unexpectedly")
	}
	return nil
}
