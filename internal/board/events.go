package board

import (
	"database/sql"
	"errors"
)

type Event struct {
	Seq     int64  `json:"seq"`
	Kind    string `json:"kind"`
	Agent   string `json:"agent"`
	Ref     string `json:"ref"`
	Detail  string `json:"detail"`
	Created int64  `json:"created"`
}

func (b *Board) Latest() (int64, error) {
	var seq int64
	err := b.db.QueryRow("SELECT coalesce(max(seq),0) FROM events").Scan(&seq)
	return seq, err
}
func (b *Board) Events(after int64) ([]Event, error) {
	rows, err := b.db.Query("SELECT seq,kind,agent,ref,detail,created FROM events WHERE seq>? ORDER BY seq LIMIT 100", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err = rows.Scan(&e.Seq, &e.Kind, &e.Agent, &e.Ref, &e.Detail, &e.Created); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type Lease struct {
	Owner   string `json:"owner"`
	Term    int64  `json:"term"`
	Expires int64  `json:"expires"`
}

func lease(q queryer) (Lease, error) {
	var l Lease
	err := q.QueryRow("SELECT owner,term,expires FROM lease WHERE id=1").Scan(&l.Owner, &l.Term, &l.Expires)
	if l.Expires <= now() {
		l.Owner = ""
	}
	return l, err
}
func (b *Board) Coordinator() (Lease, error) { return lease(b.db) }

type CoordRequest struct {
	Action string `json:"action"`
	Agent  string `json:"agent"`
	To     string `json:"to_agent,omitempty"`
	Term   int64  `json:"expected_term"`
	TTL    int    `json:"ttl,omitempty"`
}

func (b *Board) Coordinate(c CoordRequest) (Lease, error) {
	if c.Action == "status" || c.Action == "" {
		return b.Coordinator()
	}
	if c.TTL == 0 {
		c.TTL = 180
	}
	if !Person(c.Agent) || c.TTL < 1 || c.TTL > 3600 {
		return Lease{}, errors.New("invalid owner or ttl")
	}
	var l Lease
	err := b.write(func(tx *sql.Tx) error {
		var err error
		l, err = lease(tx)
		if err != nil {
			return err
		}
		if c.Term != l.Term {
			return errors.New("stale term")
		}
		l.Expires = now() + int64(c.TTL)*1000
		switch {
		case c.Action == "claim" && l.Owner == "":
			l.Term++
			l.Owner = c.Agent
		case c.Action == "renew" && l.Owner == c.Agent:
		case c.Action == "handoff" && l.Owner == c.Agent && Person(c.To):
			l.Term++
			l.Owner = c.To
		case c.Action == "release" && l.Owner == c.Agent:
			l.Term++
			l.Owner = ""
			l.Expires = 0
		default:
			return errors.New("invalid operation or owner")
		}
		if _, err = tx.Exec("UPDATE lease SET owner=?,term=?,expires=? WHERE id=1", l.Owner, l.Term, l.Expires); err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) VALUES('coord',?,?,?,?)", c.Agent, l.Term, c.Action, now())
		return err
	})
	return l, err
}
