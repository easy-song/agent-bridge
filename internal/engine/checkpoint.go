package engine

import (
	"agent-bridge/internal/board"
	"agent-bridge/internal/runner"
	"context"
	"time"
)

// Keep one stable reference per job. Replace it only after Git has written
// the complete new tree. An interrupted snapshot leaves the previous one intact.
func autoSnapshot(ctx context.Context, b *board.Board, t board.Task) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Duration(t.Spec.CheckpointSeconds) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				err := b.Space(t.Cwd)
				if err == nil {
					_, err = runner.Snapshot(ctx, t.Cwd, "refs/agent-bridge/"+t.ID+"/auto", false)
				}
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					b.RecordSnapshot(t.ID, "", runner.Clip(err.Error(), 512))
				} else {
					b.RecordSnapshot(t.ID, "auto", "")
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
