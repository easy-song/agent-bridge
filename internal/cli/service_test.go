package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestServiceLifecycle(t *testing.T) {
	home := t.TempDir()
	l := plan("/tmp/a & b", home, filepath.Join(home, "state"), "/usr/bin", 501)
	var actions []string
	l.run = func(args ...string) error { actions = append(actions, args[0]); return nil }
	for _, action := range []string{"install", "status", "stop", "start", "restart", "uninstall"} {
		if e := l.apply(action); e != nil {
			t.Fatal(action, e)
		}
	}
	if !reflect.DeepEqual(actions, []string{"bootstrap", "print", "bootout", "bootstrap", "kickstart", "print", "bootout"}) {
		t.Fatal(actions)
	}
	if _, e := os.Stat(l.path); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if e := os.WriteFile(l.path, []byte("existing"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, action := range []string{"install", "uninstall"} {
		if l.apply(action) == nil {
			t.Fatal("changed unmanaged service")
		}
	}
	data, _ := os.ReadFile(l.path)
	if string(data) != "existing" {
		t.Fatal("lost original plist")
	}
}

func TestExistingLabelRequiresMatchingServer(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses plutil")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin", "agent-bridge")
	l := plan(bin, home, home, "/usr/bin", 501)
	if l.label != defaultLabel {
		t.Fatal(l.label)
	}
	dir := filepath.Dir(l.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	custom := "custom.agent-bridge"
	raw := strings.Replace(l.config, defaultLabel, custom, 1)
	if err := os.WriteFile(filepath.Join(dir, custom+".plist"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if got := serviceLabel(dir, bin); got != custom {
		t.Fatal(got)
	}
	if got := serviceLabel(dir, bin+"-other"); got != defaultLabel {
		t.Fatal(got)
	}
}
