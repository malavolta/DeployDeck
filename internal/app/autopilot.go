package app

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/github"
)

// The automatic pilot presses the pure-confirmation keys of the promotion flow
// for the user. It never takes a path of its own: at each checkpoint it runs
// the same advance action the key handler runs, and it stops wherever a
// person has to look.

// Hold reasons, shown after pauseLabel.
const (
	holdUncleanPick            = "el cherry-pick no terminó limpiamente"
	holdPartial                = "la promoción es parcial: revisa los ficheros marcados"
	holdEmptyPackage           = "el package está vacío"
	holdSensitive              = "el package incluye tipos sensibles"
	holdDestructive            = "el package incluye cambios destructivos"
	holdCodeAnalyzerViolations = "Code Analyzer detectó nuevas violaciones"
	holdCodeAnalyzerFailed     = "Code Analyzer falló"
	holdProfileGuardChanges    = "se detectaron cambios de permisos en perfiles"
	holdProfileGuardFailed     = "no se pudieron analizar los perfiles"
	holdQueueFailed            = "no se pudo consultar la cola de deploys"
	holdNotSucceeded           = "la validación no terminó en Succeeded"
	holdNotValidated           = "esta corrida no tiene una validación exitosa"
	holdPushFailed             = "el push falló"
	holdPRFailed               = "la creación del PR falló"
	holdConfiguredStop         = "parada configurada en automation.stops"
	pauseLabel                 = "automático en pausa: "
	planConsentLine            = "Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR."
	maxPilotSettleSteps        = 8
)

// pilot is the automatic-flow state of one run.
type pilot struct {
	// auto: the run was launched in automatic mode.
	auto bool
	// paused: the pilot is waiting for the user to continue.
	paused bool
	// hold is why it paused; empty when the user paused it by going back.
	hold string
	// blocked: a checkpoint's own blocker holds it; it continues by itself
	// once the user clears that blocker.
	blocked bool
	// stopped: a configured stop holds it. Only the screen's key releases
	// it, whatever blocker came and went meanwhile.
	stopped bool
}

func (p pilot) engaged() bool { return p.auto && !p.paused }

// checkpoint is one screen the pilot may confirm on the user's behalf.
type checkpoint struct {
	// name is the automation.stops entry; empty when it cannot be configured.
	name string
	// at reports whether the model is waiting on this checkpoint.
	at func(Model) bool
	// hold returns why the pilot must not advance, or "".
	hold func(Model) string
	// advance is the screen's confirmation action.
	advance func(Model) (Model, tea.Cmd)
}

// checkpoints is the pilot's whole behavior, in flow order.
var checkpoints = []checkpoint{
	{
		name: config.CheckpointVerification,
		at:   func(m Model) bool { return m.state == StatePickVerification },
		hold: func(m Model) string {
			switch {
			case !m.DeltaAllowed():
				return holdUncleanPick
			case !m.verification.OK():
				return holdPartial
			}
			return ""
		},
		advance: Model.advanceVerification,
	},
	{
		name: config.CheckpointPackage,
		at:   func(m Model) bool { return m.state == StatePackageReview },
		hold: func(m Model) string {
			switch {
			case m.summary.Empty && !m.emptyConfirmed:
				return holdEmptyPackage
			case len(m.summary.SensitiveTypes) > 0:
				return holdSensitive
			case m.summary.HasDestructive:
				return holdDestructive
			}
			return ""
		},
		advance: Model.confirmPackageReview,
	},
	{
		name: config.CheckpointCodeAnalyzer,
		at:   func(m Model) bool { return m.state == StateCodeAnalyzer && !m.analyzerLoading },
		hold: func(m Model) string {
			switch {
			case m.analyzerErr != nil:
				return holdCodeAnalyzerFailed
			case !m.analyzerResult.Passed:
				return holdCodeAnalyzerViolations
			}
			return ""
		},
		advance: Model.advanceCodeAnalyzer,
	},
	{
		name: config.CheckpointProfileGuard,
		at:   func(m Model) bool { return m.state == StateProfileGuard && !m.profileGuardLoading },
		hold: func(m Model) string {
			switch {
			case m.profileGuardErr != nil:
				return holdProfileGuardFailed
			case m.profileGuardResult.HasChanges():
				return holdProfileGuardChanges
			}
			return ""
		},
		advance: Model.advanceProfileGuard,
	},
	{
		name: config.CheckpointQueue,
		// Not while the query is in flight: there is nothing to review yet.
		at: func(m Model) bool { return m.state == StateQueueReview && !m.queueLoading },
		hold: func(m Model) string {
			if m.queueErr != nil {
				return holdQueueFailed
			}
			return ""
		},
		advance: Model.advanceQueue,
	},
	{
		name: config.CheckpointPush,
		// Not during the inline branch delete, which owns every key there.
		at: func(m Model) bool {
			return m.state == StateSucceeded && m.plan.PromotionBranch != "" && m.cleanupPhase == cleanupIdle
		},
		// A partial success still offers push, but a person decides it.
		hold: func(m Model) string {
			if !m.validatedClean() {
				return holdNotSucceeded
			}
			return ""
		},
		advance: Model.advanceToPush,
	},
	{
		// No name: the push decision is taken on the success screen.
		at: func(m Model) bool { return m.state == StatePushPreparation && m.pushPhase == pushConfirm },
		hold: func(m Model) string {
			switch {
			case m.pushErr != nil:
				return holdPushFailed
			case !m.validated():
				// Reusing a branch with nothing new to apply lands here
				// without validating anything in this run.
				return holdNotValidated
			}
			return ""
		},
		advance: Model.advancePush,
	},
	{
		name: config.CheckpointPR,
		at: func(m Model) bool {
			return m.state == StatePushPreparation && m.pushPhase == pushReady &&
				m.authState == github.AuthAuthenticated && m.prURL == "" && !m.aiPending
		},
		hold: func(m Model) string {
			if m.prErr != nil {
				return holdPRFailed
			}
			return ""
		},
		advance: func(m Model) (Model, tea.Cmd) {
			// createPRCmd reads the accepted suggestion; a failed one left
			// aiTitle empty, which falls back to the formula title.
			if m.automation().AITitle && m.aiTitle != "" {
				m.aiAccepted = true
			}
			return m.advanceCreatePR()
		},
	},
}

// validatedClean reports whether this run's validation ended in a full
// success, the only result the pilot pushes without asking.
func (m Model) validatedClean() bool {
	return m.report.Status == "Succeeded"
}

// validated reports whether this run's validation succeeded at all. A partial
// success counts: the user already decided to push it on the success screen.
func (m Model) validated() bool {
	return m.validatedClean() || m.report.Status == "SucceededPartial"
}

func checkpointAt(m Model) (checkpoint, bool) {
	for _, cp := range checkpoints {
		if cp.at(m) {
			return cp, true
		}
	}
	return checkpoint{}, false
}

// automation is the policy of the run's target.
func (m Model) automation() config.Automation {
	return m.deps.Config.AutomationFor(m.plan.TargetBranch)
}

// pilotEligible: only the normal promotion flow is ever automatic;
// re-promotion and the standalone modes keep their step-by-step flow.
func (m Model) pilotEligible() bool {
	return m.standaloneMode == "" && m.sourceRunID == ""
}

// flowRank orders the promotion screens so a key can be told apart as moving
// forward or back. Screens outside the flow rank 0 and decide nothing.
func flowRank(m Model) int {
	switch m.state {
	case StateTicketInput, StateCommitDiscovery, StateSourceConfirm, StateCommitSelection, StateTargetSelection:
		return 1
	case StatePlanPreview:
		return 2
	case StateBranchCreation:
		return 3
	case StateCherryPicking:
		return 4
	case StatePickVerification:
		return 5
	case StateDeltaGeneration:
		return 6
	case StatePackageReview:
		return 7
	case StateCodeAnalyzer:
		return 8
	case StateProfileGuard:
		return 9
	case StateQueueReview:
		return 10
	case StateValidationStart:
		return 11
	case StateValidationPolling:
		return 12
	case StateSucceeded:
		return 13
	case StatePushPreparation:
		return 14 + int(m.pushPhase)
	}
	return 0
}

// afterKey applies what a key press means to the pilot: confirming the plan
// arms it, going forward re-engages it, going back pauses it.
func (m Model) afterKey(prev Model) Model {
	from, to := flowRank(prev), flowRank(m)
	if prev.state == StatePlanPreview && m.state == StateBranchCreation {
		m.pilot = pilot{auto: m.pilotEligible() && m.automation().Auto}
		return m
	}
	if m.state == StateMainMenu || to == 1 || to == 2 {
		// Back at the menu, the selection or the plan, no run is launched:
		// the next plan confirmation decides again. This also covers the
		// screens outside the flow that lead back there (a cancelled branch
		// collision), so a late result cannot carry an automatic run on.
		m.pilot = pilot{}
		return m
	}
	if !m.pilot.auto || from == 0 || to == 0 {
		return m
	}
	switch {
	case to > from:
		m.pilot = pilot{auto: true}
	case to < from:
		// The user's own step back needs no explanation on screen.
		m.pilot = pilot{auto: true, paused: true}
	}
	return m
}

// refreshHold keeps a paused pilot's reason true to the screen. A blocker that
// appeared since the pause (a failed retry on a configured stop) becomes the
// reason. A blocker the user cleared (a retried queue query, an overridden
// empty package) re-engages the pilot, unless a configured stop also holds
// it: that one waits for a key even if the flow has moved on to another
// checkpoint, whose own blocker is then the reason shown.
func (m Model) refreshHold() Model {
	if !m.pilot.auto || !m.pilot.paused || m.pilot.hold == "" {
		return m
	}
	cp, ok := checkpointAt(m)
	if !ok {
		return m
	}
	switch reason := cp.hold(m); {
	case reason != "":
		m.pilot.hold, m.pilot.blocked = reason, true
		if cp.name != "" && m.automation().StopsAt(cp.name) {
			// Arrived here by message while paused: this stop counts too.
			m.pilot.stopped = true
		}
	case m.pilot.stopped:
		m.pilot.hold, m.pilot.blocked = holdConfiguredStop, false
	case m.pilot.blocked:
		m.pilot = pilot{auto: true}
	}
	return m
}

// settle runs after every message: while the pilot is engaged and the model
// waits on a checkpoint that nothing holds, it confirms it. prev is the model
// before the message and cmd the command the message produced.
func (m Model) settle(prev Model, msg tea.Msg, cmd tea.Cmd) (Model, tea.Cmd) {
	if _, ok := msg.(tea.KeyMsg); ok {
		m = m.afterKey(prev)
	}
	if _, ok := msg.(cancelDoneMsg); ok && m.pilot.auto {
		// The user asked to cancel this run. Even if Salesforce had already
		// finished it, the pilot must not carry it on to a push.
		m.pilot = pilot{auto: true, paused: true}
	}
	m = m.refreshHold()
	if !m.pilot.engaged() {
		return m, cmd
	}

	policy := m.automation()
	cmds := []tea.Cmd{cmd}
	for i := 0; i < maxPilotSettleSteps && m.pilot.engaged(); i++ {
		cp, ok := checkpointAt(m)
		if !ok {
			break
		}
		stopped := cp.name != "" && policy.StopsAt(cp.name)
		// A real blocker explains the pause better than a configured stop.
		if reason := cp.hold(m); reason != "" {
			m.pilot = pilot{auto: true, paused: true, hold: reason, blocked: true, stopped: stopped}
			break
		}
		if stopped {
			m.pilot = pilot{auto: true, paused: true, hold: holdConfiguredStop, stopped: true}
			break
		}

		rank := flowRank(m)
		var next tea.Cmd
		m, next = cp.advance(m)
		cmds = append(cmds, next)
		if flowRank(m) <= rank {
			// The action refused to move: its notice says why. Stopping here
			// also keeps a stuck checkpoint from looping.
			m.pilot.paused, m.pilot.hold = true, m.notice
		}
	}
	if len(cmds) == 1 {
		// Nothing was added: hand back the original command untouched.
		return m, cmd
	}
	return m, tea.Batch(cmds...)
}

// pauseBanner is the line a checkpoint's screen gains while the pilot waits
// on it. Other screens the user visits meanwhile do not show it.
func (m Model) pauseBanner() string {
	if !m.pilot.auto || !m.pilot.paused || m.pilot.hold == "" {
		return ""
	}
	if _, ok := checkpointAt(m); !ok {
		return ""
	}
	return styleWarn.Render(pauseLabel+m.pilot.hold) + "\n"
}

// planConsent is the plan preview's statement of what confirming starts.
func (m Model) planConsent() string {
	if !m.pilotEligible() || !m.automation().Auto {
		return ""
	}
	return "\n  " + planConsentLine + "\n"
}
