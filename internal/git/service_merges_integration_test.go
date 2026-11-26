package git_test

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

// runGitAt runs git like runGit but with FIXED author and committer dates
// (isoDate, strict ISO 8601), so date-window assertions (`--since` filters
// on committer date; Commit.Date is the author date) are deterministic.
func runGitAt(t *testing.T, runner exec.Runner, dir, isoDate string, args ...string) {
	t.Helper()

	env := append([]string{}, nonInteractiveGitEnv...)
	env = append(env, "GIT_AUTHOR_DATE="+isoDate, "GIT_COMMITTER_DATE="+isoDate)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := runner.Run(ctx, exec.CommandRequest{Name: "git", Args: args, Dir: dir, Env: env})
	if err != nil {
		t.Fatalf("git %v failed to run: %v (stderr: %s)", args, err, result.Stderr)
	}
	if result.ExitCode != 0 {
		t.Fatalf("git %v exited %d: %s", args, result.ExitCode, result.Stderr)
	}
}

// commitFileAt writes name and commits it at a fixed date.
func commitFileAt(t *testing.T, runner exec.Runner, dir, isoDate, name, message string) {
	t.Helper()
	writeFileHelper(t, dir, name, name+"\n")
	runGit(t, runner, dir, "add", name)
	runGitAt(t, runner, dir, isoDate, "commit", "-m", message)
}

func commitSubjects(commits []git.Commit) []string {
	subjects := make([]string, 0, len(commits))
	for _, c := range commits {
		subjects = append(subjects, c.Subject)
	}
	return subjects
}

// TestService_Merges_Integration builds real history where a side branch
// that itself contains a merge is merged into main with --no-ff, and
// proves FirstParentMerges sees only main-line merges (newest first),
// ReachableMerges sees every merge, `since` filters, and a range works.
func TestService_Merges_Integration(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)
	ctx := context.Background()

	const (
		subMerge = "Merge branch 'feature/A-sub' into feature/A"
		pr1Merge = "Merge pull request #1 from owner/feature/A"
		pr2Merge = "Merge pull request #2 from owner/feature/B"
	)

	// feature/A, containing its own nested merge of feature/A-sub.
	runGit(t, runner, dir, "checkout", "-b", "feature/A", "main")
	commitFileAt(t, runner, dir, "2026-01-02T10:00:00Z", "a1.txt", "A: first")
	runGit(t, runner, dir, "checkout", "-b", "feature/A-sub", "feature/A")
	commitFileAt(t, runner, dir, "2026-01-03T10:00:00Z", "sub.txt", "A-sub: work")
	runGit(t, runner, dir, "checkout", "feature/A")
	commitFileAt(t, runner, dir, "2026-01-04T10:00:00Z", "a2.txt", "A: second")
	runGitAt(t, runner, dir, "2026-01-05T10:00:00Z", "merge", "--no-ff", "-m", subMerge, "feature/A-sub")

	// Main line: PR #1 (old), then PR #2 (recent).
	runGit(t, runner, dir, "checkout", "main")
	runGitAt(t, runner, dir, "2026-01-10T10:00:00Z", "merge", "--no-ff", "-m", pr1Merge, "feature/A")
	pr1SHA := trimNewline(string(runGit(t, runner, dir, "rev-parse", "HEAD").Stdout))

	runGit(t, runner, dir, "checkout", "-b", "feature/B", "main")
	commitFileAt(t, runner, dir, "2026-03-09T10:00:00Z", "b1.txt", "B: work")
	runGit(t, runner, dir, "checkout", "main")
	runGitAt(t, runner, dir, "2026-03-10T10:00:00Z", "merge", "--no-ff", "-m", pr2Merge, "feature/B")

	runGit(t, runner, dir, "push", "origin", "main")

	firstParent, err := svc.FirstParentMerges(ctx, dir, "origin/main", time.Time{})
	if err != nil {
		t.Fatalf("FirstParentMerges: unexpected error: %v", err)
	}
	if got, want := commitSubjects(firstParent), []string{pr2Merge, pr1Merge}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FirstParentMerges subjects = %q, want %q (newest first, nested merge excluded)", got, want)
	}
	for _, c := range firstParent {
		if !c.IsMerge() {
			t.Errorf("FirstParentMerges returned a non-merge: %+v", c)
		}
	}
	if want := time.Date(2026, 3, 10, 10, 0, 0, 0, time.UTC); !firstParent[0].Date.Equal(want) {
		t.Errorf("newest merge Date = %v, want %v", firstParent[0].Date, want)
	}
	if firstParent[1].SHA != pr1SHA {
		t.Errorf("PR #1 SHA = %s, want %s", firstParent[1].SHA, pr1SHA)
	}

	reachable, err := svc.ReachableMerges(ctx, dir, "origin/main")
	if err != nil {
		t.Fatalf("ReachableMerges: unexpected error: %v", err)
	}
	gotReachable := commitSubjects(reachable)
	sort.Strings(gotReachable)
	wantReachable := []string{subMerge, pr1Merge, pr2Merge}
	sort.Strings(wantReachable)
	if !reflect.DeepEqual(gotReachable, wantReachable) {
		t.Fatalf("ReachableMerges subjects = %q, want %q (nested merge included)", gotReachable, wantReachable)
	}

	since := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	windowed, err := svc.FirstParentMerges(ctx, dir, "origin/main", since)
	if err != nil {
		t.Fatalf("FirstParentMerges with since: unexpected error: %v", err)
	}
	if got, want := commitSubjects(windowed), []string{pr2Merge}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FirstParentMerges since %v subjects = %q, want %q", since, got, want)
	}

	afterEverything, err := svc.FirstParentMerges(ctx, dir, "origin/main", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FirstParentMerges with a since after every merge: unexpected error: %v", err)
	}
	if len(afterEverything) != 0 {
		t.Fatalf("expected no merges after 2026-04-01, got %q", commitSubjects(afterEverything))
	}

	ranged, err := svc.FirstParentMerges(ctx, dir, pr1SHA+"..origin/main", time.Time{})
	if err != nil {
		t.Fatalf("FirstParentMerges with a range: unexpected error: %v", err)
	}
	if got, want := commitSubjects(ranged), []string{pr2Merge}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FirstParentMerges range subjects = %q, want %q", got, want)
	}

	if _, err := svc.FirstParentMerges(ctx, dir, "origin/does-not-exist", time.Time{}); err == nil {
		t.Errorf("FirstParentMerges: expected an error for an unknown ref")
	}
	if _, err := svc.ReachableMerges(ctx, dir, "origin/does-not-exist"); err == nil {
		t.Errorf("ReachableMerges: expected an error for an unknown ref")
	}
}

// TestService_CherryLimited_Integration proves, against real git, that a
// cherry-picked commit is reported '-', an unpicked one '+', and commits
// at or before limit are not listed at all.
func TestService_CherryLimited_Integration(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)
	ctx := context.Background()

	runGit(t, runner, dir, "checkout", "-b", "story", "main")
	baseSHA := writeAndCommit(t, runner, dir, "story.txt", "story work\n", "story: work")

	runGit(t, runner, dir, "checkout", "-b", "story-UAT", "main")
	limitSHA := writeAndCommit(t, runner, dir, "env.txt", "env only\n", "UAT: pre-existing env commit")
	runGit(t, runner, dir, "cherry-pick", baseSHA)
	pickedSHA := trimNewline(string(runGit(t, runner, dir, "rev-parse", "HEAD").Stdout))
	if pickedSHA == baseSHA {
		t.Fatalf("test setup: cherry-pick must produce a different SHA")
	}
	unpickedSHA := writeAndCommit(t, runner, dir, "extra.txt", "only in UAT\n", "UAT: extra, not in story")

	markers, err := svc.CherryLimited(ctx, dir, "story", "story-UAT", limitSHA)
	if err != nil {
		t.Fatalf("CherryLimited: unexpected error: %v", err)
	}
	want := map[string]byte{pickedSHA: '-', unpickedSHA: '+'}
	if !reflect.DeepEqual(markers, want) {
		t.Fatalf("markers = %v, want %v (limit %s must not be listed)", markers, want, limitSHA)
	}

	// The two-argument Cherry is unchanged and DOES list the pre-limit commit.
	unlimited, err := svc.Cherry(ctx, dir, "story", "story-UAT")
	if err != nil {
		t.Fatalf("Cherry: unexpected error: %v", err)
	}
	if unlimited[limitSHA] != '+' || len(unlimited) != 3 {
		t.Fatalf("expected unlimited Cherry to list 3 commits including the limit as '+', got %v", unlimited)
	}

	if _, err := svc.CherryLimited(ctx, dir, "does-not-exist", "story-UAT", limitSHA); err == nil {
		t.Errorf("CherryLimited: expected an error for an unknown upstream")
	}
}

// TestService_CountNonMergeCommits_Integration proves, against real git,
// that a range containing a merge commit counts every non-merge commit the
// merge brought in but not the merge itself, and that an empty range is 0.
func TestService_CountNonMergeCommits_Integration(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)
	ctx := context.Background()

	runGit(t, runner, dir, "checkout", "-b", "story", "main")
	writeAndCommit(t, runner, dir, "s1.txt", "one\n", "story: one")
	writeAndCommit(t, runner, dir, "s2.txt", "two\n", "story: two")

	// story-UAT merges its base in (same commits by identity), then adds one.
	runGit(t, runner, dir, "checkout", "-b", "story-UAT", "main")
	writeAndCommit(t, runner, dir, "env.txt", "env\n", "UAT: own commit")
	runGit(t, runner, dir, "merge", "--no-ff", "-m", "Merge branch 'story' into story-UAT", "story")
	writeAndCommit(t, runner, dir, "extra.txt", "extra\n", "UAT: extra")

	withMerges := trimNewline(string(runGit(t, runner, dir, "rev-list", "--count", "main..story-UAT").Stdout))
	if withMerges != "5" {
		t.Fatalf("test setup: main..story-UAT has %s commits, want 5 (4 plus the merge)", withMerges)
	}

	count, err := svc.CountNonMergeCommits(ctx, dir, "main..story-UAT")
	if err != nil {
		t.Fatalf("CountNonMergeCommits: unexpected error: %v", err)
	}
	if count != 4 {
		t.Fatalf("count = %d, want 4 (the merge commit is not counted)", count)
	}

	empty, err := svc.CountNonMergeCommits(ctx, dir, "story-UAT..main")
	if err != nil {
		t.Fatalf("CountNonMergeCommits on an empty range: unexpected error: %v", err)
	}
	if empty != 0 {
		t.Fatalf("empty range count = %d, want 0", empty)
	}

	if _, err := svc.CountNonMergeCommits(ctx, dir, "main..does-not-exist"); err == nil {
		t.Errorf("CountNonMergeCommits: expected an error for an unknown ref")
	}
}

// TestService_RemoteBranchNames_Integration proves origin/HEAD and other
// remotes are excluded and the origin/ prefix is stripped.
func TestService_RemoteBranchNames_Integration(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)

	runGit(t, runner, dir, "checkout", "-b", "Release/Noviembre2026", "main")
	runGit(t, runner, dir, "push", "origin", "Release/Noviembre2026")
	runGit(t, runner, dir, "checkout", "-b", "local-only", "main")

	// Create the symbolic refs/remotes/origin/HEAD a clone would have.
	runGit(t, runner, dir, "remote", "set-head", "origin", "main")
	runGit(t, runner, dir, "rev-parse", "--verify", "refs/remotes/origin/HEAD")

	otherRemote := t.TempDir()
	runGit(t, runner, otherRemote, "init", "--bare")
	runGit(t, runner, dir, "remote", "add", "upstream", otherRemote)
	runGit(t, runner, dir, "push", "upstream", "main:upstream-only")

	names, err := svc.RemoteBranchNames(context.Background(), dir)
	if err != nil {
		t.Fatalf("RemoteBranchNames: unexpected error: %v", err)
	}
	sort.Strings(names)
	if want := []string{"Release/Noviembre2026", "main"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
}

// TestService_LastFetch_Integration proves (false) before any fetch and
// (true, recent mtime) after `git fetch origin`, in the main worktree and
// in a linked worktree (which has its own FETCH_HEAD).
func TestService_LastFetch_Integration(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)
	ctx := context.Background()

	got, ok, err := svc.LastFetch(ctx, dir)
	if err != nil {
		t.Fatalf("LastFetch before fetch: unexpected error: %v", err)
	}
	if ok || !got.IsZero() {
		t.Fatalf("LastFetch before any fetch = (%v, %v), want (zero, false)", got, ok)
	}

	// Filesystem mtimes may be coarser than the clock; allow slack.
	before := time.Now().Add(-5 * time.Second)
	runGit(t, runner, dir, "fetch", "origin")

	got, ok, err = svc.LastFetch(ctx, dir)
	if err != nil {
		t.Fatalf("LastFetch after fetch: unexpected error: %v", err)
	}
	if !ok {
		t.Fatalf("LastFetch after fetch: expected ok=true")
	}
	if got.Before(before) || got.After(time.Now().Add(5*time.Second)) {
		t.Fatalf("LastFetch after fetch = %v, want a time around now (%v)", got, time.Now())
	}

	worktree := filepath.Join(t.TempDir(), "wt")
	runGit(t, runner, dir, "worktree", "add", "-b", "wt-branch", worktree, "main")

	_, ok, err = svc.LastFetch(ctx, worktree)
	if err != nil {
		t.Fatalf("LastFetch in a fresh linked worktree: unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("LastFetch in a linked worktree that never fetched: expected ok=false")
	}

	runGit(t, runner, worktree, "fetch", "origin")
	got, ok, err = svc.LastFetch(ctx, worktree)
	if err != nil {
		t.Fatalf("LastFetch in linked worktree after fetch: unexpected error: %v", err)
	}
	if !ok || got.Before(before) {
		t.Fatalf("LastFetch in linked worktree after fetch = (%v, %v), want (recent, true)", got, ok)
	}
}
