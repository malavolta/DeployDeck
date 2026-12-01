package main

import (
	"fmt"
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

// runFile is the path of the stored record of runID.
func (e *agentEnv) runFile(runID string) string {
	return filepath.Join(e.dir, ".deploydeck", "runs", runID, "run.json")
}

// editRecord rewrites the stored record of runID as text, the way a record
// written by another version differs.
func (e *agentEnv) editRecord(runID string, edit func(string) string) {
	e.t.Helper()
	raw, err := os.ReadFile(e.runFile(runID))
	if err != nil {
		e.t.Fatal(err)
	}
	edited := edit(string(raw))
	if edited == string(raw) {
		e.t.Fatalf("the edit changed nothing in\n%s", raw)
	}
	if err := os.WriteFile(e.runFile(runID), []byte(edited), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// peek resumes runID without an action and checks that it is the held
// outcome of screen and that nothing at all changed.
func (e *agentEnv) peek(runID, screen string) app.Outcome {
	e.t.Helper()
	before := e.snapshot()
	out, code := e.runJSON("resume", "--run", runID)
	if out.Status != app.StatusHeld || code != 2 || out.Screen != screen {
		e.t.Fatalf("resume without --action: %s on %s (code %d), want held on %s: %+v", out.Status, out.Screen, code, screen, out)
	}
	if after := e.snapshot(); after != before {
		e.t.Errorf("resume without --action on %s had an effect:\n%s\nwas\n%s", screen, after, before)
	}
	e.assertLockReleased()
	return out
}

// TestResume_OverrideStopsAtTheQueue: override is the override key alone. An
// automatic run then goes on by itself, through the queue query, and stops
// where it is configured to.
func TestResume_OverrideStopsAtTheQueue(t *testing.T) {
	for _, tc := range []struct {
		name, stops string
		delivered   bool
	}{
		{"queue stop", "queue", false},
		{"no stop", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAgentEnv(t, agentRepo{config: agentStopsConfig(tc.stops)})
			e.emptyPackage = true

			held := e.hold()
			if held.Screen != "package_review" || held.HoldReason != "el package está vacío" ||
				!reflect.DeepEqual(held.AllowedActions, []string{app.ActionOverride}) {
				t.Fatalf("held outcome = %+v", held)
			}
			queries := e.count("sf", "data", "query")

			out, code := e.runJSON("resume", "--run", held.RunID, "--action", "override")

			if n := e.count("sf", "data", "query") - queries; n != 1 {
				t.Errorf("the queue must be queried once after the override, got %d", n)
			}
			if !e.record(held.RunID).EmptyOverride {
				t.Errorf("the override must be recorded on the run")
			}
			if tc.delivered {
				e.assertDelivered(out, code)
				return
			}
			if out.Status != app.StatusHeld || code != 2 || out.Screen != "queue_review" ||
				out.HoldReason != "parada configurada en automation.stops" ||
				!reflect.DeepEqual(out.AllowedActions, []string{app.ActionContinue}) {
				t.Fatalf("override must stop at the configured queue stop: %+v (code %d)", out, code)
			}
			if n := e.outward(); n != 0 {
				t.Fatalf("nothing is validated or sent before the queue is confirmed, got %d", n)
			}
			e.peek(held.RunID, "queue_review")

			out, code = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
			e.assertDelivered(out, code)
		})
	}
}

// TestResume_QueueHoldIsPassable: a run held on the queue review is rebuilt
// on the queue review, so continue starts its validation.
func TestResume_QueueHoldIsPassable(t *testing.T) {
	t.Run("automatic run", func(t *testing.T) {
		// The destructive package holds the pilot on the package review of
		// the first process; the resume must not stop there again.
		e := newAgentEnv(t, agentRepo{config: agentStopsConfig("queue")})
		e.destructive = true

		held := e.hold()
		if held.Screen != "package_review" || held.HoldReason != "el package incluye cambios destructivos" {
			t.Fatalf("held outcome = %+v", held)
		}
		out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
		if out.Status != app.StatusHeld || code != 2 || out.Screen != "queue_review" {
			t.Fatalf("continue must stop at the configured queue stop: %+v (code %d)", out, code)
		}
		e.peek(held.RunID, "queue_review")

		out, code = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
		e.assertDelivered(out, code)
	})

	t.Run("record that is not automatic", func(t *testing.T) {
		e := newAgentEnv(t, agentRepo{})
		second := planGit(t, e.dir, "rev-parse", "origin/feature/PROJ-1")
		held := e.hold("--commits", second)
		e.editRecord(held.RunID, func(raw string) string {
			// What a record with "auto": false is once the store rewrites it.
			return strings.Replace(raw, "  \"auto\": true,\n", "", 1)
		})

		// Without the pilot each continue is one screen, and each resume
		// lands on the screen the run was left on.
		var screens []string
		out := held
		for step := 0; step < 10 && out.Status == app.StatusHeld; step++ {
			screens = append(screens, out.Screen)
			peeked := e.peek(held.RunID, out.Screen)
			if !reflect.DeepEqual(peeked.AllowedActions, []string{app.ActionContinue}) {
				t.Fatalf("on %s the run takes continue, got %v", out.Screen, peeked.AllowedActions)
			}
			if rec := e.record(held.RunID); out.Screen == "push_preparation" && !rec.Pushed {
				// The push confirmation: nothing was pushed, continue pushes.
				if rec.BranchHead != planGit(t, e.dir, "rev-parse", agentBranch) {
					t.Errorf("the push confirmation's record carries the branch head, got %q", rec.BranchHead)
				}
				if e.count("git", "push") != 0 {
					t.Fatalf("held on the push confirmation with %d push(es)", e.count("git", "push"))
				}
				out, _ = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
				if e.count("git", "push") != 1 || !e.record(held.RunID).Pushed || out.Screen != "push_preparation" {
					t.Fatalf("continue on the push confirmation must push: %+v (pushes %d)", out, e.count("git", "push"))
				}
				continue
			}
			out, _ = e.runJSON("resume", "--run", held.RunID, "--action", "continue")
		}
		want := []string{"pick_verification", "package_review", "queue_review", "succeeded", "push_preparation", "push_preparation"}
		if !reflect.DeepEqual(screens, want) {
			t.Errorf("screens = %v\nwant      %v", screens, want)
		}
		e.assertDelivered(out, out.ExitCode())
		if n := e.count("sf", "project", "deploy", "validate"); n != 1 {
			t.Errorf("validations = %d, want 1", n)
		}
	})
}

// TestResume_WithoutActionChangesNothing: on every screen a run stops on,
// resume without --action lands on that screen and changes neither the
// repository nor the record nor anything outside. The record of each hold
// carries the head of the promotion branch.
func TestResume_WithoutActionChangesNothing(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("verification, package, queue, push, pr")})

	out := e.hold()
	var screens []string
	for step := 0; step < 10 && out.Status == app.StatusHeld; step++ {
		screens = append(screens, out.Screen)
		if rec, tip := e.record(out.RunID), planGit(t, e.dir, "rev-parse", agentBranch); rec.BranchHead != tip || rec.HoldPoint != out.Screen {
			t.Fatalf("held on %s: the record names %q with head %q, want the branch head %s", out.Screen, rec.HoldPoint, rec.BranchHead, tip)
		}
		e.peek(out.RunID, out.Screen)
		out, _ = e.runJSON("resume", "--run", out.RunID, "--action", "continue")
	}
	want := []string{"pick_verification", "package_review", "queue_review", "succeeded", "push_preparation"}
	if !reflect.DeepEqual(screens, want) {
		t.Errorf("screens = %v\nwant      %v", screens, want)
	}
	e.assertDelivered(out, out.ExitCode())
}

// TestResume_SupersededRunIsNotPushed: a run whose branch another run
// recreated meanwhile validated content the branch no longer has. It is not
// resumed, and nothing of it is pushed.
func TestResume_SupersededRunIsNotPushed(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push")})
	second := planGit(t, e.dir, "rev-parse", "origin/feature/PROJ-1")

	first := e.hold()
	if first.Screen != "succeeded" {
		t.Fatalf("held outcome = %+v", first)
	}
	validated := planGit(t, e.dir, "rev-parse", agentBranch)

	// A second promotion recreates the branch with other content, and its
	// validation fails.
	planGit(t, e.dir, "checkout", "main")
	e.reportStatus = "Failed"
	other := e.hold("--commits", second)
	out, _ := e.runJSON("resume", "--run", other.RunID, "--action", "recreate", "--confirm-recreate")
	for step := 0; step < 5 && out.Status == app.StatusHeld; step++ {
		out, _ = e.runJSON("resume", "--run", other.RunID, "--action", "continue")
	}
	if out.Status != app.StatusValidationFailed || planGit(t, e.dir, "rev-parse", agentBranch) == validated {
		t.Fatalf("setup: the second run should recreate the branch and fail: %+v", out)
	}
	e.reportStatus = "Succeeded"

	refusal := "resume: run " + first.RunID + " no longer matches branch " + agentBranch +
		": the branch changed after this run stopped; start a new promotion"
	e.assertNoEffect(refusal, "resume", "--run", first.RunID, "--action", "continue")
	e.assertNoEffect(refusal, "resume", "--run", first.RunID)
	if n := e.count("git", "push") + e.count("gh", "pr", "create"); n != 0 {
		t.Errorf("a superseded run must send nothing, got %d", n)
	}

	out, code := e.runJSON("resume", "--run", first.RunID, "--action", "continue")
	if want := (app.Outcome{Status: app.StatusError, RunID: first.RunID, Error: strings.TrimPrefix(refusal, "resume: ")}); !reflect.DeepEqual(out, want) || code != 1 {
		t.Errorf("outcome = %+v (code %d)\nwant %+v", out, code, want)
	}
}

// TestResume_ExtendedBranchIsRefused: a commit added to the branch after the
// run stopped was never validated by it.
func TestResume_ExtendedBranchIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push")})
	held := e.hold()
	planGit(t, e.dir, "commit", "--allow-empty", "-m", "added by hand")

	e.assertNoEffect("resume: run "+held.RunID+" no longer matches branch "+agentBranch+
		": the branch changed after this run stopped; start a new promotion",
		"resume", "--run", held.RunID, "--action", "continue")
}

// TestResume_RecordWithoutBranchHead: a record written before the branch
// head was stored resumes as it did.
func TestResume_RecordWithoutBranchHead(t *testing.T) {
	e := newAgentEnv(t, agentRepo{config: agentStopsConfig("push")})
	held := e.hold()
	head := e.record(held.RunID).BranchHead
	if head == "" {
		t.Fatal("the record of a held run carries the branch head")
	}
	e.editRecord(held.RunID, func(raw string) string {
		return strings.Replace(raw, fmt.Sprintf(",\n  \"branchHead\": %q", head), "", 1)
	})
	if e.record(held.RunID).BranchHead != "" {
		t.Fatal("setup: the record should have lost its branch head")
	}

	e.peek(held.RunID, "succeeded")
	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	e.assertDelivered(out, code)
}

// TestResume_WithoutActionNeverCreatesTheBranch: a collision is shown again
// as it was. Nothing is fetched and no branch is created, even when the
// branch it collided with is gone from origin meanwhile.
func TestResume_WithoutActionNeverCreatesTheBranch(t *testing.T) {
	t.Run("deleted on origin", func(t *testing.T) {
		e := newAgentEnv(t, agentRepo{})
		planGit(t, e.dir, "config", "fetch.prune", "true")
		planGit(t, e.dir, "push", "origin", "origin/UAT:refs/heads/"+agentBranch)
		planGit(t, e.dir, "fetch", "origin")
		held := e.hold()
		if held.Screen != "branch_collision" {
			t.Fatalf("held outcome = %+v", held)
		}
		if got, want := e.record(held.RunID).BranchHead, planGit(t, e.dir, "rev-parse", "origin/"+agentBranch); got != want {
			t.Errorf("the collision's record carries the head of the branch it collided with: %q, want %s", got, want)
		}
		planGit(t, filepath.Join(filepath.Dir(e.dir), "remote.git"), "branch", "-D", agentBranch)
		fetches := e.count("git", "fetch")

		out := e.peek(held.RunID, "branch_collision")

		if !reflect.DeepEqual(out.AllowedActions, []string{app.ActionReuse, app.ActionRecreate, app.ActionAbort}) {
			t.Errorf("allowedActions = %v", out.AllowedActions)
		}
		if n := e.count("git", "fetch") - fetches; n != 0 || e.count("git", "cherry-pick") != 0 {
			t.Errorf("a collision is rebuilt without fetching or picking: %d fetch(es), %d cherry-pick(s)", n, e.count("git", "cherry-pick"))
		}
		if e.head() != "main" {
			t.Errorf("HEAD = %s, want main", e.head())
		}
	})

	t.Run("gone everywhere", func(t *testing.T) {
		e := newAgentEnv(t, agentRepo{collision: true})
		held := e.hold()
		planGit(t, e.dir, "branch", "-D", agentBranch)

		refusal := "resume: run " + held.RunID + " cannot be resumed: branch " + agentBranch + " no longer exists"
		e.assertNoEffect(refusal, "resume", "--run", held.RunID)
		e.assertNoEffect(refusal, "resume", "--run", held.RunID, "--action", "reuse")
		if got := planGit(t, e.dir, "branch", "--list", agentBranch); got != "" {
			t.Errorf("the branch was created again: %q", got)
		}
	})
}

// TestResume_ConflictWithUnrelatedChangesIsRefused: while a cherry-pick is in
// progress the only uncommitted changes a command accepts are in the files of
// the commit being picked. Anything else would ride along with the run.
func TestResume_ConflictWithUnrelatedChangesIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})
	held := e.hold()
	// The conflict itself, resolved and staged.
	if err := os.WriteFile(filepath.Join(e.dir, "a.cls"), []byte("content A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planGit(t, e.dir, "add", "a.cls")
	refusal := func(file string) string {
		return "resume: uncommitted changes outside the cherry-pick in progress: " + file + "; commit, stash or discard them first"
	}

	// An unstaged edit of a tracked file the commit does not touch.
	if err := os.WriteFile(filepath.Join(e.dir, "deploydeck.yaml"), []byte(agentConfigYAML+"# local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.assertNoEffect(refusal("deploydeck.yaml"), "resume", "--run", held.RunID, "--action", "continue")
	e.assertNoEffect(refusal("deploydeck.yaml"), "resume", "--run", held.RunID)
	planGit(t, e.dir, "checkout", "--", "deploydeck.yaml")

	// A staged file of someone else.
	if err := os.WriteFile(filepath.Join(e.dir, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planGit(t, e.dir, "add", "notes.txt")
	e.assertNoEffect(refusal("notes.txt"), "resume", "--run", held.RunID, "--action", "continue")
	if !e.pickInProgress() || e.outward() != 0 {
		t.Fatalf("a refused resume leaves the cherry-pick as it was and sends nothing (outward %d)", e.outward())
	}
	planGit(t, e.dir, "rm", "--cached", "-q", "notes.txt")
	if err := os.Remove(filepath.Join(e.dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}

	// Only the files of the picked commit left: the conflict is shown again
	// with nothing changed, and the run goes on.
	if got, want := e.record(held.RunID).BranchHead, planGit(t, e.dir, "rev-parse", agentBranch); got != want {
		t.Errorf("the conflict's record carries the branch head: %q, want %s", got, want)
	}
	e.peek(held.RunID, "cherry_pick_conflict")
	out, code := e.runJSON("resume", "--run", held.RunID, "--action", "continue")
	e.assertDelivered(out, code)
}

// TestResume_ReuseAfterAHeldRunReturnsToTheOriginalBranch: a promotion
// started while the repository sits on the branch of a held run began, for
// the user, where that run began. Reusing the branch does not forget it.
func TestResume_ReuseAfterAHeldRunReturnsToTheOriginalBranch(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	second := planGit(t, e.dir, "rev-parse", "origin/feature/PROJ-1")
	first := e.hold("--commits", second)
	if e.head() != agentBranch || e.record(first.RunID).OriginalBranch != "main" {
		t.Fatalf("setup: held on the promotion branch of a run started on main (HEAD %s)", e.head())
	}

	// The whole ticket, promoted from where the first run left the repository.
	collided := e.hold()
	if collided.Screen != "branch_collision" || collided.RunID == first.RunID {
		t.Fatalf("held outcome = %+v", collided)
	}
	if got := e.record(collided.RunID).OriginalBranch; got != "main" {
		t.Errorf("the collision's record starts on %q, want main", got)
	}

	out, code := e.runJSON("resume", "--run", collided.RunID, "--action", "reuse")
	for step := 0; step < 5 && out.Status == app.StatusHeld; step++ {
		out, code = e.runJSON("resume", "--run", out.RunID, "--action", "continue")
	}
	e.assertDelivered(out, code)
	if out.RunID != first.RunID {
		t.Errorf("the reuse continues the run of the branch, %s, got %s", first.RunID, out.RunID)
	}
	if rec := e.record(first.RunID); rec.OriginalBranch != "main" || len(rec.Commits) != 2 {
		t.Errorf("the merged record keeps where the run began: %+v", rec)
	}
}
