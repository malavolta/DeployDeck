package git_test

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func initWorktreeTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitWorktreeRun(t, repo, "init", "-b", "main")
	return repo
}

func writeWorktreeFile(t *testing.T, repo, rel, content string) {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitWorktreeRun(t *testing.T, repo string, args ...string) {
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

func TestChangedFilesFilter_ACMR(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test skipped in short mode")
	}
	repo := initWorktreeTestRepo(t)
	writeWorktreeFile(t, repo, "keep.txt", "v1\n")
	writeWorktreeFile(t, repo, "modify.txt", "v1\n")
	writeWorktreeFile(t, repo, "delete.txt", "v1\n")
	gitWorktreeRun(t, repo, "add", ".")
	gitWorktreeRun(t, repo, "commit", "-m", "base")
	gitWorktreeRun(t, repo, "branch", "target")

	gitWorktreeRun(t, repo, "checkout", "-b", "feature")
	writeWorktreeFile(t, repo, "modify.txt", "v2\n")
	writeWorktreeFile(t, repo, "added.txt", "new\n")
	if err := os.Remove(filepath.Join(repo, "delete.txt")); err != nil {
		t.Fatal(err)
	}
	gitWorktreeRun(t, repo, "add", "-A")
	gitWorktreeRun(t, repo, "commit", "-m", "changes")

	svc := git.New(exec.NewOSRunner())
	got, err := svc.ChangedFilesFilter(context.Background(), repo, "target", "HEAD", "ACMR")
	if err != nil {
		t.Fatalf("ChangedFilesFilter: %v", err)
	}
	want := []string{"added.txt", "modify.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedFilesFilter = %v, want %v", got, want)
	}
}

func TestAddDetachedWorktree_DoesNotTouchWorkingTree(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test skipped in short mode")
	}
	repo := initWorktreeTestRepo(t)
	writeWorktreeFile(t, repo, "a.cls", "base\n")
	gitWorktreeRun(t, repo, "add", ".")
	gitWorktreeRun(t, repo, "commit", "-m", "base")
	gitWorktreeRun(t, repo, "branch", "target")

	gitWorktreeRun(t, repo, "checkout", "-b", "feature")
	writeWorktreeFile(t, repo, "a.cls", "feature\n")
	gitWorktreeRun(t, repo, "add", ".")
	gitWorktreeRun(t, repo, "commit", "-m", "update")

	svc := git.New(exec.NewOSRunner())
	wtPath, cleanup, err := svc.AddDetachedWorktree(context.Background(), repo, "target")
	if err != nil {
		t.Fatalf("AddDetachedWorktree: %v", err)
	}

	destBytes, err := os.ReadFile(filepath.Join(wtPath, "a.cls"))
	if err != nil {
		_ = cleanup()
		t.Fatalf("reading worktree file: %v", err)
	}
	if string(destBytes) != "base\n" {
		_ = cleanup()
		t.Fatalf("worktree a.cls = %q, want %q", destBytes, "base\n")
	}

	srcBytes, err := os.ReadFile(filepath.Join(repo, "a.cls"))
	if err != nil {
		_ = cleanup()
		t.Fatalf("reading working tree file: %v", err)
	}
	if string(srcBytes) != "feature\n" {
		_ = cleanup()
		t.Fatalf("working tree a.cls = %q, want %q", srcBytes, "feature\n")
	}

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree %s to be removed, stat err = %v", wtPath, err)
	}
}

func TestShowFile(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test skipped in short mode")
	}
	repo := initWorktreeTestRepo(t)
	writeWorktreeFile(t, repo, "profiles/Admin.profile-meta.xml", "<Profile/>\n")
	gitWorktreeRun(t, repo, "add", ".")
	gitWorktreeRun(t, repo, "commit", "-m", "base")
	gitWorktreeRun(t, repo, "branch", "target")

	svc := git.New(exec.NewOSRunner())
	data, exists, err := svc.ShowFile(context.Background(), repo, "target", "profiles/Admin.profile-meta.xml")
	if err != nil || !exists || string(data) != "<Profile/>\n" {
		t.Fatalf("ShowFile existing = (%q, %v, %v)", data, exists, err)
	}
	data, exists, err = svc.ShowFile(context.Background(), repo, "target", "profiles/Missing.profile-meta.xml")
	if err != nil || exists || data != nil {
		t.Fatalf("ShowFile missing = (%q, %v, %v)", data, exists, err)
	}
}
