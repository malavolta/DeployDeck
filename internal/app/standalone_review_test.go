package app

import (
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/profileguard"
)

func TestStandaloneReview_MenuToCodeAnalyzerAndProfileGuard(t *testing.T) {
	cfg := codeAnalyzerConfig()
	pgEnabled := true
	cfg.ProfileGuard.Enabled = &pgEnabled

	m := New(Deps{
		Dir:          "/repo",
		Config:       cfg,
		Analyzer:     analyzer.New(&exec.FakeRunner{}),
		ProfileGuard: profileguard.New(),
	})
	m.state = StateMainMenu
	m.menuCursor = 3 // Revisar rama (Code Analyzer + Perfiles)

	// Enter from main menu sets standaloneMode = "review" and opens branch picker.
	m, _ = send(m, keyPress("enter"))
	if m.State() != StateDeltaSourceSelect || m.standaloneMode != "review" {
		t.Fatalf("expected StateDeltaSourceSelect with mode=review, got state=%v mode=%q", m.State(), m.standaloneMode)
	}
	if !strings.Contains(m.View(), "Revisar Rama") {
		t.Fatalf("expected review header in:\n%s", m.View())
	}

	// Pick a base branch and confirm -> enters StateCodeAnalyzer directly.
	m.branchList = []git.Branch{{Name: "origin/UAT"}}
	m.branchCursor = 0
	m, cmd := send(m, keyPress("enter"))
	if m.State() != StateCodeAnalyzer || !m.analyzerLoading || cmd == nil {
		t.Fatalf("expected StateCodeAnalyzer loading, got state=%v loading=%v cmd=%v", m.State(), m.analyzerLoading, cmd != nil)
	}
	if m.plan.TargetBranch != "UAT" || m.plan.Ticket != "review-UAT" {
		t.Fatalf("unexpected plan: %+v", m.plan)
	}

	// Code Analyzer finishes WITH violations -> review mode still lets Enter inspect Profile Guard.
	m, _ = send(m, codeAnalyzerDoneMsg{
		result: analyzer.DiffResult{
			Passed:        false,
			AffectedFiles: 1,
			Increased:     []analyzer.RuleDelta{{File: "a.cls", Rule: "ApexDoc", Engine: "pmd", Before: 0, After: 1, Delta: 1}},
		},
	})
	if m.State() != StateCodeAnalyzer {
		t.Fatalf("expected to stay on StateCodeAnalyzer, got %v", m.State())
	}
	if !strings.Contains(m.View(), "ver perfiles") {
		t.Fatalf("expected footer hint 'ver perfiles' in:\n%s", m.View())
	}

	m, cmd = send(m, keyPress("enter"))
	if m.State() != StateProfileGuard || !m.profileGuardLoading || cmd == nil {
		t.Fatalf("expected StateProfileGuard loading, got state=%v loading=%v cmd=%v", m.State(), m.profileGuardLoading, cmd != nil)
	}

	// Profile Guard finishes -> Enter stays on StateProfileGuard with terminal notice (never enters QueueReview).
	m, _ = send(m, profileGuardDoneMsg{
		result: profileguard.CheckResult{ProfilesScanned: 1},
	})
	m, cmd = send(m, keyPress("enter"))
	if m.State() != StateProfileGuard || cmd != nil {
		t.Fatalf("expected terminal StateProfileGuard in review mode, got state=%v cmd=%v", m.State(), cmd != nil)
	}
	if !strings.Contains(m.notice, "modo revisión") {
		t.Fatalf("expected review mode terminal notice, got %q", m.notice)
	}

	// Esc walks back cleanly: ProfileGuard -> CodeAnalyzer -> DeltaSourceSelect -> MainMenu.
	m, _ = send(m, keyPress("esc"))
	if m.State() != StateCodeAnalyzer {
		t.Fatalf("expected Esc from ProfileGuard to return to StateCodeAnalyzer, got %v", m.State())
	}
	m, _ = send(m, keyPress("esc"))
	if m.State() != StateDeltaSourceSelect {
		t.Fatalf("expected Esc from CodeAnalyzer in review mode to return to StateDeltaSourceSelect, got %v", m.State())
	}
	m, _ = send(m, keyPress("esc"))
	if m.State() != StateMainMenu {
		t.Fatalf("expected Esc from DeltaSourceSelect to return to StateMainMenu, got %v", m.State())
	}
}
