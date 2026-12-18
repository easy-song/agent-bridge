package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"agent-bridge/internal/version"
)

type object = map[string]any
type peer struct {
	quota    func(int)
	progress func(string)
	in       *bufio.Scanner
	out      *json.Encoder
	next     int
	answer   strings.Builder
	session  string
}
type frame struct {
	ID     json.RawMessage `json:"id"`
	Method string
	Result json.RawMessage
	Error  *struct {
		Code    int
		Message string
	}
	Params struct {
		Session string `json:"sessionId"`
		Update  struct {
			Kind    string `json:"sessionUpdate"`
			Content json.RawMessage
		}
	}
}

func agyArgs(t Turn) []string {
	args := []string{"acp", "--stdio"}
	if t.Launch == "full" {
		args = append(args, "--dangerously-skip-permissions")
	}
	return args
}

func agy(ctx context.Context, t Turn) (string, error) {
	cmd := command(ctx, t.Cwd, Path("agy"), agyArgs(t)...)
	log := &capture{limit: maxDiagnostic}
	cmd.Stderr = log
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	if t.OnStart != nil {
		defer t.OnStart(cmd.Process.Pid)()
	}
	stop := context.AfterFunc(ctx, func() { stdout.Close(); stdin.Close() })
	defer stop()
	p := peer{quota: t.Quota, progress: t.Progress, in: bufio.NewScanner(stdout), out: json.NewEncoder(stdin)}
	p.in.Buffer(make([]byte, 8192), maxFrame)
	err = p.turn(t)
	// A successful RPC is the end of the turn. Never wait for an idle ACP server.
	stdin.Close()
	cmd.Cancel()
	cmd.Wait()
	return p.answer.String(), diagnostic(err, log)
}

func (p *peer) turn(t Turn) error {
	init, err := p.call("initialize", object{"protocolVersion": 1, "clientCapabilities": object{}, "clientInfo": object{"name": "agent-bridge", "version": version.Version}})
	if err != nil {
		return err
	}
	params := object{"cwd": t.Cwd, "mcpServers": []any{}}
	var opened json.RawMessage
	if t.Session == "" {
		opened, err = p.call("session/new", params)
	} else {
		params["sessionId"] = t.Session
		var caps struct {
			AgentCapabilities struct{ SessionCapabilities map[string]json.RawMessage }
		}
		if err = json.Unmarshal(init, &caps); err != nil {
			return err
		}
		_, canResume := caps.AgentCapabilities.SessionCapabilities["resume"]
		if canResume {
			opened, err = p.call("session/resume", params)
		}
		if !canResume || err != nil {
			opened, err = p.call("session/load", params)
		}
	}
	if err != nil {
		return err
	}
	var state struct {
		Session string `json:"sessionId"`
		Modes   struct {
			Current string `json:"currentModeId"`
		}
	}
	if err = json.Unmarshal(opened, &state); err != nil {
		return err
	}
	if state.Session == "" {
		state.Session = t.Session
	}
	if state.Session == "" || t.Session != "" && state.Session != t.Session {
		return errors.New("missing or mismatched ACP session")
	}
	p.session = state.Session
	if err = t.Remember(p.session); err != nil {
		return err
	}
	mode := ""
	switch t.Launch {
	case "edit":
		mode = "accept-edits"
	case "cli", "full":
	default:
		mode = "plan"
	}
	if mode != "" && state.Modes.Current != mode {
		if _, err = p.call("session/set_mode", object{"sessionId": p.session, "modeId": mode}); err != nil {
			return err
		}
	}
	if t.Model != "" {
		_, err = p.call("session/set_config_option", object{"sessionId": p.session, "configId": "model", "value": t.Model})
		if err != nil {
			if _, err = p.call("session/set_model", object{"sessionId": p.session, "modelId": t.Model}); err != nil {
				return err
			}
		}
	}
	if t.Effort != "" {
		if _, err = p.call("session/set_config_option", object{"sessionId": p.session, "configId": "thought_level", "value": t.Effort}); err != nil {
			return fmt.Errorf("agy thought_level %q: %w", t.Effort, err)
		}
	}
	res, err := p.call("session/prompt", object{"sessionId": p.session, "prompt": []object{{"type": "text", "text": t.Prompt}}})
	if err != nil {
		return err
	}
	var end struct{ StopReason string }
	if err = json.Unmarshal(res, &end); err != nil {
		return err
	}
	if t.Usage != nil {
		reportUsage(res, t.Usage)
	}
	if end.StopReason != "end_turn" {
		return fmt.Errorf("unexpected ACP stop reason %q", end.StopReason)
	}
	return nil
}

func (p *peer) call(method string, params object) (json.RawMessage, error) {
	p.next++
	if err := p.out.Encode(object{"id": p.next, "jsonrpc": "2.0", "method": method, "params": params}); err != nil {
		return nil, err
	}
	for p.in.Scan() {
		var f frame
		if err := json.Unmarshal(p.in.Bytes(), &f); err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		switch {
		case f.Method != "" && len(f.ID) > 0:
			if err := p.reply(f); err != nil {
				return nil, err
			}
		case f.Method == "session/update" && method == "session/prompt":
			if f.Params.Session != "" && f.Params.Session != p.session {
				continue
			}
			if p.quota != nil {
				reportQuota(p.in.Bytes(), p.quota)
			}
			u := f.Params.Update
			if p.progress != nil {
				switch u.Kind {
				case "tool_call", "tool_call_update":
					p.progress("执行工具")
				case "agent_message_chunk":
					p.progress("生成回复")
				case "agent_thought_chunk", "plan":
					p.progress("分析中")
				}
			}
			// ACP tool events can carry an array of content blocks. Decode
			// only assistant messages so tool output cannot enter the answer.
			if u.Kind == "agent_message_chunk" {
				var content struct{ Type, Text string }
				if err := json.Unmarshal(u.Content, &content); err != nil {
					return nil, fmt.Errorf("invalid ACP message: %w", err)
				}
				if content.Type == "text" {
					if p.answer.Len()+len(content.Text) > maxAnswer {
						return nil, errors.New("ACP response exceeds 1 MiB")
					}
					p.answer.WriteString(content.Text)
				}
			}
		case f.Method == "" && string(f.ID) == strconv.Itoa(p.next):
			if f.Error != nil {
				if f.Error.Code == 429 {
					return nil, fmt.Errorf("%s: 429 too many requests: %s", method, f.Error.Message)
				}
				return nil, fmt.Errorf("%s (%d): %s", method, f.Error.Code, f.Error.Message)
			}
			return f.Result, nil
		}
	}
	if err := p.in.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%s: %w", method, io.ErrUnexpectedEOF)
}

// Reverse requests may use strings even while our own ids are numeric.
func (p *peer) reply(f frame) error {
	resp := object{"jsonrpc": "2.0", "id": f.ID}
	if f.Method == "session/request_permission" {
		resp["result"] = object{"outcome": object{"outcome": "cancelled"}}
	} else {
		resp["error"] = object{"code": -32601, "message": "method not supported"}
	}
	return p.out.Encode(resp)
}
