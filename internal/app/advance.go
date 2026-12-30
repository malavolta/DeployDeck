package app

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// Advance actions: what each confirmation key of the promotion flow does.
// Every one is called from its key handler and from the automatic pilot, so
// the manual and the automatic flow can never take different paths.

// deltaBlockedNotice is shown when the cherry-pick did not finish cleanly.
const deltaBlockedNotice = "delta y validación bloqueados: el cherry-pick no terminó limpiamente"

// advancePlan runs the confirmed plan: fetch and create the promotion branch.
// A new run starts here, so a report left by an earlier run in the same
// session is dropped: it says nothing about this one.
func (m Model) advancePlan() (Model, tea.Cmd) {
	m.report = salesforce.DeployReport{}
	m.state = StateBranchCreation
	m, spin := m.startSpinner()
	return m, tea.Batch(m.branchCreateCmd(), spin)
}

// advanceVerification enters delta generation. It is gated by the reused
// cherry-pick gate (delta-generation spec: "entry gated by post-pick
// verification"): a failed or aborted run never enters delta generation.
func (m Model) advanceVerification() (Model, tea.Cmd) {
	if !m.DeltaAllowed() {
		m.notice = deltaBlockedNotice
		return m, nil
	}
	m.notice = ""
	m.deltaErr = nil
	m.state = StateDeltaGeneration
	m, spin := m.startSpinner()
	return m, tea.Batch(m.deltaCmd(), spin)
}

// advanceQueue leaves the queue review and starts the validation.
func (m Model) advanceQueue() (Model, tea.Cmd) {
	m.notice = ""
	m.validateErr = nil
	m.state = StateValidationStart
	m, spin := m.startSpinner()
	return m, tea.Batch(m.validateCmd(), spin)
}

func (m Model) baseRef(branch string) string {
	bare := strings.TrimPrefix(branch, "origin/")
	if m.deps.Config.LocalOnly {
		return bare
	}
	return "origin/" + bare
}

// advanceToPush opens push preparation from the success screen. A run with
// no promotion branch (a standalone validate — HU-018) never created a
// deliverable branch, so push is nonsensical: `git push -u origin ""` is an
// invalid refspec (adversarial-review Finding 3). When localOnly is true,
// push and PR are skipped and the run remains on StateSucceeded.
func (m Model) advanceToPush() (Model, tea.Cmd) {
	if m.deps.Config.LocalOnly {
		m.notice = "modo localOnly: se omitió push y PR"
		m.state = StateSucceeded
		return m, nil
	}
	if m.plan.PromotionBranch == "" {
		m.notice = noBranchNotice
		return m, nil
	}
	m.pushErr = nil
	m.prErr = nil
	m.prURL = ""
	m.prExisting = false
	m.pushPhase = pushConfirm
	m.state = StatePushPreparation
	return m, nil
}

// advancePush runs the confirmed `git push -u`.
func (m Model) advancePush() (Model, tea.Cmd) {
	m.pushErr = nil
	m.pushPhase = pushPushing
	return m, m.pushCmd()
}

// advanceCreatePR fires `gh pr create`. createPRCmd reads effectiveTitle()
// and effectiveDescription() at call time, so aiAccepted must already hold
// the caller's choice.
func (m Model) advanceCreatePR() (Model, tea.Cmd) {
	m.pushPhase = pushPRCreating
	return m, m.createPRCmd()
}
