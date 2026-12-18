package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agent-bridge/internal/api"
	"agent-bridge/internal/board"
	"agent-bridge/internal/engine"
	"agent-bridge/internal/runner"
	"agent-bridge/internal/version"
	"agent-bridge/internal/web"
)

const usage = `agent-bridge · 本机协作 ` + version.Version + `
  cards                              检查 codex / agy / claude
  ask <agent> [选项] "任务"           默认只读并等待，--async 后台执行，--count 1..20
  ask-group --agents codex,agy "任务"  并行委派，默认三种工具
  resume <任务号> [选项] "新要求"      续接原会话
  handoff <任务号> <agent> "要求"     将已结束的任务交给另一执行器
  status [任务号] [--state 状态]      任务详情或列表，支持 --mine 和 --group
  wait <任务号>                      等待结果
  approve|cancel <任务号>            放行或取消
  recover                            标记中断并继续排队任务
  cleanup-worktree <任务号>           仅移除干净、HEAD 未变的专用工作树
  pool [set total|codex|agy|claude N] 查看或调整并发，三种工具共享 20 个名额
  send --to agy "内容"                支持 --from --session --to-session --reply-to
  inbox [--peek] [--wait 30s] [agent] 读取结果和未读消息
  session register|list|close         管理窗口
  coord status|claim|renew|handoff|release  管理协调租约
  watch [--after 序号]                实时事件 JSONL
  storage | gc                       磁盘统计或按策略回收
  mcp [--agent codex] [--allow-write] MCP stdio
  serve [--addr 127.0.0.1:8766]       本地看板和带令牌的 JSON-RPC
  <子命令> --help                     更多选项
`

func Home() (string, error) {
	if path := os.Getenv("BRIDGE_HOME"); path != "" {
		return filepath.Abs(path)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "agent-bridge"), err
}
func flags(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ContinueOnError) }
func printJSON(v any) error           { return json.NewEncoder(os.Stdout).Encode(v) }

func Run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version", "--version":
		fmt.Println("agent-bridge", version.Version)
		return nil
	case "cards", "doctor":
		return printJSON(api.Cards())
	}
	dir, err := Home()
	if err != nil {
		return err
	}
	b, err := board.Open(dir)
	if err != nil {
		return err
	}
	defer b.Close()
	from, session := api.Identity()
	s := api.Service{B: b, From: from, Source: session, AllowWrite: true}
	switch cmd {
	case "_worker":
		return engine.Worker(ctx, b)
	case "mcp", "serve", "serve-a2a":
		f := flags(cmd)
		f.BoolVar(&s.AllowWrite, "allow-write", false, "允许请求编辑工作目录")
		f.StringVar(&s.From, "agent", from, "默认发起者")
		f.StringVar(&s.Source, "session", session, "回信窗口编号")
		addr := "127.0.0.1:8766"
		if cmd != "mcp" {
			f.StringVar(&addr, "addr", addr, "本机监听地址")
		}
		if err = f.Parse(rest); err != nil {
			return err
		}
		if !board.Person(s.From) || f.NArg() != 0 {
			return errors.New("invalid agent or arguments")
		}
		if cmd == "mcp" {
			// The client normally closes stdin. Also unblock reads on termination.
			stop := context.AfterFunc(ctx, func() { os.Stdin.Close() })
			defer stop()
			return s.MCP(ctx, os.Stdin, os.Stdout)
		}
		return web.Serve(ctx, s, addr)
	case "watch":
		return watch(ctx, b, rest)
	case "ask", "ask-group", "ask-codex", "ask-agy", "ask-claude", "resume", "handoff":
		return ask(ctx, s, cmd, rest)
	}
	result, err := dispatch(ctx, s, cmd, rest)
	if err != nil {
		return err
	}
	return printJSON(result)
}

func dispatch(ctx context.Context, s api.Service, cmd string, args []string) (any, error) {
	b := s.B
	switch cmd {
	case "status", "queue":
		f := flags(cmd)
		var q board.Filter
		id := f.String("task-id", "", "查看单个任务")
		mine := f.Bool("mine", false, "只看我发起的")
		f.StringVar(&q.Agent, "agent", "", "执行器")
		f.StringVar(&q.From, "from", "", "发起者")
		f.StringVar(&q.State, "state", "", "状态")
		f.StringVar(&q.Group, "group", "", "组号")
		f.IntVar(&q.Limit, "limit", 30, "最多 200 条")
		if cmd == "queue" && len(args) > 0 && args[0] == "status" {
			args = args[1:]
		}
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		if *mine {
			q.From = s.From
		}
		if f.NArg() > 1 {
			return nil, errors.New("expected at most one id")
		}
		if f.NArg() == 1 {
			*id = f.Arg(0)
		}
		if *id != "" {
			return b.Get(*id)
		}
		if cmd == "queue" && q.State == "" {
			q.State = "queued"
		}
		return b.List(q)
	case "wait", "approve", "cancel", "cleanup-worktree":
		if len(args) != 1 {
			return nil, fmt.Errorf("%s requires a task id", cmd)
		}
		id := args[0]
		if cmd == "wait" {
			return engine.Wait(ctx, b, id)
		}
		if cmd == "cleanup-worktree" {
			return "removed", b.Cleanup(id, func(t board.Task) error {
				return runner.Cleanup(ctx, t.Spec.Cwd, t.Cwd, t.Spec.Worktree)
			})
		}
		return s.Action(id, cmd)
	case "pool":
		if len(args) == 3 && args[0] == "set" {
			n, err := strconv.Atoi(args[2])
			if err != nil {
				return nil, err
			}
			if err = b.Capacity(args[1], n); err != nil {
				return nil, err
			}
			if err = engine.Kick(b); err != nil {
				return nil, err
			}
		} else if len(args) != 0 && (len(args) != 1 || args[0] != "status") {
			return nil, fmt.Errorf("pool [set <agent|total> <1..%d>]", board.MaxParallel)
		}
		return b.Pool()
	case "recover":
		return "recovery requested", engine.Kick(b)
	case "gc", "storage":
		if cmd == "gc" {
			if err := b.GC(); err != nil {
				return nil, err
			}
		}
		return b.Storage()
	case "inbox", "send", "session", "coord":
		return messages(ctx, s, cmd, args)
	}
	return nil, fmt.Errorf("unknown command %q; see agent-bridge help", cmd)
}

func watch(ctx context.Context, b *board.Board, args []string) error {
	f := flags("watch")
	seq := f.Int64("after", -1, "从序号之后开始，默认从现在开始")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *seq < 0 {
		v, err := b.Latest()
		if err != nil {
			return err
		}
		*seq = v
	}
	for {
		var events []board.Event
		err := b.Await(ctx, func() (bool, error) { var e error; events, e = b.Events(*seq); return len(events) > 0, e })
		if err != nil {
			return err
		}
		for _, ev := range events {
			if err = printJSON(ev); err != nil {
				return err
			}
			*seq = ev.Seq
		}
	}
}

func content(args []string) (string, error) {
	text := strings.Join(args, " ")
	if text != "-" {
		return text, nil
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, (256<<10)+1))
	return string(raw), err
}

func messages(ctx context.Context, s api.Service, cmd string, args []string) (any, error) {
	f := flags(cmd)
	b := s.B
	who, source := s.From, s.Source
	f.StringVar(&source, "session", source, "窗口编号")
	action := ""
	if cmd == "coord" || cmd == "session" {
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			action, args = args[0], args[1:]
		}
	}
	if cmd == "send" {
		f.StringVar(&who, "from", who, "发信人")
		var m board.Letter
		f.StringVar(&m.To, "to", "", "收件人")
		f.StringVar(&m.Target, "to-session", "", "目标窗口")
		f.StringVar(&m.Task, "task-id", "", "关联任务")
		f.Int64Var(&m.Reply, "reply-to", 0, "回复消息编号")
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		body, err := content(f.Args())
		if err != nil {
			return nil, err
		}
		m.From, m.Source, m.Body = who, source, body
		id, err := b.Send(m)
		return map[string]int64{"message_id": id}, err
	}
	f.StringVar(&who, "agent", who, "身份")
	switch cmd {
	case "inbox":
		peek := f.Bool("peek", false, "不标已读")
		wait := f.Duration("wait", 0, "等待时间")
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		if f.NArg() > 0 {
			who = f.Arg(0)
		}
		box := board.Mailbox{Agent: who, Session: source, Peek: *peek}
		if *wait <= 0 {
			return b.Inbox(box)
		}
		ctx, cancel := context.WithTimeout(ctx, *wait)
		defer cancel()
		ms, err := b.WaitMail(ctx, box)
		if errors.Is(err, context.DeadlineExceeded) {
			return []board.Message{}, nil
		}
		return ms, err
	case "session":
		name := f.String("name", "", "窗口名称")
		cwd := f.String("cwd", ".", "目录")
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		switch action {
		case "list", "":
			return b.Sessions()
		case "register":
			return b.Register(board.Session{Agent: who, ID: source, Name: *name, Cwd: *cwd})
		case "close":
			return true, b.Unregister(who, source)
		}
	case "coord":
		term := f.Int64("term", 0, "预期任期")
		ttl := f.Duration("ttl", 180*time.Second, "租期")
		to := f.String("to", "", "交接目标")
		if err := f.Parse(args); err != nil {
			return nil, err
		}
		return b.Coordinate(board.CoordRequest{Agent: who, Action: action, Term: *term, To: *to, TTL: int(ttl.Seconds())})
	}
	return nil, errors.New("unknown action")
}
