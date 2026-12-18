package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func linkedRepo(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	linked := filepath.Join(t.TempDir(), "linked")
	run := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if o, e := c.CombinedOutput(); e != nil {
			t.Fatal(string(o), e)
		}
	}
	run("init")
	run("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-m", "initial")
	run("worktree", "add", "--detach", linked, "HEAD")
	return dir, linked
}

func TestRepositoryLockSharedAcrossWorktrees(t *testing.T) {
	dir, linked := linkedRepo(t)
	err := withRepoLock(context.Background(), dir, func() error {
		wait, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
		defer cancel()
		e := withRepoLock(wait, linked, func() error { t.Fatal("lock not shared"); return nil })
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Fatal(e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = withRepoLock(context.Background(), linked, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentWorktreeAddAndCleanup(t *testing.T) {
	dir, linked := linkedRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rev, err := Revision(ctx, dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	const pairs = 6
	for i := 0; i < pairs; i++ {
		if err := Worktree(ctx, dir, filepath.Join(base, fmt.Sprintf("old-%d", i)), rev); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, pairs*2)
	for i := 0; i < pairs; i++ {
		go func() { done <- Cleanup(ctx, linked, filepath.Join(base, fmt.Sprintf("old-%d", i)), rev) }()
		go func() { done <- Worktree(ctx, dir, filepath.Join(base, fmt.Sprintf("new-%d", i)), rev) }()
	}
	for i := 0; i < pairs*2; i++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	for i := 0; i < pairs; i++ {
		if err := Cleanup(ctx, dir, filepath.Join(base, fmt.Sprintf("new-%d", i)), rev); err != nil {
			t.Error(err)
		}
	}
	list, err := git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(list, "worktree ") != 2 || strings.Contains(list, "prunable") {
		t.Fatalf("unexpected worktrees after cleanup: %s %v", list, err)
	}
}
