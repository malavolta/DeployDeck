package app

import (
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

func stopCfg(stops ...string) config.Config {
	c := autoConfig()
	c.Automation.Stops = stops
	return c
}

func banner(m Model) string {
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, pauseLine) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// toSucceeded forces polling and lands a report.
func toReport(m Model, status string) (Model, tea.Cmd) {
	m.state = StateValidationPolling
	m.pollDeadline = m.now().Add(time.Hour)
	return send(m, reportDoneMsg{report: salesforce.DeployReport{Status: status}})
}

func TestPilotStops_VerificationStopIndexZero(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointVerification)})
	m, _ = send(m, branchCreatedMsg{})
	m, cmd := send(m, verifyDoneMsg{})
	if m.State() != StatePickVerification || cmd != nil {
		t.Fatalf("verification stop must hold, got %v", m.State())
	}
	requirePause(t, m, holdConfiguredStop)
	for i := 0; i < 3; i++ {
		m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
		if m.State() != StatePickVerification || cmd != nil {
			t.Fatalf("stop released by a message, got %v", m.State())
		}
	}
	requirePause(t, m, holdConfiguredStop)
	m, _ = press(m, "enter")
	if m.State() != StateDeltaGeneration {
		t.Fatalf("enter must release, got %v", m.State())
	}
	requireNoPause(t, m)
	m, _ = send(m, deltaDoneMsg{summary: cleanSummary()})
	if m.State() != StateQueueReview {
		t.Fatalf("pilot should continue after release, got %v", m.State())
	}
}

func TestPilotStops_VerificationStopWithBlocker(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointVerification)})
	m, _ = send(m, branchCreatedMsg{})
	m, _ = send(m, verifyDoneMsg{verification: git.PickVerification{PartialFiles: []string{"a"}}})
	requirePause(t, m, holdPartial)
	m, _ = send(m, tea.WindowSizeMsg{})
	requirePause(t, m, holdPartial)
	if m.State() != StatePickVerification {
		t.Fatalf("got %v", m.State())
	}
}

func TestPilotStops_TwoStopsInARow(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointPackage, config.CheckpointQueue)})
	m.state = StateDeltaGeneration
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	requirePause(t, m, holdEmptyPackage)
	m, cmd := press(m, "o")
	if m.State() != StatePackageReview || cmd != nil {
		t.Fatalf("override must not release the package stop, got %v", m.State())
	}
	requirePause(t, m, holdConfiguredStop)
	m, _ = send(m, tea.WindowSizeMsg{})
	if m.State() != StatePackageReview {
		t.Fatalf("got %v", m.State())
	}
	m, _ = press(m, "enter")
	if m.State() != StateQueueReview {
		t.Fatalf("enter must open queue, got %v", m.State())
	}
	m, cmd = send(m, queueDoneMsg{})
	if m.State() != StateQueueReview || cmd != nil {
		t.Fatalf("second stop must hold, got %v", m.State())
	}
	requirePause(t, m, holdConfiguredStop)
	m, cmd = send(m, tea.WindowSizeMsg{})
	if m.State() != StateQueueReview || cmd != nil {
		t.Fatalf("second stop released by message, got %v", m.State())
	}
	m, _ = press(m, "enter")
	if m.State() != StateValidationStart {
		t.Fatalf("enter must release the queue stop, got %v", m.State())
	}
	requireNoPause(t, m)
}

// stops [queue,push]: degrade passes queue; success screen must wait for p.
func TestPilotStops_QueueStopDegradeThenSuccess(t *testing.T) {
	for _, status := range []string{"Succeeded", "SucceededPartial"} {
		fr := pushRunner(true)
		m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointQueue), Git: git.New(fr)})
		m.plan.PromotionBranch = pilotBranch
		m.state = StatePackageReview
		m.summary = cleanSummary()
		m, _ = press(m, "enter")
		m, _ = send(m, queueDoneMsg{})
		requirePause(t, m, holdConfiguredStop)
		m, _ = press(m, "r")
		m, cmd := send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
		if m.State() != StateValidationStart {
			t.Fatalf("degrade should start validation, got %v", m.State())
		}
		_ = cmd
		m, cmd = toReport(m, status)
		drain(cmd)
		for i := 0; i < 3; i++ {
			m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
			drain(cmd)
		}
		if m.State() != StateSucceeded || pushCalls(fr) != 0 {
			t.Fatalf("%s: unreleased queue stop reached push: state %v pushes %d", status, m.State(), pushCalls(fr))
		}
		if status == "SucceededPartial" && !strings.Contains(banner(m), holdNotSucceeded) {
			t.Errorf("WRONG REASON: success screen with SucceededPartial shows %q, not the checkpoint's blocker", banner(m))
		}
		m, cmd = press(m, "p")
		drain(cmd)
		if pushCalls(fr) != 1 {
			t.Fatalf("%s: p should push once, got %d (state %v phase %v)", status, pushCalls(fr), m.State(), m.pushPhase)
		}
		requireNoPause(t, m)
	}
}

// no stop: blocked queue, degrade, partial success -> must hold with its own reason.
func TestPilotStops_BlockedQueueDegradeThenPartial(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePackageReview
	m.summary = cleanSummary()
	m, _ = send(m, tea.WindowSizeMsg{})
	m, _ = send(m, queueDoneMsg{err: errStub})
	requirePause(t, m, holdQueueFailed)
	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
	m, cmd := toReport(m, "SucceededPartial")
	drain(cmd)
	if m.State() != StateSucceeded || pushCalls(fr) != 0 {
		t.Fatalf("partial must hold: %v pushes %d", m.State(), pushCalls(fr))
	}
	requirePause(t, m, holdNotSucceeded)
}

// stops [queue, push]: after releasing queue with enter, push stop still holds.
func TestPilotStops_QueueThenPushStops(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointQueue, config.CheckpointPush), Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePackageReview
	m.summary = cleanSummary()
	m, _ = press(m, "enter")
	m, _ = send(m, queueDoneMsg{err: errStub})
	requirePause(t, m, holdQueueFailed)
	// enter while the blocker is on screen: the screen's key
	m, _ = press(m, "enter")
	if m.State() != StateValidationStart {
		t.Fatalf("enter got %v", m.State())
	}
	m, cmd := toReport(m, "Succeeded")
	drain(cmd)
	if m.State() != StateSucceeded || pushCalls(fr) != 0 {
		t.Fatalf("push stop must hold: %v %d", m.State(), pushCalls(fr))
	}
	requirePause(t, m, holdConfiguredStop)
	if !m.pilot.stopped {
		t.Errorf("pilot = %+v", m.pilot)
	}
	m, cmd = press(m, "p")
	drain(cmd)
	if pushCalls(fr) != 1 {
		t.Fatalf("p pushes once, got %d", pushCalls(fr))
	}
}

// stop re-evaluated after step back and return.
func TestPilotStops_StopAfterStepBackAndReturn(t *testing.T) {
	m, _ := send(queueLoading(t, stopCfg(config.CheckpointQueue)), queueDoneMsg{})
	requirePause(t, m, holdConfiguredStop)
	m, _ = press(m, "esc")
	if m.State() != StatePackageReview {
		t.Fatalf("got %v", m.State())
	}
	requireNoPause(t, m)
	m, _ = send(m, tea.WindowSizeMsg{})
	if m.State() != StatePackageReview {
		t.Fatalf("stepped back pilot advanced: %v", m.State())
	}
	m, _ = press(m, "enter")
	m, cmd := send(m, queueDoneMsg{})
	if m.State() != StateQueueReview || cmd != nil {
		t.Fatalf("stop must hold again, got %v", m.State())
	}
	requirePause(t, m, holdConfiguredStop)
}

// stop pr: g then n must not create; g,y creates once.
func TestPilotStops_PRStop(t *testing.T) {
	fr := ghRunner("authed")
	title := github.SuggestedTitle("PROJ-1", "UAT")
	cannPRCreate(fr, "UAT", pilotBranch, title, provenance.RenderFooter(), execpkg.CommandResult{ExitCode: 1, Stderr: []byte("boom")})
	m := pushed(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointPR), GH: github.New(fr)})
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m, cmd := send(m, prepDoneMsg{auth: github.AuthAuthenticated})
	drain(cmd)
	if m.pushPhase != pushReady || prCreateCalls(fr) != 0 {
		t.Fatalf("pr stop must hold: %v %d", m.pushPhase, prCreateCalls(fr))
	}
	requirePause(t, m, holdConfiguredStop)
	m, _ = press(m, "g")
	m, _ = press(m, "n")
	for i := 0; i < 3; i++ {
		m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
		drain(cmd)
	}
	if m.pushPhase != pushReady || prCreateCalls(fr) != 0 {
		t.Fatalf("g,n must not create: %v %d", m.pushPhase, prCreateCalls(fr))
	}
	m, _ = press(m, "g")
	m, cmd = press(m, "y")
	msgs := drain(cmd)
	if prCreateCalls(fr) != 1 {
		t.Fatalf("g,y creates once, got %d", prCreateCalls(fr))
	}
	for _, mm := range msgs {
		m, cmd = send(m, mm)
		drain(cmd)
	}
	m, cmd = send(m, tea.WindowSizeMsg{})
	drain(cmd)
	if prCreateCalls(fr) != 1 {
		t.Fatalf("failed PR retried on its own: %d", prCreateCalls(fr))
	}
	requirePause(t, m, holdPRFailed)
	if !m.pilot.stopped {
		t.Errorf("pilot = %+v", m.pilot)
	}
	// 'a' (AI key) must not clear it either
	m, cmd = press(m, "a")
	drain(cmd)
	if prCreateCalls(fr) != 1 {
		t.Fatalf("a created a PR: %d", prCreateCalls(fr))
	}
}

// (c) collision: esc back to the plan preview while a reuse is in flight.
func TestPilotStops_CollisionEscThenLateReuse(t *testing.T) {
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	if m.State() != StateBranchCollision {
		t.Fatalf("got %v", m.State())
	}
	m, _ = press(m, "r")   // reuse fired, in flight
	m, _ = press(m, "esc") // user steps back to the plan
	if m.State() != StatePlanPreview {
		t.Fatalf("got %v", m.State())
	}
	m, _ = send(m, reuseReadyMsg{remaining: []git.DiscoveredCommit{{Commit: git.Commit{SHA: "abc"}}}})
	m, _ = send(m, verifyDoneMsg{})
	m, _ = send(m, deltaDoneMsg{summary: cleanSummary()})
	m, _ = send(m, queueDoneMsg{})
	m, cmd := toReport(m, "Succeeded")
	drain(cmd)
	if pushCalls(fr) != 0 {
		t.Errorf("STEP-BACK BYPASS: user pressed esc to the plan preview; the run pushed with no further key (pushes=%d)", pushCalls(fr))
	}
}

// (c) cancel attempt answered "already terminal", esc, then the report lands.
func TestPilotStops_CancelAlreadyTerminalThenPush(t *testing.T) {
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, _ = press(m, "c")
	if m.State() != StateCancelConfirm {
		t.Fatalf("got %v", m.State())
	}
	m = typeString(m, "CANCELAR")
	m, _ = press(m, "enter")
	m, _ = send(m, cancelDoneMsg{err: salesforce.ErrCancelAlreadyTerminal})
	m, _ = press(m, "esc")
	m, cmd := send(m, succeededReport())
	drain(cmd)
	if pushCalls(fr) != 0 {
		t.Errorf("after a typed CANCELAR the pilot still pushed (pushes=%d)", pushCalls(fr))
	}
}

func TestPilotStops_D2(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: autoConfig()})
	m.sourceRunID = "old"
	m.rePromoteMissing = []string{"abc"}
	next, cmd := m.startRePromoteInto(runs.Record{RunID: "uat-run", Ticket: "PROJ-1", Target: "UAT"})
	nm := next.(Model)
	if nm.sourceRunID != "" || nm.rePromoteMissing != nil || nm.State() != StateCommitDiscovery || cmd == nil || nm.ticket != "PROJ-1" || !nm.pilotEligible() {
		t.Errorf("no-next branch: %q %v %v", nm.sourceRunID, nm.rePromoteMissing, nm.State())
	}
	if !strings.Contains(nm.notice, "no hay siguiente entorno configurado después de UAT; continúa manualmente") {
		t.Errorf("notice %q", nm.notice)
	}
	next, cmd = m.startRePromoteInto(runs.Record{RunID: "int-run", Ticket: "PROJ-1", Target: "INT"})
	nm = next.(Model)
	if nm.sourceRunID != "int-run" || len(nm.rePromoteMissing) != 1 || nm.pilotEligible() || cmd == nil {
		t.Errorf("next-env branch changed: %q %v", nm.sourceRunID, nm.rePromoteMissing)
	}
}

// manual mode with stops configured: the pilot struct never leaves zero.
func TestPilotStops_ManualUntouched(t *testing.T) {
	cfg := testConfig()
	cfg.Automation.Stops = []string{config.CheckpointQueue, config.CheckpointPush}
	fr := pushRunner(true)
	m := confirmPlan(t, Deps{Dir: "/repo", Config: cfg, Git: git.New(fr)})
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePackageReview
	m.summary = cleanSummary()
	check := func(step string) {
		if m.pilot != (pilot{}) || banner(m) != "" {
			t.Fatalf("%s: manual pilot = %+v banner %q", step, m.pilot, banner(m))
		}
	}
	m, _ = press(m, "enter")
	m, _ = send(m, queueDoneMsg{err: errStub})
	check("queue err")
	m, _ = press(m, "r")
	m, _ = send(m, queueDoneMsg{})
	check("queue ok")
	if m.State() != StateQueueReview {
		t.Fatalf("manual must wait, got %v", m.State())
	}
	m, _ = press(m, "esc")
	check("esc")
	m, cmd := toReport(m, "Succeeded")
	drain(cmd)
	check("succeeded")
	if m.State() != StateSucceeded || pushCalls(fr) != 0 {
		t.Fatalf("manual pushed")
	}
	m, _ = press(m, "p")
	if m.pushPhase != pushConfirm || pushCalls(fr) != 0 {
		t.Fatalf("manual p must only open confirm")
	}
	check("p")
}

// A confirmed cancel pauses the pilot whatever Salesforce answers, and the
// screen's own key still continues the run.
func TestPilotStops_CancelOutcomesPauseThenKeyContinues(t *testing.T) {
	for name, answer := range map[string]cancelDoneMsg{
		"already terminal": {err: salesforce.ErrCancelAlreadyTerminal},
		"generic error":    {err: errStub},
	} {
		t.Run(name, func(t *testing.T) {
			fr := pushRunner(true)
			m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
			m, _ = press(m, "c")
			m = typeString(m, "CANCELAR")
			m, _ = press(m, "enter")
			m, _ = send(m, answer)
			if m.State() != StateCancelConfirm || m.pilot.engaged() {
				t.Fatalf("after the answer: state %v pilot %+v", m.State(), m.pilot)
			}
			m, _ = press(m, "esc")
			m, cmd := send(m, reportDoneMsg{report: salesforce.DeployReport{Status: "SucceededPartial"}})
			drain(cmd)
			m, cmd = send(m, tea.WindowSizeMsg{Width: 120, Height: 40})
			drain(cmd)
			if m.State() != StateSucceeded || pushCalls(fr) != 0 {
				t.Fatalf("paused pilot moved on: state %v pushes %d", m.State(), pushCalls(fr))
			}
			requireNoPause(t, m)
			m, cmd = press(m, "p")
			drain(cmd)
			if pushCalls(fr) != 1 || m.pushPhase != pushPushing {
				t.Fatalf("p must continue the run: pushes %d phase %v", pushCalls(fr), m.pushPhase)
			}
		})
	}

	t.Run("canceled", func(t *testing.T) {
		fr := pushRunner(true)
		m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
		m, _ = press(m, "c")
		m = typeString(m, "CANCELAR")
		m, _ = press(m, "enter")
		m, cmd := send(m, cancelDoneMsg{})
		drain(cmd)
		if m.State() != StateCanceled || m.pilot.engaged() || pushCalls(fr) != 0 {
			t.Fatalf("state %v pilot %+v pushes %d", m.State(), m.pilot, pushCalls(fr))
		}
	})
}

// Opening the cancel dialog and leaving it with esc cancels nothing, so the
// run goes on.
func TestPilotStops_DeclinedCancelKeepsTheRun(t *testing.T) {
	fr := pushRunner(true)
	m := validated(t, Deps{Dir: "/repo", Config: autoConfig(), Git: git.New(fr)})
	m, _ = press(m, "c")
	m, _ = press(m, "esc")
	m, cmd := send(m, succeededReport())
	drain(cmd)
	if pushCalls(fr) != 1 {
		t.Fatalf("a declined cancel should not pause the pilot, pushes %d", pushCalls(fr))
	}
}

// An edit key that lands on the selection ends the automatic run; a late
// result is then handled manually, and the next plan confirmation arms again.
func TestPilotStops_EditDisarmsLateResultStaysManualPlanRearms(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m, _ = send(m, branchCreatedMsg{})
	m, _ = send(m, verifyDoneMsg{verification: git.PickVerification{PartialFiles: []string{"a"}}})
	m, cmd := press(m, "e")
	if m.State() != StateCommitSelection || m.pilot != (pilot{}) || cmd != nil {
		t.Fatalf("e must disarm on the selection: state %v pilot %+v", m.State(), m.pilot)
	}
	m, cmd = send(m, deltaDoneMsg{summary: cleanSummary()})
	if m.State() != StatePackageReview || cmd != nil {
		t.Fatalf("a late result must wait for the user: state %v cmd %v", m.State(), cmd != nil)
	}
	requireNoPause(t, m)
	m.state = StatePlanPreview
	m, _ = press(m, "enter")
	if m.pilot != (pilot{auto: true}) {
		t.Fatalf("the plan confirmation must arm again, pilot %+v", m.pilot)
	}
}

// Recreating the branch on a collision is a forward choice: the run stays
// automatic.
func TestPilotStops_RecreateOnCollisionStaysAutomatic(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: autoConfig()})
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	m, _ = press(m, "d")
	if m.State() != StateBranchCreation || !m.pilot.engaged() {
		t.Fatalf("state %v pilot %+v", m.State(), m.pilot)
	}
	m, _ = send(m, branchCreatedMsg{})
	m, _ = send(m, verifyDoneMsg{})
	if m.State() != StateDeltaGeneration {
		t.Fatalf("the pilot should continue, got %v", m.State())
	}
}

// A second queue result must not make the pilot launch a second validation.
func TestPilotStops_LateQueueResultDoesNotValidateTwice(t *testing.T) {
	m, _ := send(queueLoading(t, autoConfig()), queueDoneMsg{err: errStub})
	m, _ = press(m, "r")
	m, _ = press(m, "r")
	m, cmd := send(m, queueDoneMsg{})
	if m.State() != StateValidationStart || cmd == nil {
		t.Fatalf("the first result should start the validation, got %v", m.State())
	}
	m, cmd = send(m, queueDoneMsg{})
	if m.State() != StateValidationStart || cmd != nil {
		t.Fatalf("the second queue result must be dropped (state %v)", m.State())
	}
	m, cmd = send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
	if m.State() != StateValidationStart || cmd != nil {
		t.Fatalf("a late permission error must be dropped too (state %v)", m.State())
	}
}

// A queue answer that lands after enter was pressed on the loading queue
// review is dropped: one validation, whatever the answer and the mode.
func TestQueue_EnterWhileLoadingDropsLateResult(t *testing.T) {
	for name, cfg := range map[string]config.Config{"manual": testConfig(), "auto": autoConfig(), "stop": stopCfg(config.CheckpointQueue)} {
		for rn, late := range map[string]queueDoneMsg{"ok": {}, "err": {err: errStub}, "perm": {err: salesforce.ErrQueuePermission}} {
			t.Run(name+"/"+rn, func(t *testing.T) {
				m, cmd := press(queueLoading(t, cfg), "enter")
				if m.State() != StateValidationStart || cmd == nil {
					t.Fatalf("enter while loading must start the validation, got %v", m.State())
				}
				m, cmd = send(m, late)
				if m.State() != StateValidationStart || cmd != nil {
					t.Fatalf("late result must be dropped: state %v cmd %v", m.State(), cmd != nil)
				}
			})
		}
	}
}

// esc while loading: the late answer neither pulls the screen back nor
// validates, and the next enter gets its own answer.
func TestQueue_EscWhileLoadingDropsLateResult(t *testing.T) {
	for name, cfg := range map[string]config.Config{"manual": testConfig(), "auto": autoConfig()} {
		for rn, late := range map[string]queueDoneMsg{"ok": {}, "err": {err: errStub}, "perm": {err: salesforce.ErrQueuePermission}} {
			t.Run(name+"/"+rn, func(t *testing.T) {
				m, _ := press(queueLoading(t, cfg), "esc")
				m, cmd := send(m, late)
				if m.State() != StatePackageReview || cmd != nil {
					t.Fatalf("late result after esc: state %v cmd %v", m.State(), cmd != nil)
				}
				m, cmd = press(m, "enter")
				if m.State() != StateQueueReview || !m.queueLoading || cmd == nil {
					t.Fatalf("enter must query again, got %v", m.State())
				}
				m, _ = send(m, queueDoneMsg{})
				if m.queueLoading {
					t.Fatal("queueLoading left true")
				}
				want := StateQueueReview
				if name == "auto" {
					want = StateValidationStart
				}
				if m.State() != want {
					t.Fatalf("got %v, want %v", m.State(), want)
				}
			})
		}
	}
}

// Without a configured stop on the queue, a cleared blocker resumes; a stop
// elsewhere does not hold the queue.
func TestPilotStops_ClearedBlockerWithoutStopResumes(t *testing.T) {
	for _, cfg := range []config.Config{autoConfig(), stopCfg(config.CheckpointPush)} {
		m, _ := send(queueLoading(t, cfg), queueDoneMsg{err: errStub})
		requirePause(t, m, holdQueueFailed)
		m, _ = press(m, "r")
		m, cmd := send(m, queueDoneMsg{})
		if m.State() != StateValidationStart || cmd == nil || m.pilot.stopped {
			t.Fatalf("state %v pilot %+v", m.State(), m.pilot)
		}
	}
}

// Paused with a reason, a late delta lands an empty package on a package
// stop: the override does not release it, enter does.
func TestPilotStops_ArrivedByMessageAtStop(t *testing.T) {
	m := confirmPlan(t, Deps{Dir: "/repo", Config: stopCfg(config.CheckpointPackage)})
	m, _ = send(m, branchCreatedMsg{})
	m, _ = send(m, verifyDoneMsg{verification: git.PickVerification{PartialFiles: []string{"a"}}})
	m, _ = send(m, deltaDoneMsg{summary: delta.PackageSummary{Empty: true}})
	requirePause(t, m, holdEmptyPackage)
	if !m.pilot.stopped {
		t.Fatalf("the stop must be recorded, pilot %+v", m.pilot)
	}
	m, cmd := press(m, "o")
	if m.State() != StatePackageReview || cmd != nil {
		t.Fatalf("o must not release the stop, got %v", m.State())
	}
	requirePause(t, m, holdConfiguredStop)
	m, _ = press(m, "enter")
	if m.State() != StateQueueReview || !m.pilot.engaged() {
		t.Fatalf("enter must release: %v %+v", m.State(), m.pilot)
	}
}
