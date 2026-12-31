package analyzer

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func TestRunDiff_ScansTargetFirstThenSource(t *testing.T) {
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
	write("code-analyzer.yml", "engines: {}\n")
	write("force-app/a.js", "v1\n")
	runGit("add", ".")
	runGit("commit", "-m", "base")
	runGit("update-ref", "refs/remotes/origin/main", "HEAD")

	runGit("checkout", "-b", "deploy/PROJ-1-to-main")
	write("force-app/a.js", "v2\n")
	write("force-app/new.js", "new\n")
	runGit("add", ".")
	runGit("commit", "-m", "feature")

	var scanWorkspaces []string
	var scanTargets [][]string
	runner := &fakeRunner{
		run: func(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
			if req.Name == "sf" {
				var outPath string
				var targets []string
				for i := 0; i < len(req.Args); i++ {
					if req.Args[i] == "--output-file" && i+1 < len(req.Args) {
						outPath = req.Args[i+1]
					}
					if req.Args[i] == "--target" && i+1 < len(req.Args) {
						targets = append(targets, req.Args[i+1])
					}
				}
				scanWorkspaces = append(scanWorkspaces, req.Dir)
				scanTargets = append(scanTargets, targets)
				var payload string
				if len(scanWorkspaces) == 1 {
					// Target scan: 1 existing violation on force-app/a.js.
					payload = `{"violations":[{"rule":"no-magic-numbers","engine":"eslint","severity":3,"message":"old","locations":[{"file":"force-app/a.js","startLine":1,"startColumn":1}]}]}`
				} else {
					// Source scan: 2 violations on force-app/a.js (+1) and 1 on force-app/new.js (+1).
					payload = `{"violations":[
						{"rule":"no-magic-numbers","engine":"eslint","severity":3,"message":"old","locations":[{"file":"force-app/a.js","startLine":1,"startColumn":1}]},
						{"rule":"no-magic-numbers","engine":"eslint","severity":3,"message":"new","locations":[{"file":"force-app/a.js","startLine":2,"startColumn":1}]},
						{"rule":"no-console","engine":"eslint","severity":2,"message":"console","locations":[{"file":"force-app/new.js","startLine":1,"startColumn":1}]}
					]}`
				}
				if err := os.WriteFile(outPath, []byte(payload), 0o600); err != nil {
					return exec.CommandResult{}, err
				}
				return exec.CommandResult{ExitCode: 0}, nil
			}
			return exec.NewOSRunner().Run(ctx, req)
		},
	}

	g := git.New(exec.NewOSRunner())
	svc := New(runner)
	res, err := svc.RunDiff(context.Background(), g, DiffRequest{
		GitRoot:        repo,
		ProjectDir:     repo,
		TargetBranch:   "main",
		ConfigFile:     "code-analyzer.yml",
		FailOnIncrease: true,
	})
	if err != nil {
		t.Fatalf("RunDiff: %v", err)
	}
	if len(scanWorkspaces) != 2 {
		t.Fatalf("expected 2 sf scans (target then source), got %d", len(scanWorkspaces))
	}
	if !strings.Contains(scanWorkspaces[0], "deploydeck-worktree-") {
		t.Errorf("first scan must run in temp worktree, got %q", scanWorkspaces[0])
	}
	if len(scanTargets[0]) != 1 || scanTargets[0][0] != "force-app/a.js" {
		t.Errorf("target scan should only include pre-existing file, got %v", scanTargets[0])
	}
	if scanWorkspaces[1] != repo {
		t.Errorf("second scan must run in project dir %q, got %q", repo, scanWorkspaces[1])
	}
	if len(scanTargets[1]) != 2 {
		t.Errorf("source scan should include both affected files, got %v", scanTargets[1])
	}
	if res.Passed {
		t.Fatalf("expected Passed=false, got %+v", res)
	}
	if res.AffectedFiles != 2 || res.TargetScannedFiles != 1 {
		t.Errorf("counts = (%d, %d), want (2, 1)", res.AffectedFiles, res.TargetScannedFiles)
	}
	if len(res.Increased) != 2 {
		t.Fatalf("expected 2 increased rules, got %+v", res.Increased)
	}
}
