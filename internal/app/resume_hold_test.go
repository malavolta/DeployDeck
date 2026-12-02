package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/delta"
	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

const (
	holdBranch = "deploy/PROJ-1-to-UAT"
	holdJob    = "0Af000000000042EAA"
	holdPRURL  = "https://github.com/org/repo/pull/9"
)

// stubRunner records every request. handle answers the ones it knows; the
// rest go to next (the real git), or fail when there is none.
type stubRunner struct {
	mu     sync.Mutex
	calls  []execpkg.CommandRequest
	next   execpkg.Runner
	handle func(req execpkg.CommandRequest) (execpkg.CommandResult, bool)
}

func (s *stubRunner) Run(ctx context.Context, req execpkg.CommandRequest) (execpkg.CommandResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.mu.Unlock()
	if s.handle != nil {
		if res, ok := s.handle(req); ok {
			return res, nil
		}
	}
	if s.next != nil {
		return s.next.Run(ctx, req)
	}
	return execpkg.CommandResult{}, fmt.Errorf("stubRunner: no response for %s %v", req.Name, req.Args)
}

func hasPrefix(args []string, prefix ...string) bool {
	if len(args) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if args[i] != p {
			return false
		}
	}
	return true
}

// since counts the calls recorded after mark whose arguments start with prefix.
func (s *stubRunner) since(mark int, prefix ...string) int {
	n := 0
	for _, c := range s.calls[mark:] {
		if hasPrefix(c.Args, prefix...) {
			n++
		}
	}
	return n
}

// holdEnv is one repository, one run store and the fake tools around them. A
// "process" is a Model built over it; a new process is a new Model.
type holdEnv struct {
	t        *testing.T
	dir      string
	storeDir string
	store    *runs.Writer
	cfg      config.Config
	git      *stubRunner
	sf       *stubRunner
	gh       *stubRunner

	reportStatus string
	reportFails  bool
	pushFails    bool
	emptyPackage bool
	// openPR: the promotion branch already has an open PR on GitHub.
	openPR bool
}

const (
	holdPackageXML = `<?xml version="1.0" encoding="UTF-8"?>
<Package xmlns="http://soap.sforce.com/2006/04/metadata">
  <types><members>AccountService</members><name>ApexClass</name></types>
  <version>59.0</version>
</Package>`
	holdEmptyPackageXML = `<?xml version="1.0" encoding="UTF-8"?>
<Package xmlns="http://soap.sforce.com/2006/04/metadata">
  <version>59.0</version>
</Package>`
)

func newHoldEnv(t *testing.T, cfg config.Config) *holdEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test shells out to real git")
	}
	e := &holdEnv{t: t, dir: setupFlowRepo(t), storeDir: t.TempDir(), cfg: cfg, reportStatus: "Succeeded"}
	e.store = runs.NewWriter(e.storeDir)

	e.git = &stubRunner{next: execpkg.NewOSRunner(), handle: func(req execpkg.CommandRequest) (execpkg.CommandResult, bool) {
		if e.pushFails && hasPrefix(req.Args, "push") {
			return execpkg.CommandResult{ExitCode: 1, Stderr: []byte("permission denied")}, true
		}
		return execpkg.CommandResult{}, false
	}}
	e.sf = &stubRunner{handle: func(req execpkg.CommandRequest) (execpkg.CommandResult, bool) {
		ok := func(stdout string) (execpkg.CommandResult, bool) {
			return execpkg.CommandResult{Stdout: []byte(stdout)}, true
		}
		switch {
		case hasPrefix(req.Args, "sgd", "source", "delta"):
			out := ""
			for i, a := range req.Args {
				if a == "--output-dir" {
					out = req.Args[i+1]
				}
			}
			xml := holdPackageXML
			if e.emptyPackage {
				xml = holdEmptyPackageXML
			}
			if err := os.MkdirAll(filepath.Join(out, "package"), 0o755); err != nil {
				t.Errorf("sgd output dir: %v", err)
			}
			if err := os.WriteFile(filepath.Join(out, "package", "package.xml"), []byte(xml), 0o644); err != nil {
				t.Errorf("sgd package.xml: %v", err)
			}
			return ok("sgd done")
		case hasPrefix(req.Args, "org", "list"):
			return ok(`{"status":0,"result":{"sandboxes":[{"alias":"UAT_SBX","username":"own@example.com","connectedStatus":"Connected"}]}}`)
		case hasPrefix(req.Args, "data", "query"):
			return ok(`{"status":0,"result":{"totalSize":0,"done":true,"records":[]}}`)
		case hasPrefix(req.Args, "project", "deploy", "validate"):
			return ok(`{"status":0,"result":{"id":"` + holdJob + `","done":false,"state":"Queued"}}`)
		case hasPrefix(req.Args, "project", "deploy", "report"):
			if e.reportFails {
				return execpkg.CommandResult{ExitCode: 1, Stderr: []byte("No deployment found")}, true
			}
			return ok(`{"status":0,"result":{"status":"` + e.reportStatus + `","numberComponentsTotal":1,"numberComponentsDeployed":1}}`)
		}
		return execpkg.CommandResult{}, false
	}}
	e.gh = &stubRunner{handle: func(req execpkg.CommandRequest) (execpkg.CommandResult, bool) {
		switch {
		case hasPrefix(req.Args, "auth", "status"):
			return execpkg.CommandResult{Stdout: []byte("Logged in")}, true
		case hasPrefix(req.Args, "pr", "create"):
			return execpkg.CommandResult{Stdout: []byte(holdPRURL + "\n")}, true
		case hasPrefix(req.Args, "pr", "view") && e.openPR && len(req.Args) > 4 && req.Args[4] == "url,state":
			return execpkg.CommandResult{Stdout: []byte(`{"url":"` + holdPRURL + `","state":"OPEN"}`)}, true
		case hasPrefix(req.Args, "pr", "view") && e.openPR && len(req.Args) > 4 && req.Args[4] == "comments":
			return execpkg.CommandResult{Stdout: []byte(`{"comments":[]}`)}, true
		case hasPrefix(req.Args, "pr", "view"):
			return execpkg.CommandResult{ExitCode: 1, Stderr: []byte("no pull requests found")}, true
		case hasPrefix(req.Args, "pr", "comment"):
			return execpkg.CommandResult{Stdout: []byte(holdPRURL + "#c1\n")}, true
		}
		return execpkg.CommandResult{}, false
	}}
	return e
}

func (e *holdEnv) deps() Deps {
	return Deps{
		Dir:    e.dir,
		Config: e.cfg,
		Git:    git.New(e.git),
		SF:     salesforce.New(e.sf),
		GH:     github.New(e.gh),
		Delta:  delta.New(e.sf),
		Runs:   e.store,
	}
}

// key presses k and runs everything it starts until the model rests.
func (e *holdEnv) key(m Model, k string) Model {
	e.t.Helper()
	next, cmd := press(m, k)
	return settleCmds(e.t, next, cmd)
}

// start confirms the plan for PROJ-1 -> UAT and returns the model on the
// first screen the run stops on.
func (e *holdEnv) start() Model {
	e.t.Helper()
	m, err := planFrom(e.t, e.deps(), Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err != nil {
		e.t.Fatalf("plan: %v", err)
	}
	return e.key(m, "enter")
}

// fresh is a new process past its startup. A held run is never offered there:
// the startup offer keeps its rule (mid cherry-pick or a validation in flight).
func (e *holdEnv) fresh() Model {
	e.t.Helper()
	m := New(e.deps())
	m = settleCmds(e.t, m, m.Init())
	next, cmd := m.Update(prereqDoneMsg{})
	m = settleCmds(e.t, next.(Model), cmd)
	if m.State() != StateMainMenu {
		e.t.Fatalf("startup must land on the main menu and not offer a held run, got %v", m.State())
	}
	return m
}

// history opens the run history from the main menu, with the keys.
func (e *holdEnv) history(m Model) Model {
	e.t.Helper()
	for i := 0; i < menuIndex(StateRunHistory); i++ {
		m = e.key(m, "down")
	}
	m = e.key(m, "enter")
	if m.State() != StateRunHistory {
		e.t.Fatalf("the menu should open the run history, got %v", m.State())
	}
	return m
}

// record is the single run of the store.
func (e *holdEnv) record() runs.Record {
	e.t.Helper()
	recs, err := e.store.List()
	if err != nil || len(recs) != 1 {
		e.t.Fatalf("expected exactly one run, got %d (err %v)", len(recs), err)
	}
	return recs[0]
}

func (e *holdEnv) runJSON(runID string) string {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.storeDir, ".deploydeck", "runs", runID, "run.json"))
	if err != nil {
		e.t.Fatalf("reading run.json: %v", err)
	}
	return string(raw)
}

// outward counts the effects a resume must never have before a key: a push, a
// validation, a PR and a PR comment.
func (e *holdEnv) outward(gitMark, sfMark, ghMark int) int {
	return e.git.since(gitMark, "push") + e.sf.since(sfMark, "project", "deploy", "validate") +
		e.gh.since(ghMark, "pr", "create") + e.gh.since(ghMark, "pr", "comment")
}

// gated makes UAT a gate-enabled target: a successful validation owes its PR
// the validation comment.
func gated(c config.Config) config.Config {
	c.Gates = map[string]config.GateConfig{"UAT": {Enabled: true}}
	return c
}

func holdConfig(stops ...string) config.Config {
	c := flowConfig()
	c.Automation.Mode = config.AutomationModeAuto
	c.Automation.PRTitle = config.AutomationPRTitleFormula
	c.Automation.Stops = stops
	return c
}

// TestResumeHold_EveryHoldPoint drives an automatic run to each point where
// the flow stops, then resumes it from the run history of a new process.
func TestResumeHold_EveryHoldPoint(t *testing.T) {
	type marks struct{ git, sf, gh int }
	for _, tc := range []struct {
		name string
		// stops are the configured stops that make the run hold.
		stops []string
		// gate makes the target gate-enabled.
		gate bool
		// setup runs before the run starts.
		setup func(e *holdEnv)
		// before runs between the two processes.
		before func(e *holdEnv)
		// The record at the hold.
		hold   string
		pushed bool
		// Where the resumed run lands.
		screen string
		paused bool
		// rerun reports whether the step that rebuilds the screen ran again.
		rerun func(e *holdEnv, mk marks) bool
		// keys are the screen's own keys that continue the run to its PR;
		// none for a screen that only offers to leave.
		keys []string
	}{
		{
			name: "branch collision",
			setup: func(e *holdEnv) {
				gitRun(e.t, e.dir, "branch", holdBranch, "origin/UAT")
			},
			hold:   "branch_collision",
			screen: "branch_collision",
			// The collision is shown as it was: the branch is only looked up,
			// never fetched or created again.
			rerun: func(e *holdEnv, mk marks) bool {
				return e.git.since(mk.git, "rev-parse", "--verify") > 0 &&
					e.git.since(mk.git, "fetch") == 0 && e.git.since(mk.git, "cherry-pick") == 0
			},
			keys: []string{"r"},
		},
		{
			name:   "pick verification",
			stops:  []string{config.CheckpointVerification},
			hold:   "pick_verification",
			screen: "pick_verification",
			paused: true,
			rerun: func(e *holdEnv, mk marks) bool {
				return e.git.since(mk.git, "checkout", holdBranch) == 1 && e.git.since(mk.git, "diff") > 0
			},
			keys: []string{"enter"},
		},
		{
			name:   "package review",
			stops:  []string{config.CheckpointPackage},
			hold:   "package_review",
			screen: "package_review",
			paused: true,
			rerun: func(e *holdEnv, mk marks) bool {
				return e.git.since(mk.git, "checkout", holdBranch) == 1 && e.sf.since(mk.sf, "sgd", "source", "delta") == 1
			},
			keys: []string{"enter"},
		},
		{
			name:   "queue review",
			stops:  []string{config.CheckpointQueue},
			hold:   "queue_review",
			screen: "queue_review",
			paused: true,
			rerun: func(e *holdEnv, mk marks) bool {
				return e.sf.since(mk.sf, "sgd", "source", "delta") == 1 && e.sf.since(mk.sf, "data", "query") == 1
			},
			keys: []string{"enter"},
		},
		{
			name:   "validation succeeded",
			stops:  []string{config.CheckpointPush},
			hold:   "succeeded",
			screen: "succeeded",
			paused: true,
			rerun:  func(e *holdEnv, mk marks) bool { return e.sf.since(mk.sf, "project", "deploy", "report") == 1 },
			keys:   []string{"p"},
		},
		{
			// The branch got its PR between the two processes: the comment
			// the validation owes it is still not posted by the resume.
			name:   "validation succeeded on a gated target",
			stops:  []string{config.CheckpointPush},
			gate:   true,
			before: func(e *holdEnv) { e.openPR = true },
			hold:   "succeeded",
			screen: "succeeded",
			paused: true,
			rerun:  func(e *holdEnv, mk marks) bool { return e.sf.since(mk.sf, "project", "deploy", "report") == 1 },
			keys:   []string{"p"},
		},
		{
			name:   "validation failed",
			setup:  func(e *holdEnv) { e.reportStatus = "Failed" },
			hold:   "failed",
			screen: "failed",
			rerun:  func(e *holdEnv, mk marks) bool { return e.sf.since(mk.sf, "project", "deploy", "report") == 1 },
		},
		{
			name:   "push confirmation after a failed push",
			setup:  func(e *holdEnv) { e.pushFails = true },
			before: func(e *holdEnv) { e.pushFails = false },
			hold:   "push_preparation",
			// Back on the push confirmation, through the report: p pushes.
			screen: "push_preparation",
			paused: true,
			rerun:  func(e *holdEnv, mk marks) bool { return e.sf.since(mk.sf, "project", "deploy", "report") == 1 },
			keys:   []string{"p"},
		},
		{
			name:   "PR pending",
			stops:  []string{config.CheckpointPR},
			hold:   "push_preparation",
			pushed: true,
			screen: "push_preparation",
			paused: true,
			rerun: func(e *holdEnv, mk marks) bool {
				return e.git.since(mk.git, "remote", "get-url", "origin") == 1 && e.gh.since(mk.gh, "auth", "status") == 1
			},
			keys: []string{"g", "y"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := holdConfig(tc.stops...)
			if tc.gate {
				cfg = gated(cfg)
			}
			e := newHoldEnv(t, cfg)
			if tc.setup != nil {
				tc.setup(e)
			}

			// First process: the run stops and its record says where.
			m := e.start()
			if !m.Waiting() {
				t.Fatalf("the run should rest on a screen, got %v", m.State())
			}
			rec := e.record()
			if rec.HoldPoint != tc.hold || rec.Pushed != tc.pushed {
				t.Fatalf("record at the hold: holdPoint=%q pushed=%v, want %q %v (screen %s)",
					rec.HoldPoint, rec.Pushed, tc.hold, tc.pushed, m.Outcome().Screen)
			}
			if !rec.Auto || rec.SourceBranch == "" || len(rec.Commits) != 2 || len(rec.CommitSubjects) != 2 ||
				rec.CommitSubjects[0] != "PROJ-1 add A" || rec.OriginalBranch != "main" {
				t.Fatalf("the record lacks what the rebuild needs: %+v", rec)
			}

			// Second process, started from the user's own branch.
			if tc.before != nil {
				tc.before(e)
			}
			gitRun(t, e.dir, "checkout", "main")
			h := e.history(e.fresh())
			if v := h.View(); !strings.Contains(v, "Enter reanudar") || !strings.Contains(v, "En pausa:") {
				t.Fatalf("the history must mark the held run as resumable:\n%s", v)
			}
			mk := marks{len(e.git.calls), len(e.sf.calls), len(e.gh.calls)}
			m = e.key(h, "enter")

			if got := m.Outcome().Screen; got != tc.screen {
				t.Fatalf("resumed on %q, want %q (err %v)\n%s", got, tc.screen, m.Err(), m.View())
			}
			if !m.Waiting() {
				t.Fatal("the resumed run must rest on its screen")
			}
			if !tc.rerun(e, mk) {
				t.Fatalf("the step before the hold was not re-run; git %v\nsf %v\ngh %v",
					e.git.calls[mk.git:], e.sf.calls[mk.sf:], e.gh.calls[mk.gh:])
			}
			if n := e.outward(mk.git, mk.sf, mk.gh); n != 0 {
				t.Fatalf("a resume must not push, validate, create a PR or comment on one before a key, got %d such calls", n)
			}
			if got := m.Outcome().RunID; got != rec.RunID {
				t.Fatalf("the resumed run is %q, want %q", got, rec.RunID)
			}
			if tc.paused {
				// The pilot is back, paused on the rebuilt screen.
				if banner(m) == "" || m.Outcome().Status != StatusHeld {
					t.Fatalf("the pilot must be restored paused: status %s\n%s", m.Outcome().Status, m.View())
				}
			}
			// Held where it landed, which is where the next resume starts.
			if after := e.record(); after.HoldPoint != tc.screen {
				t.Fatalf("the rebuilt run must be held on %q, got %q", tc.screen, after.HoldPoint)
			}
			if len(tc.keys) == 0 {
				return
			}

			// The screen's own key continues the run, here up to its PR.
			for _, k := range tc.keys {
				m = e.key(m, k)
			}
			if o := m.Outcome(); o.Status != StatusDelivered || o.PRURL != holdPRURL {
				t.Fatalf("the key should continue the run to its PR: %+v\n%s", o, m.View())
			}
			if n := e.sf.since(0, "project", "deploy", "validate"); n != 1 {
				t.Fatalf("the run validates exactly once, got %d", n)
			}
			if n := e.gh.since(0, "pr", "create"); n != 1 {
				t.Fatalf("the run creates exactly one PR, got %d", n)
			}
			done := e.record()
			if done.RunID != rec.RunID || done.HoldPoint != "" || done.PRUrl != holdPRURL {
				t.Fatalf("a delivered run is no longer held: %+v", done)
			}
			if h := e.history(e.fresh()); strings.Contains(h.View(), "Enter reanudar") {
				t.Fatalf("a delivered run must not be offered again:\n%s", h.View())
			}
		})
	}
}

// TestResumeHold_ManualRun: a manual run held on the queue review comes back
// on the queue review (the delta is generated and the queue queried again),
// and every later stop is recorded as the user walks through it.
func TestResumeHold_ManualRun(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	m := e.start()
	for _, want := range []string{"pick_verification", "package_review", "queue_review"} {
		if got := e.record().HoldPoint; got != want {
			t.Fatalf("holdPoint = %q, want %q", got, want)
		}
		if want != "queue_review" {
			m = e.key(m, "enter")
		}
	}

	gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)
	m = e.key(e.history(e.fresh()), "enter")
	if m.State() != StateQueueReview || e.record().HoldPoint != "queue_review" {
		t.Fatalf("a manual run resumes on the screen it was held on, the queue review, got %v\n%s", m.State(), m.View())
	}
	if banner(m) != "" {
		t.Fatalf("a manual run has no pilot to pause:\n%s", m.View())
	}
	if e.sf.since(sfMark, "sgd", "source", "delta") != 1 || e.sf.since(sfMark, "data", "query") != 1 || e.outward(gitMark, sfMark, ghMark) != 0 {
		t.Fatalf("the delta and the queue query must be re-run and nothing else: %v", e.sf.calls[sfMark:])
	}

	m = e.key(m, "enter")
	if m.State() != StateSucceeded || e.record().HoldPoint != "succeeded" {
		t.Fatalf("the validation should end on the result screen, got %v (%q)", m.State(), e.record().HoldPoint)
	}
	m = e.key(m, "p")
	if rec := e.record(); rec.HoldPoint != "push_preparation" || rec.Pushed {
		t.Fatalf("the push confirmation is a hold of its own: %+v", rec)
	}
	m = e.key(m, "p")
	if rec := e.record(); rec.HoldPoint != "push_preparation" || !rec.Pushed {
		t.Fatalf("after the push the run waits for its PR: %+v", rec)
	}
	m = e.key(m, "g")
	m = e.key(m, "y")
	if rec := e.record(); rec.HoldPoint != "" || rec.PRUrl != holdPRURL {
		t.Fatalf("the hold point is cleared when the PR is created: %+v", rec)
	}
	if o := m.Outcome(); o.Status != StatusDelivered {
		t.Fatalf("status = %s, want delivered", o.Status)
	}
}

// TestResumeHold_EmptyPackageOverrideIsRestored: the override the user gave
// to an empty package survives the delta being generated again.
func TestResumeHold_EmptyPackageOverrideIsRestored(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	e.emptyPackage = true
	m := e.key(e.start(), "enter")
	if m.State() != StatePackageReview {
		t.Fatalf("expected the package review, got %v", m.State())
	}
	if blocked := e.key(m, "enter"); blocked.State() != StatePackageReview {
		t.Fatalf("an empty package must block, got %v", blocked.State())
	}
	m = e.key(m, "o")
	if rec := e.record(); rec.HoldPoint != "package_review" || !rec.EmptyOverride {
		t.Fatalf("the override must be recorded: %+v", rec)
	}

	m = e.key(e.history(e.fresh()), "enter")
	if m.State() != StatePackageReview {
		t.Fatalf("resumed on %v, want the package review", m.State())
	}
	if m = e.key(m, "enter"); m.State() != StateQueueReview {
		t.Fatalf("the restored override should let enter through, got %v\n%s", m.State(), m.View())
	}
}

// TestResumeHold_BranchGoneIsRefused: without its promotion branch a run
// cannot be rebuilt. The history says why and the record stays as it was.
func TestResumeHold_BranchGoneIsRefused(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	e.start()
	rec := e.record()
	before := e.runJSON(rec.RunID)
	gitRun(t, e.dir, "checkout", "main")
	gitRun(t, e.dir, "branch", "-D", holdBranch)

	gitMark := len(e.git.calls)
	m := e.key(e.history(e.fresh()), "enter")
	if m.State() != StateRunHistory {
		t.Fatalf("a refused resume stays on the history, got %v", m.State())
	}
	if v := m.View(); !strings.Contains(v, "no se puede reanudar") || !strings.Contains(v, holdBranch) {
		t.Fatalf("the history must say why the run cannot be resumed:\n%s", v)
	}
	if o := m.Outcome(); o.Status != StatusError || !strings.Contains(o.Error, holdBranch) {
		t.Fatalf("the outcome must carry the refusal: %+v", o)
	}
	if after := e.runJSON(rec.RunID); after != before {
		t.Fatalf("a refused resume must leave the record untouched:\n%s\n---\n%s", before, after)
	}
	if e.git.since(gitMark, "checkout") != 0 {
		t.Fatal("a refused resume must not check anything out")
	}
}

// TestResumeHold_MovedBranchIsRefused: a branch that got a commit after the
// run stopped is no longer what the run validated. The history says so, the
// outcome says it in English, and the record stays as it was.
func TestResumeHold_MovedBranchIsRefused(t *testing.T) {
	e := newHoldEnv(t, holdConfig(config.CheckpointPush))
	e.start()
	rec := e.record()
	if rec.HoldPoint != "succeeded" || rec.BranchHead != gitOutput(t, e.dir, "rev-parse", holdBranch) {
		t.Fatalf("the record of a held run carries the branch head: %+v", rec)
	}
	gitRun(t, e.dir, "commit", "--allow-empty", "-m", "added by hand")
	before := e.runJSON(rec.RunID)
	gitRun(t, e.dir, "checkout", "main")

	gitMark := len(e.git.calls)
	m := e.key(e.history(e.fresh()), "enter")
	if m.State() != StateRunHistory {
		t.Fatalf("a refused resume stays on the history, got %v", m.State())
	}
	if v := m.View(); !strings.Contains(v, "no se puede reanudar") || !strings.Contains(v, "cambió después de que este run se detuvo") {
		t.Fatalf("the history must say why the run cannot be resumed:\n%s", v)
	}
	want := "run " + rec.RunID + " no longer matches branch " + holdBranch +
		": the branch changed after this run stopped; start a new promotion"
	if o := m.Outcome(); o.Status != StatusError || o.Error != want {
		t.Fatalf("outcome error = %q (%s)\nwant %q", o.Error, o.Status, want)
	}
	if after := e.runJSON(rec.RunID); after != before {
		t.Fatalf("a refused resume must leave the record untouched:\n%s\n---\n%s", before, after)
	}
	if e.git.since(gitMark, "checkout") != 0 {
		t.Fatal("a refused resume must not check anything out")
	}
}

// TestResumeHold_UnreadableReportIsRefused: a result screen is rebuilt from
// the job's report; when Salesforce no longer has it the run is not resumed.
func TestResumeHold_UnreadableReportIsRefused(t *testing.T) {
	e := newHoldEnv(t, holdConfig(config.CheckpointPush))
	if m := e.start(); m.State() != StateSucceeded {
		t.Fatalf("expected the result screen, got %v", m.State())
	}
	rec := e.record()
	before := e.runJSON(rec.RunID)
	e.reportFails = true

	gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)
	m := e.key(e.history(e.fresh()), "enter")
	if m.State() != StateRunHistory {
		t.Fatalf("a refused resume stays on the history, got %v", m.State())
	}
	if v := m.View(); !strings.Contains(v, "no se puede reanudar") || !strings.Contains(v, holdJob) {
		t.Fatalf("the history must say why the run cannot be resumed:\n%s", v)
	}
	if after := e.runJSON(rec.RunID); after != before {
		t.Fatalf("a refused resume must leave the record untouched:\n%s\n---\n%s", before, after)
	}
	if e.outward(gitMark, sfMark, ghMark) != 0 {
		t.Fatal("a refused resume must have no outward effect")
	}

	// The refusal is not final: once the report can be read the run resumes.
	e.reportFails = false
	if m = e.key(m, "enter"); m.State() != StateSucceeded {
		t.Fatalf("the run should resume once its report is readable, got %v\n%s", m.State(), m.View())
	}
}

// TestResumeHold_CollisionCancelLeavesNoRecord: a collision the user cancels
// never became a run, so the history does not keep it.
func TestResumeHold_CollisionCancelLeavesNoRecord(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	gitRun(t, e.dir, "branch", holdBranch, "origin/UAT")
	m := e.start()
	if m.State() != StateBranchCollision || e.record().HoldPoint != "branch_collision" {
		t.Fatalf("expected a recorded collision, got %v", m.State())
	}
	m = e.key(m, "esc")
	if m.State() != StatePlanPreview {
		t.Fatalf("esc cancels back to the plan, got %v", m.State())
	}
	if recs, _ := e.store.List(); len(recs) != 0 {
		t.Fatalf("a cancelled collision must leave no run, got %+v", recs)
	}

	// Recreating instead keeps the collision's record as the run's own.
	m = e.key(m, "enter")
	id := e.record().RunID
	m = e.key(m, "d")
	if m.State() != StatePickVerification {
		t.Fatalf("recreate should run the picks, got %v\n%s", m.State(), m.View())
	}
	if rec := e.record(); rec.RunID != id || rec.HoldPoint != "pick_verification" {
		t.Fatalf("the recreated run keeps its record: %+v", rec)
	}
}

// heldModel is a model on state for a run whose record claims hold.
func heldModel(t *testing.T, state State, hold string) (Model, *runs.Writer) {
	t.Helper()
	w := runs.NewWriter(t.TempDir())
	rec := runs.Record{
		RunID: "PROJ-1-to-UAT-held", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX",
		JobID: "JOB1", Status: "InProgress", Commits: []string{"abc123"}, HoldPoint: hold, CreatedAt: time.Now(),
	}
	if err := w.Save(rec); err != nil {
		t.Fatal(err)
	}
	m := New(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.state = state
	m.runID = rec.RunID
	m.jobID = rec.JobID
	m.plan = git.DeploymentPlan{Ticket: "PROJ-1", TargetBranch: "UAT", SandboxAlias: "UAT_SBX", PromotionBranch: holdBranch}
	return m, w
}

// TestResumeHold_ClearedOnAbortAndCancel: a run that ended is not held.
func TestResumeHold_ClearedOnAbortAndCancel(t *testing.T) {
	t.Run("abort", func(t *testing.T) {
		m, w := heldModel(t, StateCherryPickConflict, "cherry_pick_conflict")
		m, _ = send(m, abortedMsg{})
		rec, err := w.Load(m.runID)
		if err != nil || m.State() != StateAborted || rec.HoldPoint != "" || rec.Phase != "aborted" {
			t.Fatalf("an aborted run must not be held: state %v rec %+v (err %v)", m.State(), rec, err)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		m, w := heldModel(t, StateCancelConfirm, "queue_review")
		m, _ = send(m, cancelDoneMsg{})
		rec, err := w.Load(m.runID)
		if err != nil || m.State() != StateCanceled || rec.HoldPoint != "" || rec.Status != "Canceled" {
			t.Fatalf("a canceled run must not be held: state %v rec %+v (err %v)", m.State(), rec, err)
		}
		h := historyModel([]runs.Record{rec})
		if strings.Contains(h.View(), "Enter reanudar") {
			t.Fatalf("a canceled run must not be offered:\n%s", h.View())
		}
	})
}

// TestResumeHold_OlderRecordsBehaveAsBefore: a run.json written before the
// hold fields existed resumes only as it always did.
func TestResumeHold_OlderRecordsBehaveAsBefore(t *testing.T) {
	storeDir := t.TempDir()
	write := func(id, body string) {
		dir := filepath.Join(storeDir, ".deploydeck", "runs", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("live", `{"schemaVersion":1,"runId":"live","ticket":"PROJ-1","target":"UAT","alias":"UAT_SBX","jobId":"JOB1","status":"InProgress","createdAt":"2026-07-02T10:00:00Z","updatedAt":"2026-07-02T10:00:00Z","commits":["aaa"],"pickTotal":1,"phase":"validating","auto":true}`)
	write("done", `{"schemaVersion":1,"runId":"done","ticket":"PROJ-2","target":"UAT","alias":"UAT_SBX","jobId":"JOB2","status":"Succeeded","createdAt":"2026-07-01T10:00:00Z","updatedAt":"2026-07-01T10:00:00Z","commits":["bbb"],"pickTotal":1,"phase":"done"}`)
	doneBefore, _ := os.ReadFile(filepath.Join(storeDir, ".deploydeck", "runs", "done", "run.json"))

	w := runs.NewWriter(storeDir)
	recs, err := w.List()
	if err != nil || len(recs) != 2 {
		t.Fatalf("List: %v %v", recs, err)
	}
	m := New(Deps{Dir: "/repo", Config: autoConfig(), Runs: w, SF: reportSF(t, "JOB1", "UAT_SBX", "InProgress")})
	m.state = StateRunHistory
	m.runs = recs

	// The finished run: enter does nothing, as before.
	done, _ := press(m, "down")
	if strings.Contains(done.View(), "Enter reanudar") || strings.Contains(done.View(), "En pausa:") {
		t.Fatalf("a finished older run must not be resumable:\n%s", done.View())
	}
	if nm, cmd := press(done, "enter"); cmd != nil || nm.State() != StateRunHistory {
		t.Fatalf("enter on a finished older run must be inert, got %v", nm.State())
	}
	if after, _ := os.ReadFile(filepath.Join(storeDir, ".deploydeck", "runs", "done", "run.json")); string(after) != string(doneBefore) {
		t.Fatalf("an older record must not be rewritten:\n%s", after)
	}

	// The run in flight: polling is re-attached and the pilot keeps running.
	live, cmd := press(m, "enter")
	if live.State() != StateValidationPolling || cmd == nil {
		t.Fatalf("an older run in flight re-attaches its polling, got %v", live.State())
	}
	if live.pilot.paused || !live.pilot.auto {
		t.Fatalf("a re-attached automatic run keeps advancing: %+v", live.pilot)
	}
	live, _ = send(live, succeededReport())
	if live.State() != StatePushPreparation {
		t.Fatalf("a re-attached automatic run pushes on its own, got %v", live.State())
	}
}

// TestResumeHold_StartupOfferIsUnchanged: only a run mid cherry-pick or with
// a validation in flight is offered at startup, never one that is just held.
func TestResumeHold_StartupOfferIsUnchanged(t *testing.T) {
	held := runs.Record{RunID: "held", Ticket: "PROJ-1", Target: "UAT", Phase: "done", HoldPoint: "package_review", CreatedAt: time.Now()}
	flying := runs.Record{RunID: "flying", Ticket: "PROJ-2", Target: "UAT", JobID: "JOB1", Status: "InProgress", HoldPoint: "queue_review", CreatedAt: time.Now().Add(-time.Hour)}

	m := New(Deps{Dir: "/repo", Config: testConfig()})
	m.state = StateMainMenu
	only, _ := send(m, resumeDetectMsg{state: git.RepoState{Clean: true}, records: []runs.Record{held}})
	if only.State() != StateMainMenu {
		t.Fatalf("a held run must not be offered at startup, got %v", only.State())
	}
	both, _ := send(m, resumeDetectMsg{state: git.RepoState{Clean: true}, records: []runs.Record{held, flying}})
	if both.State() != StateRunHistory || both.runsCursor != 1 {
		t.Fatalf("the run in flight is offered, preselected: state %v cursor %d", both.State(), both.runsCursor)
	}
}

// TestResumeRun_ByIDFromAFreshModel: what a command resuming a run by its id
// calls. It takes the same path as enter on the run's history row.
func TestResumeRun_ByIDFromAFreshModel(t *testing.T) {
	e := newHoldEnv(t, holdConfig(config.CheckpointPackage))
	e.start()
	rec := e.record()

	gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)
	m, cmd, err := e.fresh().ResumeRun(rec.RunID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if m.Waiting() {
		t.Fatal("a resume in flight is not waiting for a key")
	}
	m = settleCmds(t, m, cmd)
	if m.State() != StatePackageReview || m.ResumeErr() != nil || !m.Waiting() {
		t.Fatalf("resumed on %v (err %v), want the package review", m.State(), m.ResumeErr())
	}
	if o := m.Outcome(); o.Status != StatusHeld || o.RunID != rec.RunID || len(o.Commits) != 2 || o.Commits[0].Subject != "PROJ-1 add A" {
		t.Fatalf("outcome of the resumed run: %+v", o)
	}
	if e.outward(gitMark, sfMark, ghMark) != 0 {
		t.Fatal("resuming must have no outward effect")
	}

	// A refusal is reported by the model, not as a call error: it is only
	// known once the checks have run.
	gitRun(t, e.dir, "checkout", "main")
	gitRun(t, e.dir, "branch", "-D", holdBranch)
	m, cmd, err = e.fresh().ResumeRun(rec.RunID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	m = settleCmds(t, m, cmd)
	if m.ResumeErr() == nil || !strings.Contains(m.ResumeErr().Error(), holdBranch) || m.Outcome().Status != StatusError {
		t.Fatalf("a run without its branch must be refused: %v / %+v", m.ResumeErr(), m.Outcome())
	}

	// Errors of the call itself leave the model as it was.
	fresh := e.fresh()
	if _, _, err := fresh.ResumeRun("no-such-run"); err == nil {
		t.Fatal("an unknown run id must be an error")
	}
	if err := e.store.Save(runs.Record{RunID: "over", Ticket: "PROJ-9", Target: "UAT", JobID: "J9", Status: "Succeeded", Phase: "done"}); err != nil {
		t.Fatal(err)
	}
	if got, cmd, err := fresh.ResumeRun("over"); err == nil || cmd != nil || got.State() != StateMainMenu {
		t.Fatalf("a finished run is not resumable: err %v state %v", err, got.State())
	}
}

// TestResumeHold_QueueWithoutPermissionWaitsForEnter: outside a resume a
// queue the user may not read is skipped and the validation starts; a resume
// stops there instead, because it validates nothing before a key.
func TestResumeHold_QueueWithoutPermissionWaitsForEnter(t *testing.T) {
	m := queueLoading(t, autoConfig())
	m.pilot = pilot{auto: true, paused: true, hold: holdResumed}
	m.resume.toQueue = true
	m, cmd := send(m, queueDoneMsg{err: salesforce.ErrQueuePermission})
	if m.State() != StateQueueReview || len(drain(cmd)) != 0 {
		t.Fatalf("a resumed run must wait on the queue review, got %v", m.State())
	}
	if !strings.Contains(m.View(), "Enter inicia la validación") {
		t.Fatalf("the screen must say what enter does:\n%s", m.View())
	}
	if m, _ = press(m, "enter"); m.State() != StateValidationStart {
		t.Fatalf("enter starts the validation, got %v", m.State())
	}
}

// TestResumeHold_ReuseOverAnEarlierRunDropsTheCollisionRecord: when the
// reused branch already has a run, that run is extended as before and the
// record the collision created does not stay behind.
func TestResumeHold_ReuseOverAnEarlierRunDropsTheCollisionRecord(t *testing.T) {
	w := runs.NewWriter(t.TempDir())
	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prior := runs.Record{RunID: "PROJ-1-to-UAT-earlier", Ticket: "PROJ-1", Target: "UAT", Commits: []string{"aaa"}, PickTotal: 1, Phase: "done", CreatedAt: created}
	if err := w.Save(prior); err != nil {
		t.Fatal(err)
	}
	picked := discovered("bbb", "bbb", "PROJ-1 add B", false)

	m := planPreview(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.plan.SelectedCommits = []git.DiscoveredCommit{picked}
	m.runs = []runs.Record{prior}
	m, _ = press(m, "enter")
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	recs, _ := w.List()
	if m.State() != StateBranchCollision || len(recs) != 2 || recs[0].HoldPoint != "branch_collision" {
		t.Fatalf("the collision must be recorded next to the earlier run: %v %+v", m.State(), recs)
	}

	m, _ = send(m, reuseReadyMsg{ffResult: git.FFUpToDate, remaining: []git.DiscoveredCommit{picked}})
	recs, _ = w.List()
	if len(recs) != 1 || recs[0].RunID != prior.RunID || m.runID != prior.RunID {
		t.Fatalf("only the earlier run must remain, as this run's record: %+v (runID %q)", recs, m.runID)
	}
	got := recs[0]
	if strings.Join(got.Commits, ",") != "aaa,bbb" || len(got.CommitSubjects) != 2 || got.CommitSubjects[0] != "" ||
		got.CommitSubjects[1] != "PROJ-1 add B" || !got.Reused || got.HoldPoint != "" || !got.CreatedAt.Equal(created) {
		t.Fatalf("the earlier run must be extended in place: %+v", got)
	}
}

// TestResumeHold_ReuseKeepsWhereTheEarlierRunBegan: a session opened on the
// promotion branch a held run left checked out reuses that branch. The
// collision's record and the merged one say the run began where the earlier
// run did, not on the promotion branch; a record that never knew gets this
// launch's branch.
func TestResumeHold_ReuseKeepsWhereTheEarlierRunBegan(t *testing.T) {
	branch := git.RenderBranchName(testConfig().BranchFormat, "PROJ-1", "UAT")
	for _, tc := range []struct {
		name, earlier, session, want string
	}{
		{"session on the held run's branch", "main", branch, "main"},
		{"session on another branch", "main", "develop", "main"},
		{"earlier record without the branch", "", "develop", "develop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := runs.NewWriter(t.TempDir())
			prior := runs.Record{RunID: "PROJ-1-to-UAT-earlier", Ticket: "PROJ-1", Target: "UAT", Commits: []string{"aaa"}, PickTotal: 1,
				Phase: "done", HoldPoint: "pick_verification", OriginalBranch: tc.earlier, CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}
			if err := w.Save(prior); err != nil {
				t.Fatal(err)
			}
			picked := discovered("bbb", "bbb", "PROJ-1 add B", false)

			m := planPreview(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
			m.originalBranch = tc.session
			m.plan.SelectedCommits = []git.DiscoveredCommit{picked}
			m.runs = []runs.Record{prior}
			m, _ = press(m, "enter")
			m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
			if m.State() != StateBranchCollision {
				t.Fatalf("want the collision, got %v", m.State())
			}
			if tc.session == branch {
				collision, err := w.Load(m.runID)
				if err != nil || collision.OriginalBranch != tc.want {
					t.Fatalf("the collision's record starts on %q, want %q (err %v)", collision.OriginalBranch, tc.want, err)
				}
			}

			m, _ = send(m, reuseReadyMsg{ffResult: git.FFUpToDate, remaining: []git.DiscoveredCommit{picked}})
			recs, _ := w.List()
			if len(recs) != 1 || recs[0].RunID != prior.RunID || m.runID != prior.RunID {
				t.Fatalf("only the earlier run must remain: %+v (runID %q)", recs, m.runID)
			}
			if got := recs[0].OriginalBranch; got != tc.want {
				t.Fatalf("the merged record starts on %q, want %q", got, tc.want)
			}
		})
	}
}

// TestResumeHold_PushConfirmationPaysTheOwedComment: a run held on the push
// confirmation is rebuilt there, past the result screen whose key would have
// posted the validation comment. The push key posts it, once, and pushes.
func TestResumeHold_PushConfirmationPaysTheOwedComment(t *testing.T) {
	e := newHoldEnv(t, gated(flowConfig()))
	m := e.start()
	for _, k := range []string{"enter", "enter", "enter", "p"} {
		m = e.key(m, k)
	}
	if rec := e.record(); m.State() != StatePushPreparation || rec.HoldPoint != "push_preparation" || rec.Pushed {
		t.Fatalf("want the run held on the push confirmation, got %v: %+v", m.State(), rec)
	}

	// The PR appears between the two processes.
	e.openPR = true
	gitRun(t, e.dir, "checkout", "main")
	h := e.history(e.fresh())
	gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)
	m = e.key(h, "enter")
	if m.State() != StatePushPreparation || m.pushPhase != pushConfirm || e.record().HoldPoint != "push_preparation" {
		t.Fatalf("resumed on %v (push phase %v), want the push confirmation\n%s", m.State(), m.pushPhase, m.View())
	}
	if n := e.outward(gitMark, sfMark, ghMark); n != 0 {
		t.Fatalf("a resume must not push or comment before a key, got %d such calls", n)
	}

	m = e.key(m, "p")
	if pushes, comments := e.git.since(gitMark, "push"), e.gh.since(ghMark, "pr", "comment"); pushes != 1 || comments != 1 || !e.record().Pushed {
		t.Fatalf("p pushes and posts the owed comment once: %d push(es), %d comment(s)\n%s", pushes, comments, m.View())
	}
}

// TestResumeHold_ValidationCommentWaitsForAKey: on a gate-enabled target the
// result screen owes the PR its validation comment. A resume does not post
// it; the key that continues the run does, once.
func TestResumeHold_ValidationCommentWaitsForAKey(t *testing.T) {
	e := newHoldEnv(t, gated(flowConfig()))
	m := e.start()
	for i := 0; i < 3; i++ {
		m = e.key(m, "enter")
	}
	if m.State() != StateSucceeded {
		t.Fatalf("want the result screen, got %v", m.State())
	}
	if n := e.gh.since(0, "pr", "comment"); n != 0 {
		t.Fatalf("no PR exists yet: nothing to comment on, got %d comments", n)
	}

	// The PR appears between the two processes.
	e.openPR = true
	gitRun(t, e.dir, "checkout", "main")
	h := e.history(e.fresh())
	ghMark := len(e.gh.calls)
	m = e.key(h, "enter")
	if m.State() != StateSucceeded {
		t.Fatalf("resumed on %v, want the result screen", m.State())
	}
	if n := e.gh.since(ghMark, "pr", "comment"); n != 0 {
		t.Fatalf("a resume posted %d PR comment(s) before any key on the rebuilt screen", n)
	}
	// Messages that are not keys do not post it either.
	for _, msg := range []tea.Msg{tea.WindowSizeMsg{Width: 100, Height: 40}, spinnerTickMsg{}, pollTickMsg{}} {
		next, cmd := m.Update(msg)
		m = settleCmds(t, next.(Model), cmd)
	}
	if n := e.gh.since(ghMark, "pr", "comment"); n != 0 {
		t.Fatalf("a message that is not a key posted %d PR comment(s)", n)
	}

	m = e.key(m, "p")
	if m.State() != StatePushPreparation || e.gh.since(ghMark, "pr", "comment") != 1 {
		t.Fatalf("continuing posts the comment once: state %v, comments %d", m.State(), e.gh.since(ghMark, "pr", "comment"))
	}
	m = e.key(m, "esc")
	m = e.key(m, "p")
	if n := e.gh.since(ghMark, "pr", "comment"); n != 1 {
		t.Fatalf("the comment is owed once, got %d", n)
	}
}

// TestResumeHold_LeftoverCollisionRecordIsNotAnEarlierRun: a session that
// quit on a collision leaves its record. A later collision for the same
// branch replaces it, and a reuse still extends the branch's real run.
func TestResumeHold_LeftoverCollisionRecordIsNotAnEarlierRun(t *testing.T) {
	w := runs.NewWriter(t.TempDir())
	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prior := runs.Record{RunID: "PROJ-1-to-UAT-earlier", Ticket: "PROJ-1", Target: "UAT", JobID: "J0", Status: "Succeeded", Commits: []string{"aaa"}, PickTotal: 1, Phase: "done", CreatedAt: created}
	if err := w.Save(prior); err != nil {
		t.Fatal(err)
	}
	picked := discovered("bbb", "bbb", "PROJ-1 add B", false)
	clk := &fakeClock{t: time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)}
	deps := Deps{Dir: "/repo", Config: testConfig(), Runs: w, Now: clk.now}

	// Session 1 quits on the collision.
	m := planPreview(deps)
	m.plan.SelectedCommits = []git.DiscoveredCommit{picked}
	m.runs = []runs.Record{prior}
	m, _ = press(m, "enter")
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	press(m, "q")
	recs, _ := w.List()
	if len(recs) != 2 || recs[0].HoldPoint != "branch_collision" {
		t.Fatalf("session 1 leaves its collision record: %+v", recs)
	}
	leftover := recs[0].RunID

	// Session 2 collides again, later.
	clk.advance(time.Hour)
	m2 := planPreview(deps)
	m2.plan.SelectedCommits = []git.DiscoveredCommit{picked}
	m2.runs, _ = w.List()
	m2, _ = press(m2, "enter")
	m2, _ = send(m2, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	recs, _ = w.List()
	if len(recs) != 2 || recs[0].HoldPoint != "branch_collision" || recs[0].RunID == leftover || recs[1].RunID != prior.RunID {
		t.Fatalf("the new collision must replace the leftover one: %+v", recs)
	}

	m2, _ = send(m2, reuseReadyMsg{ffResult: git.FFUpToDate, remaining: []git.DiscoveredCommit{picked}})
	recs, _ = w.List()
	if m2.runID != prior.RunID || len(recs) != 1 || recs[0].RunID != prior.RunID {
		t.Fatalf("the reuse must extend the earlier validated run and leave no collision record: runID %q, %+v", m2.runID, recs)
	}
	if got := strings.Join(recs[0].Commits, ","); got != "aaa,bbb" {
		t.Fatalf("commits = %s, want aaa,bbb with no duplicate", got)
	}
}

// TestResumeHold_ReuseWithNothingNewKeepsACompleteRecord: a reuse that finds
// every commit already on a branch no run built still is a run. Its record
// has a phase and, once delivered through the PR that was already open, the
// PR URL.
func TestResumeHold_ReuseWithNothingNewKeepsACompleteRecord(t *testing.T) {
	w := runs.NewWriter(t.TempDir())
	m := planPreview(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.plan.SelectedCommits = []git.DiscoveredCommit{discovered("aaa", "aaa", "PROJ-1 add A", false)}
	m, _ = press(m, "enter")
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	collision := m.runID
	m, _ = send(m, reuseReadyMsg{ffResult: git.FFUpToDate})
	if m.State() != StatePushPreparation {
		t.Fatalf("nothing new goes to the push confirmation, got %v", m.State())
	}
	rec, err := w.Load(m.runID)
	if err != nil || m.runID != collision || collision == "" {
		t.Fatalf("the run keeps the record its collision created: runID %q, was %q, err %v", m.runID, collision, err)
	}
	if rec.Phase != "done" || !rec.Reused || rec.HoldPoint != "push_preparation" {
		t.Fatalf("the record of a reuse with nothing new: %+v", rec)
	}

	m, _ = press(m, "p")
	m, _ = send(m, pushDoneMsg{})
	m, _ = send(m, prepDoneMsg{auth: github.AuthAuthenticated, prOpen: true, prURL: holdPRURL})
	rec, _ = w.Load(m.runID)
	if rec.PRUrl != holdPRURL || rec.HoldPoint != "" || rec.Phase != "done" || !rec.Pushed {
		t.Fatalf("delivered through the open PR, the record carries its URL: %+v", rec)
	}
	if v := historyModel([]runs.Record{rec}).View(); !strings.Contains(v, "completado") || strings.Contains(v, "Enter reanudar") {
		t.Fatalf("the history shows a finished run:\n%s", v)
	}
}

// TestResumeHold_ReuseWithNothingNewExtendsTheEarlierRun: the complete branch
// a reuse finds is the branch of an earlier run. That run is the one that
// goes on: the collision's record is dropped, the earlier one waits on the
// push confirmation as a run that validated nothing, and is delivered once.
func TestResumeHold_ReuseWithNothingNewExtendsTheEarlierRun(t *testing.T) {
	w := runs.NewWriter(t.TempDir())
	created := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	prior := runs.Record{RunID: "PROJ-1-to-UAT-earlier", Ticket: "PROJ-1", Target: "UAT", JobID: "J0", Status: "Succeeded",
		Commits: []string{"aaa"}, PickTotal: 1, Phase: "done", HoldPoint: "succeeded", BranchHead: "h0", OriginalBranch: "main", CreatedAt: created}
	if err := w.Save(prior); err != nil {
		t.Fatal(err)
	}
	m := planPreview(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.plan.SelectedCommits = []git.DiscoveredCommit{discovered("aaa", "aaa", "PROJ-1 add A", false)}
	m.runs = []runs.Record{prior}
	m, _ = press(m, "enter")
	m, _ = send(m, branchCreatedMsg{err: git.ErrPromotionBranchExists})
	if recs, _ := w.List(); m.State() != StateBranchCollision || len(recs) != 2 {
		t.Fatalf("the collision must be recorded next to the earlier run: %v %+v", m.State(), recs)
	}

	m, _ = send(m, reuseReadyMsg{ffResult: git.FFUpToDate})

	recs, _ := w.List()
	if m.State() != StatePushPreparation || len(recs) != 1 || recs[0].RunID != prior.RunID || m.runID != prior.RunID {
		t.Fatalf("only the earlier run must remain, as this run's record: %v %+v (runID %q)", m.State(), recs, m.runID)
	}
	got := recs[0]
	if got.HoldPoint != "push_preparation" || got.Blocker != blockerNotValidated || !got.Reused || got.JobID != "J0" ||
		got.Phase != "done" || got.OriginalBranch != "main" || strings.Join(got.Commits, ",") != "aaa" || !got.CreatedAt.Equal(created) {
		t.Fatalf("the earlier run waits on the push confirmation, unvalidated: %+v", got)
	}
	// Its earlier job is not this run's validation, in this process or in
	// the next one.
	if o := m.Outcome(); o.HoldReason != holdNotValidated || !reflect.DeepEqual(o.Requires, []string{FlagAllowUnvalidated}) {
		t.Fatalf("outcome = %+v", o)
	}
	if resumeStepOf(got) != resumeByPushConfirm {
		t.Fatalf("the run is rebuilt on its push confirmation without its earlier report, got step %v", resumeStepOf(got))
	}

	m, _ = press(m, "p")
	m, _ = send(m, pushDoneMsg{})
	m, _ = send(m, prepDoneMsg{auth: github.AuthAuthenticated, prOpen: true, prURL: holdPRURL})
	recs, _ = w.List()
	if len(recs) != 1 || recs[0].PRUrl != holdPRURL || recs[0].HoldPoint != "" || recs[0].Blocker != "" || !recs[0].Pushed {
		t.Fatalf("delivered, the earlier run is held no longer: %+v", recs)
	}
	if isHeldResumable(recs[0]) || isResumable(recs[0], git.RepoState{}) {
		t.Fatalf("a delivered run cannot be resumed and delivered again: %+v", recs[0])
	}
}

// inFlight is the run of e stopped on its queue review, turned into what a
// process killed during the validation leaves: a job that has not finished.
func (e *holdEnv) inFlight() runs.Record {
	e.t.Helper()
	if m := e.start(); m.State() != StateQueueReview {
		e.t.Fatalf("setup: want the run on its queue review, got %v", m.State())
	}
	rec := e.record()
	rec.JobID, rec.Status, rec.Phase = holdJob, "InProgress", "validating"
	if err := e.store.Save(rec); err != nil {
		e.t.Fatal(err)
	}
	return rec
}

// offered is a new process on the startup offer of the run in flight.
func (e *holdEnv) offered() Model {
	e.t.Helper()
	m := New(e.deps())
	m = settleCmds(e.t, m, m.Init())
	next, cmd := m.Update(prereqDoneMsg{})
	m = settleCmds(e.t, next.(Model), cmd)
	if m.State() != StateRunHistory {
		e.t.Fatalf("a run in flight is offered at startup, got %v", m.State())
	}
	return m
}

// TestResumeHold_JobInFlight: a run resumed by its job. In the TUI an
// automatic run goes on by itself once the validation succeeds, as it always
// did; resumed by a command it stops on the result, pilot paused, and owes
// the validation comment until a decision.
func TestResumeHold_JobInFlight(t *testing.T) {
	t.Run("the TUI keeps advancing", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig(config.CheckpointQueue))
		rec := e.inFlight()
		gitMark := len(e.git.calls)

		m := e.key(e.offered(), "enter")

		if o := m.Outcome(); o.Status != StatusDelivered || o.PRURL != holdPRURL || o.RunID != rec.RunID {
			t.Fatalf("a resumed automatic run pushes and opens its PR on its own: %+v", o)
		}
		if pushes, prs := e.git.since(gitMark, "push"), e.gh.since(0, "pr", "create"); pushes != 1 || prs != 1 {
			t.Fatalf("pushes %d, PRs %d, want one of each", pushes, prs)
		}
	})

	t.Run("a command waits on the result", func(t *testing.T) {
		e := newHoldEnv(t, gated(holdConfig(config.CheckpointQueue)))
		rec := e.inFlight()
		e.openPR = true
		gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)

		m, cmd, err := e.offered().ResumeRun(rec.RunID)
		if err != nil {
			t.Fatalf("ResumeRun: %v", err)
		}
		m = settleCmds(t, m, cmd)

		if m.State() != StateSucceeded || !m.Waiting() {
			t.Fatalf("resumed on %v, want the result screen", m.State())
		}
		o := m.Outcome()
		if o.Status != StatusHeld || o.HoldReason != holdResumed || !reflect.DeepEqual(o.AllowedActions, []string{ActionContinue}) {
			t.Fatalf("outcome = %+v", o)
		}
		if n := e.outward(gitMark, sfMark, ghMark); n != 0 {
			t.Fatalf("a resume by job reached outside %d time(s) before any decision", n)
		}
		for _, msg := range []tea.Msg{tea.WindowSizeMsg{Width: 100, Height: 40}, spinnerTickMsg{}, pollTickMsg{}} {
			next, cmd := m.Update(msg)
			m = settleCmds(t, next.(Model), cmd)
		}
		if n := e.outward(gitMark, sfMark, ghMark); n != 0 || m.State() != StateSucceeded {
			t.Fatalf("a message that is not a key moved the run (%v, %d effect(s))", m.State(), n)
		}

		m, err = e.act(m, ActionContinue, false)
		if err != nil {
			t.Fatalf("continue: %v", err)
		}
		// The fake PR never shows a comment, so the one the PR creation
		// owes is posted too: what counts is that the first one waited.
		if o := m.Outcome(); o.Status != StatusDelivered || e.git.since(gitMark, "push") != 1 || e.gh.since(ghMark, "pr", "comment") == 0 {
			t.Fatalf("continue delivers and posts the owed comment: %+v (pushes %d, comments %d)",
				o, e.git.since(gitMark, "push"), e.gh.since(ghMark, "pr", "comment"))
		}
	})

	t.Run("a moved branch is refused", func(t *testing.T) {
		e := newHoldEnv(t, holdConfig(config.CheckpointQueue))
		rec := e.inFlight()
		gitRun(t, e.dir, "commit", "--allow-empty", "-m", "added by hand")
		before := e.runJSON(rec.RunID)
		gitMark, sfMark, ghMark := len(e.git.calls), len(e.sf.calls), len(e.gh.calls)

		m := e.key(e.offered(), "enter")

		if m.State() != StateRunHistory {
			t.Fatalf("a refused resume stays on the history, got %v", m.State())
		}
		if v := m.View(); !strings.Contains(v, "no se puede reanudar") || !strings.Contains(v, "cambió después de que este run se detuvo") {
			t.Fatalf("the history must say why the run cannot be resumed:\n%s", v)
		}
		want := "run " + rec.RunID + " no longer matches branch " + holdBranch +
			": the branch changed after this run stopped; start a new promotion"
		if o := m.Outcome(); o.Status != StatusError || o.Error != want {
			t.Fatalf("outcome error = %q (%s)\nwant %q", o.Error, o.Status, want)
		}
		if n := e.outward(gitMark, sfMark, ghMark) + e.sf.since(sfMark, "project", "deploy", "report"); n != 0 {
			t.Fatalf("a refused resume reads no report and sends nothing, got %d", n)
		}
		if after := e.runJSON(rec.RunID); after != before {
			t.Fatalf("a refused resume must leave the record untouched:\n%s\n---\n%s", before, after)
		}
	})
}

// TestResumeHold_RecreateFromTheBranchAHeldRunLeft: a session opened on the
// promotion branch a held run left checked out recreates that branch. The
// delete needs the repository off it: it goes back where the held run began.
func TestResumeHold_RecreateFromTheBranchAHeldRunLeft(t *testing.T) {
	e := newHoldEnv(t, holdConfig(config.CheckpointVerification))
	if m := e.start(); m.State() != StatePickVerification || gitOutput(t, e.dir, "rev-parse", "--abbrev-ref", "HEAD") != holdBranch {
		t.Fatalf("setup: a held run leaves the repository on its branch, got %v", m.State())
	}
	m := e.start()
	if m.State() != StateBranchCollision {
		t.Fatalf("want the collision, got %v", m.State())
	}
	gitMark := len(e.git.calls)

	m = e.key(m, "d")

	if m.State() != StatePickVerification {
		t.Fatalf("recreate must go on to the verification, got %v: %s", m.State(), m.Outcome().Error)
	}
	if e.git.since(gitMark, "checkout", "main") != 1 || gitOutput(t, e.dir, "rev-parse", "--abbrev-ref", "HEAD") != holdBranch {
		t.Fatalf("the branch is left for main, deleted and created again")
	}
}

// TestResumeHold_PushBlockerIsRebuilt: a push or a PR creation that failed
// in another process is not on the rebuilt screen. The record keeps it, and
// a resume that decides nothing leaves the record as it is.
func TestResumeHold_PushBlockerIsRebuilt(t *testing.T) {
	e := newHoldEnv(t, holdConfig())
	e.pushFails = true
	m := e.start()
	requirePause(t, m, holdPushFailed)
	rec := e.record()
	if rec.HoldPoint != "push_preparation" || rec.Blocker != blockerPushFailed {
		t.Fatalf("the record keeps the failed push: %+v", rec)
	}
	before := e.runJSON(rec.RunID)

	m = e.key(e.history(e.fresh()), "enter")
	if o := m.Outcome(); o.Screen != "push_preparation" || o.HoldReason != holdPushFailed || o.Requires != nil {
		t.Fatalf("outcome of the resumed run: %+v", o)
	}
	if after := e.runJSON(rec.RunID); after != before {
		t.Fatalf("a resume must leave the record untouched:\n%s\n---\n%s", before, after)
	}

	// The retry succeeds: the blocker goes with the failure.
	e.pushFails = false
	m = e.key(m, "p")
	if o := m.Outcome(); o.Status != StatusDelivered {
		t.Fatalf("the retried push carries the run to its PR: %+v", o)
	}
	if rec := e.record(); rec.Blocker != "" || rec.HoldPoint != "" {
		t.Fatalf("a delivered run keeps no blocker: %+v", rec)
	}
}

// TestResumeHold_OlderResumePathsKeepTheHoldFields: a run resumed by its
// live cherry-pick or by its job in flight keeps what its record stored for a
// rebuild; the next hold write does not wipe it.
func TestResumeHold_OlderResumePathsKeepTheHoldFields(t *testing.T) {
	base := runs.Record{
		RunID: "PROJ-1-to-UAT-x", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", Commits: []string{"aaa"}, PickTotal: 1,
		HoldPoint: "queue_review", Reused: true, Pushed: true, EmptyOverride: true,
		PackageXMLPath: "pkg/package.xml", DestructiveChangesPath: "pkg/destructiveChanges.xml",
		Auto: true, PRUrl: "https://x/pull/1", CreatedAt: time.Now(),
	}
	check := func(t *testing.T, w *runs.Writer, wantHold string) {
		t.Helper()
		got, err := w.Load(base.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if got.HoldPoint != wantHold {
			t.Fatalf("holdPoint = %q, want %q", got.HoldPoint, wantHold)
		}
		if !got.Reused || !got.Pushed || !got.EmptyOverride || got.PackageXMLPath != base.PackageXMLPath ||
			got.DestructiveChangesPath != base.DestructiveChangesPath {
			t.Fatalf("reused, pushed, the override or the delta paths were lost: %+v", got)
		}
		if !got.Auto || got.PRUrl != base.PRUrl || len(got.Commits) != 1 {
			t.Fatalf("the rest of the record changed: %+v", got)
		}
	}

	t.Run("job in flight", func(t *testing.T) {
		w := runs.NewWriter(t.TempDir())
		rec := base
		rec.JobID, rec.Status, rec.Phase = "JOB1", "InProgress", "validating"
		if err := w.Save(rec); err != nil {
			t.Fatal(err)
		}
		m := New(Deps{Dir: "/repo", Config: testConfig(), Runs: w, SF: reportSF(t, "JOB1", "UAT_SBX", "InProgress")})
		m.state = StateRunHistory
		m.runs = []runs.Record{rec}
		m, _ = press(m, "enter")
		if m.State() != StateValidationPolling {
			t.Fatalf("want polling, got %v", m.State())
		}
		m, _ = send(m, succeededReport())
		if m.State() != StateSucceeded {
			t.Fatalf("want the result screen, got %v", m.State())
		}
		check(t, w, "succeeded")
		if got, _ := w.Load(rec.RunID); got.JobID != "JOB1" {
			t.Fatalf("job id lost: %+v", got)
		}
	})

	t.Run("conflict", func(t *testing.T) {
		w := runs.NewWriter(t.TempDir())
		rec := base
		rec.Phase, rec.HoldPoint = "git-conflict", "cherry_pick_conflict"
		if err := w.Save(rec); err != nil {
			t.Fatal(err)
		}
		m := New(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
		m.state = StateRunHistory
		m.repoState = git.RepoState{InProgress: true, CurrentSHA: "aaa"}
		m.runs = []runs.Record{rec}
		m, _ = press(m, "enter")
		if m.State() != StateCherryPickConflict {
			t.Fatalf("want the conflict, got %v", m.State())
		}
		// Resolved outside; the verification comes back.
		m, _ = send(m, repoStateMsg{state: git.RepoState{Clean: true}})
		m, _ = send(m, verifyDoneMsg{})
		if m.State() != StatePickVerification {
			t.Fatalf("want the verification, got %v", m.State())
		}
		check(t, w, "pick_verification")
	})
}

// TestResumeHold_UncommittedChangesRefuseACheckout: a resume that has to
// switch branches would carry the user's uncommitted work onto the promotion
// branch, so it is refused while tracked files have changes.
func TestResumeHold_UncommittedChangesRefuseACheckout(t *testing.T) {
	head := func(e *holdEnv) string { return gitOutput(t, e.dir, "rev-parse", "--abbrev-ref", "HEAD") }
	for _, tc := range []struct {
		name, file string
		staged     bool
		// reason is what the history says; empty when git's own refusal is shown.
		reason string
	}{
		// base.txt is the same on both branches: git would switch and carry it.
		{"an edit git would carry over", "base.txt", false, "cambios sin confirmar"},
		{"a staged new file", "new.cls", true, "cambios sin confirmar"},
		// a.cls only exists on the promotion branch: git refuses to overwrite
		// the untracked copy.
		{"an untracked file the branch would overwrite", "a.cls", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHoldEnv(t, flowConfig())
			e.start()
			rec := e.record()
			before := e.runJSON(rec.RunID)
			gitRun(t, e.dir, "checkout", "main")
			writeFile(t, e.dir, tc.file, "user edit\n")
			if tc.staged {
				gitRun(t, e.dir, "add", tc.file)
			}

			gitMark := len(e.git.calls)
			m := e.key(e.history(e.fresh()), "enter")
			if m.State() != StateRunHistory || m.ResumeErr() == nil {
				t.Fatalf("the resume must be refused, got %v (err %v) on %s", m.State(), m.ResumeErr(), head(e))
			}
			if !strings.Contains(m.View(), tc.reason) {
				t.Fatalf("the history must say why:\n%s", m.View())
			}
			if tc.reason != "" && e.git.since(gitMark, "checkout") != 0 {
				t.Fatal("a resume refused for uncommitted changes must not try a checkout")
			}
			if head(e) != "main" {
				t.Fatalf("a refused resume must not switch branches, HEAD is %s", head(e))
			}
			if e.runJSON(rec.RunID) != before {
				t.Fatal("a refused resume must leave the record untouched")
			}
		})
	}

	t.Run("no checkout needed", func(t *testing.T) {
		e := newHoldEnv(t, flowConfig())
		e.start()
		// Still on the promotion branch, with work in progress on it.
		writeFile(t, e.dir, "base.txt", "base\nuser edit\n")
		m := e.key(e.history(e.fresh()), "enter")
		if m.State() != StatePickVerification || m.ResumeErr() != nil {
			t.Fatalf("already on its branch the run resumes, got %v (err %v)", m.State(), m.ResumeErr())
		}
	})

	t.Run("untracked files do not count", func(t *testing.T) {
		e := newHoldEnv(t, flowConfig())
		e.start()
		gitRun(t, e.dir, "checkout", "main")
		writeFile(t, e.dir, "notes.txt", "mine\n")
		m := e.key(e.history(e.fresh()), "enter")
		if m.State() != StatePickVerification || head(e) != holdBranch {
			t.Fatalf("untracked files must not refuse a resume, got %v on %s (err %v)", m.State(), head(e), m.ResumeErr())
		}
	})
}

// TestResumeHold_MidCherryPickIsRefused: with a cherry-pick of another run in
// progress nothing is checked, nothing is restored and no command runs.
func TestResumeHold_MidCherryPickIsRefused(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	rec := runs.Record{RunID: "PROJ-1-to-UAT-x", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", Phase: "done", Commits: []string{"aaa"}, HoldPoint: "package_review", CreatedAt: time.Now()}
	if err := w.Save(rec); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(base, ".deploydeck", "runs", rec.RunID, "run.json")
	before, _ := os.ReadFile(p)
	m := New(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.state = StateRunHistory
	m.runs = []runs.Record{rec}
	m.repoState = git.RepoState{InProgress: true, CurrentSHA: "zzz"}
	m, cmd := press(m, "enter")
	after, _ := os.ReadFile(p)
	if m.State() != StateRunHistory || m.ResumeErr() == nil || cmd != nil || string(before) != string(after) || m.runID != "" {
		t.Fatalf("mid cherry-pick must refuse untouched: state %v err %v cmd %v runID %q", m.State(), m.ResumeErr(), cmd != nil, m.runID)
	}
	if !strings.Contains(m.View(), "cherry-pick en curso") {
		t.Fatalf("the history must say why:\n%s", m.View())
	}
}

// TestResumeHold_PendingResumeIgnoresKeys: while a resume is being checked the
// history takes no key, so the user cannot leave it and have HEAD move behind
// their back. ctrl+c still interrupts.
func TestResumeHold_PendingResumeIgnoresKeys(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	e.start()
	gitRun(t, e.dir, "checkout", "main")
	pending, cmd := press(e.history(e.fresh()), "enter")
	if pending.Waiting() || !strings.Contains(pending.View(), "Reanudando") {
		t.Fatalf("the resume should be pending:\n%s", pending.View())
	}
	if v := pending.View(); !strings.Contains(v, "ctrl+c") || strings.Contains(v, "Esc volver") || strings.Contains(v, "? ayuda") {
		t.Fatalf("a pending resume only offers ctrl+c:\n%s", v)
	}
	for _, k := range []string{"esc", "q", "enter", "down", "up", "d", "r", "x", "?"} {
		next, kc := press(pending, k)
		if kc != nil || next.State() != StateRunHistory || next.View() != pending.View() {
			t.Fatalf("%q must be ignored while the resume is pending: state %v cmd %v", k, next.State(), kc != nil)
		}
	}
	if _, quit := press(pending, "ctrl+c"); !isQuit(quit) {
		t.Fatal("ctrl+c must still interrupt")
	}

	m := settleCmds(t, pending, cmd)
	if m.State() != StatePickVerification || gitOutput(t, e.dir, "rev-parse", "--abbrev-ref", "HEAD") != holdBranch {
		t.Fatalf("the resume completes on its screen, got %v", m.State())
	}
}

// TestResumeHold_WhichRecordsAreOffered: a held promotion or re-promotion is
// resumable; a standalone run and a delivered one are not.
func TestResumeHold_WhichRecordsAreOffered(t *testing.T) {
	offered := func(rec runs.Record) bool {
		return strings.Contains(historyModel([]runs.Record{rec}).View(), "Enter reanudar")
	}
	rec := runs.Record{RunID: "r", Ticket: "PROJ-1", Target: "UAT", Phase: "done", HoldPoint: "package_review", CreatedAt: time.Now()}
	if !offered(rec) {
		t.Error("a held promotion must be resumable")
	}
	rePromotion := rec
	rePromotion.SourceRunID = "earlier"
	if !offered(rePromotion) {
		t.Error("a held re-promotion must be resumable")
	}
	for _, mode := range []string{"delta", "validate"} {
		r := rec
		r.Mode = mode
		if offered(r) {
			t.Errorf("mode %s must not be resumable", mode)
		}
	}
	delivered := rec
	delivered.HoldPoint, delivered.PRUrl = "", "https://x/pull/1"
	if offered(delivered) {
		t.Error("a delivered run must not be resumable")
	}
	// The hold point is what decides, whatever else the record carries.
	inconsistent := delivered
	inconsistent.HoldPoint, inconsistent.Pushed = "push_preparation", true
	if !offered(inconsistent) {
		t.Error("a record that names a hold point is resumable")
	}
}

// TestResumeHold_ResumedCollisionCancelled: cancelling a collision that was
// resumed drops its record like cancelling a live one, and the screens the
// user steps back through afterwards work without a run.
func TestResumeHold_ResumedCollisionCancelled(t *testing.T) {
	e := newHoldEnv(t, flowConfig())
	gitRun(t, e.dir, "branch", holdBranch, "origin/UAT")
	e.start()
	m := e.key(e.history(e.fresh()), "enter")
	if m.State() != StateBranchCollision {
		t.Fatalf("want the collision, got %v", m.State())
	}
	m = e.key(m, "esc")
	if recs, _ := e.store.List(); m.State() != StatePlanPreview || len(recs) != 0 || m.Outcome().RunID != "" {
		t.Fatalf("esc cancels to the plan and leaves no run: %v %+v", m.State(), recs)
	}
	if v := m.View(); !strings.Contains(v, "PROJ-1") || !strings.Contains(v, holdBranch) {
		t.Fatalf("the plan of the resumed run is still shown:\n%s", v)
	}
	for _, want := range []State{StateTargetSelection, StateCommitSelection} {
		m = e.key(m, "esc")
		if m.State() != want || m.View() == "" {
			t.Fatalf("esc should step back to %v, got %v", want, m.State())
		}
	}
}

// TestResumeHold_FailedQueueOnAResumedRun: the queue query of a rebuild fails.
// Nothing is validated; the run waits on the queue with the failure as the
// reason, as an automatic run does outside a resume.
func TestResumeHold_FailedQueueOnAResumedRun(t *testing.T) {
	m := queueLoading(t, autoConfig())
	m.pilot = pilot{auto: true, paused: true, hold: holdResumed}
	m.resume.toQueue = true
	m, cmd := send(m, queueDoneMsg{err: errors.New("boom")})
	if m.State() != StateQueueReview || len(drain(cmd)) != 0 || m.resume.toQueue {
		t.Fatalf("a failed queue query must wait on the queue review, got %v", m.State())
	}
	requirePause(t, m, holdQueueFailed)
	for _, msg := range []tea.Msg{spinnerTickMsg{}, pollTickMsg{}, tea.WindowSizeMsg{Width: 100, Height: 40}} {
		if m, _ = send(m, msg); m.State() != StateQueueReview {
			t.Fatalf("a message that is not a key moved the run to %v", m.State())
		}
	}
}

// TestResumeHold_PilotHonoursRecordAndConfig: the pilot of a resumed run is
// automatic only when the record and today's configuration both say so, and
// then it is paused. No message that is not a key moves the run.
func TestResumeHold_PilotHonoursRecordAndConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		recAuto bool
		source  string
		cfg     config.Config
		want    pilot
	}{
		{"auto rec, auto cfg", true, "", autoConfig(), pilot{auto: true, paused: true, hold: holdResumed}},
		{"auto rec, manual cfg", true, "", testConfig(), pilot{}},
		{"manual rec, auto cfg", false, "", autoConfig(), pilot{}},
		// A re-promotion is never automatic, whatever its record claims.
		{"re-promotion, auto cfg", true, "PROJ-1-to-INT-earlier", autoConfig(), pilot{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := runs.Record{RunID: "x", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", JobID: "JOB1", Status: "Succeeded", Phase: "done",
				Commits: []string{"aaa"}, HoldPoint: "succeeded", Auto: tc.recAuto, SourceRunID: tc.source, CreatedAt: time.Now()}
			m := New(Deps{Dir: "/repo", Config: tc.cfg, SF: reportSF(t, "JOB1", "UAT_SBX", "Succeeded")})
			m.state = StateRunHistory
			m.runs = []runs.Record{rec}
			next, cmd := press(m, "enter")
			m = settleCmds(t, next, cmd)
			if m.State() != StateSucceeded || m.pilot != tc.want {
				t.Fatalf("state=%v pilot=%+v want %+v", m.State(), m.pilot, tc.want)
			}
			if m.sourceRunID != tc.source {
				t.Fatalf("sourceRunID = %q, want %q", m.sourceRunID, tc.source)
			}
			for _, msg := range []tea.Msg{spinnerTickMsg{}, pollTickMsg{}, tickMsg{}, succeededReport(), queueDoneMsg{}} {
				m, _ = send(m, msg)
			}
			if m.State() != StateSucceeded {
				t.Fatalf("a non-key message moved the resumed run to %v", m.State())
			}
			// The key continues it; only an automatic run goes on by itself.
			m, _ = press(m, "p")
			wantPhase := pushConfirm
			if tc.want.auto {
				wantPhase = pushPushing
			}
			if m.State() != StatePushPreparation || m.pushPhase != wantPhase {
				t.Fatalf("p: state %v phase %v, want push phase %v", m.State(), m.pushPhase, wantPhase)
			}
		})
	}
}

// TestResumeHold_FailedHoldWriteIsRetried: a hold that could not be written
// is written by the next message, not forgotten.
func TestResumeHold_FailedHoldWriteIsRetried(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	storeDir := t.TempDir()
	w := runs.NewWriter(storeDir)
	rec := runs.Record{RunID: "PROJ-1-to-UAT-held", Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", Commits: []string{"abc123"}, Phase: "done", CreatedAt: time.Now()}
	if err := w.Save(rec); err != nil {
		t.Fatal(err)
	}
	m := New(Deps{Dir: "/repo", Config: testConfig(), Runs: w})
	m.state = StatePackageReview
	m.runID = rec.RunID
	m.plan = git.DeploymentPlan{Ticket: "PROJ-1", TargetBranch: "UAT", SandboxAlias: "UAT_SBX", PromotionBranch: holdBranch}

	path := filepath.Join(storeDir, ".deploydeck", "runs", rec.RunID, "run.json")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	m, _ = send(m, tea.WindowSizeMsg{Width: 100, Height: 40})
	if got, _ := w.Load(rec.RunID); got.HoldPoint != "" {
		t.Fatalf("the write was meant to fail, got hold %q", got.HoldPoint)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ = send(m, tea.WindowSizeMsg{Width: 101, Height: 40})
	if got, _ := w.Load(rec.RunID); got.HoldPoint != "package_review" {
		t.Fatalf("the hold must be written once the record is writable again, got %q", got.HoldPoint)
	}
}
