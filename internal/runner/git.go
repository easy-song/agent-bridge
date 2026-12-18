package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func git(ctx context.Context, cwd string, args ...string) (string, error) {
	cmd := command(ctx, cwd, "git", args...)
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0")
	out, log := &capture{limit: 2048}, &capture{limit: 2048}
	cmd.Stdout, cmd.Stderr = out, log
	err := cmd.Run()
	return strings.TrimSpace(out.String()), diagnostic(err, log)
}
func Revision(ctx context.Context, cwd, base string) (string, error) {
	rev, err := git(ctx, cwd, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	if err != nil {
		return "", err
	}
	if _, e := hex.DecodeString(rev); e != nil || (len(rev) != 40 && len(rev) != 64) {
		return "", errors.New("invalid Git commit")
	}
	return rev, nil
}
func Worktree(ctx context.Context, repo, path, rev string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return addTree(ctx, repo, path, rev)
}
func Cleanup(ctx context.Context, repo, path, rev string) error {
	return withRepoLock(ctx, repo, func() error { return cleanupLocked(ctx, repo, path, rev) })
}
func cleanupLocked(ctx context.Context, repo, path, rev string) error {
	if err := CheckClean(ctx, path, rev); err != nil {
		return err
	}
	_, err := git(ctx, repo, "worktree", "remove", path)
	return err
}
func CheckClean(ctx context.Context, path, rev string) error {
	head, err := Revision(ctx, path, "HEAD")
	if err != nil {
		return err
	}
	if head != rev {
		return errors.New("worktree HEAD changed; inspect commits before removing manually")
	}
	status, err := git(ctx, path, "status", "--porcelain", "--ignored", "--untracked-files=all")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("refusing to remove a worktree with changed, untracked or ignored files")
	}
	return nil
}

// Estimate checkout cost before copying files. Round blobs up to 4 KiB and
// account for the index. LFS, checkout filters and later edits may cost more.
func CheckoutSize(ctx context.Context, repo, rev string) (int64, error) {
	cmd := command(ctx, repo, "git", "ls-tree", "-r", "-l", "-z", rev)
	log := &capture{limit: 2048}
	cmd.Stderr = log
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err = cmd.Start(); err != nil {
		return 0, err
	}
	br := bufio.NewReaderSize(pipe, 65536)
	total := int64(65536)
	for {
		line, e := br.ReadSlice(0)
		if e == io.EOF {
			break
		}
		if e != nil {
			err = e
			break
		}
		meta, _, ok := bytes.Cut(line, []byte{'\t'})
		cols := bytes.Fields(meta)
		if !ok || len(cols) != 4 {
			err = errors.New("invalid git ls-tree record")
			break
		}
		if string(cols[3]) == "-" {
			continue
		}
		n, e := strconv.ParseInt(string(cols[3]), 10, 64)
		if e != nil || n < 0 || n > 1<<50 || total > 1<<60 {
			err = errors.New("invalid Git object size")
			break
		}
		total += ((n+4095)/4096)*4096 + 256
	}
	if err != nil {
		cmd.Cancel()
	}
	if waitErr := cmd.Wait(); err == nil {
		err = waitErr
	}
	return total, diagnostic(err, log)
}
