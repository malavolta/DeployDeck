package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
)

// Tests of the defects the second verification of the agent commands found.

const (
	resumedReason     = "run reanudado: confirma para continuar"
	notValidated      = "esta corrida no tiene una validación exitosa"
	manualUATRefusal  = `target "UAT" is manual (automation.mode); promote it from the TUI or set it to auto`
	unvalidatedAction = `resume: action "continue" pushes the branch ` + agentBranch +
		`, which this run did not validate: confirm it with --allow-unvalidated`
)

func (e *agentEnv) set(change func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change()
}

// interruptWhilePolling promotes PROJ-1 to UAT and cuts the command off at
// the first report of its validation, as an interrupt would. It returns the
// run, whose job is left in flight; the job then ends in Succeeded.
func (e *agentEnv) interruptWhilePolling() string {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.reportStatus = "InProgress"
	e.set(func() { e.onReport = cancel })

	stdout, code, err := e.exec(ctx, with(promoteUAT, "--yes", "--json")...)
	if err != nil {
		e.t.Fatalf("with --json the interruption is an outcome, got %v", err)
	}
	out := decodeOutcome(e.t, stdout)
	if out.Status != app.StatusError || code != 1 || out.RunID == "" || !strings.HasPrefix(out.Error, "interrupted: ") {
		e.t.Fatalf("the promotion should be interrupted: %+v (code %d)", out, code)
	}
	if rec := e.record(out.RunID); rec.JobID != agentJob || rec.PRUrl != "" || e.count("git", "push") != 0 {
		e.t.Fatalf("setup: the run should be left with its validation in flight: %+v", rec)
	}
	e.set(func() { e.onReport = nil })
	e.reportStatus = "Succeeded"
	e.assertLockReleased()
	return out.RunID
}

// TestResume_InterruptedValidationWaitsForADecision: a run cut off while its
// validation was running is resumed by its job. Without an action the resume
// only waits for the result; pushing is a decision.
func TestResume_InterruptedValidationWaitsForADecision(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	runID := e.interruptWhilePolling()
	if got, want := e.record(runID).BranchHead, planGit(t, e.dir, "rev-parse", agentBranch); got != want {
		t.Errorf("a launched validation leaves the branch head on the record: %q, want %s", got, want)
	}

	out, code := e.runJSON("resume", "--run", runID)

	if out.Status != app.StatusHeld || code != 2 || out.Screen != "succeeded" || out.HoldReason != resumedReason ||
		!reflect.DeepEqual(out.AllowedActions, []string{app.ActionContinue}) || out.Branch != agentBranch {
		t.Fatalf("resume without --action must stop on the result: %+v (code %d)", out, code)
	}
	if pushes, prs, validations := e.count("git", "push"), e.count("gh", "pr", "create"), e.count("sf", "project", "deploy", "validate"); pushes != 0 || prs != 0 || validations != 1 {
		t.Fatalf("resume without --action: pushes %d, PRs %d, validations %d, want 0, 0 and the one of the run", pushes, prs, validations)
	}
	e.assertLockReleased()
	e.peek(runID, "succeeded")

	out, code = e.runJSON("resume", "--run", runID, "--action", "continue")
	e.assertDelivered(out, code)
}

// TestResume_InterruptedValidationOnAMovedBranchIsRefused: what the job
// validates is the branch as it was when the validation was launched.
func TestResume_InterruptedValidationOnAMovedBranchIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	runID := e.interruptWhilePolling()
	planGit(t, e.dir, "commit", "--allow-empty", "-m", "added by hand")

	refusal := "resume: run " + runID + " no longer matches branch " + agentBranch +
		": the branch changed after this run stopped; start a new promotion"
	e.assertNoEffect(refusal, "resume", "--run", runID)
	e.assertNoEffect(refusal, "resume", "--run", runID, "--action", "continue")
	if n := e.count("git", "push") + e.count("gh", "pr", "create"); n != 0 {
		t.Errorf("a run whose branch moved sends nothing, got %d", n)
	}
}

// runFiles are the names of the files of the run directory of runID.
func (e *agentEnv) runFiles(runID string) []string {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Dir(e.runFile(runID)))
	if err != nil {
		e.t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

// TestResume_WithoutActionStoresNoReport: looking at a run held on its
// result, on its push confirmation or on its PR reads the report of the job
// and keeps no new copy of it.
func TestResume_WithoutActionStoresNoReport(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push, pr")})
	look := func(runID, hold string) {
		t.Helper()
		before := e.runFiles(runID)
		for i := 0; i < 2; i++ {
			if out := e.peek(runID, hold); out.JobID != agentJob {
				t.Errorf("%s: the outcome names the job, got %+v", hold, out)
			}
		}
		if after := e.runFiles(runID); !reflect.DeepEqual(after, before) {
			t.Errorf("resume without --action on %s changed the run directory:\n%v\nwas\n%v", hold, after, before)
		}
	}

	held := e.hold()
	look(held.RunID, "succeeded")
	if out := e.peek(held.RunID, "succeeded"); out.ReportPath == "" || !strings.HasPrefix(filepath.Base(out.ReportPath), "report-") {
		t.Errorf("the outcome still names the stored report, got %q", out.ReportPath)
	} else if _, err := os.Stat(out.ReportPath); err != nil {
		t.Errorf("the report of the outcome does not exist: %v", err)
	}

	// The push confirmation, where a failed push leaves the run.
	e.set(func() { e.pushFails = true })
	out, _ := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	if out.Status != app.StatusHeld || out.Screen != "push_preparation" || e.record(held.RunID).Pushed {
		t.Fatalf("setup: the run should wait on its push confirmation: %+v", out)
	}
	look(held.RunID, "push_preparation")

	// The PR, once pushed.
	e.set(func() { e.pushFails = false })
	out, _ = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	if out.Status != app.StatusHeld || out.Screen != "push_preparation" || !e.record(held.RunID).Pushed {
		t.Fatalf("setup: the run should wait on its PR: %+v", out)
	}
	look(held.RunID, "push_preparation")

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	if out.Status != app.StatusDelivered || code != 0 || out.PRURL != agentPRURL {
		t.Fatalf("the run should end delivered: %+v (code %d)", out, code)
	}
}

// TestResume_RecreateFromTheBranchAHeldRunLeft: a held run leaves the
// repository on its promotion branch. Recreating that branch from there
// leaves it first, for the branch the run started on.
func TestResume_RecreateFromTheBranchAHeldRunLeft(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("verification")})
	first := e.hold()
	if e.head() != agentBranch {
		t.Fatalf("setup: a held run leaves the repository on its branch, on %s", e.head())
	}
	collided := e.hold()
	if collided.Screen != "branch_collision" || collided.RunID == first.RunID || e.head() != agentBranch {
		t.Fatalf("held outcome = %+v (HEAD %s)", collided, e.head())
	}

	out, code := e.runJSON("resume", "--run", collided.RunID, "--action", "recreate", "--confirm-recreate")

	if out.Status != app.StatusHeld || code != 2 || out.Screen != "pick_verification" || out.RunID != collided.RunID || out.Error != "" {
		t.Fatalf("recreate must go on to the verification: %+v (code %d)", out, code)
	}
	if e.head() != agentBranch || planGit(t, e.dir, "status", "--porcelain") != "" {
		t.Errorf("the run waits on its new branch, clean (HEAD %s)", e.head())
	}
	out, code = e.runJSON("resume", "--run", collided.RunID, "--action", "continue")
	e.assertDelivered(out, code)
}

// pickedByHand leaves the promotion branch with the ticket's commits on it
// and no run that put them there.
func (e *agentEnv) pickedByHand() {
	e.t.Helper()
	planGit(e.t, e.dir, "checkout", "-b", agentBranch, "origin/UAT")
	planGit(e.t, e.dir, "cherry-pick", "origin/feature/PROJ-1~1", "origin/feature/PROJ-1")
	planGit(e.t, e.dir, "checkout", "main")
}

// reuseWithNothingNew reuses the existing branch, which already has every
// commit, and returns the outcome held on the push confirmation.
func (e *agentEnv) reuseWithNothingNew() app.Outcome {
	e.t.Helper()
	collided := e.hold()
	if collided.Screen != "branch_collision" {
		e.t.Fatalf("held outcome = %+v", collided)
	}
	out, code := e.runJSON("resume", "--run", collided.RunID, "--action", "reuse")
	if out.Status != app.StatusHeld || code != 2 || out.Screen != "push_preparation" || out.HoldReason != notValidated {
		e.t.Fatalf("a reuse with nothing new waits on the push confirmation: %+v (code %d)", out, code)
	}
	return out
}

// TestResume_HoldReasonSurvivesTheResume: the reason an outcome gives for a
// hold is the blocker of the screen, in the process that hit it and in every
// later one that looks at the run.
func TestResume_HoldReasonSurvivesTheResume(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hold   func(e *agentEnv) app.Outcome
		screen string
		reason string
	}{
		{"failed push", func(e *agentEnv) app.Outcome { e.pushFails = true; return e.hold() }, "push_preparation", "el push falló"},
		{"failed PR creation", func(e *agentEnv) app.Outcome { e.prFails = true; return e.hold() }, "push_preparation", "la creación del PR falló"},
		{"failed queue query", func(e *agentEnv) app.Outcome { e.queueFails = true; return e.hold() }, "queue_review", "no se pudo consultar la cola de deploys"},
		{"empty package", func(e *agentEnv) app.Outcome { e.emptyPackage = true; return e.hold() }, "package_review", "el package está vacío"},
		{"no successful validation", func(e *agentEnv) app.Outcome { e.pickedByHand(); return e.reuseWithNothingNew() }, "push_preparation", notValidated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAgentEnv(t, agentRepo{})
			held := tc.hold(e)
			if held.Screen != tc.screen || held.HoldReason != tc.reason {
				t.Fatalf("held on %s with %q, want %s with %q: %+v", held.Screen, held.HoldReason, tc.screen, tc.reason, held)
			}
			for i := 0; i < 2; i++ {
				again := e.peek(held.RunID, tc.screen)
				if again.HoldReason != tc.reason || !reflect.DeepEqual(again.AllowedActions, held.AllowedActions) {
					t.Errorf("resume without --action: hold reason %q, actions %v\nwant %q, %v", again.HoldReason, again.AllowedActions, tc.reason, held.AllowedActions)
				}
			}
		})
	}

	// A push that failed is tried again by continue, and the reason goes
	// with the failure.
	e := newAgentEnv(t, agentRepo{})
	e.pushFails = true
	held := e.hold()
	e.set(func() { e.pushFails = false })
	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	if out.Status != app.StatusDelivered || code != 0 || out.PRURL != agentPRURL || e.count("gh", "pr", "create") != 1 {
		t.Fatalf("the run should end delivered: %+v (code %d)", out, code)
	}
	if rec := e.record(held.RunID); rec.Blocker != "" || rec.HoldPoint != "" {
		t.Errorf("a delivered run keeps no blocker: %+v", rec)
	}
}

// TestExecute_ArgumentErrorsAreJSONUnderJSON: an argument cobra itself
// refuses is reported under --json like a flag it refuses, as the document
// on standard output with exit status 1. Without --json cobra's error is
// untouched.
func TestExecute_ArgumentErrorsAreJSONUnderJSON(t *testing.T) {
	run := func(args ...string) (stdout, stderr string, err error) {
		var out, errOut bytes.Buffer
		root := newRootCmd(Deps{})
		root.SetOut(&out)
		root.SetErr(&errOut)
		err = execute(context.Background(), root, args)
		return out.String(), errOut.String(), err
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"plan", "extra", "--json"}, "{\n  \"status\": \"error\",\n  \"error\": \"unknown command \\\"extra\\\" for \\\"deploydeck plan\\\"\"\n}\n"},
		{[]string{"resume", "--json", "r1"}, "{\n  \"status\": \"error\",\n  \"error\": \"unknown command \\\"r1\\\" for \\\"deploydeck resume\\\"\"\n}\n"},
		{[]string{"runs", "show", "--json"}, "{\n  \"error\": \"accepts 1 arg(s), received 0\"\n}\n"},
		{[]string{"release", "status", "A", "B", "--json"}, "{\n  \"error\": \"accepts at most 1 arg(s), received 2\"\n}\n"},
	} {
		stdout, stderr, err := run(tc.args...)
		var ee exitError
		if !errors.As(err, &ee) || ee.code != 1 || exitCodeFor(err) != 1 {
			t.Errorf("%v: err = %v, want exit status 1 with nothing left to print", tc.args, err)
		}
		if stdout != tc.want || stderr != "" {
			t.Errorf("%v: stdout = %q, stderr = %q\nwant stdout %q and nothing on stderr", tc.args, stdout, stderr, tc.want)
		}
	}

	for _, tc := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"plan", "extra"}, `unknown command "extra" for "deploydeck plan"`},
		{[]string{"runs", "show"}, "accepts 1 arg(s), received 0"},
		{[]string{"runs", "show", "--json=false"}, "accepts 1 arg(s), received 0"},
		{[]string{"release", "status", "A", "B"}, "accepts at most 1 arg(s), received 2"},
		{[]string{"release", "status", "A", "B", "--", "--json"}, "accepts at most 1 arg(s), received 3"},
	} {
		var wantOut, wantErrOut bytes.Buffer
		plain := newRootCmd(Deps{})
		plain.SetOut(&wantOut)
		plain.SetErr(&wantErrOut)
		plain.SetArgs(tc.args)
		wantErr := plain.ExecuteContext(context.Background())

		stdout, stderr, err := run(tc.args...)
		if err == nil || wantErr == nil || err.Error() != wantErr.Error() || err.Error() != tc.wantErr || exitCodeFor(err) != 1 {
			t.Errorf("%v: err = %v, want cobra's %v (%s)", tc.args, err, wantErr, tc.wantErr)
		}
		if stdout != wantOut.String() || stderr != wantErrOut.String() {
			t.Errorf("%v: output changed:\nstdout %q, was %q\nstderr %q, was %q", tc.args, stdout, wantOut.String(), stderr, wantErrOut.String())
		}
	}
}

// TestResume_StandaloneRunIsRefused: a delta or a validation run outside a
// promotion has nothing to resume, whatever its job is doing.
func TestResume_StandaloneRunIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	delta, code := e.runJSON("delta", "--base", "UAT")
	if delta.Status != app.StatusDelivered || code != 0 || delta.RunID == "" {
		t.Fatalf("setup: delta = %+v (code %d)", delta, code)
	}
	manifest := writeManifest(t, e.dir)
	validation, code := e.runJSON("validate", "--manifest", manifest, "--target", "UAT")
	if validation.Status != app.StatusDelivered || code != 0 || validation.RunID == "" {
		t.Fatalf("setup: validate = %+v (code %d)", validation, code)
	}
	reports := e.count("sf", "project", "deploy", "report")

	refuse := func(runID, mode string) {
		t.Helper()
		refusal := "resume: run " + runID + " is a standalone " + mode + " run; it cannot be resumed"
		e.assertNoEffect(refusal, "resume", "--run", runID)
		e.assertNoEffect(refusal, "resume", "--run", runID, "--action", "continue")
		out, code := e.runJSON("resume", "--run", runID)
		if want := (app.Outcome{Status: app.StatusError, RunID: runID, Error: strings.TrimPrefix(refusal, "resume: ")}); !reflect.DeepEqual(out, want) || code != 1 {
			t.Errorf("outcome = %+v (code %d)\nwant %+v", out, code, want)
		}
	}
	refuse(delta.RunID, "delta")
	refuse(validation.RunID, "validate")

	// A validation whose job has not finished is not re-attached either.
	e.editRecord(validation.RunID, func(raw string) string {
		return strings.Replace(raw, `"status": "Succeeded"`, `"status": "InProgress"`, 1)
	})
	refuse(validation.RunID, "validate")
	if n := e.count("sf", "project", "deploy", "report") - reports; n != 0 {
		t.Errorf("a refused resume reads no report, got %d", n)
	}
}

// TestResume_ReuseWithNothingNewExtendsTheEarlierRun: the branch a reuse
// finds complete was built by an earlier run. That run goes on; the record of
// the collision does not stay behind as a second run of the same branch, so
// the branch is delivered once.
func TestResume_ReuseWithNothingNewExtendsTheEarlierRun(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push")})
	first := e.hold()
	if first.Screen != "succeeded" {
		t.Fatalf("held outcome = %+v", first)
	}

	out := e.reuseWithNothingNew()

	if out.RunID != first.RunID {
		t.Errorf("the reuse continues the run of the branch, %s, got %s", first.RunID, out.RunID)
	}
	if recs := e.records(); len(recs) != 1 || recs[0].RunID != first.RunID || recs[0].HoldPoint != "push_preparation" || !recs[0].Reused || recs[0].OriginalBranch != "main" {
		t.Fatalf("the earlier run must be the only record, held on the push confirmation: %+v", recs)
	}
	e.peek(first.RunID, "push_preparation")

	out, code := e.runJSON("resume", "--run", first.RunID, "--action", "continue", "--allow-unvalidated")
	e.assertDelivered(out, code)
	e.assertNoEffect("resume: run "+first.RunID+" is not held: there is nothing to resume", "resume", "--run", first.RunID, "--action", "continue")
	if pushes, prs := e.count("git", "push"), e.count("gh", "pr", "create"); pushes != 1 || prs != 1 {
		t.Errorf("the branch is delivered once: pushes %d, PRs %d", pushes, prs)
	}
}

// TestResume_UnvalidatedPushNeedsItsFlag: a run that reused a complete branch
// validated nothing. Pushing it is allowed only with --allow-unvalidated, and
// the outcome says so, as it says that recreate needs --confirm-recreate.
func TestResume_UnvalidatedPushNeedsItsFlag(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	e.pickedByHand()

	collided := e.hold()
	if !reflect.DeepEqual(collided.Requires, []string{"--confirm-recreate"}) {
		t.Errorf("a collision requires %v, want --confirm-recreate", collided.Requires)
	}
	if again := e.peek(collided.RunID, "branch_collision"); !reflect.DeepEqual(again.Requires, []string{"--confirm-recreate"}) {
		t.Errorf("a resumed collision requires %v, want --confirm-recreate", again.Requires)
	}
	held, code := e.runJSON("resume", "--run", collided.RunID, "--action", "reuse")
	if held.Status != app.StatusHeld || code != 2 || held.Screen != "push_preparation" || held.HoldReason != notValidated ||
		!reflect.DeepEqual(held.AllowedActions, []string{app.ActionContinue}) ||
		!reflect.DeepEqual(held.Requires, []string{"--allow-unvalidated"}) {
		t.Fatalf("held outcome = %+v (code %d)", held, code)
	}
	if again := e.peek(held.RunID, "push_preparation"); !reflect.DeepEqual(again.Requires, []string{"--allow-unvalidated"}) {
		t.Errorf("the resumed push confirmation requires %v, want --allow-unvalidated", again.Requires)
	}
	stdout, _, _ := e.run("resume", "--run", held.RunID)
	if !strings.Contains(stdout, "Actions: continue\nRequires: --allow-unvalidated\n") {
		t.Errorf("the human form names the flag:\n%s", stdout)
	}

	e.assertNoEffect(unvalidatedAction, "resume", "--run", held.RunID, "--action", "continue")
	// The other confirmation is not this one.
	e.assertNoEffect(unvalidatedAction, "resume", "--run", held.RunID, "--action", "continue", "--confirm-recreate")
	if n := e.outward(); n != 0 {
		t.Fatalf("nothing is sent without the flag, got %d", n)
	}

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue", "--allow-unvalidated")
	e.assertDelivered(out, code)
	if out.Requires != nil || e.count("sf", "project", "deploy", "validate") != 0 {
		t.Errorf("delivered without a validation and with nothing left to confirm: %+v", out)
	}
}

// TestResume_RequiresIsAbsentWhereNoFlagIsNeeded: a validated run needs no
// flag on any screen it stops on, and the flag changes nothing there.
func TestResume_RequiresIsAbsentWhereNoFlagIsNeeded(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("verification, package, queue, push, pr")})
	out := e.hold()
	for step := 0; step < 10 && out.Status == app.StatusHeld; step++ {
		if again := e.peek(out.RunID, out.Screen); out.Requires != nil || again.Requires != nil {
			t.Errorf("on %s nothing is required, got %v and %v", out.Screen, out.Requires, again.Requires)
		}
		out, _ = e.runJSON("resume", "--run", out.RunID, "--action", "continue", "--allow-unvalidated")
	}
	e.assertDelivered(out, out.ExitCode())
	if out.Requires != nil || e.count("sf", "project", "deploy", "validate") != 1 {
		t.Errorf("a validated run is delivered as without the flag: %+v", out)
	}
}

// TestResume_ManualTargetTakesNoAction: a target made manual after the run
// stopped is confirmed step by step, by a person. The run can still be
// looked at.
func TestResume_ManualTargetTakesNoAction(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push")})
	held := e.hold()
	e.manual = true

	e.assertNoEffect("resume: "+manualUATRefusal, "resume", "--run", held.RunID, "--action", "continue")
	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	if want := (app.Outcome{Status: app.StatusError, RunID: held.RunID, Error: manualUATRefusal}); !reflect.DeepEqual(out, want) || code != 1 {
		t.Errorf("outcome = %+v (code %d)\nwant %+v", out, code, want)
	}

	again := e.peek(held.RunID, "succeeded")
	if !reflect.DeepEqual(again.AllowedActions, []string{app.ActionContinue}) || again.RunID != held.RunID {
		t.Errorf("resume without --action still prints the run: %+v", again)
	}

	// A run that is not held is told so, manual target or not.
	e.manual = false
	out, code = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	e.assertDelivered(out, code)
	e.manual = true
	e.assertNoEffect("resume: run "+held.RunID+" is not held: there is nothing to resume", "resume", "--run", held.RunID, "--action", "continue")
}
