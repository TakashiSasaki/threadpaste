package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStdioRequiresDedicatedGrant(t *testing.T) {
	config, root, httpConfig := tenantsFixture(t)
	writeFixture(t, config, httpConfig)
	reject := func() {
		t.Helper()
		if _, closeAll, err := openAdmin(config, root, true); err == nil {
			closeAll()
			t.Fatal("unexpected stdio grant")
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("opened board state before validating stdio grant")
		}
	}
	reject()
	for _, raw := range []string{
		`{"admin_host":"admin.example","admin_all":{"allow_loopback":true},"boards":[{"id":"a","name":"A"}]}`,
		`{"admin_host":"admin.example","admin_all":{"oauth":{"issuer":"https://auth.example","subject":"owner"}},"boards":[{"id":"a","name":"A"}]}`,
		`{"admin_stdio":"all","admin_host":"admin.example","boards":[{"id":"a","name":"A"}]}`,
		`{"admin_stdio":"all","boards":[{"id":"a","name":"A","admin":true}]}`,
		`{"admin_stdio":"all","boards":[{"id":"a","name":"A","web_host":"one.example"}]}`,
		`{"admin_stdio":"all","boards":[{"id":"a","name":"A","svg_icon":true}]}`,
		`{"admin_stdio":"board","boards":[{"id":"a","name":"A"},{"id":"b","name":"B"}]}`,
		`{"admin_stdio":"all","boards":[{"id":"a","name":"A"},{"id":"../b","name":"B"}]}`,
		`{"admin_stdio":"all","boards":[{"id":"a","name":"A"},{"id":"a","name":"B"}]}`,
		`{"admin_stdio":"ALL","boards":[{"id":"a","name":"A"}]}`,
		`{"admin_stdio":"all","boards":[]}`,
		`{"admin_stdio":true,"boards":[{"id":"a","name":"A"}]}`,
		`{"admin_local":"all","admin_stdio":"all","boards":[{"id":"a","name":"A"}]}`,
		`{"admin_local":"all","boards":[{"id":"a","name":"A","mcp_hosts":["alias.example"]}]}`,
		`{"admin_local":"all","boards":[{"id":"a","name":"A","web_host":"one.example"}]}`,
		`{"admin_local":"board","boards":[{"id":"a","name":"A"},{"id":"b","name":"B"}]}`,
	} {
		if err := os.WriteFile(config, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		reject()
	}
	if err := os.WriteFile(config, []byte(`{"admin_stdio":"board","boards":[{"id":"a","name":"A"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(config, 0644); err != nil {
		t.Fatal(err)
	}
	reject()
}

func TestStdioExamplesOnlyOpenListedBoards(t *testing.T) {
	for _, name := range []string{"stdio.example.json", "stdio-board.example.json"} {
		t.Run(name, func(t *testing.T) {
			config, root, _ := tenantsFixture(t)
			raw, err := os.ReadFile(filepath.Join("deploy", name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, closeAll, err := openTenants(config, root); err == nil {
				closeAll()
				t.Fatal("opened a web listener with a stdio grant")
			}
			if _, closeAll, err := openAdmin(config, root, false); err == nil {
				closeAll()
				t.Fatal("opened a TCP listener with a stdio-only grant")
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("created state on rejected startup")
			}
			d, err := loadDirectory(config)
			if err != nil {
				t.Fatal(err)
			}
			if d.RequireExisting {
				if _, closeAll, err := openAdmin(config, root, true); err == nil {
					closeAll()
					t.Fatal("opened missing board in existing-only mode")
				}
				if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("created state on existing-only startup")
				}
				b, err := openConfiguredBoard(root, d.Boards[0], false)
				if err != nil {
					t.Fatal(err)
				}
				b.Close()
			}
			// No web listener, token or OAuth keys are needed.
			for range 2 {
				s, closeAll, err := openAdmin(config, root, true)
				if err != nil || s == nil {
					t.Fatalf("open stdio: %v", err)
				}
				closeAll()
			}
			files, err := os.ReadDir(root)
			if err != nil || len(files) != 1 || files[0].Name() != "alpha" {
				t.Fatal("unexpected board state")
			}
			d.Boards[0].ID = "other"
			changed, err := json.Marshal(d)
			if err != nil || os.WriteFile(config, changed, 0600) != nil {
				t.Fatal("update fixture")
			}
			if err := os.Rename(filepath.Join(root, "alpha"), filepath.Join(root, "other")); err != nil {
				t.Fatal(err)
			}
			if _, closeAll, err := openAdmin(config, root, true); err == nil {
				closeAll()
				t.Fatal("stdio accepted a database for a different board")
			}
		})
	}
}

func TestStdioDoesNotAdoptOrInitializeExistingFiles(t *testing.T) {
	config, root, _ := tenantsFixture(t)
	grant := []byte(`{"admin_stdio":"board","require_existing":true,"boards":[{"id":"a","name":"A"}]}`)
	if err := os.WriteFile(config, grant, 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "a")
	path := filepath.Join(dir, "board.db")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if _, closeAll, err := openAdmin(config, root, true); err == nil {
			closeAll()
			t.Fatal("accepted a missing, empty or unassigned database")
		}
	}
	reject()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing database")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	reject()
	if st, err := os.Stat(path); err != nil || st.Size() != 0 {
		t.Fatal("initialized empty file")
	}
	b, err := openBoard(path)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	reject()
	// A single-board database can still be opened without a board key.
	b, err = openBoard(path)
	if err != nil {
		t.Fatal("unexpected adoption of a single-board installation")
	}
	b.Close()
}
