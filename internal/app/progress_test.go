package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

const (
	deliveredNoPR = "Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación."
	prLink        = "https://github.com/org/repo/pull/7"
	compareLink   = "https://github.com/org/repo/compare/UAT...deploy/PROJ-1-to-UAT"
)

func autoDeps() Deps   { return Deps{Dir: "/repo", Config: autoConfig()} }
func manualDeps() Deps { return Deps{Dir: "/repo", Config: testConfig()} }

// verificationHeld is a run whose partial promotion paused the pilot.
func verificationHeld(t *testing.T, deps Deps) Model {
	t.Helper()
	m := confirmPlan(t, deps)
	m, _ = send(m, branchCreatedMsg{})
	m, _ = send(m, verifyDoneMsg{verification: git.PickVerification{PartialFiles: []string{"force-app/A.cls"}}})
	if m.State() != StatePickVerification {
		t.Fatalf("a partial promotion should stay on StatePickVerification, got %v", m.State())
	}
	return m
}

// validationEnded is a run whose validation ended with the given status.
func validationEnded(t *testing.T, deps Deps, status string) Model {
	t.Helper()
	m, _ := send(validated(t, deps), reportDoneMsg{report: salesforce.DeployReport{Status: status}})
	return m
}

// pushing is a validated run whose push is in flight.
func pushing(t *testing.T, deps Deps) Model {
	t.Helper()
	m := pushed(t, deps)
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	return m
}

// prReady is a pushed run sitting on the PR data with the given gh state.
func prReady(t *testing.T, deps Deps, auth github.AuthState) Model {
	t.Helper()
	m := pushing(t, deps)
	m.pushPhase = pushReady
	m.authState = auth
	m.compareURL = compareLink
	return m
}

func prCreated(t *testing.T, deps Deps) Model {
	t.Helper()
	m := prReady(t, deps, github.AuthAuthenticated)
	m.prURL = prLink
	return m
}

// statuses builds the expected list: done steps, then the current step's
// status, then pending for the rest.
func statuses(done int, current ...stepStatus) []stepStatus {
	out := make([]stepStatus, 0, len(progressLabels))
	for i := 0; i < done; i++ {
		out = append(out, stepDone)
	}
	out = append(out, current...)
	for len(out) < len(progressLabels) {
		out = append(out, stepPending)
	}
	return out
}

func TestProgressSteps_PerPhase(t *testing.T) {
	cases := []struct {
		name  string
		model func(t *testing.T) Model
		want  []stepStatus
	}{
		{"branch creation running", func(t *testing.T) Model { return confirmPlan(t, autoDeps()) }, statuses(0, stepRunning)},
		{"conflict waits for the user", func(t *testing.T) Model {
			m := confirmPlan(t, autoDeps())
			m.state = StateCherryPickConflict
			return m
		}, statuses(1, stepHeld)},
		{"aborted pick failed", func(t *testing.T) Model {
			m := confirmPlan(t, autoDeps())
			m.state = StateAborted
			return m
		}, statuses(1, stepFailed)},
		{"verification held", func(t *testing.T) Model { return verificationHeld(t, autoDeps()) }, statuses(2, stepHeld)},
		{"delta failed", func(t *testing.T) Model {
			m := confirmPlan(t, autoDeps())
			m.state = StateDeltaGeneration
			m.deltaErr = errors.New("sgd failed")
			return m
		}, statuses(3, stepFailed)},
		{"queue stop held", func(t *testing.T) Model {
			cfg := autoConfig()
			cfg.Automation.Stops = []string{config.CheckpointQueue}
			m, _ := send(queueLoading(t, cfg), queueDoneMsg{})
			return m
		}, statuses(5, stepHeld)},
		{"validation running", func(t *testing.T) Model { return validated(t, autoDeps()) }, statuses(6, stepRunning)},
		{"validation failed", func(t *testing.T) Model { return validationEnded(t, autoDeps(), "Failed") }, statuses(6, stepFailed)},
		{"validation canceled", func(t *testing.T) Model { return validationEnded(t, autoDeps(), "Canceled") }, statuses(6, stepFailed)},
		{"partial validation holds the push", func(t *testing.T) Model {
			return validationEnded(t, autoDeps(), "SucceededPartial")
		}, statuses(7, stepHeld)},
		{"push running", func(t *testing.T) Model { return pushing(t, autoDeps()) }, statuses(7, stepRunning)},
		{"push failed", func(t *testing.T) Model {
			m := pushing(t, autoDeps())
			m.pushPhase = pushConfirm
			m.pushErr = errors.New("permission denied")
			return m
		}, statuses(7, stepFailed)},
		{"PR running", func(t *testing.T) Model {
			m := prReady(t, autoDeps(), github.AuthAuthenticated)
			m.pushPhase = pushPRCreating
			return m
		}, statuses(8, stepRunning)},
		{"PR failed", func(t *testing.T) Model {
			m := prReady(t, autoDeps(), github.AuthAuthenticated)
			m.prErr = errors.New("gh failed")
			return m
		}, statuses(8, stepFailed)},
		{"PR done", func(t *testing.T) Model { return prCreated(t, autoDeps()) }, statuses(9)},
		{"delivered without PR", func(t *testing.T) Model {
			return prReady(t, autoDeps(), github.AuthUnauthenticated)
		}, statuses(8, stepPending)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			steps := progressSteps(tc.model(t))
			if len(steps) != len(progressLabels) {
				t.Fatalf("expected %d steps, got %d: %+v", len(progressLabels), len(steps), steps)
			}
			for i, s := range steps {
				if s.label != progressLabels[i] {
					t.Errorf("step %d label = %q, want %q", i, s.label, progressLabels[i])
				}
				if s.status != tc.want[i] {
					t.Errorf("step %d (%s) status = %v, want %v", i, s.label, s.status, tc.want[i])
				}
			}
		})
	}
}

func TestProgressSteps_NoneOutsideTheFlow(t *testing.T) {
	for name, m := range map[string]Model{
		"plan preview": planPreview(autoDeps()),
		"error screen": func() Model { m := confirmPlan(t, autoDeps()); m.state = StateError; return m }(),
	} {
		if steps := progressSteps(m); steps != nil {
			t.Errorf("%s: expected no steps, got %+v", name, steps)
		}
	}
}

func TestProgressSteps_UnvalidatedPushDoesNotClaimAValidation(t *testing.T) {
	// Reusing a branch with nothing new to apply reaches the push
	// confirmation without validating anything in this run.
	m := confirmPlan(t, autoDeps())
	m.plan.PromotionBranch = pilotBranch
	m.state = StatePushPreparation
	m.pushPhase = pushConfirm
	steps := progressSteps(m)
	for i := 2; i <= 6; i++ {
		if steps[i].status != stepPending {
			t.Errorf("step %s must not be shown as done, got %v", steps[i].label, steps[i].status)
		}
	}
}

func TestView_TimelineOnlyOnAnAutomaticRun(t *testing.T) {
	auto := validated(t, autoDeps())
	want := "  [OK] rama de promoción · [OK] cherry-picks · [OK] verificación · [OK] delta · [OK] package · [OK] cola de deploys · [..] validación · [--] push · [--] PR\n"
	if got := auto.View(); got != want+auto.viewBody() {
		t.Fatalf("an automatic run should show the timeline above the screen body\n%s", got)
	}

	manual := validated(t, manualDeps())
	if got := manual.View(); got != manual.viewBody() {
		t.Fatalf("a manual run must render the screen body alone\n%s", got)
	}
}

func TestView_TimelineSitsBelowThePauseLine(t *testing.T) {
	m := verificationHeld(t, autoDeps())
	v := m.View()
	pause := strings.Index(v, pauseLine)
	timeline := strings.Index(v, "[!!] verificación")
	body := strings.Index(v, "DeployDeck > ")
	if pause < 0 || timeline < 0 || body < 0 || pause > timeline || timeline > body {
		t.Fatalf("expected pause line, then timeline, then body (at %d, %d, %d)\n%s", pause, timeline, body, v)
	}
}

func TestView_TimelineAbsentBeforeTheBranchExists(t *testing.T) {
	m := planPreview(autoDeps())
	m.pilot.auto = true
	if got := m.View(); got != m.viewBody() {
		t.Fatalf("the plan preview must not show a timeline\n%s", got)
	}
}

func TestView_TimelineWrapsToTheWindowWidth(t *testing.T) {
	m := validated(t, autoDeps())
	m.width, m.height = 60, 40
	timeline := m.progressTimeline()
	if lines(timeline) < 2 {
		t.Fatalf("a 60-column window should wrap the timeline, got\n%s", timeline)
	}
	for _, l := range strings.Split(strings.TrimSuffix(timeline, "\n"), "\n") {
		if w := ansi.StringWidth(l); w > 60 {
			t.Errorf("timeline line is %d cells wide, over 60: %q", w, l)
		}
	}
	for _, label := range progressLabels {
		if !strings.Contains(timeline, label) {
			t.Errorf("a wrapped timeline must keep the step %q", label)
		}
	}
}

func TestView_TimelineEndsOnThePR(t *testing.T) {
	v := prCreated(t, autoDeps()).View()
	if !strings.Contains(v, "[OK] push · [OK] PR\n") {
		t.Fatalf("the timeline should end with the PR step done\n%s", v)
	}
	if !strings.Contains(v, prLink) {
		t.Fatalf("the screen should show the PR URL\n%s", v)
	}
}

func TestView_DeliveredWithoutPR(t *testing.T) {
	auto := prReady(t, autoDeps(), github.AuthUnauthenticated)
	v := auto.View()
	if !strings.Contains(v, deliveredNoPR) {
		t.Fatalf("an automatic run without gh should state the delivery\n%s", v)
	}
	if !strings.Contains(v, "[OK] push · [--] PR\n") {
		t.Fatalf("the PR step should be pending, not failed\n%s", v)
	}
	if !strings.Contains(v, compareLink) {
		t.Fatalf("the compare URL should still be shown\n%s", v)
	}

	if v := prReady(t, manualDeps(), github.AuthUnauthenticated).View(); strings.Contains(v, deliveredNoPR) {
		t.Fatalf("a manual run must not state an automatic delivery\n%s", v)
	}
	if v := prCreated(t, autoDeps()).View(); strings.Contains(v, deliveredNoPR) {
		t.Fatalf("a run with a PR was not delivered without one\n%s", v)
	}
}

// The success screen of a run that validated nothing (the user stepped back
// from the push of a reused branch) must not show a validation as done.
func TestProgressSteps_UnvalidatedSuccessScreenDoesNotClaimAValidation(t *testing.T) {
	m := confirmPlan(t, autoDeps())
	m.plan.PromotionBranch = pilotBranch
	m.state = StateSucceeded
	steps := progressSteps(m)
	for i := stepVerification; i <= stepValidation; i++ {
		if steps[i].status != stepPending {
			t.Errorf("step %q = %v, want pending", steps[i].label, steps[i].status)
		}
	}
}

// A resumed automatic run keeps its timeline even when an abandoned
// re-promotion left its source run behind in the session.
func TestView_TimelineOnAResumedRunAfterAnAbandonedRePromotion(t *testing.T) {
	m := validationEnded(t, autoDeps(), "Succeeded")
	m.sourceRunID = "earlier-run"
	if !strings.Contains(m.View(), "validación") {
		t.Fatalf("an automatic run should show its timeline\n%s", m.View())
	}
}

// No automatic view on a re-promotion to a next environment or on a
// standalone mode started after an automatic run.
func TestView_NoAutomaticViewOutsideAnAutomaticRun(t *testing.T) {
	re := planPreview(autoDeps())
	re.sourceRunID = "prior"
	re, _ = press(re, "enter")
	re.state = StatePackageReview
	if re.progressTimeline() != "" || re.pauseBanner() != "" {
		t.Fatal("a re-promotion to a next environment shows no automatic view")
	}

	au := validationEnded(t, autoDeps(), "SucceededPartial")
	au.state = StateRunHistory
	au, _ = press(au, "esc")
	au.standaloneMode, au.state = "delta", StatePackageReview
	if au.progressTimeline() != "" || au.pauseBanner() != "" {
		t.Fatal("a standalone mode after an automatic run shows no automatic view")
	}
}
