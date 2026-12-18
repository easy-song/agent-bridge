package api

import (
	"context"
	"encoding/json"
	"testing"

	"agent-bridge/internal/board"
)

func presets(a string) board.Settings {
	return board.Settings{Agent: a, FullAccess: true, DefaultProfile: "fast", Profiles: map[string]board.Profile{
		"fast":  {Model: a + "-quick", Effort: "medium"},
		"deep":  {Model: a + "-think", Effort: "high"},
		"audit": {Model: a + "-audit", Effort: "xhigh"},
	}}
}
func TestProfiles(t *testing.T) {
	b := createBoard(t)
	s := Service{B: b, From: "codex", Source: originID, AllowWrite: true}
	if err := b.SaveSettings([]board.Settings{presets("codex"), presets("agy"), presets("claude")}); err != nil {
		t.Fatal(err)
	}
	for _, a := range board.Agents {
		task := action(t, s, "delegate", map[string]any{"hold": true, "agent": a, "prompt": "ordinary"})
		if task.Profile != "fast" || task.Effort != "medium" || task.Model != a+"-quick" || task.Launch != "full" {
			t.Fatal(task)
		}
		custom := action(t, s, "delegate", map[string]any{"hold": true, "agent": a, "prompt": "check", "review": true, "profile": "audit", "model": "override"})
		if custom.Write || custom.Model != "override" || custom.Effort != "xhigh" || custom.Profile != "audit" {
			t.Fatal(custom)
		}
		if e := b.Change(custom.ID, "switch_profile", "", "deep", "analysis"); e != nil {
			t.Fatal(e)
		}
		if e := b.Change(custom.ID, "switch_profile", "", "deep", "same"); e != nil {
			t.Fatal(e)
		}
		if e := b.Change(custom.ID, "switch_profile", "", "unknown", ""); e == nil {
			t.Fatal("invalid name accepted")
		}
		now, e := b.Get(custom.ID)
		if e != nil || now.Write || now.Launch != "read" || len(now.Changes) != 2 || now.Changes[1].Reason != "analysis" || now.Profile != "deep" || now.Model != a+"-think" || now.Effort != "high" {
			t.Fatal(now, e)
		}
	}
	first := action(t, s, "delegate", map[string]any{"hold": true, "agent": "agy", "prompt": "check", "auto_fix": true, "profile": "deep"})
	resolved(t, b, first.ID, "VERDICT: FAIL")
	edited := presets("agy")
	edited.Revision = 1
	edited.Profiles["deep"] = board.Profile{Model: "new", Effort: "high"}
	if err := b.SaveSettings([]board.Settings{edited}); err != nil {
		t.Fatal(err)
	}
	follow := action(t, s, "recheck", map[string]any{"hold": true, "task_id": first.ID})
	if follow.Model != "agy-think" || follow.Profile != "deep" || follow.Write {
		t.Fatal(follow)
	}
	if _, e := s.Call(context.Background(), "delegate", json.RawMessage(`{"agent":"agy","profile":"missing","hold":true,"prompt":"test"}`)); e == nil {
		t.Fatal("unknown profile")
	}
}
func TestProfileHandoff(t *testing.T) {
	b := createBoard(t)
	s := Service{B: b, From: "user", AllowWrite: true}
	if err := b.SaveSettings([]board.Settings{presets("codex"), presets("agy")}); err != nil {
		t.Fatal(err)
	}
	task := action(t, s, "delegate", map[string]any{"hold": true, "agent": "codex", "prompt": "work", "write": false, "fallback": []string{"agy"}})
	if err := b.Change(task.ID, "switch_profile", "", "deep", "review"); err != nil {
		t.Fatal(err)
	}
	if err := b.Approve(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Claim(); err != nil {
		t.Fatal(err)
	}
	if err := b.Complete(task.ID, "", "failure", false); err != nil {
		t.Fatal(err)
	}
	next, e := b.Get(task.ID)
	if e != nil || next.Agent != "agy" || next.Write || next.Model != "agy-think" || next.Profile != "deep" || len(next.Changes) != 3 {
		t.Fatal(next, e)
	}
}
