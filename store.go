package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const (
	threadsPerPage = 24
	repliesPerPage = 50
)

// The opening post is always #1. A transaction allocates each new number
// and writes its comment together, so failed writes cannot leave gaps.
const schema = `
CREATE TABLE IF NOT EXISTS posts (
	id INTEGER PRIMARY KEY,
	submission TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL,
	body TEXT NOT NULL,
	format TEXT NOT NULL CHECK (format IN ('text','code','markdown')),
	created INTEGER NOT NULL,
	bumped INTEGER NOT NULL,
	replies INTEGER NOT NULL DEFAULT 0 CHECK (replies >= 0)
) STRICT;
CREATE INDEX IF NOT EXISTS active ON posts(bumped DESC, id DESC);
CREATE TABLE IF NOT EXISTS comments (
	post_id INTEGER NOT NULL REFERENCES posts(id),
	number INTEGER NOT NULL CHECK (number >= 2),
	submission TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	body TEXT NOT NULL,
	created INTEGER NOT NULL,
	sage INTEGER NOT NULL CHECK (sage IN (0,1)),
	PRIMARY KEY (post_id,number)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS image_links (
	post_id INTEGER NOT NULL REFERENCES posts(id),
	number INTEGER NOT NULL CHECK (number >= 1),
	url TEXT NOT NULL,
	PRIMARY KEY(post_id,number)
) STRICT, WITHOUT ROWID;`

type board struct {
	tenant      tenant
	db          *sql.DB // Writes are serialized. WAL readers use a separate read-only pool.
	read        *sql.DB
	searchSlots chan struct{}
}

func (b *board) Close() error {
	return errors.Join(b.read.Close(), b.db.Close())
}

type post struct {
	ID                         int64
	Title, Body, Format, Image string
	Created, Bumped            int64
	Replies                    int
	Admin, Pinned, Locked      bool
}

type comment struct {
	Number            int
	Name, Body, Image string
	Created           int64
	Sage, Admin       bool
}

func openBoard(filename string) (*board, error) {
	return openTenant(filename, tenant{Name: "Threadpaste"})
}

func openTenant(filename string, t tenant) (*board, error) {
	return openTenantStore(filename, t, false)
}

func openTenantStore(filename string, t tenant, requireExisting bool) (*board, error) {
	full, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: full}
	opts := "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	if requireExisting {
		opts += "&mode=rw"
	} else {
		opts += "&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", u.String()+"?"+opts)
	if err != nil {
		return nil, err
	}
	// Only one transaction can write to a SQLite database at a time.
	db.SetMaxOpenConns(1)
	if requireExisting {
		// An operator attaching to a live board must not create, adopt,
		// migrate or rebuild a database just by connecting.
		var key string
		err = db.QueryRow(`SELECT board_key FROM board_settings WHERE id=1
			AND (SELECT user_version FROM pragma_user_version)=1
			AND EXISTS(SELECT 1 FROM sqlite_schema WHERE name='search_v2')`).Scan(&key)
		if err != nil || key != t.ID {
			db.Close()
			return nil, errors.New("expected an initialized database for this board ID")
		}
	} else {
		if _, err = db.Exec(schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("initialize board: %w", err)
		}
		if err = initControls(db, t.ID); err != nil {
			db.Close()
			return nil, fmt.Errorf("initialize board controls: %w", err)
		}
		if err = initSearch(db); err != nil {
			db.Close()
			return nil, fmt.Errorf("initialize search index: %w", err)
		}
	}
	read, err := sql.Open("sqlite", u.String()+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=cache_size(-1024)")
	if err != nil {
		db.Close()
		return nil, err
	}
	read.SetMaxOpenConns(3)
	read.SetMaxIdleConns(1)
	if err = read.Ping(); err != nil {
		read.Close()
		db.Close()
		return nil, err
	}
	// At least one connection remains available for ordinary views.
	return &board{tenant: t, db: db, read: read, searchSlots: make(chan struct{}, 2)}, nil
}

// A fresh random submission ID belongs to one form, never to a visitor.
// A retry of the same form returns the original permalink.
func (b *board) create(ctx context.Context, key string, p post) (int64, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMicro()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO posts(submission,title,body,format,created,bumped,admin)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(submission) DO NOTHING RETURNING id`,
		key, p.Title, p.Body, p.Format, now, now, p.Admin).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `SELECT id FROM posts WHERE submission=? AND title=? AND body=? AND format=? AND admin=?
			AND coalesce((SELECT url FROM image_links WHERE post_id=posts.id AND number=1),'')=?`,
			key, p.Title, p.Body, p.Format, p.Admin, p.Image).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errReused
		}
		return id, err
	}
	if err != nil {
		return 0, err
	}
	if err = allowWrite(ctx, tx, id, p.Admin); err != nil {
		return 0, err
	}
	if err = addImage(ctx, tx, id, 1, p.Image); err != nil {
		return 0, err
	}
	if err = indexEntry(ctx, tx, id, 1, p.Title, p.Body); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

var errReused = errors.New("form already submitted with different content")

func (b *board) reply(ctx context.Context, id int64, key string, c comment) (int, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT number, post_id=? AND name=? AND body=? AND sage=? AND admin=?
		AND coalesce((SELECT url FROM image_links i WHERE i.post_id=comments.post_id AND i.number=comments.number),'')=?
		FROM comments WHERE submission=?`, id, c.Name, c.Body, c.Sage, c.Admin, c.Image, key).Scan(&n, &same)
	if err == nil {
		if !same {
			return 0, errReused
		}
		return n, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err = allowWrite(ctx, tx, id, c.Admin); err != nil {
		return 0, err
	}
	now := time.Now().UnixMicro()
	err = tx.QueryRowContext(ctx, `UPDATE posts SET replies=replies+1,
		bumped=CASE WHEN ? THEN bumped ELSE ? END WHERE id=? RETURNING replies+1`, c.Sage, now, id).Scan(&n)
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO comments(post_id,number,submission,name,body,created,sage,admin)
		VALUES(?,?,?,?,?,?,?,?)`, id, n, key, c.Name, c.Body, now, c.Sage, c.Admin); err != nil {
		return 0, err
	}
	if err = addImage(ctx, tx, id, n, c.Image); err != nil {
		return 0, err
	}
	if err = indexEntry(ctx, tx, id, n, "", c.Body); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

func (b *board) list(ctx context.Context, newest bool, page int) ([]post, bool, error) {
	order := "pinned DESC, bumped DESC, id DESC"
	if newest {
		order = "id DESC"
	}
	rows, err := b.read.QueryContext(ctx, `SELECT id,title,format,created,bumped,replies,admin,pinned,locked
		FROM posts ORDER BY `+order+` LIMIT ? OFFSET ?`, threadsPerPage+1, (page-1)*threadsPerPage)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var posts []post
	for rows.Next() {
		var p post
		if err = rows.Scan(&p.ID, &p.Title, &p.Format, &p.Created, &p.Bumped, &p.Replies, &p.Admin, &p.Pinned, &p.Locked); err != nil {
			return nil, false, err
		}
		if len(posts) == threadsPerPage {
			return posts, true, nil
		}
		posts = append(posts, p)
	}
	return posts, false, rows.Err()
}

func (b *board) get(ctx context.Context, id int64) (post, error) {
	p := post{ID: id}
	err := b.read.QueryRowContext(ctx, `SELECT title,body,format,created,bumped,replies,admin,pinned,locked,coalesce(i.url,'')
		FROM posts p LEFT JOIN image_links i ON i.post_id=p.id AND i.number=1 WHERE p.id=?`, id).
		Scan(&p.Title, &p.Body, &p.Format, &p.Created, &p.Bumped, &p.Replies, &p.Admin, &p.Pinned, &p.Locked, &p.Image)
	return p, err
}

func (b *board) comments(ctx context.Context, p post, page int) ([]comment, error) {
	// Respect the count from the opening read even if new replies have arrived.
	start := 2 + (page-1)*repliesPerPage
	rows, err := b.read.QueryContext(ctx, `SELECT c.number,name,body,created,sage,admin,coalesce(i.url,'')
		FROM comments c LEFT JOIN image_links i USING(post_id,number)
		WHERE c.post_id=? AND c.number BETWEEN ? AND ? ORDER BY c.number`,
		p.ID, start, min(start+repliesPerPage-1, p.Replies+1))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var replies []comment
	for rows.Next() {
		var c comment
		if err = rows.Scan(&c.Number, &c.Name, &c.Body, &c.Created, &c.Sage, &c.Admin, &c.Image); err != nil {
			return nil, err
		}
		replies = append(replies, c)
	}
	return replies, rows.Err()
}

func addImage(ctx context.Context, tx *sql.Tx, id int64, n int, raw string) error {
	if raw == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO image_links(post_id,number,url) VALUES(?,?,?)", id, n, raw)
	return err
}
