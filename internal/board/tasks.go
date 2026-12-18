package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var Agents = []string{"codex", "agy", "claude"}

func Agent(s string) bool  { return slices.Contains(Agents, s) }
func Person(s string) bool { return s == "user" || Agent(s) }
func Directory(path string) (string, error) {
	if path == "" {
		path = "."
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("not a directory: %s", path)
	}
	return path, nil
}

type Spec struct {
	Retest        bool     `json:"retest,omitempty"`
	Notify        bool     `json:"notify,omitempty"`
	Ephemeral     bool     `json:"ephemeral,omitempty"`
	CheckoutBytes int64    `json:"-"`
	Agent         string   `json:"agent"`
	Prompt        string   `json:"prompt"`
	Cwd           string   `json:"cwd"`
	From          string   `json:"from_agent"`
	Source        string   `json:"from_session,omitempty"`
	Title         string   `json:"title,omitempty"`
	Model         string   `json:"model,omitempty"`
	Write         bool     `json:"write,omitempty"`
	Timeout       int      `json:"timeout,omitempty"`
	Retries       int      `json:"retries,omitempty"`
	Priority      int      `json:"priority,omitempty"`
	Hold          bool     `json:"hold,omitempty"`
	Depends       []string `json:"depends_on,omitempty"`
	Fallback      []string `json:"fallback,omitempty"`
	Previous      string   `json:"previous_task,omitempty"`
	Worktree      string   `json:"worktree_base,omitempty"`
	Verify        []string `json:"verify,omitempty"`
}

func validText(s string, max int) bool { return len(s) <= max && !strings.ContainsRune(s, 0) }
func (s *Spec) normalize() error {
	if s.From == "" {
		s.From = "user"
	}
	if !Agent(s.Agent) || !Person(s.From) {
		return errors.New("agent must be codex, agy or claude; sender may also be user")
	}
	if strings.TrimSpace(s.Prompt) == "" || !validText(s.Prompt, 256<<10) {
		return errors.New("prompt must be 1–262144 bytes")
	}
	if !validText(s.Title, 512) || !validText(s.Source, 160) || !validText(s.Model, 160) || strings.HasPrefix(s.Model, "-") {
		return errors.New("invalid title, session or model")
	}
	if s.Title == "" {
		s.Title = strings.Join(strings.Fields(s.Prompt), " ")
		if x := []rune(s.Title); len(x) > 48 {
			s.Title = string(x[:48]) + "…"
		}
	}
	if s.Timeout == 0 {
		s.Timeout = 1800
	}
	if s.Timeout < 1 || s.Timeout > 86400 || s.Retries < 0 || s.Retries > 5 || s.Priority < -100 || s.Priority > 100 || len(s.Depends) > 32 {
		return errors.New("timeout 1..86400, retries 0..5, priority -100..100, at most 32 dependencies")
	}
	if s.Worktree != "" && (s.Previous != "" || !validText(s.Worktree, 256) || strings.HasPrefix(s.Worktree, "-")) {
		return errors.New("worktree requires a new task and a valid Git revision")
	}
	seen := map[string]bool{s.Agent: true}
	for _, a := range s.Fallback {
		if !Agent(a) || seen[a] {
			return errors.New("invalid or duplicate fallback")
		}
		seen[a] = true
	}
	if s.Retest && s.Write {
		return errors.New("retest is read-only")
	}
	if s.Ephemeral && (seen["agy"] || s.Previous != "") {
		return errors.New("ephemeral is supported only for new Codex and Claude tasks")
	}
	if len(s.Verify) > 0 && (s.Verify[0] == "" || !s.Write) {
		return errors.New("verify requires write mode and a command")
	}
	var err error
	s.Cwd, err = Directory(s.Cwd)
	return err
}

type Summary struct {
	ID       string `json:"task_id"`
	Group    string `json:"group_id,omitempty"`
	From     string `json:"from_agent"`
	Agent    string `json:"agent"`
	Title    string `json:"title,omitempty"`
	Write    bool   `json:"write"`
	Priority int    `json:"priority"`
	State    string `json:"state"`
	Attempt  int    `json:"attempt"`
	Created  int64  `json:"created"`
	Updated  int64  `json:"updated"`
}

func (t Summary) Terminal() bool {
	switch t.State {
	case "held", "queued", "running", "canceling":
		return false
	}
	return true
}

type Task struct {
	Verdict  string `json:"verdict,omitempty"`
	Delivery string `json:"delivery,omitempty"`
	Summary
	Cwd     string `json:"cwd"`
	Spec    Spec   `json:"spec"`
	Session string `json:"session_id,omitempty"`
	Result  string `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
}

const columns = "id,group_id,creator,agent,title,writable,priority,state,attempt,created,updated"

func (t *Summary) targets() []any {
	return []any{&t.ID, &t.Group, &t.From, &t.Agent, &t.Title, &t.Write, &t.Priority, &t.State, &t.Attempt, &t.Created, &t.Updated}
}

type queryer interface{ QueryRow(string, ...any) *sql.Row }

func get(db queryer, id string) (Task, error) {
	var t Task
	var raw string
	err := db.QueryRow("SELECT "+columns+",cwd,spec,remote,output,error,delivery FROM tasks WHERE id=?", id).Scan(append(t.targets(), &t.Cwd, &raw, &t.Session, &t.Result, &t.Error, &t.Delivery)...)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("unknown task %q", id)
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &t.Spec)
		t.Verdict = verdict(t)
	}
	return t, err
}
func (b *Board) Get(id string) (Task, error) { return get(b.db, id) }
func (b *Board) Wait(ctx context.Context, id string) (t Task, err error) {
	err = b.Await(ctx, func() (bool, error) {
		var state Summary
		err := b.db.QueryRow("SELECT state FROM tasks WHERE id=?", id).Scan(&state.State)
		if err != nil {
			return false, err
		}
		if !state.Terminal() {
			return false, nil
		}
		t, err = b.Get(id)
		return true, err
	})
	return
}

func (b *Board) Submit(specs []Spec) ([]Summary, error) {
	if len(specs) < 1 || len(specs) > MaxParallel {
		return nil, fmt.Errorf("expected 1..%d tasks per submission", MaxParallel)
	}
	var group string
	if len(specs) > 1 {
		group = ID("group-")
	}
	var locked bool
	for i := range specs {
		if err := specs[i].normalize(); err != nil {
			return nil, err
		}
		if b.inWorktrees(specs[i].Cwd) && !locked {
			lock, err := b.treeLock(false)
			if err != nil {
				return nil, err
			}
			defer lock.Close()
			locked = true
			if _, err = os.Stat(specs[i].Cwd); err != nil {
				return nil, err
			}
		}
	}
	out := make([]Summary, 0, len(specs))
	err := b.write(func(tx *sql.Tx) error {
		for _, s := range specs {
			row, err := b.insert(tx, s, group)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
		return b.admit(tx)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (b *Board) insert(tx *sql.Tx, s Spec, group string) (Summary, error) {
	var session string
	if s.Previous != "" {
		old, err := get(tx, s.Previous)
		if err != nil {
			return Summary{}, err
		}
		if !old.Terminal() || old.Session == "" || s.Agent != old.Agent || s.Cwd != old.Cwd || s.From != old.From || s.Source != old.Spec.Source {
			return Summary{}, errors.New("continuation requires a finished task with a session, same agent, sender, source session and working directory")
		}
		session = old.Session
	}
	ts := now()
	t := Summary{ID: ID("task-"), Group: group, From: s.From, Agent: s.Agent, Title: s.Title, Write: s.Write, Priority: s.Priority, State: "queued", Created: ts, Updated: ts}
	if s.Hold {
		t.State = "held"
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return t, err
	}
	cwd := s.Cwd
	if s.Worktree != "" {
		if err = b.reserveTree(tx, s.CheckoutBytes); err != nil {
			return t, err
		}
		cwd = filepath.Join(b.Dir, "worktrees", t.ID)
	}
	_, err = tx.Exec("INSERT INTO tasks(id,group_id,creator,source,agent,title,cwd,writable,priority,spec,state,remote,created,updated,managed,reserved) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		t.ID, group, s.From, s.Source, s.Agent, s.Title, cwd, s.Write, s.Priority, string(raw), t.State, session, ts, ts, s.Worktree != "", s.CheckoutBytes)
	if err != nil {
		return t, err
	}
	// Only existing tasks can be parents, so a cycle cannot be created.
	for _, id := range s.Depends {
		if _, err = tx.Exec("INSERT INTO deps VALUES(?,?)", t.ID, id); err != nil {
			return t, fmt.Errorf("invalid or duplicate dependency %q: %w", id, err)
		}
	}
	return t, nil
}

type Filter struct {
	Group string `json:"group_id,omitempty"`
	From  string `json:"from_agent,omitempty"`
	Agent string `json:"agent,omitempty"`
	State string `json:"state,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

func limit(n int) int {
	if n <= 0 {
		return 30
	}
	return min(n, 200)
}
func (b *Board) List(f Filter) ([]Summary, error) {
	q := "SELECT " + columns + " FROM tasks WHERE 1"
	var args []any
	for _, p := range [][2]string{{"group_id", f.Group}, {"creator", f.From}, {"agent", f.Agent}, {"state", f.State}} {
		if p[1] != "" {
			q += " AND " + p[0] + "=?"
			args = append(args, p[1])
		}
	}
	rows, err := b.db.Query(q+" ORDER BY created DESC,rowid DESC LIMIT ?", append(args, limit(f.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		var t Summary
		if err = rows.Scan(t.targets()...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
