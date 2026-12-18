package cli

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const defaultLabel = "local.agent-bridge"
const marker = "<!-- managed by agent-bridge service -->"

type launchService struct {
	path, domain, config, label string
	run                         func(...string) error
}

func plan(bin, home, dir, path string, uid int) launchService {
	agents := filepath.Join(home, "Library", "LaunchAgents")
	label := serviceLabel(agents, bin)
	quote := func(v string) string { var b strings.Builder; xml.EscapeText(&b, []byte(v)); return b.String() }
	cfg := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
%s
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>serve</string><string>--addr</string><string>127.0.0.1:8766</string></array>
<key>EnvironmentVariables</key><dict><key>BRIDGE_HOME</key><string>%s</string><key>PATH</key><string>%s</string></dict>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ThrottleInterval</key><integer>10</integer>
</dict></plist>
`, marker, quote(label), quote(bin), quote(dir), quote(path))
	return launchService{path: filepath.Join(agents, label+".plist"), domain: fmt.Sprintf("gui/%d", uid), config: cfg, label: label}
}

// Retain an existing custom label only when its plist names this exact server.
// This is used only by the macOS service command, never on the task path.
func serviceLabel(dir, bin string) string {
	if runtime.GOOS != "darwin" {
		return defaultLabel
	}
	if _, err := os.Lstat(filepath.Join(dir, defaultLabel+".plist")); !os.IsNotExist(err) {
		return defaultLabel
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".agent-bridge.plist") {
			continue
		}
		raw, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "--", filepath.Join(dir, f.Name())).Output()
		var existing struct {
			Label            string
			ProgramArguments []string
		}
		if err != nil || json.Unmarshal(raw, &existing) != nil || existing.Label+".plist" != f.Name() {
			continue
		}
		args := existing.ProgramArguments
		if len(args) >= 2 && args[0] == bin && args[1] == "serve" {
			return existing.Label
		}
	}
	return defaultLabel
}

func (l launchService) apply(action string) error {
	name := l.domain + "/" + l.label
	if action == "status" {
		return l.run("print", name)
	}
	if action == "install" {
		if err := os.MkdirAll(filepath.Dir(l.path), 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(l.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return fmt.Errorf("cannot install without a free plist path: %w", err)
		}
		_, err = file.WriteString(l.config)
		end := file.Close()
		if err == nil {
			err = end
		}
		if err != nil {
			os.Remove(l.path)
			return err
		}
		return l.run("bootstrap", l.domain, l.path)
	}
	switch action {
	case "start":
		return l.run("bootstrap", l.domain, l.path)
	case "stop":
		return l.run("bootout", name)
	case "restart":
		return l.run("kickstart", "-k", name)
	case "uninstall":
		raw, e := os.ReadFile(l.path)
		if e != nil {
			return e
		}
		if !strings.Contains(string(raw), marker) {
			return errors.New("unmanaged plist, refusing removal")
		}
		if l.run("print", name) == nil {
			if e = l.run("bootout", name); e != nil {
				return e
			}
		}
		return os.Remove(l.path)
	}
	return errors.New("expected plan, install, start, stop, restart, status or uninstall")
}
func service(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("service requires one action")
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	bin, e := os.Executable()
	if e != nil {
		return e
	}
	dir, e := Home()
	if e != nil {
		return e
	}
	l := plan(bin, home, dir, os.Getenv("PATH"), os.Getuid())
	if args[0] == "plan" {
		fmt.Print(l.config)
		return nil
	}
	if runtime.GOOS != "darwin" {
		return errors.New("requires macOS launchd")
	}
	showStatus := args[0] == "status"
	l.run = func(args ...string) error {
		cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
		if args[0] != "print" || showStatus {
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		}
		return cmd.Run()
	}
	return l.apply(args[0])
}
