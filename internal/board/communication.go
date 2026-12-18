package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"time"
)

func decodePulse(s *Session, pid int, skills string) error {
	if pid > 0 && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		s.Presence = "offline"
	} else if s.Heartbeat != 0 && now()-s.Heartbeat > 90000 {
		s.Presence = "stale"
	}
	return json.Unmarshal([]byte(skills), &s.Capabilities)
}
func (b *Board) Heartbeat(agent, id, state string, skills []string, pid int) error {
	if state == "" {
		state = "online"
	}
	switch state {
	case "online", "busy", "idle", "offline":
	default:
		return errors.New("expected online, busy, idle or offline")
	}
	if len(skills) > 32 {
		return errors.New("too many capabilities")
	}
	for _, v := range skills {
		if strings.TrimSpace(v) == "" || !validText(v, 64) {
			return errors.New("invalid capability")
		}
	}
	raw, _ := json.Marshal(skills)
	return b.commit(func(tx *sql.Tx) error {
		if e := changed(tx.Exec("UPDATE sessions SET updated=? WHERE id=? AND agent=?", now(), id, agent)); e != nil {
			return e
		}
		_, e := tx.Exec(`INSERT INTO pulses VALUES(?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET
   state=excluded.state,last=excluded.last,skills=CASE WHEN excluded.skills='null' THEN pulses.skills ELSE excluded.skills END,
   owner=CASE WHEN excluded.owner=0 THEN pulses.owner ELSE excluded.owner END`, id, state, string(raw), now(), pid)
		return e
	})
}
func (b *Board) PulseHost(ctx context.Context, pid int) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.db.Exec("UPDATE pulses SET last=? WHERE owner=? AND state!='offline'", now(), pid)
			b.db.Exec("UPDATE sessions SET updated=? WHERE id IN (SELECT session FROM pulses WHERE owner=? AND state!='offline')", now(), pid)
		}
	}
}

// Pagination never marks messages read. Both sides of a session are included.
func (b *Board) History(agent, session, task string, before int64, n int) ([]Message, error) {
	if !Person(agent) || before < 0 {
		return nil, errors.New("invalid history filter")
	}
	rows, err := b.db.Query(`SELECT m.id,m.sender,m.source,m.recipient,m.target,
 CASE WHEN m.body='' THEN coalesce(t.output,'') ELSE m.body END,m.task,m.reply,m.created,m.seen
 FROM messages m LEFT JOIN tasks t ON t.id=m.task WHERE
 ((m.sender=? AND (?='' OR m.source=?)) OR (m.recipient=? AND (?='' OR m.target=?)))
 AND (?='' OR m.task=?) AND (?=0 OR m.id<?) ORDER BY m.id DESC LIMIT ?`, agent, session, session, agent, session, session, task, task, before, before, limit(n))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Message{}
	total := 0
	for rows.Next() {
		var m Message
		if e := rows.Scan(&m.ID, &m.From, &m.Source, &m.To, &m.Target, &m.Body, &m.Task, &m.Reply, &m.Created, &m.Seen); e != nil {
			return nil, e
		}
		items = append(items, m)
		total += len(m.Body)
		if total >= 1<<20 {
			break
		}
	}
	return items, rows.Err()
}

// Match the original message ID even if a different inbox reader saw the reply.
func (b *Board) Answer(ctx context.Context, id int64, agent, source, task string) (Message, error) {
	var out Message
	var original string
	if err := b.db.QueryRow("SELECT task FROM messages WHERE id=? AND sender=? AND source=?", id, agent, source).Scan(&original); err != nil {
		return out, errors.New("unknown question for this sender")
	}
	if task != "" && task == original {
		err := b.commit(func(tx *sql.Tx) error {
			if e := ensureFlow(tx, task); e != nil {
				return e
			}
			return changed(tx.Exec("UPDATE flow SET waiting=? WHERE task=? AND waiting=0 AND EXISTS(SELECT 1 FROM tasks WHERE id=? AND state='running')", id, task, task))
		})
		if err != nil {
			return out, err
		}
		defer func() {
			b.db.Exec("UPDATE flow SET waiting=0 WHERE task=? AND waiting=?", task, id)
			b.Progress(task, "结束等待", "")
		}()
		b.Progress(task, "等待答复", "")
	}
	err := b.Await(ctx, func() (bool, error) {
		err := b.db.QueryRow("SELECT id,sender,source,recipient,target,body,task,reply,created FROM messages WHERE reply=? AND recipient=? AND target=? ORDER BY id LIMIT 1", id, agent, source).Scan(&out.ID, &out.From, &out.Source, &out.To, &out.Target, &out.Body, &out.Task, &out.Reply, &out.Created)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
	return out, err
}

type Attendance struct {
	Session  string `json:"session_id"`
	Question int64  `json:"message_id"`
	Answer   string `json:"answer,omitempty"`
	Status   string `json:"status"`
}
type Rollcall struct {
	ID      string       `json:"rollcall_id"`
	Members []Attendance `json:"members"`
}

func (b *Board) Rollcall(m Letter, ttl int) (Rollcall, error) {
	if ttl == 0 {
		ttl = 180
	}
	if !Person(m.From) || ttl < 1 || ttl > 86400 || !validText(m.Body, 4096) || !validText(m.Source, 160) {
		return Rollcall{}, errors.New("invalid rollcall")
	}
	targets, e := b.Sessions()
	if e != nil {
		return Rollcall{}, e
	}
	key := ID("roll-")
	if m.Body == "" {
		m.Body = "请用 reply_to 回复当前进度、阻塞、剩余额度和空闲情况。"
	}
	deadline := now() + int64(ttl)*1000
	e = b.write(func(tx *sql.Tx) error {
		count := 0
		for _, s := range targets {
			if (s.Agent == m.From && s.ID == m.Source) || !Agent(s.Agent) {
				continue
			}
			item := m
			item.To, item.Target, item.Notify = s.Agent, s.ID, m.Notify && s.Native && s.Presence != "offline" && s.Presence != "stale"
			var mid int64
			if e := b.insertLetter(tx, item, &mid); e != nil {
				return e
			}
			if _, e := tx.Exec("INSERT INTO polls VALUES(?,?,?,?)", key, s.ID, mid, deadline); e != nil {
				return e
			}
			count++
		}
		if count == 0 {
			return errors.New("no registered peers")
		}
		return nil
	})
	if e != nil {
		return Rollcall{}, e
	}
	return b.Attendance(key)
}
func (b *Board) Attendance(id string) (Rollcall, error) {
	r := Rollcall{ID: id}
	rows, e := b.db.Query(`SELECT session,message,deadline,coalesce((SELECT substr(body,1,2048) FROM messages WHERE reply=message ORDER BY id DESC LIMIT 1),'') FROM polls WHERE id=? ORDER BY session`, id)
	if e != nil {
		return r, e
	}
	defer rows.Close()
	for rows.Next() {
		a := Attendance{Status: "pending"}
		var d int64
		if e = rows.Scan(&a.Session, &a.Question, &d, &a.Answer); e != nil {
			return r, e
		}
		if a.Answer != "" {
			a.Status = "replied"
		} else if now() >= d {
			a.Status = "timeout"
		}
		r.Members = append(r.Members, a)
	}
	if len(r.Members) == 0 {
		return r, errors.New("unknown or expired rollcall")
	}
	return r, rows.Err()
}

func (b *Board) Waiting(id string) bool {
	var yes bool
	return b.db.QueryRow("SELECT waiting<>0 FROM flow WHERE task=?", id).Scan(&yes) == nil && yes
}
