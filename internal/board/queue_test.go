package board

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func enqueue(t testing.TB, b *Board, s Spec) Summary {
	t.Helper()
	rows, err := b.Submit([]Spec{s})
	if err != nil {
		t.Fatal(err)
	}
	return rows[0]
}
func take(t testing.TB, b *Board, expected string) Task {
	t.Helper()
	x, err := b.Claim()
	if err != nil || x.ID != expected {
		t.Fatal(expected, x.ID, err)
	}
	return x
}

func TestClaimIsExclusive(t *testing.T) {
	b := testBoard(t, "")
	job := enqueue(t, b, sample())
	var wg sync.WaitGroup
	claims := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			other, err := Open(b.Dir)
			if err != nil {
				t.Error(err)
				return
			}
			defer other.Close()
			x, err := other.Claim()
			if err != nil {
				t.Error(err)
				return
			}
			if x.ID != "" {
				claims <- x.ID
			}
		}()
	}
	wg.Wait()
	close(claims)
	if len(claims) != 1 || <-claims != job.ID {
		t.Fatal("duplicate or missing owner")
	}
}

func TestScheduler(t *testing.T) {
	b := testBoard(t, "")
	a := sample()
	low := enqueue(t, b, a)
	a.Agent = "agy"
	a.Priority = 10
	a.Write = true
	high := enqueue(t, b, a)
	a.Agent = "claude"
	a.Cwd = t.TempDir()
	a.Priority = 1
	independent := enqueue(t, b, a)
	take(t, b, high.ID)
	take(t, b, independent.ID)
	take(t, b, "")
	if err := b.Cancel(high.ID); err != nil {
		t.Fatal(err)
	}
	take(t, b, "") // canceling still occupies the directory
	if err := b.Complete(high.ID, "late reply", "", false); err != nil {
		t.Fatal(err)
	}
	take(t, b, low.ID)
	if err := b.Recover(); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{high.ID: "canceled", independent.ID: "interrupted", low.ID: "interrupted"} {
		task, e := b.Get(id)
		if e != nil || task.State != want || task.Result != "" {
			t.Fatal(id, task, e)
		}
	}
}

func TestPoolAndBlockedDescendants(t *testing.T) {
	b := testBoard(t, "")
	if err := b.Capacity("total", 1); err != nil {
		t.Fatal(err)
	}
	a := sample()
	root := enqueue(t, b, a)
	a.Agent = "agy"
	sibling := enqueue(t, b, a)
	take(t, b, root.ID)
	take(t, b, "")
	a.Depends = []string{root.ID}
	for i := 0; i < 6; i++ {
		next := enqueue(t, b, a)
		a.Depends = []string{next.ID}
	}
	if err := b.Complete(root.ID, "", "oops", false); err != nil {
		t.Fatal(err)
	}
	take(t, b, sibling.ID)
	jobs, err := b.List(Filter{State: "blocked"})
	if err != nil || len(jobs) != 6 {
		t.Fatal(err, len(jobs))
	}
}

func TestSharedCapacity(t *testing.T) {
	b := testBoard(t, "")
	slots, err := b.Pool()
	if err != nil || len(slots) != len(Agents)+1 {
		t.Fatal(slots, err)
	}
	for _, slot := range slots {
		if slot.Capacity != 20 || b.Capacity(slot.Agent, 21) == nil || b.Capacity(slot.Agent, 0) == nil {
			t.Fatal(slot)
		}
	}
	if err := b.Capacity("codex", 1); err != nil {
		t.Fatal(err)
	}
	first := enqueue(t, b, sample())
	queued := enqueue(t, b, sample())
	a := sample()
	a.Agent = "agy"
	other := enqueue(t, b, a)
	take(t, b, first.ID)
	take(t, b, other.ID)
	take(t, b, "")
	if err := b.Capacity("codex", 20); err != nil {
		t.Fatal(err)
	}
	take(t, b, queued.ID)
}

func TestNotificationsAndReply(t *testing.T) {
	b := testBoard(t, "")
	other, err := Open(b.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err = b.Register(Session{Agent: "codex", ID: "window"}); err != nil {
		t.Fatal(err)
	}
	ch, err := b.Changes()
	if err != nil {
		t.Fatal(err)
	}
	id, err := other.Send(Letter{From: "agy", Source: "x", To: "codex", Target: "window", Body: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-ctx.Done():
		t.Fatal("no cross-process wakeup")
	}
	if ms, err := b.Inbox(Mailbox{Agent: "codex", Session: "wrong"}); err != nil || len(ms) != 0 {
		t.Fatal(ms, err)
	}
	if _, err = b.Send(Letter{From: "codex", Reply: id, Body: "fake"}); err == nil {
		t.Fatal("wrong session replied")
	}
	if _, err = b.Send(Letter{From: "codex", Source: "window", Reply: id, Body: "ok"}); err != nil {
		t.Fatal(err)
	}
	m, err := other.WaitMail(ctx, Mailbox{Agent: "agy", Session: "x"})
	if err != nil || len(m) != 1 || m[0].Body != "ok" {
		t.Fatal(m, err)
	}
}

func TestLease(t *testing.T) {
	b := testBoard(t, "")
	c := CoordRequest{Action: "claim", Agent: "codex"}
	l, err := b.Coordinate(c)
	if err != nil || l.Term != 1 {
		t.Fatal(l, err)
	}
	c.Action = "handoff"
	c.To = "agy"
	if _, err = b.Coordinate(c); err == nil {
		t.Fatal("stale term accepted")
	}
	c.Term = 1
	l, err = b.Coordinate(c)
	if err != nil || l.Term != 2 || l.Owner != "agy" {
		t.Fatal(l, err)
	}
}

func TestSustainedWrites(t *testing.T) {
	if os.Getenv("BRIDGE_STRESS") == "" {
		t.Skip("set BRIDGE_STRESS=1")
	}
	b := testBoard(t, `{"database_mb":8,"tasks":50,"messages":60,"events":256}`)
	peak := int64(0)
	payload := strings.Repeat("b", 32768)
	start := time.Now()
	for i := 1; i <= 5000; i++ {
		j := enqueue(t, b, sample())
		take(t, b, j.ID)
		if err := b.Complete(j.ID, payload, "", false); err != nil {
			t.Fatal(err)
		}
		if i%25 == 0 {
			stats, err := b.Storage()
			if err != nil {
				t.Fatal(err)
			}
			peak = max(peak, stats.WAL+stats.Database)
			if stats.Tasks > 60 || stats.Messages > 70 || stats.Events > 290 || stats.Database > 8*MiB {
				t.Fatal(stats)
			}
		}
	}
	if err := b.GC(); err != nil {
		t.Fatal(err)
	}
	st, err := b.Storage()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("5000 tasks, %.2f s; peak DB+WAL %d bytes. After gc: %+v", time.Since(start).Seconds(), peak, st)
}

func BenchmarkQueueRoundTrip(b *testing.B) {
	br := testBoard(b, "")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		item := enqueue(b, br, sample())
		take(b, br, item.ID)
		if err := br.Complete(item.ID, "ok", "", false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRecent(b *testing.B) {
	br := testBoard(b, "")
	for i := 0; i < 500; i++ {
		s := sample()
		s.Title = fmt.Sprintf("sample %d", i)
		j := enqueue(b, br, s)
		take(b, br, j.ID)
		if err := br.Complete(j.ID, strings.Repeat("a", 4096), "", false); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := br.List(Filter{Limit: 30}); err != nil {
			b.Fatal(err)
		}
	}
}
