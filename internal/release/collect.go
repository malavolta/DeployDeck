package release

import (
	"context"
	"fmt"
	"path"
	"time"

	"github.com/malavolta/DeployDeck/internal/git"
)

// fallbackWindowDays is the automatic window when production has no
// previous release to start from.
const fallbackWindowDays = 60

// Collect reads the board's facts from git: the remote branches, the
// window, and the merges of every environment, of production and, when
// Options.ReleaseBranch is set, of the release range. It only reads
// remote-tracking refs. A production, environment or release branch that
// does not exist on origin is an error.
func Collect(ctx context.Context, g GitReader, dir string, opts Options) (Facts, error) {
	remotes, err := g.RemoteBranchNames(ctx, dir)
	if err != nil {
		return Facts{}, err
	}

	required := append([]string{opts.Production}, opts.Environments...)
	if opts.ReleaseBranch != "" {
		required = append(required, opts.ReleaseBranch)
	}
	for _, name := range required {
		if !contains(remotes, name) {
			return Facts{}, fmt.Errorf("branch %s%s not found", originPrefix, name)
		}
	}

	facts := Facts{RemoteBranches: remotes}
	production := originPrefix + opts.Production

	facts.Window, err = resolveWindow(ctx, g, dir, production, opts)
	if err != nil {
		return Facts{}, err
	}

	for _, environment := range opts.Environments {
		commits, err := g.FirstParentMerges(ctx, dir, originPrefix+environment, facts.Window.Start)
		if err != nil {
			return Facts{}, err
		}
		facts.EnvMerges = append(facts.EnvMerges, sourceMerges(commits, environment, opts)...)
	}

	commits, err := g.ReachableMerges(ctx, dir, production)
	if err != nil {
		return Facts{}, err
	}
	facts.ProductionMerges = sourceMerges(commits, "", opts)

	if opts.ReleaseBranch != "" {
		releaseRange := production + ".." + originPrefix + opts.ReleaseBranch
		commits, err := g.FirstParentMerges(ctx, dir, releaseRange, time.Time{})
		if err != nil {
			return Facts{}, err
		}
		facts.ReleaseMerges = sourceMerges(commits, "", opts)
	}

	return facts, nil
}

// resolveWindow returns the explicit window when Options.Since is set;
// otherwise the automatic one, which starts at the newest first-parent
// merge into production of the PREVIOUS release branch, or 60 days before
// Options.Now when there is no previous release.
func resolveWindow(ctx context.Context, g GitReader, dir, production string, opts Options) (Window, error) {
	if !opts.Since.IsZero() {
		return Window{Start: opts.Since, Explicit: true}, nil
	}

	commits, err := g.FirstParentMerges(ctx, dir, production, time.Time{})
	if err != nil {
		return Window{}, err
	}

	// commits are newest first: the first release source is the last
	// release (however many merges it took), the next different one is the
	// previous release.
	last := ""
	for _, commit := range commits {
		branch, _, ok := ParseMergeSubject(commit.Subject)
		if !ok || !isReleaseBranch(branch, opts.ReleasePattern) {
			continue
		}
		if last == "" {
			last = branch
			continue
		}
		if branch != last {
			return Window{Start: commit.Date, PreviousRelease: branch}, nil
		}
	}

	return Window{Start: opts.Now.AddDate(0, 0, -fallbackWindowDays)}, nil
}

// sourceMerges turns merge commits into Merges, dropping the subjects that
// are not a recognized merge and the sources that are not stories: the
// production branch, an environment branch or a release branch.
func sourceMerges(commits []git.Commit, environment string, opts Options) []Merge {
	var merges []Merge
	for _, commit := range commits {
		branch, pr, ok := ParseMergeSubject(commit.Subject)
		if !ok || isIgnoredSource(branch, opts) {
			continue
		}
		merges = append(merges, Merge{
			Env:     environment,
			Branch:  branch,
			PR:      pr,
			Date:    commit.Date,
			SHA:     commit.SHA,
			Parents: commit.Parents,
		})
	}
	return merges
}

func isIgnoredSource(branch string, opts Options) bool {
	return branch == opts.Production ||
		contains(opts.Environments, branch) ||
		isReleaseBranch(branch, opts.ReleasePattern)
}

// isReleaseBranch reports whether branch matches the release glob. A
// malformed glob matches nothing.
func isReleaseBranch(branch, pattern string) bool {
	matched, err := path.Match(pattern, branch)
	return err == nil && matched
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
