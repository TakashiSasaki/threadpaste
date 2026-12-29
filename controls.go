package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type settings struct {
	Notice string `json:"notice"`
	Paused bool   `json:"paused"`
}

type threadState struct {
	ID     int64 `json:"thread_id"`
	Pinned bool  `json:"pinned"`
	Locked bool  `json:"locked"`
}

var errClosed = errors.New("posting paused or thread locked")

// The original schema has version 0. An immediate transaction also serializes
// startup when the board and the operator service open the same file.
func initControls(db *sql.DB, key string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		_, err = tx.Exec(`
        ALTER TABLE posts ADD COLUMN admin INTEGER NOT NULL DEFAULT 0 CHECK(admin IN (0,1));
        ALTER TABLE posts ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0 CHECK(pinned IN (0,1));
        ALTER TABLE posts ADD COLUMN locked INTEGER NOT NULL DEFAULT 0 CHECK(locked IN (0,1));
        ALTER TABLE comments ADD COLUMN admin INTEGER NOT NULL DEFAULT 0 CHECK(admin IN (0,1));
        CREATE INDEX pinned_activity ON posts(pinned DESC,bumped DESC,id DESC);
        CREATE TABLE board_settings (
            id INTEGER PRIMARY KEY CHECK(id=1),
            board_key TEXT NOT NULL,
            notice TEXT NOT NULL,
            paused INTEGER NOT NULL CHECK(paused IN (0,1))
        ) STRICT;
        INSERT INTO board_settings VALUES (1,'','',0);
        PRAGMA user_version=1;`)
		if err != nil {
			return err
		}
	case 1:
	default:
		return fmt.Errorf("unsupported board schema %d", version)
	}
	// A database may be adopted from a single-board installation once.
	// A later mix-up during a restore must fail before serving any posts.
	var stored string
	if err = tx.QueryRow("SELECT board_key FROM board_settings WHERE id=1").Scan(&stored); err != nil {
		return err
	}
	if stored == "" && key != "" {
		if _, err = tx.Exec("UPDATE board_settings SET board_key=? WHERE id=1", key); err != nil {
			return err
		}
	} else if stored != key {
		return errors.New("database belongs to a different board")
	}
	return tx.Commit()
}

// Check after an idempotent replay has been identified and before any new
// content is committed. The UI is advisory, including for already-open forms.
func allowWrite(ctx context.Context, tx *sql.Tx, id int64, admin bool) error {
	if admin {
		return nil
	}
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT paused OR coalesce((SELECT locked FROM posts WHERE id=?),0)
        FROM board_settings WHERE id=1`, id).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return errClosed
	}
	return nil
}

func (b *board) settings(ctx context.Context) (settings, error) {
	var s settings
	err := b.read.QueryRowContext(ctx, "SELECT notice,paused FROM board_settings WHERE id=1").Scan(&s.Notice, &s.Paused)
	return s, err
}

// An omitted field leaves its previous value unchanged. Each setter returns
// the state from the same statement, including during concurrent updates.
func (b *board) configure(ctx context.Context, notice *string, paused *bool) (settings, error) {
	var s settings
	err := b.db.QueryRowContext(ctx, `UPDATE board_settings SET notice=coalesce(?,notice),paused=coalesce(?,paused)
        WHERE id=1 RETURNING notice,paused`, notice, paused).Scan(&s.Notice, &s.Paused)
	return s, err
}

func (b *board) setThread(ctx context.Context, id int64, pinned, locked *bool) (threadState, error) {
	var s threadState
	err := b.db.QueryRowContext(ctx, `UPDATE posts SET pinned=coalesce(?,pinned),locked=coalesce(?,locked)
        WHERE id=? RETURNING id,pinned,locked`, pinned, locked, id).Scan(&s.ID, &s.Pinned, &s.Locked)
	return s, err
}
