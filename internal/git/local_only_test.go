package git_test

import (
	"context"
	"testing"

	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func TestLocalOnly_CreatePromotionBranch_SkipsFetchAndUsesLocalTarget(t *testing.T) {
	fr := execpkg.NewFakeRunner()
	fr.When("git", []string{"rev-parse", "--show-toplevel"}, execpkg.CommandResult{ExitCode: 0, Stdout: []byte("/repo\n")})
	fr.When("git", []string{"rev-parse", "--verify", "--quiet", "deploy/T-1-to-UAT"}, execpkg.CommandResult{ExitCode: 1})
	fr.When("git", []string{"checkout", "-b", "deploy/T-1-to-UAT", "UAT"}, execpkg.CommandResult{ExitCode: 0})

	svc := git.New(fr).WithLocalOnly(true)
	if err := svc.CreatePromotionBranch(context.Background(), "/repo", "UAT", "deploy/T-1-to-UAT"); err != nil {
		t.Fatalf("CreatePromotionBranch(localOnly): unexpected error: %v", err)
	}
}

func TestLocalOnly_CommitsInRange_UsesLocalRefs(t *testing.T) {
	fr := execpkg.NewFakeRunner()
	fr.When("git", []string{"rev-parse", "--show-toplevel"}, execpkg.CommandResult{ExitCode: 0, Stdout: []byte("/repo\n")})
	fr.When("git", []string{
		"rev-list", "--reverse", "--topo-order", "--no-commit-header",
		"--format=%H%x09%h%x09%an%x09%aI%x09%P%x09%s", "UAT..INT",
	}, execpkg.CommandResult{ExitCode: 0, Stdout: nil})

	svc := git.New(fr).WithLocalOnly(true)
	if _, err := svc.CommitsInRange(context.Background(), "/repo", "UAT", "INT"); err != nil {
		t.Fatalf("CommitsInRange(localOnly): unexpected error: %v", err)
	}
}

func TestLocalOnly_FastForwardBranch_ReturnsRemoteAbsent(t *testing.T) {
	fr := execpkg.NewFakeRunner()
	svc := git.New(fr).WithLocalOnly(true)
	got, err := svc.FastForwardBranch(context.Background(), "/repo", "deploy/T-1-to-UAT")
	if err != nil {
		t.Fatalf("FastForwardBranch(localOnly): unexpected error: %v", err)
	}
	if got != git.FFRemoteAbsent {
		t.Fatalf("FastForwardBranch(localOnly) = %v, want %v", got, git.FFRemoteAbsent)
	}
}
