package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const worktreeCleanupTimeout = 15 * time.Second

// ChangedFilesFilter returns the files changed between from and to using
// merge-base three-dot diff syntax (`git diff --name-only --diff-filter=<f> -z
// <from>...<to>`). Paths are returned relative to the git repository root.
func (s *Service) ChangedFilesFilter(ctx context.Context, dir, from, to, diffFilter string) ([]string, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	args := []string{"diff", "--name-only"}
	if diffFilter != "" {
		args = append(args, "--diff-filter="+diffFilter)
	}
	args = append(args, "-z", from+"..."+to)
	req := newRequest(root, args...)
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("git: diff %s...%s in %s: %w", from, to, root, err)
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("git: diff %s...%s in %s: %s", from, to, root, strings.TrimSpace(string(result.Stderr)))
	}
	return splitNameOnlyZ(result.Stdout), nil
}

// AddDetachedWorktree checks out ref in a temporary detached git worktree
// without altering the caller's working tree. The returned cleanup function
// removes the worktree and its temporary parent directory; it uses a fresh
// background context with a bounded timeout so cleanup still runs if ctx was
// canceled.
func (s *Service) AddDetachedWorktree(ctx context.Context, dir, ref string) (worktreePath string, cleanup func() error, err error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return "", nil, err
	}
	parent, err := os.MkdirTemp("", "deploydeck-worktree-*")
	if err != nil {
		return "", nil, fmt.Errorf("git: creating temp worktree dir: %w", err)
	}
	wtPath := filepath.Join(parent, "wt")
	req := newRequest(root, "worktree", "add", "--detach", wtPath, ref)
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		_ = os.RemoveAll(parent)
		return "", nil, fmt.Errorf("git: worktree add --detach %s: %w", ref, err)
	}
	if result.ExitCode != 0 {
		_ = os.RemoveAll(parent)
		return "", nil, fmt.Errorf("git: worktree add --detach %s: %s", ref, strings.TrimSpace(string(result.Stderr)))
	}
	cleanup = func() error {
		cleanCtx, cancel := context.WithTimeout(context.Background(), worktreeCleanupTimeout)
		defer cancel()
		remReq := newRequest(root, "worktree", "remove", "--force", wtPath)
		remRes, remErr := s.runner.Run(cleanCtx, remReq)
		rmErr := os.RemoveAll(parent)
		if remErr != nil {
			return fmt.Errorf("git: worktree remove %s: %w", wtPath, remErr)
		}
		if remRes.ExitCode != 0 {
			return fmt.Errorf("git: worktree remove %s: %s", wtPath, strings.TrimSpace(string(remRes.Stderr)))
		}
		return rmErr
	}
	return wtPath, cleanup, nil
}

// ShowFile reads relPath at ref via `git cat-file -e` + `git show` without
// modifying the working tree. When the file does not exist at ref, it returns
// (nil, false, nil).
func (s *Service) ShowFile(ctx context.Context, dir, ref, relPath string) (content []byte, exists bool, err error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	spec := ref + ":" + filepath.ToSlash(relPath)
	checkRes, err := s.runner.Run(ctx, newRequest(root, "cat-file", "-e", spec))
	if err != nil {
		return nil, false, fmt.Errorf("git: cat-file -e %s: %w", spec, err)
	}
	if checkRes.ExitCode != 0 {
		return nil, false, nil
	}
	showRes, err := s.runner.Run(ctx, newRequest(root, "show", spec))
	if err != nil {
		return nil, false, fmt.Errorf("git: show %s: %w", spec, err)
	}
	if showRes.ExitCode != 0 {
		return nil, false, fmt.Errorf("git: show %s: %s", spec, strings.TrimSpace(string(showRes.Stderr)))
	}
	return showRes.Stdout, true, nil
}
