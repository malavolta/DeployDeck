package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

func codeAnalyzerConfig() config.Config {
	cfg := autoConfig()
	enabled := true
	failOnIncrease := true
	cfg.CodeAnalyzer = config.CodeAnalyzerConfig{
		Enabled:        &enabled,
		ConfigFile:     "code-analyzer.yml",
		FailOnIncrease: &failOnIncrease,
	}
	return cfg
}

func TestCodeAnalyzer_AutoAdvancesWhenPassed(t *testing.T) {
	m := New(Deps{
		Dir:      "/repo",
		Config:   codeAnalyzerConfig(),
		Analyzer: analyzer.New(&exec.FakeRunner{}),
	})
	m.pilot = pilot{auto: true}
	m.state = StatePackageReview
	m.plan.TargetBranch = "UAT"

	m, cmd := m.confirmPackageReview()
	if m.State() != StateCodeAnalyzer || !m.analyzerLoading || cmd == nil {
		t.Fatalf("expected StateCodeAnalyzer loading, got state=%v loading=%v cmd=%v", m.State(), m.analyzerLoading, cmd != nil)
	}

	m, _ = send(m, codeAnalyzerDoneMsg{
		result: analyzer.DiffResult{Passed: true, AffectedFiles: 2, TargetScannedFiles: 1},
	})
	if m.State() != StateQueueReview {
		t.Fatalf("expected pilot to advance to StateQueueReview on pass, got %v", m.State())
	}
}

func TestCodeAnalyzer_BlocksOnViolationsAndReportsOutcome(t *testing.T) {
	m := New(Deps{
		Dir:      "/repo",
		Config:   codeAnalyzerConfig(),
		Analyzer: analyzer.New(&exec.FakeRunner{}),
	})
	m.pilot = pilot{auto: true}
	m.state = StateCodeAnalyzer
	m.analyzerLoading = true

	res := analyzer.DiffResult{
		Passed:             false,
		AffectedFiles:      2,
		TargetScannedFiles: 1,
		Increased: []analyzer.RuleDelta{
			{File: "force-app/a.js", Engine: "eslint", Rule: "no-magic-numbers", Before: 1, After: 3, Delta: 2},
		},
		NewViolations: []analyzer.Violation{
			{File: "force-app/a.js", Engine: "eslint", Rule: "no-magic-numbers", Severity: 3, Line: 10, Message: "No magic number"},
		},
	}

	m, _ = send(m, codeAnalyzerDoneMsg{result: res})
	if m.State() != StateCodeAnalyzer {
		t.Fatalf("expected run to pause on StateCodeAnalyzer, got %v", m.State())
	}
	if !m.pilot.paused || m.pilot.hold != holdCodeAnalyzerViolations {
		t.Fatalf("pilot = %+v, want paused with %q", m.pilot, holdCodeAnalyzerViolations)
	}

	// Pressing Enter MUST NOT advance past violations.
	m, cmd := press(m, "enter")
	if m.State() != StateCodeAnalyzer || cmd != nil {
		t.Fatalf("Enter must be blocked on violations, got state=%v cmd=%v", m.State(), cmd != nil)
	}

	// View must show summary and violation detail.
	view := m.View()
	for _, want := range []string{
		"automático en pausa: " + holdCodeAnalyzerViolations,
		"force-app/a.js · no-magic-numbers (eslint): 1 → 3 (+2)",
		"force-app/a.js:10 · [sev 3] no-magic-numbers · No magic number",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}

	// Headless Outcome must be held with exit code 2, no allowedActions, and structured payload.
	out := m.Outcome()
	if out.Status != StatusHeld || out.ExitCode() != 2 {
		t.Fatalf("outcome status=%q exit=%d, want held/2", out.Status, out.ExitCode())
	}
	if out.HoldReason != holdCodeAnalyzerViolations {
		t.Errorf("holdReason = %q, want %q", out.HoldReason, holdCodeAnalyzerViolations)
	}
	if len(out.AllowedActions) != 0 {
		t.Errorf("expected no allowedActions when blocked, got %v", out.AllowedActions)
	}
	if out.CodeAnalyzer == nil || len(out.CodeAnalyzer.Increased) != 1 || len(out.CodeAnalyzer.Violations) != 1 {
		t.Fatalf("unexpected outcome codeAnalyzer payload: %+v", out.CodeAnalyzer)
	}

	// Retry ('r') starts a fresh scan; passing advances automatically.
	m, cmd = press(m, "r")
	if !m.analyzerLoading || cmd == nil {
		t.Fatalf("expected 'r' to re-run analyzer, loading=%v cmd=%v", m.analyzerLoading, cmd != nil)
	}
	m, _ = send(m, codeAnalyzerDoneMsg{result: analyzer.DiffResult{Passed: true, AffectedFiles: 2}})
	if m.State() != StateQueueReview {
		t.Fatalf("expected pilot to resume to StateQueueReview after fix, got %v", m.State())
	}
}

func TestCodeAnalyzer_ErrorBlocksAdvance(t *testing.T) {
	m := New(Deps{
		Dir:      "/repo",
		Config:   codeAnalyzerConfig(),
		Analyzer: analyzer.New(&exec.FakeRunner{}),
	})
	m.pilot = pilot{auto: true}
	m.state = StateCodeAnalyzer
	m.analyzerLoading = true

	m, _ = send(m, codeAnalyzerDoneMsg{err: errors.New("boom")})
	if m.State() != StateCodeAnalyzer || !m.pilot.paused || m.pilot.hold != holdCodeAnalyzerFailed {
		t.Fatalf("expected paused error state, got state=%v pilot=%+v", m.State(), m.pilot)
	}
	m, cmd := press(m, "enter")
	if m.State() != StateCodeAnalyzer || cmd != nil {
		t.Fatalf("Enter must be blocked on error, got state=%v cmd=%v", m.State(), cmd != nil)
	}
}

func TestPrereq_CodeAnalyzerPluginInstallConfirmation(t *testing.T) {
	fr := exec.NewFakeRunner()
	fr.When("sf", []string{"plugins", "install", "code-analyzer"}, exec.CommandResult{ExitCode: 0})
	m := New(Deps{
		Dir:    "/repo",
		SF:     salesforce.New(fr),
		Config: codeAnalyzerConfig(),
	})
	m.state = StatePrereqCheck
	m.checks = []prereq.PrereqCheck{
		{Name: prereq.NameCodeAnalyzerPlugin, Status: prereq.StatusBlocking, FixCommand: prereq.FixCommandCodeAnalyzerInstall},
	}

	if !strings.Contains(m.View(), "i instalar code-analyzer") {
		t.Fatalf("expected install footer hint when plugin missing:\n%s", m.View())
	}

	// 'i' asks for confirmation; 'n' cancels.
	m, cmd := press(m, "i")
	if !m.pluginInstallConfirm || cmd != nil {
		t.Fatalf("expected install confirmation prompt, got confirm=%v cmd=%v", m.pluginInstallConfirm, cmd != nil)
	}
	m, _ = press(m, "n")
	if m.pluginInstallConfirm || m.pluginInstalling {
		t.Fatal("expected 'n' to cancel plugin install")
	}

	// 'i' then 'y' launches install command.
	m, _ = press(m, "i")
	m, cmd = press(m, "y")
	if !m.pluginInstalling || cmd == nil {
		t.Fatalf("expected 'y' to start plugin install, installing=%v cmd=%v", m.pluginInstalling, cmd != nil)
	}
	m, _ = send(m, pluginInstallDoneMsg{})
	if m.pluginInstalling || m.pluginInstallErr != nil {
		t.Fatalf("expected install completion to clear flags, installing=%v err=%v", m.pluginInstalling, m.pluginInstallErr)
	}
}
