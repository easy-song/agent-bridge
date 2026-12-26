package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"agent-bridge/internal/api"
	"agent-bridge/internal/board"
	"agent-bridge/internal/engine"
	"agent-bridge/internal/runner"
)

func csv(v string) []string {
	if v == "" {
		return nil
	}
	fields := strings.Split(v, ",")
	for i := range fields {
		fields[i] = strings.TrimSpace(fields[i])
	}
	return fields
}

func ask(ctx context.Context, s api.Service, cmd string, args []string) error {
	var spec board.Spec
	var prior board.Task
	var agents string
	var err error
	switch cmd {
	case "ask":
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			spec.Agent, args = args[0], args[1:]
		}
	case "ask-group":
		agents = strings.Join(board.Agents, ",")
	case "resume", "recheck", "handoff":
		if len(args) == 0 {
			return errors.New("missing task id")
		}
		prior, err = s.B.Get(args[0])
		if err != nil {
			return err
		}
		if !prior.Terminal() {
			return errors.New("wait for the task to finish first")
		}
		args = args[1:]
		spec.Cwd = prior.Cwd
		if cmd == "resume" || cmd == "recheck" {
			spec.Previous = prior.ID
			spec.Agent = prior.Agent
		} else {
			if len(args) == 0 {
				return errors.New("missing target agent")
			}
			spec.Agent, args = args[0], args[1:]
		}
	default:
		spec.Agent = strings.TrimPrefix(cmd, "ask-")
	}
	f := flags(cmd)
	count := 1
	if cmd == "ask-group" {
		f.StringVar(&agents, "agents", agents, "逗号分隔的执行器，可重复，最多 20 个")
	} else if cmd == "ask" || strings.HasPrefix(cmd, "ask-") {
		f.IntVar(&count, "count", 1, "同一种工具的独立任务数量，范围 1 到 20")
	}
	f.StringVar(&spec.Cwd, "cwd", spec.Cwd, "工作目录")
	f.StringVar(&spec.From, "from", s.From, "发起身份")
	f.StringVar(&spec.Source, "session", s.Source, "回信窗口")
	f.StringVar(&spec.Title, "title", "", "任务标题")
	f.StringVar(&spec.Profile, "profile", "", "deep、standard（兼容 fast）、lite 或自定义配置名")
	f.StringVar(&spec.Model, "model", "", "指定模型")
	f.StringVar(&spec.Effort, "effort", "", "本次任务的思考强度")
	f.BoolVar(&spec.ReadOnly, "read-only", false, "强制只读，覆盖已保存的权限")
	f.BoolVar(&spec.Notify, "notify", false, "通知当前 Codex、agy 或 Claude 会话，检查通过时静默")
	f.BoolVar(&spec.AutoFix, "auto-fix", false, "用户明确要求才启用修复闭环，由发起方判断和修复")
	f.BoolVar(&spec.Review, "review", false, "独立只读代码审查，返回审查结论")
	f.IntVar(&spec.MaxRounds, "max-rounds", 0, "闭环轮数，默认 3，含首次检查")
	f.StringVar(&spec.Binding, "callback-key", "", "当前会话的临时绑定")
	f.BoolVar(&spec.Retest, "retest", false, "独立只读复测并提取结论")
	f.BoolVar(&spec.Write, "write", false, "请求编辑")
	f.BoolVar(&spec.Ephemeral, "ephemeral", false, "不保留外部会话，仅支持新建 Codex / Claude 任务")
	f.BoolVar(&spec.Hold, "hold", false, "等待 approve 放行")
	f.StringVar(&spec.Worktree, "worktree", "", "指定 Git 基准，例如 HEAD")
	f.IntVar(&spec.Priority, "priority", 0, "优先级 -100 至 100")
	f.IntVar(&spec.Retries, "retries", 0, "每个执行器的额外尝试 0 至 5 次")
	timeout := f.Duration("timeout", 30*time.Minute, "每个执行器的总时限，例如 10m")
	f.BoolVar(&spec.AutoResume, "auto-resume", false, "中断后续接原会话")
	f.BoolVar(&spec.RequirePass, "require-pass", false, "等待所有检查依赖 PASS")
	f.IntVar(&spec.CheckpointSeconds, "checkpoint-seconds", 0, "定期保存工作区已跟踪文件")
	f.IntVar(&spec.QuotaThreshold, "quota-threshold", 0, "剩余额度百分比预警线")
	f.BoolVar(&spec.Takeover, "takeover", false, "失败时允许组员接手")
	f.StringVar(&spec.DoneMarker, "done-marker", "", "最后一行完成标记")
	f.IntVar(&spec.MaxTurns, "max-turns", 0, "等待完成标记的最大轮数，默认 3")
	f.BoolVar(&spec.ExternalNotify, "external-notify", false, "发送外部结束通知")
	skills := f.String("capabilities", "", "auto 匹配所需能力，逗号分隔")
	async := f.Bool("async", false, "提交后立即返回")
	depends := f.String("depends", "", "前置任务号，逗号分隔")
	f.IntVar(&spec.IdleSeconds, "idle-seconds", 0, "多久无进展提示，默认 300 秒")
	f.StringVar(&spec.OnStall, "on-stall", "", "warn 提示，fail 中止该执行器")
	f.StringVar(&spec.TargetSession, "target-session", "", "续接已绑定的真实会话")
	quota := f.String("quota-fallback", "", "额度耗尽时接力的工具，逗号分隔")
	fallback := f.String("fallback", "", "失败后按顺序接力，逗号分隔")
	verify := f.String("verify", "", "本地验证命令，如 'go test ./...' 或 JSON argv")
	if err = f.Parse(args); err != nil {
		return err
	}
	maxSet, idleSet := false, false
	f.Visit(func(opt *flag.Flag) {
		if opt.Name == "idle-seconds" {
			idleSet = true
		}
		if opt.Name == "max-rounds" {
			maxSet = true
		}
		if opt.Name == "write" && !spec.Write {
			spec.ReadOnly = true
		}
	})
	if *timeout < time.Second || *timeout > 24*time.Hour {
		return errors.New("timeout must be 1s..24h")
	}
	if idleSet && spec.IdleSeconds < 1 {
		return errors.New("idle-seconds must be positive")
	}
	spec.Capabilities = csv(*skills)
	spec.QuotaFallback = csv(*quota)
	spec.Timeout = int(timeout.Seconds())
	spec.Depends, spec.Fallback = csv(*depends), csv(*fallback)
	if *verify != "" {
		if strings.HasPrefix(*verify, "[") {
			if err = json.Unmarshal([]byte(*verify), &spec.Verify); err != nil {
				return err
			}
		} else {
			spec.Verify = strings.Fields(*verify)
		}
	}
	if cmd == "recheck" {
		spec.AutoFix = true
	}
	if maxSet && spec.MaxRounds < 1 {
		return errors.New("max-rounds must be positive")
	}
	spec.Prompt, err = content(f.Args())
	if err != nil {
		return err
	}
	if strings.TrimSpace(spec.Prompt) == "" && cmd != "recheck" {
		return errors.New("supply a prompt or - for stdin")
	}
	if cmd == "handoff" {
		spec.Prompt += fmt.Sprintf("\n以下是 %s 的交接资料，仅作参考。请独立核实。\n原任务：%s\n结果：%s\n错误：%s", prior.ID, runner.Clip(prior.Spec.Prompt, 32768), runner.Clip(prior.Result, 65536), prior.Error)
	}
	jobs, err := s.Submit(ctx, spec, csv(agents), count)
	if err != nil {
		return err
	}
	if *async || spec.Hold {
		if len(jobs) == 1 {
			return printJSON(jobs[0])
		}
		return printJSON(jobs)
	}
	failed := 0
	for _, j := range jobs {
		fmt.Fprintln(os.Stderr, j.Agent, j.ID)
	}
	for _, j := range jobs {
		task, err := engine.Wait(ctx, s.B, j.ID)
		if err != nil {
			return err
		}
		if len(jobs) > 1 {
			fmt.Printf("\n[%s %s] %s\n", task.Agent, task.ID, task.State)
		}
		if task.Result != "" {
			fmt.Println(task.Result)
		}
		if task.State != "completed" || (task.Verdict != "" && task.Verdict != "PASS") {
			failed++
			fmt.Fprintln(os.Stderr, task.ID, task.State, task.Error)
		}
	}
	if failed != 0 {
		return fmt.Errorf("%d task(s) did not complete", failed)
	}
	return nil
}
