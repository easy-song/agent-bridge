package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func codex(ctx context.Context, t Turn) (string, error) {
	mode := "read-only"
	if t.Write {
		mode = "workspace-write"
	}
	args := []string{"-s", mode, "exec"}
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
	args = append(args, "-")
	cmd := command(ctx, t.Cwd, Path("codex"), args...)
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
	// A child may inherit stdout and outlive its parent.
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	defer stop()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 8192), maxFrame)
	result, err := parseCodex(sc, t.Remember)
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

func claude(ctx context.Context, t Turn) (string, error) {
	mode := "plan"
	if t.Write {
		mode = "acceptEdits"
	}
	args := []string{"-p", "--output-format", "json", "--permission-mode", mode}
	if t.Ephemeral {
		args = append(args, "--no-session-persistence")
	}
	if t.Session != "" {
		args = append(args, "--resume", t.Session)
	}
	if t.Model != "" {
		args = append(args, "--model", t.Model)
	}
	cmd := command(ctx, t.Cwd, Path("claude"), args...)
	cmd.Stdin = strings.NewReader(t.Prompt)
	out, log := &capture{limit: maxFrame}, &capture{limit: maxDiagnostic}
	cmd.Stdout, cmd.Stderr = out, log
	runErr := cmd.Run()
	if out.overflow {
		return "", errors.New("Claude response exceeds 4 MiB")
	}
	var r struct {
		Session string `json:"session_id"`
		Result  string
		Subtype string
		Failed  bool `json:"is_error"`
	}
	err := json.Unmarshal(out.Bytes(), &r)
	if err == nil && r.Session != "" {
		if e := t.Remember(r.Session); e != nil {
			return "", e
		}
	}
	if r.Failed || strings.HasPrefix(r.Subtype, "error") {
		return "", fmt.Errorf("%s: %s", r.Subtype, r.Result)
	}
	if runErr != nil {
		return "", diagnostic(runErr, log)
	}
	if err != nil {
		return "", fmt.Errorf("invalid Claude JSON: %w", err)
	}
	return r.Result, nil
}
