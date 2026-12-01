package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// scriptedEnv is an agentEnv whose sf answers a test can replace: sf answers
// a command instead of the env when it reports true.
type scriptedEnv struct {
	*agentEnv
	sf func(req exec.CommandRequest) (exec.CommandResult, bool)
}

func newScriptedEnv(t *testing.T) *scriptedEnv {
	t.Helper()
	return &scriptedEnv{agentEnv: newAgentEnv(t, agentRepo{})}
}

func (s *scriptedEnv) Run(ctx context.Context, req exec.CommandRequest) (exec.CommandResult, error) {
	if req.Name == "sf" && s.sf != nil {
		if res, ok := s.sf(req); ok {
			s.mu.Lock()
			s.calls = append(s.calls, req)
			s.mu.Unlock()
			return res, nil
		}
	}
	return s.agentEnv.Run(ctx, req)
}

// compose is agentEnv.compose with the scripted answers in front.
func (s *scriptedEnv) compose(dir string) (app.Deps, func(), error) {
	deps, cleanup, err := defaultAgentDeps(dir)
	if err != nil {
		return deps, cleanup, err
	}
	deps.Git = git.New(s)
	deps.SF = salesforce.New(s)
	deps.Delta = delta.New(s)
	deps.GH = github.New(s)
	newChecker := deps.NewChecker
	deps.NewChecker = func() (*prereq.Checker, error) {
		checker, err := newChecker()
		if err == nil {
			checker.SF = salesforce.New(s)
			checker.GH = github.New(s)
		}
		return checker, err
	}
	return deps, cleanup, nil
}

func (s *scriptedEnv) exec(ctx context.Context, args ...string) (stdout string, code int, err error) {
	s.t.Helper()
	s.t.Chdir(s.dir)
	var out bytes.Buffer
	root := newRootCmd(Deps{AgentDeps: s.compose})
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	err = root.ExecuteContext(ctx)
	var ee exitError
	if errors.As(err, &ee) {
		return out.String(), ee.code, nil
	}
	return out.String(), exitCodeFor(err), err
}

func (s *scriptedEnv) run(args ...string) (stdout string, code int, err error) {
	s.t.Helper()
	return s.exec(context.Background(), args...)
}

func (s *scriptedEnv) runJSON(args ...string) (app.Outcome, int) {
	s.t.Helper()
	stdout, code, err := s.run(append(args, "--json")...)
	if err != nil {
		s.t.Fatalf("with --json every result is printed, got the error %v\n%s", err, stdout)
	}
	return decodeOutcome(s.t, stdout), code
}

func sfArgs(req exec.CommandRequest, prefix ...string) bool {
	return len(req.Args) >= len(prefix) && reflect.DeepEqual(req.Args[:len(prefix)], prefix)
}

// sgdWrites scripts sgd to write the given manifests ("" writes none).
func sgdWrites(t *testing.T, packageXML, destructiveXML string) func(exec.CommandRequest) (exec.CommandResult, bool) {
	return func(req exec.CommandRequest) (exec.CommandResult, bool) {
		if !sfArgs(req, "sgd", "source", "delta") {
			return exec.CommandResult{}, false
		}
		for i, a := range req.Args {
			if a != "--output-dir" {
				continue
			}
			for sub, content := range map[string]string{"package/package.xml": packageXML, "destructiveChanges/destructiveChanges.xml": destructiveXML} {
				if content == "" {
					continue
				}
				path := filepath.Join(req.Args[i+1], sub)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Error(err)
				}
			}
		}
		return exec.CommandResult{Stdout: []byte("sgd done")}, true
	}
}

func manifestXML(types ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<Package xmlns="http://soap.sforce.com/2006/04/metadata">` + "\n")
	for _, t := range types {
		name, members, _ := strings.Cut(t, ":")
		b.WriteString("  <types>")
		for _, m := range strings.Split(members, ",") {
			b.WriteString("<members>" + m + "</members>")
		}
		b.WriteString("<name>" + name + "</name></types>\n")
	}
	b.WriteString("  <version>59.0</version>\n</Package>")
	return b.String()
}

// deltaDir is where the standalone delta against base leaves its manifests.
func deltaDir(dir, base string) string {
	return filepath.Join(dir, ".deploydeck", "manifest", "delta", "standalone-"+base+"-to-"+base)
}

// storedRuns are the run records of the repository, newest first.
func storedRuns(t *testing.T, dir string) []runs.Record {
	t.Helper()
	recs, err := runs.NewWriter(dir).List()
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// assertStandaloneLeftTheRepoAlone: nothing was pushed, validated, opened or
// deployed, and the repository is where it was.
func assertStandaloneLeftTheRepoAlone(t *testing.T, e *agentEnv, validations int) {
	t.Helper()
	if n := e.count("git", "push") + e.count("gh", "pr", "create") + e.count("sf", "project", "deploy", "quick") + e.count("sf", "project", "deploy", "start"); n != 0 {
		t.Errorf("a standalone command never pushes, opens a PR or deploys, got %d call(s)", n)
	}
	if n := e.count("sf", "project", "deploy", "validate"); n != validations {
		t.Errorf("validations started = %d, want %d", n, validations)
	}
	if e.head() != "main" || planGit(t, e.dir, "status", "--porcelain") != "" {
		t.Errorf("the repository must stay on main and clean, on %s:\n%s", e.head(), planGit(t, e.dir, "status", "--porcelain"))
	}
	if got := planGit(t, e.dir, "branch", "--list", "deploy/*"); got != "" {
		t.Errorf("a standalone command creates no promotion branch: %q", got)
	}
	e.assertLockReleased()
}

func TestDelta_JSON(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	out, code := e.runJSON("delta", "--base", "UAT")

	recs := storedRuns(t, e.dir)
	if len(recs) != 1 || recs[0].Mode != "delta" || !strings.HasPrefix(recs[0].RunID, "delta-UAT-") {
		t.Fatalf("runs = %+v, want the one delta run", recs)
	}
	want := app.Outcome{
		Status:         app.StatusDelivered,
		Mode:           app.ModeDelta,
		Ticket:         "standalone-UAT",
		Target:         "UAT",
		Screen:         "package_review",
		RunID:          recs[0].RunID,
		Branch:         "main",
		PackageXMLPath: filepath.Join(deltaDir(e.dir, "UAT"), "package", "package.xml"),
		Package:        &app.OutcomePackage{Types: []app.OutcomePackageType{{Name: "ApexClass", Members: 1}}},
	}
	if code != 0 || !reflect.DeepEqual(out, want) {
		t.Errorf("code %d, outcome =\n%+v (package %+v)\nwant\n%+v", code, out, out.Package, want)
	}
	if _, err := os.Stat(out.PackageXMLPath); err != nil {
		t.Errorf("the package.xml of the outcome does not exist: %v", err)
	}
	if e.count("sf", "sgd", "source", "delta") != 1 {
		t.Errorf("sgd runs = %d, want 1", e.count("sf", "sgd", "source", "delta"))
	}
	assertStandaloneLeftTheRepoAlone(t, e, 0)
}

func TestDelta_DestructiveSensitiveAndEmpty(t *testing.T) {
	s := newScriptedEnv(t)
	s.sf = sgdWrites(t, manifestXML("ApexClass:A,B", "Profile:Admin"), manifestXML("CustomField:Account.X__c"))

	out, code := s.runJSON("delta", "--base", "origin/UAT")
	if out.Status != app.StatusDelivered || code != 0 || out.Target != "UAT" {
		t.Fatalf("status %q code %d: %+v", out.Status, code, out)
	}
	if want := filepath.Join(deltaDir(s.dir, "UAT"), "destructiveChanges", "destructiveChanges.xml"); out.DestructiveChangesPath != want {
		t.Errorf("destructiveChangesPath = %q, want %q", out.DestructiveChangesPath, want)
	}
	wantPkg := &app.OutcomePackage{
		Types:            []app.OutcomePackageType{{Name: "ApexClass", Members: 2}, {Name: "Profile", Members: 1}},
		DestructiveTypes: []app.OutcomePackageType{{Name: "CustomField", Members: 1}},
		SensitiveTypes:   []string{"Profile", "CustomField"},
	}
	if !reflect.DeepEqual(out.Package, wantPkg) {
		t.Errorf("package = %+v, want %+v", out.Package, wantPkg)
	}

	stdout, code, err := s.run("delta", "--base", "UAT")
	if err != nil || code != 0 {
		t.Fatalf("delta: code %d, err %v\n%s", code, err, stdout)
	}
	want := "Status:  delivered\n" +
		"Mode:    delta\n" +
		"Ticket:  standalone-UAT\n" +
		"Target:  UAT\n" +
		"Package: " + out.PackageXMLPath + "\n" +
		"Destructive: " + out.DestructiveChangesPath + "\n" +
		"Types:\n  ApexClass  2\n  Profile  1\n" +
		"Destructive types:\n  CustomField  1\n" +
		"Sensitive: Profile, CustomField\n" +
		"Run:     " + storedRuns(t, s.dir)[0].RunID + "\n" +
		"HEAD:    main\n"
	if stdout != want {
		t.Errorf("human form =\n%s\nwant\n%s", stdout, want)
	}

	// An empty package is generated all the same; the summary says so.
	s2 := newScriptedEnv(t)
	s2.sf = sgdWrites(t, manifestXML(), "")
	out, code = s2.runJSON("delta", "--base", "UAT")
	if out.Status != app.StatusDelivered || code != 0 || out.Package == nil || !out.Package.Empty || len(out.Package.Types) != 0 {
		t.Errorf("empty delta: code %d, %+v (package %+v)", code, out, out.Package)
	}
	stdout, _, _ = s2.run("delta", "--base", "UAT")
	if !strings.Contains(stdout, "\nEmpty:   yes\n") || strings.Contains(stdout, "Types:") {
		t.Errorf("human form of an empty delta:\n%s", stdout)
	}
	assertStandaloneLeftTheRepoAlone(t, s2.agentEnv, 0)
}

func TestDelta_HumanForm(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, code, err := e.run("delta", "--base", "UAT")
	if err != nil || code != 0 {
		t.Fatalf("delta: code %d, err %v\n%s", code, err, stdout)
	}
	want := "Status:  delivered\n" +
		"Mode:    delta\n" +
		"Ticket:  standalone-UAT\n" +
		"Target:  UAT\n" +
		"Package: " + filepath.Join(deltaDir(e.dir, "UAT"), "package", "package.xml") + "\n" +
		"Types:\n  ApexClass  1\n" +
		"Run:     " + storedRuns(t, e.dir)[0].RunID + "\n" +
		"HEAD:    main\n"
	if stdout != want {
		t.Errorf("human form =\n%s\nwant\n%s", stdout, want)
	}
	assertStandaloneLeftTheRepoAlone(t, e, 0)
}

func TestDelta_GenerationFailureIsAnError(t *testing.T) {
	s := newScriptedEnv(t)
	s.sf = func(req exec.CommandRequest) (exec.CommandResult, bool) {
		if sfArgs(req, "sgd", "source", "delta") {
			return exec.CommandResult{ExitCode: 1, Stderr: []byte("sgd exploded")}, true
		}
		return exec.CommandResult{}, false
	}

	out, code := s.runJSON("delta", "--base", "UAT")
	if out.Status != app.StatusError || code != 1 || out.Error != "delta: sf sgd source delta exited 1: sgd exploded" {
		t.Errorf("status %q code %d error %q", out.Status, code, out.Error)
	}
	if out.Mode != app.ModeDelta || out.Target != "UAT" || out.Package != nil || out.RunID != "" || out.Branch != "main" {
		t.Errorf("outcome = %+v", out)
	}

	stdout, code, err := s.run("delta", "--base", "UAT")
	if err == nil || err.Error() != "delta: delta: sf sgd source delta exited 1: sgd exploded" || code != 1 || stdout != "" {
		t.Errorf("human form: code %d, err %v, stdout %q", code, err, stdout)
	}
	if len(storedRuns(t, s.dir)) != 0 {
		t.Error("a delta that was not generated leaves no run")
	}
	assertStandaloneLeftTheRepoAlone(t, s.agentEnv, 0)
}

func TestDelta_FlagErrors(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	e.assertNoEffect("delta: required flag --base not set", "delta")
	e.assertNoEffect(`delta: unknown base branch "nope": it is neither a local branch nor a branch of origin`, "delta", "--base", "nope")

	out, code := e.runJSON("delta", "--base", "nope")
	if out.Status != app.StatusError || code != 1 || out.Mode != app.ModeDelta || out.Target != "nope" ||
		out.Error != `unknown base branch "nope": it is neither a local branch nor a branch of origin` {
		t.Errorf("JSON of an unknown base: code %d, %+v", code, out)
	}
	if e.count("sf", "sgd", "source", "delta") != 0 {
		t.Error("a refused delta must not run sgd")
	}

	root := newRootCmd(Deps{})
	c, _, err := root.Find([]string{"delta"})
	if err != nil || c.Name() != "delta" {
		t.Fatalf("delta is not registered: %v", err)
	}
	for _, flag := range []string{"base", "json"} {
		if c.Flags().Lookup(flag) == nil {
			t.Errorf("delta should define --%s", flag)
		}
	}
	for _, flag := range []string{"yes", "target", "deploy", "push"} {
		if c.Flags().Lookup(flag) != nil {
			t.Errorf("delta must not have --%s", flag)
		}
	}
}

func TestDelta_LockHeldByAnotherProcess(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	lock := seedForeignLock(t, e.lockPath())

	out, code := e.runJSON("delta", "--base", "UAT")
	if out.Status != app.StatusError || code != 1 || !strings.Contains(out.Error, "instance lock") {
		t.Errorf("status %q code %d error %q", out.Status, code, out.Error)
	}
	if raw, err := os.ReadFile(e.lockPath()); err != nil || string(raw) != lock {
		t.Errorf("the foreign lock was touched: %q (err %v)", raw, err)
	}
	if e.count("sf", "sgd", "source", "delta") != 0 {
		t.Error("a locked-out delta must not run sgd")
	}
}

func TestDelta_RefusedDuringACherryPick(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})
	if out, code := e.runJSON(with(promoteUAT, "--yes")...); out.Status != app.StatusHeld || code != 2 {
		t.Fatalf("setup: the promotion should be held on its conflict: %+v", out)
	}

	e.assertNoEffect("delta: the standalone delta cannot start: resuelve el cherry-pick en curso antes de iniciar un delta independiente",
		"delta", "--base", "UAT")
	if !e.pickInProgress() {
		t.Error("the cherry-pick must be left in progress")
	}
}
