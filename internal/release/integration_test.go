package release_test

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/release"
)

// runGit runs one git command in dir, isolated from the user's and the
// system's git configuration.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := osexec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// commitFile writes name and commits it on the current branch.
func commitFile(t *testing.T, dir, name, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(message+"\n"), 0o644); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
	runGit(t, dir, "add", name)
	runGit(t, dir, "commit", "-m", message)
}

func TestBoardAgainstRealRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: builds a real git repository")
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Release Board")
	runGit(t, dir, "config", "user.email", "release-board@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")

	commitFile(t, dir, "root.txt", "root")

	// UAT diverges from main so cherry-picks never reproduce the same SHA.
	runGit(t, dir, "checkout", "-b", "UAT")
	commitFile(t, dir, "uat.txt", "uat only")

	// PROJ-1: the base commit is cherry-picked as-is into the -UAT branch.
	runGit(t, dir, "checkout", "-b", "feature/PROJ-1", "main")
	commitFile(t, dir, "one.txt", "PROJ-1 work")
	runGit(t, dir, "checkout", "-b", "feature/PROJ-1-UAT", "UAT")
	runGit(t, dir, "cherry-pick", "feature/PROJ-1")
	runGit(t, dir, "checkout", "UAT")
	runGit(t, dir, "merge", "--no-ff", "-m", "Merge pull request #7 from acme/feature/PROJ-1-UAT", "feature/PROJ-1-UAT")

	// PROJ-2: the -UAT branch carries an extra commit absent from its base.
	runGit(t, dir, "checkout", "-b", "feature/PROJ-2", "main")
	commitFile(t, dir, "two.txt", "PROJ-2 work")
	runGit(t, dir, "checkout", "-b", "feature/PROJ-2-UAT", "UAT")
	runGit(t, dir, "cherry-pick", "feature/PROJ-2")
	commitFile(t, dir, "two-extra.txt", "PROJ-2 fix made only in UAT")
	runGit(t, dir, "checkout", "UAT")
	runGit(t, dir, "merge", "--no-ff", "-m", "Merge pull request #8 from acme/feature/PROJ-2-UAT", "feature/PROJ-2-UAT")

	// PROJ-3: the -UAT branch is built by MERGING its base in, so the base
	// already contains the three shared commits by identity and git cherry
	// lists only the extra one (L8).
	runGit(t, dir, "checkout", "-b", "feature/PROJ-3", "main")
	commitFile(t, dir, "three-a.txt", "PROJ-3 work a")
	commitFile(t, dir, "three-b.txt", "PROJ-3 work b")
	commitFile(t, dir, "three-c.txt", "PROJ-3 work c")
	runGit(t, dir, "checkout", "-b", "feature/PROJ-3-UAT", "UAT")
	runGit(t, dir, "merge", "--no-ff", "-m", "Merge branch 'feature/PROJ-3' into feature/PROJ-3-UAT", "feature/PROJ-3")
	commitFile(t, dir, "three-extra.txt", "PROJ-3 fix made only in UAT")
	runGit(t, dir, "checkout", "UAT")
	runGit(t, dir, "merge", "--no-ff", "-m", "Merge pull request #9 from acme/feature/PROJ-3-UAT", "feature/PROJ-3-UAT")

	// Publish remote-tracking refs without a real remote.
	for _, name := range []string{"main", "UAT", "feature/PROJ-1", "feature/PROJ-2", "feature/PROJ-3"} {
		runGit(t, dir, "update-ref", "refs/remotes/origin/"+name, name)
	}

	opts := release.Options{
		Environments:      []string{"UAT"},
		Production:        "main",
		ReleasePattern:    "Release/*",
		CandidateRequires: []string{"UAT"},
		TicketPatterns:    []string{`PROJ-?[0-9]+`},
		Now:               time.Now(),
	}
	ctx := context.Background()
	var reader release.GitReader = git.New(exec.NewOSRunner())

	facts, err := release.Collect(ctx, reader, dir, opts)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	board := release.Classify(facts, opts)
	release.CompareBases(ctx, reader, dir, &board, facts, opts)

	// No release was ever merged into production: 60-day fallback.
	if board.Window.Explicit || board.Window.PreviousRelease != "" {
		t.Errorf("Window = %+v, want the automatic 60-day fallback", board.Window)
	}
	if !reflect.DeepEqual(keysOf(board.Stories), []string{"PROJ-1", "PROJ-2", "PROJ-3"}) {
		t.Fatalf("keys = %v, want [PROJ-1 PROJ-2 PROJ-3]", keysOf(board.Stories))
	}

	one := board.Stories[0]
	if one.State != release.StateCandidate || one.InProduction {
		t.Errorf("PROJ-1 State/InProduction = %v/%v, want StateCandidate/false", one.State, one.InProduction)
	}
	if one.Branch != "feature/PROJ-1" {
		t.Errorf("PROJ-1 Branch = %q, want feature/PROJ-1", one.Branch)
	}
	if merges := one.Merges["UAT"]; len(merges) != 1 || merges[0].PR != 7 || merges[0].Branch != "feature/PROJ-1-UAT" || len(merges[0].Parents) != 2 {
		t.Errorf("PROJ-1 Merges[UAT] = %+v, want the single PR 7 merge of feature/PROJ-1-UAT with two parents", merges)
	}
	if want := (release.BaseCheck{Status: release.BaseMatches, Total: 1}); one.Base != want {
		t.Errorf("PROJ-1 Base = %+v, want %+v", one.Base, want)
	}

	two := board.Stories[1]
	if two.State != release.StateCandidate {
		t.Errorf("PROJ-2 State = %v, want StateCandidate", two.State)
	}
	if merges := two.Merges["UAT"]; len(merges) != 1 || merges[0].PR != 8 {
		t.Errorf("PROJ-2 Merges[UAT] = %+v, want the single PR 8 merge", merges)
	}
	if want := (release.BaseCheck{Status: release.BaseDiffers, Total: 2, Unmatched: 1}); two.Base != want {
		t.Errorf("PROJ-2 Base = %+v, want %+v", two.Base, want)
	}

	three := board.Stories[2]
	if three.State != release.StateCandidate {
		t.Errorf("PROJ-3 State = %v, want StateCandidate", three.State)
	}
	if merges := three.Merges["UAT"]; len(merges) != 1 || merges[0].PR != 9 {
		t.Errorf("PROJ-3 Merges[UAT] = %+v, want the single PR 9 merge", merges)
	}
	// Three base commits plus the extra one; the inner merge is not counted.
	if want := (release.BaseCheck{Status: release.BaseDiffers, Total: 4, Unmatched: 1}); three.Base != want {
		t.Errorf("PROJ-3 Base = %+v, want %+v", three.Base, want)
	}
}

// S6b against a real repository: PROJ-4 reaches UAT through DeployDeck's
// own promotion branch, whose commits are cherry-picked with -x from the
// base branch. The base is found by ticket, not by name.
func TestBoardPromotionBranchAgainstRealRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: builds a real git repository")
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Release Board")
	runGit(t, dir, "config", "user.email", "release-board@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")

	commitFile(t, dir, "root.txt", "root")

	// UAT diverges from main so cherry-picks never reproduce the same SHA.
	runGit(t, dir, "checkout", "-b", "UAT")
	commitFile(t, dir, "uat.txt", "uat only")

	runGit(t, dir, "checkout", "-b", "PROJ-4-feature", "main")
	commitFile(t, dir, "four-a.txt", "PROJ-4 work a")
	commitFile(t, dir, "four-b.txt", "PROJ-4 work b")
	commitFile(t, dir, "four-c.txt", "PROJ-4 work c")
	runGit(t, dir, "checkout", "-b", "deploy/PROJ-4-to-UAT", "UAT")
	runGit(t, dir, "cherry-pick", "-x", "main..PROJ-4-feature")
	runGit(t, dir, "checkout", "UAT")
	runGit(t, dir, "merge", "--no-ff", "-m", "Merge pull request #9 from acme/deploy/PROJ-4-to-UAT", "deploy/PROJ-4-to-UAT")

	// Publish remote-tracking refs without a real remote.
	for _, name := range []string{"main", "UAT", "PROJ-4-feature", "deploy/PROJ-4-to-UAT"} {
		runGit(t, dir, "update-ref", "refs/remotes/origin/"+name, name)
	}

	opts := release.Options{
		Environments:      []string{"UAT"},
		Production:        "main",
		ReleasePattern:    "Release/*",
		CandidateRequires: []string{"UAT"},
		TicketPatterns:    []string{`PROJ-?[0-9]+`},
		Now:               time.Now(),
		// The default branchFormat, "deploy/{{ticket}}-to-{{target}}".
		IsPromotionBranch: defaultPromotionShape.MatchString,
	}
	ctx := context.Background()
	var reader release.GitReader = git.New(exec.NewOSRunner())

	facts, err := release.Collect(ctx, reader, dir, opts)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	board := release.Classify(facts, opts)
	release.CompareBases(ctx, reader, dir, &board, facts, opts)

	if !reflect.DeepEqual(keysOf(board.Stories), []string{"PROJ-4"}) {
		t.Fatalf("keys = %v, want [PROJ-4]", keysOf(board.Stories))
	}
	four := board.Stories[0]
	if four.State != release.StateCandidate || four.InProduction {
		t.Errorf("PROJ-4 State/InProduction = %v/%v, want StateCandidate/false", four.State, four.InProduction)
	}
	if four.Branch != "PROJ-4-feature" {
		t.Errorf("PROJ-4 Branch = %q, want PROJ-4-feature", four.Branch)
	}
	if merges := four.Merges["UAT"]; len(merges) != 1 || merges[0].PR != 9 || merges[0].Branch != "deploy/PROJ-4-to-UAT" {
		t.Errorf("PROJ-4 Merges[UAT] = %+v, want the single PR 9 merge of deploy/PROJ-4-to-UAT", merges)
	}
	// The three cherry-picked commits, all with an equivalent in the base.
	if want := (release.BaseCheck{Status: release.BaseMatches, Total: 3}); four.Base != want {
		t.Errorf("PROJ-4 Base = %+v, want %+v", four.Base, want)
	}
}
