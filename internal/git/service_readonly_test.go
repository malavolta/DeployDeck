package git_test

import (
	"context"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

// TestService_BranchHead: the head of a branch is the local branch's commit,
// origin's when there is no local branch, and nothing when neither exists.
// Only branches count: a tag of the same name is not one.
func TestService_BranchHead(t *testing.T) {
	dir := newTempRepo(t)
	runner := exec.NewOSRunner()
	svc := git.New(runner)
	rev := func(ref string) string {
		return strings.TrimSpace(string(runGit(t, runner, dir, "rev-parse", ref).Stdout))
	}

	// Pushed, then moved on locally: the local commit is the head.
	runGit(t, runner, dir, "checkout", "-b", "deploy/A", "main")
	runGit(t, runner, dir, "push", "origin", "deploy/A")
	runGit(t, runner, dir, "commit", "--allow-empty", "-m", "local only")
	// Known only as a remote-tracking ref.
	runGit(t, runner, dir, "checkout", "-b", "deploy/B", "main")
	runGit(t, runner, dir, "push", "origin", "deploy/B")
	runGit(t, runner, dir, "checkout", "main")
	runGit(t, runner, dir, "branch", "-D", "deploy/B")
	runGit(t, runner, dir, "tag", "deploy/T", "main")
	if rev("refs/heads/deploy/A") == rev("refs/remotes/origin/deploy/A") {
		t.Fatal("setup: the local branch should be ahead of origin's")
	}

	for _, tc := range []struct {
		name, branch, want string
	}{
		{"local branch ahead of origin", "deploy/A", rev("refs/heads/deploy/A")},
		{"remote-tracking only", "deploy/B", rev("refs/remotes/origin/deploy/B")},
		{"nowhere", "deploy/C", ""},
		{"a tag is not a branch", "deploy/T", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := rev("HEAD") + string(runGit(t, runner, dir, "for-each-ref").Stdout)
			got, ok, err := svc.BranchHead(context.Background(), dir, tc.branch)
			if err != nil {
				t.Fatalf("BranchHead(%q): %v", tc.branch, err)
			}
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("BranchHead(%q) = %q, %v; want %q", tc.branch, got, ok, tc.want)
			}
			if after := rev("HEAD") + string(runGit(t, runner, dir, "for-each-ref").Stdout); after != before {
				t.Errorf("BranchHead changed the repository")
			}
		})
	}
}
