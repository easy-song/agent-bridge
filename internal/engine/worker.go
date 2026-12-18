// Package engine drains the local queue on demand. The only persistent state is SQLite.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"agent-bridge/internal/board"
)

func lock(dir, name string, how int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|how); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// An inherited flock fences an orphaned client after worker loss. Reuse
// a bounded number of files and never signal a process guessed from a stale PID.
func executionGuard(ctx context.Context, dir, id string) (*os.File, error) {
	return notificationLock(ctx, dir, "execution-"+id[len(id)-4:]+".lock")
}

// A short gate protects the gap between the last empty claim and releasing
// ownership. A submitter either wakes the old worker or creates the next one.
func Kick(b *board.Board) error {
	gate, err := lock(b.Dir, "start.lock", 0)
	if err != nil {
		return err
	}
	defer gate.Close()
	owner, err := lock(b.Dir, "worker.lock", syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer owner.Close()
	if err = b.RecoverExternal(); err != nil {
		return err
	}
	if err = b.RecoverNotices(); err != nil {
		return err
	}
	pending, err := b.NeedsWorker()
	if err != nil || !pending {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "_worker")
	cmd.Dir = b.Dir
	cmd.Env = append(os.Environ(), "BRIDGE_HOME="+b.Dir)
	cmd.ExtraFiles = []*os.File{owner}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		return err
	}
	// Reap it when the parent is a long-lived MCP or HTTP host.
	go cmd.Wait()
	return nil
}

type running struct {
	dir    string
	cancel context.CancelCauseFunc
}
type outcome struct {
	id, answer, problem string
	interrupted, quota  bool
}

func Worker(ctx context.Context, b *board.Board) error {
	owner := os.NewFile(3, "worker.lock")
	if owner == nil {
		return errors.New("missing worker lock")
	}
	defer owner.Close()
	info, err := owner.Stat()
	expected, e := os.Stat(filepath.Join(b.Dir, "worker.lock"))
	if err != nil || e != nil || !os.SameFile(info, expected) {
		return errors.New("invalid worker lock")
	}
	syscall.CloseOnExec(3)
	if err = syscall.Flock(3, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if err = b.Recover(); err != nil {
		return err
	}
	var callbacks sync.WaitGroup
	defer callbacks.Wait()
	externalSlot := make(chan struct{}, 1)
	// Queue notifications instead of dropping bursts as "busy".
	slots := make(chan struct{}, 4)
	active := map[string]running{}
	done := make(chan outcome, board.MaxParallel)
	defer func() {
		for _, r := range active {
			r.cancel(errors.New("worker exiting"))
		}
		for range active {
			<-done
		}
	}()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		changes, err := b.Changes()
		if err != nil {
			return err
		}
		for id, r := range active {
			alive, err := b.Active(id)
			if err != nil {
				return err
			}
			if !alive {
				r.cancel(context.Canceled)
			}
		}
		if ctx.Err() == nil {
			for {
				t, err := claim(b, owner, len(active) == 0)
				if err != nil {
					return err
				}
				if t.ID == "" {
					break
				}
				taskCtx, cancel := context.WithCancelCause(ctx)
				active[t.ID] = running{t.Spec.Cwd, cancel}
				go func() { done <- execute(taskCtx, b, t) }()
			}
		}
		if err := dispatchResults(ctx, b, &callbacks, slots); err != nil {
			return err
		}
		if len(active) == 0 {
			callbacks.Add(1)
			go func() { defer callbacks.Done(); drainExternal(ctx, b) }()
			return nil
		}
		select {
		case externalSlot <- struct{}{}:
			callbacks.Add(1)
			go func() { defer callbacks.Done(); defer func() { <-externalSlot }(); drainExternal(ctx, b) }()
		default:
		}
		select {
		case out := <-done:
			active[out.id].cancel(nil)
			delete(active, out.id)
			if err = b.Finish(out.id, out.answer, out.problem, out.interrupted, out.quota); err != nil {
				return err
			}
		case <-changes:
		case <-tick.C:
			diskErr := b.Space(b.Dir)
			for _, r := range active {
				if diskErr != nil {
					r.cancel(diskErr)
				} else if err = b.Space(r.dir); err != nil {
					r.cancel(err)
				}
			}
		}
	}
}

func claim(b *board.Board, owner *os.File, idle bool) (board.Task, error) {
	if !idle {
		return b.Claim()
	}
	gate, err := lock(b.Dir, "start.lock", 0)
	if err != nil {
		return board.Task{}, err
	}
	defer gate.Close()
	t, err := b.Claim()
	if t.ID == "" {
		if e := syscall.Flock(int(owner.Fd()), syscall.LOCK_UN); e != nil {
			return t, fmt.Errorf("unlock: %w", e)
		}
	}
	return t, err
}

// Wait also repairs a lost worker while a caller is actively waiting. No timers
// run in a CLI that is idle, and held tasks do not start background workers.
func Wait(ctx context.Context, b *board.Board, id string) (board.Task, error) {
	for {
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		t, err := b.Wait(bounded, id)
		cancel()
		if ctx.Err() != nil {
			return t, ctx.Err()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return t, err
		}
		t, err = b.Get(id)
		if err != nil || t.Terminal() {
			return t, err
		}
		if t.State != "held" {
			if err = Kick(b); err != nil {
				return t, err
			}
		}
	}
}
