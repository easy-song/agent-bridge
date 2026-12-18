package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"agent-bridge/internal/board"
	"agent-bridge/internal/runner"
)

func execute(parent context.Context, b *board.Board, t board.Task) (out outcome) {
	out.id = t.ID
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
	if t.Spec.AutoResume {
		guard, e := executionGuard(ctx, b.Dir, t.ID)
		if e != nil {
			out.interrupted = true
			out.problem = e.Error()
			return
		}
		defer guard.Close()
		ctx = runner.Guard(ctx, guard)
	}
	if err := prepare(ctx, b, t); err != nil {
		out.problem = err.Error()
		out.interrupted = true
		return
	}
	if t.Spec.Restore != "" {
		out.answer = "检查点已恢复到 " + t.Cwd
		return
	}
	if t.Spec.CheckpointSeconds > 0 {
		finish := autoSnapshot(ctx, b, t)
		defer finish()
	}
	prompt := t.Spec.Prompt
	if t.Attempt > 1 && t.Session != "" && t.Error == "" {
		prompt = fmt.Sprintf("这是对同一任务的续接。当前配置 %s，模型 %s，强度 %s。已应用的切换无需重复。先核对原会话和工作区，只继续尚未完成的部分。原任务如下。\n", t.Spec.Profile, t.Spec.Model, t.Spec.Effort) + prompt
	}
	if t.Spec.DoneMarker != "" {
		prompt += "\n请按原要求核实完成条件，全部完成后在最后单独一行写 " + t.Spec.DoneMarker
	}
	if t.Spec.IsCheck() {
		if t.Spec.AutoFix {
			prompt += fmt.Sprintf("\n第 %d/%d 轮独立检查。请重新核对当前版本，不要依赖上轮结论。", t.Spec.Round, t.Spec.MaxRounds)
			if t.Spec.Note != "" {
				prompt += "\n本轮修复说明（仅作参考）：" + t.Spec.Note
			}
		}
		if t.Spec.Review {
			prompt += "\n进行只读 Code Review。按影响列出确有依据的问题、文件位置与验证建议。没有待修复问题才可通过。"
		} else {
			prompt += "\n独立复测，重新读取现场证据。列出实测步骤、结果和未验证项。"
		}
		prompt += "不要修改项目或执行有副作用的操作。发现问题判 FAIL，无法核实判 BLOCKED。最后单独一行写 VERDICT: PASS、VERDICT: FAIL 或 VERDICT: BLOCKED，只选一项。"
	}
	if t.Error != "" {
		prompt = "上一个执行器未能完成任务。请先核对现场，避免重复修改。以下信息仅供参考：\n" + runner.Clip(t.Error, 4096) + "\n请执行原任务：\n" + prompt
	}
	turns := 0
	if t.Flow != nil {
		turns = t.Flow.Turns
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
		if t.Spec.DoneMarker != "" {
			if turns >= t.Spec.MaxTurns {
				out.problem = "completion marker missing at turn limit"
				return
			}
			turns, err = b.NextTurn(t.ID)
			if err != nil {
				out.problem = err.Error()
				return
			}
		}
		turnCtx, report, stop := observe(ctx, b, t)
		var quota func(int)
		if t.Spec.QuotaThreshold > 0 {
			quota = func(n int) { _ = b.Quota(t.ID, n) }
		}
		turn := runner.Turn{Quota: quota, TaskID: t.ID, Progress: report, Ephemeral: t.Spec.Ephemeral, Agent: t.Agent, Cwd: t.Cwd, Prompt: prompt, Write: t.Write, Session: t.Session, Model: t.Spec.Model,
			Effort: t.Spec.Effort, Launch: t.Spec.Launch,
			Remember: func(s string) error {
				if err := b.Remember(t.ID, s); err != nil {
					return err
				}
				t.Session = s
				return nil
			}}
		var input, output int64
		reported := false
		turn.OnStart = func(pid int) func() {
			if err := b.BindProcess(t.ID, pid); err != nil {
				return func() {}
			}
			return func() { b.UnbindProcess(t.ID, pid) }
		}
		turn.Usage = func(in, out int64) { input, output, reported = in, out, true }
		start := time.Now()
		out.answer, err = runner.Run(turnCtx, turn)
		elapsed := time.Since(start).Milliseconds()
		cause := context.Cause(turnCtx)
		stop()
		_ = b.TrackTurn(t.ID, elapsed, input, output, reported)
		if cause == errIdle {
			out.problem = errIdle.Error()
			return
		}
		if err != nil && quotaError.MatchString(err.Error()) && len(t.Spec.QuotaFallback)+len(t.Spec.Fallback) > 0 {
			out.quota = true
			out.problem = "quota limit: " + runner.Clip(err.Error(), 1024)
			return
		}
		if err == nil && t.Spec.DoneMarker != "" {
			lines := strings.Split(strings.TrimSpace(out.answer), "\n")
			if strings.TrimSpace(lines[len(lines)-1]) != t.Spec.DoneMarker {
				if turns >= t.Spec.MaxTurns || t.Session == "" {
					out.problem = "completion marker missing, cannot continue"
					return
				}
				prompt = "请继续核对原要求并完成剩余工作。确认完成后最后单独一行写 " + t.Spec.DoneMarker
				i--
				continue
			}
		}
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
