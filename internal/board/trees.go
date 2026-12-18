package board

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (b *Board) treeLock(exclusive bool) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(b.Dir, "trees.lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("worktree in use; retry shortly")
	}
	return f, nil
}

func (b *Board) reserveTree(tx *sql.Tx, size int64) error {
	var trees, bytes, pending int64
	if err := tx.QueryRow(`SELECT count(*),coalesce(sum(reserved),0),
 coalesce(sum(CASE WHEN state IN ('queued','running','held') THEN reserved ELSE 0 END),0) FROM tasks WHERE managed=1`).Scan(&trees, &bytes, &pending); err != nil {
		return err
	}
	if trees >= int64(b.Policy.Worktrees) || bytes+size > b.Policy.WorktreeMB*MiB {
		return errors.New("worktree count or estimated checkout budget reached; inspect storage and clean unused worktrees")
	}
	avail, err := free(b.Dir)
	if err != nil {
		return err
	}
	if avail-pending-size < b.Policy.MinFreeMB*MiB {
		return errors.New("checkout would consume the disk reserve")
	}
	return nil
}

func (b *Board) Cleanup(id string, remove func(Task) error) error {
	return b.InspectTree(id, true, remove)
}
func (b *Board) InspectTree(id string, apply bool, remove func(Task) error) error {
	lock, err := b.treeLock(true)
	if err != nil {
		return err
	}
	defer lock.Close()
	t, err := b.Get(id)
	if err != nil {
		return err
	}
	if !t.Terminal() || t.Spec.Worktree == "" || t.Cwd != filepath.Join(b.Dir, "worktrees", t.ID) {
		return errors.New("expected a finished worktree task")
	}
	var managed bool
	if err = b.db.QueryRow("SELECT managed FROM tasks WHERE id=?", id).Scan(&managed); err != nil {
		return err
	}
	if !managed {
		return errors.New("worktree already released")
	}
	var busy bool
	if err = b.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE state IN ('held','queued','running','canceling') AND (cwd=? OR instr(cwd,?)=1))`, t.Cwd, t.Cwd+"/").Scan(&busy); err != nil {
		return err
	}
	if busy {
		return errors.New("another task still uses this worktree")
	}
	if _, err = os.Lstat(t.Cwd); err == nil {
		path, err := filepath.EvalSymlinks(t.Cwd)
		if err != nil || path != t.Cwd {
			return errors.New("worktree path changed")
		}
		if err = remove(t); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if !apply {
		return nil
	}
	return changed(b.db.Exec("UPDATE tasks SET managed=0 WHERE id=? AND managed=1", id))
}

func (b *Board) inWorktrees(path string) bool {
	root := filepath.Join(b.Dir, "worktrees")
	return path == root || strings.HasPrefix(path, root+"/")
}
