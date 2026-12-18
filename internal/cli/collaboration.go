package cli

import (
	"agent-bridge/internal/api"
	"context"
	"errors"
	"strconv"
)

func collaboration(ctx context.Context, s api.Service, cmd string, args []string) (any, error) {
	f := flags(cmd)
	switch cmd {
	case "progress":
		id := f.String("task-id", "", "默认当前任务")
		stage := f.String("stage", "主动汇报", "阶段")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		text, e := content(f.Args())
		if e != nil {
			return nil, e
		}
		return s.Report(*id, *stage, text)
	case "delivery":
		if len(args) == 1 {
			n, e := strconv.ParseInt(args[0], 10, 64)
			if e != nil {
				return nil, e
			}
			return s.B.MessageDelivery(n)
		}
	case "group-review":
		judge := f.String("judge", "", "分歧复核人")
		n := f.Int("quorum", 0, "最少通过人数")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		if f.NArg() == 1 {
			return s.GroupReview(ctx, f.Arg(0), *n, *judge)
		}
	case "checkpoint":
		all := f.Bool("include-untracked", false, "包含未忽略的新文件")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		if f.NArg() == 1 {
			return s.Snapshot(ctx, f.Arg(0), *all)
		}
	case "restore-checkpoint":
		if len(args) == 2 {
			return s.Restore(ctx, args[0], args[1])
		}
	case "cleanup-worktrees":
		group := f.String("group", "", "指定组号")
		apply := f.Bool("apply", false, "执行清理，默认仅预览")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		return s.Cleanup(ctx, *group, f.Args(), *apply)
	}
	return nil, errors.New("invalid arguments for " + cmd)
}
