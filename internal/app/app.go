// Package app is the DeployDeck Bubble Tea TUI: the state machine that
// composes the prereq/discovery/selection/target/promotion/cherry-pick
// services into the interactive promotion flow
// (PrereqCheck -> ... -> PickVerification).
//
// Architecture invariant (enforced by boundary_test.go): app NEVER execs
// git/sf itself. Every external command is reached through the injected
// services — git.Service, salesforce.Client — which are the sole holders of
// the internal/exec seam. The Bubble Tea model is NEVER the source of truth
// for git state: it reconciles RepoState from the repository on every poll
// (design "repo is source of truth"). tea.ExecProcess interactive handoff
// ($EDITOR / mergetool) is injected via Deps.Edit by main so app itself need
// not import os/exec.
package app

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/gate"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/profileguard"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// State is the current screen/phase of the promotion flow, mirroring the
// design's cherry-pick-subset state machine.
type State int

const (
	// StatePrereqCheck runs HU-001 local prerequisites; blockers keep the
	// user here (retry) and OK advances to ticket input.
	StatePrereqCheck State = iota
	// StateTicketInput collects the ticket/incidence to promote.
	StateTicketInput
	// StateCommitDiscovery runs HU-002 discovery for the entered ticket.
	StateCommitDiscovery
	// StateCommitSelection is HU-003: choose which discovered commits to
	// promote.
	StateCommitSelection
	// StateTargetSelection is HU-004: choose the destination branch/sandbox.
	StateTargetSelection
	// StatePlanPreview shows the assembled DeploymentPlan and the git
	// commands about to run.
	StatePlanPreview
	// StateBranchCreation runs HU-005 fetch + promotion-branch creation.
	StateBranchCreation
	// StateCherryPicking runs HU-006 sequencer-driven cherry-pick.
	StateCherryPicking
	// StateCherryPickConflict is the conflict resolution screen; it
	// re-polls RepoState so external --continue/--abort reconcile live.
	StateCherryPickConflict
	// StateAborted is the terminal reached by a confirmed abort — NOT a
	// clean completion (delta/validation stay disabled).
	StateAborted
	// StatePickVerification is the post-pick verification screen; confirming
	// here (when DeltaAllowed) enters delta generation.
	StatePickVerification
	// StateDeltaGeneration runs HU-007 `sf sgd source delta`. On success it
	// advances to PackageReview; an sgd failure keeps the user here with the
	// raw output shown and never launches validation.
	StateDeltaGeneration
	// StatePackageReview is HU-008's pre-validation package summary. An empty
	// package blocks confirm until an explicit override.
	StatePackageReview
	// StateQueueReview is HU-009's real stop between package confirm and
	// validation start: it queries the active DeployRequest queue and shows
	// user/status/progress per job, highlighting the current run's own job
	// (when present) with its approximate position. A Tooling-API-permission
	// failure auto-skips to StateValidationStart (non-blocking); a generic
	// failure keeps the user here with the error shown (non-aborting).
	StateQueueReview
	// StateValidationStart runs HU-010 `sf project deploy validate --async`
	// and persists the run on jobId receipt. A CLI error keeps the flow alive
	// here (message + raw shown) rather than crashing.
	StateValidationStart
	// StateValidationPolling runs HU-011: a tea.Tick-driven poll of
	// `sf project deploy report`, bounded by a hard deadline, retrying
	// transient errors and persisting every raw report.
	StateValidationPolling
	// StateCancelConfirm is HU-012's typed-confirmation cancel screen, reached
	// ONLY from StateValidationPolling via the distinct `c` key (never `q`,
	// whose exit-leaves-job-active invariant is unchanged). It gates the
	// destructive `sf project deploy cancel` behind the user typing the exact
	// literal CANCELAR; confirming fires cancelCmd for the CURRENT run's own
	// job only. On success the run moves to StateCanceled and is persisted; on
	// failure the user stays here with the error shown and the run unmarked.
	StateCancelConfirm
	// StateSucceeded is the terminal success screen ({Succeeded,
	// SucceededPartial} both fold here).
	StateSucceeded
	// StateFailed is the terminal failure screen (validation Failed or the
	// poll's hard timeout).
	StateFailed
	// StateCanceled is the terminal screen for a Canceled validation job.
	StateCanceled
	// StateError is a terminal error screen.
	StateError
	// StateRunHistory is HU-013's run-history browse + resume-offer screen
	// (mockup docs/MOCKUPS_TUI.md "Historial De Runs"). Startup resume-detection
	// routes here PRE-SELECTED on a resumable run; Enter resumes it (routing
	// directly into StateCherryPickConflict or StateValidationPolling), q/esc
	// declines to the normal ticket-input flow. There is deliberately NO
	// literal StateSuspended — resume routes straight into the live states.
	StateRunHistory
	// StatePushPreparation is HU-014's post-success push + PR-preparation
	// screen (mockup docs/MOCKUPS_TUI.md "Push Y PR"). It is reachable ONLY
	// from StateSucceeded (which folds Succeeded+SucceededPartial) via the
	// distinct `p` key — never from Failed/Canceled/Aborted/Error, so push is
	// offered only after a successful validation. Its own sub-flow (pushPhase)
	// gates git push and gh PR creation behind explicit confirmations; it
	// composes the injected git.Service + github.Client and, like every other
	// screen, never execs directly (boundary_test.go holds).
	StatePushPreparation
	// StateBranchCleanup is HU-017's batch cleanup screen (branch-cleanup
	// spec: "Orphan Deploy Branches Listed For Batch Cleanup"), reached from
	// StateTicketInput via the distinct `b` key. It lists every orphan
	// deploy/* branch (git.Service.ListDeployBranches, correlated against
	// runs.List() by selectOrphans to exclude a live in-progress run's own
	// branch) with age/push-status/merged-label, offering per-row delete
	// (reusing the SAME unpushed-gate + BORRAR strong-confirm machinery
	// Group 3's inline current-branch delete uses) and a retention-prune
	// action (deps.Runs.Prune, UNCHANGED). q/esc return to StateTicketInput.
	StateBranchCleanup
	// StateQuickDeploy is HU-015's opt-in quick-deploy surface, reached from
	// StateRunHistory via the distinct `x` key on a row that is
	// quick-deploy-eligible (runs.QuickDeployEligible). It always shows the
	// suggested `sf project deploy quick --job-id <rec.JobID> --target-org
	// <rec.Alias>` command for the selected row (never auto-run); execution is
	// reachable ONLY when quickDeployExecAllowed(cfg, isProd) gates true AND the
	// user types the exact DEDICATED strong-confirm literal DESPLEGAR into
	// m.quickConfirm (ADR-2: a field/word deliberately separate from HU-012's
	// cancelInput/CANCELAR — a stray buffer can never cross-fire the wrong
	// destructive action). q/esc return to StateRunHistory. Appended last so
	// every prior State's value is never renumbered (HU-017's cleanupPhase
	// const precedent).
	StateQuickDeploy
	// StateMainMenu is HU-018's post-prereq landing (design ADR-1): once
	// prereqs pass (onPrereqDone) with no resumable run, the flow lands here
	// — the "menú principal" entry point — instead of jumping straight to
	// StateTicketInput. Its cursor+Enter selects one of the three modes:
	// "Promocionar ticket" enters the UNCHANGED full flow (StateTicketInput),
	// "Generar delta package" the standalone delta flow (StateDeltaSourceSelect),
	// "Validar package contra sandbox" the standalone validation flow
	// (StatePackageSelect). q/esc quit. Appended after StateQuickDeploy so every
	// prior State's value is never renumbered.
	StateMainMenu
	// StateDeltaSourceSelect is HU-018's standalone-delta base-branch picker
	// (Group 3): it lists git branches (git.ListBranches) and, on pick, seeds a
	// MINIMAL plan and fires deltaCmd. Reached from StateMainMenu's "Generar
	// delta package" entry with standaloneMode="delta".
	StateDeltaSourceSelect
	// StatePackageSelect is HU-018's standalone-validation package-path input
	// (Group 4): the user provides a package.xml path pre-checked via
	// parsePackageFile before launch. Reached from StateMainMenu's "Validar
	// package contra sandbox" entry with standaloneMode="validate".
	StatePackageSelect
	// StateSandboxSelect is HU-018's standalone-validation sandbox picker
	// (Group 4): it lists cfg.Sandboxes and, on confirm, pre-creates a
	// validate-mode run and fires validateCmd. Reached from StatePackageSelect.
	StateSandboxSelect
	// StateSourceConfirm is the current-branch confirm prompt: reached when
	// resolveSource yields resolveNeedsConfirm (m.source/m.discovery carry
	// the pending candidate/base result; no new Model fields).
	StateSourceConfirm
	// StateBranchCollision is incremental-promotion's dedicated collision
	// decision (incremental-promotion spec: "Branch Collision Offers Reuse,
	// Recreate, Or Cancel"), reached ONLY from onBranchCreated's
	// errors.Is(err, git.ErrPromotionBranchExists) branch — every OTHER
	// branchCreatedMsg error still lands on the unchanged StateError. It
	// offers exactly three choices (keyBranchCollision): `r` reuse & append
	// (reuseBranchCmd), `d` delete & recreate (DeleteLocalBranch + a fresh
	// branchCreateCmd), `c`/`esc` cancel back to StatePlanPreview — the
	// branch and any PR history are left untouched on cancel. Appended last
	// so every prior State's value is never renumbered.
	StateBranchCollision
	// StateDeployGateBlocked is deploy-gate's block screen (deploy-gate spec:
	// "Gate-Block Screen"), reached ONLY from StateQuickDeploy's typed-
	// DESPLEGAR confirmation when the target's enabled gate (config.GateFor)
	// has at least one unmet condition (onGateCheckDone's failed-Result
	// branch). It lists EVERY unmet condition + its reason (m.gateConditions)
	// — never only the first — and offers NO in-app override or bypass:
	// q/esc are the only live keys, backing out to StateRunHistory. Appended
	// last so every prior State's value is never renumbered.
	StateDeployGateBlocked
	// StateRunDetail is run-failure-detail's full-screen, scrollable run
	// detail, opened ONLY by `d` on StateRunHistory: headline, hint, run
	// fields and the shared report sections. Esc returns to history with the
	// cursor unchanged; q quits. Appended last so no State is renumbered.
	StateRunDetail
	// StateCodeAnalyzer runs differential Salesforce Code Analyzer
	// (`sf code-analyzer run`, target vs. HEAD) between PackageReview and
	// QueueReview. Violations or execution errors block advancing until fixed.
	// Appended last so no prior State is renumbered.
	StateCodeAnalyzer
	// StateProfileGuard warns when changed *.profile-meta.xml files alter
	// objectPermissions, fieldPermissions, or classAccesses relative to
	// origin/<target>. Warning-only: users may still press Enter to advance.
	StateProfileGuard
	// stateCount is the number of states. It MUST stay last: the parity test
	// ranges over every state below it and fails when a state has no fixture.
	stateCount
)

// cleanupPhase is HU-017 branch-cleanup's delete-confirmation sub-state,
// shared by the terminal screens' inline current-branch delete (Group 3:
// keySucceeded/keyAborted's `d`) and, later, the StateBranchCleanup batch
// screen's per-row delete (Group 4) — the two are mutually exclusive by
// construction (a Model is never on both StateSucceeded/StateAborted and
// StateBranchCleanup at once), so reusing one field across them is safe.
type cleanupPhase int

const (
	// cleanupIdle is the ZERO VALUE: no delete confirmation is in progress.
	// A terminal screen starts here; pressing `d` leaves it only once
	// unpushedCountCmd's result lands (onUnpushedCount picks confirm vs
	// strongConfirm) — this is deliberate so a stray key press before `d`
	// (e.g. a leftover `y`) can never be misread as a delete confirmation.
	cleanupIdle cleanupPhase = iota
	// cleanupConfirm is a normal, single-key ('y') confirmation — the
	// branch has zero unpushed commits (UnpushedCommitCount == 0).
	cleanupConfirm
	// cleanupStrongConfirm requires the exact typed literal BORRAR
	// (case-sensitive, via the dedicated m.deleteConfirm buffer) — the
	// branch has unpushed commits (design.md "Strong-confirm reuse").
	cleanupStrongConfirm
	// cleanupLoading is StateBranchCleanup's initial sub-state: the `b` key
	// (or a post-delete reload) fired listDeployBranchesCmd and its result
	// hasn't landed yet. Appended here rather than interleaved with the
	// Group 3 consts above, so their existing values are NEVER renumbered.
	cleanupLoading
	// cleanupBrowsing is StateBranchCleanup once the list has loaded: nav
	// (↑/↓/k/j), `d` (per-row delete, gated exactly like the terminal
	// screens' inline delete), `p` (retention-prune, gated behind
	// cleanupPruneConfirm), and `q`/`esc` (back to StateTicketInput) are all
	// live here.
	cleanupBrowsing
	// cleanupPruneConfirm is StateBranchCleanup's retention-prune
	// confirmation (branch-cleanup spec: "Run Retention Applied From The
	// Cleanup Surface"), reached via `p`. A single 'y'/'n' gate — pruning
	// deletes only already-decided-by-policy run.json directories, never a
	// git branch, so it does not warrant the typed BORRAR strong confirm.
	cleanupPruneConfirm
	// cleanupCounting is StateBranchCleanup's in-flight per-row unpushed-count
	// window (review H-1): pressing `d` CAPTURES the target row
	// (cleanupDeleteTarget) and parks here while unpushedCountCmd runs. Cursor-
	// move keys are inert here — and stay inert through the confirm phases — so
	// the confirm that lands can never bind to a DIFFERENT row than the one `d`
	// captured (the cursor-move TOCTOU). Appended last so the existing values
	// are never renumbered.
	cleanupCounting
)

// pushPhase is StatePushPreparation's sub-state machine (HU-014). It gates the
// two external side effects — `git push -u` and `gh pr create` — behind
// explicit confirmations so neither ever runs implicitly.
type pushPhase int

const (
	// pushConfirm shows the push command and waits for the explicit `p`
	// confirm before running git.Push (spec: "show the push command before
	// running it").
	pushConfirm pushPhase = iota
	// pushPushing is the in-flight window between the confirmed push and its
	// result (and the subsequent RemoteURL+AuthStatus prep).
	pushPushing
	// pushReady is the post-push screen: base/compare/suggested-title plus the
	// gh branch (authed → offer PR; absent/unauthenticated → compare URL).
	pushReady
	// pushPRConfirm is the authed-only explicit-confirm gate revealed by `g`;
	// only an explicit confirm key here fires gh pr create (spec invariant:
	// "no PR is created without explicit confirmation").
	pushPRConfirm
	// pushPRCreating is the in-flight window while gh pr create runs.
	pushPRCreating
)

// Deps carries the services and configuration the TUI composes. main() wires
// real NewOSRunner-backed services; tests inject fakes / real-git-on-temp-repo.
type Deps struct {
	// Git is the git service (real OSRunner in main, real-on-temp-repo in
	// integration tests). Required.
	Git *git.Service
	// SF is the read-only Salesforce shim, used for the target-selection
	// sandbox-auth warning and HU-010/011 validate + report calls. May be nil
	// (the warning is then skipped; delta/validation deps are wired by main).
	SF salesforce.Client
	// GH is the gh CLI client backing HU-014's StatePushPreparation: gh
	// auth-status detection and `gh pr create`. main() wires
	// github.New(runner); a nil GH degrades the push-preparation screen to the
	// compare-URL fallback (no PR offered), and — like every other dep —
	// internal/app reaches gh ONLY through this interface, never execing.
	GH github.Client
	// Delta generates HU-007 delta packages via `sf sgd source delta`. main()
	// wires delta.New(runner); nil disables delta generation.
	Delta *delta.Service
	// Analyzer runs differential Salesforce Code Analyzer checks between
	// PackageReview and QueueReview. main() wires analyzer.New(runner); nil
	// disables the step.
	Analyzer *analyzer.Service
	// ProfileGuard checks changed *.profile-meta.xml files for permission
	// differences relative to origin/<target> (warning-only). main() wires
	// profileguard.New(); nil disables the step.
	ProfileGuard *profileguard.Service
	// Runs persists validation runs under .deploydeck/runs/ (HU-010/011).
	// main() wires runs.NewWriter(dir); nil disables persistence.
	Runs *runs.Writer
	// Now returns the current time for HU-011's poll deadline. It is
	// injectable so ValidationPolling's timeout is testable without real
	// time; nil falls back to time.Now.
	Now func() time.Time
	// Config is the loaded, validated deploydeck.yaml.
	Config config.Config
	// Dir is the COMPATIBILITY BASE (design.md ADR-3): the pre-existing,
	// single conflated directory. It is normalized away into the three
	// named roots below, once, by normalizeRoots (called from New) —
	// GitRoot/ProjectDir/ArtifactsRoot each fall back to Dir whenever they
	// are left empty. Production (cmd/deploydeck) sets the three roots
	// explicitly and leaves Dir unset; every existing test literal
	// (`Deps{Dir: d, ...}`, 241 measured sites) keeps working unchanged,
	// asserting the flat-layout invariant (GitRoot==ProjectDir==
	// ArtifactsRoot==d) for free.
	Dir string
	// GitRoot is the true git repository top level: every Git-backed
	// operation (commands.go's ~20 g.<Method> sites, deltaCmd's sgd
	// child-cwd + --repo-dir) binds here (directory-resolution spec: "Git
	// Operations Bind To The Git Root").
	GitRoot string
	// ProjectDir is the SFDX project root (holds sfdx-project.json): all
	// four `sf project deploy *` commands (validate/report/quick/cancel)
	// bind here (directory-resolution spec: "`sf project` Commands Bind To
	// The SFDX Project Root").
	ProjectDir string
	// ArtifactsRoot is where .deploydeck/ actually lives: deltaCmd's
	// OutputDir and Runs both bind here — it must never relocate for an
	// existing install (design.md ADR-2).
	ArtifactsRoot string
	// NewChecker builds the HU-001 prereq.Checker for the prereq screen —
	// ZERO-ARG (design.md ADR-5): the composition root has already resolved
	// every root by the time this closure is wired, so internal/app must
	// not choose (or re-choose) a directory itself. When nil, the prereq
	// step is a no-op the caller drives with a prereqDoneMsg directly (used
	// by tests that start past prereqs).
	NewChecker func() (*prereq.Checker, error)
	// Edit optionally returns a tea.Cmd that hands off to an interactive
	// editor/mergetool over path (built by main via tea.ExecProcess, which
	// may import os/exec — app itself must not). nil disables the handoff.
	Edit func(path string) tea.Cmd
	// CheckUpdate reports whether a newer DeployDeck release exists (HU-019).
	// It is a SCALAR seam (stdlib types only, ADR-2): main composes the real
	// internal/update.Checker + internal/version.Version comparison behind
	// this func so internal/app never imports net/http or those leaves
	// directly (import-cycle discipline, boundary_test.go). nil disables the
	// startup update check entirely (same nil-degrades convention as
	// NewChecker/Delta/Runs/Edit above).
	CheckUpdate func(ctx context.Context) (hasUpdate bool, latest string, err error)
	// CanUpgrade gates the main-menu `u` key; ReleasesURL is the banner hint
	// for installs that cannot upgrade themselves.
	CanUpgrade  bool
	ReleasesURL string
	// GenerateSummary drafts a PR title/description suggestion from an
	// OPTIONAL local model (ai-pr-summary, closing HU-014's deferred "Idea
	// Futura"). It is a plain-typed SCALAR seam (design ADR-1, mirrors
	// CheckUpdate): main composes the real internal/ai.Client behind this
	// closure so internal/app never imports net/http or internal/ai
	// directly (boundary_test.go). commitSubjects and componentSummary are
	// built from data already on Model (m.plan.SelectedCommits, m.summary)
	// — no new git/HTTP call originates in internal/app. nil disables the
	// AI-suggestion affordance entirely (same nil-degrades convention as
	// CheckUpdate/NewChecker/Delta/Runs/Edit above).
	GenerateSummary func(ctx context.Context, ticket string, commitSubjects []string, componentSummary string) (title, description string, err error)
}

// Model is the Bubble Tea model. It holds the current State, the cumulative
// DeploymentPlan, and the service deps — never the authoritative git state,
// which is re-read from the repo on every poll.
type Model struct {
	deps  Deps
	state State
	err   error
	// pilot is the automatic flow of this run (autopilot.go).
	pilot pilot
	// held is what the run's record says about where it waits, and resume a
	// resume from the run history on its way there (resume_hold.go).
	held   holdSnapshot
	resume resumeState
	// notice is a transient, non-terminal message (e.g. an empty-selection
	// or unmapped-sandbox block) shown on the current screen.
	notice string

	// PrereqCheck
	checks []prereq.PrereqCheck

	// TicketInput
	ticket string
	// ticketFromBranch is true while ticket still holds the PRISTINE value
	// auto-seeded from m.originalBranch (keyMainMenu, via
	// git.TicketFromBranch) — never set for a manually-typed ticket. It
	// drives viewTicket's suggestion hint and is cleared the instant the
	// user edits the buffer (keyTicket's rune-append/backspace), so the hint
	// never lingers over a value the user has changed.
	ticketFromBranch bool

	// Discovery / Selection
	discovery   git.DiscoverResult
	source      git.Branch
	prelim      string // preliminary target used for discovery/classification
	items       []git.CommitSelectionItem
	cursor      int
	conflictIdx int // conflict-screen selection, independent of the commit cursor
	depWarnings []git.DependencyWarning

	// TargetSelection
	destinations []git.Destination
	targetCursor int
	sandboxWarn  bool

	// Plan / Branch
	plan       git.DeploymentPlan
	branchName string

	// originalBranch (HU-017) is the branch checked out at flow startup,
	// captured via originalBranchCmd batched from onPrereqDone (BEFORE any
	// promotion branch is created). quitCmd restores it on a terminal/
	// abandoned quit, guarded by shouldRestore. Empty when never captured
	// (deps.Git nil, or the capture itself errored) — shouldRestore already
	// treats "" as a no-op-restore signal.
	originalBranch string
	// currentPushed (HU-017) records whether THIS run's own promotion
	// branch (m.plan.PromotionBranch) was successfully pushed at least once
	// (set true by onPushDone's success branch). quitCmd's delete step uses
	// it to decide whether DeleteRemoteBranch also runs alongside
	// DeleteLocalBranch.
	currentPushed bool
	// pendingDeleteCurrent (HU-017) is set by an explicit inline delete
	// confirmation (normal or strong) on a terminal screen. The actual
	// delete is deferred to run INSIDE quitCmd, right after its restore
	// checkout — a branch can't be deleted while it is checked out.
	pendingDeleteCurrent bool
	// cleanupPhase (HU-017) gates the terminal screens' inline delete
	// confirmation UI; see the cleanupPhase type doc above.
	cleanupPhase cleanupPhase
	// deleteConfirm (HU-017) is the dedicated typed-BORRAR buffer for
	// cleanupStrongConfirm — a DEDICATED field, deliberately never HU-012's
	// cancelInput, so a stray CANCELAR/cancel buffer can never delete a
	// branch and vice versa (design.md "Strong-confirm reuse"). Group 4's
	// StateBranchCleanup per-row strong-confirm reuses this SAME field/word
	// (never both active at once — see cleanupPhase's doc comment).
	deleteConfirm string

	// StateBranchCleanup (HU-017 Group 4): cleanupBranches is the loaded,
	// orphan-only (selectOrphans-filtered) row list, each carrying its
	// best-effort merged/abandoned label; cleanupCursor is the selected row;
	// cleanupNotice is a DEDICATED transient message for this screen —
	// separate from the generic m.notice — so a stale load/delete/prune
	// error can never bleed onto (or be silently cleared by) an unrelated
	// screen's own notice.
	cleanupBranches []cleanupRow
	cleanupCursor   int
	cleanupNotice   string
	// cleanupDeleteTarget (HU-017, review H-1) is the branch NAME captured the
	// instant `d` is pressed on the batch screen, with cleanupDeleteTargetPushed
	// its push status. confirmDeleteOrphan deletes THIS captured branch — never
	// the live m.cleanupBranches[m.cleanupCursor], which the cursor-move TOCTOU
	// could have shifted to a different (possibly unpushed) row. onUnpushedCount
	// also drops any count whose branch no longer matches this target (a stale
	// result from a prior d/esc), so the confirm strength is always the one
	// computed for the captured branch.
	cleanupDeleteTarget       string
	cleanupDeleteTargetPushed bool

	// CherryPicking / Conflict
	contiguous      bool
	repoState       git.RepoState
	pickOutcome     git.PickOutcome
	continueEnabled bool
	continuePending []string
	aborted         bool
	// pickIndex/pickTotal are the live "pick N of M" shown on the conflict
	// screen — for a fresh sequence (set in onPickDone's conflict branch) and a
	// resumed one (recomputed live in resumeInto via derivePickIndex). pickTotal
	// is 0 outside a cherry-pick, so the view omits the counter then.
	pickIndex int
	pickTotal int

	// RunHistory (HU-013): the browsable past-run list that doubles as the
	// resume-offer surface. runs is the full List() snapshot (newest-first),
	// runsCursor the selected row (`d` opens StateRunDetail).
	runs       []runs.Record
	runsCursor int

	// width and height are the terminal size from tea.WindowSizeMsg; 0 means
	// unknown and leaves every view unwindowed and untruncated.
	width, height int

	// helpOpen is the modal `?` overlay: it replaces the body and swallows
	// every key but ?, Esc and ctrl+c.
	helpOpen bool
	// runReports caches the latest persisted report per RunID for the history
	// tail and the run detail; reportGen identifies the history session so a
	// load fired in an earlier session is dropped (run-failure-detail).
	runReports map[string]runReportEntry
	reportGen  int
	// detailScroll is StateRunDetail's top-line offset (clamped on use).
	detailScroll int
	// packageScroll, analyzerScroll, and profileGuardScroll are the top-line
	// offsets for the scrollable review screens (clamped on use).
	packageScroll      int
	analyzerScroll     int
	profileGuardScroll int
	// runsLoadErr is a failed fresh run-list load fired by the "Historial de
	// runs" menu entry (onRunHistoryLoaded). A DEDICATED field rendered only
	// by viewRunHistory — never the shared m.notice — so a stale load error
	// can never bleed onto another screen. Cleared on entry and on success.
	runsLoadErr error

	// RePromote (HU-016): sourceRunID links a completed re-promotion run back
	// to the prior run it was re-promoted from — seeded synchronously by
	// startRePromoteInto and threaded into the new run.Record at creation
	// (onBranchCreated). rePromoteMissing holds prior-run commit SHAs with no
	// patch-id equivalent in the new discovery range (onRePromoteSeeded),
	// surfaced as an explicit warning on the selection screen rather than
	// silently dropped (re-promotion spec: "Missing Commit Warned
	// Explicitly").
	sourceRunID      string
	rePromoteMissing []string

	// PushPreparation (HU-014): the sub-flow driving push + PR preparation
	// from the success screen. pushPhase is the sub-state machine; pushErr
	// holds a failed push's error (surfaced on pushConfirm, flow survives).
	// authState is the gh detection result; originURL is `origin`'s raw URL
	// (from git.RemoteURL); compareURL is the derived compare link (empty when
	// authed or when the origin form is unrecognized); compareErr/remoteErr
	// record the graceful-degradation causes. prURL is the created PR's URL
	// (also recorded on the run via MarkPRCreated); prErr is a failed
	// `gh pr create`'s error, shown with the manual base/compare/title data.
	pushPhase  pushPhase
	pushErr    error
	authState  github.AuthState
	originURL  string
	compareURL string
	compareErr error
	remoteErr  error
	prURL      string
	prErr      error
	// prExisting (incremental-promotion) is true only when onPrepDone found
	// an ALREADY-OPEN PR via github.Client.PRForBranch on the reuse path
	// (m.reusing) — it exists purely so viewPRData can word that block
	// distinctly ("PR existente") from one this run just created ("PR
	// creado"); PR creation itself was already skipped in that case.
	prExisting bool

	// IncrementalPromotion (reuse-on-collision): reusing is set true by
	// onReuseReady once a StateBranchCollision "reuse & append" completes
	// (Checkout -> FastForwardBranch -> FilterNotOnBranch, never before) —
	// it gates preparePRCmd's extra PRForBranch lookup so an ordinary
	// first-time promotion (a brand-new branch can never already have a PR)
	// never pays for it.
	reusing bool

	// AI suggestion (ai-pr-summary, closing HU-014's deferred "Idea
	// Futura"): aiTitle/aiDescription hold the last-generated suggestion
	// (empty until a request succeeds); aiPending is true while a request
	// is in flight (guards against a second concurrent request); aiAccepted
	// is set ONLY by the second, distinct 'a' press and is the sole switch
	// effectiveTitle() reads — a generated-but-unaccepted suggestion never
	// reaches gh pr create (spec: "Explicit Accept Overrides Only The
	// PR-Creation Title Source"). aiErr records a failed/degraded request
	// for internal bookkeeping only; the view never surfaces it (spec:
	// "Silent Graceful Degradation").
	aiTitle       string
	aiDescription string
	aiAccepted    bool
	aiPending     bool
	aiErr         error

	// PickVerification
	verification git.PickVerification
	deltaAllowed bool

	// DeltaGeneration / PackageReview (HU-007/008)
	deltaResult    delta.Result
	summary        delta.PackageSummary
	deltaErr       error // sgd failure, surfaced on DeltaGeneration
	emptyConfirmed bool  // explicit override to validate an empty package

	// QueueReview (HU-009)
	queue    []salesforce.DeployQueueEntry // parsed active DeployRequest queue
	queueErr error                         // generic (non-permission) query failure, surfaced on QueueReview
	identity string                        // own-job identity: Orgs()->FindByAlias(alias).Username

	// CancelConfirm (HU-012)
	cancelInput string // typed confirmation buffer; cancel fires only when == "CANCELAR"
	cancelErr   error  // failed-cancel error, surfaced on StateCancelConfirm (run left unmarked)

	// QuickDeploy (HU-015): quickConfirm is the DEDICATED typed-DESPLEGAR
	// buffer for StateQuickDeploy — deliberately never HU-012's cancelInput
	// (ADR-2: a stray CANCELAR/cancel buffer must never authorize a quick
	// deploy, and vice versa). quickErr surfaces a failed quickDeployCmd
	// (the run is left unmarked, mirroring cancelErr). The selected run
	// itself is read live from m.runs[m.runsCursor] — the cursor never moves
	// while on StateQuickDeploy, so no separate "which run" field is needed.
	//
	// quickDeployingRunID (adversarial-review Findings H-1/M-1/H-2) is the
	// RunID captured the instant a quick deploy is fired. It serves three
	// safety roles: (1) while non-empty it marks a deploy IN FLIGHT, so a
	// second Enter is a strict no-op — the same DESTRUCTIVE `sf project deploy
	// quick` can never fire twice (mirrors pushPushing); (2) it lets
	// onQuickDeployDone register the run by the CAPTURED id even if the user
	// navigated away before the done-msg landed (the subprocess uses a
	// background ctx and completes on the org regardless); (3) it identifies
	// which in-memory m.runs row to mark quick-deployed so the in-session
	// eligibility gate excludes it. Cleared on completion (success OR error).
	quickConfirm string
	// quickFromResult: StateQuickDeploy was opened from StateSucceeded (not run
	// history), so esc/q return there (ungated-env-deploy).
	quickFromResult     bool
	quickErr            error
	quickDeployingRunID string

	// Validation (HU-010/011)
	jobID       string
	runID       string
	runDir      string
	report      salesforce.DeployReport
	validateErr error // CLI validate error, surfaced on ValidationStart
	// validateRawPath (deploy-error-detail D7) is the persisted validate.json
	// companion's path when validateCmd fails at launch (before any jobId is
	// obtained), surfaced on viewValidationStart alongside the error message.
	validateRawPath string
	// reportPath (deploy-error-detail D5) is the latest persisted
	// report-NNN.json path, captured from AppendReport's return value —
	// surfaced on failure/result screens in place of the dead-end "revisa el
	// JSON crudo" hint.
	reportPath   string
	reportErr    error     // last transient report error, surfaced while polling
	pollDeadline time.Time // hard poll timeout, from injected Now + PollTimeout
	// pollStart is when polling was armed (or re-attached) and lastReportAt the
	// last successful report; the polling view derives elapsed time and the last
	// poll age from them at render time.
	pollStart, lastReportAt time.Time
	timedOut                bool // true when StateFailed was reached via the deadline
	// pollInFlight is true while a reportCmd is outstanding. It serializes the
	// poll loop so at most ONE `sf project deploy report` runs at a time: a
	// tick (or manual refresh) that arrives before the current report returns
	// is a no-op, and the next poll is scheduled only once onReportDone lands —
	// so a slow report can never let ticks pile up into concurrent subprocesses.
	pollInFlight bool
	// pollCtx / pollCancel bound the whole ValidationPolling session. Entering
	// polling arms a cancelable context that every reportCmd derives its
	// per-call timeout from; leaving polling (terminal, timeout, or user exit)
	// cancels it, tearing down any in-flight read-only `sf project deploy
	// report` subprocess. This NEVER touches the Salesforce job — report is
	// read-only, so cancelling the local query leaves the async validation
	// running and the persisted run resumable.
	pollCtx    context.Context
	pollCancel context.CancelFunc

	// UpdateNotice (HU-019): updateAvailable/updateLatest are set by
	// onUpdateCheckDone only when the check succeeds AND finds a newer
	// release (ADR-3 silent skip on any other outcome). View()'s
	// updateBanner() reads them; both stay zero-value ("" / false) whenever
	// Deps.CheckUpdate is nil or the check fails/finds nothing newer.
	updateAvailable bool
	updateLatest    string
	// upgradeRequested is set by `u`; main runs the upgrade after the TUI quits.
	upgradeRequested bool

	// StandaloneModes (HU-018): menuCursor indexes the FILTERED
	// visibleMenuEntries slice on StateMainMenu; standaloneMode ("" /"delta"/
	// "validate") is the ONLY behavioral discriminator in the otherwise-shared
	// review/command path (ADR-3) — set on menu dispatch, "" preserves the full
	// flow verbatim. branchList/branchCursor drive the standalone-delta base
	// picker (StateDeltaSourceSelect, Group 3); packagePath is the validated
	// package.xml path and sandboxList/sandboxCursor drive the
	// standalone-validation sandbox picker (StatePackageSelect/StateSandboxSelect,
	// Group 4).
	menuCursor     int
	standaloneMode string
	branchList     []git.Branch
	branchCursor   int
	packagePath    string
	sandboxList    []string
	sandboxCursor  int

	// DeployGate: gateCheckingRunID is the RunID captured the instant
	// gateCheckCmd is fired from keyQuickDeploy — the point-of-no-return gate
	// re-check between the typed-DESPLEGAR word-check and dispatch (mirrors
	// quickDeployingRunID's in-flight-capture pattern). gateConditions is the
	// full Conditions slice from the LAST failed gate.Evaluate, rendered by
	// viewDeployGateBlocked (every unmet condition + its reason, never only
	// the first).
	gateCheckingRunID string
	gateConditions    []gate.Condition

	// spinnerFrame (design D5) drives the animated progress spinner shown
	// during CommitDiscovery/BranchCreation/CherryPicking/DeltaGeneration/
	// ValidationStart — the 5 long-running states with no other live
	// feedback. Bumped by onSpinnerTick while m.state is one of those 5;
	// rendered by spinnerView (view.go), appended strictly AFTER each
	// screen's existing static text.
	spinnerFrame int
	// spinning is the single-flight guard for the spinnerCmd tick loop
	// (reliability fix): true while a tea.Tick spinner loop is already
	// scheduled. Every entry point into a spinner state routes its
	// spinnerCmd() through startSpinner, which seeds a new tick loop only
	// when spinning is false — so a spinner-state -> spinner-state
	// transition (e.g. StateBranchCreation -> StateCherryPicking) never
	// seeds a SECOND concurrent tick loop on top of the one already
	// running. onSpinnerTick resets it to false the instant the flow
	// leaves the spinner-state set, letting the next entry reseed.
	spinning bool

	// queueLoading is true from entering StateQueueReview (or its `r` refresh)
	// until queueDoneMsg lands, so the queue screen can animate while it loads.
	queueLoading bool

	// Code Analyzer (differential target vs. source check)
	analyzerLoading bool
	analyzerResult  analyzer.DiffResult
	analyzerErr     error

	// Profile Permission Guard (warning-only target vs. source check)
	profileGuardLoading bool
	profileGuardResult  profileguard.CheckResult
	profileGuardErr     error

	// Prereq plugin auto-install confirmation (StatePrereqCheck)
	pluginInstallConfirm bool
	pluginInstalling     bool
	pluginInstallErr     error
}

// menuEntry is one row of HU-018's StateMainMenu (design ADR-1): its display
// label, the State its Enter routes to, and whether the mode behind it is
// actually implemented. The implemented flag drives the hide-unimplemented
// mechanism (AC3): visibleMenuEntries filters to implemented==true, so a
// future not-yet-built mode declared here is never shown until it flips true.
type menuEntry struct {
	label       string
	description string
	target      State
	mode        string
	implemented bool
}

// menuEntries is HU-018's compile-time main-menu surface (design ADR-1
// "Hide-unimplemented"): the modes in display order. "Historial de runs" is
// kept LAST so the original three entries' indices never shift; it is the
// only way to reach StateRunHistory (and its x quick deploy / r re-promote)
// once every run is terminal, since startup resume detection only opens the
// history for a non-terminal run. The mechanism still hides any future entry
// added with implemented:false.
var menuEntries = []menuEntry{
	{
		label:       "Promocionar ticket",
		description: "Busca commits por ticket y los promociona a una rama destino",
		target:      StateTicketInput,
		implemented: true,
	},
	{
		label:       "Generar delta package",
		description: "Genera un package.xml de delta contra una rama base, sin validar",
		target:      StateDeltaSourceSelect,
		mode:        "delta",
		implemented: true,
	},
	{
		label:       "Validar package contra sandbox",
		description: "Valida un package.xml existente contra una sandbox configurada",
		target:      StatePackageSelect,
		mode:        "validate",
		implemented: true,
	},
	{
		label:       "Revisar rama (Code Analyzer + Perfiles)",
		description: "Analiza HEAD contra una rama base (Code Analyzer y permisos en perfiles)",
		target:      StateDeltaSourceSelect,
		mode:        "review",
		implemented: true,
	},
	{
		label:       "Historial de runs",
		description: "Revisa runs anteriores, reanuda, re-promociona o despliega una validación",
		target:      StateRunHistory,
		implemented: true,
	},
	{
		label:       "Limpieza de ramas",
		description: "Lista y borra ramas deploy/* huérfanas y aplica la retención de runs",
		target:      StateBranchCleanup,
		implemented: true,
	},
}

// visibleMenuEntries returns only the implemented entries, preserving their
// declared order — the hide-unimplemented filter (AC3) both the menu keys and
// view iterate, so an unimplemented mode never appears and the cursor only
// ever indexes reachable modes.
func visibleMenuEntries(entries []menuEntry) []menuEntry {
	out := make([]menuEntry, 0, len(entries))
	for _, e := range entries {
		if e.implemented {
			out = append(out, e)
		}
	}
	return out
}

// New builds the initial Model in StatePrereqCheck.
func New(deps Deps) Model {
	normalizeRoots(&deps)
	// With a checker wired the Doctor screen starts loading: arm the single
	// spinner tick loop here (Init seeds its first tick).
	return Model{deps: deps, state: StatePrereqCheck, spinning: deps.NewChecker != nil, runReports: map[string]runReportEntry{}}
}

// normalizeRoots seeds GitRoot/ProjectDir/ArtifactsRoot from the
// compatibility base Dir whenever they are left empty (design.md ADR-3).
// This function's own body is the ONLY place the Dir field is read anywhere
// in the package — every other site reads one of the three named roots
// instead (ADR-6's guard, roots_guard_test.go, enforces this as an
// executable invariant). It is a pure fallback: an explicitly-set root is
// NEVER overwritten, so ArtifactsRoot != ProjectDir stays expressible
// (ADR-2).
func normalizeRoots(deps *Deps) {
	if deps.GitRoot == "" {
		deps.GitRoot = deps.Dir
	}
	if deps.ProjectDir == "" {
		deps.ProjectDir = deps.Dir
	}
	if deps.ArtifactsRoot == "" {
		deps.ArtifactsRoot = deps.ProjectDir
	}
}

// State exposes the current state (for tests and callers).
func (m Model) State() State { return m.state }

// Err exposes any terminal error (for tests and callers).
func (m Model) Err() error { return m.err }

// Plan exposes the cumulative DeploymentPlan (for tests and callers).
func (m Model) Plan() git.DeploymentPlan { return m.plan }

// effectiveTitle is the SINGLE source of truth for which title every
// PR-creation slot uses (design ADR-3): the accepted AI title when
// aiAccepted, else the pre-existing github.SuggestedTitle formula. It is
// read by BOTH viewPRData (the displayed title/preview command/compare-URL
// block) and createPRCmd (the actual `gh pr create --title` argument), so
// the displayed command can never drift from the executed one. A
// generated-but-unaccepted suggestion (aiTitle set, aiAccepted false) does
// NOT change the result — only the explicit second 'a' accept does.
func (m Model) effectiveTitle() string {
	if m.aiAccepted {
		return m.aiTitle
	}
	return github.SuggestedTitle(m.plan.Ticket, m.plan.TargetBranch)
}

// effectiveDescription mirrors effectiveTitle(): the SINGLE source of truth
// for which body every PR-creation slot uses — the accepted AI description
// when aiAccepted, else "" (the historical default when no AI suggestion is
// accepted; gh pr create previously hardcoded --body ""). It is read by BOTH
// viewPRData's shown gh command preview and createPRCmd's actual `gh pr
// create --body` argument, so the displayed command can never drift from the
// executed one. A generated-but-unaccepted suggestion (aiDescription set,
// aiAccepted false) does NOT change the result — only the explicit second
// 'a' accept does.
func (m Model) effectiveDescription() string {
	if m.aiAccepted {
		return m.aiDescription
	}
	return ""
}

// Verification exposes the post-pick verification result.
func (m Model) Verification() git.PickVerification { return m.verification }

// DeltaAllowed reports whether the flow may proceed to the (out-of-slice)
// delta/validation step: it threads the run's real aborted flag into
// git.DeltaAndValidationAllowed, so a successful abort (clean tree, but
// aborted=true) is never mistaken for a clean completion.
func (m Model) DeltaAllowed() bool {
	return git.DeltaAndValidationAllowed(m.repoState, m.aborted)
}

// Init kicks off the prereq check and, concurrently, the HU-019
// update-availability check (design's data flow: "Init() = tea.Batch(
// runPrereqCmd(), checkUpdateCmd())"). tea.Batch drops nil cmds, so a nil
// Deps.CheckUpdate degrades to the pre-existing prereq-only startup.
func (m Model) Init() tea.Cmd {
	if m.deps.NewChecker != nil {
		return tea.Batch(m.runPrereqCmd(), m.checkUpdateCmd(), spinnerCmd())
	}
	return tea.Batch(m.runPrereqCmd(), m.checkUpdateCmd())
}

// ctx returns the context used for service calls. A short-lived TUI uses the
// background context; cancellation is handled by the process lifecycle.
func (m Model) ctx() context.Context { return context.Background() }

// pollContext returns the ValidationPolling session context reportCmd derives
// its per-call timeout from. It falls back to Background before polling is
// armed so the poll command is always safe to build.
func (m Model) pollContext() context.Context {
	if m.pollCtx != nil {
		return m.pollCtx
	}
	return context.Background()
}

// cancelPoll cancels the polling session context (if armed), tearing down any
// in-flight `sf project deploy report` subprocess. It is idempotent and a
// no-op before polling starts. It NEVER issues a `deploy cancel`: report is
// read-only, so the Salesforce job stays active and the run stays resumable.
func (m Model) cancelPoll() {
	if m.pollCancel != nil {
		m.pollCancel()
	}
}

// now returns the current time through the injected Deps.Now (nil → time.Now),
// so HU-011's poll deadline is deterministic under test.
func (m Model) now() time.Time {
	if m.deps.Now != nil {
		return m.deps.Now()
	}
	return time.Now()
}

// pollIntervalSeconds is the configured HU-011 report poll cadence, falling
// back to the package default when unset.
func (m Model) pollIntervalSeconds() int {
	if m.deps.Config.PollIntervalSeconds > 0 {
		return m.deps.Config.PollIntervalSeconds
	}
	return config.DefaultPollIntervalSeconds
}

// pollTimeoutSeconds is the configured HU-011 hard poll timeout, falling back
// to the package default when unset.
func (m Model) pollTimeoutSeconds() int {
	if m.deps.Config.PollTimeoutSeconds > 0 {
		return m.deps.Config.PollTimeoutSeconds
	}
	return config.DefaultPollTimeoutSeconds
}

// terminalState maps a terminal deploy-report status to its screen: both
// Succeeded and SucceededPartial fold into StateSucceeded (design's
// "SucceededPartial folds into StateSucceeded"), Failed and Canceled to their
// own terminal states.
func terminalState(status string) State {
	switch status {
	case "Failed":
		return StateFailed
	case "Canceled":
		return StateCanceled
	default: // Succeeded, SucceededPartial
		return StateSucceeded
	}
}

// deltaBaseDir is the configured base directory for delta artifacts, defaulting
// to config.DefaultDeltaOutputDir. The per-run directory
// (<base>/<ticket>-to-<target>) is composed by deltaCmd.
func deltaBaseDir(cfg config.Config) string {
	if cfg.Delta.OutputDir != "" {
		return cfg.Delta.OutputDir
	}
	return config.DefaultDeltaOutputDir
}

// UpgradeRequested reports whether `u` asked for an upgrade on the main menu.
func (m Model) UpgradeRequested() bool { return m.upgradeRequested }

// UpdateLatest returns the latest release tag found, "" when none.
func (m Model) UpdateLatest() string { return m.updateLatest }
