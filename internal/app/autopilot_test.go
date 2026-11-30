package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/delta"
	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/provenance"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

const (
	pilotBranch = "deploy/PROJ-1-to-UAT"
	pauseLine   = "automático en pausa: "
)

// autoConfig is testConfig() as config.Load would default it: automatic, with
// the formula PR title.
func autoConfig() config.Config {
	c := testConfig()
	c.Automation.Mode = config.AutomationModeAuto
	c.Automation.PRTitle = config.AutomationPRTitleFormula
	return c
}

// planPreview is a model waiting on the plan preview for PROJ-1 -> UAT.
func planPreview(deps Deps) Model {
	m := New(deps)
	m.state = StatePlanPreview
	m.plan = git.DeploymentPlan{Ticket: "PROJ-1", TargetBranch: "UAT", SandboxAlias: "UAT_SBX"}
	m.branchName = pilotBranch
	return m
}

// confirmPlan presses enter on the plan preview, the only way a run starts
// (and the only way the pilot is armed).
func confirmPlan(t *testing.T, deps Deps) Model {
	t.Helper()
	m, _ := press(planPreview(deps), "enter")
	if m.State() != StateBranchCreation {
		t.Fatalf("enter on the plan preview should create the branch, got %v", m.State())
	}
	return m
}

// send feeds one message through Update.
func send(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

// drain runs every non-tick command in cmd and returns the messages produced.
func drain(cmd tea.Cmd) []tea.Msg {
	if cmd == nil || isTick(cmd) {
		return nil
	}
	if !isBatch(cmd) {
		if msg := cmd(); msg != nil {
			return []tea.Msg{msg}
		}
		return nil
	}
	var out []tea.Msg
	for _, c := range cmd().(tea.BatchMsg) {
		out = append(out, drain(c)...)
	}
	return out
}

// one drains cmd and requires exactly one message.
func one(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	msgs := drain(cmd)
	if len(msgs) != 1 {
		t.Fatalf("expected exactly one message, got %d: %#v", len(msgs), msgs)
	}
	return msgs[0]
}

// pushRunner is the fake behind pushGit, kept so push calls can be counted.
func pushRunner(pushOK bool) *execpkg.FakeRunner {
	fr := execpkg.NewFakeRunner()
	fr.When("git", []string{"rev-parse", "--show-toplevel"}, execpkg.CommandResult{ExitCode: 0, Stdout: []byte("/repo")})
	result := execpkg.CommandResult{ExitCode: 0}
	if !pushOK {
		result = execpkg.CommandResult{ExitCode: 1, Stderr: []byte("permission denied")}
	}
	fr.When("git", []string{"push", "-u", "origin", pilotBranch}, result)
	fr.When("git", []string{"remote", "get-url", "origin"}, execpkg.CommandResult{ExitCode: 0, Stdout: []byte("git@github.com:org/repo.git")})
	return fr
}

func pushCalls(fr *execpkg.FakeRunner) int {
	n := 0
	for _, c := range fr.Calls {
		if c.Name == "git" && len(c.Args) > 0 && c.Args[0] == "push" {
			n++
		}
	}
	return n
}

// validated returns a confirmed run polling its validation, one successful
// report away from the success screen.
func validated(t *testing.T, deps Deps) Model {
	t.Helper()
	m := confirmPlan(t, deps)
	m.plan.PromotionBranch = pilotBranch
	m.state = StateValidationPolling
	m.pollDeadline = m.now().Add(time.Hour)
	return m
}

func succeededReport() reportDoneMsg {
	return reportDoneMsg{report: salesforce.DeployReport{Status: "Succeeded"}}
}

// pushed returns a confirmed run whose push is in flight, waiting for the PR
// preparation data.
func pushed(t *testing.T, deps Deps) Model {
	t.Helper()
	m := confirmPlan(t, deps)
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePushPreparation
	m.pushPhase = pushPushing
	return m
}

func requirePause(t *testing.T, m Model, reason string) {
	t.Helper()
	if v := m.View(); !strings.Contains(v, pauseLine+reason) {
		t.Fatalf("view should show %q\n%s", pauseLine+reason, v)
	}
}

func requireNoPause(t *testing.T, m Model) {
	t.Helper()
	if v := m.View(); strings.Contains(v, pauseLine) {
		t.Fatalf("view must not show a pause line\n%s", v)
	}
}

func cleanSummary() delta.PackageSummary {
	return delta.PackageSummary{Types: []delta.MetadataTypeSummary{{Name: "ApexClass", Count: 1}}}
}

func TestPilot_CleanVerificationAdvancesOnlyInAuto(t *testing.T) {
	auto := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	auto, _ = send(auto, branchCreatedMsg{})
	auto, cmd := send(auto, verifyDoneMsg{})
	if auto.State() != StateDeltaGeneration {
		t.Fatalf("auto: a clean verification should reach StateDeltaGeneration, got %v", auto.State())
	}
	if cmd == nil {
		t.Fatal("auto: entering delta generation should return the delta command")
	}
	requireNoPause(t, auto)

	manual := confirmPlan(t, Deps{Dir: "/repo", Config: testConfig()})
	manual, _ = send(manual, branchCreatedMsg{})
	manual, cmd = send(manual, verifyDoneMsg{})
	if manual.State() != StatePickVerification {
		t.Fatalf("manual: verification must wait for enter, got %v", manual.State())
	}
	if cmd != nil {
		t.Fatal("manual: verification must not run a command")
	}
	requireNoPause(t, manual)
}

func TestPilot_PartialPromotionHoldsThenContinues(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m, _ = send(m, branchCreatedMsg{})
	m, cmd := send(m, verifyDoneMsg{verification: git.PickVerification{PartialFiles: []string{"force-app/A.cls"}}})
	if m.State() != StatePickVerification {
		t.Fatalf("a partial promotion should hold on StatePickVerification, got %v", m.State())
	}
	if cmd != nil {
		t.Fatal("a held checkpoint must not run a command")
	}
	requirePause(t, m, "la promoción es parcial: revisa los ficheros marcados")

	m, _ = press(m, "enter")
	if m.State() != StateDeltaGeneration {
		t.Fatalf("enter should continue to StateDeltaGeneration, got %v", m.State())
	}
	requireNoPause(t, m)

	m, _ = send(m, deltaDoneMsg{summary: cleanSummary()})
	if m.State() != StateQueueReview {
		t.Fatalf("the pilot should keep going after the user continues, got %v", m.State())
	}
}

func TestPilot_UncleanPickHolds(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m, _ = send(m, branchCreatedMsg{})
	m.aborted = true
	m, _ = send(m, verifyDoneMsg{})
	if m.State() != StatePickVerification {
		t.Fatalf("an unclean pick should hold on StatePickVerification, got %v", m.State())
	}
	requirePause(t, m, "el cherry-pick no terminó limpiamente")
}

func TestPilot_PackageReviewHolds(t *testing.T) {
	cases := []struct {
		name    string
		summary delta.PackageSummary
		reason  string
	}{
		{"empty", delta.PackageSummary{Empty: true}, "el package está vacío"},
		{"sensitive", delta.PackageSummary{Types: cleanSummary().Types, SensitiveTypes: []string{"Profile"}}, "el package incluye tipos sensibles"},
		{"destructive", delta.PackageSummary{Types: cleanSummary().Types, HasDestructive: true}, "el package incluye cambios destructivos"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
			m.state = StateDeltaGeneration
			m, cmd := send(m, deltaDoneMsg{summary: tc.summary})
			if m.State() != StatePackageReview {
				t.Fatalf("should hold on StatePackageReview, got %v", m.State())
			}
			if cmd != nil {
				t.Fatal("a held checkpoint must not run a command")
			}
			requirePause(t, m, tc.reason)
		})
	}

	t.Run("clean advances", func(t *testing.T) {
		m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
		m.state = StateDeltaGeneration
		m, cmd := send(m, deltaDoneMsg{summary: cleanSummary()})
		if m.State() != StateQueueReview {
			t.Fatalf("a clean package should reach StateQueueReview, got %v", m.State())
		}
		if cmd == nil {
			t.Fatal("entering the queue review should return the queue command")
		}
		requireNoPause(t, m)
	})

	t.Run("empty continues after the override", func(t *testing.T) {
		m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
		m.state = StateDeltaGeneration
		m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
		if m.State() != StatePackageReview {
			t.Fatalf("an empty package should hold on StatePackageReview, got %v", m.State())
		}
		// The override is the user's explicit decision: it clears the blocker.
		m, _ = press(m, "o")
		if m.State() != StateQueueReview {
			t.Fatalf("the override should continue to StateQueueReview, got %v", m.State())
		}
		requireNoPause(t, m)
	})

	t.Run("manual waits on a clean package", func(t *testing.T) {
		m := confirmPlan(t, Deps{Dir: "/repo", Config: testConfig()})
		m.state = StateDeltaGeneration
		m, _ = send(m, deltaDoneMsg{summary: cleanSummary()})
		if m.State() != StatePackageReview {
			t.Fatalf("manual: package review must wait for enter, got %v", m.State())
		}
	})
}

// queueLoading returns a confirmed run waiting for its queue query.
func queueLoading(t *testing.T, cfg config.Config) Model {
	t.Helper()
	m := confirmPlan(t, Deps{Dir: "/repo", Config: cfg})
	m.state = StatePackageReview
	m.summary = cleanSummary()
	m, _ = press(m, "enter")
	if m.State() != StateQueueReview {
		t.Fatalf("enter on the package review should open the queue, got %v", m.State())
	}
	return m
}

func TestPilot_Queue(t *testing.T) {
	t.Run("success advances", func(t *testing.T) {
		m, cmd := send(queueLoading(t, autoConfig()), queueDoneMsg{})
		if m.State() != StateValidationStart {
			t.Fatalf("a successful queue should reach StateValidationStart, got %v", m.State())
		}
		if cmd == nil {
			t.Fatal("entering validation should return the validate command")
		}
	})

	t.Run("failure holds", func(t *testing.T) {
		m, cmd := send(queueLoading(t, autoConfig()), queueDoneMsg{err: errStub})
		if m.State() != StateQueueReview {
			t.Fatalf("a failed queue should hold on StateQueueReview, got %v", m.State())
		}
		if cmd != nil {
			t.Fatal("a held checkpoint must not run a command")
		}
		requirePause(t, m, "no se pudo consultar la cola de deploys")
	})

	t.Run("manual waits", func(t *testing.T) {
		m, _ := send(queueLoading(t, testConfig()), queueDoneMsg{})
		if m.State() != StateQueueReview {
			t.Fatalf("manual: the queue must wait for enter, got %v", m.State())
		}
	})
}

func TestPilot_ConfiguredStopHoldsUntilEnter(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointQueue}

	m, cmd := send(queueLoading(t, cfg), queueDoneMsg{})
	if m.State() != StateQueueReview {
		t.Fatalf("stops: [queue] should hold on StateQueueReview, got %v", m.State())
	}
	if cmd != nil {
		t.Fatal("a held checkpoint must not run a command")
	}
	requirePause(t, m, "parada configurada en automation.stops")

	m, _ = press(m, "enter")
	if m.State() != StateValidationStart {
		t.Fatalf("enter should continue to StateValidationStart, got %v", m.State())
	}
	requireNoPause(t, m)
}

func TestPilot_PushesFromSucceededWithNoKey(t *testing.T) {
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, cmd := send(m, succeededReport())
	if m.State() != StatePushPreparation || m.pushPhase != pushPushing {
		t.Fatalf("the pilot should be pushing, got state %v phase %v", m.State(), m.pushPhase)
	}
	if pd, ok := one(t, cmd).(pushDoneMsg); !ok || pd.err != nil {
		t.Fatalf("expected a successful pushDoneMsg, got %#v", pd)
	}
	if !calledWith(fr, "git", "push", "-u", "origin", pilotBranch) {
		t.Fatalf("the push command should have run; calls: %v", fr.Calls)
	}

	manualFR := pushRunner(true)
	manual := validated(t, Deps{Dir: "/repo", Config: testConfig(), Git: git.New(manualFR)})
	manual, cmd = send(manual, succeededReport())
	if manual.State() != StateSucceeded {
		t.Fatalf("manual: the success screen must wait for p, got %v", manual.State())
	}
	drain(cmd)
	if n := pushCalls(manualFR); n != 0 {
		t.Fatalf("manual: no push without a key, got %d", n)
	}
}

func TestPilot_PushStopWaitsForP(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointPush}
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: cfg, Git: git.New(fr)})
	m, _ = send(m, succeededReport())
	if m.State() != StateSucceeded {
		t.Fatalf("stops: [push] should hold on StateSucceeded, got %v", m.State())
	}
	requirePause(t, m, "parada configurada en automation.stops")

	// p is the push decision: the push confirm then advances on its own.
	m, cmd := press(m, "p")
	if m.State() != StatePushPreparation || m.pushPhase != pushPushing {
		t.Fatalf("p should push without a second key, got state %v phase %v", m.State(), m.pushPhase)
	}
	drain(cmd)
	if n := pushCalls(fr); n != 1 {
		t.Fatalf("expected exactly one push, got %d", n)
	}
}

// failedPush returns a run held on pushConfirm after the pilot's push failed.
func failedPush(t *testing.T) (Model, *execpkg.FakeRunner) {
	t.Helper()
	fr := pushRunner(false)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, cmd := send(m, succeededReport())
	m, cmd = send(m, one(t, cmd))
	if m.State() != StatePushPreparation || m.pushPhase != pushConfirm {
		t.Fatalf("a failed push should return to pushConfirm, got state %v phase %v", m.State(), m.pushPhase)
	}
	if cmd != nil {
		t.Fatal("a failed push must not run a command")
	}
	return m, fr
}

func TestPilot_FailedPushHoldsAndPRetries(t *testing.T) {
	m, fr := failedPush(t)
	requirePause(t, m, "el push falló")

	// Any later message must not retry the push on its own.
	m, cmd := send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(cmd)
	if n := pushCalls(fr); n != 1 {
		t.Fatalf("a failed push must not retry on its own, got %d push calls", n)
	}

	m, cmd = press(m, "p")
	if m.pushPhase != pushPushing {
		t.Fatalf("p should retry the push, got phase %v", m.pushPhase)
	}
	drain(cmd)
	if n := pushCalls(fr); n != 2 {
		t.Fatalf("p should run the push once more, got %d push calls", n)
	}
	requireNoPause(t, m)
}

func TestPilot_AuthenticatedGhCreatesOnePRWithFormulaTitle(t *testing.T) {
	fr := ghRunner("authed")
	title := github.SuggestedTitle("PROJ-1", "UAT")
	cannPRCreate(fr, "UAT", pilotBranch, title, provenance.RenderFooter(), execpkg.CommandResult{ExitCode: 0, Stdout: []byte("https://github.com/org/repo/pull/7\n")})
	aiCalls := 0
	m := pushed(t, Deps{Dir: "/repo", Config: autoConfig(), GH: github.New(fr), GenerateSummary: aiDep("AI title", "AI body", &aiCalls)})

	m, cmd := send(m, prepDoneMsg{auth: github.AuthAuthenticated})
	if m.pushPhase != pushPRCreating {
		t.Fatalf("the pilot should be creating the PR, got phase %v", m.pushPhase)
	}
	if m.aiPending {
		t.Fatal("the formula policy must not leave an AI suggestion pending")
	}
	created := one(t, cmd)
	if aiCalls != 0 {
		t.Fatalf("the formula policy must request no AI suggestion, got %d", aiCalls)
	}
	if !calledWith(fr, "gh", "pr", "create", "--base", "UAT", "--head", pilotBranch, "--title", title, "--body", provenance.RenderFooter()) {
		t.Fatalf("gh pr create should use the formula title; calls: %v", fr.Calls)
	}

	m, cmd = send(m, created)
	drain(cmd)
	m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(cmd)
	if n := prCreateCalls(fr); n != 1 {
		t.Fatalf("expected exactly one PR, got %d", n)
	}
	if m.pushPhase != pushReady || !strings.Contains(m.View(), "https://github.com/org/repo/pull/7") {
		t.Fatalf("the PR URL should be shown on pushReady, phase %v\n%s", m.pushPhase, m.View())
	}
	requireNoPause(t, m)
}

func TestPilot_UnauthenticatedGhCreatesNoPR(t *testing.T) {
	fr := ghRunner("unauthed")
	compare := "https://github.com/org/repo/compare/UAT...deploy/PROJ-1-to-UAT"
	m := pushed(t, Deps{Dir: "/repo", Config: autoConfig(), GH: github.New(fr)})

	m, cmd := send(m, prepDoneMsg{auth: github.AuthUnauthenticated, compareURL: compare})
	drain(cmd)
	m, cmd = send(m, tea.WindowSizeMsg{Width: 200, Height: 60})
	drain(cmd)
	if n := prCreateCalls(fr); n != 0 {
		t.Fatalf("no PR may be created without an authenticated gh, got %d", n)
	}
	if m.pushPhase != pushReady || !strings.Contains(m.View(), compare) {
		t.Fatalf("the compare URL should be shown on pushReady, phase %v\n%s", m.pushPhase, m.View())
	}
	requireNoPause(t, m)
}

func TestPilot_FailedPRCreationHoldsWithoutRetry(t *testing.T) {
	fr := ghRunner("authed")
	title := github.SuggestedTitle("PROJ-1", "UAT")
	cannPRCreate(fr, "UAT", pilotBranch, title, provenance.RenderFooter(), execpkg.CommandResult{ExitCode: 1, Stderr: []byte("boom")})
	m := pushed(t, Deps{Dir: "/repo", Config: autoConfig(), GH: github.New(fr)})

	m, cmd := send(m, prepDoneMsg{auth: github.AuthAuthenticated})
	m, cmd = send(m, one(t, cmd))
	if m.pushPhase != pushReady {
		t.Fatalf("a failed PR creation should hold on pushReady, got phase %v", m.pushPhase)
	}
	if cmd != nil {
		t.Fatal("a failed PR creation must not run a command")
	}
	requirePause(t, m, "la creación del PR falló")

	m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(cmd)
	if n := prCreateCalls(fr); n != 1 {
		t.Fatalf("a failed PR creation must not retry on its own, got %d", n)
	}
	if m.pushPhase != pushReady {
		t.Fatalf("the run should stay on pushReady, got phase %v", m.pushPhase)
	}
}

func TestPilot_BackKeyPauses(t *testing.T) {
	m, fr := failedPush(t)

	m, _ = press(m, "esc")
	if m.State() != StateSucceeded {
		t.Fatalf("esc on pushConfirm should return to StateSucceeded, got %v", m.State())
	}
	m, cmd := send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(cmd)
	if m.State() != StateSucceeded {
		t.Fatalf("a back key must pause the pilot, got %v", m.State())
	}
	if n := pushCalls(fr); n != 1 {
		t.Fatalf("a paused pilot must not push, got %d push calls", n)
	}
}

func TestPilot_EditKeyPauses(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m.state = StateDeltaGeneration
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Types: cleanSummary().Types, HasDestructive: true}})
	m, _ = press(m, "e")
	if m.State() != StateCommitSelection {
		t.Fatalf("e should edit the selection, got %v", m.State())
	}
	m.state = StatePickVerification
	m, _ = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
	if m.State() != StatePickVerification {
		t.Fatalf("an edit key must pause the pilot, got %v", m.State())
	}
}

func aiConfig() config.Config {
	cfg := autoConfig()
	cfg.Automation.PRTitle = config.AutomationPRTitleAI
	return cfg
}

func TestPilot_AIPolicyWaitsThenUsesTheSuggestion(t *testing.T) {
	fr := ghRunner("authed")
	aiTitle, aiBody := "PROJ-1 - AI drafted title", "AI drafted description"
	cannPRCreate(fr, "UAT", pilotBranch, aiTitle, aiBody+"\n\n"+provenance.RenderFooter(), execpkg.CommandResult{ExitCode: 0, Stdout: []byte("https://github.com/org/repo/pull/8\n")})
	m := pushed(t, Deps{Dir: "/repo", Config: aiConfig(), GH: github.New(fr), GenerateSummary: aiDep(aiTitle, aiBody, nil)})

	m, cmd := send(m, prepDoneMsg{auth: github.AuthAuthenticated})
	if !m.aiPending || m.pushPhase != pushReady {
		t.Fatalf("the pilot should wait for the suggestion, aiPending=%v phase %v", m.aiPending, m.pushPhase)
	}
	suggestion := one(t, cmd)
	if _, ok := suggestion.(aiSuggestDoneMsg); !ok {
		t.Fatalf("expected the AI suggestion request, got %#v", suggestion)
	}
	if n := prCreateCalls(fr); n != 0 {
		t.Fatalf("no PR may be created while the suggestion is pending, got %d", n)
	}

	m, cmd = send(m, suggestion)
	if m.pushPhase != pushPRCreating || !m.aiAccepted {
		t.Fatalf("the pilot should accept the suggestion and create the PR, phase %v accepted=%v", m.pushPhase, m.aiAccepted)
	}
	drain(cmd)
	if !calledWith(fr, "gh", "pr", "create", "--base", "UAT", "--head", pilotBranch, "--title", aiTitle, "--body", aiBody+"\n\n"+provenance.RenderFooter()) {
		t.Fatalf("gh pr create should use the AI title and description; calls: %v", fr.Calls)
	}
	if n := prCreateCalls(fr); n != 1 {
		t.Fatalf("expected exactly one PR, got %d", n)
	}
}

func TestPilot_AIPolicyFallsBackToFormulaOnFailure(t *testing.T) {
	fr := ghRunner("authed")
	title := github.SuggestedTitle("PROJ-1", "UAT")
	cannPRCreate(fr, "UAT", pilotBranch, title, provenance.RenderFooter(), execpkg.CommandResult{ExitCode: 0, Stdout: []byte("https://github.com/org/repo/pull/9\n")})
	failing := func(context.Context, string, []string, string) (string, string, error) {
		return "", "", errors.New("model offline")
	}
	m := pushed(t, Deps{Dir: "/repo", Config: aiConfig(), GH: github.New(fr), GenerateSummary: failing})

	m, cmd := send(m, prepDoneMsg{auth: github.AuthAuthenticated})
	m, cmd = send(m, one(t, cmd))
	if m.pushPhase != pushPRCreating || m.aiAccepted {
		t.Fatalf("a failed suggestion should fall back and create the PR, phase %v accepted=%v", m.pushPhase, m.aiAccepted)
	}
	drain(cmd)
	if !calledWith(fr, "gh", "pr", "create", "--base", "UAT", "--head", pilotBranch, "--title", title, "--body", provenance.RenderFooter()) {
		t.Fatalf("gh pr create should fall back to the formula title; calls: %v", fr.Calls)
	}
	if n := prCreateCalls(fr); n != 1 {
		t.Fatalf("expected exactly one PR, got %d", n)
	}
}

func TestPilot_RunRecordStoresAuto(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
		want bool
	}{
		{"auto", autoConfig(), true},
		{"manual", testConfig(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := runs.NewWriter(t.TempDir())
			m := confirmPlan(t, Deps{Dir: "/repo", Config: tc.cfg, Runs: w})
			send(m, branchCreatedMsg{})
			recs, err := w.List()
			if err != nil || len(recs) != 1 {
				t.Fatalf("expected one persisted run, got %d (err %v)", len(recs), err)
			}
			if recs[0].Auto != tc.want {
				t.Fatalf("Auto = %v, want %v", recs[0].Auto, tc.want)
			}
		})
	}
}

func TestPilot_ResumeRestoresAuto(t *testing.T) {
	polling := func(auto bool) Model {
		m := New(Deps{Dir: "/repo", Config: autoConfig()})
		m.state = StateRunHistory
		m.runs = []runs.Record{{RunID: "r1", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", JobID: "0Af1", Status: "InProgress", Auto: auto}}
		m, _ = press(m, "enter")
		if m.State() != StateValidationPolling {
			t.Fatalf("resume should re-attach polling, got %v", m.State())
		}
		m, _ = send(m, succeededReport())
		return m
	}
	if m := polling(true); m.State() != StatePushPreparation {
		t.Fatalf("a resumed automatic run should push on its own, got %v", m.State())
	}
	if m := polling(false); m.State() != StateSucceeded {
		t.Fatalf("a resumed manual run must wait on the success screen, got %v", m.State())
	}

	conflict := func(auto bool) Model {
		m := New(Deps{Dir: "/repo", Config: autoConfig()})
		m.state = StateRunHistory
		m.repoState = git.RepoState{InProgress: true, CurrentSHA: "abc123"}
		m.runs = []runs.Record{{RunID: "r1", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", Phase: "git-conflict", Commits: []string{"abc123"}, PickTotal: 1, Auto: auto}}
		m, _ = press(m, "enter")
		if m.State() != StateCherryPickConflict {
			t.Fatalf("resume should re-enter the conflict, got %v", m.State())
		}
		// The conflict is resolved outside and the verification comes back clean.
		m, _ = send(m, repoStateMsg{state: git.RepoState{Clean: true}})
		m, _ = send(m, verifyDoneMsg{})
		return m
	}
	if m := conflict(true); m.State() != StateDeltaGeneration {
		t.Fatalf("a resumed automatic run should continue after the conflict, got %v", m.State())
	}
	if m := conflict(false); m.State() != StatePickVerification {
		t.Fatalf("a resumed manual run must wait on the verification, got %v", m.State())
	}
}

func TestPilot_NeverArmsOutsideTheNormalPromotion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Model)
	}{
		{"re-promotion", func(m *Model) { m.sourceRunID = "prior-run" }},
		{"standalone delta", func(m *Model) { m.standaloneMode = "delta" }},
		{"standalone validate", func(m *Model) { m.standaloneMode = "validate" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := planPreview(Deps{Dir: "/repo", Config: autoConfig()})
			tc.setup(&m)
			if strings.Contains(m.View(), "continúa solo") {
				t.Fatalf("the plan preview must not announce the automatic flow\n%s", m.View())
			}
			m, _ = press(m, "enter")
			m, _ = send(m, branchCreatedMsg{})
			m, _ = send(m, verifyDoneMsg{})
			if m.State() != StatePickVerification {
				t.Fatalf("the pilot must not be armed, got %v", m.State())
			}
		})
	}

	t.Run("standalone validate success", func(t *testing.T) {
		m := New(Deps{Dir: "/repo", Config: autoConfig()})
		m.standaloneMode = "validate"
		m.state = StateValidationPolling
		m.pollDeadline = m.now().Add(time.Hour)
		m, _ = send(m, succeededReport())
		if m.State() != StateSucceeded {
			t.Fatalf("a standalone validation must stay on the success screen, got %v", m.State())
		}
	})
}

func TestPilot_PlanPreviewStatesTheConsentOnlyInAuto(t *testing.T) {
	const consent = "Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR."
	if v := planPreview(Deps{Dir: "/repo", Config: autoConfig()}).View(); !strings.Contains(v, consent) {
		t.Fatalf("auto: the plan preview should state the consent\n%s", v)
	}
	if v := planPreview(Deps{Dir: "/repo", Config: testConfig()}).View(); strings.Contains(v, "continúa solo") {
		t.Fatalf("manual: the plan preview must stay unchanged\n%s", v)
	}

	cfg := autoConfig()
	cfg.Automation.Environments = map[string]config.AutomationEnvConfig{"UAT": {Mode: config.AutomationModeManual}}
	if v := planPreview(Deps{Dir: "/repo", Config: cfg}).View(); strings.Contains(v, "continúa solo") {
		t.Fatalf("a manual target must not state the consent\n%s", v)
	}
}

// A partial validation success is not the clean result the pilot may push on
// its own.
func TestPilot_PartialValidationHoldsOnTheSuccessScreen(t *testing.T) {
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, cmd := send(m, reportDoneMsg{report: salesforce.DeployReport{Status: "SucceededPartial"}})
	if m.State() != StateSucceeded {
		t.Fatalf("a partial success should hold on StateSucceeded, got %v", m.State())
	}
	requirePause(t, m, "la validación no terminó en Succeeded")
	drain(cmd)
	if n := pushCalls(fr); n != 0 {
		t.Fatalf("no push on a partial success, got %d", n)
	}
}

// Reusing a branch with nothing new lands on the push confirmation without a
// validation in this run: the pilot must not push it unseen.
func TestPilot_PushConfirmWithoutValidationHolds(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePushPreparation
	m.pushPhase = pushConfirm
	m, cmd := send(m, tea.WindowSizeMsg{})
	if m.pushPhase != pushConfirm {
		t.Fatalf("an unvalidated run should hold on pushConfirm, got phase %v", m.pushPhase)
	}
	requirePause(t, m, "esta corrida no tiene una validación exitosa")
	drain(cmd)
	if n := pushCalls(fr); n != 0 {
		t.Fatalf("no push without a validation, got %d", n)
	}

	m, cmd = send(m, keyPress("p"))
	if m.pushPhase != pushPushing {
		t.Fatalf("p should push, got phase %v", m.pushPhase)
	}
	drain(cmd)
	if n := pushCalls(fr); n != 1 {
		t.Fatalf("p should push exactly once, got %d", n)
	}
}

// A validation from an earlier run in the same session says nothing about the
// run that starts when a new plan is confirmed.
func TestPilot_PreviousRunsValidationDoesNotCountForANewRun(t *testing.T) {
	fr := pushRunner(true)
	m := planPreview(Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m, _ = press(m, "enter")
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePushPreparation
	m.pushPhase = pushConfirm
	m, cmd := send(m, tea.WindowSizeMsg{})
	if m.pushPhase != pushConfirm {
		t.Fatalf("the new run has no validation: it should hold on pushConfirm, got phase %v", m.pushPhase)
	}
	requirePause(t, m, "esta corrida no tiene una validación exitosa")
	drain(cmd)
	if n := pushCalls(fr); n != 0 {
		t.Fatalf("no push without a validation in this run, got %d", n)
	}
}

// The pause line belongs to the screen the pilot paused on.
func TestPilot_PauseLineStaysOnItsScreen(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointPush}
	m := validated(t, Deps{Dir: "/repo", Config: cfg})
	m, _ = send(m, succeededReport())
	requirePause(t, m, "parada configurada en automation.stops")

	m.state = StateMainMenu
	requireNoPause(t, m)
}

// Once the user clears what held the pilot, it continues without another key.
func TestPilot_ClearedBlockerResumes(t *testing.T) {
	m, _ := send(queueLoading(t, autoConfig()), queueDoneMsg{err: errStub})
	requirePause(t, m, "no se pudo consultar la cola de deploys")

	m, _ = press(m, "r")
	if m.State() != StateQueueReview {
		t.Fatalf("r should retry the queue query in place, got %v", m.State())
	}
	m, cmd := send(m, queueDoneMsg{})
	if m.State() != StateValidationStart {
		t.Fatalf("a successful retry should continue to StateValidationStart, got %v", m.State())
	}
	if cmd == nil {
		t.Fatal("continuing should return the validate command")
	}
	requireNoPause(t, m)
}

// A configured stop is not a blocker: nothing clears it but the user's key.
func TestPilot_ConfiguredStopDoesNotResumeOnItsOwn(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointQueue}
	m, _ := send(queueLoading(t, cfg), queueDoneMsg{})
	m, cmd := send(m, tea.WindowSizeMsg{})
	if m.State() != StateQueueReview || cmd != nil {
		t.Fatalf("a configured stop must keep waiting, got state %v", m.State())
	}
	requirePause(t, m, "parada configurada en automation.stops")
}

// After a partial success, p on the success screen is the push decision: the
// push confirmation must not ask again.
func TestPilot_PartialValidationPushesAfterP(t *testing.T) {
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, _ = send(m, reportDoneMsg{report: salesforce.DeployReport{Status: "SucceededPartial"}})
	m, cmd := press(m, "p")
	if m.State() != StatePushPreparation || m.pushPhase != pushPushing {
		t.Fatalf("p should push, got state %v phase %v", m.State(), m.pushPhase)
	}
	requireNoPause(t, m)
	drain(cmd)
	if n := pushCalls(fr); n != 1 {
		t.Fatalf("p should push exactly once, got %d", n)
	}
}

// A run recorded as automatic resumes step by step when the configuration now
// makes its target manual.
func TestPilot_ResumeHonorsAManualConfiguration(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.state = StateRunHistory
	m.runs = []runs.Record{{RunID: "r1", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", JobID: "0Af1", Status: "InProgress", Auto: true}}
	m, _ = press(m, "enter")
	m, _ = send(m, succeededReport())
	if m.State() != StateSucceeded {
		t.Fatalf("a manual configuration must wait on the success screen, got %v", m.State())
	}
}

// Leaving the run for the main menu ends its automatic mode: whatever the
// user starts next (a standalone mode, a re-promotion) is not automatic.
func TestPilot_ReturningToTheMainMenuDisarms(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m.state = StateRunHistory
	m, _ = press(m, "esc")
	if m.State() != StateMainMenu {
		t.Fatalf("esc on the run history should return to the main menu, got %v", m.State())
	}

	m.plan.PromotionBranch = pilotBranch
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m.state = StateSucceeded
	m, cmd := send(m, tea.WindowSizeMsg{})
	if m.State() != StateSucceeded {
		t.Fatalf("a disarmed pilot must wait on the success screen, got %v", m.State())
	}
	drain(cmd)
	if n := pushCalls(fr); n != 0 {
		t.Fatalf("a disarmed pilot must not push, got %d", n)
	}
}

// An override given to one empty package says nothing about the next one.
func TestPilot_EmptyPackageOverrideDoesNotCarryOver(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m.emptyConfirmed = true // overridden for an earlier package of this session
	m.state = StateDeltaGeneration
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	if m.State() != StatePackageReview {
		t.Fatalf("a new empty package should hold on StatePackageReview, got %v", m.State())
	}
	requirePause(t, m, "el package está vacío")
}

// A blocker that appears on a screen paused by a configured stop replaces the
// stop as the reason shown; once it clears, the stop still waits for its key.
func TestPilot_BlockerReplacesTheStopReason(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointQueue}
	m, _ := send(queueLoading(t, cfg), queueDoneMsg{})
	requirePause(t, m, "parada configurada en automation.stops")

	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{err: errStub})
	requirePause(t, m, "no se pudo consultar la cola de deploys")

	m, _ = press(m, "r")
	m, cmd := send(m, queueDoneMsg{})
	if m.State() != StateQueueReview || cmd != nil {
		t.Fatalf("the configured stop must still wait after the retry, got %v", m.State())
	}
	requirePause(t, m, "parada configurada en automation.stops")
}

// A blocker that replaced a stop reason must not re-engage the pilot on a
// later checkpoint: the stop was never confirmed.
func TestPilot_StopSurvivesABlockerThatLeavesByPermissionDegrade(t *testing.T) {
	cfg := autoConfig()
	cfg.Automation.Stops = []string{config.CheckpointQueue}
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: cfg, Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePackageReview
	m.summary = cleanSummary()
	m, _ = press(m, "enter")
	m, _ = send(m, queueDoneMsg{})
	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{err: errStub})
	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
	m.state = StateValidationPolling
	m.pollDeadline = m.now().Add(time.Hour)
	m, cmd := send(m, succeededReport())
	drain(cmd)
	if m.State() != StateSucceeded || pushCalls(fr) != 0 {
		t.Fatalf("the queue stop was never confirmed: state %v, pushes %d", m.State(), pushCalls(fr))
	}
	requirePause(t, m, "parada configurada en automation.stops")
}

// Without a configured stop, a retry that gets past the queue clears the
// blocker and the pilot goes on.
func TestPilot_BlockerClearedByLeavingTheScreenResumes(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePackageReview
	m.summary = cleanSummary()
	m, _ = send(m, tea.WindowSizeMsg{})
	m, _ = send(m, queueDoneMsg{err: errStub})
	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
	m.state = StateValidationPolling
	m.pollDeadline = m.now().Add(time.Hour)
	m, _ = send(m, succeededReport())
	if m.State() != StatePushPreparation {
		t.Fatalf("the cleared blocker should let the pilot push, got %v", m.State())
	}
}

// A re-promotion with no next environment is a normal promotion, also after
// an abandoned re-promotion left its source run behind.
func TestPilot_NoNextEnvRePromotionIsNormalAfterAnAbandonedOne(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: autoConfig()})
	m.sourceRunID = "int-run"
	m.rePromoteMissing = []string{"abc"}
	next, _ := m.startRePromoteInto(runs.Record{RunID: "uat-run", Ticket: "PROJ-1", Target: "UAT"})
	nm := next.(Model)
	if nm.sourceRunID != "" || nm.rePromoteMissing != nil {
		t.Fatalf("the fallback is a normal promotion, sourceRunID = %q missing = %v", nm.sourceRunID, nm.rePromoteMissing)
	}
}

// A step-back pause is not re-engaged by a late result.
func TestPilot_StepBackPauseSurvivesALateQueueResult(t *testing.T) {
	m := queueLoading(t, autoConfig())
	m, _ = press(m, "esc")
	m, cmd := send(m, queueDoneMsg{})
	if cmd != nil || m.State() == StateValidationStart {
		t.Fatalf("a step-back pause must not advance, got %v", m.State())
	}
	requireNoPause(t, m)
}

// The empty-package override belongs to one package, in manual mode and in
// standalone delta too.
func TestPackageReview_OverrideIsPerPackage(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: testConfig()})
	m.state = StateDeltaGeneration
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	m, _ = press(m, "o")
	m, _ = press(m, "enter")
	m, _ = press(m, "esc")
	if m, _ = press(m, "enter"); m.State() != StateQueueReview {
		t.Fatalf("the override holds for the same package, got %v", m.State())
	}
	m.state = StateDeltaGeneration
	m, _ = send(m, deltaDoneMsg{err: errStub})
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	if m, _ = press(m, "enter"); m.State() != StatePackageReview {
		t.Fatalf("a new empty package must block again, got %v", m.State())
	}

	sd := New(Deps{Dir: "/repo", Config: testConfig()})
	sd.standaloneMode, sd.emptyConfirmed, sd.state = "delta", true, StateDeltaGeneration
	sd, _ = send(sd, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	if strings.Contains(sd.View(), "override confirmado") {
		t.Fatal("a new standalone package must not show an old override")
	}
}
