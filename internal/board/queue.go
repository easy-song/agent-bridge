package board

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// MaxParallel is shared by all senders and all three kinds of agent.
const MaxParallel = 20

type Slot struct {
	Agent    string `json:"agent"`
	Capacity int    `json:"capacity"`
	Running  int    `json:"running"`
	Queued   int    `json:"queued"`
}

func (b *Board) Pool() ([]Slot, error) {
	// Databases created by earlier builds can have limits above the current cap.
	rows, err := b.db.Query(`SELECT l.agent,min(l.capacity,?),
 (SELECT count(*) FROM tasks t WHERE state IN ('running','canceling') AND (l.agent='total' OR t.agent=l.agent)),
 (SELECT count(*) FROM tasks t WHERE state='queued' AND (l.agent='total' OR t.agent=l.agent))
 FROM limits l ORDER BY l.rowid`, MaxParallel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Slot{}
	for rows.Next() {
		var s Slot
		if err = rows.Scan(&s.Agent, &s.Capacity, &s.Running, &s.Queued); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (b *Board) Capacity(agent string, n int) error {
	if n < 1 || n > MaxParallel {
		return fmt.Errorf("capacity must be 1..%d", MaxParallel)
	}
	return b.write(func(tx *sql.Tx) error {
		if err := changed(tx.Exec("UPDATE limits SET capacity=? WHERE agent=?", n, agent)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) VALUES('pool',?,'',?,?)", agent, n, now())
		return err
	})
}

// Claim runs under BEGIN IMMEDIATE. A writer excludes other tasks in the same
// directory. Two continuations of the same remote thread must also serialize.
const nextTask = `SELECT q.id FROM tasks q
 JOIN limits l ON q.agent=l.agent
 WHERE q.state='queued' AND NOT EXISTS(SELECT 1 FROM gates g WHERE g.task=q.id AND g.status<>'passed')
 AND (SELECT count(*) FROM tasks WHERE state IN ('running','canceling')) < (SELECT min(capacity,?) FROM limits WHERE agent='total')
 AND (SELECT count(*) FROM tasks WHERE state IN ('running','canceling') AND agent=q.agent)<l.capacity
 AND NOT EXISTS(SELECT 1 FROM deps d JOIN tasks p ON p.id=d.parent WHERE d.task=q.id AND p.state<>'completed')
 AND NOT EXISTS(SELECT 1 FROM tasks r WHERE r.state IN ('running','canceling')
   AND ((q.cwd=r.cwd AND (q.writable OR r.writable)) OR (q.remote<>'' AND q.agent=r.agent AND q.remote=r.remote)))
 ORDER BY q.priority DESC,q.created,q.rowid LIMIT 1`

func (b *Board) Claim() (Task, error) {
	tx, err := b.db.Begin()
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	// If a prerequisite failed, cascade to descendants instead of leaving an unfinishable queue.
	blocked := false
	for {
		res, err := tx.Exec(`UPDATE tasks SET state='blocked',error='dependency did not complete',updated=?
   WHERE state='queued' AND EXISTS (SELECT 1 FROM deps d JOIN tasks p ON p.id=d.parent
   WHERE d.task=tasks.id AND (p.state IN ('failed','blocked','interrupted','canceled') OR EXISTS(SELECT 1 FROM gates g WHERE g.task=tasks.id AND g.status='reject')))`, now())
		if err != nil {
			return Task{}, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			break
		}
		blocked = true
	}
	var id string
	err = tx.QueryRow(nextTask, MaxParallel).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if !blocked {
			return Task{}, nil
		}
		err = tx.Commit()
		if err == nil {
			b.signal()
		}
		return Task{}, err
	}
	if err != nil {
		return Task{}, err
	}
	if err = changed(tx.Exec("UPDATE tasks SET state='running',attempt=attempt+1,updated=? WHERE id=? AND state='queued'", now(), id)); err != nil {
		return Task{}, err
	}
	t, err := get(tx, id)
	if err != nil {
		return t, err
	}
	err = tx.Commit()
	if err == nil {
		b.signal()
	}
	return t, err
}
func (b *Board) Approve(id string) error {
	return b.write(func(tx *sql.Tx) error {
		return changed(tx.Exec("UPDATE tasks SET state='queued',updated=? WHERE id=? AND state='held' AND NOT EXISTS(SELECT 1 FROM flow WHERE task=tasks.id AND control='paused')", now(), id))
	})
}
func (b *Board) Cancel(id string) error {
	return b.commit(func(tx *sql.Tx) error {
		return changed(tx.Exec(`UPDATE tasks SET state=CASE state WHEN 'running' THEN 'canceling' ELSE 'canceled' END,updated=? WHERE id=? AND state IN ('held','queued','running')`, now(), id))
	})
}
func (b *Board) Active(id string) (bool, error) {
	var state string
	err := b.db.QueryRow("SELECT CASE WHEN EXISTS(SELECT 1 FROM flow WHERE task=tasks.id AND control IN ('pause','switch','quota')) THEN 'stopping' ELSE state END FROM tasks WHERE id=?", id).Scan(&state)
	return state == "running", err
}
func (b *Board) Remember(id, session string) error {
	if session == "" || !validText(session, 256) || session[0] == '-' {
		return errors.New("invalid session id from agent")
	}
	return changed(b.db.Exec("UPDATE tasks SET remote=?,updated=? WHERE id=? AND state='running'", session, now(), id))
}
func (b *Board) Attempt(id, reason string) error {
	return b.commit(func(tx *sql.Tx) error {
		if err := changed(tx.Exec("UPDATE tasks SET attempt=attempt+1,error=?,updated=? WHERE id=? AND state='running'", reason, now(), id)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO task_runtime(task,retries) VALUES(?,1) ON CONFLICT(task) DO UPDATE SET retries=retries+1", id); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) SELECT 'task',agent,id,'retry',updated FROM tasks WHERE id=?", id)
		return err
	})
}

// Complete linearizes cancellation, fallback and the terminal inbox reply.
func (b *Board) Complete(id, result, problem string, interrupted bool) error {
	return b.Finish(id, result, problem, interrupted, false)
}
func (b *Board) Finish(id, result, problem string, interrupted, quota bool) error {
	return b.commit(func(tx *sql.Tx) error {
		t, err := get(tx, id)
		if err != nil {
			return err
		}
		if t.State == "running" && t.Flow != nil {
			switch t.Flow.Control {
			case "pause", "switch":
				return stopControl(tx, t)
			case "quota":
				interrupted, quota, problem = false, true, "额度已到预警阈值，请接续当前进度"
			}
		}
		if t.Flow != nil {
			if _, err = tx.Exec("UPDATE flow SET control='',waiting=0 WHERE task=?", id); err != nil {
				return err
			}
		}
		state := "completed"
		switch {
		case t.State == "canceling":
			state = "canceled"
			problem = ""
			result = ""
		case t.State != "running":
			return fmt.Errorf("cannot complete %s task", t.State)
		case interrupted:
			state = "interrupted"
		case problem != "" && (len(t.Spec.Fallback) > 0 || quota && len(t.Spec.QuotaFallback) > 0):
			s := t.Spec
			if quota && len(s.QuotaFallback) > 0 {
				s.Agent, s.QuotaFallback = s.QuotaFallback[0], s.QuotaFallback[1:]
			} else {
				s.Agent, s.Fallback = s.Fallback[0], s.Fallback[1:]
			}
			s.TargetSession = ""
			if _, err = tx.Exec("UPDATE flow SET remaining=-1 WHERE task=?", id); err != nil {
				return err
			}
			p, err := progress(tx, id)
			if err != nil {
				return err
			}
			if p != nil {
				problem += "\n上次进度（仅供核实） " + p.Stage + " " + p.Note
				if _, err = tx.Exec("DELETE FROM task_progress WHERE task=?", id); err != nil {
					return err
				}
			}
			if err = progressEvent(tx, id, "handoff to "+s.Agent); err != nil {
				return err
			}
			s.Model, s.Effort = "", ""
			if !s.AutoFix {
				s.Previous = ""
			}
			if alt, ok := s.Alternates[s.Agent]; ok {
				s.Profile, s.Model, s.Effort, s.Launch = profileName(alt.DefaultProfile), alt.Model, alt.Effort, alt.Mode
				if !t.Write {
					s.Launch = "read"
				}
				s.Write = s.Launch != "read"
				delete(s.Alternates, s.Agent)
			}
			if err = recordModel(tx, id, s, "接力执行"); err != nil {
				return err
			}
			raw, err := json.Marshal(s)
			if err != nil {
				return err
			}
			return changed(tx.Exec(`UPDATE tasks SET state='queued',agent=?,writable=?,launch_mode=?,remote='',spec=?,error=?,output=?,updated=? WHERE id=?`, s.Agent, s.Write, s.Launch, string(raw), problem, result, now(), id))
		case problem != "":
			state = "failed"
		}
		t.State, t.Result = state, result
		t.Verdict = verdict(t)
		if _, err = tx.Exec("UPDATE gates SET status=? WHERE parent=?", gateStatus(t), id); err != nil {
			return err
		}
		return changed(tx.Exec("UPDATE tasks SET state=?,output=?,error=?,updated=? WHERE id=?", state, result, problem, now(), id))
	})
}

// Only explicitly resumable sessions may restart after loss of worker ownership.
func (b *Board) Recover() error {
	return b.commit(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT id FROM tasks WHERE state='running'")
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if e := rows.Scan(&id); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, id)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		rows.Close()
		for _, id := range ids {
			t, e := get(tx, id)
			if e != nil {
				return e
			}
			if t.Flow != nil && (t.Flow.Control == "pause" || t.Flow.Control == "switch") {
				if e = stopControl(tx, t); e != nil {
					return e
				}
				continue
			}
			if !t.Spec.AutoResume || t.Session == "" || (t.Flow != nil && t.Flow.Recoveries >= 3) {
				continue
			}
			if e = ensureFlow(tx, id); e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE flow SET recoveries=recoveries+1,waiting=0,control='' WHERE task=?", id); e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE tasks SET state='queued',error='执行中断，先核对工作区和已完成操作，再从原会话继续',updated=? WHERE id=?", now(), id); e != nil {
				return e
			}
		}
		_, err = tx.Exec(`UPDATE tasks SET state=CASE state WHEN 'canceling' THEN 'canceled' ELSE 'interrupted' END,
    error='previous worker stopped; inspect the workspace before resuming',updated=? WHERE state IN ('running','canceling')`, now())
		return err
	})
}

func (b *Board) NeedsWorker() (bool, error) {
	var pending bool
	err := b.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM external_events WHERE delivery='pending') OR EXISTS(SELECT 1 FROM mail_wakes WHERE delivery='pending') OR EXISTS(SELECT 1 FROM tasks WHERE state IN ('running','canceling') OR (` + pendingResult + `))
 OR EXISTS(SELECT 1 FROM tasks q WHERE state='queued' AND NOT EXISTS(SELECT 1 FROM gates WHERE task=q.id AND status='waiting' AND NOT EXISTS(SELECT 1 FROM deps d JOIN tasks p ON p.id=d.parent WHERE d.task=q.id AND p.state IN ('failed','blocked','interrupted','canceled'))) AND NOT EXISTS(
 SELECT 1 FROM deps d JOIN tasks p ON p.id=d.parent WHERE d.task=q.id AND p.state IN ('held','queued')))`).Scan(&pending)
	return pending, err
}
