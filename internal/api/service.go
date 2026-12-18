// Package api shares one validation and dispatch path across CLI, MCP and HTTP.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"time"

	"agent-bridge/internal/board"
	"agent-bridge/internal/engine"
	"agent-bridge/internal/runner"
)

type Service struct {
	B            *board.Board
	From, Source string
	AllowWrite   bool
}

func Identity() (string, string) {
	who, sid := os.Getenv("BRIDGE_FROM"), os.Getenv("BRIDGE_SESSION")
	for _, pair := range [][2]string{{"codex", "CODEX_THREAD_ID"}, {"agy", "ANTIGRAVITY_CONVERSATION_ID"}, {"claude", "CLAUDE_CODE_SESSION_ID"}} {
		if id := os.Getenv(pair[1]); id != "" && (who == "" || who == pair[0]) {
			who = pair[0]
			if sid == "" {
				sid = id
			}
			break
		}
	}
	if who == "" {
		who = "user"
	}
	return who, sid
}

type Card struct {
	Agent     string `json:"agent"`
	Protocol  string `json:"protocol"`
	Installed bool   `json:"installed"`
}

func Cards() []Card {
	out := []Card{}
	for _, a := range board.Agents {
		_, err := exec.LookPath(runner.Path(a))
		protocol := map[string]string{"codex": "exec JSONL", "agy": "ACP", "claude": "print JSON"}[a]
		out = append(out, Card{a, protocol, err == nil})
	}
	return out
}

var threadID = regexp.MustCompile(`^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}$`)

func (s Service) Submit(ctx context.Context, spec board.Spec, agents []string, count int) ([]board.Summary, error) {
	if count < 1 || count > board.MaxParallel || len(agents) > board.MaxParallel {
		return nil, fmt.Errorf("expected 1..%d tasks per submission", board.MaxParallel)
	}
	if len(agents) > 0 && (spec.Agent != "" || count != 1) {
		return nil, errors.New("choose agent with optional count, or agents")
	}
	if len(agents) == 0 {
		for range count {
			agents = append(agents, spec.Agent)
		}
	}
	if len(agents) > 1 && spec.Previous != "" {
		return nil, errors.New("a continuation requires a single agent")
	}
	if len(agents) > 1 && spec.Write && spec.Worktree == "" {
		return nil, errors.New("parallel edits require --worktree HEAD")
	}
	if spec.From == "" {
		spec.From = s.From
	}
	if spec.Source == "" {
		spec.Source = s.Source
	}
	if spec.Notify && (s.From != "codex" || spec.From != "codex" || spec.Source != s.Source || !threadID.MatchString(s.Source) || len(agents) > 1) {
		return nil, errors.New("notify requires one task and a bound Codex thread UUID")
	}
	if spec.Worktree != "" && !s.AllowWrite {
		return nil, errors.New("worktree creation requires --allow-write")
	}
	if spec.Write && !s.AllowWrite {
		return nil, errors.New("this endpoint is read-only; enable --allow-write on the trusted host")
	}
	if spec.Previous != "" && spec.Cwd == "" {
		old, err := s.B.Get(spec.Previous)
		if err != nil {
			return nil, err
		}
		spec.Cwd = old.Cwd
	}
	cwd, err := board.Directory(spec.Cwd)
	if err != nil {
		return nil, err
	}
	spec.Cwd = cwd
	if err = s.B.Space(cwd); err != nil {
		return nil, err
	}
	if spec.Worktree != "" {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		spec.Worktree, err = runner.Revision(ctx, cwd, spec.Worktree)
		if err == nil {
			spec.CheckoutBytes, err = runner.CheckoutSize(ctx, cwd, spec.Worktree)
		}
		if err != nil {
			return nil, err
		}
	}
	specs := make([]board.Spec, 0, len(agents))
	for _, a := range agents {
		spec.Agent = a
		specs = append(specs, spec)
	}
	jobs, err := s.B.Submit(specs)
	if err == nil && !spec.Hold {
		if err = engine.Kick(s.B); err != nil {
			return jobs, fmt.Errorf("saved %s but could not start worker, use recover: %w", jobs[0].ID, err)
		}
	}
	return jobs, err
}

func (s Service) Action(id, action string) (board.Task, error) {
	var err error
	switch action {
	case "approve":
		err = s.B.Approve(id)
	case "cancel":
		err = s.B.Cancel(id)
	default:
		return board.Task{}, errors.New("expected approve or cancel")
	}
	if err == nil {
		err = engine.Kick(s.B)
	}
	if err != nil {
		return board.Task{}, err
	}
	return s.B.Get(id)
}

type params struct {
	ReadOnly   *bool  `json:"read_only"`
	Sandbox    string `json:"sandbox"`
	Mode       string `json:"mode"`
	Permission string `json:"permission_mode"`
	board.Spec
	Agents  []string `json:"agents"`
	Count   int      `json:"count"`
	ID      string   `json:"task_id"`
	Group   string   `json:"group_id"`
	State   string   `json:"state"`
	Action  string   `json:"action"`
	Wait    int      `json:"wait_seconds"`
	Limit   int      `json:"limit"`
	To      string   `json:"to_agent"`
	Target  string   `json:"to_session"`
	Body    string   `json:"content"`
	Reply   int64    `json:"reply_to"`
	Session string   `json:"session_id"`
	Name    string   `json:"name"`
	Peek    bool     `json:"peek"`
	Term    int64    `json:"expected_term"`
	TTL     int      `json:"ttl"`
}

func (s Service) Call(ctx context.Context, name string, raw json.RawMessage) (any, error) {
	p := params{Count: 1}
	if len(raw) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&p); err != nil {
			return nil, err
		}
	}
	if len(p.Verify) != 0 {
		return nil, errors.New("verify is available only from local CLI")
	}
	if p.Wait < 0 || p.Wait > 600 {
		return nil, errors.New("wait_seconds must be 0..600")
	}
	if p.Wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(p.Wait)*time.Second)
		defer cancel()
	}
	who, source := s.From, s.Source
	if p.From != "" {
		who = p.From
	}
	if p.Source != "" {
		source = p.Source
	}
	if p.Session == "" {
		p.Session = source
	}
	switch name {
	case "discover", "a2a_discover_agents":
		return Cards(), nil
	case "delegate", "a2a_delegate_to_agent", "a2a_delegate_to_codex", "acp_delegate_to_agy", "a2a_delegate_to_claude", "a2a_delegate_group":
		if agent := map[string]string{"a2a_delegate_to_codex": "codex", "acp_delegate_to_agy": "agy", "a2a_delegate_to_claude": "claude"}[name]; agent != "" {
			p.Agent = agent
		}
		if err := p.permissions(); err != nil {
			return nil, err
		}
		jobs, err := s.Submit(ctx, p.Spec, p.Agents, p.Count)
		if err != nil {
			return nil, err
		}
		if len(jobs) == 1 {
			return jobs[0], nil
		}
		return jobs, nil
	case "status", "result", "a2a_task_status", "a2a_group_status":
		if p.ID == "" {
			return s.B.List(board.Filter{Group: p.Group, Agent: p.Agent, From: p.From, State: p.State, Limit: p.Limit})
		}
		if p.Wait == 0 {
			return s.B.Get(p.ID)
		}
		t, err := engine.Wait(ctx, s.B, p.ID)
		if errors.Is(err, context.DeadlineExceeded) {
			return s.B.Get(p.ID)
		}
		return t, err
	case "cancel":
		return s.Action(p.ID, "cancel")
	case "pool", "a2a_pool":
		return s.B.Pool()
	case "send", "a2a_send_message":
		id, err := s.B.Send(board.Letter{From: who, Source: source, To: p.To, Target: p.Target, Body: p.Body, Reply: p.Reply, Task: p.ID})
		return map[string]int64{"message_id": id}, err
	case "inbox", "a2a_receive_messages", "a2a_wait_message":
		if p.Agent != "" {
			who = p.Agent
		}
		box := board.Mailbox{Agent: who, Session: p.Session, Peek: p.Peek, Limit: p.Limit}
		if p.Wait == 0 {
			return s.B.Inbox(box)
		}
		ms, err := s.B.WaitMail(ctx, box)
		if errors.Is(err, context.DeadlineExceeded) {
			return []board.Message{}, nil
		}
		return ms, err
	case "session":
		if p.Agent != "" {
			who = p.Agent
		}
		switch p.Action {
		case "register":
			return s.B.Register(board.Session{Agent: who, ID: p.Session, Name: p.Name, Cwd: p.Cwd})
		case "close":
			return true, s.B.Unregister(who, p.Session)
		case "list", "":
			return s.B.Sessions()
		}
	case "coord", "a2a_coordinator_lease":
		if p.Agent != "" {
			who = p.Agent
		}
		return s.B.Coordinate(board.CoordRequest{Action: p.Action, Agent: who, To: p.To, Term: p.Term, TTL: p.TTL})
	}
	return nil, fmt.Errorf("unknown method or action: %s", name)
}

// Normalize equivalent, explicit permission settings from existing clients.
// Unknown modes and contradictory requests must not silently broaden access.
func (p *params) permissions() error {
	read := false
	if p.ReadOnly != nil {
		read = *p.ReadOnly
		p.Write = p.Write || !read
	}
	for _, m := range []struct{ agent, mode, ro, rw string }{
		{"codex", p.Sandbox, "read-only", "workspace-write"},
		{"claude", p.Permission, "plan", "acceptEdits"},
		{"agy", p.Mode, "plan", "accept-edits"},
	} {
		if m.mode == "" {
			continue
		}
		if p.Agent != m.agent {
			return errors.New("permission option does not match agent")
		}
		switch m.mode {
		case m.ro:
			read = true
		case m.rw:
			p.Write = true
		default:
			return errors.New("unsupported permission mode")
		}
	}
	if p.Write && read {
		return errors.New("conflicting read and write permissions")
	}
	return nil
}
