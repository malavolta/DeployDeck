package profileguard

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func TestService_CheckDiff_RealGitRepo(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test skipped in short mode")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := osexec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runGit("init", "-b", "main")
	write("force-app/profiles/Admin.profile-meta.xml", `<Profile><classAccesses><apexClass>MyCtrl</apexClass><enabled>false</enabled></classAccesses></Profile>`)
	runGit("add", ".")
	runGit("commit", "-m", "base")
	runGit("update-ref", "refs/remotes/origin/main", "HEAD")

	runGit("checkout", "-b", "deploy/PROJ-1-to-main")
	write("force-app/profiles/Admin.profile-meta.xml", `<Profile><classAccesses><apexClass>MyCtrl</apexClass><enabled>true</enabled></classAccesses></Profile>`)
	write("force-app/profiles/New.profile-meta.xml", `<Profile><objectPermissions><object>Case</object><allowDelete>true</allowDelete></objectPermissions></Profile>`)
	runGit("add", ".")
	runGit("commit", "-m", "profile changes")

	res, err := New().CheckDiff(context.Background(), git.New(exec.NewOSRunner()), CheckRequest{
		GitRoot:      repo,
		ProjectDir:   repo,
		TargetBranch: "main",
	})
	if err != nil {
		t.Fatalf("CheckDiff: %v", err)
	}
	if res.ProfilesScanned != 2 {
		t.Fatalf("ProfilesScanned = %d, want 2", res.ProfilesScanned)
	}
	if !res.HasChanges() || len(res.Changes) != 2 {
		t.Fatalf("Changes = %+v, want 2 changes", res.Changes)
	}
}
