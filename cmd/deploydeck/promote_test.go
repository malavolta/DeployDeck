package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

const (
	agentConfigYAML = `branches:
  uat: UAT
  qa: QA
sandboxes:
  UAT:
    alias: UAT_SBX
    testLevel: RunLocalTests
  QA:
    alias: QA_SBX
    testLevel: RunLocalTests
ticketPatterns:
  - "PROJ-[0-9]+"
automation:
  mode: auto
  environments:
    QA:
      mode: manual
codeAnalyzer:
  enabled: false
`
	agentBranch     = "deploy/PROJ-1-to-UAT"
	agentJob        = "0Af000000000042EAA"
	agentPRURL      = "https://github.com/acme/repo/pull/12"
	agentOriginURL  = "git@github.com:acme/repo.git"
	agentCompareURL = "https://github.com/acme/repo/compare/UAT..." + agentBranch
	agentPackageXML = `<?xml version="1.0" encoding="UTF-8"?>
<Package xmlns="http://soap.sforce.com/2006/04/metadata">
  <types><members>A</members><name>ApexClass</name></types>
  <version>59.0</version>
</Package>`
	agentEmptyPackageXML = `<?xml version="1.0" encoding="UTF-8"?>
<Package xmlns="http://soap.sforce.com/2006/04/metadata">
  <version>59.0</version>
</Package>`
	agentDestructiveXML = `<?xml version="1.0" encoding="UTF-8"?>
<Package xmlns="http://soap.sforce.com/2006/04/metadata">
  <types><members>Old</members><name>ApexClass</name></types>
  <version>59.0</version>
</Package>`
)

// agentStopsConfig is an automatic UAT that stops at stops, a
// comma-separated list of automation.stops entries.
func agentStopsConfig(stops string) string {
	return `branches:
  uat: UAT
sandboxes:
  UAT:
    alias: UAT_SBX
    testLevel: RunLocalTests
ticketPatterns:
  - "PROJ-[0-9]+"
automation:
  mode: auto
  stops: [` + stops + `]
codeAnalyzer:
  enabled: false
`
}

// agentEnv is one repository with a bare origin and the fake tools around it.
// It is the runner of every tool: git runs for real, sf and gh are scripted.
// Each command the test runs is a new process as far as the flow can tell: a
// fresh composition over the same repository and run store.
type agentEnv struct {
	t   *testing.T
	dir string

	mu    sync.Mutex
	calls []exec.CommandRequest

	// ghAuthed: gh is installed and logged in.
	ghAuthed bool
	// reportStatus is what the validation job ends with.
	reportStatus string
	// originURL, when set, is what git answers for origin's URL, so the
	// compare link has a GitHub host to point at.
	originURL string
	// onValidate runs when the validation is started.
	onValidate func()
	// emptyPackage: sgd generates a package.xml with no component.
	emptyPackage bool
	// destructive: sgd also generates a destructiveChanges.xml.
	destructive bool
	// onReport runs each time the validation's report is read.
	onReport func()
	// pushFails, prFails, queueFails: that step answers with an error.
	pushFails, prFails, queueFails bool
	// manual: the configuration now makes every target manual.
	manual bool
}

// agentRepo says what the repository holds besides the ticket's two commits.
type agentRepo struct {
	// conflict: UAT has its own a.cls, so picking "PROJ-1 add A" conflicts.
	conflict bool
	// collision: the promotion branch already exists locally.
	collision bool
	// config is the deploydeck.yaml of the repository; agentConfigYAML when
	// empty.
	config string
}

// newAgentEnv builds origin with main, UAT, QA and feature/PROJ-1, whose two
// commits each add a class and edit one end of c.cls, and a clone of it on
// main that knows the feature branch only as a remote ref.
func newAgentEnv(t *testing.T, repo agentRepo) *agentEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	local := filepath.Join(root, "local")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(local, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(subject string) {
		t.Helper()
		planGit(t, local, "add", ".")
		planGit(t, local, "commit", "-m", subject)
	}
	lines := func(first, last string) string {
		return first + "\n" + strings.Repeat("filler\n", 12) + last + "\n"
	}

	planGit(t, root, "init", "--bare", "-b", "main", remote)
	planGit(t, root, "init", "-b", "main", local)
	// The flow commits with the repository's identity, not the test's.
	planGit(t, local, "config", "user.name", "ana")
	planGit(t, local, "config", "user.email", "ana@example.com")
	planGit(t, local, "config", "commit.gpgsign", "false")
	cfg := repo.config
	if cfg == "" {
		cfg = agentConfigYAML
	}
	write("deploydeck.yaml", cfg)
	write(".gitignore", ".deploydeck/\n")
	write("c.cls", lines("top", "bottom"))
	commit("base")
	planGit(t, local, "remote", "add", "origin", remote)
	planGit(t, local, "branch", "QA")
	planGit(t, local, "branch", "UAT")

	planGit(t, local, "checkout", "-b", "feature/PROJ-1")
	write("a.cls", "content A\n")
	write("c.cls", lines("top of PROJ-1", "bottom"))
	commit("PROJ-1 add A")
	write("b.cls", "content B\n")
	write("c.cls", lines("top of PROJ-1", "bottom of PROJ-1"))
	commit("PROJ-1 add B")

	if repo.conflict {
		planGit(t, local, "checkout", "UAT")
		write("a.cls", "content of UAT\n")
		commit("UAT has its own A")
	}
	planGit(t, local, "push", "origin", "main", "UAT", "QA", "feature/PROJ-1")
	planGit(t, local, "fetch", "origin")
	planGit(t, local, "checkout", "main")
	planGit(t, local, "branch", "-D", "feature/PROJ-1")
	if repo.collision {
		planGit(t, local, "branch", agentBranch, "origin/UAT")
	}

	resolved, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{t: t, dir: resolved, ghAuthed: true, reportStatus: "Succeeded"}
}

// Run is the exec.Runner of every tool.
func (e *agentEnv) Run(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
	e.mu.Lock()
	e.calls = append(e.calls, req)
	originURL, onValidate, onReport := e.originURL, e.onValidate, e.onReport
	emptyPackage, destructive := e.emptyPackage, e.destructive
	pushFails, prFails, queueFails := e.pushFails, e.prFails, e.queueFails
	e.mu.Unlock()

	ok := func(stdout string) (exec.CommandResult, error) {
		return exec.CommandResult{Stdout: []byte(stdout)}, nil
	}
	fail := func(stderr string) (exec.CommandResult, error) {
		return exec.CommandResult{ExitCode: 1, Stderr: []byte(stderr)}, nil
	}
	has := func(prefix ...string) bool {
		return len(req.Args) >= len(prefix) && reflect.DeepEqual(req.Args[:len(prefix)], prefix)
	}

	switch req.Name {
	case "git":
		if originURL != "" && has("remote", "get-url", "origin") {
			return ok(originURL + "\n")
		}
		if pushFails && has("push") {
			return fail("remote: permission denied")
		}
		return exec.NewOSRunner().Run(ctx, req)
	case "sf":
		switch {
		case has("--version"):
			return ok(healthySFVersion)
		case has("plugins"):
			return ok(pluginsJSON("5.35.0"))
		case has("org", "list"):
			return ok(orgListJSON([]string{"UAT_SBX", "QA_SBX"}))
		case has("sgd", "source", "delta"):
			for i, a := range req.Args {
				if a != "--output-dir" {
					continue
				}
				files := map[string]string{"package/package.xml": agentPackageXML}
				if emptyPackage {
					files["package/package.xml"] = agentEmptyPackageXML
				}
				if destructive {
					files["destructiveChanges/destructiveChanges.xml"] = agentDestructiveXML
				}
				for name, content := range files {
					path := filepath.Join(req.Args[i+1], name)
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						return fail(err.Error())
					}
					if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
						return fail(err.Error())
					}
				}
			}
			return ok("sgd done")
		case has("data", "query") && queueFails:
			return fail("the org did not answer")
		case has("data", "query"):
			return ok(`{"status":0,"result":{"totalSize":0,"done":true,"records":[]}}`)
		case has("project", "deploy", "validate"):
			if onValidate != nil {
				onValidate()
			}
			return ok(`{"status":0,"result":{"id":"` + agentJob + `","done":false,"state":"Queued"}}`)
		case has("project", "deploy", "report"):
			if onReport != nil {
				onReport()
			}
			return ok(`{"status":0,"result":{"status":"` + e.reportStatus + `","numberComponentsTotal":1,"numberComponentsDeployed":1}}`)
		}
	case "gh":
		switch {
		case !e.ghAuthed:
			return fail("not logged in")
		case has("auth", "status"):
			return ok("Logged in to github.com")
		case has("pr", "create") && prFails:
			return fail("pull request create failed")
		case has("pr", "create"):
			return ok(agentPRURL + "\n")
		case has("pr", "view"):
			return fail("no pull requests found")
		}
	}
	return exec.CommandResult{}, errors.New("agentEnv: no response for " + req.Name + " " + strings.Join(req.Args, " "))
}

// compose is the real composition of the agent commands with every tool
// routed through the env. The prerequisite check and its lock are the real
// ones: only what they ask sf and gh is scripted.
func (e *agentEnv) compose(dir string) (app.Deps, func(), error) {
	deps, cleanup, err := defaultAgentDeps(dir)
	if err != nil {
		return deps, cleanup, err
	}
	if e.manual {
		deps.Config.Automation.Mode = config.AutomationModeManual
	}
	deps.Git = git.New(e)
	deps.SF = salesforce.New(e)
	deps.Delta = delta.New(e)
	deps.GH = github.New(e)
	newChecker := deps.NewChecker
	deps.NewChecker = func() (*prereq.Checker, error) {
		checker, err := newChecker()
		if err == nil {
			checker.SF = salesforce.New(e)
			checker.GH = github.New(e)
		}
		return checker, err
	}
	return deps, cleanup, nil
}

// count is how many times name ran with arguments starting with prefix.
func (e *agentEnv) count(name string, prefix ...string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, c := range e.calls {
		if c.Name == name && len(c.Args) >= len(prefix) && reflect.DeepEqual(c.Args[:len(prefix)], prefix) {
			n++
		}
	}
	return n
}

// outward counts what reaches outside the repository: pushes, validations
// and PRs.
func (e *agentEnv) outward() int {
	return e.count("git", "push") + e.count("sf", "project", "deploy", "validate") + e.count("gh", "pr", "create")
}

// exec runs `deploydeck args...` in the repository and returns stdout, the
// process exit code and the error main would print to stderr (nil when the
// command printed its own result).
func (e *agentEnv) exec(ctx context.Context, args ...string) (stdout string, code int, err error) {
	e.t.Helper()
	e.t.Chdir(e.dir)
	var out bytes.Buffer
	root := newRootCmd(Deps{AgentDeps: e.compose})
	root.SetOut(&out)
	root.SetErr(io.Discard)
	// The entry point main uses, so what it does to the arguments counts.
	err = execute(ctx, root, args)
	var ee exitError
	if errors.As(err, &ee) {
		// The exit status alone: nothing more goes to stderr.
		return out.String(), ee.code, nil
	}
	return out.String(), exitCodeFor(err), err
}

func (e *agentEnv) run(args ...string) (stdout string, code int, err error) {
	e.t.Helper()
	return e.exec(context.Background(), args...)
}

// runJSON runs a command with --json and decodes its only output.
func (e *agentEnv) runJSON(args ...string) (app.Outcome, int) {
	e.t.Helper()
	stdout, code, err := e.run(append(args, "--json")...)
	if err != nil {
		e.t.Fatalf("with --json every result is printed, got the error %v\n%s", err, stdout)
	}
	return decodeOutcome(e.t, stdout), code
}

// decodeOutcome fails unless stdout is exactly one JSON outcome.
func decodeOutcome(t *testing.T, stdout string) app.Outcome {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	var out app.Outcome
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("stdout is not a JSON outcome: %v\n%s", err, stdout)
	}
	if rest, _ := io.ReadAll(dec.Buffered()); strings.TrimSpace(string(rest)) != "" || dec.More() {
		t.Fatalf("stdout carries more than the JSON document:\n%s", stdout)
	}
	return out
}

func (e *agentEnv) head() string {
	e.t.Helper()
	return planGit(e.t, e.dir, "rev-parse", "--abbrev-ref", "HEAD")
}

func (e *agentEnv) pickInProgress() bool {
	_, err := os.Stat(filepath.Join(e.dir, ".git", "CHERRY_PICK_HEAD"))
	return err == nil
}

func (e *agentEnv) lockPath() string { return filepath.Join(e.dir, ".deploydeck", "lock") }

func (e *agentEnv) assertLockReleased() {
	e.t.Helper()
	if _, err := os.Stat(e.lockPath()); !os.IsNotExist(err) {
		e.t.Errorf("the lock outlived the command (stat err = %v)", err)
	}
}

// snapshot is everything a refused command must leave alone.
func (e *agentEnv) snapshot() string {
	e.t.Helper()
	var b strings.Builder
	b.WriteString(e.head() + "\n")
	b.WriteString(planGit(e.t, e.dir, "for-each-ref") + "\n")
	b.WriteString(planGit(e.t, e.dir, "status", "--porcelain") + "\n")
	runsDir := filepath.Join(e.dir, ".deploydeck", "runs")
	_ = filepath.WalkDir(runsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "run.json" {
			return nil
		}
		raw, _ := os.ReadFile(path)
		b.WriteString(path + "\n")
		for _, line := range strings.Split(string(raw), "\n") {
			// Resuming re-runs the step before the hold, which stamps the
			// record again; nothing else in it may change.
			if !strings.Contains(line, `"updatedAt"`) {
				b.WriteString(line + "\n")
			}
		}
		return nil
	})
	fmt.Fprintf(&b, "outward %d\n", e.outward())
	return b.String()
}

// assertNoEffect runs a command that must be refused and checks it changed
// neither the repository nor the runs nor anything outside.
func (e *agentEnv) assertNoEffect(wantErr string, args ...string) {
	e.t.Helper()
	before := e.snapshot()
	stdout, code, err := e.run(args...)
	if err == nil || err.Error() != wantErr || code != 1 {
		e.t.Fatalf("%v: code %d, err = %v\nwant %s\n%s", args, code, err, wantErr, stdout)
	}
	if stdout != "" {
		e.t.Errorf("%v: a refusal prints nothing on stdout, got %q", args, stdout)
	}
	if after := e.snapshot(); after != before {
		e.t.Errorf("%v: a refused command had an effect:\n%s\nwas\n%s", args, after, before)
	}
	e.assertLockReleased()
}

var promoteUAT = []string{"promote", "--ticket", "PROJ-1", "--target", "UAT"}

func with(base []string, more ...string) []string {
	return append(append([]string{}, base...), more...)
}

func TestPromote_WithoutYesIsPlan(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	planned, code, err := e.run("plan", "--ticket", "PROJ-1", "--target", "UAT")
	if err != nil || code != 0 || !strings.HasPrefix(planned, "Status:  planned\n") {
		t.Fatalf("plan: code %d, err %v\n%s", code, err, planned)
	}
	for _, json := range []bool{false, true} {
		planArgs, promoteArgs := []string{"plan", "--ticket", "PROJ-1", "--target", "UAT"}, promoteUAT
		if json {
			planArgs, promoteArgs = with(planArgs, "--json"), with(promoteArgs, "--json")
		}
		want, _, _ := e.run(planArgs...)
		got, code, err := e.run(promoteArgs...)
		if err != nil || code != 0 || got != want {
			t.Errorf("promote without --yes (json=%v): code %d, err %v\n%s\nwant the plan\n%s", json, code, err, got, want)
		}
	}
	// A manual target can be planned too: only promoting it is refused.
	if out, code := e.runJSON("promote", "--ticket", "PROJ-1", "--target", "QA"); out.Status != app.StatusPlanned || code != 0 {
		t.Errorf("planning a manual target: %+v (code %d)", out, code)
	}

	assertPlanLeftNoTrace(t, e.dir)
	if n := e.outward(); n != 0 || e.count("git", "fetch") != 0 {
		t.Errorf("a plan reaches nothing outside, got %d effect(s)", n)
	}
	e.assertLockReleased()
}

func TestPromote_CleanRunIsDelivered(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	out, code := e.runJSON(with(promoteUAT, "--yes")...)

	if out.Status != app.StatusDelivered || code != 0 {
		t.Fatalf("status %q code %d, want delivered and 0: %+v", out.Status, code, out)
	}
	if out.PRURL != agentPRURL || out.Branch != "main" || out.RunID == "" || out.JobID != agentJob ||
		out.PromotionBranch != agentBranch || out.Screen != "push_preparation" || len(out.Commits) != 2 {
		t.Errorf("outcome = %+v", out)
	}
	if len(out.AllowedActions) != 0 || out.HoldReason != "" || out.Error != "" {
		t.Errorf("a delivered run waits for nothing: %+v", out)
	}
	for _, s := range out.Steps {
		if s.Status != "done" {
			t.Errorf("step %q is %s, want done", s.Label, s.Status)
		}
	}
	if e.head() != "main" || planGit(t, e.dir, "status", "--porcelain") != "" {
		t.Errorf("the repository must be back on main and clean, on %s", e.head())
	}
	if pushes, prs, validations := e.count("git", "push"), e.count("gh", "pr", "create"), e.count("sf", "project", "deploy", "validate"); pushes != 1 || prs != 1 || validations != 1 {
		t.Errorf("pushes %d, PRs %d, validations %d, want one of each", pushes, prs, validations)
	}
	if got := planGit(t, e.dir, "ls-remote", "--heads", "origin", agentBranch); !strings.Contains(got, "refs/heads/"+agentBranch) {
		t.Errorf("the promotion branch is not on origin: %q", got)
	}
	e.assertLockReleased()

	// Delivered: there is nothing left to resume.
	e.assertNoEffect("resume: run "+out.RunID+" is not held: there is nothing to resume", "resume", "--run", out.RunID, "--action", "continue")
}

func TestPromote_HumanForm(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, code, err := e.run(with(promoteUAT, "--yes")...)
	if err != nil || code != 0 {
		t.Fatalf("promote: code %d, err %v\n%s", code, err, stdout)
	}
	for _, want := range []string{
		"Status:  delivered\n",
		"Ticket:  PROJ-1\n",
		"Target:  UAT\n",
		"Org:     UAT_SBX\n",
		"Branch:  " + agentBranch + "\n",
		"  2. ",
		"Steps:\n  [done] ",
		"Job:     " + agentJob + "\n",
		"PR:      " + agentPRURL + "\n",
		"HEAD:    main\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "{") {
		t.Errorf("the human form is not JSON:\n%s", stdout)
	}
}

func TestPromote_WithoutGHIsDeliveredWithoutPR(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	e.ghAuthed = false
	e.originURL = agentOriginURL

	out, code := e.runJSON(with(promoteUAT, "--yes")...)

	if out.Status != app.StatusDeliveredWithoutPR || code != 4 {
		t.Fatalf("status %q code %d, want delivered_without_pr and 4: %+v", out.Status, code, out)
	}
	if out.CompareURL != agentCompareURL || out.PRURL != "" || out.Branch != "main" {
		t.Errorf("compareUrl %q prUrl %q branch %q", out.CompareURL, out.PRURL, out.Branch)
	}
	if e.count("git", "push") != 1 || e.count("gh", "pr", "create") != 0 || e.head() != "main" {
		t.Errorf("pushes %d, PRs %d, HEAD %s", e.count("git", "push"), e.count("gh", "pr", "create"), e.head())
	}
	e.assertLockReleased()
}

func TestPromote_FailedValidation(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	e.reportStatus = "Failed"

	out, code := e.runJSON(with(promoteUAT, "--yes")...)

	if out.Status != app.StatusValidationFailed || code != 3 {
		t.Fatalf("status %q code %d, want validation_failed and 3: %+v", out.Status, code, out)
	}
	if out.JobID != agentJob || out.Branch != "main" || len(out.AllowedActions) != 0 {
		t.Errorf("outcome = %+v", out)
	}
	if e.count("git", "push") != 0 || e.count("gh", "pr", "create") != 0 {
		t.Errorf("a failed validation is never pushed: pushes %d, PRs %d", e.count("git", "push"), e.count("gh", "pr", "create"))
	}
	if e.head() != "main" {
		t.Errorf("HEAD = %s, want main", e.head())
	}
	e.assertLockReleased()

	// The result can be read again; nothing can be decided on it.
	again, code := e.runJSON("resume", "--run", out.RunID)
	if again.Status != app.StatusValidationFailed || code != 3 || again.Branch != "main" || e.head() != "main" {
		t.Errorf("resume of a failed run: %+v (code %d, HEAD %s)", again, code, e.head())
	}
	e.assertNoEffect(`resume: action "continue" is not allowed: the failed screen accepts no action`,
		"resume", "--run", out.RunID, "--action", "continue")
}

func TestPromote_ManualTargetIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	e.assertNoEffect(`promote: target "QA" is manual (automation.mode); promote it from the TUI or set it to auto`,
		"promote", "--ticket", "PROJ-1", "--target", "QA", "--yes")
	assertPlanLeftNoTrace(t, e.dir)

	out, code := e.runJSON("promote", "--ticket", "PROJ-1", "--target", "QA", "--yes")
	want := app.Outcome{
		Status: app.StatusError,
		Ticket: "PROJ-1",
		Target: "QA",
		Error:  `target "QA" is manual (automation.mode); promote it from the TUI or set it to auto`,
	}
	if !reflect.DeepEqual(out, want) || code != 1 {
		t.Errorf("outcome = %+v (code %d)\nwant %+v", out, code, want)
	}
}

func TestPromote_FlagErrors(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	for _, tt := range []struct {
		args    []string
		wantErr string
	}{
		{[]string{"promote", "--yes"}, "promote: required flags --ticket, --target not set"},
		{[]string{"promote", "--target", "UAT", "--yes"}, "promote: required flag --ticket not set"},
		{[]string{"promote", "--ticket", "PROJ-1", "--target", "PROD", "--yes"}, `promote: unknown target "PROD"; valid targets: QA, UAT`},
		{[]string{"promote", "--ticket", "PROJ-1", "--target", "UAT", "--commits", "0123456", "--yes"}, `promote: commit "0123456" is not among the commits found for ticket PROJ-1`},
		{[]string{"promote", "PROJ-1"}, `unknown command "PROJ-1" for "deploydeck promote"`},
	} {
		e.assertNoEffect(tt.wantErr, tt.args...)
	}
	assertPlanLeftNoTrace(t, e.dir)

	// Uncommitted changes that are not a conflict of a run block both
	// commands, as they block the TUI.
	if err := os.WriteFile(filepath.Join(e.dir, "c.cls"), []byte("someone's edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty := "blocking prerequisites: working tree: the working tree has uncommitted changes; branch-modifying operations are blocked"
	e.assertNoEffect("promote: "+dirty, with(promoteUAT, "--yes")...)
	e.assertNoEffect("resume: "+dirty, "resume", "--run", "r1", "--action", "continue")
}

// TestPromote_RunInFlightIsRefused: the same promotion started again while its
// run is stopped mid cherry-pick must not run over it.
func TestPromote_RunInFlightIsRefused(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})
	held, code := e.runJSON(with(promoteUAT, "--yes")...)
	if held.Status != app.StatusHeld || code != 2 || !e.pickInProgress() {
		t.Fatalf("setup: %+v (code %d)", held, code)
	}

	e.assertNoEffect("promote: run "+held.RunID+" for ticket PROJ-1 and target UAT is in flight; resume it with `deploydeck resume --run "+held.RunID+"`",
		with(promoteUAT, "--yes")...)
	if !e.pickInProgress() || e.head() != agentBranch {
		t.Errorf("the run in flight must be left as it was (HEAD %s)", e.head())
	}

	// Another promotion cannot start over the cherry-pick either.
	e.assertNoEffect("promote: a cherry-pick is in progress in the repository; resume or abort its run first",
		"promote", "--ticket", "PROJ-2", "--target", "UAT", "--yes")
}

// seedForeignLock leaves the lock of another live process on this host: the
// test binary's parent.
func seedForeignLock(t *testing.T, path string) string {
	t.Helper()
	pid := os.Getppid()
	started, err := prereq.NewOSProcessProber(exec.NewOSRunner()).StartTime(pid)
	if err != nil {
		t.Skipf("cannot read the start time of pid %d: %v", pid, err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(prereq.LockInfo{PID: pid, PName: "deploydeck", Host: host, StartedAt: started, CreatedAt: started})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPromote_LockHeldByAnotherProcess(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	lock := seedForeignLock(t, e.lockPath())
	before := e.snapshot()

	out, code := e.runJSON(with(promoteUAT, "--yes")...)

	if out.Status != app.StatusError || code != 1 {
		t.Fatalf("status %q code %d, want error and 1: %+v", out.Status, code, out)
	}
	if !strings.Contains(out.Error, "instance lock") || !strings.Contains(out.Error, "another instance is active") {
		t.Errorf("the error must name the lock: %q", out.Error)
	}
	if after := e.snapshot(); after != before {
		t.Errorf("a locked-out command had an effect:\n%s\nwas\n%s", after, before)
	}
	// The other process's lock is not ours to remove.
	if raw, err := os.ReadFile(e.lockPath()); err != nil || string(raw) != lock {
		t.Errorf("the foreign lock was touched: %q (err %v)", raw, err)
	}

	stdout, code, err := e.run("resume", "--run", "any", "--action", "continue")
	if err == nil || code != 1 || stdout != "" || !strings.Contains(err.Error(), "instance lock") {
		t.Errorf("resume under a foreign lock: code %d, err %v\n%s", code, err, stdout)
	}
}

// TestPromote_CancellationReleasesTheLock: an interrupt (SIGINT cancels the
// command's context) ends the command with an error that names the run, and
// the lock is not left behind.
func TestPromote_CancellationReleasesTheLock(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.onValidate = cancel

	stdout, code, err := e.exec(ctx, with(promoteUAT, "--yes", "--json")...)
	if err != nil {
		t.Fatalf("with --json the interruption is an outcome, got %v", err)
	}
	out := decodeOutcome(t, stdout)
	if out.Status != app.StatusError || code != 1 || out.RunID == "" {
		t.Fatalf("status %q code %d: %+v", out.Status, code, out)
	}
	want := "interrupted: context canceled (run " + out.RunID + ")"
	if out.Error != want {
		t.Errorf("error = %q\nwant  %q", out.Error, want)
	}
	if e.count("git", "push") != 0 {
		t.Errorf("an interrupted run must not have pushed")
	}
	e.assertLockReleased()
}

// TestAgentCommands_NoDeployAndNoTypedConfirmation: the quick deploy has no
// agent command and no action spells a typed confirmation.
func TestAgentCommands_NoDeployAndNoTypedConfirmation(t *testing.T) {
	root := newRootCmd(Deps{})
	for _, c := range root.Commands() {
		if name := c.Name(); strings.Contains(name, "deploy") || name == "quick" {
			t.Errorf("there must be no deploy command, found %q", name)
		}
	}
	for _, name := range []string{"promote", "resume"} {
		c, _, err := root.Find([]string{name})
		if err != nil || c.Name() != name {
			t.Fatalf("command %s is not registered: %v", name, err)
		}
		for _, flag := range []string{"deploy", "quick-deploy", "confirm-cancel", "confirm-delete"} {
			if c.Flags().Lookup(flag) != nil {
				t.Errorf("%s must not have --%s", name, flag)
			}
		}
	}

	for _, action := range []string{"deploy", "quick", "cancel", "delete", "skip", "CANCELAR", "BORRAR", "DESPLEGAR"} {
		out := resumeOutcome(context.Background(), t.TempDir(), nil, resumeArgs{Run: "r1", Action: action, ConfirmRecreate: true})
		want := `unknown action "` + action + `"; actions: continue, abort, reuse, recreate, override`
		if out.Status != app.StatusError || out.Error != want {
			t.Errorf("action %s: %+v\nwant the error %s", action, out, want)
		}
	}
}
