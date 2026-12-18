package board

import (
	"database/sql"
	"errors"
	"strings"
)

const collaborationSchema = `
CREATE TABLE IF NOT EXISTS notice_workers(
 id TEXT PRIMARY KEY, pid INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS purge_notice_task AFTER DELETE ON tasks BEGIN
 DELETE FROM notice_workers WHERE id=old.id;
END;
CREATE TRIGGER IF NOT EXISTS purge_notice_message AFTER DELETE ON messages BEGIN
 DELETE FROM notice_workers WHERE id='msg-'||old.id;
END;
CREATE TABLE IF NOT EXISTS task_progress(
 task TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 stage TEXT NOT NULL, note TEXT NOT NULL, stamp INTEGER NOT NULL, stalled INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS native_windows(
 id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE, pid INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mail_wakes(
 message INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
 delivery TEXT NOT NULL, cwd TEXT NOT NULL, pid INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS close_notice_task AFTER UPDATE OF delivery ON tasks
 WHEN new.delivery NOT IN ('pending','ready','retrying','sending') BEGIN
 DELETE FROM notice_workers WHERE id=new.id;
END;
CREATE TRIGGER IF NOT EXISTS close_notice_message AFTER UPDATE OF delivery ON mail_wakes
 WHEN new.delivery NOT IN ('pending','ready','retrying','sending') BEGIN
 DELETE FROM notice_workers WHERE id='msg-'||new.message;
END;
CREATE TRIGGER IF NOT EXISTS close_native_window AFTER DELETE ON native_windows BEGIN
 UPDATE mail_wakes SET delivery='silent' WHERE delivery IN ('pending','ready','retrying')
 AND message IN (SELECT id FROM messages WHERE target=old.id);
END;
CREATE INDEX IF NOT EXISTS mail_delivery ON mail_wakes(delivery);
`

type Progress struct {
	Stage   string `json:"stage"`
	Note    string `json:"note,omitempty"`
	Stamp   int64  `json:"updated"`
	Stalled bool   `json:"stalled"`
}

func progress(db queryer, id string) (*Progress, error) {
	var p Progress
	err := db.QueryRow("SELECT stage,note,stamp,stalled FROM task_progress WHERE task=?", id).Scan(&p.Stage, &p.Note, &p.Stamp, &p.Stalled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

func (b *Board) Progress(id, stage, note string) error {
	if !validText(note, 2048) || !validText(stage, 128) || strings.TrimSpace(stage) == "" {
		return errors.New("invalid progress text")
	}
	return b.commit(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`INSERT INTO task_progress(task,stage,note,stamp)
    SELECT id,?,?,? FROM tasks WHERE id=? AND state='running'
    ON CONFLICT(task) DO UPDATE SET stage=excluded.stage,stamp=excluded.stamp,stalled=0,
    note=CASE WHEN excluded.note='' THEN task_progress.note ELSE excluded.note END`, stage, note, now(), id)); err != nil {
			return err
		}
		return progressEvent(tx, id, "updated")
	})
}
func progressEvent(tx *sql.Tx, id, detail string) error {
	_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) SELECT 'progress',agent,id,?,? FROM tasks WHERE id=?", detail, now(), id)
	return err
}
func (b *Board) Activity(id string) (*Progress, error) { return progress(b.db, id) }
func (b *Board) MarkStalled(id string, stamp int64) error {
	return b.commit(func(tx *sql.Tx) error {
		if err := changed(tx.Exec(`UPDATE task_progress SET stalled=1 WHERE task=? AND stamp=? AND stalled=0 AND EXISTS(SELECT 1 FROM tasks WHERE id=? AND state='running')`, id, stamp, id)); err != nil {
			return err
		}
		return progressEvent(tx, id, "stalled")
	})
}
