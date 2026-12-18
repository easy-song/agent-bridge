package runner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Use the public CLI only. If a conversation is open, let its Stop hook
// continue in place; never manipulate a terminal or private API.
func AgyActive(ctx context.Context, session string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := command(ctx, "", Path("agy"), "conversations", "list", "--limit", "0")
	out := &capture{limit: maxFrame}
	cmd.Stdout = out
	if cmd.Run() != nil {
		return false
	}
	for _, line := range strings.Split(out.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == session {
			for _, s := range fields[1:] {
				if s == "active" || s == "idle" {
					return s == "active"
				}
			}
		}
	}
	return false
}

// A resumed owner never inherits the checker's permissions. Limit CLI-specific
// grants to querying results and submitting an already authorized recheck.
func wakeArgs(agent, session, text, mode string) ([]string, error) {
	var args []string
	switch agent {
	case "agy":
		args = []string{"--conversation", session, "--disable-slash-commands", "--output-format", "json"}
		switch mode {
		case "full":
			args = append(args, "--dangerously-skip-permissions")
		case "edit":
			args = append(args, "--mode", "accept-edits")
		case "read":
			args = append(args, "--mode", "plan")
		}
		if mode != "full" {
			args = append(args, "--settings", `{"permissions":{"allow":["mcp(agent_bridge/inbox)","mcp(agent_bridge/status)","mcp(agent_bridge/recheck)"]}}`)
		}
		args = append(args, "-p", text)
	case "claude":
		args = []string{"--resume", session, "--output-format", "json"}
		switch mode {
		case "full":
			args = append(args, "--dangerously-skip-permissions")
		case "edit":
			args = append(args, "--permission-mode", "acceptEdits")
		case "read":
			args = append(args, "--permission-mode", "plan")
		}
		if mode != "full" {
			args = append(args, "--allowedTools", "mcp__agent_bridge__inbox,mcp__agent_bridge__status,mcp__agent_bridge__recheck")
		}
		args = append(args, "-p", text)
	default:
		return nil, errors.New("unsupported callback client")
	}
	return args, nil
}

var ErrUnconfirmed = errors.New("callback acknowledgement unconfirmed")

func Wake(ctx context.Context, agent, dir, session, text, mode string) error {
	args, err := wakeArgs(agent, session, text, mode)
	if err != nil {
		return err
	}
	cmd := command(ctx, dir, Path(agent), args...)
	cmd.Env = append(cmd.Env, "BRIDGE_FROM="+agent, "BRIDGE_SESSION="+session)
	stdout := &capture{limit: maxFrame}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		return err
	}
	var r struct {
		Conversation string `json:"conversation_id"`
		Session      string `json:"session_id"`
		Status       string `json:"status"`
		Error        bool   `json:"is_error"`
		Response     string `json:"response"`
		Result       string `json:"result"`
	}
	if stdout.overflow || json.Unmarshal(stdout.Bytes(), &r) != nil {
		return ErrUnconfirmed
	}
	if agent == "agy" && r.Conversation == session && r.Status == "SUCCESS" && strings.TrimSpace(r.Response) != "" {
		return nil
	}
	if agent == "claude" && r.Session == session && !r.Error && strings.TrimSpace(r.Result) != "" {
		return nil
	}
	return ErrUnconfirmed
}
