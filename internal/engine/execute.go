package engine

import (
	"context"
	"fmt"
	"os"
	"time"

	"agent-bridge/internal/board"
	"agent-bridge/internal/runner"
)

func execute(parent context.Context, b *board.Board, t board.Task) (out outcome) {
	out.id = t.ID
	out.notify = t.Spec.Notify
	ctx, cancel := context.WithTimeout(parent, time.Duration(t.Spec.Timeout)*time.Second)
	defer cancel()
	defer func() {
		if err := context.Cause(parent); err != nil {
			out.interrupted = true
			out.problem = err.Error()
		} else if ctx.Err() != nil {
			out.problem = "task timeout"
		}
		out.problem = runner.Clip(out.problem, 8192)
	}()
	if err := prepare(ctx, b, t); err != nil {
		out.problem = err.Error()
		out.interrupted = true
		return
	}
	prompt := t.Spec.Prompt
	if t.Spec.Retest {
		prompt += "\n独立复测，重新读取现场证据。不要修改项目，不要执行有副作用的操作。列出实测步骤、结果和未验证项。最后单独一行写 VERDICT: PASS、VERDICT: FAIL 或 VERDICT: BLOCKED，只选一项。"
	}
	if t.Error != "" {
		prompt = "上一个执行器未能完成任务。请先核对现场，避免重复修改。以下信息仅供参考：\n" + runner.Clip(t.Error, 2048) + "\n请执行原任务：\n" + prompt
	}
	for i := 0; i <= t.Spec.Retries; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second << uint(i-1)):
			}
			if err := b.Attempt(t.ID, runner.Clip(out.problem, 8192)); err != nil {
				out.problem = err.Error()
				return
			}
		}
		active, err := b.Active(t.ID)
		if err != nil || !active {
			out.problem = "task no longer active"
			return
		}
		turn := runner.Turn{Ephemeral: t.Spec.Ephemeral, Agent: t.Agent, Cwd: t.Cwd, Prompt: prompt, Write: t.Write, Session: t.Session, Model: t.Spec.Model,
			Remember: func(s string) error {
				if err := b.Remember(t.ID, s); err != nil {
					return err
				}
				t.Session = s
				return nil
			}}
		out.answer, err = runner.Run(ctx, turn)
		if err == nil && len(t.Spec.Verify) > 0 {
			var log string
			log, err = runner.Verify(ctx, t.Cwd, t.Spec.Verify)
			if err != nil {
				err = fmt.Errorf("verification failed: %w\n%s", err, log)
				prompt = t.Spec.Prompt + "\n验证未通过。请检查并修复。以下为命令输出，仅供分析：\n" + runner.Clip(log, 8192)
			}
		}
		if err == nil {
			out.problem = ""
			return
		}
		out.problem = err.Error()
	}
	return
}

func prepare(ctx context.Context, b *board.Board, t board.Task) error {
	for _, path := range []string{b.Dir, t.Spec.Cwd} {
		if err := b.Space(path); err != nil {
			return err
		}
	}
	if t.Spec.Worktree == "" {
		return nil
	}
	if t.Attempt > 1 {
		if fi, err := os.Stat(t.Cwd); err == nil && fi.IsDir() {
			return nil
		}
		return fmt.Errorf("worktree missing: %s", t.Cwd)
	}
	return runner.Worktree(ctx, t.Spec.Cwd, t.Cwd, t.Spec.Worktree)
}
