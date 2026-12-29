package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"
)

func version() string {
	var revision string
	var dirty bool
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				revision = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
	}
	if revision == "" {
		return "dev"
	}
	if dirty {
		return revision + ".dirty"
	}
	return revision
}

func listen(address, socket string) (net.Listener, error) {
	if socket != "" {
		// Never unlink a pre-existing socket or path on startup.
		l, err := net.Listen("unix", socket)
		if err != nil {
			return nil, err
		}
		if err = os.Chmod(socket, 0660); err != nil {
			l.Close()
			return nil, err
		}
		return l, nil
	}
	ip, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(ip).IsLoopback() {
		return nil, errors.New("use a loopback IP:port or -socket")
	}
	return net.Listen("tcp", address)
}

func defaultDB() string {
	state := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "threadpaste", "board.db")
}

func run() error {
	dbPath := flag.String("db", defaultDB(), "SQLite path")
	address := flag.String("listen", "127.0.0.1:18787", "loopback address")
	socket := flag.String("socket", "", "Unix socket path instead of TCP")
	adminSocket := flag.String("mcp-socket", "", "private Unix socket for the admin MCP server only")
	stdio := flag.Bool("mcp-stdio", false, "serve admin MCP over stdin/stdout using a dedicated -boards configuration")
	config := flag.String("boards", "", "private JSON configuration for one or more boards")
	showVersion := flag.Bool("version", false, "print build revision")
	flag.Parse()
	explicit := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if explicit["mcp-stdio"] && (!*stdio || *config == "" || explicit["listen"] || explicit["socket"] ||
		explicit["mcp-socket"] || explicit["db"] || explicit["version"]) {
		return errors.New("use -mcp-stdio with only -boards and an explicit stdio configuration")
	}
	if *showVersion {
		fmt.Println("threadpaste", version())
		return nil
	}
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if *dbPath == "" {
		return errors.New("set -db or provide HOME or XDG_STATE_HOME")
	}
	operator := explicit["mcp-socket"]
	if explicit["boards"] && (*config == "" || explicit["db"]) {
		return errors.New("use -boards with a configuration file and without -db")
	}
	root := filepath.Join(filepath.Dir(*dbPath), "boards")
	if *stdio {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runStdio(ctx, *config, root)
	}
	role := "web"
	if operator {
		if explicit["listen"] || explicit["socket"] || *config == "" || !privateDirectory(filepath.Dir(*adminSocket)) {
			return errors.New("admin mode requires -boards and -mcp-socket in a private 0700 directory, without web listener flags")
		}
		*socket = *adminSocket
		role = "admin MCP"
	}
	var handler http.Handler
	if *config != "" {
		h, closeAll, err := openTenants(*config, root, operator)
		if err != nil {
			return err
		}
		defer closeAll()
		handler = h
	} else {
		if err := os.MkdirAll(filepath.Dir(*dbPath), 0700); err != nil {
			return err
		}
		b, err := openBoard(*dbPath)
		if err != nil {
			return err
		}
		defer b.Close()
		handler = b.handler()
	}
	l, err := listen(*address, *socket)
	if err != nil {
		return err
	}
	defer l.Close()
	if operator {
		if err := os.Chmod(*socket, 0600); err != nil {
			return err
		}
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 8 * time.Second,
		ReadTimeout:       45 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    16 << 10,
		// No access log or request-dependent addresses in standard server diagnostics.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	log.Printf("threadpaste %s %s listening on %s", version(), role, l.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(timeout)
	}
}

func main() {
	syscall.Umask(0077)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
