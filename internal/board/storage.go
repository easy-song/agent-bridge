package board

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const MiB = 1 << 20

type Policy struct {
	DatabaseMB int64 `json:"database_mb"`
	MinFreeMB  int64 `json:"min_free_mb"`
	KeepDays   int   `json:"keep_days"`
	Tasks      int   `json:"tasks"`
	Messages   int   `json:"messages"`
	Events     int   `json:"events"`
	WorktreeMB int64 `json:"worktree_mb"`
	Worktrees  int   `json:"worktrees"`
}

func (b *Board) policy() error {
	p := Policy{128, 2048, 14, 500, 1000, 5000, 1024, MaxParallel}
	raw, err := os.ReadFile(filepath.Join(b.Dir, "policy.json"))
	if err == nil {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err = d.Decode(&p); err != nil {
			return fmt.Errorf("policy.json: %w", err)
		}
		if !json.Valid(raw) {
			return errors.New("invalid policy.json")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if p.DatabaseMB < 8 || p.DatabaseMB > 4096 || p.MinFreeMB < 1 || p.MinFreeMB > 1<<30 || p.KeepDays < 1 || p.KeepDays > 3650 || p.Tasks < 1 || p.Messages < 1 || p.Events < 1 || p.Worktrees < 0 || p.Worktrees > 100 || p.WorktreeMB < 1 || p.WorktreeMB > 1048576 {
		return errors.New("invalid storage policy")
	}
	b.Policy = p
	return nil
}

func (b *Board) configure() error {
	var size int64
	if err := b.db.QueryRow("PRAGMA page_size").Scan(&size); err != nil {
		return err
	}
	b.pageSize = size
	// Bound the primary DB at the pager, even if an admission check is missed.
	_, err := b.db.Exec(fmt.Sprintf("PRAGMA max_page_count=%d; PRAGMA wal_autocheckpoint=256; PRAGMA journal_size_limit=1048576", b.Policy.DatabaseMB*MiB/size))
	return err
}
func free(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
func (b *Board) Space(dir string) error {
	n, err := free(dir)
	if err != nil {
		return err
	}
	if n < b.Policy.MinFreeMB*MiB {
		return fmt.Errorf("disk reserve reached at %s (%d MiB free, minimum %d MiB)", dir, n/MiB, b.Policy.MinFreeMB)
	}
	return nil
}
func (b *Board) used(q queryer) (int64, error) {
	var pages int64
	err := q.QueryRow("SELECT page_count-freelist_count FROM pragma_page_count,pragma_freelist_count").Scan(&pages)
	return pages * b.pageSize, err
}

// Run inside the same transaction as admission. Reserve an answer and metadata
// for every pending task so a full queue cannot prevent its own completion.
func (b *Board) admit(tx *sql.Tx) error {
	if err := b.Space(b.Dir); err != nil {
		return err
	}
	var pending int64
	if err := tx.QueryRow("SELECT count(*) FROM tasks WHERE state IN ('held','queued','running','canceling')").Scan(&pending); err != nil {
		return err
	}
	budget := b.Policy.DatabaseMB*MiB - pending*(MiB+128*1024) - MiB
	for {
		used, err := b.used(tx)
		if err != nil {
			return err
		}
		if used <= budget {
			return nil
		}
		// Pressure eviction is oldest-first. Preserve fresh completions for waiting clients.
		cutoff := now() - 60000
		n, err := purge(tx, cutoff)
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("storage quota reached; wait for pending tasks or run gc")
		}
	}
}

const mailDisposable = `(created<CAST(strftime('%s','now') AS INTEGER)*1000-3600000 OR NOT EXISTS
 (SELECT 1 FROM mail_wakes WHERE message=messages.id AND delivery IN ('pending','ready','sending','retrying')))`

const disposable = `state IN ('completed','failed','canceled','interrupted','blocked') AND managed=0
 AND NOT EXISTS(SELECT 1 FROM external_events WHERE task=tasks.id AND delivery IN ('pending','sending'))
 AND (delivery NOT IN ('pending','ready','retrying','sending') OR updated<CAST(strftime('%s','now') AS INTEGER)*1000-3600000)
 AND NOT EXISTS(SELECT 1 FROM deps d JOIN tasks child ON d.task=child.id
   WHERE d.parent=tasks.id AND child.state IN ('held','queued','running','canceling'))`

func purge(tx *sql.Tx, cutoff int64) (int64, error) {
	var n int64
	for _, q := range []string{
		"DELETE FROM tasks WHERE id IN (SELECT id FROM tasks WHERE " + disposable + " AND updated<? ORDER BY updated LIMIT 8)",
		"DELETE FROM messages WHERE id IN (SELECT id FROM messages WHERE created<? ORDER BY id LIMIT 32) AND " + mailDisposable,
		"DELETE FROM events WHERE seq IN (SELECT seq FROM events WHERE created<? AND seq<(SELECT max(seq) FROM events) ORDER BY seq LIMIT 256)",
	} {
		r, err := tx.Exec(q, cutoff)
		if err != nil {
			return 0, err
		}
		count, _ := r.RowsAffected()
		n += count
	}
	return n, nil
}

func (b *Board) maintain(tx *sql.Tx) error {
	var due bool
	if err := tx.QueryRow("SELECT (coalesce((SELECT max(seq) FROM events),0)-seq>=32 OR stamp<?) FROM maintenance", now()-3600000).Scan(&due); err != nil {
		return err
	}
	if due {
		return b.prune(tx)
	}
	return nil
}
func (b *Board) prune(tx *sql.Tx) error {
	p := b.Policy
	cutoff := time.Now().AddDate(0, 0, -p.KeepDays).UnixMilli()
	for _, op := range []struct {
		query string
		limit int
	}{
		{"DELETE FROM tasks WHERE id IN (SELECT id FROM tasks WHERE " + disposable + " ORDER BY updated DESC,rowid DESC LIMIT -1 OFFSET ?) OR (updated<? AND " + disposable + ")", p.Tasks},
		{"DELETE FROM messages WHERE (id<=(SELECT id FROM messages ORDER BY id DESC LIMIT 1 OFFSET ?) OR created<?) AND " + mailDisposable, p.Messages},
		{"DELETE FROM events WHERE seq<=(SELECT seq FROM events ORDER BY seq DESC LIMIT 1 OFFSET ?) OR (created<? AND seq<(SELECT max(seq) FROM events))", p.Events},
		{"DELETE FROM sessions WHERE id IN (SELECT id FROM sessions ORDER BY updated DESC LIMIT -1 OFFSET ?) OR updated<?", 200},
	} {
		if _, err := tx.Exec(op.query, op.limit, cutoff); err != nil {
			return err
		}
	}
	_, err := tx.Exec("UPDATE maintenance SET seq=(SELECT coalesce(max(seq),0) FROM events),stamp=?", now())
	return err
}
func (b *Board) GC() error {
	if err := b.commit(b.prune); err != nil {
		return err
	}
	// Return unused pages without building a second copy of the database.
	rows, err := b.db.Query("PRAGMA incremental_vacuum(2048)")
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	if err = rows.Err(); err != nil {
		return err
	}
	_, err = b.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

type Storage struct {
	Dir       string `json:"directory"`
	Policy    Policy `json:"policy"`
	Free      int64  `json:"free_bytes"`
	Database  int64  `json:"database_bytes"`
	Live      int64  `json:"live_bytes"`
	WAL       int64  `json:"wal_bytes"`
	Worktrees int64  `json:"worktree_bytes"`
	Managed   int    `json:"managed_worktrees"`
	Tasks     int    `json:"tasks"`
	Messages  int    `json:"messages"`
	Events    int    `json:"events"`
}

func (b *Board) Storage() (Storage, error) {
	s := Storage{Dir: b.Dir, Policy: b.Policy}
	var err error
	if s.Live, err = b.used(b.db); err != nil {
		return s, err
	}
	if s.Free, err = free(b.Dir); err != nil {
		return s, err
	}
	for name, ptr := range map[string]*int64{"bridge.db": &s.Database, "bridge.db-wal": &s.WAL} {
		if fi, e := os.Stat(filepath.Join(b.Dir, name)); e == nil {
			*ptr = fi.Size()
		}
	}
	err = b.db.QueryRow(`SELECT (SELECT count(*) FROM tasks),(SELECT count(*) FROM messages),(SELECT count(*) FROM events),(SELECT count(*) FROM tasks WHERE managed=1)`).Scan(&s.Tasks, &s.Messages, &s.Events, &s.Managed)
	if err != nil {
		return s, err
	}
	root := filepath.Join(b.Dir, "worktrees")
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type().IsRegular() {
			fi, e := d.Info()
			if e != nil {
				return e
			}
			s.Worktrees += fi.Size()
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return s, err
}

// Meter avoids scanning worktrees on each dashboard update.
func (b *Board) Meter() (map[string]int64, error) {
	used, err := b.used(b.db)
	if err != nil {
		return nil, err
	}
	avail, err := free(b.Dir)
	return map[string]int64{"live": used, "limit": b.Policy.DatabaseMB * MiB, "free": avail, "reserve": b.Policy.MinFreeMB * MiB}, err
}

// SQLite can recycle a WAL only once all readers release the old snapshot.
// Refuse new producers if an external reader pins the log. Existing workers
// must still be able to cancel and finish, so this is a high-water mark.
func (b *Board) checkWAL() error {
	file, err := os.Stat(filepath.Join(b.Dir, "bridge.db-wal"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	mark := min(16*MiB, max(4*MiB, b.Policy.DatabaseMB*MiB/8))
	if file.Size() < mark {
		return nil
	}
	var busy, frames, done int64
	if err = b.db.QueryRow("PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done); err != nil {
		return err
	}
	if busy != 0 || done < frames {
		return errors.New("WAL is pinned by an active reader; close old database readers and retry")
	}
	return nil
}
