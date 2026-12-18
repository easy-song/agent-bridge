package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

// 同一个仓库的主目录和所有工作树共享 git-common-dir。仅串行化修改 Git
// 工作树元数据的短操作。目录锁跨进程生效，退出时释放，不在仓库留下锁文件。
func withRepoLock(ctx context.Context, repo string, do func() error) error {
	dir, err := git(ctx, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open git common directory: %w", err)
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("lock git common directory: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return do()
}

// 外部 Git 不持有本程序的锁。仅在明确的元数据竞争且目标仍不存在时重试。
func addTree(ctx context.Context, repo, path, rev string) error {
	return withRepoLock(ctx, repo, func() error {
		for attempt := 1; ; attempt++ {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return errors.New("worktree destination already exists or is inaccessible: " + path)
			}
			_, err := git(ctx, repo, "worktree", "add", "--detach", "--", path, rev)
			if err == nil || attempt >= 3 || !strings.Contains(err.Error(), "commondir") {
				return err
			}
			if _, e := os.Lstat(path); !os.IsNotExist(e) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 40 * time.Millisecond):
			}
		}
	})
}
