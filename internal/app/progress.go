package app

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/malavolta/DeployDeck/internal/github"
)

// The progress view of an automatic run: the promotion flow as an ordered
// list of steps, derived from the model alone, and its one-glance timeline.

// stepStatus is where one step of the run stands.
type stepStatus int

const (
	// stepPending: not reached yet, or skipped by this run.
	stepPending stepStatus = iota
	// stepRunning: the run is on this step and needs nobody.
	stepRunning
	stepDone
	// stepHeld: the run waits on this step for the user.
	stepHeld
	// stepFailed: the step's screen shows an error, or the validation ended
	// failed or canceled.
	stepFailed
)

// progressStep is one step of the automatic run.
type progressStep struct {
	label  string
	status stepStatus
}

// Step positions in progressLabels.
const (
	stepBranch = iota
	stepPicks
	stepVerification
	stepDelta
	stepPackage
	stepQueue
	stepValidation
	stepPush
	stepPR
)

var progressLabels = [...]string{
	stepBranch:       "rama de promoción",
	stepPicks:        "cherry-picks",
	stepVerification: "verificación",
	stepDelta:        "delta",
	stepPackage:      "package",
	stepQueue:        "cola de deploys",
	stepValidation:   "validación",
	stepPush:         "push",
	stepPR:           "PR",
}

const (
	deliveredNoPRLine = "Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación."
	timelineSeparator = " · "
)

// progressSteps derives the step list of a run from the model: every step
// before the current one is done, every step after it is pending. It returns
// nil on a screen outside the flow from branch creation to the PR result.
func progressSteps(m Model) []progressStep {
	current, status, ok := progressCurrent(m)
	if !ok {
		return nil
	}
	steps := make([]progressStep, len(progressLabels))
	for i, label := range progressLabels {
		steps[i].label = label
		switch {
		case i < current:
			steps[i].status = stepDone
		case i == current:
			steps[i].status = status
		}
	}
	if (m.state == StatePushPreparation || m.state == StateSucceeded) && !m.validated() {
		// Reusing a branch with nothing new to apply goes straight to the
		// push (and back to the success screen on esc): this run verified,
		// packaged and validated nothing.
		for i := stepVerification; i <= stepValidation; i++ {
			steps[i].status = stepPending
		}
	}
	if m.codeAnalyzerEnabled() || m.profileGuardEnabled() {
		out := make([]progressStep, 0, len(steps)+2)
		out = append(out, steps[:stepQueue]...)
		if m.codeAnalyzerEnabled() {
			caStatus := stepPending
			switch {
			case m.state == StateCodeAnalyzer:
				switch {
				case m.analyzerLoading:
					caStatus = stepRunning
				case m.analyzerErr != nil || !m.analyzerResult.Passed:
					caStatus = stepFailed
				default:
					caStatus = stepHeld
				}
			case flowRank(m) > 8 || m.state == StateFailed || m.state == StateCanceled:
				caStatus = stepDone
			}
			out = append(out, progressStep{label: "code analyzer", status: caStatus})
		}
		if m.profileGuardEnabled() {
			pgStatus := stepPending
			switch {
			case m.state == StateProfileGuard:
				switch {
				case m.profileGuardLoading:
					pgStatus = stepRunning
				case m.profileGuardErr != nil || m.profileGuardResult.HasChanges():
					pgStatus = stepHeld
				default:
					pgStatus = stepDone
				}
			case flowRank(m) > 9 || m.state == StateFailed || m.state == StateCanceled:
				pgStatus = stepDone
			}
			out = append(out, progressStep{label: "perfiles", status: pgStatus})
		}
		out = append(out, steps[stepQueue:]...)
		return out
	}
	return steps
}

// progressCurrent is the step the model is on and that step's status.
func progressCurrent(m Model) (step int, status stepStatus, ok bool) {
	// waiting is the status of a step that sits on one of the pilot's
	// checkpoints: held while the pilot is paused there.
	waiting := func(otherwise stepStatus) stepStatus {
		if m.pilot.paused {
			return stepHeld
		}
		return otherwise
	}
	failedOn := func(err error, otherwise stepStatus) stepStatus {
		if err != nil {
			return stepFailed
		}
		return otherwise
	}

	switch m.state {
	case StateBranchCreation:
		return stepBranch, stepRunning, true
	case StateBranchCollision:
		return stepBranch, stepHeld, true
	case StateCherryPicking:
		return stepPicks, stepRunning, true
	case StateCherryPickConflict:
		return stepPicks, stepHeld, true
	case StateAborted:
		return stepPicks, stepFailed, true
	case StatePickVerification:
		return stepVerification, waiting(stepRunning), true
	case StateDeltaGeneration:
		return stepDelta, failedOn(m.deltaErr, stepRunning), true
	case StatePackageReview:
		return stepPackage, waiting(stepRunning), true
	case StateCodeAnalyzer, StateProfileGuard:
		return stepQueue, stepPending, true
	case StateQueueReview:
		return stepQueue, failedOn(m.queueErr, waiting(stepRunning)), true
	case StateValidationStart:
		return stepValidation, failedOn(m.validateErr, stepRunning), true
	case StateValidationPolling, StateCancelConfirm:
		return stepValidation, stepRunning, true
	case StateFailed, StateCanceled:
		return stepValidation, stepFailed, true
	case StateSucceeded:
		// The validation is over and the push has not started.
		return stepPush, waiting(stepPending), true
	case StatePushPreparation:
		switch {
		case m.pushPhase == pushConfirm:
			return stepPush, failedOn(m.pushErr, waiting(stepRunning)), true
		case m.pushPhase == pushPushing:
			return stepPush, stepRunning, true
		case m.prURL != "":
			return len(progressLabels), stepDone, true
		case m.prErr != nil:
			return stepPR, stepFailed, true
		case m.authState != github.AuthAuthenticated:
			// Delivered without a PR: nothing failed, the user opens it.
			return stepPR, stepPending, true
		}
		return stepPR, waiting(stepRunning), true
	}
	return 0, stepPending, false
}

// automaticRun reports whether the run on screen is automatic. The pilot is
// re-decided at every plan confirmation and resume and cleared at the main
// menu, so its own flag is the whole answer.
func (m Model) automaticRun() bool {
	return m.pilot.auto
}

// stepMark is the status token of a step, in the screens' own vocabulary.
func stepMark(s stepStatus) string {
	switch s {
	case stepDone:
		return mark("OK")
	case stepRunning:
		return mark("..")
	case stepHeld:
		return mark("!!")
	case stepFailed:
		return mark("XX")
	}
	return mark("--")
}

// progressTimeline renders the steps of an automatic run as one indented
// line, wrapped between steps to the window width. It is empty for a manual
// run and outside the flow, so those views stay byte-identical.
func (m Model) progressTimeline() string {
	if !m.automaticRun() {
		return ""
	}
	steps := progressSteps(m)
	if len(steps) == 0 {
		return ""
	}
	const indent = "  "
	var b strings.Builder
	line := ""
	for _, s := range steps {
		item := stepMark(s.status) + " " + s.label
		switch {
		case line == "":
			line = indent + item
		case m.width <= 0 || ansi.StringWidth(line+timelineSeparator+item) <= m.width:
			line += timelineSeparator + item
		default:
			b.WriteString(truncate(line, m.width) + "\n")
			line = indent + item
		}
	}
	b.WriteString(truncate(line, m.width) + "\n")
	return b.String()
}

// deliveredWithoutPR is the outcome line of an automatic run that pushed its
// branch but cannot create the PR itself.
func (m Model) deliveredWithoutPR() string {
	if !m.automaticRun() {
		return ""
	}
	return "\n" + wrapLine("  "+mark("!!")+" "+deliveredNoPRLine, m.width) + "\n"
}
