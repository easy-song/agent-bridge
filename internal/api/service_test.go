package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"agent-bridge/internal/board"
)

func TestToolContracts(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range Tools() {
		if names[tool.Name] {
			t.Fatalf("duplicate %q", tool.Name)
		}
		names[tool.Name] = true
		if tool.Input["type"] != "object" || tool.Input["additionalProperties"] != false {
			t.Fatal(tool.Name)
		}
	}
	ctx := context.Background()
	b, err := board.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := Service{B: b, From: "user"}
	for _, invalid := range []string{
		`{"agent":"codex","count":0,"prompt":"test"}`, `{"agent":"agy","count":21,"prompt":"test"}`,
		`{"agents":["codex","agy"],"count":2,"prompt":"test"}`, `{"agent":"claude","count":2,"previous_task":"x","prompt":"test"}`,
		`{"agent":"anything","prompt":"test"}`, `{"agent":"claude","write":true,"prompt":"test"}`,
		`{"agent":"agy","verify":["true"],"prompt":"test"}`, `{"agent":"codex","worktree_base":"HEAD","prompt":"test"}`,
		`{"agent":"codex","notify":true,"prompt":"test"}`, `{"agent":"codex","sandbox":"danger-full-access","prompt":"test"}`,
	} {
		if _, err = s.Call(ctx, "delegate", json.RawMessage(invalid)); err == nil {
			t.Fatal(invalid)
		}
	}
	if items, err := b.List(board.Filter{}); err != nil || len(items) != 0 {
		t.Fatal(err, items)
	}
	s.AllowWrite = true
	if _, err := s.Submit(ctx, board.Spec{Agent: "codex", Write: true, Hold: true, Prompt: "edit"}, nil, 2); err == nil {
		t.Fatal("parallel edits in the same directory must be rejected")
	}
	jobs, err := s.Submit(ctx, board.Spec{Prompt: "test", Hold: true}, []string{"agy", "agy", "codex", "claude"}, 1)
	if err != nil || len(jobs) != 4 || jobs[0].Group == "" || jobs[0].Group != jobs[3].Group || jobs[0].ID == jobs[1].ID {
		t.Fatal(err, jobs)
	}
}
