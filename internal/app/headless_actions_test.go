package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/runs"
)

// act applies action as a command does: on success everything it starts runs
// until the model rests; on a refusal the model comes back as it was.
func (e *holdEnv) act(m Model, action string, confirmRecreate bool) (Model, error) {
	e.t.Helper()
	next, cmd, err := m.ApplyAction(action, confirmRecreate)
	if err != nil {
		return next, err
	}
	return settleCmds(e.t, next, cmd), nil
}

// conflicting makes origin/UAT carry its own a.cls, so picking "PROJ-1 add A"
// stops on a conflict.
func (e *holdEnv) conflicting() {
	e.t.Helper()
	gitRun(e.t, e.dir, "checkout", "-b", "uat-work", "origin/UAT")
	writeFile(e.t, e.dir, "a.cls", "content of UAT\n")
	gitRun(e.t, e.dir, "add", ".")
	gitRun(e.t, e.dir, "commit", "-m", "UAT has its own A")
	gitRun(e.t, e.dir, "push", "origin", "uat-work:UAT")
	gitRun(e.t, e.dir, "checkout", "main")
	gitRun(e.t, e.dir, "branch", "-D", "uat-work")
	gitRun(e.t, e.dir, "fetch", "origin")
}

// resolve settles the conflict in the working tree, as an agent would, and
// lets the model see it, as the screen's re-poll does.
func (e *holdEnv) resolve(m Model) Model {
	e.t.Helper()
	writeFile(e.t, e.dir, "a.cls", "content A\n")
	gitRun(e.t, e.dir, "add", "a.cls")
	return settleCmds(e.t, m, m.repoStateCmd())
}

func (e *holdEnv) pickInProgress() bool {
	_, err := os.Stat(filepath.Join(e.dir, ".git", "CHERRY_PICK_HEAD"))
	return err == nil
}

// assertRefused checks that action is an error naming want and that the
// model, the run record and the repository are as they were.
func (e *holdEnv) assertRefused(m Model, action string, confirmRecreate bool, want ...string) {
	e.t.Helper()
	before := m.Outcome()
	head := gitOut(e.t, e.dir, "rev-parse", "HEAD")
	branches := gitOut(e.t, e.dir, "for-each-ref", "refs/heads", "refs/remotes")
	var record string
	if before.RunID != "" {
		record = e.runJSON(before.RunID)
	}
	gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)

	got, err := e.act(m, action, confirmRecreate)
	if err == nil {
		e.t.Fatalf("%s on %s must be refused", action, before.Screen)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			e.t.Errorf("error %q should name %q", err, w)
		}
	}
	if after := got.Outcome(); !reflect.DeepEqual(after, before) {
		e.t.Errorf("a refused action changed the model:\n%+v\nwas\n%+v", after, before)
	}
	if before.RunID != "" && e.runJSON(before.RunID) != record {
		e.t.Errorf("a refused action changed the run record")
	}
	if gitOut(e.t, e.dir, "rev-parse", "HEAD") != head || gitOut(e.t, e.dir, "for-each-ref", "refs/heads", "refs/remotes") != branches {
		e.t.Errorf("a refused action changed the repository")
	}
	if n := e.outward(gitMark, sfMark, ghMark); n != 0 {
		e.t.Errorf("a refused action reached outside %d time(s)", n)
	}
	if n := len(e.git.calls) - gitMark; n != 0 {
		e.t.Errorf("a refused action ran git %d time(s): %v", n, e.git.calls[gitMark:])
	}
}

func (e *holdEnv) assertDelivered(m Model) {
	e.t.Helper()
	if o := m.Outcome(); o.Status != StatusDelivered || o.PRURL != holdPRURL {
		e.t.Fatalf("the action should carry the run to its PR: %+v\n%s", o, m.View())
	}
	if n := e.gh.since(0, "pr", "create"); n != 1 {
		e.t.Fatalf("the run creates exactly one PR, got %d", n)
	}
}

// TestApplyAction_EveryScreen drives a run to each screen where it stops and
// applies each decision the screen accepts: the decision takes the path its
// key takes, and any other one is refused with no effect.
func TestApplyAction_EveryScreen(t *testing.T) {
	collide := func(e *holdEnv) { gitRun(e.t, e.dir, "branch", holdBranch, "origin/UAT") }
	for _, tc := range []struct {
		name   string
		stops  []string
		setup  func(e *holdEnv)
		screen string
		// allowed is what the screen offers, in order.
		allowed []string
		// refused are decisions of other screens.
		refused []string
		// before runs right before the decision.
		before func(e *holdEnv, m Model) Model
		action string
		// check asserts where the decision led; nil means delivered.
		check func(e *holdEnv, m Model)
	}{
		{
			name:    "branch collision: reuse",
			setup:   collide,
			screen:  "branch_collision",
			allowed: []string{ActionReuse, ActionRecreate, ActionAbort},
			refused: []string{ActionContinue, ActionOverride},
			action:  ActionReuse,
		},
		{
			name:    "branch collision: recreate",
			setup:   collide,
			screen:  "branch_collision",
			allowed: []string{ActionReuse, ActionRecreate, ActionAbort},
			action:  ActionRecreate,
		},
		{
			name:    "branch collision: abort",
			setup:   collide,
			screen:  "branch_collision",
			allowed: []string{ActionReuse, ActionRecreate, ActionAbort},
			action:  ActionAbort,
			check: func(e *holdEnv, m Model) {
				// The collision's own cancel: back on the plan, no run, and
				// the branch it collided with untouched.
				if recs, _ := e.store.List(); m.State() != StatePlanPreview || len(recs) != 0 || m.Outcome().RunID != "" {
					t.Fatalf("abort cancels the collision: state %v records %+v", m.State(), recs)
				}
				if got, want := gitOut(t, e.dir, "rev-parse", holdBranch), gitOut(t, e.dir, "rev-parse", "origin/UAT"); got != want {
					t.Fatalf("the existing branch moved: %s, want %s", got, want)
				}
				if n := e.outward(0, 0, 0); n != 0 {
					t.Fatalf("a cancelled collision reaches nothing outside, got %d", n)
				}
			},
		},
		{
			name:    "conflict: continue",
			setup:   (*holdEnv).conflicting,
			screen:  "cherry_pick_conflict",
			allowed: []string{ActionContinue, ActionAbort},
			refused: []string{ActionReuse, ActionRecreate, ActionOverride},
			before: func(e *holdEnv, m Model) Model {
				// Unresolved: the rule of the continue key refuses it.
				e.assertRefused(m, ActionContinue, false, "resuelve todos los conflictos")
				// Staged with its markers: still refused.
				gitRun(e.t, e.dir, "add", "a.cls")
				m = settleCmds(e.t, m, m.repoStateCmd())
				e.assertRefused(m, ActionContinue, false, "resuelve todos los conflictos")
				if !e.pickInProgress() {
					e.t.Fatal("a refused continue must leave the cherry-pick as it was")
				}
				return e.resolve(m)
			},
			action: ActionContinue,
		},
		{
			name:    "conflict: abort",
			setup:   (*holdEnv).conflicting,
			screen:  "cherry_pick_conflict",
			allowed: []string{ActionContinue, ActionAbort},
			action:  ActionAbort,
			check: func(e *holdEnv, m Model) {
				rec := e.record()
				if m.State() != StateAborted || m.Outcome().Status != StatusAborted || rec.Phase != "aborted" || rec.HoldPoint != "" {
					t.Fatalf("abort runs the screen's abort: state %v record %+v", m.State(), rec)
				}
				if e.pickInProgress() || gitOut(t, e.dir, "status", "--porcelain") != "" {
					t.Fatal("the cherry-pick must be aborted and the tree clean")
				}
				if n := e.outward(0, 0, 0); n != 0 {
					t.Fatalf("an aborted run reaches nothing outside, got %d", n)
				}
			},
		},
		{
			name:    "pick verification: continue",
			stops:   []string{config.CheckpointVerification},
			screen:  "pick_verification",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort, ActionReuse, ActionRecreate, ActionOverride},
			action:  ActionContinue,
		},
		{
			name:    "package review: continue",
			stops:   []string{config.CheckpointPackage},
			screen:  "package_review",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort, ActionOverride, ActionReuse, ActionRecreate},
			action:  ActionContinue,
		},
		{
			name:    "empty package: override",
			setup:   func(e *holdEnv) { e.emptyPackage = true },
			screen:  "package_review",
			allowed: []string{ActionOverride},
			refused: []string{ActionContinue, ActionAbort},
			action:  ActionOverride,
			check: func(e *holdEnv, m Model) {
				e.assertDelivered(m)
				if !e.record().EmptyOverride {
					t.Fatal("the override must be the screen's own: recorded on the run")
				}
			},
		},
		{
			name:    "queue review: continue",
			stops:   []string{config.CheckpointQueue},
			screen:  "queue_review",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort, ActionOverride},
			action:  ActionContinue,
		},
		{
			name:    "validation succeeded: continue",
			stops:   []string{config.CheckpointPush},
			screen:  "succeeded",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort, ActionOverride, ActionRecreate},
			action:  ActionContinue,
		},
		{
			name:    "push confirmation: continue",
			setup:   func(e *holdEnv) { e.pushFails = true },
			screen:  "push_preparation",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort},
			before: func(e *holdEnv, m Model) Model {
				if m.Outcome().HoldReason != holdPushFailed {
					e.t.Fatalf("held by %q, want the failed push", m.Outcome().HoldReason)
				}
				e.pushFails = false
				return m
			},
			action: ActionContinue,
		},
		{
			name:    "PR: continue",
			stops:   []string{config.CheckpointPR},
			screen:  "push_preparation",
			allowed: []string{ActionContinue},
			refused: []string{ActionAbort, ActionReuse},
			action:  ActionContinue,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHoldEnv(t, holdConfig(tc.stops...))
			if tc.setup != nil {
				tc.setup(e)
			}
			m := e.start()

			out := m.Outcome()
			if out.Screen != tc.screen || out.Status != StatusHeld {
				t.Fatalf("the run stopped on %q (%s), want %q held\n%s", out.Screen, out.Status, tc.screen, m.View())
			}
			if !reflect.DeepEqual(out.AllowedActions, tc.allowed) {
				t.Fatalf("allowedActions = %v, want %v", out.AllowedActions, tc.allowed)
			}
			for _, action := range append(tc.refused, "deploy", "") {
				e.assertRefused(m, action, true, strings.Join(tc.allowed, ", "))
			}
			if tc.before != nil {
				m = tc.before(e, m)
			}
			if tc.action == ActionRecreate {
				e.assertRefused(m, ActionRecreate, false, "--confirm-recreate")
			}

			m, err := e.act(m, tc.action, tc.action == ActionRecreate)
			if err != nil {
				t.Fatalf("%s: %v", tc.action, err)
			}
			if tc.check != nil {
				tc.check(e, m)
				return
			}
			e.assertDelivered(m)
		})
	}
}

// TestApplyAction_ManualRunGoesStepByStep: without the pilot each decision is
// one key of the TUI, up to the PR.
func TestApplyAction_ManualRunGoesStepByStep(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	m := e.start()
	var screens []string
	for step := 0; step < 10 && m.Outcome().Status == StatusHeld; step++ {
		screens = append(screens, m.Outcome().Screen)
		var err error
		if m, err = e.act(m, ActionContinue, false); err != nil {
			t.Fatalf("continue on %s: %v", screens[len(screens)-1], err)
		}
	}
	want := []string{"pick_verification", "package_review", "queue_review", "succeeded", "push_preparation", "push_preparation"}
	if !reflect.DeepEqual(screens, want) {
		t.Errorf("screens = %v, want %v", screens, want)
	}
	e.assertDelivered(m)
	if n := e.git.since(0, "push"); n != 1 {
		t.Errorf("pushes = %d, want 1", n)
	}
}

// TestApplyAction_NothingToDecide: a run that ended, or one that still works,
// accepts no decision.
func TestApplyAction_NothingToDecide(t *testing.T) {
	for _, state := range []State{StateFailed, StateCanceled, StateAborted, StateError, StatePlanPreview, StateDeltaGeneration} {
		m := runModel(state)
		m.deltaErr = errStub
		for _, action := range []string{ActionContinue, ActionAbort, ActionReuse, ActionRecreate, ActionOverride} {
			next, cmd, err := m.ApplyAction(action, true)
			if err == nil || cmd != nil || !strings.Contains(err.Error(), "accepts no action") || !strings.Contains(err.Error(), screenName(state)) {
				t.Errorf("%s on %s: err = %v", action, screenName(state), err)
			}
			if !reflect.DeepEqual(next.Outcome(), m.Outcome()) {
				t.Errorf("%s on %s changed the model", action, screenName(state))
			}
		}
	}

	busy := runModel(StateValidationPolling)
	if _, cmd, err := busy.ApplyAction(ActionContinue, false); err == nil || cmd != nil {
		t.Errorf("a run that still works takes no decision: err = %v", err)
	}
}

// TestApplyAction_NeverReachesDeployOrTypedConfirmations: whatever is asked on
// whatever screen, a decision cannot open the quick deploy or start one of
// the typed confirmations (CANCELAR, BORRAR, DESPLEGAR), nor type into one
// that is open.
func TestApplyAction_NeverReachesDeployOrTypedConfirmations(t *testing.T) {
	forbidden := map[State]bool{
		StateQuickDeploy:       true,
		StateDeployGateBlocked: true,
		StateCancelConfirm:     true,
		StateBranchCleanup:     true,
	}
	actions := []string{
		ActionContinue, ActionAbort, ActionReuse, ActionRecreate, ActionOverride,
		"deploy", "quick", "x", "cancel", "delete", "d", "CANCELAR", "BORRAR", "DESPLEGAR", "",
	}
	for s := State(0); s < stateCount; s++ {
		variants := []Model{runModel(s)}
		// The typed confirmations, open.
		strong := runModel(s)
		strong.cleanupPhase = cleanupStrongConfirm
		ready := runModel(s)
		ready.pushPhase = pushReady
		ready.report.Status = "Succeeded"
		variants = append(variants, strong, ready)

		for _, m := range variants {
			for _, action := range actions {
				next, _, err := m.ApplyAction(action, true)
				deleting := m.cleanupPhase != cleanupIdle && (s == StateSucceeded || s == StateAborted)
				if forbidden[s] || deleting {
					if err == nil {
						t.Errorf("%s on %s (cleanup %v) must be refused", action, screenName(s), m.cleanupPhase)
					}
				}
				if forbidden[next.state] && !forbidden[s] {
					t.Errorf("%s on %s opened %s", action, screenName(s), screenName(next.state))
				}
				if next.cleanupPhase != m.cleanupPhase || next.cancelInput != "" || next.deleteConfirm != "" || next.quickConfirm != "" {
					t.Errorf("%s on %s touched a typed confirmation: cleanup %v cancel %q delete %q quick %q",
						action, screenName(s), next.cleanupPhase, next.cancelInput, next.deleteConfirm, next.quickConfirm)
				}
				if next.pendingDeleteCurrent {
					t.Errorf("%s on %s marked the branch for deletion", action, screenName(s))
				}
			}
		}
	}
}

func TestConfirmPlan(t *testing.T) {
	e := newHoldEnv(t, holdConfig(config.CheckpointVerification))
	m, err := planFrom(t, e.deps(), Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err != nil {
		t.Fatal(err)
	}
	next, cmd, err := m.ConfirmPlan()
	if err != nil || cmd == nil {
		t.Fatalf("ConfirmPlan: err %v cmd %v", err, cmd != nil)
	}
	m = settleCmds(t, next, cmd)
	// The plan's own confirm key: it arms the pilot, which stops where told.
	if o := m.Outcome(); o.Screen != "pick_verification" || o.HoldReason != holdConfiguredStop {
		t.Fatalf("outcome = %+v", o)
	}

	// Anywhere else there is no plan to confirm.
	if _, cmd, err := m.ConfirmPlan(); err == nil || cmd != nil {
		t.Errorf("ConfirmPlan off the plan preview: err = %v", err)
	}
}

func TestPassPrereqs(t *testing.T) {
	check := func(name string, status prereq.Status) prereq.PrereqCheck {
		return prereq.PrereqCheck{Name: name, Status: status, Detail: name + " detail"}
	}
	onChecks := func(checks ...prereq.PrereqCheck) Model {
		m := New(Deps{Dir: "/repo", Config: testConfig()})
		m.checks = checks
		return m
	}

	t.Run("no blocker", func(t *testing.T) {
		next, _, dirty, err := onChecks().PassPrereqs()
		if err != nil || dirty != nil || next.State() != StateMainMenu {
			t.Fatalf("state %v dirty %v err %v", next.State(), dirty, err)
		}
	})
	t.Run("a dirty working tree is let through and reported", func(t *testing.T) {
		m := onChecks(check("git version", prereq.StatusOK), check("working tree", prereq.StatusBlocking))
		next, _, dirty, err := m.PassPrereqs()
		if err != nil || next.State() != StateMainMenu {
			t.Fatalf("state %v err %v", next.State(), err)
		}
		if dirty == nil || dirty.Error() != "blocking prerequisites: working tree: working tree detail" {
			t.Fatalf("dirty = %v", dirty)
		}
	})
	t.Run("any other blocker is an error", func(t *testing.T) {
		m := onChecks(check("working tree", prereq.StatusBlocking), check("instance lock", prereq.StatusBlocking))
		next, cmd, dirty, err := m.PassPrereqs()
		want := "blocking prerequisites: working tree: working tree detail; instance lock: instance lock detail"
		if err == nil || err.Error() != want || dirty != nil || cmd != nil || next.State() != StatePrereqCheck {
			t.Fatalf("state %v dirty %v err %v", next.State(), dirty, err)
		}
	})
	t.Run("a failed check is an error", func(t *testing.T) {
		m := onChecks()
		m.state, m.err = StateError, errStub
		if _, _, _, err := m.PassPrereqs(); err != errStub {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("past the prerequisites there is nothing to pass", func(t *testing.T) {
		m := onChecks()
		m.state = StateMainMenu
		next, cmd, dirty, err := m.PassPrereqs()
		if err != nil || dirty != nil || cmd != nil || next.State() != StateMainMenu {
			t.Fatalf("state %v dirty %v err %v", next.State(), dirty, err)
		}
	})

	// A plan keeps the strict rule: it never starts over a dirty tree.
	m := onChecks(check("working tree", prereq.StatusBlocking))
	if _, _, _, err := m.ApplySelection(Selection{Ticket: "PROJ-1", Target: "UAT"}); err == nil ||
		err.Error() != "blocking prerequisites: working tree: working tree detail" {
		t.Fatalf("ApplySelection over a dirty tree: %v", err)
	}
}

func TestRunInFlight(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.repoState = git.RepoState{InProgress: true, CurrentSHA: "abc123"}
	m.runs = []runs.Record{
		{RunID: "held", Ticket: "PROJ-1", Target: "UAT", Phase: "done", HoldPoint: "package_review"},
		{RunID: "failed", Ticket: "PROJ-1", Target: "UAT", JobID: "J1", Status: "Failed", HoldPoint: "failed"},
		{RunID: "other-target", Ticket: "PROJ-1", Target: "INT", JobID: "J2", Status: "InProgress"},
		{RunID: "picking", Ticket: "PROJ-2", Target: "UAT", Phase: "git-conflict", Commits: []string{"abc123"}},
		{RunID: "validating", Ticket: "PROJ-3", Target: "UAT", JobID: "J3", Status: "InProgress"},
	}
	if !m.PickInProgress() {
		t.Error("a cherry-pick is in progress")
	}
	for _, tc := range []struct {
		ticket, target, want string
	}{
		{"PROJ-2", "UAT", "picking"},
		{"PROJ-3", "UAT", "validating"},
		// Held on a screen, or ended: a new promotion meets its branch, not a run in flight.
		{"PROJ-1", "UAT", ""},
		{"PROJ-1", "INT", "other-target"},
		{"PROJ-2", "INT", ""},
		{"PROJ-9", "UAT", ""},
	} {
		got, ok := m.RunInFlight(tc.ticket, tc.target)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("RunInFlight(%s, %s) = %q %v, want %q", tc.ticket, tc.target, got, ok, tc.want)
		}
	}

	// Without the cherry-pick its run is no longer in flight.
	m.repoState = git.RepoState{Clean: true}
	if id, ok := m.RunInFlight("PROJ-2", "UAT"); ok || m.PickInProgress() {
		t.Errorf("RunInFlight = %q %v after the pick ended", id, ok)
	}
}

func headBranch(t *testing.T, dir string) string {
	t.Helper()
	return gitOut(t, dir, "rev-parse", "--abbrev-ref", "HEAD")
}

// TestLeaveRun: a run that ended gives the repository back on the branch it
// started from; a run that waits keeps its promotion branch checked out.
func TestLeaveRun(t *testing.T) {
	ctx := context.Background()

	t.Run("delivered", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig())
		m := e.start()
		e.assertDelivered(m)
		if got := m.LeaveRun(ctx); got != "main" || headBranch(t, e.dir) != "main" {
			t.Fatalf("left on %q (HEAD %s), want main", got, headBranch(t, e.dir))
		}
	})
	t.Run("held", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig(config.CheckpointPackage))
		m := e.start()
		if got := m.LeaveRun(ctx); got != holdBranch || headBranch(t, e.dir) != holdBranch {
			t.Fatalf("left on %q (HEAD %s), want the promotion branch", got, headBranch(t, e.dir))
		}
	})
	t.Run("validation failed", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig())
		e.reportStatus = "Failed"
		m := e.start()
		if got := m.LeaveRun(ctx); m.Outcome().Status != StatusValidationFailed || got != "main" || headBranch(t, e.dir) != "main" {
			t.Fatalf("status %s, left on %q", m.Outcome().Status, got)
		}
	})
	t.Run("held on a conflict", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig())
		e.conflicting()
		m := e.start()
		if got := m.LeaveRun(ctx); got != holdBranch || !e.pickInProgress() {
			t.Fatalf("left on %q, pick in progress %v", got, e.pickInProgress())
		}
	})
	t.Run("aborted", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig())
		e.conflicting()
		m, err := e.act(e.start(), ActionAbort, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.LeaveRun(ctx); got != "main" || headBranch(t, e.dir) != "main" {
			t.Fatalf("left on %q (HEAD %s), want main", got, headBranch(t, e.dir))
		}
	})
	t.Run("resumed by a process that started on the promotion branch", func(t *testing.T) {
		// The record, not this process, knows where the run began.
		e := newHoldEnv(t, holdConfig())
		e.conflicting()
		e.start()
		rec := e.record()

		m := New(e.deps())
		m = settleCmds(t, m, m.Init())
		next, cmd := m.Update(prereqDoneMsg{})
		m = settleCmds(t, next.(Model), cmd)
		m, cmd, err := m.ResumeRun(rec.RunID)
		if err != nil {
			t.Fatalf("ResumeRun: %v", err)
		}
		m = settleCmds(t, m, cmd)
		if m.State() != StateCherryPickConflict {
			t.Fatalf("resumed on %v, want the conflict", m.State())
		}
		e.assertRefused(m, ActionContinue, false, "resuelve todos los conflictos")
		if m, err = e.act(e.resolve(m), ActionContinue, false); err != nil {
			t.Fatal(err)
		}
		e.assertDelivered(m)
		if got := m.LeaveRun(ctx); got != "main" || headBranch(t, e.dir) != "main" {
			t.Fatalf("left on %q (HEAD %s), want main", got, headBranch(t, e.dir))
		}
	})
	t.Run("without git there is no branch to report", func(t *testing.T) {
		if got := runModel(StateAborted).LeaveRun(ctx); got != "" {
			t.Fatalf("left on %q", got)
		}
	})
}

// TestApplyAction_UnvalidatedPushNeedsConsent: continue on the push
// confirmation of a run with no successful validation is refused, with no
// effect, unless the caller confirmed pushing it unvalidated.
func TestApplyAction_UnvalidatedPushNeedsConsent(t *testing.T) {
	e := newHoldEnv(t, holdConfig())
	// The branch already holds the ticket's commits; no run put them there.
	gitRun(t, e.dir, "checkout", "-b", holdBranch, "origin/UAT")
	gitRun(t, e.dir, "cherry-pick", "origin/feature/PROJ-1~1", "origin/feature/PROJ-1")
	gitRun(t, e.dir, "checkout", "main")
	m := e.start()
	if m.State() != StateBranchCollision {
		t.Fatalf("want the collision, got %v", m.State())
	}
	m, err := e.act(m, ActionReuse, false)
	if err != nil || !m.unvalidatedPush() {
		t.Fatalf("a reuse with nothing new waits on an unvalidated push (err %v): %+v", err, m.Outcome())
	}

	e.assertRefused(m, ActionContinue, false, `action "continue" pushes the branch `+holdBranch, "--allow-unvalidated")
	// Confirming a recreate is not confirming this.
	e.assertRefused(m, ActionContinue, true, "--allow-unvalidated")

	next, cmd, err := m.ApplyActionWith(ActionContinue, Consent{Unvalidated: true})
	if err != nil {
		t.Fatalf("continue with the consent: %v", err)
	}
	m = settleCmds(t, next, cmd)
	if o := m.Outcome(); o.Status != StatusDelivered || e.git.since(0, "push") != 1 || e.sf.since(0, "project", "deploy", "validate") != 0 {
		t.Fatalf("with the consent the branch is pushed, unvalidated: %+v", o)
	}
}
