package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

func TestComposeAppDeps_WiresTheFlowServicesAndRoots(t *testing.T) {
	runner := exec.NewFakeRunner()
	g := git.New(runner)
	cfg := config.Config{BranchFormat: config.DefaultBranchFormat}
	r := roots{GitRoot: "/repo", ProjectDir: "/repo/sfdx", ArtifactsRoot: "/repo/sfdx", ConfigDir: "/repo"}

	deps := composeAppDeps(runner, g, cfg, r)

	if deps.Git != g || deps.SF == nil || deps.Delta == nil || deps.GH == nil || deps.Runs == nil || deps.NewChecker == nil {
		t.Errorf("a flow service is missing: %+v", deps)
	}
	if deps.GitRoot != "/repo" || deps.ProjectDir != "/repo/sfdx" || deps.ArtifactsRoot != "/repo/sfdx" || deps.Dir != "" {
		t.Errorf("roots = %q %q %q (Dir %q)", deps.GitRoot, deps.ProjectDir, deps.ArtifactsRoot, deps.Dir)
	}
	if deps.Config.BranchFormat != config.DefaultBranchFormat {
		t.Errorf("config was not passed through: %+v", deps.Config)
	}
	// AI is off in this config, and the terminal-only collaborators belong
	// to the TUI alone.
	if deps.GenerateSummary != nil || deps.Edit != nil || deps.CheckUpdate != nil || deps.CanUpgrade || deps.ReleasesURL != "" {
		t.Errorf("unexpected optional collaborators: %+v", deps)
	}
}

func TestDefaultAgentDeps_CleanupReleasesTheInstanceLock(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploydeck.yaml"), []byte(planConfigYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	deps, cleanup, err := defaultAgentDeps(dir)
	if err != nil {
		t.Fatalf("defaultAgentDeps: %v", err)
	}
	checker, err := deps.NewChecker()
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	if _, err := checker.CheckLock(context.Background()); err != nil {
		t.Fatalf("CheckLock: %v", err)
	}
	lockPath := filepath.Join(dir, ".deploydeck", "lock")
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("the prerequisite check should have taken the lock: %v", err)
	}

	cleanup()

	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Errorf("the lock outlived the command (stat err = %v)", err)
	}
}

func TestDefaultAgentDeps_ConfigErrorStillReturnsACleanup(t *testing.T) {
	_, cleanup, err := defaultAgentDeps(t.TempDir())
	if err == nil {
		t.Fatal("a directory without deploydeck.yaml must fail")
	}
	cleanup() // must be callable
}

func TestEmitOutcome_ExitStatusFollowsTheOutcome(t *testing.T) {
	held := app.Outcome{
		Status:          app.StatusHeld,
		Ticket:          "PROJ-1",
		Target:          "UAT",
		Steps:           []app.OutcomeStep{{Label: "rama de promoción", Status: "done"}, {Label: "cherry-picks", Status: "held"}},
		HoldReason:      "el cherry-pick tiene conflictos",
		AllowedActions:  []string{app.ActionContinue, app.ActionAbort},
		ConflictedFiles: []string{"a.cls"},
		RunID:           "r1",
	}

	var out bytes.Buffer
	err := emitOutcome(&out, "promote", held, false)
	var ee exitError
	if !errors.As(err, &ee) || exitCodeFor(err) != 2 {
		t.Fatalf("err = %v, want exit status 2", err)
	}
	want := "Status:  held\n" +
		"Ticket:  PROJ-1\n" +
		"Target:  UAT\n" +
		"Steps:\n" +
		"  [done] rama de promoción\n" +
		"  [held] cherry-picks\n" +
		"Hold:    el cherry-pick tiene conflictos\n" +
		"Actions: continue, abort\n" +
		"Conflicts:\n" +
		"  - a.cls\n" +
		"Run:     r1\n"
	if out.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", out.String(), want)
	}

	// An error outcome is a plain error for main to print, never an exitError.
	out.Reset()
	err = emitOutcome(&out, "plan", app.Outcome{Status: app.StatusError, Error: "boom"}, false)
	if err == nil || err.Error() != "plan: boom" || errors.As(err, &ee) || out.Len() != 0 {
		t.Errorf("err = %v, stdout = %q", err, out.String())
	}

	// A successful outcome returns no error in either form.
	for _, asJSON := range []bool{false, true} {
		out.Reset()
		if err := emitOutcome(&out, "plan", app.Outcome{Status: app.StatusPlanned}, asJSON); err != nil {
			t.Errorf("json=%v: err = %v", asJSON, err)
		}
	}
	if out.String() != "{\n  \"status\": \"planned\"\n}\n" {
		t.Errorf("JSON = %q", out.String())
	}
}
