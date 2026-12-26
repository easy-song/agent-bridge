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
	Profile           string   `json:"profile,omitempty"`
	AutoResume        bool     `json:"auto_resume,omitempty"`
	RequirePass       bool     `json:"require_pass,omitempty"`
	CheckpointSeconds int      `json:"checkpoint_seconds,omitempty"`
	QuotaThreshold    int      `json:"quota_threshold,omitempty"`
	Takeover          bool     `json:"takeover,omitempty"`
	DoneMarker        string   `json:"done_marker,omitempty"`
	MaxTurns          int      `json:"max_turns,omitempty"`
	ExternalNotify    bool     `json:"external_notify,omitempty"`
	Capabilities      []string `json:"capabilities,omitempty"`
	GroupSize         int      `json:"group_size,omitempty"`
	IdleSeconds       int      `json:"idle_seconds,omitempty"`
	OnStall           string   `json:"on_stall,omitempty"`
	QuotaFallback     []string `json:"quota_fallback,omitempty"`
	TargetSession     string   `json:"target_session,omitempty"`
	Restore           string   `json:"restore_checkpoint,omitempty"`
	OwnerLaunch       string   `json:"owner_launch,omitempty"`
	OriginPID         int      `json:"origin_pid,omitempty"`
	Review            bool     `json:"review,omitempty"`
	AutoFix           bool     `json:"auto_fix,omitempty"`
	MaxRounds         int      `json:"max_rounds,omitempty"`
	Round             int      `json:"round,omitempty"`
	RootTask          string   `json:"root_task,omitempty"`
	Note              string   `json:"check_note,omitempty"`
	CallbackDir       string   `json:"callback_dir,omitempty"`
	Binding           string   `json:"-"`

	Retest        bool                `json:"retest,omitempty"`
	Notify        bool                `json:"notify,omitempty"`
	Ephemeral     bool                `json:"ephemeral,omitempty"`
	CheckoutBytes int64               `json:"-"`
	Agent         string              `json:"agent"`
	Prompt        string              `json:"prompt"`
	Cwd           string              `json:"cwd"`
	From          string              `json:"from_agent"`
	Source        string              `json:"from_session,omitempty"`
	Title         string              `json:"title,omitempty"`
	Model         string              `json:"model,omitempty"`
	Effort        string              `json:"effort,omitempty"`
	ReadOnly      bool                `json:"-"`
	Launch        string              `json:"launch_mode,omitempty"`
	Alternates    map[string]Settings `json:"fallback_settings,omitempty"`
	Write         bool                `json:"write,omitempty"`
	Timeout       int                 `json:"timeout,omitempty"`
	Retries       int                 `json:"retries,omitempty"`
	Priority      int                 `json:"priority,omitempty"`
	Hold          bool                `json:"hold,omitempty"`
	Depends       []string            `json:"depends_on,omitempty"`
	Fallback      []string            `json:"fallback,omitempty"`
	Previous      string              `json:"previous_task,omitempty"`
	Worktree      string              `json:"worktree_base,omitempty"`
	Verify        []string            `json:"verify,omitempty"`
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
	if s.AutoResume && s.Ephemeral {
		return errors.New("auto_resume requires a persistent session")
	}
	if s.CheckpointSeconds < 0 || s.CheckpointSeconds > 86400 || s.CheckpointSeconds > 0 && !s.Write {
		return errors.New("checkpoint_seconds requires writable task and 1..86400 seconds")
	}
	if s.QuotaThreshold < 0 || s.QuotaThreshold > 100 {
		return errors.New("quota_threshold must be 0..100")
	}
	if s.RequirePass && len(s.Depends) == 0 {
		return errors.New("require_pass needs depends_on")
	}
	if s.DoneMarker != "" {
		if s.MaxTurns == 0 {
			s.MaxTurns = 3
		}
		if !validText(s.DoneMarker, 128) || strings.TrimSpace(s.DoneMarker) != s.DoneMarker || strings.ContainsAny(s.DoneMarker, "\r\n") || s.MaxTurns < 1 || s.MaxTurns > 100 || s.Ephemeral || s.IsCheck() {
			return errors.New("done_marker needs a persistent non-check task, a single line and 1..100 turns")
		}
	} else if s.MaxTurns != 0 {
		return errors.New("max_turns requires done_marker")
	}
	if s.IdleSeconds == 0 {
		s.IdleSeconds = 300
	}
	if s.IdleSeconds < 1 || s.IdleSeconds > 86400 || (s.OnStall != "" && s.OnStall != "warn" && s.OnStall != "fail") {
		return errors.New("idle_seconds must be 1..86400 and on_stall warn or fail")
	}
	for _, a := range append(slices.Clone(s.Fallback), s.QuotaFallback...) {
		if !Agent(a) || seen[a] {
			return errors.New("invalid or duplicate fallback")
		}
		seen[a] = true
	}
	if s.IsCheck() && s.Write {
		return errors.New("checks are read-only")
	}
	if s.Ephemeral && (seen["agy"] || s.Previous != "" && !s.AutoFix) {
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
	Selection
	Runtime  *Runtime `json:"runtime,omitempty"`
	Stalled  bool     `json:"stalled,omitempty"`
	Launch   string   `json:"launch_mode,omitempty"`
	ID       string   `json:"task_id"`
	Group    string   `json:"group_id,omitempty"`
	From     string   `json:"from_agent"`
	Agent    string   `json:"agent"`
	Title    string   `json:"title,omitempty"`
	Write    bool     `json:"write"`
	Priority int      `json:"priority"`
	State    string   `json:"state"`
	Attempt  int      `json:"attempt"`
	Created  int64    `json:"created"`
	Updated  int64    `json:"updated"`
}

func (t Summary) Terminal() bool {
	switch t.State {
	case "held", "queued", "running", "canceling":
		return false
	}
	return true
}

type Task struct {
	Changes []ModelChange `json:"model_history,omitempty"`

	Flow       *Flow     `json:"flow,omitempty"`
	Progress   *Progress `json:"progress,omitempty"`
	NextTask   string    `json:"next_task,omitempty"`
	CycleState string    `json:"cycle_state,omitempty"`

	Verdict  string `json:"verdict,omitempty"`
	Delivery string `json:"delivery,omitempty"`
	Summary
	Cwd     string `json:"cwd"`
	Spec    Spec   `json:"spec"`
	Session string `json:"session_id,omitempty"`
	Result  string `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
}

const columns = "id,group_id,creator,agent,title,writable,priority,state,attempt,created,updated,launch_mode"

func (t *Summary) targets() []any {
	return []any{&t.ID, &t.Group, &t.From, &t.Agent, &t.Title, &t.Write, &t.Priority, &t.State, &t.Attempt, &t.Created, &t.Updated, &t.Launch}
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
		if err == nil {
			t.Spec.Profile = profileName(t.Spec.Profile)
			t.Progress, err = progress(db, id)
		}
		if err == nil {
			t.Flow, err = readFlow(db, id)
		}
		t.Selection = t.Spec.selection()
		t.Verdict = verdict(t)
		if err == nil && t.Spec.AutoFix {
			e := db.QueryRow("SELECT child FROM check_links WHERE previous=?", t.ID).Scan(&t.NextTask)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return t, e
			}
			t.CycleState = t.CheckState()
		}
	}
	return t, err
}
func (b *Board) Get(id string) (Task, error) {
	t, err := get(b.db, id)
	if err == nil {
		err = b.modelDetails(&t)
	}
	return t, err
}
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
			if group != "" {
				s.GroupSize = len(specs)
			} else {
				s.GroupSize = 0
			}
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
	session := s.TargetSession
	if session != "" {
		var path string
		if err := tx.QueryRow("SELECT cwd FROM sessions JOIN native_windows USING(id) WHERE id=? AND agent=?", session, s.Agent).Scan(&path); err != nil || path != s.Cwd {
			return Summary{}, errors.New("target_session requires a bound native session with the same agent and directory")
		}
	}
	if s.Previous != "" {
		old, err := get(tx, s.Previous)
		if err != nil {
			return Summary{}, err
		}
		if !old.Terminal() || (old.Session == "" && !s.AutoFix) || s.Agent != old.Agent || s.Cwd != old.Cwd || s.From != old.From || s.Source != old.Spec.Source {
			return Summary{}, errors.New("continuation requires a finished task with a session, same agent, sender, source session and working directory")
		}
		if s.AutoFix {
			if !old.Spec.AutoFix || old.Verdict != "FAIL" || s.Round != old.Spec.Round+1 || s.MaxRounds != old.Spec.MaxRounds || s.RootTask != old.Spec.RootTask || s.Round > s.MaxRounds || s.CheckKind() != old.Spec.CheckKind() {
				return Summary{}, errors.New("invalid recheck chain")
			}
			if prior, err := existingCheck(tx, s); err != nil || prior.ID != "" {
				return prior, err
			}
		}
		session = old.Session
	}
	ts := now()
	t := Summary{Selection: s.selection(), Launch: s.Launch, ID: ID("task-"), Group: group, From: s.From, Agent: s.Agent, Title: s.Title, Write: s.Write, Priority: s.Priority, State: "queued", Created: ts, Updated: ts}
	if s.AutoFix && s.Previous == "" {
		s.RootTask = t.ID
	}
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
	_, err = tx.Exec("INSERT INTO tasks(id,group_id,creator,source,agent,title,cwd,writable,priority,spec,state,remote,created,updated,managed,reserved,launch_mode) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		t.ID, group, s.From, s.Source, s.Agent, s.Title, cwd, s.Write, s.Priority, string(raw), t.State, session, ts, ts, s.Worktree != "", s.CheckoutBytes, s.Launch)
	if err != nil {
		return t, err
	}
	if s.Restore == "" {
		if err = recordModel(tx, t.ID, s, "提交任务"); err != nil {
			return t, err
		}
	}
	if s.Notify {
		if _, err = tx.Exec("UPDATE tasks SET delivery='pending' WHERE id=?", t.ID); err != nil {
			return t, err
		}
	}
	if s.AutoFix && s.Previous != "" {
		// The owner may already have seen FAIL via status. A later Stop
		// hook must not tell it to fix the same round again.
		if _, err = tx.Exec("UPDATE tasks SET delivery='silent' WHERE id=? AND delivery IN ('pending','ready','retrying')", s.Previous); err != nil {
			return t, err
		}
		if _, err = tx.Exec("INSERT INTO check_links(previous,child) VALUES(?,?)", s.Previous, t.ID); err != nil {
			return t, err
		}
	}
	if s.AutoFix && s.Previous != "" {
		if len(s.Depends) > 0 {
			return t, errors.New("a recheck cannot depend on downstream tasks")
		}
		if err = followCheck(tx, s.Previous, t.ID); err != nil {
			return t, err
		}
	}
	// Only existing tasks can be parents.
	for _, id := range s.Depends {
		if s.RequirePass {
			id, err = addGate(tx, t.ID, id)
			if err != nil {
				return t, err
			}
		}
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
	// Limit the page before looking up choices, without parsing every task prompt.
	q = `SELECT page.*,coalesce(c.profile,''),
 coalesce(c.model,(SELECT json_extract(spec,'$.model') FROM tasks WHERE id=page.id),''),
 coalesce(c.effort,(SELECT json_extract(spec,'$.effort') FROM tasks WHERE id=page.id),''),
 coalesce(r.elapsed,-1),coalesce(r.retries,0),coalesce(r.input,0),coalesce(r.output,0),coalesce(r.reported,0)
 FROM (` + q + ` ORDER BY created DESC,rowid DESC LIMIT ?) page
 LEFT JOIN model_changes c ON c.seq=(SELECT max(seq) FROM model_changes WHERE task=page.id)
 LEFT JOIN task_runtime r ON r.task=page.id`
	rows, err := b.db.Query(q, append(args, limit(f.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		var t Summary
		var r Runtime
		if err = rows.Scan(append(t.targets(), &t.Profile, &t.Model, &t.Effort, &r.Elapsed, &r.Retries, &r.Input, &r.Output, &r.Reported)...); err != nil {
			return nil, err
		}
		t.Profile = profileName(t.Profile)
		if r.Elapsed >= 0 {
			t.Runtime = &r
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
