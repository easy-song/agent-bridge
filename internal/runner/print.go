package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func codexArgs(t Turn) []string {
	var args []string
	switch t.Launch {
	case "full":
		args = append(args, "--yolo")
	case "edit":
		args = append(args, "-s", "workspace-write")
	case "cli":
	default:
		args = append(args, "-s", "read-only")
	}
	if t.Effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(t.Effort))
	}
	args = append(args, "exec")
	if t.Session != "" {
		args = append(args, "resume")
	}
	args = append(args, "--json", "--skip-git-repo-check")
	if t.Ephemeral {
		args = append(args, "--ephemeral")
	}
	if t.Model != "" {
		args = append(args, "--model", t.Model)
	}
	args = append(args, "--")
	if t.Session != "" {
		args = append(args, t.Session)
	}
	return append(args, "-")
}

func codex(ctx context.Context, t Turn) (string, error) {
	cmd := command(ctx, t.Cwd, Path("codex"), codexArgs(t)...)
	cmd.Stdin = strings.NewReader(t.Prompt)
	log := &capture{limit: maxDiagnostic}
	cmd.Stderr = log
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
	// A child may inherit stdout and outlive its parent.
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	defer stop()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 8192), maxFrame)
	result, err := parseEvents(sc, t.Remember, t.Progress, t.Quota, t.Usage)
	if err != nil {
		cmd.Cancel()
	}
	waitErr := cmd.Wait()
	if err == nil {
		err = waitErr
	}
	return result, diagnostic(err, log)
}

func parseCodex(sc *bufio.Scanner, remember func(string) error) (string, error) {
	return parseEvents(sc, remember, nil, nil, nil)
}
func parseEvents(sc *bufio.Scanner, remember func(string) error, progress func(string), quota func(int), usage func(int64, int64)) (string, error) {
	var answer, lastError string
	var complete bool
	for sc.Scan() {
		var ev struct {
			Type    string
			Thread  string `json:"thread_id"`
			Item    struct{ Type, Text string }
			Message string
			Error   struct{ Message string }
		}
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return "", fmt.Errorf("invalid Codex event: %w", err)
		}
		if quota != nil {
			reportQuota(sc.Bytes(), quota)
		}
		if progress != nil {
			switch ev.Type {
			case "thread.started", "turn.started":
				progress("开始处理")
			case "item.started", "item.updated", "item.completed":
				stage := map[string]string{"command_execution": "执行命令", "file_change": "处理文件", "mcp_tool_call": "调用 MCP", "agent_message": "生成回复", "reasoning": "分析中"}[ev.Item.Type]
				if stage == "" {
					stage = "处理任务"
				}
				progress(stage)
			}
		}
		switch ev.Type {
		case "thread.started":
			if err := remember(ev.Thread); err != nil {
				return "", err
			}
		case "item.completed":
			if ev.Item.Type == "agent_message" {
				answer = ev.Item.Text
			}
		case "turn.completed":
			if usage != nil {
				reportUsage(sc.Bytes(), usage)
			}
			complete = true
		case "error":
			lastError = ev.Message
		case "turn.failed":
			if ev.Error.Message != "" {
				lastError = ev.Error.Message
			}
			return "", fmt.Errorf("turn failed: %s", lastError)
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if !complete {
		return "", fmt.Errorf("stream ended before turn.completed: %s", lastError)
	}
	return answer, nil
}

func claudeArgs(t Turn) []string {
	args := []string{"-p", "--output-format", "stream-json", "--verbose"}
	switch t.Launch {
	case "full":
		args = append(args, "--dangerously-skip-permissions")
	case "edit":
		args = append(args, "--permission-mode", "acceptEdits")
	case "cli":
	default:
		args = append(args, "--permission-mode", "plan")
	}
	if t.Effort != "" {
		args = append(args, "--effort", t.Effort)
	}
	if t.Ephemeral {
		args = append(args, "--no-session-persistence")
	}
	if t.Session != "" {
		args = append(args, "--resume", t.Session)
	}
	if t.Model != "" {
		args = append(args, "--model", t.Model)
	}
	return args
}

func claude(ctx context.Context, t Turn) (string, error) {
	cmd := command(ctx, t.Cwd, Path("claude"), claudeArgs(t)...)
	cmd.Stdin = strings.NewReader(t.Prompt)
	log := &capture{limit: maxDiagnostic}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		return "", err
	}
	if t.OnStart != nil {
		defer t.OnStart(cmd.Process.Pid)()
	}
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	defer stop()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 8192), maxFrame)
	var r struct {
		Session string `json:"session_id"`
		Result  string
		Subtype string
		Failed  bool `json:"is_error"`
	}
	found := false
	session := t.Session
	for sc.Scan() {
		var event struct {
			Type    string
			Session string `json:"session_id"`
		}
		if err = json.Unmarshal(sc.Bytes(), &event); err != nil {
			break
		}
		if t.Quota != nil {
			reportQuota(sc.Bytes(), t.Quota)
		}
		if event.Session != "" {
			if session != "" && session != event.Session {
				err = errors.New("unexpected Claude session")
				break
			}
			if session == "" {
				if err = t.Remember(event.Session); err != nil {
					break
				}
				session = event.Session
			}
		}
		switch event.Type {
		case "result", "":
			if t.Usage != nil {
				reportUsage(sc.Bytes(), t.Usage)
			}
			if err = json.Unmarshal(sc.Bytes(), &r); err == nil {
				found = true
			}
		case "assistant", "user", "tool_progress", "stream_event", "system":
			if t.Progress != nil {
				stage := "处理任务"
				if event.Type == "tool_progress" || event.Type == "user" {
					stage = "执行工具"
				}
				t.Progress(stage)
			}
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = sc.Err()
	}
	if err != nil {
		cmd.Cancel()
	}
	runErr := cmd.Wait()
	if err != nil {
		return "", diagnostic(err, log)
	}
	if r.Failed || strings.HasPrefix(r.Subtype, "error") {
		return "", fmt.Errorf("%s: %s", r.Subtype, r.Result)
	}
	if runErr != nil {
		return "", diagnostic(runErr, log)
	}
	if !found {
		return "", errors.New("Claude stream ended without result")
	}
	return r.Result, nil
}

// Count only actual usage fields reported for the completed turn.
// Provider totals and context window size are not inferred token counts.
func reportUsage(line []byte, report func(int64, int64)) {
	var e struct {
		Usage struct {
			Input     *int64 `json:"input_tokens"`
			Output    *int64 `json:"output_tokens"`
			InputACP  *int64 `json:"inputTokens"`
			OutputACP *int64 `json:"outputTokens"`
		}
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	in, out := e.Usage.Input, e.Usage.Output
	if in == nil && out == nil {
		in, out = e.Usage.InputACP, e.Usage.OutputACP
	}
	if in != nil && out != nil && *in >= 0 && *out >= 0 {
		report(*in, *out)
	}
}
