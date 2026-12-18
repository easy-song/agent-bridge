package board

import (
	"database/sql"
	"errors"
	"os"
	"syscall"
)

type ExternalEvent struct {
	Task    string `json:"task_id"`
	Agent   string `json:"agent"`
	State   string `json:"state"`
	Verdict string `json:"verdict,omitempty"`
}

func (b *Board) ClaimExternal() (ExternalEvent, error) {
	var event ExternalEvent
	tx, e := b.db.Begin()
	if e != nil {
		return event, e
	}
	defer tx.Rollback()
	e = tx.QueryRow(`UPDATE external_events SET delivery='sending',owner=? WHERE task=(SELECT task FROM external_events WHERE delivery='pending' ORDER BY rowid LIMIT 1) RETURNING task`, os.Getpid()).Scan(&event.Task)
	if errors.Is(e, sql.ErrNoRows) {
		return event, nil
	}
	if e != nil {
		return event, e
	}
	task, e := get(tx, event.Task)
	if e != nil {
		return event, e
	}
	event.Agent, event.State, event.Verdict = task.Agent, task.State, task.Verdict
	return event, tx.Commit()
}
func (b *Board) EndExternal(id, status string) error {
	return b.commit(func(tx *sql.Tx) error {
		if err := changed(tx.Exec("UPDATE external_events SET delivery=? WHERE task=? AND delivery='sending'", status, id)); err != nil {
			return err
		}
		return progressEvent(tx, id, "external "+status)
	})
}
func (b *Board) RecoverExternal() error {
	rows, err := b.db.Query("SELECT task,owner FROM external_events WHERE delivery='sending'")
	if err != nil {
		return err
	}
	defer rows.Close()
	var uncertain []string
	for rows.Next() {
		var task string
		var owner int
		if err = rows.Scan(&task, &owner); err != nil {
			return err
		}
		if owner > 0 && errors.Is(syscall.Kill(owner, 0), syscall.ESRCH) {
			uncertain = append(uncertain, task)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range uncertain {
		if err = b.EndExternal(id, "unconfirmed"); err != nil && !errors.Is(err, errStateChanged) {
			return err
		}
	}
	return nil
}
