package git_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

// mergeLogFormatArg is the exact --format argument every merge-listing
// method must send (the shared commitLogFormat).
const mergeLogFormatArg = "--format=%H%x09%h%x09%an%x09%aI%x09%P%x09%s"

const (
	mergeSHA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	parentSHA1 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	parentSHA2 = "cccccccccccccccccccccccccccccccccccccccc"
)

// fakeRunnerAtRoot returns a FakeRunner whose `git rev-parse
// --show-toplevel` resolves to root, as every Service method needs.
func fakeRunnerAtRoot(root string) *exec.FakeRunner {
	runner := exec.NewFakeRunner()
	runner.When("git", []string{"rev-parse", "--show-toplevel"}, exec.CommandResult{
		ExitCode: 0,
		Stdout:   []byte(root + "\n"),
	})
	return runner
}

// lastCallArgs returns the argv of the last request runner received.
func lastCallArgs(t *testing.T, runner *exec.FakeRunner) []string {
	t.Helper()
	if len(runner.Calls) == 0 {
		t.Fatalf("expected at least one runner call, got none")
	}
	return runner.Calls[len(runner.Calls)-1].Args
}

func cannedMergeLine() string {
	return commitLogLine(mergeSHA, "aaaaaaa", "Ada Lovelace", "2026-11-23T10:00:00+01:00", parentSHA1+" "+parentSHA2, "Merge pull request #927 from owner/refactor/OTACUPYR-2371-UAT") + "\n"
}

func assertCannedMerge(t *testing.T, commits []git.Commit) {
	t.Helper()
	if len(commits) != 1 {
		t.Fatalf("expected 1 commit, got %d: %+v", len(commits), commits)
	}
	got := commits[0]
	wantDate, err := time.Parse(time.RFC3339, "2026-11-23T10:00:00+01:00")
	if err != nil {
		t.Fatalf("test setup: bad date: %v", err)
	}
	if got.SHA != mergeSHA || got.ShortSHA != "aaaaaaa" || got.Author != "Ada Lovelace" {
		t.Errorf("unexpected identity fields: %+v", got)
	}
	if !got.Date.Equal(wantDate) {
		t.Errorf("Date = %v, want %v", got.Date, wantDate)
	}
	if !reflect.DeepEqual(got.Parents, []string{parentSHA1, parentSHA2}) {
		t.Errorf("Parents = %v, want [%s %s]", got.Parents, parentSHA1, parentSHA2)
	}
	if got.Subject != "Merge pull request #927 from owner/refactor/OTACUPYR-2371-UAT" {
		t.Errorf("Subject = %q", got.Subject)
	}
	if !got.IsMerge() {
		t.Errorf("expected a two-parent commit to be a merge")
	}
}

func TestService_FirstParentMerges_ZeroSince_SendsExactArgvWithoutSince(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	wantArgs := []string{"log", "--first-parent", "--merges", mergeLogFormatArg, "origin/UAT"}
	runner.When("git", wantArgs, exec.CommandResult{ExitCode: 0, Stdout: []byte(cannedMergeLine())})

	commits, err := git.New(runner).FirstParentMerges(context.Background(), "/repo", "origin/UAT", time.Time{})
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	assertCannedMerge(t, commits)
}

func TestService_FirstParentMerges_WithSince_SendsRFC3339SinceBeforeFormat(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	since := time.Date(2026, 10, 23, 8, 30, 0, 0, time.UTC)
	wantArgs := []string{"log", "--first-parent", "--merges", "--since=2026-10-23T08:30:00Z", mergeLogFormatArg, "origin/main..origin/Release/Noviembre2026"}
	runner.When("git", wantArgs, exec.CommandResult{ExitCode: 0, Stdout: []byte(cannedMergeLine())})

	commits, err := git.New(runner).FirstParentMerges(context.Background(), "/repo", "origin/main..origin/Release/Noviembre2026", since)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	assertCannedMerge(t, commits)
}

func TestService_FirstParentMerges_NoMerges_ReturnsEmptyNotError(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"log", "--first-parent", "--merges", mergeLogFormatArg, "origin/UAT"}, exec.CommandResult{ExitCode: 0})

	commits, err := git.New(runner).FirstParentMerges(context.Background(), "/repo", "origin/UAT", time.Time{})
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if len(commits) != 0 {
		t.Fatalf("expected 0 commits, got %d", len(commits))
	}
}

func TestService_FirstParentMerges_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"log", "--first-parent", "--merges", mergeLogFormatArg, "origin/NOPE"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: bad revision 'origin/NOPE'\n"),
	})

	commits, err := git.New(runner).FirstParentMerges(context.Background(), "/repo", "origin/NOPE", time.Time{})
	if err == nil {
		t.Fatalf("expected an error, got commits: %+v", commits)
	}
	if commits != nil {
		t.Errorf("expected nil commits on error, got %+v", commits)
	}
	if !strings.Contains(err.Error(), "fatal: bad revision 'origin/NOPE'") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
	if strings.HasSuffix(err.Error(), "\n") {
		t.Errorf("error %q carries untrimmed stderr", err)
	}
}

func TestService_ReachableMerges_SendsExactArgvAndParses(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	wantArgs := []string{"log", "--merges", mergeLogFormatArg, "origin/main"}
	runner.When("git", wantArgs, exec.CommandResult{ExitCode: 0, Stdout: []byte(cannedMergeLine())})

	commits, err := git.New(runner).ReachableMerges(context.Background(), "/repo", "origin/main")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	assertCannedMerge(t, commits)
}

func TestService_ReachableMerges_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"log", "--merges", mergeLogFormatArg, "origin/NOPE"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: bad revision 'origin/NOPE'\n"),
	})

	commits, err := git.New(runner).ReachableMerges(context.Background(), "/repo", "origin/NOPE")
	if err == nil {
		t.Fatalf("expected an error, got commits: %+v", commits)
	}
	if commits != nil {
		t.Errorf("expected nil commits on error, got %+v", commits)
	}
	if !strings.Contains(err.Error(), "fatal: bad revision 'origin/NOPE'") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
}

func TestService_CherryLimited_SendsExactArgvAndParsesMarkers(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	wantArgs := []string{"cherry", "origin/story", mergeSHA + "^2", mergeSHA + "^1"}
	runner.When("git", wantArgs, exec.CommandResult{
		ExitCode: 0,
		Stdout:   []byte("+ " + parentSHA1 + "\n- " + parentSHA2 + "\n"),
	})

	markers, err := git.New(runner).CherryLimited(context.Background(), "/repo", "origin/story", mergeSHA+"^2", mergeSHA+"^1")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	want := map[string]byte{parentSHA1: '+', parentSHA2: '-'}
	if !reflect.DeepEqual(markers, want) {
		t.Fatalf("markers = %v, want %v", markers, want)
	}
}

func TestService_CherryLimited_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"cherry", "origin/gone", "head", "limit"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: unknown commit origin/gone\n"),
	})

	markers, err := git.New(runner).CherryLimited(context.Background(), "/repo", "origin/gone", "head", "limit")
	if err == nil {
		t.Fatalf("expected an error, got markers: %v", markers)
	}
	if markers != nil {
		t.Errorf("expected nil markers on error, got %v", markers)
	}
	if !strings.Contains(err.Error(), "fatal: unknown commit origin/gone") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
}

func TestService_RemoteBranchNames_StripsOriginAndDropsHEADAndOtherRemotes(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	wantArgs := []string{"branch", "--format=%(refname:short)", "-r"}
	runner.When("git", wantArgs, exec.CommandResult{
		ExitCode: 0,
		// "origin" is how newer git renders refs/remotes/origin/HEAD with
		// %(refname:short); "origin/HEAD" is the older rendering.
		Stdout: []byte("origin\norigin/HEAD\norigin/Release/Noviembre2026\norigin/UAT\norigin/main\nupstream/main\nupstream/origin/x\n"),
	})

	names, err := git.New(runner).RemoteBranchNames(context.Background(), "/repo")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	want := []string{"Release/Noviembre2026", "UAT", "main"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
}

func TestService_RemoteBranchNames_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"branch", "--format=%(refname:short)", "-r"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: boom\n"),
	})

	names, err := git.New(runner).RemoteBranchNames(context.Background(), "/repo")
	if err == nil {
		t.Fatalf("expected an error, got names: %q", names)
	}
	if !strings.Contains(err.Error(), "fatal: boom") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
}

func TestService_LastFetch_RelativeGitPath_ResolvedAgainstRepoRoot(t *testing.T) {
	root := t.TempDir()
	fetchHead := filepath.Join(root, "gitdir", "FETCH_HEAD")
	if err := os.MkdirAll(filepath.Dir(fetchHead), 0o755); err != nil {
		t.Fatalf("test setup: %v", err)
	}
	if err := os.WriteFile(fetchHead, []byte("x\n"), 0o644); err != nil {
		t.Fatalf("test setup: %v", err)
	}
	wantTime := time.Date(2026, 11, 26, 12, 55, 0, 0, time.UTC)
	if err := os.Chtimes(fetchHead, wantTime, wantTime); err != nil {
		t.Fatalf("test setup: %v", err)
	}

	runner := fakeRunnerAtRoot(root)
	wantArgs := []string{"rev-parse", "--git-path", "FETCH_HEAD"}
	runner.When("git", wantArgs, exec.CommandResult{ExitCode: 0, Stdout: []byte("gitdir/FETCH_HEAD\n")})

	// dir is deliberately NOT the root: a relative git-path is relative to
	// the repo root the command ran in, never to the process cwd or dir.
	got, ok, err := git.New(runner).LastFetch(context.Background(), filepath.Join(root, "sub"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if args := lastCallArgs(t, runner); !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("argv = %q, want %q", args, wantArgs)
	}
	if !ok {
		t.Fatalf("expected ok=true for an existing FETCH_HEAD")
	}
	if !got.Equal(wantTime) {
		t.Fatalf("time = %v, want %v", got, wantTime)
	}
}

func TestService_LastFetch_AbsoluteGitPath_UsedAsIs(t *testing.T) {
	elsewhere := t.TempDir()
	fetchHead := filepath.Join(elsewhere, "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, []byte("x\n"), 0o644); err != nil {
		t.Fatalf("test setup: %v", err)
	}
	wantTime := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	if err := os.Chtimes(fetchHead, wantTime, wantTime); err != nil {
		t.Fatalf("test setup: %v", err)
	}

	runner := fakeRunnerAtRoot(t.TempDir())
	runner.When("git", []string{"rev-parse", "--git-path", "FETCH_HEAD"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(fetchHead + "\n")})

	got, ok, err := git.New(runner).LastFetch(context.Background(), "/anywhere")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if !ok || !got.Equal(wantTime) {
		t.Fatalf("got (%v, %v), want (%v, true)", got, ok, wantTime)
	}
}

func TestService_LastFetch_MissingFile_ReturnsFalseWithNilError(t *testing.T) {
	runner := fakeRunnerAtRoot(t.TempDir())
	runner.When("git", []string{"rev-parse", "--git-path", "FETCH_HEAD"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(".git/FETCH_HEAD\n")})

	got, ok, err := git.New(runner).LastFetch(context.Background(), "/anywhere")
	if err != nil {
		t.Fatalf("expected nil error for a missing FETCH_HEAD, got: %v", err)
	}
	if ok {
		t.Errorf("expected ok=false for a missing FETCH_HEAD")
	}
	if !got.IsZero() {
		t.Errorf("expected zero time, got %v", got)
	}
}

func TestService_LastFetch_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"rev-parse", "--git-path", "FETCH_HEAD"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: boom\n"),
	})

	got, ok, err := git.New(runner).LastFetch(context.Background(), "/repo")
	if err == nil {
		t.Fatalf("expected an error, got (%v, %v)", got, ok)
	}
	if ok || !got.IsZero() {
		t.Errorf("expected (zero, false) on error, got (%v, %v)", got, ok)
	}
	if !strings.Contains(err.Error(), "fatal: boom") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
}

func TestService_CountNonMergeCommits_SendsExactArgvAndParsesCount(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	rev := mergeSHA + "^1.." + mergeSHA + "^2"
	wantArgs := []string{"rev-list", "--no-merges", "--count", rev}
	runner.When("git", wantArgs, exec.CommandResult{ExitCode: 0, Stdout: []byte("12\n")})

	count, err := git.New(runner).CountNonMergeCommits(context.Background(), "/repo", rev)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := lastCallArgs(t, runner); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("argv = %q, want %q", got, wantArgs)
	}
	if count != 12 {
		t.Fatalf("count = %d, want 12", count)
	}
}

func TestService_CountNonMergeCommits_NonZeroExit_ReturnsStderr(t *testing.T) {
	runner := fakeRunnerAtRoot("/repo")
	runner.When("git", []string{"rev-list", "--no-merges", "--count", "a..origin/NOPE"}, exec.CommandResult{
		ExitCode: 128,
		Stderr:   []byte("fatal: bad revision 'a..origin/NOPE'\n"),
	})

	count, err := git.New(runner).CountNonMergeCommits(context.Background(), "/repo", "a..origin/NOPE")
	if err == nil {
		t.Fatalf("expected an error, got count: %d", count)
	}
	if count != 0 {
		t.Errorf("expected count 0 on error, got %d", count)
	}
	if !strings.Contains(err.Error(), "fatal: bad revision 'a..origin/NOPE'") {
		t.Errorf("error %q does not carry git's stderr", err)
	}
	if strings.HasSuffix(err.Error(), "\n") {
		t.Errorf("error %q carries untrimmed stderr", err)
	}
}

func TestService_CountNonMergeCommits_NonNumericOutput_ReturnsError(t *testing.T) {
	for _, stdout := range []string{"", "\n", "twelve\n", "12 commits\n", "-3\n"} {
		t.Run(stdout, func(t *testing.T) {
			runner := fakeRunnerAtRoot("/repo")
			runner.When("git", []string{"rev-list", "--no-merges", "--count", "a..b"}, exec.CommandResult{ExitCode: 0, Stdout: []byte(stdout)})

			count, err := git.New(runner).CountNonMergeCommits(context.Background(), "/repo", "a..b")
			if err == nil {
				t.Fatalf("expected an error for output %q, got count: %d", stdout, count)
			}
			if count != 0 {
				t.Errorf("expected count 0 on error, got %d", count)
			}
			if !strings.Contains(err.Error(), "a..b") {
				t.Errorf("error %q does not name the revision", err)
			}
		})
	}
}
