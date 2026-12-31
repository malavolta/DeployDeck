package app

import (
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// settleCmds runs cmd and every command its messages produce, in order, until
// none is left. Ticks are dropped: nothing here depends on them.
func settleCmds(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{withoutTicks(cmd)}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		next, nc := m.Update(msg)
		m = next.(Model)
		queue = append(queue, withoutTicks(nc))
	}
	return m
}

// planFrom applies sel to a fresh model step by step, settling the commands of
// each step, the way the headless driver does.
func planFrom(t *testing.T, deps Deps, sel Selection) (Model, error) {
	t.Helper()
	m := New(deps)
	m = settleCmds(t, m, m.Init())
	for step := 0; step < 20; step++ {
		next, cmd, done, err := m.ApplySelection(sel)
		if err != nil {
			return next, err
		}
		if done {
			return next, nil
		}
		m = settleCmds(t, next, cmd)
	}
	t.Fatal("the selection never reached the plan preview")
	return m, nil
}

func realGitDeps(dir string) Deps {
	return Deps{Git: git.New(execpkg.NewOSRunner()), Config: flowConfig(), Dir: dir}
}

// gitOutput returns the trimmed stdout of a git command run in dir.
func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func subjects(commits []git.DiscoveredCommit) []string {
	out := make([]string, len(commits))
	for i, c := range commits {
		out[i] = c.Subject
	}
	return out
}

func TestApplySelection_DefaultCommits_StopsOnPlanPreview(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupFlowRepo(t)

	m, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err != nil {
		t.Fatalf("ApplySelection: %v", err)
	}
	if m.State() != StatePlanPreview {
		t.Fatalf("state = %v, want the plan preview", m.State())
	}
	if !m.Waiting() {
		t.Error("the plan preview waits for a key")
	}
	plan := m.Plan()
	if got, want := subjects(plan.SelectedCommits), []string{"PROJ-1 add A", "PROJ-1 add B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("commits = %v, want the preselected %v", got, want)
	}
	if plan.Ticket != "PROJ-1" || plan.TargetBranch != "UAT" || plan.SandboxAlias != "UAT_SBX" {
		t.Errorf("plan = %+v", plan)
	}

	out := m.Outcome()
	want := Outcome{
		Status:          StatusPlanned,
		Ticket:          "PROJ-1",
		Target:          "UAT",
		Org:             "UAT_SBX",
		PromotionBranch: "deploy/PROJ-1-to-UAT",
		Screen:          "plan_preview",
		Commits: []OutcomeCommit{
			{SHA: plan.SelectedCommits[0].SHA, ShortSHA: plan.SelectedCommits[0].ShortSHA, Subject: "PROJ-1 add A"},
			{SHA: plan.SelectedCommits[1].SHA, ShortSHA: plan.SelectedCommits[1].ShortSHA, Subject: "PROJ-1 add B"},
		},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("outcome =\n%+v\nwant\n%+v", out, want)
	}
	if out.ExitCode() != 0 {
		t.Errorf("planned exits %d, want 0", out.ExitCode())
	}

	// Planning creates nothing: no promotion branch, still on main.
	if got := gitOutput(t, local, "branch", "--list", "deploy/*"); got != "" {
		t.Errorf("planning created a branch: %q", got)
	}
	if got := gitOutput(t, local, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("HEAD moved to %q", got)
	}
}

func TestApplySelection_ExplicitCommitByPrefix(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupFlowRepo(t)
	tip := gitOutput(t, local, "rev-parse", "origin/feature/PROJ-1")

	m, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT", Commits: []string{tip[:10]}})
	if err != nil {
		t.Fatalf("ApplySelection: %v", err)
	}
	if got, want := subjects(m.Plan().SelectedCommits), []string{"PROJ-1 add B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("commits = %v, want only %v", got, want)
	}
	if m.State() != StatePlanPreview {
		t.Errorf("state = %v, want the plan preview", m.State())
	}
}

func TestApplySelection_UnknownCommitIsAnError(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupFlowRepo(t)

	_, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT", Commits: []string{"0123456789"}})
	if err == nil || err.Error() != `commit "0123456789" is not among the commits found for ticket PROJ-1` {
		t.Fatalf("err = %v", err)
	}
}

func TestApplySelection_SeveralSourcesWithoutSourceIsAnError(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupSourceConfirmRepo(t)

	_, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT"})
	want := "several source branches match ticket PROJ-1: feature/PROJ-1, hotfix/PROJ-1; choose one with --source"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

func TestApplySelection_SourceResolvesTheAmbiguity(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupSourceConfirmRepo(t)

	for _, source := range []string{"hotfix/PROJ-1", "origin/hotfix/PROJ-1"} {
		m, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT", Source: source})
		if err != nil {
			t.Fatalf("--source %s: %v", source, err)
		}
		if got, want := subjects(m.Plan().SelectedCommits), []string{"PROJ-1 hotfix"}; !reflect.DeepEqual(got, want) {
			t.Errorf("--source %s: commits = %v, want %v", source, got, want)
		}
	}
}

func TestApplySelection_SourceThatIsNotACandidateIsAnError(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	local := setupSourceConfirmRepo(t)

	_, err := planFrom(t, realGitDeps(local), Selection{Ticket: "PROJ-1", Target: "UAT", Source: "release/9"})
	want := `source branch "release/9" is not a candidate for ticket PROJ-1; candidates: feature/PROJ-1, hotfix/PROJ-1`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

// selectionModel parks a model on the commit selection with one source and
// four commits: two selectable sharing a prefix, a merge and one already
// applied.
func selectionModel() Model {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.state = StateCommitSelection
	m.ticket = "PROJ-1"
	m.prelim = "UAT"
	m.source = git.Branch{Name: "origin/feature/PROJ-1", Remote: true}
	applied := discovered("ddd4444", "ddd4444", "PROJ-1 applied", false)
	applied.Equivalence = git.AlreadyAppliedBySHA
	m.discovery = git.DiscoverResult{
		Ticket:            "PROJ-1",
		CandidateBranches: []git.Branch{m.source},
		OrderedCommits: []git.DiscoveredCommit{
			discovered("abc1111", "abc1111", "PROJ-1 one", false),
			discovered("abc2222", "abc2222", "PROJ-1 two", false),
			discovered("ccc3333", "ccc3333", "PROJ-1 merge", true),
			applied,
		},
	}
	m.items = git.NewCommitSelectionItems(m.discovery.OrderedCommits, "PROJ-1")
	return m
}

func TestApplySelection_CommitRules(t *testing.T) {
	tests := []struct {
		name    string
		commits []string
		wantErr string
	}{
		{"ambiguous prefix", []string{"abc"}, `commit prefix "abc" is ambiguous: it matches abc1111, abc2222`},
		{"unknown", []string{"fff"}, `commit "fff" is not among the commits found for ticket PROJ-1`},
		{"merge", []string{"ccc3333"}, `commit "ccc3333" cannot be selected: ` + git.ReasonMergeCommit},
		{"already applied", []string{"ddd"}, `commit "ddd" cannot be selected: `},
		{"empty reference", []string{" "}, "a commit reference is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := selectionModel()
			next, cmd, done, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT", Commits: tt.commits})
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want prefix %q", err, tt.wantErr)
			}
			if done || cmd != nil {
				t.Error("a refused selection neither finishes nor runs a command")
			}
			if next.State() != StateCommitSelection || !reflect.DeepEqual(next.items, m.items) {
				t.Error("a refused selection leaves the model as it was")
			}
		})
	}

	t.Run("a named commit replaces the preselection", func(t *testing.T) {
		m := selectionModel()
		m.deps.Git = git.New(execpkg.NewFakeRunner())
		sel := Selection{Ticket: "PROJ-1", Target: "UAT", Commits: []string{"ABC2"}}
		next, _, done, err := m.ApplySelection(sel)
		if err != nil || done {
			t.Fatalf("first step: done=%v err=%v", done, err)
		}
		if got := selectedSHASet(next.items); !reflect.DeepEqual(got, map[string]bool{"abc2222": true}) {
			t.Fatalf("selected = %v, want only abc2222", got)
		}
		// The selection is in place: the next step confirms it.
		next, _, _, err = next.ApplySelection(sel)
		if err != nil || next.State() != StateTargetSelection {
			t.Fatalf("confirm step: state=%v err=%v", next.State(), err)
		}
		next, _, _, err = next.ApplySelection(sel)
		if err != nil || next.State() != StatePlanPreview {
			t.Fatalf("target step: state=%v err=%v", next.State(), err)
		}
		if _, _, done, _ = next.ApplySelection(sel); !done {
			t.Error("the plan preview is the end of the selection")
		}
	})

	t.Run("nothing selectable", func(t *testing.T) {
		m := selectionModel()
		m.items = m.items[2:]
		_, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"})
		want := "no selectable commit for ticket PROJ-1 in origin/feature/PROJ-1: every commit found is a merge or is already applied to UAT"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})

	t.Run("no commits in range", func(t *testing.T) {
		m := selectionModel()
		m.items = nil
		_, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"})
		want := "no commits found for ticket PROJ-1 between UAT and origin/feature/PROJ-1"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v\nwant %s", err, want)
		}
	})

	t.Run("no source branch", func(t *testing.T) {
		m := selectionModel()
		m.source, m.items, m.discovery.CandidateBranches = git.Branch{}, nil, nil
		_, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"})
		if err == nil || err.Error() != "no source branch found for ticket PROJ-1" {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestApplySelection_TargetAndFlagRules(t *testing.T) {
	menu := New(Deps{Dir: "/repo", Config: testConfig()})
	menu.state = StateMainMenu

	tests := []struct {
		name    string
		sel     Selection
		wantErr string
	}{
		{"no ticket", Selection{Target: "UAT"}, "a ticket is required"},
		{"no target", Selection{Ticket: "PROJ-1"}, "a target branch is required"},
		{"unknown target", Selection{Ticket: "PROJ-1", Target: "PROD"}, `unknown target "PROD"; valid targets: UAT`},
		{"target without sandbox", Selection{Ticket: "PROJ-1", Target: "INT"}, `target "INT" has no sandbox configured; valid targets: UAT`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, cmd, done, err := menu.ApplySelection(tt.sel)
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if done || cmd != nil || next.State() != StateMainMenu {
				t.Error("a refused selection starts nothing")
			}
		})
	}
}

func TestApplySelection_PrereqBlockersAreAnError(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.checks = []prereq.PrereqCheck{
		{Name: "git", Status: prereq.StatusOK},
		{Name: "sf cli", Status: prereq.StatusBlocking, Detail: "sf not found"},
	}

	_, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err == nil || err.Error() != "blocking prerequisites: sf cli: sf not found" {
		t.Fatalf("err = %v", err)
	}

	out := m.Outcome()
	if out.Status != StatusError || out.Error != "blocking prerequisites: sf cli: sf not found" || out.ExitCode() != 1 {
		t.Errorf("outcome = %+v (exit %d)", out, out.ExitCode())
	}
}

func TestApplySelection_FlowErrorIsReturned(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.state, m.err = StateError, errStub

	_, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"})
	if !errors.Is(err, errStub) {
		t.Fatalf("err = %v, want the model's error", err)
	}
}

func TestWaiting(t *testing.T) {
	at := func(state State, mut func(*Model)) Model {
		m := New(Deps{Dir: "/repo", Config: testConfig()})
		m.state = state
		if mut != nil {
			mut(&m)
		}
		return m
	}
	checker := func(m *Model) { m.deps.NewChecker = func() (*prereq.Checker, error) { return nil, nil } }

	tests := []struct {
		name string
		m    Model
		want bool
	}{
		{"prereq check running", at(StatePrereqCheck, checker), false},
		{"prereq check blocked", at(StatePrereqCheck, func(m *Model) {
			checker(m)
			m.checks = []prereq.PrereqCheck{{Name: "sf", Status: prereq.StatusBlocking}}
		}), true},
		{"prereq without a checker", at(StatePrereqCheck, nil), true},
		{"main menu", at(StateMainMenu, nil), true},
		{"discovery in flight", at(StateCommitDiscovery, nil), false},
		{"commit selection", at(StateCommitSelection, nil), true},
		{"plan preview", at(StatePlanPreview, nil), true},
		{"branch creation in flight", at(StateBranchCreation, nil), false},
		{"branch collision", at(StateBranchCollision, nil), true},
		{"cherry-picking", at(StateCherryPicking, nil), false},
		{"conflict", at(StateCherryPickConflict, nil), true},
		{"verification", at(StatePickVerification, nil), true},
		{"delta running", at(StateDeltaGeneration, nil), false},
		{"delta failed", at(StateDeltaGeneration, func(m *Model) { m.deltaErr = errStub }), true},
		{"package review", at(StatePackageReview, nil), true},
		{"queue loading", at(StateQueueReview, func(m *Model) { m.queueLoading = true }), false},
		{"queue review", at(StateQueueReview, nil), true},
		{"validation starting", at(StateValidationStart, nil), false},
		{"validation start failed", at(StateValidationStart, func(m *Model) { m.validateErr = errStub }), true},
		{"validation polling", at(StateValidationPolling, nil), false},
		{"succeeded", at(StateSucceeded, nil), true},
		{"failed", at(StateFailed, nil), true},
		{"push confirm", at(StatePushPreparation, func(m *Model) { m.pushPhase = pushConfirm }), true},
		{"pushing", at(StatePushPreparation, func(m *Model) { m.pushPhase = pushPushing }), false},
		{"push ready", at(StatePushPreparation, func(m *Model) { m.pushPhase = pushReady }), true},
		{"title suggestion pending", at(StatePushPreparation, func(m *Model) { m.pushPhase, m.aiPending = pushReady, true }), false},
		{"creating the PR", at(StatePushPreparation, func(m *Model) { m.pushPhase = pushPRCreating }), false},
		{"error", at(StateError, nil), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.m.Waiting(); got != tt.want {
				t.Errorf("Waiting() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRecurring(t *testing.T) {
	for _, msg := range []tea.Msg{tickMsg{}, spinnerTickMsg{}} {
		if !Recurring(msg) {
			t.Errorf("%T re-arms itself and must be recurring", msg)
		}
	}
	// The validation poll tick is what moves a polling run forward.
	for _, msg := range []tea.Msg{pollTickMsg{}, reportDoneMsg{}, discoverDoneMsg{}, tea.KeyMsg{}} {
		if Recurring(msg) {
			t.Errorf("%T must not be recurring", msg)
		}
	}
}

// runModel is a model mid-run: plan confirmed, pilot armed.
func runModel(state State) Model {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.state = state
	m.pilot = pilot{auto: true}
	m.plan = git.DeploymentPlan{
		Ticket:          "PROJ-1",
		TargetBranch:    "UAT",
		SandboxAlias:    "UAT_SBX",
		PromotionBranch: "deploy/PROJ-1-to-UAT",
		SelectedCommits: []git.DiscoveredCommit{discovered("abc1111", "abc1", "PROJ-1 one", false)},
	}
	m.runID = "20260102-PROJ-1"
	return m
}

func stepStatuses(steps []OutcomeStep) string {
	parts := make([]string, len(steps))
	for i, s := range steps {
		parts[i] = s.Status
	}
	return strings.Join(parts, " ")
}

func TestOutcome_HeldOnAPausedCheckpoint(t *testing.T) {
	m := runModel(StatePackageReview)
	m.summary.Empty = true
	m.pilot = pilot{auto: true, paused: true, hold: holdEmptyPackage, blocked: true}

	out := m.Outcome()
	if out.Status != StatusHeld || out.ExitCode() != 2 {
		t.Errorf("status = %q exit %d, want held and 2", out.Status, out.ExitCode())
	}
	if out.HoldReason != holdEmptyPackage {
		t.Errorf("holdReason = %q", out.HoldReason)
	}
	if !reflect.DeepEqual(out.AllowedActions, []string{ActionOverride}) {
		t.Errorf("allowedActions = %v", out.AllowedActions)
	}
	if out.Screen != "package_review" || out.RunID != "20260102-PROJ-1" {
		t.Errorf("screen = %q runId = %q", out.Screen, out.RunID)
	}
	if got, want := stepStatuses(out.Steps), "done done done done held pending pending pending pending"; got != want {
		t.Errorf("steps = %s, want %s", got, want)
	}
	if out.Steps[0].Label != progressLabels[stepBranch] || out.Steps[8].Label != progressLabels[stepPR] {
		t.Errorf("step labels = %+v", out.Steps)
	}
}

func TestOutcome_HeldWithoutAPilotNamesTheBlocker(t *testing.T) {
	// A manual target never arms the pilot: the screen's own blocker is the
	// reason an agent gets.
	m := runModel(StatePackageReview)
	m.pilot = pilot{}
	m.summary.HasDestructive = true

	out := m.Outcome()
	if out.Status != StatusHeld || out.HoldReason != holdDestructive {
		t.Errorf("status = %q holdReason = %q", out.Status, out.HoldReason)
	}
	if !reflect.DeepEqual(out.AllowedActions, []string{ActionContinue}) {
		t.Errorf("allowedActions = %v", out.AllowedActions)
	}
}

func TestOutcome_BranchCollision(t *testing.T) {
	out := runModel(StateBranchCollision).Outcome()
	if out.Status != StatusHeld || out.HoldReason != holdBranchExists || out.Screen != "branch_collision" {
		t.Errorf("outcome = %+v", out)
	}
	if !reflect.DeepEqual(out.AllowedActions, []string{ActionReuse, ActionRecreate, ActionAbort}) {
		t.Errorf("allowedActions = %v", out.AllowedActions)
	}
}

func TestOutcome_ConflictListsTheFiles(t *testing.T) {
	m := runModel(StateCherryPickConflict)
	m.repoState = git.RepoState{InProgress: true, CurrentSHA: "abc1111", Unmerged: []git.ConflictFile{{Path: "a.cls"}, {Path: "dir/b.cls"}}}

	out := m.Outcome()
	if out.Status != StatusHeld || out.HoldReason != holdConflict || out.ExitCode() != 2 {
		t.Errorf("status = %q holdReason = %q exit %d", out.Status, out.HoldReason, out.ExitCode())
	}
	if !reflect.DeepEqual(out.ConflictedFiles, []string{"a.cls", "dir/b.cls"}) {
		t.Errorf("conflictedFiles = %v", out.ConflictedFiles)
	}
	if !reflect.DeepEqual(out.AllowedActions, []string{ActionContinue, ActionAbort}) {
		t.Errorf("allowedActions = %v", out.AllowedActions)
	}
	if got, want := stepStatuses(out.Steps), "done held pending pending pending pending pending pending pending"; got != want {
		t.Errorf("steps = %s, want %s", got, want)
	}
}

func TestOutcome_ValidationFailed(t *testing.T) {
	m := runModel(StateFailed)
	m.jobID = "0Af000000000001"
	m.reportPath = "/repo/.deploydeck/runs/r1/report-003.json"
	m.report = salesforce.DeployReport{Status: "Failed"}

	out := m.Outcome()
	if out.Status != StatusValidationFailed || out.ExitCode() != 3 {
		t.Errorf("status = %q exit %d, want validation_failed and 3", out.Status, out.ExitCode())
	}
	if out.JobID != "0Af000000000001" || out.ReportPath != m.reportPath {
		t.Errorf("jobId = %q reportPath = %q", out.JobID, out.ReportPath)
	}
	if len(out.AllowedActions) != 0 || out.HoldReason != "" {
		t.Errorf("a finished run offers nothing: %+v", out)
	}
	if got, want := stepStatuses(out.Steps), "done done done done done done failed pending pending"; got != want {
		t.Errorf("steps = %s, want %s", got, want)
	}
}

func TestOutcome_TerminalStatuses(t *testing.T) {
	tests := []struct {
		state  State
		status string
		exit   int
	}{
		{StateCanceled, StatusCanceled, 3},
		{StateAborted, StatusAborted, 3},
		{StateError, StatusError, 1},
	}
	for _, tt := range tests {
		m := runModel(tt.state)
		if tt.state == StateError {
			m.err = errStub
		}
		out := m.Outcome()
		if out.Status != tt.status || out.ExitCode() != tt.exit {
			t.Errorf("%v: status = %q exit %d, want %q and %d", tt.state, out.Status, out.ExitCode(), tt.status, tt.exit)
		}
		if tt.state == StateError && out.Error != errStub.Error() {
			t.Errorf("error = %q", out.Error)
		}
	}
}

func TestOutcome_DeliveredWithPR(t *testing.T) {
	m := runModel(StatePushPreparation)
	m.pushPhase = pushReady
	m.authState = github.AuthAuthenticated
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m.prURL = "https://github.com/acme/repo/pull/7"

	out := m.Outcome()
	if out.Status != StatusDelivered || out.ExitCode() != 0 || out.PRURL != m.prURL {
		t.Errorf("outcome = %+v (exit %d)", out, out.ExitCode())
	}
	if got, want := stepStatuses(out.Steps), "done done done done done done done done done"; got != want {
		t.Errorf("steps = %s, want %s", got, want)
	}

	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"status", "ticket", "target", "org", "promotionBranch", "commits", "steps", "screen", "runId", "prUrl"}
	for _, key := range wantKeys {
		if _, ok := decoded[key]; !ok {
			t.Errorf("JSON lacks %q: %s", key, raw)
		}
	}
	if len(decoded) != len(wantKeys) {
		t.Errorf("empty fields must be omitted, got %s", raw)
	}
	commit := decoded["commits"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(commit, map[string]any{"sha": "abc1111", "shortSha": "abc1", "subject": "PROJ-1 one"}) {
		t.Errorf("commit JSON = %v", commit)
	}
	step := decoded["steps"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(step, map[string]any{"label": progressLabels[stepBranch], "status": "done"}) {
		t.Errorf("step JSON = %v", step)
	}
}

func TestOutcome_DeliveredWithoutPR(t *testing.T) {
	m := runModel(StatePushPreparation)
	m.pushPhase = pushReady
	m.authState = github.AuthUnauthenticated
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m.compareURL = "https://github.com/acme/repo/compare/UAT...deploy/PROJ-1-to-UAT"

	out := m.Outcome()
	if out.Status != StatusDeliveredWithoutPR || out.ExitCode() != 4 {
		t.Errorf("status = %q exit %d, want delivered_without_pr and 4", out.Status, out.ExitCode())
	}
	if out.CompareURL != m.compareURL || out.PRURL != "" {
		t.Errorf("compareUrl = %q prUrl = %q", out.CompareURL, out.PRURL)
	}
}

func TestOutcome_PRFailureIsHeld(t *testing.T) {
	m := runModel(StatePushPreparation)
	m.pushPhase = pushReady
	m.authState = github.AuthAuthenticated
	m.report = salesforce.DeployReport{Status: "Succeeded"}
	m.prErr = errStub
	m.pilot = pilot{auto: true, paused: true, hold: holdPRFailed, blocked: true}

	out := m.Outcome()
	if out.Status != StatusHeld || out.HoldReason != holdPRFailed || out.Error != errStub.Error() {
		t.Errorf("outcome = %+v", out)
	}
	if !reflect.DeepEqual(out.AllowedActions, []string{ActionContinue}) {
		t.Errorf("allowedActions = %v", out.AllowedActions)
	}
}

func TestOutcome_PlanWarnings(t *testing.T) {
	m := selectionModel()
	m.state = StatePlanPreview
	m.plan = git.DeploymentPlan{Ticket: "PROJ-1", TargetBranch: "UAT", SandboxAlias: "UAT_SBX"}
	m.branchName = "deploy/PROJ-1-to-UAT"
	m.sandboxWarn = true
	m.depWarnings = []git.DependencyWarning{{File: "a.cls", SelectedSHA: "abc2222", UnselectedSHA: "abc1111"}}

	out := m.Outcome()
	want := []string{
		"la sandbox UAT_SBX no está autenticada",
		"a.cls tiene 1 commit intermedio no seleccionado (abc1111)",
	}
	if !reflect.DeepEqual(out.Warnings, want) {
		t.Errorf("warnings = %q, want %q", out.Warnings, want)
	}
	if out.PromotionBranch != "deploy/PROJ-1-to-UAT" {
		t.Errorf("promotionBranch = %q, want the branch the plan would create", out.PromotionBranch)
	}
}

func TestExitCode_EveryStatus(t *testing.T) {
	want := map[string]int{
		StatusPlanned:            0,
		StatusDelivered:          0,
		StatusError:              1,
		StatusHeld:               2,
		StatusValidationFailed:   3,
		StatusCanceled:           3,
		StatusAborted:            3,
		StatusDeliveredWithoutPR: 4,
		"":                       1,
	}
	for status, code := range want {
		if got := (Outcome{Status: status}).ExitCode(); got != code {
			t.Errorf("ExitCode(%q) = %d, want %d", status, got, code)
		}
	}
}

func TestScreenName_EveryStateHasAStableName(t *testing.T) {
	seen := map[string]State{}
	for s := State(0); s < stateCount; s++ {
		name := screenName(s)
		if name == "" {
			t.Errorf("state %d has no screen name", s)
			continue
		}
		if other, dup := seen[name]; dup {
			t.Errorf("states %d and %d share the screen name %q", other, s, name)
		}
		seen[name] = s
	}
}

// TestOutcome_AllowedActionsPerScreen pins the decisions each screen offers a
// program: exactly these, and nothing on any other screen.
func TestOutcome_AllowedActionsPerScreen(t *testing.T) {
	type variant struct {
		name  string
		setup func(m *Model)
		want  []string
	}
	authed := func(phase pushPhase) func(m *Model) {
		return func(m *Model) { m.pushPhase, m.authState = phase, github.AuthAuthenticated }
	}
	screens := map[State][]variant{
		StateBranchCollision:    {{want: []string{ActionReuse, ActionRecreate, ActionAbort}}},
		StateCherryPickConflict: {{want: []string{ActionContinue, ActionAbort}}},
		StatePickVerification:   {{want: []string{ActionContinue}}},
		StateQueueReview:        {{want: []string{ActionContinue}}},
		StateSucceeded: {
			{want: []string{ActionContinue}},
			{name: "no promotion branch", setup: func(m *Model) { m.plan.PromotionBranch = "" }},
			{name: "branch delete being confirmed", setup: func(m *Model) { m.cleanupPhase = cleanupStrongConfirm }},
		},
		StatePackageReview: {
			{want: []string{ActionContinue}},
			{name: "empty", setup: func(m *Model) { m.summary.Empty = true }, want: []string{ActionOverride}},
			{name: "empty, overridden", setup: func(m *Model) { m.summary.Empty, m.emptyConfirmed = true, true }, want: []string{ActionContinue}},
		},
		StateCodeAnalyzer: {
			{name: "violations block", setup: func(m *Model) { m.analyzerResult.Passed = false }},
			{name: "passed", setup: func(m *Model) { m.analyzerResult.Passed = true }, want: []string{ActionContinue}},
		},
		StateProfileGuard: {
			{want: []string{ActionContinue}},
		},
		StatePushPreparation: {
			{name: "push confirmation", setup: func(m *Model) { m.pushPhase = pushConfirm }, want: []string{ActionContinue}},
			{name: "PR pending", setup: authed(pushReady), want: []string{ActionContinue}},
			{name: "PR being confirmed", setup: authed(pushPRConfirm), want: []string{ActionContinue}},
			// Without gh the run is delivered without a PR: nothing to decide.
			{name: "no gh", setup: func(m *Model) { m.pushPhase, m.authState = pushReady, github.AuthUnauthenticated }},
		},
		// The delta and a validation that did not start are retried by
		// resuming the run; no action names them.
		StateDeltaGeneration: {{name: "failed", setup: func(m *Model) { m.deltaErr = errStub }}},
		StateValidationStart: {{name: "failed", setup: func(m *Model) { m.validateErr = errStub }}},
	}
	for s := State(0); s < stateCount; s++ {
		variants := screens[s]
		if variants == nil {
			variants = []variant{{}}
		}
		for _, v := range variants {
			m := runModel(s)
			if v.setup != nil {
				v.setup(&m)
			}
			out := m.Outcome()
			if !reflect.DeepEqual(out.AllowedActions, v.want) {
				t.Errorf("%s %s: allowedActions = %v, want %v", screenName(s), v.name, out.AllowedActions, v.want)
			}
			if len(v.want) > 0 && out.Status != StatusHeld {
				t.Errorf("%s %s: status = %q, want held", screenName(s), v.name, out.Status)
			}
		}
	}
}

// TestOutcome_RequiresPerScreen: an outcome names a flag only where an action
// it allows is refused without it.
func TestOutcome_RequiresPerScreen(t *testing.T) {
	validated := func(m *Model) { m.pushPhase, m.report.Status = pushConfirm, "Succeeded" }
	for s := State(0); s < stateCount; s++ {
		m := runModel(s)
		var want []string
		switch s {
		case StateBranchCollision:
			want = []string{"--confirm-recreate"}
		case StatePushPreparation:
			validated(&m)
		}
		if out := m.Outcome(); !reflect.DeepEqual(out.Requires, want) {
			t.Errorf("%s: requires = %v, want %v", screenName(s), out.Requires, want)
		}
	}

	for _, tc := range []struct {
		name  string
		setup func(m *Model)
		want  []string
	}{
		{"validated", validated, nil},
		{"partially validated", func(m *Model) { m.pushPhase, m.report.Status = pushConfirm, "SucceededPartial" }, nil},
		{"nothing validated", func(m *Model) { m.pushPhase = pushConfirm }, []string{"--allow-unvalidated"}},
		{"nothing validated, push failed", func(m *Model) { m.pushPhase, m.pushErr = pushConfirm, errStub }, []string{"--allow-unvalidated"}},
		{"pushed", func(m *Model) { m.pushPhase, m.authState = pushReady, github.AuthAuthenticated }, nil},
	} {
		m := runModel(StatePushPreparation)
		tc.setup(&m)
		out := m.Outcome()
		if !reflect.DeepEqual(out.Requires, tc.want) {
			t.Errorf("push preparation, %s: requires = %v, want %v", tc.name, out.Requires, tc.want)
		}
		if tc.want != nil && !reflect.DeepEqual(out.AllowedActions, []string{ActionContinue}) {
			t.Errorf("push preparation, %s: the action is still continue, got %v", tc.name, out.AllowedActions)
		}
	}
}

// TestOutcome_ResumedRunNamesItsBlocker: the pilot of a resumed run waits on
// every screen. Where the screen has a blocker of its own, that is the reason.
func TestOutcome_ResumedRunNamesItsBlocker(t *testing.T) {
	resumed := func(state State, setup func(m *Model)) Model {
		m := runModel(state)
		m.report.Status = "Succeeded"
		m.pilot = pilot{auto: true, paused: true, hold: holdResumed}
		setup(&m)
		return m
	}
	for _, tc := range []struct {
		name  string
		state State
		setup func(m *Model)
		want  string
	}{
		{"nothing blocks", StatePickVerification, func(m *Model) { m.deltaAllowed = true }, holdResumed},
		{"failed push, here", StatePushPreparation, func(m *Model) { m.pushPhase, m.pushErr = pushConfirm, errStub }, holdPushFailed},
		{"failed push, recorded", StatePushPreparation, func(m *Model) { m.pushPhase, m.resume.blocker = pushConfirm, blockerPushFailed }, holdPushFailed},
		{"failed PR, recorded", StatePushPreparation, func(m *Model) {
			m.pushPhase, m.authState, m.resume.blocker = pushReady, github.AuthAuthenticated, blockerPRFailed
		}, holdPRFailed},
		{"recorded push failure, already pushed", StatePushPreparation, func(m *Model) {
			m.pushPhase, m.authState, m.resume.blocker = pushReady, github.AuthAuthenticated, blockerPushFailed
		}, holdResumed},
		{"failed queue query", StateQueueReview, func(m *Model) { m.queueErr = errStub }, holdQueueFailed},
		{"empty package", StatePackageReview, func(m *Model) { m.summary.Empty = true }, holdEmptyPackage},
		{"no validation", StatePushPreparation, func(m *Model) { m.pushPhase, m.report.Status = pushConfirm, "" }, holdNotValidated},
	} {
		if got := resumed(tc.state, tc.setup).Outcome().HoldReason; got != tc.want {
			t.Errorf("%s: hold reason = %q, want %q", tc.name, got, tc.want)
		}
	}
	// A configured stop is the pilot's own reason and stays.
	m := resumed(StatePushPreparation, func(m *Model) { m.pushPhase, m.resume.blocker = pushConfirm, blockerPushFailed })
	m.pilot.hold = holdConfiguredStop
	if got := m.Outcome().HoldReason; got != holdConfiguredStop {
		t.Errorf("configured stop: hold reason = %q", got)
	}
}
