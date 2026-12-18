package api

import (
	"context"
	"errors"
	"regexp"

	"agent-bridge/internal/board"
	"agent-bridge/internal/engine"
	"agent-bridge/internal/runner"
)

type Checkpoint struct {
	ID     string `json:"checkpoint_id"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
	Task   string `json:"task_id"`
}

var checkpointID = regexp.MustCompile(`^cp-[a-f0-9]{24}$`)

func (s Service) Snapshot(ctx context.Context, id string, include bool) (Checkpoint, error) {
	var cp Checkpoint
	if !s.AllowWrite {
		return cp, errors.New("checkpoint requires --allow-write")
	}
	t, e := s.B.Get(id)
	if e != nil {
		return cp, e
	}
	if !t.Terminal() {
		return cp, errors.New("finish the task before saving the working copy")
	}
	if e = s.B.Space(t.Cwd); e != nil {
		return cp, e
	}
	cp.ID = board.ID("cp-")
	cp.Task = t.ID
	cp.Ref = "refs/agent-bridge/" + t.ID + "/" + cp.ID
	cp.Commit, e = runner.Snapshot(ctx, t.Cwd, cp.Ref, include)
	return cp, e
}

// Use the normal queue for the checkout so quotas, recovery, cancellation and
// guarded cleanup also apply to restored worktrees. No agent turn is started.
func (s Service) Restore(ctx context.Context, id, key string) (board.Summary, error) {
	var empty board.Summary
	if !s.AllowWrite || (key != "auto" && !checkpointID.MatchString(key)) {
		return empty, errors.New("restore requires --allow-write and a valid checkpoint_id")
	}
	t, e := s.B.Get(id)
	if e != nil {
		return empty, e
	}
	dir := t.Spec.Cwd
	rev, e := runner.Revision(ctx, dir, "refs/agent-bridge/"+t.ID+"/"+key)
	if e != nil {
		return empty, e
	}
	size, e := runner.CheckoutSize(ctx, dir, rev)
	if e != nil {
		return empty, e
	}
	jobs, e := s.B.Submit([]board.Spec{{Agent: t.Agent, From: s.From, Source: s.Source, Cwd: dir, Prompt: "恢复 Git 检查点 " + key, Worktree: rev, CheckoutBytes: size, Restore: key, Launch: "read"}})
	if e != nil {
		return empty, e
	}
	return jobs[0], engine.Kick(s.B)
}

type cleanupResult struct {
	ID     string `json:"task_id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

func (s Service) Cleanup(ctx context.Context, group string, ids []string, apply bool) ([]cleanupResult, error) {
	if !s.AllowWrite {
		return nil, errors.New("cleanup requires --allow-write")
	}
	if (group == "") == (len(ids) == 0) || len(ids) > 100 {
		return nil, errors.New("select one group or 1..100 task IDs")
	}
	if group != "" {
		tasks, e := s.B.List(board.Filter{Group: group, Limit: 100})
		if e != nil {
			return nil, e
		}
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		if len(ids) == 0 {
			return nil, errors.New("unknown group")
		}
	}
	results := []cleanupResult{}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := ctx.Err(); err != nil {
			return results, err
		}
		item := cleanupResult{ID: id, State: "eligible"}
		err := s.B.InspectTree(id, apply, func(t board.Task) error {
			if !apply {
				return runner.CheckClean(ctx, t.Cwd, t.Spec.Worktree)
			}
			return runner.Cleanup(ctx, t.Spec.Cwd, t.Cwd, t.Spec.Worktree)
		})
		if err != nil {
			item.State = "skipped"
			item.Reason = err.Error()
		} else if apply {
			item.State = "removed"
		}
		results = append(results, item)
	}
	return results, nil
}
