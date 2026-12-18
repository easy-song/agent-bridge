package runner

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A private index preserves staged paths but never stages files in the user's
// index. Snapshot the working copy, without stashing, resetting or moving HEAD.
func Snapshot(ctx context.Context, dir, ref string, include bool) (string, error) {
	var rev string
	err := withRepoLock(ctx, dir, func() error {
		prefix, err := git(ctx, dir, "rev-parse", "--show-prefix")
		if err != nil {
			return err
		}
		if prefix != "" {
			return errors.New("checkpoint requires the Git worktree root")
		}
		head, err := Revision(ctx, dir, "HEAD")
		if err != nil {
			return err
		}
		path, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil {
			return err
		}
		temp, err := os.MkdirTemp("", "bridge-index-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(temp)
		index := filepath.Join(temp, "index")
		run := func(args ...string) (string, error) {
			cmd := command(ctx, dir, "git", args...)
			cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index, "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Agent Bridge", "GIT_COMMITTER_NAME=Agent Bridge", "GIT_AUTHOR_EMAIL=bridge@localhost", "GIT_COMMITTER_EMAIL=bridge@localhost")
			out, log := &capture{limit: 2048}, &capture{limit: 2048}
			cmd.Stdout, cmd.Stderr = out, log
			e := cmd.Run()
			return strings.TrimSpace(out.String()), diagnostic(e, log)
		}
		src, e := os.Open(path)
		if e == nil {
			defer src.Close()
			dst, e := os.OpenFile(index, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return e
			}
			_, e = io.Copy(dst, src)
			closeErr := dst.Close()
			if e != nil {
				return e
			}
			if closeErr != nil {
				return closeErr
			}
		} else if os.IsNotExist(e) {
			if _, e = run("read-tree", head); e != nil {
				return e
			}
		} else {
			return e
		}
		conflicts, e := run("ls-files", "-u")
		if e != nil {
			return e
		}
		if conflicts != "" {
			return errors.New("unresolved Git conflicts")
		}
		mode := "-u"
		if include {
			mode = "-A"
		}
		if _, e = run("add", mode, "--", "."); e != nil {
			return e
		}
		tree, e := run("write-tree")
		if e != nil {
			return e
		}
		rev, e = run("commit-tree", tree, "-p", head, "-m", "Agent Bridge checkpoint "+ref)
		if e != nil {
			return e
		}
		if strings.HasSuffix(ref, "/auto") {
			_, e = run("update-ref", ref, rev)
		} else {
			_, e = run("update-ref", ref, rev, "")
		}
		return e
	})
	return rev, err
}
