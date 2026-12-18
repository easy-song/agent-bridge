package cli

import (
	"agent-bridge/internal/api"
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

func workflow(ctx context.Context, s api.Service, cmd string, args []string) (any, error) {
	p := map[string]any{}
	f := flags(cmd)
	switch cmd {
	case "profiles":
		if len(args) > 1 {
			return nil, errors.New("profiles [agent]")
		}
		if len(args) > 0 {
			p["agent"] = args[0]
		}
	case "switch-profile":
		if len(args) >= 2 && args[len(args)-2] == "--reason" {
			p["reason"] = args[len(args)-1]
			args = args[:len(args)-2]
		}
		if len(args) < 1 || len(args) > 2 {
			return nil, errors.New("switch-profile [task_id] profile [--reason reason]")
		}
		if len(args) == 2 {
			p["task_id"] = args[0]
		}
		p["action"], p["profile"] = "switch_profile", args[len(args)-1]
		cmd = "control"
	case "pause", "continue", "switch-model":
		if len(args) == 0 || len(args) > 2 || ((cmd == "switch-model") != (len(args) == 2)) {
			return nil, errors.New("expected task id and, for switch-model, new model")
		}
		p["task_id"], p["action"] = args[0], cmd
		if cmd == "switch-model" {
			p["action"], p["model"] = "switch_model", args[1]
		}
		cmd = "control"
	case "quota":
		if len(args) != 1 && len(args) != 2 {
			return nil, errors.New("quota [task_id] remaining_percent")
		}
		if len(args) == 2 {
			p["task_id"] = args[0]
		}
		n, e := strconv.Atoi(args[len(args)-1])
		if e != nil {
			return nil, e
		}
		p["remaining_percent"] = n
	case "heartbeat", "match":
		id := f.String("session", "", "窗口编号")
		state := f.String("state", "online", "online / idle / busy / offline")
		skills := f.String("capabilities", "", "能力标签，逗号分隔")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		if *skills != "" {
			p["capabilities"] = csv(*skills)
		}
		if cmd == "heartbeat" {
			p["state"], p["session_id"] = *state, *id
		}
	case "history":
		agent := f.String("agent", s.From, "查询身份")
		id := f.String("session", "", "窗口编号")
		task := f.String("task-id", "", "关联任务")
		before := f.Int64("before", 0, "向前翻页")
		n := f.Int("limit", 30, "最多 200 条")
		if e := f.Parse(args); e != nil {
			return nil, e
		}
		p["agent"], p["session_id"], p["task_id"], p["before_id"], p["limit"] = *agent, *id, *task, *before, *n
	case "rollcall", "question":
		to := f.String("to", "", "目标 Agent")
		target := f.String("to-session", "", "目标窗口")
		source := f.String("session", s.Source, "发信窗口")
		task := f.String("task-id", "", "关联任务")
		notify := f.Bool("notify", false, "主动唤醒")
		wait := f.Int("wait", 60, "答复等待秒数")
		mid := f.Int64("message-id", 0, "继续等待已有问题")
		ttl := f.Int("ttl", 180, "点名截止秒数")
		poll := f.String("id", "", "查询点名结果")
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		text, e := content(f.Args())
		if e != nil {
			return nil, e
		}
		p["content"], p["notify"], p["from_session"] = text, *notify, *source
		if cmd == "rollcall" {
			p["ttl"], p["rollcall_id"] = *ttl, *poll
		} else {
			p["message_id"], p["to_agent"], p["to_session"], p["wait_seconds"], p["task_id"] = *mid, *to, *target, *wait, *task
		}
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return nil, e
	}
	return s.Call(ctx, cmd, raw)
}
