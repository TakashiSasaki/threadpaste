package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Both local transports use the same explicit board list and tool definitions.
// Previously issued admin_stdio configurations cannot open a TCP listener.
func openAdmin(config, root string, stdio bool) (*mcp.Server, func(), error) {
	d, err := loadDirectory(config)
	if err != nil {
		return nil, nil, err
	}
	scope := d.AdminLocal
	if stdio && scope == "" {
		scope = d.AdminStdio
	}
	if scope == "" {
		return nil, nil, errors.New("use a dedicated configuration with admin_local")
	}
	var boards managedBoards
	for i, t := range d.Boards {
		b, err := openConfiguredBoard(root, t, d.AdminLocal != "" || d.RequireExisting)
		if err != nil {
			boards.close()
			return nil, nil, fmt.Errorf("open board %d: %w", i+1, err)
		}
		boards = append(boards, b)
	}
	if scope == "board" {
		return boards[0].operatorServer(), boards.close, nil
	}
	return boards.server(), boards.close, nil
}

func runStdio(ctx context.Context, config, root string) error {
	server, closeAll, err := openAdmin(config, root, true)
	if err != nil {
		return err
	}
	defer closeAll()
	err = server.Run(ctx, &mcp.StdioTransport{MaxLineLength: maxMCPRequest})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
		// Transport errors may include the incoming request. Keep them off both streams.
		return errors.New("MCP stdio transport ended unexpectedly")
	}
	return nil
}
