package board

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRecoverNotificationBoundaries(t *testing.T) {
	b := testBoard(t, "")
	for _, step := range []string{"ready", "retrying", "sending"} {
		job := enqueue(t, b, Spec{Agent: "agy", From: "codex", Notify: true, Prompt: "check"})
		id := job.ID
		take(t, b, id)
		if err := b.Complete(id, "ok", "", false); err != nil {
			t.Fatal(err)
		}
		move := func(from, to string) {
			t.Helper()
			if e := b.MoveDelivery(id, from, to); e != nil {
				t.Fatal(e)
			}
		}
		move("pending", "ready")
		if step != "ready" {
			move("ready", "sending")
		}
		if step == "retrying" {
			move("sending", "retrying")
		}
		if e := b.RecoverNotices(); e != nil {
			t.Fatal(e)
		}
		if got, e := b.Get(id); e != nil || got.Delivery != step {
			t.Fatal("claimed from live sender", got.Delivery, e)
		}
		if _, e := b.db.Exec("UPDATE notice_workers SET pid=2147483647 WHERE id=?", id); e != nil {
			t.Fatal(e)
		}
		if e := b.RecoverNotices(); e != nil {
			t.Fatal(e)
		}
		got, e := b.Get(id)
		want := "pending"
		if step == "sending" {
			want = "unconfirmed"
		}
		if e != nil || got.Delivery != want {
			t.Fatal(step, got.Delivery, e)
		}
		if step == "retrying" {
			move("pending", "ready")
			if n, e := b.DeliveryAttempts(id); e != nil || n != 1 {
				t.Fatal("lost retry count", n, e)
			}
			move("ready", "hook")
		}
	}
}

func TestNativeMessages(t *testing.T) {
	b := testBoard(t, "")
	target := Session{Agent: "claude", ID: "12345678-1111-2222-3333-123456789012", Cwd: t.TempDir()}
	sender := Session{Agent: "agy", ID: "12345678-1111-2222-3333-123456789013", Cwd: t.TempDir()}
	m := Letter{From: sender.Agent, Source: sender.ID, To: target.Agent, Target: target.ID, Notify: true, Body: "private"}
	if _, e := b.Register(target); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Send(m); e == nil {
		t.Fatal("address label used for a wake")
	}
	if _, e := b.RegisterNative(target, 0); e != nil {
		t.Fatal(e)
	}
	if _, e := b.RegisterNative(sender, 0); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Register(target); e == nil {
		t.Fatal("label replaced a bound window")
	}
	n, e := b.Send(m)
	if e != nil {
		t.Fatal(e)
	}
	key := fmt.Sprintf("msg-%d", n)
	if e = b.MoveDelivery(key, "pending", "ready"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		got, e := b.HookResult(ctx, target.Agent, target.ID)
		if e != nil || (got.ID == key) != (i == 0) {
			t.Fatal("hook delivery", i, got.ID, e)
		}
	}
	reply, e := b.Send(Letter{From: target.Agent, Source: target.ID, Reply: n, Notify: true, Body: "answer"})
	if e != nil {
		t.Fatal(e)
	}
	msg, e := b.Notification(fmt.Sprintf("msg-%d", reply))
	if e != nil || msg.Spec.Source != sender.ID || msg.From != sender.Agent {
		t.Fatal(msg, e)
	}
	inbox, e := b.Inbox(Mailbox{ID: reply, Session: sender.ID, Agent: sender.Agent})
	if e != nil || len(inbox) != 1 || inbox[0].Body != "answer" {
		t.Fatal(inbox, e)
	}
	if d, e := b.MessageDelivery(reply); e != nil || d != "silent" {
		t.Fatal("stale notification", d, e)
	}
	pending, e := b.Send(m)
	if e != nil {
		t.Fatal(e)
	}
	if e = b.Unregister(target.Agent, target.ID); e != nil {
		t.Fatal(e)
	}
	if d, e := b.MessageDelivery(pending); e != nil || d != "silent" {
		t.Fatal("closed window", d, e)
	}
	if _, e = b.Send(m); e == nil {
		t.Fatal("wake after close")
	}
}
