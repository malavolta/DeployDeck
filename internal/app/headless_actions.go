package app

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// The decisions a program takes on a run that waits. Each one presses the key
// the screen itself offers, so a headless decision can do nothing the TUI
// cannot. The quick deploy and the typed confirmations have no action: no
// key that leads to them is ever pressed here.

// ConfirmPlan confirms the plan preview, as enter does: the run starts and,
// on an automatic target, the pilot is armed.
func (m Model) ConfirmPlan() (Model, tea.Cmd, error) {
	switch {
	case !m.Waiting():
		return m, nil, errNotWaiting
	case m.state != StatePlanPreview:
		return m, nil, fmt.Errorf("there is no plan to confirm on the %s screen", screenName(m.state))
	}
	next, cmd := m.send(keyEnter)
	return next, cmd, nil
}

// Consent is what the caller confirmed besides the action itself. Each field
// is a flag of `resume`, named by Outcome.Requires where it is needed.
type Consent struct {
	// Recreate: the existing branch may be deleted and its PR closed.
	Recreate bool
	// Unvalidated: a branch this run did not validate may be pushed.
	Unvalidated bool
}

// ApplyAction is ApplyActionWith for a caller that can only confirm a
// recreate.
func (m Model) ApplyAction(action string, confirmRecreate bool) (Model, tea.Cmd, error) {
	return m.ApplyActionWith(action, Consent{Recreate: confirmRecreate})
}

// ApplyActionWith takes the decision action on the screen the run waits on.
// The caller runs cmd until the model waits again. A decision the screen does
// not offer, or one the screen refuses (continuing over unresolved
// conflicts), is an error and leaves the model as it was. So is one whose
// consent is missing: recreating the branch deletes it and closes its PR, and
// pushing after a reuse with nothing new sends a branch this run did not
// validate.
func (m Model) ApplyActionWith(action string, consent Consent) (Model, tea.Cmd, error) {
	if !m.Waiting() {
		return m, nil, errNotWaiting
	}
	allowed := m.Outcome().AllowedActions
	if !contains(allowed, action) {
		if len(allowed) == 0 {
			return m, nil, fmt.Errorf("action %q is not allowed: the %s screen accepts no action", action, screenName(m.state))
		}
		return m, nil, fmt.Errorf("action %q is not allowed on the %s screen; allowed actions: %s",
			action, screenName(m.state), strings.Join(allowed, ", "))
	}
	if action == ActionRecreate && !consent.Recreate {
		return m, nil, fmt.Errorf("action %q deletes the branch %s and closes its PR: confirm it with %s",
			action, m.branchName, FlagConfirmRecreate)
	}
	if m.unvalidatedPush() && !consent.Unvalidated {
		return m, nil, fmt.Errorf("action %q pushes the branch %s, which this run did not validate: confirm it with %s",
			action, m.plan.PromotionBranch, FlagAllowUnvalidated)
	}

	next, cmd := m.pressAction(action)
	if cmd == nil && next.state == m.state && next.pushPhase == m.pushPhase && next.emptyConfirmed == m.emptyConfirmed {
		// The key did nothing: the screen's notice says why.
		reason := next.notice
		if reason == "" {
			reason = "the screen did not accept it"
		}
		return m, nil, fmt.Errorf("action %q was refused: %s", action, reason)
	}
	return next, cmd, nil
}

// pressAction presses the keys of an action the current screen allows, and
// only keys of that screen: what comes after it is the pilot's to confirm, or
// the next action's.
func (m Model) pressAction(action string) (Model, tea.Cmd) {
	switch m.state {
	case StateBranchCollision:
		switch action {
		case ActionReuse:
			return m.send(keyRune('r'))
		case ActionRecreate:
			return m.send(keyRune('d'))
		}
		// The collision's cancel: the branch and its PR stay untouched.
		return m.send(tea.KeyMsg{Type: tea.KeyEsc})
	case StateCherryPickConflict:
		if action == ActionAbort {
			return m.send(keyRune('a'))
		}
		return m.send(keyRune('c'))
	case StatePackageReview:
		if action == ActionOverride {
			return m.send(keyRune('o'))
		}
		return m.send(keyEnter)
	case StateSucceeded:
		return m.send(keyRune('p'))
	case StatePushPreparation:
		switch m.pushPhase {
		case pushConfirm:
			return m.send(keyRune('p'))
		case pushReady:
			// g only shows the confirmation; the action is the confirmation.
			next, _ := m.send(keyRune('g'))
			return next.confirmPR()
		}
		return m.confirmPR()
	}
	// Pick verification and queue review.
	return m.send(keyEnter)
}

// confirmPR answers the PR confirmation. A suggested title nobody accepted
// makes the screen ask which title to use: the answer is the configured
// policy, the same one the pilot follows.
func (m Model) confirmPR() (Model, tea.Cmd) {
	if m.aiTitle != "" && !m.aiAccepted && !m.automation().AITitle {
		return m.send(keyRune('d'))
	}
	return m.send(keyRune('y'))
}

func contains(items []string, item string) bool {
	for _, it := range items {
		if it == item {
			return true
		}
	}
	return false
}

// RunInFlight returns the run of ticket to target that the startup found
// still moving: stopped in the middle of its cherry-pick, or with a
// validation that has not finished. Starting the same promotion again would
// run over it.
func (m Model) RunInFlight(ticket, target string) (runID string, ok bool) {
	for _, rec := range m.runs {
		if rec.Mode == "" && rec.Ticket == ticket && rec.Target == target && isResumable(rec, m.repoState) {
			return rec.RunID, true
		}
	}
	return "", false
}

// runEnded reports whether the run needs its promotion branch checked out no
// longer: it was delivered, its validation failed or was canceled, or it was
// aborted.
func (m Model) runEnded() bool {
	switch m.outcomeStatus() {
	case StatusDelivered, StatusDeliveredWithoutPR, StatusValidationFailed, StatusCanceled, StatusAborted:
		return true
	}
	return false
}

// LeaveRun is what a command does to the working tree before it exits, in
// place of the TUI's quit: a run that ended gives the repository back on the
// branch it started from, under the guard the quit uses; a run that waits
// keeps its promotion branch checked out for whoever resumes it. It returns
// the branch the repository is left on, "" when it cannot be read.
func (m Model) LeaveRun(ctx context.Context) string {
	g, dir := m.deps.Git, m.deps.GitRoot
	if g == nil {
		return ""
	}
	current, err := g.CurrentBranch(ctx, dir)
	if err != nil {
		return ""
	}
	if !m.runEnded() {
		return current
	}
	original := m.startBranch()
	exists := false
	if original != "" {
		if e, err := g.BranchExists(ctx, dir, original); err == nil {
			exists = e
		}
	}
	if shouldRestore(m.repoState.InProgress, original, current, exists) && g.Checkout(ctx, dir, original) == nil {
		return original
	}
	return current
}

// startBranch is the branch that was checked out when the run started. The
// record knows it even when this process started on the promotion branch.
func (m Model) startBranch() string {
	if m.deps.Runs != nil && m.runID != "" {
		if rec, err := m.deps.Runs.Load(m.runID); err == nil && rec.OriginalBranch != "" {
			return rec.OriginalBranch
		}
	}
	return m.originalBranch
}
