package api

import (
	"agent-bridge/internal/board"
	"context"
	"encoding/json"
	"testing"
)

func TestNativeTargetsAndPermissionGates(t *testing.T) {
	b := createBoard(t)
	dir := t.TempDir()
	s := Service{B: b, From: "codex", Source: originID}
	spec := board.Spec{Agent: "agy", TargetSession: originID, Prompt: "read", Hold: true}
	submit := func(sp board.Spec) error { _, err := s.Submit(context.Background(), sp, nil, 1); return err }
	if submit(spec) == nil {
		t.Fatal("unbound target")
	}
	if _, err := b.RegisterNative(board.Session{Agent: "agy", ID: originID, Cwd: dir}, 0); err != nil {
		t.Fatal(err)
	}
	if e := submit(spec); e != nil {
		t.Fatal(e)
	}
	for _, patch := range []func(*board.Spec){
		func(sp *board.Spec) { sp.Agent = "claude" },
		func(sp *board.Spec) { sp.Ephemeral = true },
		func(sp *board.Spec) { sp.Cwd = t.TempDir() },
		func(sp *board.Spec) { sp.Write = true },
		func(sp *board.Spec) { sp.OnStall = "kill-all" },
		func(sp *board.Spec) { sp.IdleSeconds = -10 },
	} {
		cp := spec
		patch(&cp)
		if submit(cp) == nil {
			t.Fatal(cp)
		}
	}
	for _, tool := range []string{"checkpoint", "restore_checkpoint", "cleanup_worktrees"} {
		if _, err := s.Call(context.Background(), tool, json.RawMessage(`{"task_id":"dummy","apply":true}`)); err == nil {
			t.Fatal(tool)
		}
	}
}
