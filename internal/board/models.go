package board

import (
	"database/sql"
	"errors"
	"strings"
)

type Selection struct {
	Profile string `json:"profile,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}
type ModelChange struct {
	Selection
	Agent   string `json:"agent"`
	Reason  string `json:"reason"`
	Created int64  `json:"created"`
}
type Runtime struct {
	Elapsed  int64 `json:"elapsed_ms"`
	Retries  int   `json:"retries"`
	Input    int64 `json:"input_tokens"`
	Output   int64 `json:"output_tokens"`
	Reported int   `json:"reported_turns"`
}

func (s Spec) selection() Selection { return Selection{s.Profile, s.Model, s.Effort} }
func recordModel(tx *sql.Tx, id string, s Spec, reason string) error {
	_, err := tx.Exec("INSERT INTO model_changes(task,agent,profile,model,effort,reason,created) VALUES(?,?,?,?,?,?,?)", id, s.Agent, s.Profile, s.Model, s.Effort, reason, now())
	return err
}
func (b *Board) modelDetails(t *Task) error {
	var rt Runtime
	err := b.db.QueryRow("SELECT input,output,reported,elapsed,retries FROM task_runtime WHERE task=?", t.ID).Scan(&rt.Input, &rt.Output, &rt.Reported, &rt.Elapsed, &rt.Retries)
	if err == nil {
		t.Runtime = &rt
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := b.db.Query("SELECT agent,profile,model,effort,reason,created FROM model_changes WHERE task=? ORDER BY seq", t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m ModelChange
		if e := rows.Scan(&m.Agent, &m.Profile, &m.Model, &m.Effort, &m.Reason, &m.Created); e != nil {
			return e
		}
		m.Profile = profileName(m.Profile)
		t.Changes = append(t.Changes, m)
	}
	return rows.Err()
}
func (b *Board) TrackTurn(id string, ms, input, output int64, reported bool) error {
	_, err := b.db.Exec(`INSERT INTO task_runtime(task,elapsed,input,output,reported) VALUES(?,?,?,?,?)
 ON CONFLICT(task) DO UPDATE SET elapsed=elapsed+excluded.elapsed,input=input+excluded.input,output=output+excluded.output,reported=reported+excluded.reported`, id, ms, input, output, reported)
	return err
}

// Resolve against the current agent's own catalog in the control transaction.
// Keep write access and all previously approved fallback modes unchanged.
func chooseProfile(tx *sql.Tx, s *Spec, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("profile required")
	}
	settings, e := loadSettings(tx, s.Agent)
	if e != nil {
		return e
	}
	choice, e := settings.Resolve(name)
	if e != nil {
		return e
	}
	s.Profile, s.Model, s.Effort = choice.DefaultProfile, choice.Model, choice.Effort
	for a, alt := range s.Alternates {
		cfg, e := loadSettings(tx, a)
		if e != nil {
			return e
		}
		v, e := cfg.FallbackProfile(s.Profile)
		if e != nil {
			return e
		}
		alt.DefaultProfile, alt.Model, alt.Effort = v.DefaultProfile, v.Model, v.Effort
		s.Alternates[a] = alt
	}
	return nil
}
func (s Settings) FallbackProfile(name string) (Settings, error) {
	name = profileName(name)
	if _, ok := s.Profiles[name]; !ok {
		name = s.DefaultProfile
	}
	return s.Resolve(name)
}

// Some clients filter the bridge environment before launching their shell
// or MCP server. Bind only a live child process or an exact native session.
// Never guess from the checkout, agent name or most recent job.
func (b *Board) BindProcess(task string, pid int) error {
	if pid <= 1 {
		return errors.New("invalid agent process")
	}
	return changed(b.db.Exec("INSERT OR REPLACE INTO execution_hosts SELECT id,? FROM tasks WHERE id=? AND state='running'", pid, task))
}
func (b *Board) UnbindProcess(task string, pid int) {
	_, _ = b.db.Exec("DELETE FROM execution_hosts WHERE task=? AND pid=?", task, pid)
}
func (b *Board) RunningTask(agent, session string, pid int) string {
	if !Agent(agent) || (session == "" && pid <= 1) {
		return ""
	}
	var id string
	err := b.db.QueryRow(`SELECT min(id) FROM tasks WHERE agent=? AND state='running' AND
 ((?<>'' AND remote=?) OR (? > 1 AND id=(SELECT task FROM execution_hosts WHERE pid=?)))
 HAVING count(*)=1`, agent, session, session, pid, pid).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}
