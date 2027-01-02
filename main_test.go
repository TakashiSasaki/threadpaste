package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestListenAndDataPaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	if got := defaultDB(); got != filepath.Join(dir, "threadpaste", "board.db") {
		t.Fatalf("unexpected data path: %s", got)
	}
	for _, addr := range []string{":0", "0.0.0.0:0", "[::]:0", "192.0.2.1:0", "example.net:0", "127.0.0.1:", "[::1%lo]:0", "127.0.0.1:http"} {
		if l, err := listen(addr, ""); err == nil {
			l.Close()
			t.Fatalf("unexpected public listen: %s", addr)
		}
	}
	l, err := listen("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	if !l.Addr().(*net.TCPAddr).IP.IsLoopback() {
		t.Fatal(l.Addr())
	}
	l.Close()
	sock := filepath.Join(dir, "web.sock")
	l, err = listen("", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	info, err := os.Stat(sock)
	if err != nil || info.Mode().Perm() != 0660 {
		t.Fatalf("%v %v", info, err)
	}
	if other, err := listen("", sock); err == nil {
		other.Close()
		t.Fatal("live socket replaced")
	}
}
