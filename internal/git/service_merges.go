package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// originPrefix is the remote-tracking prefix of the only remote the release
// board reads.
const originPrefix = "origin/"

// FirstParentMerges returns the merge commits on the first-parent line of
// rev via `git log --first-parent --merges [--since=<since>]`, newest first
// as git returns them. rev may be a ref ("origin/UAT") or a range
// ("origin/main..origin/Release/X"). A zero since means no lower bound;
// otherwise git filters on COMMITTER date, while Commit.Date stays the
// author date of the shared commitLogFormat. No merges is not an error.
func (s *Service) FirstParentMerges(ctx context.Context, dir, rev string, since time.Time) ([]Commit, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}

	args := []string{"log", "--first-parent", "--merges"}
	if !since.IsZero() {
		args = append(args, "--since="+since.Format(time.RFC3339))
	}
	args = append(args, "--format="+commitLogFormat, rev)

	return s.mergeLog(ctx, root, fmt.Sprintf("listing first-parent merges of %s", rev), args)
}

// ReachableMerges returns every merge commit reachable from rev via
// `git log --merges` (whole history, not first-parent, no date bound), so
// merges that entered through another branch (e.g. a release branch) are
// included. No merges is not an error.
func (s *Service) ReachableMerges(ctx context.Context, dir, rev string) ([]Commit, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}

	args := []string{"log", "--merges", "--format=" + commitLogFormat, rev}
	return s.mergeLog(ctx, root, fmt.Sprintf("listing merges reachable from %s", rev), args)
}

// mergeLog runs a `git log` built with commitLogFormat against the already
// resolved root and parses it; doing names the operation in errors.
func (s *Service) mergeLog(ctx context.Context, root, doing string, args []string) ([]Commit, error) {
	req := newRequest(root, args...)
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("git: %s in %s: %w", doing, root, err)
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("git: %s in %s: %s", doing, root, strings.TrimSpace(string(result.Stderr)))
	}

	commits, err := parseCommitLog(result.Stdout)
	if err != nil {
		return nil, fmt.Errorf("git: %s in %s: %w", doing, root, err)
	}
	return commits, nil
}

// CherryLimited runs `git cherry <upstream> <head> <limit>` and returns a
// map from commit SHA to its marker, like Cherry, but only for the commits
// in limit..head: commits reachable from limit are not listed at all.
func (s *Service) CherryLimited(ctx context.Context, dir, upstream, head, limit string) (map[string]byte, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}

	req := newRequest(root, "cherry", upstream, head, limit)
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("git: cherry %s %s %s in %s: %w", upstream, head, limit, root, err)
	}
	if result.ExitCode != 0 {
		return nil, fmt.Errorf("git: cherry %s %s %s in %s: %s", upstream, head, limit, root, strings.TrimSpace(string(result.Stderr)))
	}

	return ParseCherryOutput(result.Stdout), nil
}

// CountNonMergeCommits runs `git rev-list --no-merges --count <rev>` and
// returns how many non-merge commits rev selects. rev may be a ref or a
// range ("M^1..M^2"); an empty range is 0, not an error. An answer that is
// not a non-negative integer is an error.
func (s *Service) CountNonMergeCommits(ctx context.Context, dir, rev string) (int, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return 0, err
	}

	req := newRequest(root, "rev-list", "--no-merges", "--count", rev)
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("git: counting non-merge commits of %s in %s: %w", rev, root, err)
	}
	if result.ExitCode != 0 {
		return 0, fmt.Errorf("git: counting non-merge commits of %s in %s: %s", rev, root, strings.TrimSpace(string(result.Stderr)))
	}

	out := strings.TrimSpace(string(result.Stdout))
	count, err := strconv.Atoi(out)
	if err != nil || count < 0 {
		return 0, fmt.Errorf("git: counting non-merge commits of %s in %s: unexpected output %q", rev, root, out)
	}
	return count, nil
}

// RemoteBranchNames returns the remote-tracking branches of origin WITHOUT
// the "origin/" prefix ("origin/Release/X" -> "Release/X"), in git's order.
// The symbolic origin/HEAD entry is excluded the same way branchesByPattern
// excludes it (a "/HEAD" suffix), and so is every name outside "origin/":
// other remotes, and the bare "origin" that newer git prints for
// refs/remotes/origin/HEAD.
func (s *Service) RemoteBranchNames(ctx context.Context, dir string) ([]string, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return nil, err
	}

	remote, err := s.branchNames(ctx, root, true, "")
	if err != nil {
		return nil, err
	}

	var names []string
	for _, name := range remote {
		if !strings.HasPrefix(name, originPrefix) || strings.HasSuffix(name, "/HEAD") {
			continue
		}
		names = append(names, strings.TrimPrefix(name, originPrefix))
	}
	return names, nil
}

// LastFetch returns the modification time of FETCH_HEAD, i.e. when the
// repository containing dir last fetched, and true. The path comes from
// `git rev-parse --git-path FETCH_HEAD`, so it is correct in a linked
// worktree too (each worktree has its own FETCH_HEAD); a relative answer is
// relative to the repo root the command ran in. A repository that never
// fetched has no such file: that is (zero, false, nil), not an error.
func (s *Service) LastFetch(ctx context.Context, dir string) (time.Time, bool, error) {
	root, err := s.RepoRoot(ctx, dir)
	if err != nil {
		return time.Time{}, false, err
	}

	req := newRequest(root, "rev-parse", "--git-path", "FETCH_HEAD")
	result, err := s.runner.Run(ctx, req)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("git: resolving FETCH_HEAD path in %s: %w", root, err)
	}
	if result.ExitCode != 0 {
		return time.Time{}, false, fmt.Errorf("git: resolving FETCH_HEAD path in %s: %s", root, strings.TrimSpace(string(result.Stderr)))
	}

	path := strings.TrimSpace(string(result.Stdout))
	if path == "" {
		return time.Time{}, false, fmt.Errorf("git: resolving FETCH_HEAD path in %s: empty path", root)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}

	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("git: reading FETCH_HEAD time in %s: %w", root, err)
	}
	return info.ModTime(), true, nil
}
