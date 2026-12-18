package board

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const workflowSchema = `
CREATE TABLE IF NOT EXISTS flow(
 task TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 control TEXT NOT NULL DEFAULT '', recoveries INTEGER NOT NULL DEFAULT 0,
 checkpoint TEXT NOT NULL DEFAULT '', checkpoint_error TEXT NOT NULL DEFAULT '',
 remaining INTEGER NOT NULL DEFAULT -1, waiting INTEGER NOT NULL DEFAULT 0,
 turns INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS gates(
 task TEXT REFERENCES tasks(id) ON DELETE CASCADE,
 parent TEXT REFERENCES tasks(id) ON DELETE CASCADE,
 status TEXT NOT NULL, PRIMARY KEY(task,parent)
);
CREATE INDEX IF NOT EXISTS gated_parent ON gates(parent);
CREATE TABLE IF NOT EXISTS pulses(
 session TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
 state TEXT NOT NULL, skills TEXT NOT NULL, last INTEGER NOT NULL, owner INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS polls(
 id TEXT, session TEXT REFERENCES sessions(id) ON DELETE CASCADE,
 message INTEGER REFERENCES messages(id) ON DELETE CASCADE, deadline INTEGER,
 PRIMARY KEY(id,session)
);
CREATE INDEX IF NOT EXISTS reply_by_id ON messages(reply);
CREATE TABLE IF NOT EXISTS external_events(
 task TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
 delivery TEXT NOT NULL DEFAULT 'pending',owner INTEGER NOT NULL DEFAULT 0
);
CREATE TRIGGER IF NOT EXISTS external_terminal AFTER UPDATE OF state ON tasks
 WHEN new.state IN ('completed','failed','interrupted','blocked','canceled')
 AND json_extract(new.spec,'$.external_notify')=1 BEGIN
 INSERT OR IGNORE INTO external_events(task) VALUES(new.id);
END;
`

type Flow struct {
	Control         string `json:"control,omitempty"`
	Recoveries      int    `json:"recoveries,omitempty"`
	Checkpoint      string `json:"checkpoint_id,omitempty"`
	CheckpointError string `json:"checkpoint_error,omitempty"`
	Remaining       int    `json:"remaining_percent"`
	Waiting         int64  `json:"waiting_for_reply,omitempty"`
	Turns           int    `json:"turns,omitempty"`
	External        string `json:"external_delivery,omitempty"`
	Gate            string `json:"gate,omitempty"`
}

func readFlow(db queryer, id string) (*Flow, error) {
	f := Flow{Remaining: -1}
	err := db.QueryRow(`SELECT control,recoveries,checkpoint,checkpoint_error,remaining,waiting,turns FROM flow WHERE task=?`, id).Scan(&f.Control, &f.Recoveries, &f.Checkpoint, &f.CheckpointError, &f.Remaining, &f.Waiting, &f.Turns)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var gate, ext string
	if e := db.QueryRow(`SELECT coalesce((SELECT delivery FROM external_events WHERE task=?),''),coalesce((SELECT status FROM gates WHERE task=? ORDER BY CASE status WHEN 'reject' THEN 0 WHEN 'waiting' THEN 1 ELSE 2 END LIMIT 1),'')`, id, id).Scan(&ext, &gate); e != nil {
		return nil, e
	}
	if err != nil && ext == "" && gate == "" {
		return nil, nil
	}
	f.Gate, f.External = gate, ext
	return &f, nil
}
func ensureFlow(tx *sql.Tx, id string) error {
	_, err := tx.Exec("INSERT OR IGNORE INTO flow(task) VALUES(?)", id)
	return err
}
func gateStatus(t Task) string {
	if !t.Terminal() {
		return "waiting"
	}
	if t.Verdict == "PASS" {
		return "passed"
	}
	if t.CheckState() == "needs_fix" {
		return "waiting"
	}
	return "reject"
}
func addGate(tx *sql.Tx, id, parent string) (string, error) {
	for {
		t, err := get(tx, parent)
		if err != nil {
			return "", err
		}
		if !t.Spec.IsCheck() {
			return "", errors.New("require_pass needs review or retest dependencies")
		}
		if t.NextTask != "" {
			parent = t.NextTask
			continue
		}
		_, err = tx.Exec("INSERT INTO gates VALUES(?,?,?)", id, parent, gateStatus(t))
		return parent, err
	}
}
func followCheck(tx *sql.Tx, old, next string) error {
	if _, e := tx.Exec("UPDATE deps SET parent=? WHERE parent=? AND task IN (SELECT task FROM gates WHERE parent=? AND status='waiting')", next, old, old); e != nil {
		return e
	}
	_, e := tx.Exec("UPDATE gates SET parent=? WHERE parent=? AND status='waiting'", next, old)
	return e
}
func saveSpec(tx *sql.Tx, id string, s Spec) error {
	raw, e := json.Marshal(s)
	if e != nil {
		return e
	}
	return changed(tx.Exec("UPDATE tasks SET spec=?,updated=? WHERE id=?", string(raw), now(), id))
}

// Control requests are committed before interrupting an executor. Its slot
// and directory remain reserved until the child process has actually exited.
func (b *Board) Control(id, action, model string) error {
	return b.Change(id, action, model, "", "")
}
func (b *Board) Change(id, action, model, profile, reason string) error {
	if !validText(reason, 768) {
		return errors.New("invalid switch reason")
	}
	return b.commit(func(tx *sql.Tx) error {
		t, e := get(tx, id)
		if e != nil {
			return e
		}
		if t.Terminal() || t.State == "canceling" || t.Spec.Restore != "" {
			return errors.New("task cannot be controlled")
		}
		if e = ensureFlow(tx, id); e != nil {
			return e
		}
		pending := ""
		if t.Flow != nil {
			pending = t.Flow.Control
		}
		if pending != "" && pending != "paused" {
			return errors.New("control request pending")
		}
		next, control := t.State, pending
		switch action {
		case "pause":
			if t.State == "running" && t.Session == "" {
				return errors.New("wait for a persistent session before pausing")
			}
			if t.State == "held" {
				return errors.New("already held")
			}
			if t.State == "queued" {
				next, control = "held", "paused"
			} else {
				control = "pause"
			}
		case "continue":
			if pending != "paused" || t.State != "held" {
				return errors.New("expected a paused task")
			}
			next, control = "queued", ""
		case "switch_model", "switch_profile":
			if action == "switch_profile" {
				if model != "" {
					return errors.New("use profile alone when switching profiles")
				}
				if e = chooseProfile(tx, &t.Spec, profile); e != nil {
					return e
				}
				if reason == "" {
					reason = "切换配置"
				}
			} else {
				if strings.TrimSpace(model) == "" {
					return errors.New("model required")
				}
				if e = (Settings{Agent: t.Agent, Model: model}).Validate(); e != nil {
					return e
				}
				t.Spec.Model, t.Spec.Profile = model, ""
				if reason == "" {
					reason = "手动切换模型"
				}
			}
			if t.Selection == t.Spec.selection() {
				return nil
			}
			if t.State == "running" {
				if t.Session == "" {
					return errors.New("wait for the native session before switching models")
				}
				control = "switch"
			}
			if e = recordModel(tx, id, t.Spec, reason); e != nil {
				return e
			}
			if e = saveSpec(tx, id, t.Spec); e != nil {
				return e
			}
		default:
			return errors.New("unknown control")
		}
		if _, e = tx.Exec("UPDATE flow SET control=? WHERE task=?", control, id); e != nil {
			return e
		}
		if _, e = tx.Exec("UPDATE tasks SET state=?,updated=? WHERE id=?", next, now(), id); e != nil {
			return e
		}
		return progressEvent(tx, id, action)
	})
}
func stopControl(tx *sql.Tx, t Task) error {
	state, ctrl := "queued", ""
	if t.Flow.Control == "pause" {
		state, ctrl = "held", "paused"
	}
	if _, err := tx.Exec("UPDATE flow SET control=?,waiting=0 WHERE task=?", ctrl, t.ID); err != nil {
		return err
	}
	return changed(tx.Exec("UPDATE tasks SET state=?,error='',updated=? WHERE id=?", state, now(), t.ID))
}
func (b *Board) Quota(id string, remaining int) error {
	if remaining < 0 || remaining > 100 {
		return errors.New("remaining_percent must be 0..100")
	}
	return b.commit(func(tx *sql.Tx) error {
		t, e := get(tx, id)
		if e != nil {
			return e
		}
		if t.State != "running" {
			return errors.New("quota report requires a running task")
		}
		if e = ensureFlow(tx, id); e != nil {
			return e
		}
		low := t.Spec.QuotaThreshold > 0 && remaining <= t.Spec.QuotaThreshold
		signal := "quota"
		if low {
			signal = "quota_low"
		}
		if _, e = tx.Exec(`UPDATE flow SET remaining=?,control=CASE WHEN ? AND control='' THEN 'quota' ELSE control END WHERE task=?`, remaining, low && len(t.Spec.QuotaFallback) > 0, id); e != nil {
			return e
		}
		return progressEvent(tx, id, signal)
	})
}
func (b *Board) RecordSnapshot(id, key, problem string) error {
	return b.commit(func(tx *sql.Tx) error {
		if err := ensureFlow(tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE flow SET checkpoint=CASE WHEN ?='' THEN checkpoint ELSE ? END,checkpoint_error=? WHERE task=?", key, key, problem, id); err != nil {
			return err
		}
		return progressEvent(tx, id, "checkpoint")
	})
}
func (b *Board) NextTurn(id string) (int, error) {
	var n int
	err := b.commit(func(tx *sql.Tx) error {
		if e := ensureFlow(tx, id); e != nil {
			return e
		}
		return tx.QueryRow("UPDATE flow SET turns=turns+1 WHERE task=? RETURNING turns", id).Scan(&n)
	})
	return n, err
}
