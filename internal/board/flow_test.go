package board

import (
	"testing"
)

func TestBoundedRecovery(t *testing.T) {
	b := testBoard(t, "")
	sp := sample()
	sp.AutoResume = true
	job := enqueue(t, b, sp)
	for i := 0; i < 4; i++ {
		take(t, b, job.ID)
		if err := b.Remember(job.ID, "original"); err != nil {
			t.Fatal(err)
		}
		if err := b.Recover(); err != nil {
			t.Fatal(err)
		}
	}
	task, err := b.Get(job.ID)
	if err != nil || task.State != "interrupted" || task.Flow.Recoveries != 3 {
		t.Fatal(task, err)
	}
	missing := enqueue(t, b, sp)
	take(t, b, missing.ID)
	if err = b.Recover(); err != nil {
		t.Fatal(err)
	}
	if task, err = b.Get(missing.ID); err != nil || task.State != "interrupted" {
		t.Fatal("replayed missing session")
	}
}

func TestManualControlAndHeartbeat(t *testing.T) {
	b := testBoard(t, "")
	j := enqueue(t, b, sample())
	if e := b.Control(j.ID, "pause", ""); e != nil {
		t.Fatal(e)
	}
	if b.Approve(j.ID) == nil {
		t.Fatal("approval resumed paused task")
	}
	if e := b.Control(j.ID, "continue", ""); e != nil {
		t.Fatal(e)
	}
	take(t, b, j.ID)
	if e := b.Control(j.ID, "switch_model", "unsafe"); e == nil {
		t.Fatal("switch without session")
	}
	if e := b.Cancel(j.ID); e != nil {
		t.Fatal(e)
	}
	if e := b.Control(j.ID, "pause", ""); e == nil {
		t.Fatal("pause superseded cancel")
	}
	session, e := b.Register(Session{Agent: "agy", Cwd: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Heartbeat("agy", session.ID, "idle", []string{"test"}, 0); e != nil {
		t.Fatal(e)
	}
	if _, e = b.db.Exec("UPDATE pulses SET last=last-91000"); e != nil {
		t.Fatal(e)
	}
	ss, e := b.Sessions()
	if e != nil || ss[0].Presence != "stale" {
		t.Fatal(ss, e)
	}
	if b.Heartbeat("claude", session.ID, "busy", nil, 0) == nil {
		t.Fatal("foreign heartbeat")
	}
}
