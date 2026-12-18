package api

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"agent-bridge/internal/board"
)

const originID = "cc001111-2222-3333-4444-555555555555"

func createBoard(t *testing.T) *board.Board {
	t.Helper()
	b, e := board.Open(t.TempDir() + "/state")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { b.Close() })
	return b
}
func action(t *testing.T, s Service, method string, args map[string]any) board.Task {
	t.Helper()
	raw, e := json.Marshal(args)
	if e != nil {
		t.Fatal(e)
	}
	result, e := s.Call(context.Background(), method, raw)
	if e != nil {
		t.Fatal(e)
	}
	task, e := s.B.Get(result.(board.Summary).ID)
	if e != nil {
		t.Fatal(e)
	}
	return task
}
func resolved(t *testing.T, b *board.Board, id, report string) board.Task {
	t.Helper()
	if e := b.Approve(id); e != nil {
		t.Fatal(e)
	}
	item, e := b.Claim()
	if e != nil || item.ID != id {
		t.Fatal(item, e)
	}
	if e = b.Remember(id, "same-reviewer"); e != nil {
		t.Fatal(e)
	}
	if e = b.Complete(id, report, "", false); e != nil {
		t.Fatal(e)
	}
	done, e := b.Get(id)
	if e != nil {
		t.Fatal(e)
	}
	return done
}
func TestExplicitCheckRounds(t *testing.T) {
	for _, caller := range board.Agents {
		for _, kind := range []string{"retest", "review"} {
			t.Run(caller+"-"+kind, func(t *testing.T) {
				b := createBoard(t)
				dir := t.TempDir()
				s := Service{B: b, From: caller, Source: originID, AllowWrite: true}
				if e := b.SaveSettings([]board.Settings{{Agent: "agy", FullAccess: true}}); e != nil {
					t.Fatal(e)
				}
				ordinary := action(t, s, "delegate", map[string]any{"agent": "agy", "hold": true, "cwd": dir, "prompt": "自动修复并复查"})
				if ordinary.Spec.AutoFix || ordinary.Spec.Notify || ordinary.Spec.IsCheck() {
					t.Fatal("text alone cannot opt in")
				}
				single := action(t, s, "delegate", map[string]any{"agent": "agy", "hold": true, "cwd": dir, "prompt": "检查", kind: true})
				if single.Spec.AutoFix || single.Spec.Notify || single.Write || single.Spec.Launch != "read" {
					t.Fatal(single)
				}
				first := action(t, s, "delegate", map[string]any{"agent": "agy", "hold": true, "cwd": dir, "prompt": "原始检查标准", kind: true, "auto_fix": true})
				if first.Spec.Round != 1 || first.Spec.MaxRounds != 3 || first.Spec.RootTask != first.ID || first.Write || !first.Spec.Notify || first.Spec.Launch != "read" {
					t.Fatal(first)
				}
				done := resolved(t, b, first.ID, "problem\nVERDICT: FAIL")
				if done.CycleState != "needs_fix" {
					t.Fatal(done)
				}
				second := action(t, s, "recheck", map[string]any{"task_id": first.ID, "hold": true, "prompt": "已修复"})
				if second.Spec.Round != 2 || second.Spec.Note != "已修复" || second.Session != "same-reviewer" || second.Spec.Prompt != first.Spec.Prompt || second.Spec.CheckKind() != first.Spec.CheckKind() || second.Write {
					t.Fatal(second)
				}
				old, _ := b.Get(first.ID)
				if old.NextTask != second.ID || old.CycleState != "continued" || old.Delivery != "silent" {
					t.Fatal(old)
				}
				resolved(t, b, second.ID, "VERDICT: FAIL")
				third := action(t, s, "recheck", map[string]any{"task_id": second.ID, "hold": true})
				last := resolved(t, b, third.ID, "VERDICT: FAIL")
				if last.CycleState != "limit" || last.Spec.Round != 3 || last.Spec.RootTask != first.ID {
					t.Fatal(last)
				}
				if _, e := s.Submit(context.Background(), board.Spec{Previous: last.ID, AutoFix: true, Hold: true}, nil, 1); e == nil {
					t.Fatal("exceeded limit")
				}
			})
		}
	}
}
func TestCycleConcurrentReplayAndSessionChecks(t *testing.T) {
	b := createBoard(t)
	s := Service{B: b, From: "codex", Source: originID, AllowWrite: true}
	first := action(t, s, "delegate", map[string]any{"agent": "claude", "auto_fix": true, "max_rounds": 7, "hold": true, "prompt": "test"})
	resolved(t, b, first.ID, "VERDICT: FAIL")
	for _, tc := range []board.Spec{{MaxRounds: 8}, {Source: "fake"}, {Agent: "agy"}, {Cwd: t.TempDir()}, {Review: true}, {Write: true}} {
		tc.Hold = true
		tc.Previous = first.ID
		tc.AutoFix = true
		if _, err := s.Submit(context.Background(), tc, nil, 1); err == nil {
			t.Errorf("unexpected acceptance: %+v", tc)
		}
	}
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s.Submit(context.Background(), board.Spec{AutoFix: true, Previous: first.ID, Hold: true}, nil, 1)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- got[0].ID
		}()
	}
	wg.Wait()
	close(ids)
	var id string
	for got := range ids {
		if id != "" && id != got {
			t.Fatalf("two children %s and %s", id, got)
		}
		id = got
	}
	last := resolved(t, b, id, "VERDICT: PASS")
	if last.Spec.MaxRounds != 7 || last.CycleState != "passed" {
		t.Fatal(last)
	}
	if _, e := s.Submit(context.Background(), board.Spec{AutoFix: true, Previous: id, Hold: true}, nil, 1); e == nil {
		t.Fatal("accepted after pass")
	}
}
func TestBindingAndMalformedRequests(t *testing.T) {
	b := createBoard(t)
	s := Service{B: b, From: "agy", MCPHost: true}
	key, err := b.Bind("agy", originID, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, opt := range []string{`"notify":true,"from_session":"` + originID + `"`, `"notify":true,"callback_key":"wrong"`, `"max_rounds":4`, `"review":true,"retest":true`, `"round":1`, `"max_rounds":0`, `"origin_pid":1`, `"callback_dir":"/tmp"`} {
		if _, err = s.Call(context.Background(), "delegate", json.RawMessage(`{"agent":"codex","hold":true,"prompt":"check",`+opt+`}`)); err == nil {
			t.Fatal(opt)
		}
	}
	task := action(t, s, "delegate", map[string]any{"agent": "codex", "auto_fix": true, "callback_key": key, "hold": true, "prompt": "test"})
	raw, _ := json.Marshal(task)
	if task.Spec.Source != originID || task.Spec.OwnerLaunch != "read" || strings.Contains(string(raw), key) {
		t.Fatal("unexpected binding")
	}
	last := resolved(t, b, task.ID, "VERDICT: PASS\nVERDICT: FAIL")
	if last.CycleState != "blocked" {
		t.Fatal(last)
	}
}
