package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/runs"
)

// record is the run runID as the store holds it.
func (e *agentEnv) record(runID string) runs.Record {
	e.t.Helper()
	rec, err := runs.NewWriter(e.dir).Load(runID)
	if err != nil {
		e.t.Fatalf("loading run %s: %v", runID, err)
	}
	return rec
}

func (e *agentEnv) records() []runs.Record {
	e.t.Helper()
	recs, err := runs.NewWriter(e.dir).List()
	if err != nil {
		e.t.Fatalf("listing runs: %v", err)
	}
	return recs
}

// hold promotes PROJ-1 to UAT and returns the outcome it is held with.
func (e *agentEnv) hold(extra ...string) app.Outcome {
	e.t.Helper()
	out, code := e.runJSON(with(promoteUAT, append([]string{"--yes"}, extra...)...)...)
	if out.Status != app.StatusHeld || code != 2 || out.RunID == "" {
		e.t.Fatalf("the promotion should be held with exit code 2: %+v (code %d)", out, code)
	}
	e.assertLockReleased()
	return out
}

func (e *agentEnv) assertDelivered(out app.Outcome, code int) {
	e.t.Helper()
	if out.Status != app.StatusDelivered || code != 0 || out.PRURL != agentPRURL || out.Branch != "main" {
		e.t.Fatalf("the run should end delivered: %+v (code %d)", out, code)
	}
	if e.head() != "main" {
		e.t.Errorf("HEAD = %s, want main", e.head())
	}
	if pushes, prs := e.count("git", "push"), e.count("gh", "pr", "create"); pushes != 1 || prs != 1 {
		e.t.Errorf("pushes %d, PRs %d, want one of each", pushes, prs)
	}
	if rec := e.record(out.RunID); rec.PRUrl != agentPRURL || rec.HoldPoint != "" {
		e.t.Errorf("a delivered run is no longer held: %+v", rec)
	}
	e.assertLockReleased()
}

// TestResume_Conflict is the hold-and-resume loop of a conflict: the command
// exits with the files, the agent resolves them in the repository and
// resumes.
func TestResume_Conflict(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})

	held := e.hold()
	if held.Screen != "cherry_pick_conflict" || held.HoldReason != "el cherry-pick tiene conflictos" ||
		!reflect.DeepEqual(held.ConflictedFiles, []string{"a.cls"}) ||
		!reflect.DeepEqual(held.AllowedActions, []string{app.ActionContinue, app.ActionAbort}) ||
		held.Branch != agentBranch {
		t.Fatalf("held outcome = %+v", held)
	}
	if e.head() != agentBranch || !e.pickInProgress() {
		t.Fatalf("the repository must stay on the promotion branch mid cherry-pick (HEAD %s)", e.head())
	}
	if n := e.outward(); n != 0 {
		t.Fatalf("nothing leaves the repository before the conflict is settled, got %d", n)
	}

	// Without an action: the same held outcome, human form, nothing changed.
	before := e.snapshot()
	stdout, code, err := e.run("resume", "--run", held.RunID)
	if err != nil || code != 2 {
		t.Fatalf("resume without --action: code %d, err %v\n%s", code, err, stdout)
	}
	for _, want := range []string{
		"Status:  held\n",
		"Hold:    el cherry-pick tiene conflictos\n",
		"Actions: continue, abort\n",
		"Conflicts:\n  - a.cls\n",
		"Run:     " + held.RunID + "\n",
		"HEAD:    " + agentBranch + "\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	again, code := e.runJSON("resume", "--run", held.RunID)
	// A run rebuilt on its conflict knows its commits by SHA only.
	want := held
	want.Commits = nil
	for _, c := range held.Commits {
		want.Commits = append(want.Commits, app.OutcomeCommit{SHA: c.SHA})
	}
	if !reflect.DeepEqual(again, want) || code != 2 {
		t.Errorf("resume without --action = %+v (code %d)\nwant the held outcome %+v", again, code, want)
	}
	if after := e.snapshot(); after != before {
		t.Errorf("resume without --action had an effect:\n%s\nwas\n%s", after, before)
	}

	// Unresolved, then staged with its markers: continue is refused.
	refusal := `resume: action "continue" was refused: continuar está deshabilitado: resuelve todos los conflictos primero`
	e.assertNoEffect(refusal, "resume", "--run", held.RunID, "--action", "continue")
	planGit(t, e.dir, "add", "a.cls")
	e.assertNoEffect(refusal, "resume", "--run", held.RunID, "--action", "continue")
	e.assertNoEffect(`resume: action "reuse" is not allowed on the cherry_pick_conflict screen; allowed actions: continue, abort`,
		"resume", "--run", held.RunID, "--action", "reuse")
	if !e.pickInProgress() {
		t.Fatal("a refused action must leave the cherry-pick as it was")
	}

	// Resolved by the agent in the repository.
	if err := os.WriteFile(filepath.Join(e.dir, "a.cls"), []byte("content A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planGit(t, e.dir, "add", "a.cls")

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	e.assertDelivered(out, code)
	if e.pickInProgress() || out.RunID != held.RunID {
		t.Errorf("the cherry-pick must be over and the run the same: %+v", out)
	}
}

func TestResume_AbortOnAConflict(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})
	held := e.hold()

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "abort")

	if out.Status != app.StatusAborted || code != 3 || out.Branch != "main" || len(out.AllowedActions) != 0 {
		t.Fatalf("status %q code %d, want aborted and 3: %+v", out.Status, code, out)
	}
	if e.pickInProgress() || planGit(t, e.dir, "status", "--porcelain") != "" || e.head() != "main" {
		t.Errorf("the cherry-pick must be aborted, the tree clean and HEAD on main (HEAD %s)", e.head())
	}
	if rec := e.record(held.RunID); rec.Phase != "aborted" || rec.HoldPoint != "" {
		t.Errorf("the run must be marked aborted: %+v", rec)
	}
	if n := e.outward(); n != 0 {
		t.Errorf("an aborted run reaches nothing outside, got %d", n)
	}
	e.assertLockReleased()

	e.assertNoEffect("resume: run "+held.RunID+" is not held: there is nothing to resume", "resume", "--run", held.RunID, "--action", "continue")
}

func TestResume_BranchCollision(t *testing.T) {
	e := newAgentEnv(t, agentRepo{collision: true})
	existing := planGit(t, e.dir, "rev-parse", agentBranch)

	held := e.hold()
	if held.Screen != "branch_collision" || held.HoldReason != "la rama de promoción ya existe" || held.Branch != "main" ||
		!reflect.DeepEqual(held.AllowedActions, []string{app.ActionReuse, app.ActionRecreate, app.ActionAbort}) {
		t.Fatalf("held outcome = %+v", held)
	}

	// abort cancels the collision: no run is left and the branch stays.
	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "abort")
	if out.Status != app.StatusAborted || code != 3 || out.Branch != "main" {
		t.Fatalf("status %q code %d, want aborted and 3: %+v", out.Status, code, out)
	}
	if recs := e.records(); len(recs) != 0 {
		t.Errorf("a cancelled collision leaves no run: %+v", recs)
	}
	if got := planGit(t, e.dir, "rev-parse", agentBranch); got != existing || e.outward() != 0 {
		t.Errorf("the existing branch must stay untouched: %s, was %s", got, existing)
	}

	// The same promotion collides again.
	held = e.hold()

	// recreate deletes the branch and closes its PR: it needs its own flag.
	e.assertNoEffect(`resume: action "recreate" deletes the branch `+agentBranch+` and closes its PR: confirm it with --confirm-recreate`,
		"resume", "--run", held.RunID, "--action", "recreate")
	if got := planGit(t, e.dir, "rev-parse", agentBranch); got != existing {
		t.Fatalf("an unconfirmed recreate moved the branch")
	}
	e.assertNoEffect(`resume: action "continue" is not allowed on the branch_collision screen; allowed actions: reuse, recreate, abort`,
		"resume", "--run", held.RunID, "--action", "continue")

	out, code = e.runJSON("resume", "--run", held.RunID, "--action", "reuse")
	e.assertDelivered(out, code)
}

func TestResume_RecreateWithItsConfirmation(t *testing.T) {
	e := newAgentEnv(t, agentRepo{collision: true})
	held := e.hold()

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "recreate", "--confirm-recreate")
	e.assertDelivered(out, code)
}

// TestResume_PartialPromotion: promoting one of two commits that edit the same
// file is held for a look; continue carries it to the PR.
func TestResume_PartialPromotion(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	second := planGit(t, e.dir, "rev-parse", "origin/feature/PROJ-1")

	held := e.hold("--commits", second)
	if held.Screen != "pick_verification" || held.HoldReason != "la promoción es parcial: revisa los ficheros marcados" ||
		!reflect.DeepEqual(held.AllowedActions, []string{app.ActionContinue}) || held.Branch != agentBranch {
		t.Fatalf("held outcome = %+v", held)
	}
	if n := len(held.Warnings); n == 0 || !strings.HasPrefix(held.Warnings[n-1], "c.cls: partial promotion") {
		t.Errorf("warnings = %q", held.Warnings)
	}
	if e.head() != agentBranch || e.outward() != 0 {
		t.Fatalf("held on the promotion branch with nothing sent (HEAD %s)", e.head())
	}
	e.assertNoEffect(`resume: action "abort" is not allowed on the pick_verification screen; allowed actions: continue`,
		"resume", "--run", held.RunID, "--action", "abort")

	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	e.assertDelivered(out, code)
}

func TestResume_FlagAndRunErrors(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"resume"}, "resume: required flag --run not set"},
		{[]string{"resume", "--action", "continue"}, "resume: required flag --run not set"},
		{[]string{"resume", "--run", "r1", "--action", "deploy"}, `resume: unknown action "deploy"; actions: continue, abort, reuse, recreate, override`},
		{[]string{"resume", "--run", "no-such-run"}, "resume: run no-such-run not found: "},
		{[]string{"resume", "r1"}, `unknown command "r1" for "deploydeck resume"`},
	} {
		stdout, code, err := e.run(tt.args...)
		if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) || code != 1 || stdout != "" {
			t.Errorf("%v: code %d, err = %v, stdout %q\nwant %s", tt.args, code, err, stdout, tt.wantErr)
		}
	}
	assertPlanLeftNoTrace(t, e.dir)
	e.assertLockReleased()

	// With --json the error is the document.
	out, code := e.runJSON("resume", "--run", "r1", "--action", "deploy")
	want := app.Outcome{Status: app.StatusError, RunID: "r1", Error: `unknown action "deploy"; actions: continue, abort, reuse, recreate, override`}
	if !reflect.DeepEqual(out, want) || code != 1 {
		t.Errorf("outcome = %+v (code %d)\nwant %+v", out, code, want)
	}
}
