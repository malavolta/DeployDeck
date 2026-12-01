package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// Resuming a held run from another process. The record names the screen the
// run waits on; the run is brought back there by running again the last step
// that needs no decision, so what that step computes (verification, package
// summary, queue, report, PR data) is never stored. Nothing that reaches
// outside the repository runs before the user, or an agent, presses a key.

// holdResumed is why the pilot of a resumed run waits.
const holdResumed = "run reanudado: confirma para continuar"

// holdSnapshot is what the record of a run says about where it waits. The
// model keeps the last one it wrote so the record is touched only on change.
type holdSnapshot struct {
	runID                   string
	point                   string
	pushed                  bool
	reused                  bool
	emptyOverride           bool
	packageXML, destructive string
}

// resumeState is a resume on its way to the screen it rebuilds, and what the
// rebuilt screen still owes.
type resumeState struct {
	// pending is the run whose checks are in flight.
	pending string
	// err is why the last resume was refused; shown on the run history.
	err error
	// emptyOverride is given back to the package once its delta is rebuilt.
	emptyOverride bool
	// toQueue: an automatic run that was held past the package review walks
	// back to the queue by itself.
	toQueue bool
	// commentOwed: the rebuilt result screen held back the validation comment
	// of its PR. The key that continues the run posts it.
	commentOwed bool
}

// resumeReadyMsg ends the checks of a resume. report is the job's report when
// the rebuild needs it.
type resumeReadyMsg struct {
	rec    runs.Record
	report *reportDoneMsg
	err    error
}

// holdPointOf is the name a hold point has on the record: the screen's.
func holdPointOf(s State) string { return screenName(s) }

// holdLabels name each hold point on the run history.
var holdLabels = map[string]string{
	holdPointOf(StateBranchCollision):  "colisión de rama",
	holdPointOf(StatePickVerification): "verificación de los picks",
	holdPointOf(StateDeltaGeneration):  "generación del delta",
	holdPointOf(StatePackageReview):    "revisión del package",
	holdPointOf(StateQueueReview):      "cola de deploys",
	holdPointOf(StateValidationStart):  "inicio de la validación",
	holdPointOf(StateSucceeded):        "validación exitosa",
	holdPointOf(StateFailed):           "validación fallida",
	holdPointOf(StateCanceled):         "validación cancelada",
}

// holdLabel is the history's wording for where rec waits.
func holdLabel(rec runs.Record) string {
	if rec.HoldPoint == holdPointOf(StatePushPreparation) {
		if rec.Pushed {
			return "PR pendiente"
		}
		return "confirmación del push"
	}
	if l, ok := holdLabels[rec.HoldPoint]; ok {
		return l
	}
	return rec.HoldPoint
}

// isHeldResumable reports whether rec waits on a screen that can be rebuilt.
// A conflict is not one: it resumes only while the repository is still mid
// cherry-pick, by the rule that predates hold points.
func isHeldResumable(rec runs.Record) bool {
	return rec.Mode == "" && rec.HoldPoint != "" && rec.HoldPoint != holdPointOf(StateCherryPickConflict)
}

// isBareCollision reports whether rec only records a branch collision: the
// run created no branch, picked nothing and validated nothing. Such a record
// is never the earlier run of its branch.
func isBareCollision(rec runs.Record) bool {
	return rec.HoldPoint == holdPointOf(StateBranchCollision) && rec.Phase == "" && rec.JobID == "" && rec.PRUrl == ""
}

// earlierRuns is records without the bare collision records, which a reuse
// must not take for the run that built the branch.
func earlierRuns(records []runs.Record) []runs.Record {
	out := make([]runs.Record, 0, len(records))
	for _, rec := range records {
		if !isBareCollision(rec) {
			out = append(out, rec)
		}
	}
	return out
}

// holdsCollision reports whether the model's run is the record of a branch
// collision that no branch creation or reuse has turned into a run yet.
func (m Model) holdsCollision() bool {
	return m.runID != "" && m.held.runID == m.runID && m.held.point == holdPointOf(StateBranchCollision)
}

// holdAt is where the run rests. rest is false while it moves or shows a
// screen outside the run; an empty point at rest means the run ended.
func (m Model) holdAt() (point string, rest bool) {
	if m.state == StateBranchCollision {
		return holdPointOf(m.state), m.holdsCollision()
	}
	if m.plan.PromotionBranch == "" {
		// A standalone validation has no branch and nothing to rebuild.
		return "", false
	}
	held := holdPointOf(m.state)
	switch m.state {
	case StateAborted:
		return "", true
	case StateCanceled:
		// Canceled by the user: over. Reported as canceled by Salesforce: a
		// result like any other.
		if m.report.Status == "Canceled" {
			return held, true
		}
		return "", true
	case StateCherryPickConflict, StatePickVerification, StatePackageReview, StateSucceeded:
		return held, true
	case StateDeltaGeneration:
		return held, m.deltaErr != nil
	case StateQueueReview:
		return held, !m.queueLoading
	case StateValidationStart:
		return held, m.validateErr != nil
	case StateFailed:
		// A timed-out poll left the job running: it resumes by its job id.
		return held, !m.timedOut
	case StatePushPreparation:
		if m.prURL != "" {
			return "", true
		}
		return held, m.pushPhase == pushConfirm || m.pushPhase == pushReady || m.pushPhase == pushPRConfirm
	}
	return "", false
}

// persistHold writes where the run rests to its record. It runs after every
// message and touches the record only when what it says would change.
func (m Model) persistHold() Model {
	if m.deps.Runs == nil || m.runID == "" || m.standaloneMode != "" {
		return m
	}
	point, rest := m.holdAt()
	if !rest {
		return m
	}
	want := holdSnapshot{
		runID:         m.runID,
		point:         point,
		pushed:        m.currentPushed,
		reused:        m.reusing,
		emptyOverride: m.emptyConfirmed,
		packageXML:    m.plan.PackageXMLPath,
		destructive:   m.plan.DestructiveChangesPath,
	}
	if want == m.held {
		return m
	}
	rec, err := m.deps.Runs.Load(m.runID)
	if err != nil {
		return m
	}
	if snapshotOf(rec) != want {
		rec.HoldPoint = want.point
		rec.Pushed, rec.Reused, rec.EmptyOverride = want.pushed, want.reused, want.emptyOverride
		rec.PackageXMLPath, rec.DestructiveChangesPath = want.packageXML, want.destructive
		if err := m.deps.Runs.Save(rec); err != nil {
			return m
		}
	}
	// Remembered only once the record says it: a write that failed is tried
	// again on the next message.
	m.held = want
	return m
}

func snapshotOf(rec runs.Record) holdSnapshot {
	return holdSnapshot{
		runID:         rec.RunID,
		point:         rec.HoldPoint,
		pushed:        rec.Pushed,
		reused:        rec.Reused,
		emptyOverride: rec.EmptyOverride,
		packageXML:    rec.PackageXMLPath,
		destructive:   rec.DestructiveChangesPath,
	}
}

// newRunRecord is the record a run starts with, at branch creation, at a
// reuse with no earlier run, or at a branch collision.
func (m Model) newRunRecord(runID, phase string) runs.Record {
	now := m.now()
	return runs.Record{
		RunID:          runID,
		Ticket:         m.plan.Ticket,
		Target:         m.plan.TargetBranch,
		Alias:          m.plan.SandboxAlias,
		Commits:        commitSHAs(m.plan.SelectedCommits),
		CommitSubjects: commitSubjects(m.plan.SelectedCommits),
		PickTotal:      len(m.plan.SelectedCommits),
		Phase:          phase,
		CreatedAt:      now,
		UpdatedAt:      now,
		SourceRunID:    m.sourceRunID,
		TestLevel:      m.plan.TestLevel,
		Auto:           m.pilot.auto,
		SourceBranch:   m.source.Name,
		OriginalBranch: m.originalBranch,
	}
}

// recordCollision gives a run stopped on a branch collision a record, so it
// can be resumed there. The record becomes the run's own once the branch is
// recreated or reused, and is discarded if the collision is cancelled.
func (m Model) recordCollision() Model {
	if m.deps.Runs == nil || m.standaloneMode != "" || m.holdsCollision() {
		return m
	}
	// A collision an earlier session quit on left its record: this one takes
	// its place instead of adding another for the same branch.
	if stored, err := m.deps.Runs.List(); err == nil {
		for _, rec := range stored {
			if isBareCollision(rec) && git.RenderBranchName(m.deps.Config.BranchFormat, rec.Ticket, rec.Target) == m.branchName {
				_ = m.deps.Runs.Discard(rec.RunID)
			}
		}
	}
	base := m.plan.Ticket + "-to-" + m.plan.TargetBranch + "-" + m.now().Format("20060102150405")
	id := base
	for n := 2; ; n++ {
		// Never write over the record of another run started this second.
		if _, err := m.deps.Runs.Load(id); err != nil {
			break
		}
		id = base + "-" + strconv.Itoa(n)
	}
	rec := m.newRunRecord(id, "")
	rec.HoldPoint = holdPointOf(StateBranchCollision)
	if err := m.deps.Runs.Save(rec); err != nil {
		return m
	}
	m.runID = id
	m.held = snapshotOf(rec)
	return m
}

// discardCollision drops the record of a collision that did not become a run.
func (m Model) discardCollision() Model {
	if !m.holdsCollision() {
		return m
	}
	if m.deps.Runs != nil {
		_ = m.deps.Runs.Discard(m.runID)
	}
	m.runID = ""
	m.held = holdSnapshot{}
	return m
}

// restoreHoldFields puts back on the model what the record of a resumed run
// stores beyond its plan, so the next time the run rests its record keeps it.
func (m Model) restoreHoldFields(rec runs.Record) Model {
	m.reusing = rec.Reused
	m.currentPushed = rec.Pushed
	m.emptyConfirmed = rec.EmptyOverride
	m.plan = git.RegisterDeltaArtifacts(m.plan, rec.PackageXMLPath, rec.DestructiveChangesPath)
	m.held = snapshotOf(rec)
	return m
}

// withoutRun is records without the run runID.
func withoutRun(records []runs.Record, runID string) []runs.Record {
	out := make([]runs.Record, 0, len(records))
	for _, rec := range records {
		if rec.RunID != runID {
			out = append(out, rec)
		}
	}
	return out
}

// appendSubjects extends rec's subjects with those of added, keeping them
// index by index with rec.Commits even when the record predates them.
func appendSubjects(rec runs.Record, added []git.DiscoveredCommit) []string {
	subjects := make([]string, len(rec.Commits), len(rec.Commits)+len(added))
	copy(subjects, rec.CommitSubjects)
	return append(subjects, commitSubjects(added)...)
}

// rehydrateCommits rebuilds the selection of a run from its record.
func rehydrateCommits(shas, subjects []string) []git.DiscoveredCommit {
	commits := rehydrateSelectedCommits(shas)
	for i := range commits {
		if i < len(subjects) {
			commits[i].Subject = subjects[i]
		}
		commits[i].ShortSHA = commits[i].SHA
		if len(commits[i].SHA) > 7 {
			commits[i].ShortSHA = commits[i].SHA[:7]
		}
	}
	return commits
}

// resumeStep is the step a held run is rebuilt with.
type resumeStep int

const (
	resumeByBranch resumeStep = iota
	resumeByVerification
	resumeByDelta
	resumeByReport
	resumeByPushConfirm
	resumeByPRData
)

func resumeStepOf(rec runs.Record) resumeStep {
	switch rec.HoldPoint {
	case holdPointOf(StateBranchCollision):
		return resumeByBranch
	case holdPointOf(StatePickVerification):
		return resumeByVerification
	case holdPointOf(StatePushPreparation):
		switch {
		case rec.Pushed:
			return resumeByPRData
		case rec.JobID == "":
			// A reused branch with nothing new to apply validated nothing.
			return resumeByPushConfirm
		}
		return resumeByReport
	case holdPointOf(StateSucceeded), holdPointOf(StateFailed), holdPointOf(StateCanceled):
		return resumeByReport
	}
	// The delta failure, the package, the queue and a validation that did
	// not start all come back through the delta: it validates nothing.
	return resumeByDelta
}

// restoreRun puts the plan of rec back on the model, with nothing of an
// earlier run of this session left on it. It moves to no screen.
func (m Model) restoreRun(rec runs.Record) Model {
	m.ticket = rec.Ticket
	m.sourceRunID = rec.SourceRunID
	m.standaloneMode = ""
	m.source = git.Branch{Name: rec.SourceBranch, Remote: strings.HasPrefix(rec.SourceBranch, "origin/")}
	m.plan = git.DeploymentPlan{Ticket: rec.Ticket, SelectedCommits: rehydrateCommits(rec.Commits, rec.CommitSubjects)}
	m.plan = git.ConfirmTargetSelection(m.plan, rec.Target, rec.Alias, rec.TestLevel)
	m.branchName = git.RenderBranchName(m.deps.Config.BranchFormat, rec.Ticket, rec.Target)
	if rec.HoldPoint != holdPointOf(StateBranchCollision) {
		m.plan = git.RegisterPromotionBranch(m.plan, m.branchName)
	}
	m.plan = git.RegisterDeltaArtifacts(m.plan, rec.PackageXMLPath, rec.DestructiveChangesPath)
	// The range shortcut is only an optimization; without the discovery it
	// cannot be proven, so a recreated branch is picked commit by commit.
	m.contiguous = false
	m.reusing = rec.Reused
	m.currentPushed = rec.Pushed
	m.jobID = rec.JobID
	if (m.originalBranch == "" || m.originalBranch == m.branchName) && rec.OriginalBranch != "" {
		// This process started on the promotion branch (the earlier one was
		// killed there): quitting goes back where the run began.
		m.originalBranch = rec.OriginalBranch
	}

	m.report = salesforce.DeployReport{}
	m.reportPath, m.reportErr, m.timedOut = "", nil, false
	m.verification = git.PickVerification{}
	m.pickOutcome = git.PickOutcome{}
	m.pickIndex, m.pickTotal = 0, 0
	m.aborted, m.emptyConfirmed = false, false
	m.deltaErr, m.queueErr, m.validateErr = nil, nil, nil
	m.queue, m.queueLoading = nil, false
	m.pushErr, m.prErr, m.prURL, m.prExisting = nil, nil, "", false
	m.aiTitle, m.aiDescription, m.aiAccepted, m.aiPending, m.aiErr = "", "", false, false, nil
	m.notice = ""
	return m.resetCleanupState()
}

// resumeHeld starts the resume of a run held on a rebuildable screen. The
// run is first checked (its branch, and its report when the screen needs
// it); only when the checks pass does anything change.
func (m Model) resumeHeld(rec runs.Record) (tea.Model, tea.Cmd) {
	if m.resume.pending != "" {
		return m, nil
	}
	m.resume = resumeState{}
	if m.repoState.InProgress {
		return m.refuseResume(rec.RunID, errors.New("hay un cherry-pick en curso en el repositorio")), nil
	}
	m.resume.pending = rec.RunID
	return m, m.resumeCheckCmd(rec)
}

func (m Model) refuseResume(runID string, err error) Model {
	m.resume = resumeState{err: fmt.Errorf("no se puede reanudar el run %s: %w", runID, err)}
	return m
}

// resumeCheckCmd checks that rec can be rebuilt and prepares the repository:
// the job's report is read first, then the promotion branch is checked out,
// so a refused resume leaves the working tree as it found it.
func (m Model) resumeCheckCmd(rec runs.Record) tea.Cmd {
	g, dir, ctx := m.deps.Git, m.deps.GitRoot, m.ctx()
	restored := m.restoreRun(rec)
	branch := restored.branchName
	step := resumeStepOf(rec)

	// The same command the polling fires, for the job of the record.
	var fetch tea.Cmd
	if m.deps.SF != nil && rec.JobID != "" && (step == resumeByReport || step == resumeByPRData) {
		fetch = restored.reportCmd()
	}
	return func() tea.Msg {
		msg := resumeReadyMsg{rec: rec}
		// A result screen cannot be rebuilt without its report. The PR
		// screen only uses it for the validation comment and resumes anyway.
		needed := step == resumeByReport
		if fetch == nil && needed {
			msg.err = fmt.Errorf("no se puede leer el reporte del job %s: no hay cliente de Salesforce", rec.JobID)
			return msg
		}
		if fetch != nil {
			report, _ := fetch().(reportDoneMsg)
			if report.err == nil {
				msg.report = &report
			} else if needed {
				msg.err = fmt.Errorf("no se pudo leer el reporte del job %s: %w", rec.JobID, report.err)
				return msg
			}
		}
		if g != nil {
			msg.err = checkoutHeldBranch(ctx, g, dir, branch, step == resumeByBranch)
		}
		return msg
	}
}

// checkoutHeldBranch makes sure the promotion branch of a held run is still
// there and checked out. A collision only needs the branch to exist, locally
// or on origin: it is what the run collided with.
func checkoutHeldBranch(ctx context.Context, g *git.Service, dir, branch string, collision bool) error {
	gone := fmt.Errorf("la rama %s ya no existe", branch)
	if collision {
		exists, err := g.BranchExists(ctx, dir, branch)
		if err == nil && !exists {
			return gone
		}
		return err
	}
	exists, err := g.LocalBranchExists(ctx, dir, branch)
	if err != nil {
		return err
	}
	if !exists {
		return gone
	}
	current, err := g.CurrentBranch(ctx, dir)
	if err != nil {
		return err
	}
	if current == branch {
		return nil
	}
	// git would carry uncommitted changes of tracked files onto the promotion
	// branch, where the delta and the push would take them for the run's.
	// "HEAD" against "--" is the working tree and the index against HEAD.
	changed, err := g.ChangedFiles(ctx, dir, "HEAD", "--")
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		return fmt.Errorf("hay cambios sin confirmar en %d archivo(s) (%s); confírmalos o guárdalos con git stash antes de reanudar",
			len(changed), strings.Join(firstN(changed, 3), ", "))
	}
	return g.Checkout(ctx, dir, branch)
}

// firstN is the first n items, with "..." after them when there are more.
func firstN(items []string, n int) []string {
	if len(items) <= n {
		return items
	}
	return append(append([]string{}, items[:n]...), "...")
}

// onResumeReady lands the checks of a resume: a refusal stays on the history
// with its reason and leaves the record untouched; otherwise the run is
// restored and the step that rebuilds its screen is run again.
func (m Model) onResumeReady(msg resumeReadyMsg) (tea.Model, tea.Cmd) {
	if m.resume.pending != msg.rec.RunID {
		return m, nil
	}
	m.resume.pending = ""
	if m.state != StateRunHistory {
		// The user left the history meanwhile.
		return m, nil
	}
	if msg.err != nil {
		return m.refuseResume(msg.rec.RunID, msg.err), nil
	}
	return m.restoreRun(msg.rec).rebuildHold(msg.rec, msg.report)
}

// rebuildHold re-enters the last step before the hold of rec. The pilot comes
// back as the record and today's configuration decide, paused: the rebuilt
// screen's own key continues the run.
func (m Model) rebuildHold(rec runs.Record, report *reportDoneMsg) (tea.Model, tea.Cmd) {
	m.runID = rec.RunID
	m.held = snapshotOf(rec)
	m.pilot = pilot{}
	// pilotEligible: a re-promotion stays manual whatever its record says.
	if rec.Auto && m.pilotEligible() && m.deps.Config.AutomationFor(rec.Target).Auto {
		m.pilot = pilot{auto: true, paused: true, hold: holdResumed}
	}
	m.resume = resumeState{emptyOverride: rec.EmptyOverride}

	switch resumeStepOf(rec) {
	case resumeByBranch:
		// Creating the branch again lands on the collision again.
		return m.advancePlan()
	case resumeByVerification:
		m.state = StateCherryPicking
		return m, m.verifyCmd()
	case resumeByReport:
		if report == nil {
			return m.refuseResume(rec.RunID, fmt.Errorf("no se pudo leer el reporte del job %s", rec.JobID)), nil
		}
		// The report lands as a poll's would, on its result screen.
		next, cmd := m.armPolling().onReportDone(*report)
		landed, ok := next.(Model)
		if !ok || !salesforce.IsTerminal(report.report.Status) {
			return next, cmd
		}
		// A terminal report's only command is the validation comment of the
		// PR. A resume reaches nothing outside: the comment waits for the key
		// that continues the run (payOwedComment).
		landed.resume.commentOwed = cmd != nil
		return landed, nil
	case resumeByPushConfirm:
		return m.advanceToPush()
	case resumeByPRData:
		if report != nil {
			m.report = report.report
		}
		m.pushPhase = pushPushing
		m.state = StatePushPreparation
		return m, m.preparePRCmd()
	}
	past := rec.HoldPoint == holdPointOf(StateQueueReview) || rec.HoldPoint == holdPointOf(StateValidationStart)
	m.resume.toQueue = m.pilot.auto && past
	return m.advanceVerification()
}

// continueResume finishes a rebuild that goes through the delta: the package
// gets its override back and, for an automatic run that was held further on,
// the queue is queried again. The queue is where it stops.
func (m Model) continueResume(msg tea.Msg, cmd tea.Cmd) (Model, tea.Cmd) {
	if _, ok := msg.(deltaDoneMsg); !ok || (!m.resume.emptyOverride && !m.resume.toQueue) {
		return m, cmd
	}
	override, toQueue := m.resume.emptyOverride, m.resume.toQueue
	m.resume.emptyOverride, m.resume.toQueue = false, false
	if m.state != StatePackageReview {
		// The delta failed: its own screen says so.
		return m, cmd
	}
	if override && m.summary.Empty {
		m.emptyConfirmed = true
	}
	if cp, ok := checkpointAt(m); !toQueue || !ok || cp.hold(m) != "" {
		return m, cmd
	}
	m, next := m.confirmPackageReview()
	// Until the queue answers: without permission to read it the flow would
	// start the validation by itself (onQueueDone).
	m.resume.toQueue = true
	return m, tea.Batch(cmd, next)
}

// payOwedComment returns the validation comment a resume held back, once.
func (m Model) payOwedComment() (Model, tea.Cmd) {
	if !m.resume.commentOwed {
		return m, nil
	}
	m.resume.commentOwed = false
	return m, m.maybeTriggerValidationCommentCmd(m.report.Status)
}

// engagePilot lets a paused automatic run advance again after a key that
// decides on a screen the pilot has no checkpoint for.
func (m Model) engagePilot() Model {
	if m.pilot.auto {
		m.pilot = pilot{auto: true}
	}
	return m
}

// ResumeRun starts resuming the stored run runID on a model that finished its
// startup and waits on the main menu or the run history, as enter on its
// history row does. The caller runs cmd until the model waits again: it then
// is on the run's screen, or still on the history with ResumeErr saying why
// the run could not be rebuilt. A run that is neither held nor in flight is
// an error and leaves the model as it was.
func (m Model) ResumeRun(runID string) (Model, tea.Cmd, error) {
	switch {
	case m.deps.Runs == nil:
		return m, nil, errors.New("no run store is configured")
	case !m.Waiting():
		return m, nil, errNotWaiting
	case m.state != StateMainMenu && m.state != StateRunHistory:
		return m, nil, fmt.Errorf("a run cannot be resumed from the %s screen", screenName(m.state))
	}
	rec, err := m.deps.Runs.Load(runID)
	if err != nil {
		return m, nil, fmt.Errorf("run %s not found: %w", runID, err)
	}
	if !isResumable(rec, m.repoState) && !isHeldResumable(rec) {
		return m, nil, fmt.Errorf("run %s is not held: there is nothing to resume", runID)
	}
	next := m
	next.runs = append([]runs.Record{rec}, withoutRun(m.runs, runID)...)
	next.runsCursor = 0
	next.state = StateRunHistory
	next, cmd := next.send(keyEnter)
	return next, cmd, nil
}

// ResumeErr is why the last resume was refused, nil when it was not.
func (m Model) ResumeErr() error { return m.resume.err }
