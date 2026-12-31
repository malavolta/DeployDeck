package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
)

// Running the flow without a terminal: the choices a user makes on the first
// screens enter as data, the model says when it needs a key, and the screen
// it stopped on is turned into a result a program can read. Everything here
// goes through the same handlers the keys reach, so a headless run can never
// take a path the TUI does not have.

// Selection is what the user chooses before the plan preview.
type Selection struct {
	// Ticket is the ticket to promote.
	Ticket string
	// Source is the source branch, with or without "origin/". It is only
	// needed when the ticket has several candidate branches.
	Source string
	// Commits are full SHAs or unique prefixes of the commits to promote.
	// Empty means the commits the selection screen preselects.
	Commits []string
	// Target is the destination branch.
	Target string
}

// errNotWaiting means ApplySelection was called while a result was pending.
var errNotWaiting = errors.New("the flow is busy: it does not wait for a choice")

// ApplySelection takes the next step from a waiting model towards the plan
// preview of sel, pressing the key the user would press. The caller runs cmd
// until the model waits again and calls back; done reports that the model is
// on the plan preview. A choice that cannot be made is an error and leaves
// the model as it was.
func (m Model) ApplySelection(sel Selection) (next Model, cmd tea.Cmd, done bool, err error) {
	switch {
	case sel.Ticket == "":
		return m, nil, false, errors.New("a ticket is required")
	case sel.Target == "":
		return m, nil, false, errors.New("a target branch is required")
	case !m.Waiting():
		return m, nil, false, errNotWaiting
	}

	switch m.state {
	case StateError, StatePrereqCheck:
		next, cmd, dirty, err := m.PassPrereqs()
		if err == nil && dirty != nil {
			// A plan is never built over uncommitted changes.
			return m, nil, false, dirty
		}
		return next, cmd, false, err
	}

	if err := validateTarget(m.deps.Config, sel.Target); err != nil {
		return m, nil, false, err
	}

	switch m.state {
	case StatePlanPreview:
		return m, nil, true, nil
	case StateRunHistory:
		// A resumable run is offered at startup; a new plan declines it.
		next, cmd = m.send(tea.KeyMsg{Type: tea.KeyEsc})
		return next, cmd, false, nil
	case StateMainMenu:
		next = m
		next.ticket, next.ticketFromBranch = sel.Ticket, false
		next.menuCursor = menuIndex(StateTicketInput)
		next, cmd = next.send(keyEnter)
		return next, cmd, false, nil
	case StateTicketInput:
		next = m
		next.ticket, next.ticketFromBranch = sel.Ticket, false
		next, _ = next.send(keyEnter)
		if next.state != StateCommitDiscovery {
			return m, nil, false, fmt.Errorf("ticket %s was not accepted: %s", sel.Ticket, next.notice)
		}
		// The target is already known, so commits are classified against it
		// instead of the first configured destination.
		next.prelim = sel.Target
		return next, next.discoverCmd(), false, nil
	case StateSourceConfirm, StateCommitSelection:
		if next, cmd, moved, err := m.applySource(sel); err != nil || moved {
			return next, cmd, false, err
		}
		return m.applyCommits(sel)
	case StateTargetSelection:
		next = m
		next.targetCursor = destinationIndex(next.destinations, sel.Target)
		next, cmd = next.send(keyEnter)
		if next.state != StatePlanPreview {
			return m, nil, false, fmt.Errorf("target %q was not accepted: %s", sel.Target, next.notice)
		}
		return next, cmd, false, nil
	}
	return m, nil, false, fmt.Errorf("no plan can be built from the %s screen", screenName(m.state))
}

var keyEnter = tea.KeyMsg{Type: tea.KeyEnter}

func keyRune(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}

// send feeds one message through Update, as the program loop would.
func (m Model) send(msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func menuIndex(target State) int {
	for i, e := range visibleMenuEntries(menuEntries) {
		if e.target == target {
			return i
		}
	}
	return 0
}

// blockingPrereqs describes the blocking checks, "" when there is none.
func blockingPrereqs(checks []prereq.PrereqCheck) string {
	var parts []string
	for _, c := range checks {
		if c.Status == prereq.StatusBlocking {
			parts = append(parts, c.Name+": "+c.Detail)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "blocking prerequisites: " + strings.Join(parts, "; ")
}

// prereqWorkingTree is the prerequisite a cherry-pick stopped on a conflict
// always fails: its unresolved files are uncommitted changes.
const prereqWorkingTree = "working tree"

// PassPrereqs takes a model that waits on the prerequisite check past it, to
// the main menu, where the startup reads the repository and its runs. A
// blocker is the error and leaves the model as it was, with one exception:
// uncommitted changes alone are let through and returned as dirty, because a
// run held on a conflict cannot be resumed otherwise. Only once the startup
// has run can the caller tell that conflict (PickInProgress, StrayChanges)
// from someone's changes, and it must refuse the second. A model already past
// the check is returned untouched.
func (m Model) PassPrereqs() (next Model, cmd tea.Cmd, dirty, err error) {
	switch m.state {
	case StateError:
		return m, nil, nil, m.err
	case StatePrereqCheck:
	default:
		return m, nil, nil, nil
	}
	if !m.Waiting() {
		return m, nil, nil, errNotWaiting
	}
	if blockers := blockingPrereqs(m.checks); blockers != "" {
		for _, c := range m.checks {
			if c.Status == prereq.StatusBlocking && c.Name != prereqWorkingTree {
				return m, nil, nil, errors.New(blockers)
			}
		}
		dirty = errors.New(blockers)
	}
	// Without a checker the caller reports the prerequisites itself.
	next, cmd = m.send(prereqDoneMsg{})
	return next, cmd, dirty, nil
}

// PickInProgress reports whether the startup found the repository in the
// middle of a cherry-pick.
func (m Model) PickInProgress() bool { return m.repoState.InProgress }

// StrayChanges lists the tracked files with uncommitted changes, staged or
// not, that the commit being cherry-picked does not touch. A conflict leaves
// changes only in that commit's files; anything else is someone's work, which
// the run would carry along. Nil when no cherry-pick is in progress.
func (m Model) StrayChanges(ctx context.Context) ([]string, error) {
	g, dir := m.deps.Git, m.deps.GitRoot
	if g == nil || !m.repoState.InProgress {
		return nil, nil
	}
	// The working tree and the index against HEAD.
	changed, err := g.ChangedFiles(ctx, dir, "HEAD", "--")
	if err != nil {
		return nil, err
	}
	sha := m.repoState.CurrentSHA
	picked, err := g.ChangedFiles(ctx, dir, sha+"^", sha)
	if err != nil {
		return nil, err
	}
	var stray []string
	for _, f := range changed {
		if !contains(picked, f) {
			stray = append(stray, f)
		}
	}
	return stray, nil
}

// validateTarget refuses a target the target screen could not confirm, naming
// the ones it could.
func validateTarget(cfg config.Config, target string) error {
	var valid []string
	known := false
	for _, d := range git.ListDestinations(cfg) {
		if d.SandboxResolved {
			valid = append(valid, d.Branch)
		}
		known = known || d.Branch == target
	}
	choices := "no target is configured"
	if len(valid) > 0 {
		choices = "valid targets: " + strings.Join(valid, ", ")
	}
	if !known {
		return fmt.Errorf("unknown target %q; %s", target, choices)
	}
	if _, _, err := git.ResolveSandbox(cfg, target); err != nil {
		return fmt.Errorf("target %q has no sandbox configured; %s", target, choices)
	}
	return nil
}

// candidateNames are the candidate source branches without their "origin/"
// twins, sorted.
func candidateNames(candidates []git.Branch) []string {
	seen := map[string]bool{}
	var names []string
	for _, c := range candidates {
		if name := sourceRefName(c); !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// applySource settles the source branch. moved reports that it started a new
// discovery; otherwise the commits on screen already come from the source.
func (m Model) applySource(sel Selection) (next Model, cmd tea.Cmd, moved bool, err error) {
	names := candidateNames(m.discovery.CandidateBranches)
	want := strings.TrimPrefix(sel.Source, "origin/")
	resolved := m.state == StateCommitSelection && m.source.Name != ""

	if want == "" {
		switch {
		case resolved:
			return m, nil, false, nil
		case len(names) == 0:
			return m, nil, false, fmt.Errorf("no source branch found for ticket %s", sel.Ticket)
		case len(names) > 1:
			return m, nil, false, fmt.Errorf("several source branches match ticket %s: %s; choose one with --source",
				sel.Ticket, strings.Join(names, ", "))
		}
		// One branch, seen both locally and on origin: nothing to choose.
		want = names[0]
	}
	if resolved && sourceRefName(m.source) == want {
		return m, nil, false, nil
	}

	for _, c := range m.discovery.CandidateBranches {
		if sourceRefName(c) != want {
			continue
		}
		// The source prompt, with this branch as the one offered.
		next = m
		next.source = c
		next.state = StateSourceConfirm
		next, cmd = next.send(keyRune('s'))
		return next, cmd, true, nil
	}
	if len(names) == 0 {
		return m, nil, false, fmt.Errorf("source branch %q is not a candidate for ticket %s: no candidate was found", sel.Source, sel.Ticket)
	}
	return m, nil, false, fmt.Errorf("source branch %q is not a candidate for ticket %s; candidates: %s",
		sel.Source, sel.Ticket, strings.Join(names, ", "))
}

// applyCommits marks the named commits, or keeps the preselection, and
// confirms the selection once it is in place.
func (m Model) applyCommits(sel Selection) (next Model, cmd tea.Cmd, done bool, err error) {
	if len(m.items) == 0 {
		return m, nil, false, fmt.Errorf("no commits found for ticket %s between %s and %s", sel.Ticket, sel.Target, m.source.Name)
	}
	next = m
	if len(sel.Commits) > 0 {
		want, err := resolveCommits(m.items, sel.Commits, sel.Ticket)
		if err != nil {
			return m, nil, false, err
		}
		changed := false
		for i := range next.items {
			if next.items[i].Selected == want[i] {
				continue
			}
			// Only the last command matters: it sees the final selection.
			next.cursor = i
			next, cmd = next.send(keyRune('x'))
			changed = true
		}
		if changed {
			// The dependency warnings of the new selection land first.
			return next, cmd, false, nil
		}
	}

	next, cmd = next.send(keyEnter)
	if next.state != StateTargetSelection {
		return m, nil, false, fmt.Errorf(
			"no selectable commit for ticket %s in %s: every commit found is a merge or is already applied to %s",
			sel.Ticket, m.source.Name, sel.Target)
	}
	return next, cmd, false, nil
}

// resolveCommits maps each reference to the one selectable commit it names
// and returns the wanted selection, indexed like items.
func resolveCommits(items []git.CommitSelectionItem, refs []string, ticket string) ([]bool, error) {
	want := make([]bool, len(items))
	for _, raw := range refs {
		ref := strings.ToLower(strings.TrimSpace(raw))
		if ref == "" {
			return nil, errors.New("a commit reference is empty")
		}
		var matches []int
		for i, it := range items {
			if strings.HasPrefix(strings.ToLower(it.SHA), ref) {
				matches = append(matches, i)
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("commit %q is not among the commits found for ticket %s", raw, ticket)
		case 1:
		default:
			shorts := make([]string, len(matches))
			for j, i := range matches {
				shorts[j] = items[i].ShortSHA
			}
			return nil, fmt.Errorf("commit prefix %q is ambiguous: it matches %s", raw, strings.Join(shorts, ", "))
		}
		if it := items[matches[0]]; it.Disabled {
			return nil, fmt.Errorf("commit %q cannot be selected: %s", raw, it.Reason)
		}
		want[matches[0]] = true
	}
	return want, nil
}

// Waiting reports whether the model needs a key and no result of its own is
// pending: nothing more happens until someone decides.
func (m Model) Waiting() bool {
	switch m.state {
	case StatePrereqCheck:
		return !m.pluginInstalling && (m.deps.NewChecker == nil || len(m.checks) > 0)
	case StateCommitDiscovery, StateBranchCreation, StateCherryPicking, StateValidationPolling:
		return false
	case StateDeltaGeneration:
		return m.deltaErr != nil
	case StateCodeAnalyzer:
		return !m.analyzerLoading
	case StateProfileGuard:
		return !m.profileGuardLoading
	case StateValidationStart:
		return m.validateErr != nil
	case StateQueueReview:
		return !m.queueLoading
	case StateRunHistory:
		// The checks of a resume decide what the history shows next.
		return m.resume.pending == ""
	case StatePushPreparation:
		switch m.pushPhase {
		case pushPushing, pushPRCreating:
			return false
		}
		// The title suggestion decides what the PR screen offers.
		return !m.aiPending
	case StateBranchCleanup:
		return m.cleanupPhase != cleanupLoading && m.cleanupPhase != cleanupCounting
	case StateQuickDeploy:
		return m.gateCheckingRunID == "" && m.quickDeployingRunID == ""
	}
	return true
}

// Recurring reports whether msg is a tick that re-arms itself for as long as
// its screen is shown (the spinner, the cherry-pick re-poll). A driver must
// not wait for those on a model that is Waiting. The validation poll tick is
// not one: it is what moves a polling run forward.
func Recurring(msg tea.Msg) bool {
	switch msg.(type) {
	case tickMsg, spinnerTickMsg:
		return true
	}
	return false
}

// Outcome statuses.
const (
	StatusPlanned            = "planned"
	StatusDelivered          = "delivered"
	StatusDeliveredWithoutPR = "delivered_without_pr"
	StatusHeld               = "held"
	StatusValidationFailed   = "validation_failed"
	StatusCanceled           = "canceled"
	StatusAborted            = "aborted"
	StatusError              = "error"
)

// Actions a held run can be resumed with.
const (
	ActionContinue = "continue"
	ActionAbort    = "abort"
	ActionReuse    = "reuse"
	ActionRecreate = "recreate"
	ActionOverride = "override"
)

// Hold reasons of the screens that stop the flow without the pilot.
const (
	holdBranchExists      = "la rama de promoción ya existe"
	holdConflict          = "el cherry-pick tiene conflictos"
	holdDeltaFailed       = "la generación del delta falló"
	holdValidationNoStart = "la validación no pudo iniciarse"
	holdAwaitingDecision  = "el flujo espera una confirmación"
)

// Outcome is where a run stands, for a program to read. The JSON names are a
// contract: agents parse them.
type Outcome struct {
	Status          string          `json:"status"`
	Ticket          string          `json:"ticket,omitempty"`
	Target          string          `json:"target,omitempty"`
	Org             string          `json:"org,omitempty"`
	PromotionBranch string          `json:"promotionBranch,omitempty"`
	Commits         []OutcomeCommit `json:"commits,omitempty"`
	Warnings        []string        `json:"warnings,omitempty"`
	Steps           []OutcomeStep   `json:"steps,omitempty"`
	Screen          string          `json:"screen,omitempty"`
	HoldReason      string          `json:"holdReason,omitempty"`
	AllowedActions  []string        `json:"allowedActions,omitempty"`
	// Requires are the flags an allowed action is refused without.
	Requires        []string `json:"requires,omitempty"`
	ConflictedFiles []string `json:"conflictedFiles,omitempty"`
	RunID           string   `json:"runId,omitempty"`
	JobID           string   `json:"jobId,omitempty"`
	PRURL           string   `json:"prUrl,omitempty"`
	CompareURL      string   `json:"compareUrl,omitempty"`
	ReportPath      string   `json:"reportPath,omitempty"`
	// Branch is the branch a command that ran or resumed the run left the
	// repository on. The model does not know it: the command fills it in.
	Branch string `json:"branch,omitempty"`
	Error  string `json:"error,omitempty"`

	// The fields below belong to the standalone modes; a promotion has none.
	//
	// Mode is ModeDelta or ModeValidate.
	Mode string `json:"mode,omitempty"`
	// PackageXMLPath is the generated package.xml of a delta, or the manifest
	// a validation was given. DestructiveChangesPath is the delta's
	// destructiveChanges.xml, when it has one.
	PackageXMLPath         string `json:"packageXmlPath,omitempty"`
	DestructiveChangesPath string `json:"destructiveChangesPath,omitempty"`
	// Package is the summary of a generated delta.
	Package *OutcomePackage `json:"package,omitempty"`
	// CodeAnalyzer is the structured differential Code Analyzer result when
	// the run stops on StateCodeAnalyzer.
	CodeAnalyzer *OutcomeCodeAnalyzer `json:"codeAnalyzer,omitempty"`
	// ProfileGuard is the structured warning payload when the run stops on
	// StateProfileGuard.
	ProfileGuard *OutcomeProfileGuard `json:"profileGuard,omitempty"`
	// Validation is the result of a standalone validation.
	Validation *ValidationSummary `json:"validation,omitempty"`
}

// OutcomeCodeAnalyzer is the structured JSON payload emitted for
// StateCodeAnalyzer in headless/agent mode.
type OutcomeCodeAnalyzer struct {
	Passed             bool               `json:"passed"`
	AffectedFiles      int                `json:"affectedFiles"`
	TargetScannedFiles int                `json:"targetScannedFiles"`
	Increased          []OutcomeRuleDelta `json:"increased,omitempty"`
	Violations         []OutcomeViolation `json:"violations,omitempty"`
}

// OutcomeRuleDelta reports a violation count increase for one (file, engine, rule).
type OutcomeRuleDelta struct {
	File   string `json:"file"`
	Engine string `json:"engine"`
	Rule   string `json:"rule"`
	Before int    `json:"before"`
	After  int    `json:"after"`
	Delta  int    `json:"delta"`
}

// OutcomeViolation reports one concrete violation contributing to a regression.
type OutcomeViolation struct {
	File     string `json:"file"`
	Engine   string `json:"engine"`
	Rule     string `json:"rule"`
	Severity int    `json:"severity"`
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Message  string `json:"message"`
}

// OutcomeProfileGuard is the structured JSON payload emitted for
// StateProfileGuard in headless/agent mode.
type OutcomeProfileGuard struct {
	ProfilesScanned int                            `json:"profilesScanned"`
	Changes         []OutcomeProfilePermissionDiff `json:"changes,omitempty"`
}

// OutcomeProfilePermissionDiff reports one object/field/class permission change
// in a Salesforce profile XML file.
type OutcomeProfilePermissionDiff struct {
	File     string `json:"file"`
	Category string `json:"category"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
}

// OutcomeCommit is one commit of the plan.
type OutcomeCommit struct {
	SHA      string `json:"sha"`
	ShortSHA string `json:"shortSha,omitempty"`
	Subject  string `json:"subject,omitempty"`
}

// OutcomeStep is one step of the progress timeline. Status is one of done,
// running, pending, held, failed.
type OutcomeStep struct {
	Label  string `json:"label"`
	Status string `json:"status"`
}

// ExitCode is the process exit status of a command that ends on o.
func (o Outcome) ExitCode() int {
	switch o.Status {
	case StatusPlanned, StatusDelivered:
		return 0
	case StatusHeld:
		return 2
	case StatusValidationFailed, StatusCanceled, StatusAborted:
		return 3
	case StatusDeliveredWithoutPR:
		return 4
	}
	return 1
}

// Outcome describes the screen the model is on. It reads the model only.
func (m Model) Outcome() Outcome {
	o := Outcome{
		Status:          m.outcomeStatus(),
		Ticket:          m.plan.Ticket,
		Target:          m.plan.TargetBranch,
		Org:             m.plan.SandboxAlias,
		PromotionBranch: m.plan.PromotionBranch,
		Warnings:        m.outcomeWarnings(),
		Screen:          screenName(m.state),
		RunID:           m.runID,
		JobID:           m.jobID,
		PRURL:           m.prURL,
		CompareURL:      m.compareURL,
		ReportPath:      m.reportPath,
		Error:           m.outcomeError(),
	}
	if o.Ticket == "" {
		o.Ticket = m.ticket
	}
	if o.PromotionBranch == "" {
		// Before the branch exists, the name the plan would give it.
		o.PromotionBranch = m.branchName
	}
	for _, c := range m.plan.SelectedCommits {
		o.Commits = append(o.Commits, OutcomeCommit{SHA: c.SHA, ShortSHA: c.ShortSHA, Subject: c.Subject})
	}
	for _, s := range progressSteps(m) {
		o.Steps = append(o.Steps, OutcomeStep{Label: s.label, Status: stepStatusName(s.status)})
	}
	if m.state == StateCherryPickConflict {
		for _, f := range m.repoState.Unmerged {
			o.ConflictedFiles = append(o.ConflictedFiles, f.Path)
		}
	}
	if o.Status == StatusHeld {
		o.HoldReason = m.holdReason()
		o.AllowedActions = m.allowedActions()
		o.Requires = m.requires()
	}
	if m.state == StateCodeAnalyzer && !m.analyzerLoading {
		ca := &OutcomeCodeAnalyzer{
			Passed:             m.analyzerResult.Passed,
			AffectedFiles:      m.analyzerResult.AffectedFiles,
			TargetScannedFiles: m.analyzerResult.TargetScannedFiles,
		}
		for _, d := range m.analyzerResult.Increased {
			ca.Increased = append(ca.Increased, OutcomeRuleDelta{
				File: d.File, Engine: d.Engine, Rule: d.Rule,
				Before: d.Before, After: d.After, Delta: d.Delta,
			})
		}
		for _, v := range m.analyzerResult.NewViolations {
			ca.Violations = append(ca.Violations, OutcomeViolation{
				File: v.File, Engine: v.Engine, Rule: v.Rule,
				Severity: v.Severity, Line: v.Line, Column: v.Column, Message: v.Message,
			})
		}
		o.CodeAnalyzer = ca
	}
	if m.state == StateProfileGuard && !m.profileGuardLoading {
		pg := &OutcomeProfileGuard{ProfilesScanned: m.profileGuardResult.ProfilesScanned}
		for _, ch := range m.profileGuardResult.Changes {
			pg.Changes = append(pg.Changes, OutcomeProfilePermissionDiff{
				File: ch.File, Category: ch.Category, Name: ch.Name, Kind: ch.Kind, Detail: ch.Detail,
			})
		}
		o.ProfileGuard = pg
	}
	if m.standaloneMode != "" {
		return m.standaloneOutcome(o)
	}
	return o
}

func (m Model) outcomeStatus() string {
	switch m.state {
	case StatePlanPreview:
		return StatusPlanned
	case StateError:
		return StatusError
	case StatePrereqCheck:
		if prereqHasBlocking(m.checks) {
			return StatusError
		}
	case StateFailed:
		return StatusValidationFailed
	case StateCanceled:
		return StatusCanceled
	case StateAborted:
		return StatusAborted
	case StateRunHistory:
		if m.resume.err != nil {
			// The run could not be rebuilt: nothing is held on a screen.
			return StatusError
		}
	case StatePushPreparation:
		switch {
		case m.prURL != "":
			return StatusDelivered
		case m.pushPhase == pushReady && m.authState != github.AuthAuthenticated:
			// Pushed, and gh cannot open the PR: the user opens it.
			return StatusDeliveredWithoutPR
		}
	}
	return StatusHeld
}

// outcomeError is the error the current screen shows, "" when it shows none.
func (m Model) outcomeError() string {
	var err error
	switch m.state {
	case StateError:
		err = m.err
	case StatePrereqCheck:
		return blockingPrereqs(m.checks)
	case StateDeltaGeneration:
		err = m.deltaErr
	case StateCodeAnalyzer:
		err = m.analyzerErr
	case StateProfileGuard:
		err = m.profileGuardErr
	case StateQueueReview:
		err = m.queueErr
	case StateValidationStart:
		err = m.validateErr
	case StateRunHistory:
		err = m.ResumeErr()
	case StatePushPreparation:
		if err = m.pushErr; err == nil {
			err = m.prErr
		}
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// outcomeWarnings are the warnings the plan and verification screens show.
func (m Model) outcomeWarnings() []string {
	var out []string
	if m.sandboxWarn {
		out = append(out, fmt.Sprintf("la sandbox %s no está autenticada", m.plan.SandboxAlias))
	}
	out = append(out, m.selectionWarnings()...)
	return append(out, m.verification.Warnings()...)
}

// holdReason says why a held run waits: the pilot's reason when it paused on
// this screen, else the screen's own blocker. A resumed run's pilot pauses on
// every screen; where the screen has a blocker, that says more.
func (m Model) holdReason() string {
	cp, atCheckpoint := checkpointAt(m)
	own := ""
	if atCheckpoint {
		own = cp.hold(m)
	}
	if own == "" {
		// A failure another process hit: only the record knows it.
		own = blockerReasons[m.restBlocker()]
	}
	if atCheckpoint && m.pilot.auto && m.pilot.paused && m.pilot.hold != "" {
		if m.pilot.hold == holdResumed && own != "" {
			return own
		}
		return m.pilot.hold
	}
	switch m.state {
	case StateBranchCollision:
		return holdBranchExists
	case StateCherryPickConflict:
		return holdConflict
	case StateDeltaGeneration:
		return holdDeltaFailed
	case StateValidationStart:
		return holdValidationNoStart
	}
	if own != "" {
		return own
	}
	return holdAwaitingDecision
}

// Flags of `resume` an action can need besides --action.
const (
	FlagConfirmRecreate  = "--confirm-recreate"
	FlagAllowUnvalidated = "--allow-unvalidated"
)

// requires are the flags without which an action the screen allows is
// refused: recreating the branch, and pushing one this run did not validate.
func (m Model) requires() []string {
	switch {
	case m.state == StateBranchCollision:
		return []string{FlagConfirmRecreate}
	case m.unvalidatedPush():
		return []string{FlagAllowUnvalidated}
	}
	return nil
}

// allowedActions are the decisions the current screen accepts from a program.
// Each one is a key of the screen (ApplyAction); a screen that only offers to
// leave, or to type a confirmation, accepts none. There is no abort once the
// picks are done: a run nobody resumes simply stays where it is.
func (m Model) allowedActions() []string {
	switch m.state {
	case StateBranchCollision:
		return []string{ActionReuse, ActionRecreate, ActionAbort}
	case StateCherryPickConflict:
		return []string{ActionContinue, ActionAbort}
	case StatePickVerification, StateQueueReview:
		return []string{ActionContinue}
	case StateCodeAnalyzer:
		// Block advancing while Code Analyzer failed or found new violations.
		if m.analyzerErr == nil && m.analyzerResult.Passed {
			return []string{ActionContinue}
		}
		return nil
	case StateProfileGuard:
		// Warning-only: always allow continuing.
		return []string{ActionContinue}
	case StatePackageReview:
		switch {
		case m.standaloneMode == "delta":
			// The package is all a standalone delta produces.
			return nil
		case m.summary.Empty && !m.emptyConfirmed:
			return []string{ActionOverride}
		}
		return []string{ActionContinue}
	case StateSucceeded:
		// Not during the inline branch delete, which owns every key there.
		if m.plan.PromotionBranch != "" && m.cleanupPhase == cleanupIdle {
			return []string{ActionContinue}
		}
	case StatePushPreparation:
		switch m.pushPhase {
		case pushConfirm:
			return []string{ActionContinue}
		case pushReady, pushPRConfirm:
			if m.prURL == "" && m.authState == github.AuthAuthenticated {
				return []string{ActionContinue}
			}
		}
	}
	return nil
}

func stepStatusName(s stepStatus) string {
	switch s {
	case stepRunning:
		return "running"
	case stepDone:
		return "done"
	case stepHeld:
		return "held"
	case stepFailed:
		return "failed"
	}
	return "pending"
}

// screenNames are the stable names of the screens. They are part of the
// Outcome contract: a state may be added, never renamed.
var screenNames = map[State]string{
	StatePrereqCheck:        "prereq_check",
	StateTicketInput:        "ticket_input",
	StateCommitDiscovery:    "commit_discovery",
	StateCommitSelection:    "commit_selection",
	StateTargetSelection:    "target_selection",
	StatePlanPreview:        "plan_preview",
	StateBranchCreation:     "branch_creation",
	StateCherryPicking:      "cherry_picking",
	StateCherryPickConflict: "cherry_pick_conflict",
	StateAborted:            "aborted",
	StatePickVerification:   "pick_verification",
	StateDeltaGeneration:    "delta_generation",
	StatePackageReview:      "package_review",
	StateCodeAnalyzer:       "code_analyzer",
	StateProfileGuard:       "profile_guard",
	StateQueueReview:        "queue_review",
	StateValidationStart:    "validation_start",
	StateValidationPolling:  "validation_polling",
	StateCancelConfirm:      "cancel_confirm",
	StateSucceeded:          "succeeded",
	StateFailed:             "failed",
	StateCanceled:           "canceled",
	StateError:              "error",
	StateRunHistory:         "run_history",
	StatePushPreparation:    "push_preparation",
	StateBranchCleanup:      "branch_cleanup",
	StateQuickDeploy:        "quick_deploy",
	StateMainMenu:           "main_menu",
	StateDeltaSourceSelect:  "delta_source_select",
	StatePackageSelect:      "package_select",
	StateSandboxSelect:      "sandbox_select",
	StateSourceConfirm:      "source_confirm",
	StateBranchCollision:    "branch_collision",
	StateDeployGateBlocked:  "deploy_gate_blocked",
	StateRunDetail:          "run_detail",
}

func screenName(s State) string {
	return screenNames[s]
}
