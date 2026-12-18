package board

import (
	"database/sql"
	"regexp"
	"strings"
)

// A retest is independent of transport success. Never convert a missing or
// contradictory verdict into a pass.
var verdictLine = regexp.MustCompile(`(?im)^\s*VERDICT:[ \t]*(PASS|FAIL|BLOCKED)[ \t\r]*$`)

func verdict(t Task) string {
	if !t.Spec.Retest {
		return ""
	}
	if !t.Terminal() {
		return "PENDING"
	}
	if t.State != "completed" {
		return "BLOCKED"
	}
	matches := verdictLine.FindAllStringSubmatch(t.Result, 2)
	if len(matches) != 1 {
		return "BLOCKED"
	}
	return strings.ToUpper(matches[0][1])
}
func (b *Board) Delivery(id, status string) error {
	return b.commit(func(tx *sql.Tx) error {
		if err := changed(tx.Exec("UPDATE tasks SET delivery=? WHERE id=?", status, id)); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO events(kind,agent,ref,detail,created) VALUES('notice','codex',?,?,?)", id, status, now())
		return err
	})
}

func (b *Board) BeginDelivery(id string) bool {
	return changed(b.db.Exec("UPDATE tasks SET delivery='sending' WHERE id=? AND delivery='' AND state IN ('completed','failed','interrupted','canceled')", id)) == nil
}
