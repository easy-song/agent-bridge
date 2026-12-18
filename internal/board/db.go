// Package board keeps queue transitions, results and delivery in the same SQLite transaction.
package board

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	_ "github.com/mattn/go-sqlite3"
)

//go:embed schema.sql
var schema string

type Board struct {
	Dir      string
	Policy   Policy
	pageSize int64
	db       *sql.DB
	bell     *os.File
	mu       sync.Mutex
	events   chan struct{}
	watcher  *fsnotify.Watcher
}

func ID(prefix string) string {
	var raw [12]byte
	rand.Read(raw[:])
	return prefix + hex.EncodeToString(raw[:])
}
func now() int64 { return time.Now().UnixMilli() }

func Open(dir string) (*Board, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("use a private directory (mode 0700): %s", dir)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	path := url.URL{Scheme: "file", Path: filepath.Join(dir, "bridge.db")}
	db, err := sql.Open("sqlite3", path.String()+"?_busy_timeout=5000&_foreign_keys=on&_txlock=immediate&_synchronous=NORMAL&_cache_size=-1024")
	if err != nil {
		return nil, err
	}
	// One connection per process. Cross-process readers still run concurrently with the writer.
	db.SetMaxOpenConns(1)
	b := &Board{Dir: dir, db: db, events: make(chan struct{})}
	if err = b.policy(); err == nil {
		err = b.init()
	}
	if err == nil {
		err = b.configure()
	}
	if err == nil {
		// Additive upgrade for existing v1 boards. Keep old task records intact.
		err = b.ensureSettings()
	}
	if err == nil {
		_, err = b.db.Exec(callbackSchema + collaborationSchema + workflowSchema)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	b.bell, err = os.OpenFile(filepath.Join(dir, "wake"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		db.Close()
		return nil, err
	}
	return b, nil
}

func (b *Board) init() error {
	var v int
	if err := b.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v == 1 {
		return nil
	}
	if v != 0 {
		return fmt.Errorf("unsupported database version %d", v)
	}
	if _, err := b.db.Exec("PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
		return err
	}
	// A fresh directory may be opened concurrently by multiple CLI clients.
	for i := 0; ; i++ {
		_, err := b.db.Exec("PRAGMA journal_mode=WAL")
		if err == nil {
			break
		}
		if i == 8 {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v == 0 {
		if _, err = tx.Exec(schema); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *Board) Close() error {
	b.mu.Lock()
	w := b.watcher
	b.mu.Unlock()
	if w != nil {
		w.Close()
	}
	b.bell.Close()
	return b.db.Close()
}

func (b *Board) write(fn func(*sql.Tx) error) error {
	if err := b.checkWAL(); err != nil {
		return err
	}
	return b.commit(fn)
}
func (b *Board) commit(fn func(*sql.Tx) error) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	if err = b.maintain(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	b.signal()
	return nil
}

// Only a hint. The database is the source of truth. No polling per task or per subscriber.
func (b *Board) signal() { _, _ = b.bell.WriteAt([]byte{1}, 0) }
func (b *Board) broadcast() {
	b.mu.Lock()
	defer b.mu.Unlock()
	close(b.events)
	b.events = make(chan struct{})
}
func (b *Board) Changes() (<-chan struct{}, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.watcher == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			return nil, err
		}
		if err = w.Add(b.bell.Name()); err != nil {
			w.Close()
			return nil, err
		}
		b.watcher = w
		go func() {
			for {
				select {
				case _, ok := <-w.Events:
					if !ok {
						return
					}
				case _, ok := <-w.Errors:
					if !ok {
						return
					}
				}
				b.broadcast()
			}
		}()
	}
	return b.events, nil
}

// Await subscribes before reading so even a completion during the query is observed.
func (b *Board) Await(ctx context.Context, ready func() (bool, error)) error {
	for {
		ch, err := b.Changes()
		if err != nil {
			return err
		}
		done, err := ready()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		case <-time.After(30 * time.Second): // Recover if the host dropped a filesystem event.
		}
	}
}

var errStateChanged = errors.New("not found or state changed")

func changed(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return errStateChanged
	}
	return nil
}
