package api

import (
	"agent-bridge/internal/board"
	"agent-bridge/internal/engine"
	"context"
	"errors"
	"os"
	"slices"
	"sort"
	"time"
)

type Candidate struct {
	Agent     string `json:"agent"`
	Available int    `json:"available_slots"`
	Queued    int    `json:"queued"`
	Presence  string `json:"presence"`
	Window    string `json:"session_id,omitempty"`
	rank      int
}

// An agent can use the ranked list as advice or explicitly opt into auto.
// Capabilities are advertised by windows, never inferred from private prompts.
func (s Service) Match(skills []string) ([]Candidate, error) {
	slots, err := s.B.Pool()
	if err != nil {
		return nil, err
	}
	sessions, err := s.B.Sessions()
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	total := board.MaxParallel
	for _, slot := range slots {
		if slot.Agent == "total" {
			total = slot.Capacity - slot.Running
		}
	}
	for _, card := range Cards() {
		if !card.Installed {
			continue
		}
		c := Candidate{Agent: card.Agent, Presence: "unknown", rank: 1}
		for _, slot := range slots {
			if slot.Agent == c.Agent {
				c.Available = min(total, slot.Capacity-slot.Running)
				c.Queued = slot.Queued
			}
		}
		for _, w := range sessions {
			if w.Agent != c.Agent || w.Presence == "stale" || w.Presence == "offline" {
				continue
			}
			ok := true
			for _, skill := range skills {
				if !slices.Contains(w.Capabilities, skill) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			rank := map[string]int{"idle": 4, "online": 3, "busy": 2}[w.Presence]
			if rank > c.rank {
				c.Window = w.ID
				c.rank = rank
				c.Presence = w.Presence
			}
		}
		if len(skills) == 0 || c.Window != "" {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Available > 0) != (b.Available > 0) {
			return a.Available > 0
		}
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		return a.Available-a.Queued > b.Available-b.Queued
	})
	return out, nil
}
func (s Service) currentTask() string {
	if id := os.Getenv("BRIDGE_TASK_ID"); id != "" {
		if active, e := s.B.Active(id); e == nil && active {
			return id
		}
	}
	pid := 0
	if s.MCPHost {
		pid = os.Getppid()
	}
	return s.B.RunningTask(s.From, s.Source, pid)
}

func (s Service) workflow(ctx context.Context, name string, p params, who, source string) (any, error) {
	if p.ID == "" && name != "history" {
		p.ID = s.currentTask()
	}
	switch name {
	case "control", "quota":
		t, e := s.B.Get(p.ID)
		if e != nil {
			return nil, e
		}
		if t.Write && !s.AllowWrite && s.currentTask() != p.ID {
			return nil, errors.New("write task control requires --allow-write")
		}
		if name == "quota" {
			if p.Remaining == nil {
				return nil, errors.New("remaining_percent required")
			}
			e = s.B.Quota(p.ID, *p.Remaining)
		} else {
			e = s.B.Change(p.ID, p.Action, p.Model, p.Profile, p.Reason)
		}
		if e != nil {
			return nil, e
		}
		if e = engine.Kick(s.B); e != nil {
			return nil, e
		}
		return s.B.Get(p.ID)
	case "match":
		return s.Match(p.Capabilities)
	case "heartbeat":
		owner := 0
		if s.MCPHost {
			owner = os.Getpid()
		}
		return true, s.B.Heartbeat(who, p.Session, p.State, p.Capabilities, owner)
	case "history":
		if p.Agent != "" {
			who = p.Agent
		}
		return s.B.History(who, p.Session, p.ID, p.Before, p.Limit)
	case "rollcall":
		if p.RollID != "" {
			return s.B.Attendance(p.RollID)
		}
		if p.CallbackKey != "" {
			spec := board.Spec{Notify: true, Binding: p.CallbackKey}
			if e := s.routeCallback(&spec); e != nil {
				return nil, e
			}
			who, source = s.From, spec.Source
		}
		r, e := s.B.Rollcall(board.Letter{From: who, Source: source, Body: p.Body, Notify: p.Notify}, p.TTL)
		if e == nil && p.Notify {
			e = engine.Kick(s.B)
		}
		return r, e
	case "question":
		if p.CallbackKey != "" {
			spec := board.Spec{Notify: true, Binding: p.CallbackKey}
			if e := s.routeCallback(&spec); e != nil {
				return nil, e
			}
			who, source = s.From, spec.Source
		}
		if p.MessageID == 0 {
			sent, e := s.Send(board.Letter{From: who, Source: source, To: p.To, Target: p.Target, Body: p.Body, Task: p.ID, Notify: p.Notify}, p.CallbackKey)
			if e != nil {
				return nil, e
			}
			p.MessageID = sent["message_id"]
		}
		if p.Wait == 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
		}
		task := ""
		if p.ID != "" && p.ID == s.currentTask() {
			task = p.ID
		}
		reply, e := s.B.Answer(ctx, p.MessageID, who, source, task)
		if errors.Is(e, context.DeadlineExceeded) {
			return object{"message_id": p.MessageID, "state": "waiting"}, nil
		}
		if e != nil {
			return nil, e
		}
		return object{"message_id": p.MessageID, "state": "answered", "reply": reply}, nil
	}
	return nil, errors.New("unknown workflow tool")
}

func (s Service) Profiles(agent string) (object, error) {
	cfg, e := s.B.Settings()
	if e != nil {
		return nil, e
	}
	if agent != "" && !board.Agent(agent) {
		return nil, errors.New("unknown agent")
	}
	out := object{}
	for name, c := range cfg {
		if agent == "" || agent == name {
			out[name] = object{"profiles": c.Profiles, "default_profile": c.DefaultProfile}
		}
	}
	if id := s.currentTask(); id != "" {
		if t, err := s.B.Get(id); err == nil {
			out["current_task"] = object{"task_id": id, "agent": t.Agent, "selection": t.Selection}
		}
	}
	return out, nil
}
