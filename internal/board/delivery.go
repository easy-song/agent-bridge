package board

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"syscall"
)

// The task row is the outbox. Only actual terminal outcomes trigger callbacks,
// including interrupted work and jobs blocked before they started.
const pendingResult = "delivery='pending' AND state IN ('completed','interrupted','failed','canceled','blocked')"

func (b *Board) PendingResults() ([]string, error) {
	rows, err := b.db.Query("SELECT id FROM tasks WHERE " + pendingResult + " UNION ALL SELECT 'msg-'||message FROM mail_wakes WHERE delivery='pending'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// MoveDelivery gives the stop hook and background resume a single atomic winner.
func (b *Board) MoveDelivery(id, from, to string) error {
	return b.commit(func(tx *sql.Tx) error {
		if to == "ready" || to == "sending" {
			if _, err := tx.Exec(`INSERT INTO notice_workers(id,pid,attempts) VALUES(?,?,?)
		 ON CONFLICT(id) DO UPDATE SET pid=excluded.pid,attempts=attempts+excluded.attempts`, id, os.Getpid(), to == "sending"); err != nil {
				return err
			}
		}
		if n, ok := strings.CutPrefix(id, "msg-"); ok {
			if err := changed(tx.Exec("UPDATE mail_wakes SET delivery=? WHERE message=? AND delivery=?", to, n, from)); err != nil {
				return err
			}
			_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) SELECT 'notice',recipient,?,?,? FROM messages WHERE id=?", id, to, now(), n)
			return err
		}
		if err := changed(tx.Exec("UPDATE tasks SET delivery=? WHERE id=? AND delivery=?", to, id, from)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) SELECT 'notice',creator,id,?,? FROM tasks WHERE id=?", to, now(), id)
		return err
	})
}

// An interactive session only waits for tasks explicitly addressed to it.
// A hook does not mark ordinary inbox messages as read.
func (b *Board) HookResult(ctx context.Context, agent, source string) (Task, error) {
	var result Task
	err := b.Await(ctx, func() (bool, error) {
		var id, state string
		err := b.db.QueryRow(`SELECT id,delivery FROM (SELECT id,delivery,updated FROM tasks WHERE creator=? AND source=? AND delivery IN ('pending','ready','retrying')
     AND state NOT IN ('held','canceled','canceling') UNION ALL SELECT 'msg-'||message,delivery,created FROM mail_wakes JOIN messages ON messages.id=message
     WHERE recipient=? AND target=? AND delivery IN ('pending','ready','retrying'))
     ORDER BY delivery!='pending' DESC,updated LIMIT 1`, agent, source, agent, source).Scan(&id, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil || state == "pending" {
			return false, err
		}
		task, err := b.Notification(id)
		if err != nil {
			return false, err
		}
		if err = b.MoveDelivery(id, state, "hook"); errors.Is(err, errStateChanged) {
			// Another hook or the background resume has claimed this notice.
			return true, nil
		} else if err != nil {
			return false, err
		}
		result = task
		return true, nil
	})
	return result, err
}

// Mail and task callbacks share exactly the same claim, hook and retry path.
// No message text is read into a callback prompt.
func (b *Board) Notification(id string) (Task, error) {
	n, ok := strings.CutPrefix(id, "msg-")
	if !ok {
		return b.Get(id)
	}
	t := Task{Summary: Summary{ID: id, State: "completed"}, Spec: Spec{Notify: true, OwnerLaunch: "read"}}
	err := b.db.QueryRow(`SELECT recipient,target,sender,w.cwd,w.pid,w.delivery FROM mail_wakes w
	JOIN messages m ON m.id=w.message WHERE w.message=?`, n).Scan(&t.From, &t.Spec.Source, &t.Agent, &t.Spec.CallbackDir, &t.Spec.OriginPID, &t.Delivery)
	return t, err
}
func (b *Board) MessageDelivery(id int64) (string, error) {
	var state string
	err := b.db.QueryRow("SELECT delivery FROM mail_wakes WHERE message=?", id).Scan(&state)
	return state, err
}

const MaxDeliveries = 3

func (b *Board) DeliveryAttempts(id string) (int, error) {
	var n int
	err := b.db.QueryRow("SELECT attempts FROM notice_workers WHERE id=?", id).Scan(&n)
	return n, err
}

// The scheduler may release its lock while a callback is still in flight.
// Only reclaim attempts from a dead sender. A crash during the actual send
// leaves an uncertain acknowledgement and must not cause a duplicate turn.
func (b *Board) RecoverNotices() error {
	rows, err := b.db.Query("SELECT id,pid FROM notice_workers WHERE pid>0")
	if err != nil {
		return err
	}
	defer rows.Close()
	var dead []string
	for rows.Next() {
		var id string
		var pid int
		if err = rows.Scan(&id, &pid); err != nil {
			return err
		}
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			dead = append(dead, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range dead {
		t, e := b.Notification(id)
		if e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			return e
		}
		next := "pending"
		switch t.Delivery {
		case "sending":
			next = "unconfirmed"
		case "ready":
			if t.Spec.OriginPID > 0 && syscall.Kill(t.Spec.OriginPID, 0) == nil {
				continue
			}
		case "retrying":
		default:
			continue
		}
		if e = b.MoveDelivery(id, t.Delivery, next); e != nil && !errors.Is(e, errStateChanged) {
			return e
		}
	}
	return nil
}
