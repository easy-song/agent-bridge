package engine

import (
	"context"
	"errors"
	"regexp"
	"time"

	"agent-bridge/internal/board"
)

// Only classify CLI errors, never a normal response or verification log.
var quotaError = regexp.MustCompile(`(?i)\b(usage[ _-]limit[ _-](reached|exceeded)|rate[ _-]?limit(ed|[ _-]exceeded|[ _-]error)?|insufficient_quota|resource[ _-]?exhausted|quota[ _-](exhausted|exceeded)|out of credits|you.ve hit your (usage )?limit|429 too many requests)\b|额度(不足|耗尽)`)
var errIdle = errors.New("no task progress within idle timeout")

func observe(parent context.Context, b *board.Board, t board.Task) (context.Context, func(string), func()) {
	ctx, cancel := context.WithCancelCause(parent)
	idle := time.Duration(t.Spec.IdleSeconds) * time.Second
	if idle <= 0 {
		idle = 5 * time.Minute
	}
	var last time.Time
	b.Progress(t.ID, "启动执行器", "")
	// Persist stage labels, never raw tool input or thoughts.
	report := func(stage string) {
		if time.Since(last) < min(time.Second, idle/4) {
			return
		}
		last = time.Now()
		b.Progress(t.ID, stage, "")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(idle)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			next := idle
			p, e := b.Activity(t.ID)
			if e == nil && p != nil && !p.Stalled {
				next = idle - time.Since(time.UnixMilli(p.Stamp))
				if next <= 0 {
					if !b.Waiting(t.ID) && b.MarkStalled(t.ID, p.Stamp) == nil && t.Spec.OnStall == "fail" {
						cancel(errIdle)
						return
					}
					next = idle
				}
			}
			timer.Reset(next)
		}
	}()
	return ctx, report, func() { cancel(nil); <-done }
}
