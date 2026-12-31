package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/profileguard"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// Resuming a held run from another process. The record names the screen the
// run waits on; the run is brought back to that screen by running again the
// steps that lead to it and decide nothing, so what they compute
// (verification, package summary, queue, report, PR data) is never stored.
// Nothing that reaches outside the repository runs before the user, or an
// agent, presses a key.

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
	// head is the commit of the promotion branch when the run came to rest.
	head string
	// blocker is restBlocker when the run came to rest.
	blocker string
}

// What can hold a run on its push or PR screen and be gone from a rebuilt
// screen: the failure happened in another process, and a branch reused with
// nothing new looks, from its earlier run's record, like a validated one.
const (
	blockerPushFailed   = "push_failed"
	blockerPRFailed     = "pr_failed"
	blockerNotValidated = "not_validated"
)

// blockerReasons are the hold reasons of the blockers a record keeps.
var blockerReasons = map[string]string{
	blockerPushFailed:   holdPushFailed,
	blockerPRFailed:     holdPRFailed,
	blockerNotValidated: holdNotValidated,
}

// unvalidatedPush reports whether the run waits on the confirmation of a push
// it has no successful validation for.
func (m Model) unvalidatedPush() bool {
	return m.state == StatePushPreparation && m.pushPhase == pushConfirm && !m.validated()
}

// restBlocker is the blocker the record keeps for the screen the run rests
// on: the one this process hit, or the one the resumed record carried, for as
// long as the screen it belongs to is the one shown.
func (m Model) restBlocker() string {
	if m.state != StatePushPreparation || m.prURL != "" {
		return ""
	}
	switch m.pushPhase {
	case pushConfirm:
		switch {
		case !m.validated():
			return blockerNotValidated
		case m.pushErr != nil || m.resume.blocker == blockerPushFailed:
			return blockerPushFailed
		}
	case pushReady, pushPRConfirm:
		if m.prErr != nil || m.resume.blocker == blockerPRFailed {
			return blockerPRFailed
		}
	}
	return ""
}

// refusal is why a run cannot be resumed: in the TUI's words and, for a
// program that reads the outcome, in English.
type refusal struct{ es, en string }

func (r refusal) Error() string { return r.es }

// resumeState is a resume on its way to the screen it rebuilds, and what the
// rebuilt screen still owes.
type resumeState struct {
	// pending is the run whose checks are in flight.
	pending string
	// err is why the last resume was refused; shown on the run history.
	err error
	// emptyOverride is given back to the package once its delta is rebuilt.
	emptyOverride bool
	// toQueue: a run that was held past the package review walks back to the
	// queue by itself.
	toQueue bool
	// targetHold is the record's HoldPoint when walking back past the package
	// review so resume stops at CodeAnalyzer or ProfileGuard if held there.
	targetHold string
	// commentOwed: the rebuilt result screen held back the validation comment
	// of its PR. The key that continues the run posts it.
	commentOwed bool
	// silent: a command re-attached the run to its job. The comment of the
	// result is owed instead of posted: nobody decided anything yet.
	silent bool
	// blocker is the record's Blocker of the resumed run.
	blocker string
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
	holdPointOf(StateCodeAnalyzer):     "code analyzer",
	holdPointOf(StateProfileGuard):     "permisos de perfiles",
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
	case StateCodeAnalyzer:
		return held, !m.analyzerLoading
	case StateProfileGuard:
		return held, !m.profileGuardLoading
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
// message and touches the record only when what it says would change. prev is
// the model before the message.
func (m Model) persistHold(prev Model) Model {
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
		head:          m.held.head,
		blocker:       m.restBlocker(),
	}
	// The branch is read when the run comes to rest, not on every message of
	// a screen it already rests on. A record written before the head was
	// stored is left as it is while the run rests where that record says:
	// resuming it changes nothing.
	prevPoint, prevRest := prev.holdAt()
	arrived := !prevRest || prevPoint != point || prev.runID != m.runID
	if want == m.held && (!arrived || m.held.head == "") {
		return m
	}
	want.head = m.restingHead(point)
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
		rec.BranchHead, rec.Blocker = want.head, want.blocker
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
		head:          rec.BranchHead,
		blocker:       rec.Blocker,
	}
}

// restingHead is the commit the run's branch points at while it rests on
// point: what a later resume must still find there. For a collision it is the
// branch the run collided with. Empty when the run ended or it cannot be read.
func (m Model) restingHead(point string) string {
	g := m.deps.Git
	branch := m.plan.PromotionBranch
	if branch == "" {
		branch = m.branchName
	}
	if g == nil || point == "" || branch == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(m.ctx(), resumeDetectTimeout)
	defer cancel()
	head, ok, err := g.BranchHead(ctx, m.deps.GitRoot, branch)
	if err != nil || !ok {
		return ""
	}
	return head
}

// runStartBranch is the branch a new run's record says it began on. A process
// started on the promotion branch of a held run was left there by that run,
// not by the user: its run began where that one did.
func (m Model) runStartBranch() string {
	start := m.originalBranch
	if start == "" || m.deps.Runs == nil {
		return start
	}
	stored, err := m.deps.Runs.List()
	if err != nil {
		return start
	}
	for _, rec := range stored {
		held := rec.Mode == "" && rec.HoldPoint != "" && !isBareCollision(rec)
		if held && rec.OriginalBranch != "" && git.RenderBranchName(m.deps.Config.BranchFormat, rec.Ticket, rec.Target) == start {
			return rec.OriginalBranch
		}
	}
	return start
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
		OriginalBranch: m.runStartBranch(),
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
	rec.BranchHead = m.restingHead(rec.HoldPoint)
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
	m.resume.blocker = rec.Blocker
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
		case rec.JobID == "" || rec.Blocker == blockerNotValidated:
			// A reused branch with nothing new to apply validated nothing,
			// whatever the earlier run it extends did.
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
	m.analyzerLoading, m.analyzerErr, m.analyzerResult = false, nil, analyzer.DiffResult{}
	m.profileGuardLoading, m.profileGuardErr, m.profileGuardResult = false, nil, profileguard.CheckResult{}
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
// the job's report is read first, then the promotion branch is compared with
// what the run left and checked out, so a refused resume leaves the working
// tree as it found it.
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
			msg.err = checkoutHeldBranch(ctx, g, dir, rec, branch, step == resumeByBranch)
		}
		return msg
	}
}

// checkoutHeldBranch makes sure the promotion branch of the held run rec is
// still there, still what the run left, and checked out. A collision only
// needs the branch to exist, locally or on origin, as the refs say (nothing
// is fetched): it is what the run collided with.
func checkoutHeldBranch(ctx context.Context, g *git.Service, dir string, rec runs.Record, branch string, collision bool) error {
	gone := refusal{
		es: fmt.Sprintf("la rama %s ya no existe", branch),
		en: fmt.Sprintf("run %s cannot be resumed: branch %s no longer exists", rec.RunID, branch),
	}
	if collision {
		exists, err := g.BranchExists(ctx, dir, branch)
		if err != nil {
			return err
		}
		if !exists {
			return gone
		}
		return branchMoved(ctx, g, dir, rec, branch)
	}
	exists, err := g.LocalBranchExists(ctx, dir, branch)
	if err != nil {
		return err
	}
	if !exists {
		return gone
	}
	if err := branchMoved(ctx, g, dir, rec, branch); err != nil {
		return err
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

// branchMoved refuses a run whose branch no longer points at the commit the
// run left it on: another run recreated or extended it, so what this run
// built and validated is not what a push would send. A record written before
// the head was stored is not checked.
func branchMoved(ctx context.Context, g *git.Service, dir string, rec runs.Record, branch string) error {
	if rec.BranchHead == "" {
		return nil
	}
	head, ok, err := g.BranchHead(ctx, dir, branch)
	if err != nil {
		return err
	}
	if !ok || head == rec.BranchHead {
		return nil
	}
	return refusal{
		es: fmt.Sprintf("la rama %s cambió después de que este run se detuvo; inicia una nueva promoción", branch),
		en: fmt.Sprintf("run %s no longer matches branch %s: the branch changed after this run stopped; start a new promotion", rec.RunID, branch),
	}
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

// rebuildHold brings the run back to the screen rec names, re-running what
// leads to it. The pilot comes back as the record and today's configuration
// decide, paused: the rebuilt screen's own key continues the run.
func (m Model) rebuildHold(rec runs.Record, report *reportDoneMsg) (tea.Model, tea.Cmd) {
	m.runID = rec.RunID
	m.held = snapshotOf(rec)
	m.pilot = pilot{}
	// pilotEligible: a re-promotion stays manual whatever its record says.
	if rec.Auto && m.pilotEligible() && m.deps.Config.AutomationFor(rec.Target).Auto {
		m.pilot = pilot{auto: true, paused: true, hold: holdResumed}
	}
	m.resume = resumeState{emptyOverride: rec.EmptyOverride, blocker: rec.Blocker}

	switch resumeStepOf(rec) {
	case resumeByBranch:
		// The collision as it was. Trying the branch again could create it
		// and pick, were it gone from origin meanwhile.
		m.state = StateBranchCollision
		return m, nil
	case resumeByVerification:
		m.state = StateCherryPicking
		return m, m.verifyCmd()
	case resumeByReport:
		if report == nil {
			return m.refuseResume(rec.RunID, fmt.Errorf("no se pudo leer el reporte del job %s", rec.JobID)), nil
		}
		// The report lands as a poll's would, on its result screen. The run
		// already stores a terminal one: it is not stored again.
		replay := *report
		replay.stored = salesforce.IsTerminal(report.report.Status)
		next, cmd := m.armPolling().onReportDone(replay)
		landed, ok := next.(Model)
		if !ok || !replay.stored {
			return next, cmd
		}
		landed.reportPath = m.storedReportPath()
		// A terminal report's only command is the validation comment of the
		// PR. A resume reaches nothing outside: the comment waits for the key
		// that continues the run (payOwedComment).
		landed.resume.commentOwed = cmd != nil
		if rec.HoldPoint == holdPointOf(StatePushPreparation) && landed.state == StateSucceeded {
			// Held on the push confirmation: the result screen is on the way.
			landed, _ = landed.advanceToPush()
		}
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
	// Held past the package review: its confirmation is on the way.
	m.resume.toQueue = rec.HoldPoint == holdPointOf(StateCodeAnalyzer) || rec.HoldPoint == holdPointOf(StateProfileGuard) || rec.HoldPoint == holdPointOf(StateQueueReview) || rec.HoldPoint == holdPointOf(StateValidationStart)
	if m.resume.toQueue {
		m.resume.targetHold = rec.HoldPoint
	} else {
		m.resume.targetHold = ""
	}
	return m.advanceVerification()
}

// continueResume finishes a rebuild that goes through the delta: the package
// gets its override back and, for a run that was held further on, walks back
// through code analyzer and profile guard to the target hold point.
func (m Model) continueResume(msg tea.Msg, cmd tea.Cmd) (Model, tea.Cmd) {
	switch msg.(type) {
	case deltaDoneMsg:
		if !m.resume.emptyOverride && !m.resume.toQueue {
			return m, cmd
		}
		override, toQueue := m.resume.emptyOverride, m.resume.toQueue
		targetHold := m.resume.targetHold
		m.resume.emptyOverride, m.resume.toQueue, m.resume.targetHold = false, false, ""
		if m.state != StatePackageReview {
			// The delta failed: its own screen says so.
			return m, cmd
		}
		if override && m.summary.Empty {
			m.emptyConfirmed = true
		}
		if !toQueue {
			return m, cmd
		}
		// Whatever the package checkpoint would hold the pilot for was accepted
		// when the run went past it. Only a package that is empty now, with no
		// override, stays here.
		m, next := m.confirmPackageReview()
		switch m.state {
		case StateQueueReview:
			// Until the queue answers: without permission to read it the flow would
			// start the validation by itself (onQueueDone).
			m.resume.toQueue = true
		case StateCodeAnalyzer:
			if targetHold == holdPointOf(StateProfileGuard) || targetHold == holdPointOf(StateQueueReview) || targetHold == holdPointOf(StateValidationStart) {
				m.resume.targetHold = targetHold
			}
		case StateProfileGuard:
			if targetHold == holdPointOf(StateQueueReview) || targetHold == holdPointOf(StateValidationStart) {
				m.resume.targetHold = targetHold
			}
		default:
			return m, cmd
		}
		return m, tea.Batch(cmd, next)
	case codeAnalyzerDoneMsg:
		if m.state != StateCodeAnalyzer || m.resume.targetHold == "" {
			return m, cmd
		}
		targetHold := m.resume.targetHold
		m.resume.targetHold = ""
		if m.analyzerErr != nil || !m.analyzerResult.Passed {
			return m, cmd
		}
		m, next := m.advanceCodeAnalyzer()
		switch m.state {
		case StateProfileGuard:
			if targetHold == holdPointOf(StateQueueReview) || targetHold == holdPointOf(StateValidationStart) {
				m.resume.targetHold = targetHold
			}
		case StateQueueReview:
			m.resume.toQueue = true
		}
		return m, tea.Batch(cmd, next)
	case profileGuardDoneMsg:
		if m.state != StateProfileGuard || m.resume.targetHold == "" {
			return m, cmd
		}
		m.resume.targetHold = ""
		if m.profileGuardErr != nil || m.profileGuardResult.HasChanges() {
			return m, cmd
		}
		m, next := m.advanceProfileGuard()
		if m.state == StateQueueReview {
			m.resume.toQueue = true
		}
		return m, tea.Batch(cmd, next)
	}
	return m, cmd
}

// storedReportPath is the newest report file of the run, "" when it has none.
func (m Model) storedReportPath() string {
	if m.deps.Runs == nil || m.runID == "" {
		return ""
	}
	file, _, err := m.deps.Runs.LatestReport(m.runID, func([]byte) bool { return true })
	if err != nil {
		return ""
	}
	return file.Path
}

// jobBranchMoved refuses the run rec, whose validation is in flight, when its
// branch is no longer the one that validation was launched for.
func (m Model) jobBranchMoved(rec runs.Record) error {
	g := m.deps.Git
	if g == nil || rec.Mode != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx(), resumeDetectTimeout)
	defer cancel()
	return branchMoved(ctx, g, m.deps.GitRoot, rec, git.RenderBranchName(m.deps.Config.BranchFormat, rec.Ticket, rec.Target))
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
// the run could not be rebuilt. A run that is neither held nor in flight, or
// that is a standalone delta or validation, is an error and leaves the model
// as it was.
//
// Unlike that key, it never lets the run go past its validation: a run
// re-attached to its job waits on the result with its pilot paused, as every
// rebuilt screen does, and owes the comment of that result.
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
	if rec.Mode != "" {
		return m, nil, fmt.Errorf("run %s is a standalone %s run; it cannot be resumed", runID, rec.Mode)
	}
	if !isResumable(rec, m.repoState) && !isHeldResumable(rec) {
		return m, nil, fmt.Errorf("run %s is not held: there is nothing to resume", runID)
	}
	next := m
	next.runs = append([]runs.Record{rec}, withoutRun(m.runs, runID)...)
	next.runsCursor = 0
	next.state = StateRunHistory
	next, cmd := next.send(keyEnter)
	if next.state == StateValidationPolling {
		if next.pilot.auto {
			next.pilot = pilot{auto: true, paused: true, hold: holdResumed}
		}
		next.resume.silent = true
	}
	return next, cmd, nil
}

// ResumeErr is why the last resume was refused, nil when it was not. A
// refusal that has English wording for programs is returned in it.
func (m Model) ResumeErr() error {
	var r refusal
	if errors.As(m.resume.err, &r) {
		return errors.New(r.en)
	}
	return m.resume.err
}
