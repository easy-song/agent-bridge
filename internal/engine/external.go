package engine

import (
	"agent-bridge/internal/board"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Endpoint and command come only from a private host file, never a task.
type externalConfig struct {
	Webhook string   `json:"webhook"`
	Command []string `json:"command"`
	Token   string   `json:"token"`
}

func external(ctx context.Context, dir string, event board.ExternalEvent) string {
	file := filepath.Join(dir, "external.json")
	stat, err := os.Lstat(file)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 || stat.Size() > 65536 {
		return "not_configured"
	}
	raw, err := os.ReadFile(file)
	var cfg externalConfig
	if err != nil || json.Unmarshal(raw, &cfg) != nil || (len(cfg.Command) > 0) == (cfg.Webhook != "") {
		return "invalid_config"
	}
	payload, _ := json.Marshal(event)
	var endpoint *url.URL
	if cfg.Webhook != "" {
		endpoint, err = url.Parse(cfg.Webhook)
		if err != nil || endpoint.Host == "" || endpoint.User != nil || !(endpoint.Scheme == "https" || endpoint.Scheme == "http" && net.ParseIP(endpoint.Hostname()).IsLoopback()) {
			return "invalid_config"
		}
	} else if !filepath.IsAbs(cfg.Command[0]) {
		return "invalid_config"
	}
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return "failed"
			case <-time.After(time.Duration(i) * time.Second):
			}
		}
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		if endpoint != nil {
			req, e := http.NewRequestWithContext(c, "POST", endpoint.String(), bytes.NewReader(payload))
			if e != nil {
				cancel()
				return "invalid_config"
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", event.Task)
			if cfg.Token != "" {
				req.Header.Set("Authorization", "Bearer "+cfg.Token)
			}
			client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, e := client.Do(req)
			if e == nil {
				io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				resp.Body.Close()
				cancel()
				if resp.StatusCode/100 == 2 {
					return "delivered"
				}
				if resp.StatusCode < 500 && resp.StatusCode != 429 {
					return "failed"
				}
				continue
			}
			err = e
		} else {
			cmd := exec.CommandContext(c, cfg.Command[0], cfg.Command[1:]...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
			cmd.Stdin = bytes.NewReader(payload)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			err = cmd.Run()
		}
		expired := c.Err() != nil || errors.Is(err, context.DeadlineExceeded)
		cancel()
		if expired {
			return "unconfirmed"
		}
		if err == nil {
			return "delivered"
		}
	}
	return "failed"
}
func drainExternal(ctx context.Context, b *board.Board) {
	for ctx.Err() == nil {
		event, err := b.ClaimExternal()
		if err != nil || event.Task == "" {
			return
		}
		if b.EndExternal(event.Task, external(ctx, b.Dir, event)) != nil {
			return
		}
	}
}

// Check only the local scheduler lock. No CLI or model runs on an idle tick.
func Supervise(ctx context.Context, b *board.Board) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if pending, e := b.NeedsWorker(); e == nil && pending {
			_ = Kick(b)
		}
	}
}
