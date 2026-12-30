package prereq

import (
	"context"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func TestCheckRepository_LocalOnly_SkipsOriginCheck(t *testing.T) {
	fr := execpkg.NewFakeRunner()
	fr.When("git", []string{"rev-parse", "--show-toplevel"}, execpkg.CommandResult{ExitCode: 0, Stdout: []byte("/repo\n")})

	c := &Checker{
		GitRoot: "/repo",
		Git:     git.New(fr).WithLocalOnly(true),
		Config:  config.Config{LocalOnly: true},
	}

	checks, err := c.CheckRepository(context.Background())
	if err != nil {
		t.Fatalf("CheckRepository(localOnly): unexpected error: %v", err)
	}
	if len(checks) != 1 || checks[0].Name != nameGitRepository || checks[0].Status != StatusOK {
		t.Fatalf("CheckRepository(localOnly) = %+v, want only OK git repository check", checks)
	}
}
