package board

import (
	"os"
	"testing"
)

func TestTreeReservations(t *testing.T) {
	b := testBoard(t, `{"worktree_mb":1,"worktrees":2}`)
	s := sample()
	s.Worktree = "HEAD"
	s.Hold = true
	s.CheckoutBytes = 600 * 1024
	if _, err := b.Submit([]Spec{s, s}); err == nil {
		t.Fatal("oversize group admitted")
	}
	if tasks, _ := b.List(Filter{}); len(tasks) != 0 {
		t.Fatal("partial group saved")
	}
	job := enqueue(t, b, s)
	if err := b.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	if meter, err := b.Storage(); err != nil || meter.Managed != 0 {
		t.Fatal(err, meter)
	}
	s.Hold = false
	task := enqueue(t, b, s)
	running := take(t, b, task.ID)
	if err := os.MkdirAll(running.Cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if err := b.Complete(running.ID, "answer", "", false); err != nil {
		t.Fatal(err)
	}
	next := sample()
	next.Cwd = running.Cwd
	child := enqueue(t, b, next)
	if err := b.Cleanup(task.ID, func(Task) error { t.Fatal("cleanup called while in use"); return nil }); err == nil {
		t.Fatal("removed busy tree")
	}
	if err := b.Cancel(child.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.Cleanup(task.ID, func(Task) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestVerdict(t *testing.T) {
	for in, want := range map[string]string{"VERDICT: PASS": "PASS", "VERDICT: PASS\nVERDICT: FAIL": "BLOCKED", "done": "BLOCKED", "other\nVERDICT: FAIL": "FAIL"} {
		task := Task{Summary: Summary{State: "completed"}, Spec: Spec{Retest: true}, Result: in}
		if verdict(task) != want {
			t.Fatal(in)
		}
	}
}
