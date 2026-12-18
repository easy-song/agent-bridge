package board

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Letter struct {
	Notify bool   `json:"notify,omitempty"`
	From   string `json:"from_agent"`
	Source string `json:"from_session,omitempty"`
	To     string `json:"to_agent"`
	Target string `json:"to_session,omitempty"`
	Body   string `json:"content"`
	Reply  int64  `json:"reply_to,omitempty"`
	Task   string `json:"task_id,omitempty"`
}
type Message struct {
	Seen bool `json:"seen,omitempty"`
	Letter
	ID      int64  `json:"message_id"`
	State   string `json:"state,omitempty"`
	Error   string `json:"error,omitempty"`
	Created int64  `json:"created"`
}

func (b *Board) Send(m Letter) (int64, error) {
	if !Person(m.From) || !validText(m.Source, 160) || !validText(m.Target, 160) || !validText(m.Body, 65536) || strings.TrimSpace(m.Body) == "" {
		return 0, errors.New("invalid sender, session or message (1..65536 bytes)")
	}
	var id int64
	err := b.write(func(tx *sql.Tx) error { return b.insertLetter(tx, m, &id) })
	return id, err
}
func (b *Board) insertLetter(tx *sql.Tx, m Letter, key *int64) error {
	var id int64
	defer func() { *key = id }()
	if m.Reply != 0 {
		var to, target string
		err := tx.QueryRow("SELECT sender,source,recipient,target,task FROM messages WHERE id=?", m.Reply).Scan(&m.To, &m.Target, &to, &target, &m.Task)
		if err != nil {
			return err
		}
		if to != m.From || target != "" && target != m.Source {
			return errors.New("only the recipient can reply")
		}
	} else if m.Target != "" {
		var agent string
		if err := tx.QueryRow("SELECT agent FROM sessions WHERE id=?", m.Target).Scan(&agent); err != nil {
			return errors.New("target session not registered")
		}
		if m.To != "" && agent != m.To {
			return errors.New("recipient mismatch")
		}
		m.To = agent
	}
	if !Person(m.To) {
		return errors.New("invalid recipient")
	}
	if m.Task != "" {
		var n int
		if err := tx.QueryRow("SELECT 1 FROM tasks WHERE id=?", m.Task).Scan(&n); err != nil {
			return errors.New("unknown task")
		}
	}
	r, err := tx.Exec("INSERT INTO messages(sender,source,recipient,target,body,task,reply,created) VALUES(?,?,?,?,?,?,?,?)", m.From, m.Source, m.To, m.Target, m.Body, m.Task, m.Reply, now())
	if err != nil {
		return err
	}
	if err = b.admit(tx); err != nil {
		return err
	}
	id, err = r.LastInsertId()
	if err == nil && m.Notify {
		// A plain routing label is not authority to start a conversation.
		err = changed(tx.Exec(`INSERT INTO mail_wakes(message,delivery,cwd,pid)
		 SELECT ?,'pending',s.cwd,w.pid FROM sessions s JOIN native_windows w ON w.id=s.id
		 WHERE s.agent=? AND s.id=?`, id, m.To, m.Target))
		if errors.Is(err, errStateChanged) {
			return errors.New("notify requires a target registered with session bind")
		}
	}
	return err
}

type Mailbox struct {
	ID      int64
	Agent   string `json:"agent"`
	Session string `json:"session_id,omitempty"`
	Peek    bool   `json:"peek,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

func (b *Board) Inbox(f Mailbox) ([]Message, error) {
	if !Person(f.Agent) {
		return nil, errors.New("unknown mailbox")
	}
	tx, err := b.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT m.id,m.sender,m.source,m.recipient,m.target,
 CASE WHEN m.body='' THEN t.output ELSE m.body END,m.task,m.reply,m.created,
 coalesce(t.state,''),coalesce(t.error,'')
 FROM messages m LEFT JOIN tasks t ON t.id=m.task WHERE m.recipient=? AND m.seen=0
 AND (m.target='' OR m.target=?) AND (?=0 OR m.id=?) ORDER BY m.id LIMIT ?`, f.Agent, f.Session, f.ID, f.ID, min(50, limit(f.Limit)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	size := 0
	for rows.Next() {
		var m Message
		if err = rows.Scan(&m.ID, &m.From, &m.Source, &m.To, &m.Target, &m.Body, &m.Task, &m.Reply, &m.Created, &m.State, &m.Error); err != nil {
			return nil, err
		}
		out = append(out, m)
		size += len(m.Body)
		if size >= 1<<20 {
			break
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if f.Peek || len(out) == 0 {
		return out, nil
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	for _, m := range out {
		if _, err = tx.Exec("UPDATE mail_wakes SET delivery='silent' WHERE message=? AND delivery IN ('pending','ready','retrying')", m.ID); err != nil {
			return nil, err
		}
		if _, err = tx.Exec("UPDATE messages SET seen=1 WHERE id=?", m.ID); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}
func (b *Board) WaitMail(ctx context.Context, f Mailbox) (ms []Message, err error) {
	err = b.Await(ctx, func() (bool, error) { ms, err = b.Inbox(f); return len(ms) > 0, err })
	return
}

type Session struct {
	Presence     string   `json:"presence,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Heartbeat    int64    `json:"heartbeat,omitempty"`
	Native       bool     `json:"native,omitempty"`
	Agent        string   `json:"agent"`
	ID           string   `json:"session_id"`
	Name         string   `json:"name"`
	Cwd          string   `json:"cwd"`
	Updated      int64    `json:"updated"`
}

func (b *Board) Register(s Session) (Session, error) {
	s.Native = false
	return b.register(s, 0)
}
func (b *Board) RegisterNative(s Session, pid int) (Session, error) {
	s.Native = true
	return b.register(s, pid)
}
func (b *Board) register(s Session, pid int) (Session, error) {
	if s.ID == "" {
		s.ID = ID("window-")
	}
	if !Person(s.Agent) || !validText(s.ID, 160) || !validText(s.Name, 160) {
		return s, errors.New("invalid session")
	}
	path, err := Directory(s.Cwd)
	if err != nil {
		return s, err
	}
	s.Cwd, s.Updated = path, now()
	err = b.write(func(tx *sql.Tx) error {
		if !s.Native {
			var bound bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM native_windows WHERE id=?)", s.ID).Scan(&bound); err != nil {
				return err
			}
			if bound {
				return errors.New("use session bind to update a native window")
			}
		}
		if err := changed(tx.Exec(`INSERT INTO sessions VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 name=excluded.name,cwd=excluded.cwd,updated=excluded.updated WHERE sessions.agent=excluded.agent`, s.ID, s.Agent, s.Name, s.Cwd, s.Updated)); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO pulses VALUES(?, 'online','[]',?,?)", s.ID, now(), pid); err != nil {
			return err
		}
		if s.Native {
			if _, err := tx.Exec("INSERT OR REPLACE INTO native_windows(id,pid) VALUES(?,?)", s.ID, pid); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM sessions WHERE id IN (SELECT id FROM sessions ORDER BY updated DESC,rowid DESC LIMIT -1 OFFSET 200)"); err != nil {
			return err
		}
		return b.admit(tx)
	})
	return s, err
}
func (b *Board) Sessions() ([]Session, error) {
	rows, err := b.db.Query("SELECT agent,id,name,cwd,updated,EXISTS(SELECT 1 FROM native_windows w WHERE w.id=sessions.id),coalesce(p.state,'unknown'),coalesce(p.skills,'[]'),coalesce(p.last,0),coalesce(p.owner,0) FROM sessions LEFT JOIN pulses p ON p.session=sessions.id ORDER BY updated DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var s Session
		var owner int
		var skills string
		if err = rows.Scan(&s.Agent, &s.ID, &s.Name, &s.Cwd, &s.Updated, &s.Native, &s.Presence, &skills, &s.Heartbeat, &owner); err != nil {
			return nil, err
		}
		if err = decodePulse(&s, owner, skills); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (b *Board) Unregister(agent, id string) error {
	return changed(b.db.Exec("DELETE FROM sessions WHERE agent=? AND id=?", agent, id))
}

func (b *Board) NativePath(agent, session string) (string, error) {
	var dir string
	if err := b.db.QueryRow("SELECT cwd FROM sessions JOIN native_windows USING(id) WHERE id=? AND agent=?", session, agent).Scan(&dir); err != nil {
		return "", errors.New("target not bound: use session bind in the target window")
	}
	return dir, nil
}
