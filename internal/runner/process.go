// Package runner launches one bounded process group per turn. No idle model processes.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxFrame      = 4 << 20
	maxAnswer     = 1 << 20
	maxDiagnostic = 8192
)

type Turn struct {
	OnStart                            func(int) func()
	Usage                              func(int64, int64)
	Quota                              func(int)
	TaskID                             string
	Progress                           func(string)
	Ephemeral                          bool
	Agent, Cwd, Prompt, Model, Session string
	Effort, Launch                     string
	Write                              bool
	Remember                           func(string) error
}

func Path(agent string) string {
	if p := os.Getenv("BRIDGE_" + strings.ToUpper(agent)); p != "" {
		return p
	}
	return agent
}

type taskContextKey struct{}
type guardKey struct{}

func Guard(ctx context.Context, f *os.File) context.Context {
	return context.WithValue(ctx, guardKey{}, f)
}

func Run(ctx context.Context, t Turn) (string, error) {
	ctx = context.WithValue(ctx, taskContextKey{}, t.TaskID)
	if t.Session != "" {
		remember := t.Remember
		t.Remember = func(id string) error {
			if id != t.Session {
				return errors.New("client returned another session")
			}
			return remember(id)
		}
	}
	if !t.Write {
		t.Launch = "read"
		t.Prompt = "只读分析，请勿编辑文件或执行有副作用的操作。\n" + t.Prompt
	} else if t.Launch == "" {
		t.Launch = "edit" // tasks queued before per-agent settings
	}
	if t.Ephemeral {
		t.Remember = func(string) error { return nil }
	}
	var result string
	var err error
	switch t.Agent {
	case "codex":
		result, err = codex(ctx, t)
	case "agy":
		result, err = agy(ctx, t)
	case "claude":
		result, err = claude(ctx, t)
	default:
		return "", errors.New("unsupported agent")
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s: %s", t.Agent, Clip(err.Error(), maxDiagnostic))
	}
	if len(result) > maxAnswer {
		return "", errors.New("answer exceeds 1 MiB")
	}
	if strings.TrimSpace(result) == "" {
		return "", errors.New("empty agent answer")
	}
	return result, nil
}

func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Fail closed on overflow for protocol data. For diagnostics only retain the prefix.
type capture struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (c *capture) Write(p []byte) (int, error) {
	n := min(c.limit-c.Len(), len(p))
	c.Buffer.Write(p[:n])
	if n < len(p) {
		c.overflow = true
	}
	return len(p), nil
}

// Do not expose bytes.Buffer.ReadFrom to os/exec's io.Copy.
func (c *capture) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{c}, r)
}

func command(ctx context.Context, dir, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	if f, _ := ctx.Value(guardKey{}).(*os.File); f != nil {
		cmd.ExtraFiles = []*os.File{f}
	}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "BRIDGE_TASK_ID", "PWD", "CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "ANTIGRAVITY_CONVERSATION_ID", "A2A_SERVER_TOKEN", "A2A_PRIVILEGED_WRITE_TOKEN", "A2A_AGENT_TOKEN", "BRIDGE_SESSION", "BRIDGE_FROM":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	if id, _ := ctx.Value(taskContextKey{}).(string); id != "" {
		cmd.Env = append(cmd.Env, "BRIDGE_TASK_ID="+id)
	}
	cmd.Env = append(cmd.Env, "PWD="+dir)
	return cmd
}
func diagnostic(err error, stderr *capture) error {
	if err == nil {
		return nil
	}
	if detail := strings.TrimSpace(stderr.String()); detail != "" {
		return fmt.Errorf("%w: %s", err, detail)
	}
	return err
}

// Verify uses an explicit local argv, never a shell supplied by a remote caller.
func Verify(ctx context.Context, cwd string, args []string) (string, error) {
	cmd := command(ctx, cwd, args[0], args[1:]...)
	log := &capture{limit: maxDiagnostic}
	cmd.Stdout, cmd.Stderr = log, log
	err := cmd.Run()
	return log.String(), err
}
