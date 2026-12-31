package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/prereq"
)

const planConfigYAML = `branches:
  integration: INT
  uat: UAT
sandboxes:
  UAT:
    alias: UAT_SBX
    testLevel: RunLocalTests
ticketPatterns:
  - "PROJ-[0-9]+"
codeAnalyzer:
  enabled: false
`

func planGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := osexec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=ana", "GIT_AUTHOR_EMAIL=ana@example.com",
		"GIT_COMMITTER_NAME=ana", "GIT_COMMITTER_EMAIL=ana@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func planCommit(t *testing.T, dir, file, subject string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(subject+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planGit(t, dir, "add", ".")
	planGit(t, dir, "commit", "-m", subject)
}

// setupPlanRepo builds a bare remote with main, UAT and feature/PROJ-1 (two
// ticket commits) and a clone of it that carries a deploydeck.yaml. With
// twoSources it also pushes hotfix/PROJ-1. It returns the clone, on main.
func setupPlanRepo(t *testing.T, twoSources bool) string {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	local := filepath.Join(root, "local")

	planGit(t, root, "init", "--bare", "-b", "main", remote)
	planGit(t, root, "init", "-b", "main", local)
	if err := os.WriteFile(filepath.Join(local, "deploydeck.yaml"), []byte(planConfigYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	planCommit(t, local, ".gitignore", ".deploydeck/")
	planGit(t, local, "remote", "add", "origin", remote)
	planGit(t, local, "branch", "UAT")
	planGit(t, local, "checkout", "-b", "feature/PROJ-1")
	planCommit(t, local, "a.cls", "PROJ-1 add A")
	planCommit(t, local, "b.cls", "PROJ-1 add B")
	branches := []string{"main", "UAT", "feature/PROJ-1"}
	if twoSources {
		planGit(t, local, "checkout", "-b", "hotfix/PROJ-1", "UAT")
		planCommit(t, local, "h.cls", "PROJ-1 hotfix")
		branches = append(branches, "hotfix/PROJ-1")
	}
	planGit(t, local, "push", "origin", branches[0], branches[1], branches[2])
	if twoSources {
		planGit(t, local, "push", "origin", "hotfix/PROJ-1")
	}
	planGit(t, local, "fetch", "origin")
	planGit(t, local, "checkout", "main")
	// The clone only knows the ticket branches as remote refs, like a fresh
	// checkout an agent works in.
	planGit(t, local, "branch", "-D", "feature/PROJ-1")
	if twoSources {
		planGit(t, local, "branch", "-D", "hotfix/PROJ-1")
	}
	// resolveRoots canonicalises the path; compare against the same form.
	resolved, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// planTestDeps composes the real dependencies of the agent commands minus
// what a test machine does not have: the prerequisite check (sf, plugins)
// and the Salesforce CLI.
func planTestDeps(dir string) (app.Deps, func(), error) {
	deps, cleanup, err := defaultAgentDeps(dir)
	deps.NewChecker = nil
	deps.SF = nil
	return deps, cleanup, err
}

// runPlanCmd runs `deploydeck plan args...` from dir through the real command
// tree and returns stdout and the process exit code.
func runPlanCmd(t *testing.T, dir string, args ...string) (stdout string, code int, err error) {
	t.Helper()
	t.Chdir(dir)
	var out bytes.Buffer
	root := newRootCmd(Deps{AgentDeps: planTestDeps})
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"plan"}, args...))
	err = root.ExecuteContext(context.Background())
	return out.String(), exitCodeFor(err), err
}

// assertPlanLeftNoTrace fails when planning created a branch, moved HEAD or
// wrote a run record.
func assertPlanLeftNoTrace(t *testing.T, dir string) {
	t.Helper()
	if got := planGit(t, dir, "branch", "--list", "deploy/*"); got != "" {
		t.Errorf("plan created a branch: %q", got)
	}
	if got := planGit(t, dir, "ls-remote", "--heads", "origin", "deploy/*"); got != "" {
		t.Errorf("plan pushed a branch: %q", got)
	}
	if got := planGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("plan moved HEAD to %q", got)
	}
	if got := planGit(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("plan left the working tree dirty: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".deploydeck", "runs")); !os.IsNotExist(err) {
		t.Errorf("plan wrote under .deploydeck/runs (stat err = %v)", err)
	}
}

func TestPlan_HumanOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, false)
	shortA := planGit(t, dir, "rev-parse", "--short", "origin/feature/PROJ-1~1")
	shortB := planGit(t, dir, "rev-parse", "--short", "origin/feature/PROJ-1")

	stdout, code, err := runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "UAT")
	if err != nil || code != 0 {
		t.Fatalf("plan: code %d, err %v\n%s", code, err, stdout)
	}
	want := "Status:  planned\n" +
		"Ticket:  PROJ-1\n" +
		"Target:  UAT\n" +
		"Org:     UAT_SBX\n" +
		"Branch:  deploy/PROJ-1-to-UAT\n" +
		"Commits:\n" +
		"  1. " + shortA + "  PROJ-1 add A\n" +
		"  2. " + shortB + "  PROJ-1 add B\n"
	if stdout != want {
		t.Errorf("output =\n%s\nwant\n%s", stdout, want)
	}
	assertPlanLeftNoTrace(t, dir)
}

func TestPlan_JSONOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, false)
	shaB := planGit(t, dir, "rev-parse", "origin/feature/PROJ-1")

	stdout, code, err := runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "UAT", "--commits", shaB[:12], "--json")
	if err != nil || code != 0 {
		t.Fatalf("plan: code %d, err %v\n%s", code, err, stdout)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, stdout)
	}
	want := map[string]any{
		"status":          "planned",
		"ticket":          "PROJ-1",
		"target":          "UAT",
		"org":             "UAT_SBX",
		"promotionBranch": "deploy/PROJ-1-to-UAT",
		"screen":          "plan_preview",
		"commits": []any{
			map[string]any{"sha": shaB, "shortSha": planGit(t, dir, "rev-parse", "--short", shaB), "subject": "PROJ-1 add B"},
		},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("JSON =\n%s\nwant\n%s", gotJSON, wantJSON)
	}
	if !strings.HasSuffix(stdout, "}\n") {
		t.Errorf("the JSON document must end with a newline: %q", stdout)
	}
	assertPlanLeftNoTrace(t, dir)
}

func TestPlan_SourceFlagResolvesSeveralSources(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, true)

	stdout, code, err := runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "UAT")
	wantErr := "plan: several source branches match ticket PROJ-1: feature/PROJ-1, hotfix/PROJ-1; choose one with --source"
	if err == nil || err.Error() != wantErr || code != 1 {
		t.Fatalf("code %d, err = %v\nwant %s", code, err, wantErr)
	}
	if stdout != "" {
		t.Errorf("a failed plan prints nothing on stdout, got %q", stdout)
	}

	stdout, code, err = runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "UAT", "--source", "hotfix/PROJ-1")
	if err != nil || code != 0 {
		t.Fatalf("plan --source: code %d, err %v\n%s", code, err, stdout)
	}
	if !strings.Contains(stdout, "  PROJ-1 hotfix\n") || strings.Contains(stdout, "PROJ-1 add A") {
		t.Errorf("output should list only the hotfix commit:\n%s", stdout)
	}
	assertPlanLeftNoTrace(t, dir)
}

func TestPlan_Errors(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, false)

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"missing ticket", []string{"--target", "UAT"}, "plan: required flag --ticket not set"},
		{"missing target", []string{"--ticket", "PROJ-1"}, "plan: required flag --target not set"},
		{"missing both", nil, "plan: required flags --ticket, --target not set"},
		{"unknown target", []string{"--ticket", "PROJ-1", "--target", "PROD"}, `plan: unknown target "PROD"; valid targets: UAT`},
		{"target without sandbox", []string{"--ticket", "PROJ-1", "--target", "INT"}, `plan: target "INT" has no sandbox configured; valid targets: UAT`},
		{"unknown commit", []string{"--ticket", "PROJ-1", "--target", "UAT", "--commits", "0123456"}, `plan: commit "0123456" is not among the commits found for ticket PROJ-1`},
		{"positional argument", []string{"PROJ-1"}, `unknown command "PROJ-1" for "deploydeck plan"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, code, err := runPlanCmd(t, dir, tt.args...)
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("err = %v\nwant %s", err, tt.wantErr)
			}
			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing", stdout)
			}
		})
	}
	assertPlanLeftNoTrace(t, dir)
}

func TestPlan_JSONErrorIsAnOutcome(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, false)

	stdout, code, err := runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "PROD", "--json")
	var ee exitError
	if !errors.As(err, &ee) || code != 1 {
		t.Fatalf("err = %v (code %d), want an exit status 1 that main does not print again", err, code)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, stdout)
	}
	want := map[string]any{
		"status": "error",
		"ticket": "PROJ-1",
		"target": "PROD",
		"error":  `unknown target "PROD"; valid targets: UAT`,
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("JSON =\n%s\nwant\n%s", gotJSON, wantJSON)
	}

	// A missing flag is reported the same way.
	stdout, code, _ = runPlanCmd(t, dir, "--json")
	if code != 1 || !strings.Contains(stdout, `"error": "required flags --ticket, --target not set"`) {
		t.Errorf("code %d, output:\n%s", code, stdout)
	}
}

func TestPlan_ConfigErrorExitsOne(t *testing.T) {
	// No deploydeck.yaml here: the composition itself fails.
	dir := t.TempDir()

	stdout, code, err := runPlanCmd(t, dir, "--ticket", "PROJ-1", "--target", "UAT")
	if err == nil || !strings.HasPrefix(err.Error(), "plan: config: ") || code != 1 {
		t.Fatalf("code %d, err = %v", code, err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
}

func TestPlan_PrereqFailureExitsOne(t *testing.T) {
	if testing.Short() {
		t.Skip("shells out to a real git binary")
	}
	dir := setupPlanRepo(t, false)
	t.Chdir(dir)
	deps := Deps{AgentDeps: func(dir string) (app.Deps, func(), error) {
		d, cleanup, err := planTestDeps(dir)
		d.NewChecker = func() (*prereq.Checker, error) { return nil, errors.New("checker unavailable") }
		return d, cleanup, err
	}}
	var out bytes.Buffer
	root := newRootCmd(deps)
	root.SetOut(&out)
	root.SetArgs([]string{"plan", "--ticket", "PROJ-1", "--target", "UAT", "--json"})

	err := root.Execute()
	if exitCodeFor(err) != 1 {
		t.Fatalf("exit code = %d, want 1 (err %v)", exitCodeFor(err), err)
	}
	if !strings.Contains(out.String(), `"status": "error"`) || !strings.Contains(out.String(), `"error": "checker unavailable"`) {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestRenderOutcome_ListsWarnings(t *testing.T) {
	var out bytes.Buffer
	renderOutcome(&out, app.Outcome{
		Status:   app.StatusPlanned,
		Ticket:   "PROJ-1",
		Target:   "UAT",
		Warnings: []string{"la sandbox UAT_SBX no está autenticada"},
	})
	want := "Status:  planned\n" +
		"Ticket:  PROJ-1\n" +
		"Target:  UAT\n" +
		"Warnings:\n" +
		"  - la sandbox UAT_SBX no está autenticada\n"
	if out.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", out.String(), want)
	}
}
