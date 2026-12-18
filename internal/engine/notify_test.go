package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-bridge/internal/board"
)

func TestNoUserContentInNotice(t *testing.T) {
	for _, v := range []string{"FAIL", "BLOCKED"} {
		task := board.Task{Summary: board.Summary{ID: "task-1", Agent: "claude", State: "completed"},
			Spec: board.Spec{Review: true, AutoFix: true, Round: 2, MaxRounds: 4, Prompt: "KEEP-PRIVATE"}, Verdict: v, Result: "KEEP-PRIVATE", Error: "KEEP-PRIVATE"}
		s := notice(task)
		if strings.Contains(s, "KEEP-PRIVATE") || !strings.Contains(s, "2/4") || !strings.Contains(s, "代码审查") || strings.Contains(s, "recheck") != (v == "FAIL") {
			t.Fatal(s)
		}
		task.Spec.Round = 4
		if strings.Contains(notice(task), "recheck") {
			t.Fatal("no further checks after limit")
		}
	}
}
func TestStopHookClaimsOnce(t *testing.T) {
	const id = "abcde123-1234-1234-1234-123456789012"
	b, err := board.Open(filepath.Join(t.TempDir(), "test"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	r, err := b.Submit([]board.Spec{{Notify: true, From: "claude", Source: id, Agent: "codex", Prompt: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	task := r[0].ID
	if _, err = b.Claim(); err != nil {
		t.Fatal(err)
	}
	if err = b.Complete(task, "ok", "", false); err != nil {
		t.Fatal(err)
	}
	if err = b.MoveDelivery(task, "pending", "ready"); err != nil {
		t.Fatal(err)
	}
	run := func(agent, raw string) string {
		var buf bytes.Buffer
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := StopHook(ctx, b, agent, strings.NewReader(raw), &buf); err != nil {
			t.Error(err)
		}
		return buf.String()
	}
	if run("agy", `{"conversationId":"`+id+`"}`) != "" || run("claude", `{"session_id":"11111111-2222-3333-4444-555555555555"}`) != "" {
		t.Fatal("incorrect recipient")
	}
	var wg sync.WaitGroup
	done := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); done <- run("claude", `{"session_id":"`+id+`"}`) }()
	}
	wg.Wait()
	close(done)
	n := 0
	for line := range done {
		if line == "" {
			continue
		}
		var reply map[string]string
		if json.Unmarshal([]byte(line), &reply) != nil || reply["decision"] != "block" || !strings.Contains(reply["reason"], task) {
			t.Fatal(line)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("deliveries=%d", n)
	}
}
