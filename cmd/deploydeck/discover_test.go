package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/git"
)

func runDiscoverCLI(t *testing.T, dir string, args ...string) (stdout, stderr string, code int, err error) {
	t.Helper()
	t.Chdir(dir)
	var out, errOut bytes.Buffer
	root := newRootCmd(Deps{})
	root.SetOut(&out)
	root.SetErr(&errOut)
	err = execute(context.Background(), root, append([]string{"discover"}, args...))
	var ee exitError
	if errors.As(err, &ee) {
		return out.String(), errOut.String(), ee.code, nil
	}
	return out.String(), errOut.String(), exitCodeFor(err), err
}

func TestDiscover_JSONFromFeatureBranch(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	planGit(t, e.dir, "checkout", "-b", "feature/PROJ-1", "origin/feature/PROJ-1")

	stdout, stderr, code, err := runDiscoverCLI(t, e.dir, "--json")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}

	var res discoverResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}

	if res.GitRoot != e.dir || res.ProjectDir != e.dir || res.ArtifactsRoot != e.dir || res.ConfigDir != e.dir {
		t.Errorf("roots mismatch: %+v (want %s)", res, e.dir)
	}
	if res.ConfigPath != filepath.Join(e.dir, "deploydeck.yaml") {
		t.Errorf("configPath = %q", res.ConfigPath)
	}
	if res.CurrentBranch != "feature/PROJ-1" {
		t.Errorf("currentBranch = %q, want feature/PROJ-1", res.CurrentBranch)
	}
	if res.SuggestedTicket != "PROJ-1" || res.Ticket != "PROJ-1" {
		t.Errorf("suggestedTicket=%q ticket=%q, want PROJ-1", res.SuggestedTicket, res.Ticket)
	}
	if res.SourceBranch != "feature/PROJ-1" {
		t.Errorf("sourceBranch = %q, want feature/PROJ-1", res.SourceBranch)
	}
	if len(res.CandidateBranches) != 1 || res.CandidateBranches[0].Name != "feature/PROJ-1" || res.CandidateBranches[0].Remote {
		t.Errorf("candidateBranches = %+v", res.CandidateBranches)
	}
	if len(res.Targets) != 2 {
		t.Fatalf("targets = %+v, want 2", res.Targets)
	}
	// Sorted by environment key: qa, uat.
	if res.Targets[0].Environment != "qa" || res.Targets[0].Branch != "QA" || res.Targets[0].Org != "QA_SBX" || res.Targets[0].Auto || !res.Targets[0].SandboxResolved {
		t.Errorf("targets[0] = %+v", res.Targets[0])
	}
	if res.Targets[1].Environment != "uat" || res.Targets[1].Branch != "UAT" || res.Targets[1].Org != "UAT_SBX" || !res.Targets[1].Auto || !res.Targets[1].SandboxResolved {
		t.Errorf("targets[1] = %+v", res.Targets[1])
	}
	if len(res.Commits) != 2 {
		t.Fatalf("commits = %+v, want 2", res.Commits)
	}
	for _, c := range res.Commits {
		if c.SHA == "" || c.ShortSHA == "" || c.Subject == "" || c.Author != "ana" || c.Date == "" {
			t.Errorf("incomplete commit fields: %+v", c)
		}
		if _, err := time.Parse(time.RFC3339, c.Date); err != nil {
			t.Errorf("commit date %q is not RFC3339: %v", c.Date, err)
		}
		if !c.Selectable || c.Merge || c.AlreadyApplied {
			t.Errorf("unexpected flags on commit: %+v", c)
		}
	}
	if res.Warnings == nil {
		t.Error("warnings should be [] not null")
	}
}

func TestDiscover_JSONWithTargetClassifiesCommits(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	// On main there is no ticket in the branch name; pass --ticket and --target.
	stdout, stderr, code, err := runDiscoverCLI(t, e.dir, "--json", "--ticket", "PROJ-1", "--target", "UAT")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}

	var res discoverResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if res.SuggestedTicket != "" || res.Ticket != "PROJ-1" || res.Target != "UAT" {
		t.Errorf("got suggested=%q ticket=%q target=%q", res.SuggestedTicket, res.Ticket, res.Target)
	}
	if res.SourceBranch != "origin/feature/PROJ-1" {
		t.Errorf("sourceBranch = %q, want origin/feature/PROJ-1", res.SourceBranch)
	}
	if len(res.Commits) != 2 {
		t.Fatalf("commits = %+v, want 2", res.Commits)
	}
	// Topo-ordered oldest first by CommitsInRange.
	if res.Commits[0].Subject != "PROJ-1 add A" || res.Commits[1].Subject != "PROJ-1 add B" {
		t.Errorf("unexpected order: %+v", res.Commits)
	}
	for _, c := range res.Commits {
		if c.Equivalence != "pending" || c.AlreadyApplied || !c.Selectable {
			t.Errorf("unexpected classification: %+v", c)
		}
	}
}

func TestDiscover_JSONFallbackWhenRangeFails(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, stderr, code, err := runDiscoverCLI(t, e.dir, "--json", "--ticket", "PROJ-1", "--target", "NONEXISTENT", "--source", "origin/feature/PROJ-1")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}

	var res discoverResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "unavailable") {
		t.Errorf("expected range warning, got %+v", res.Warnings)
	}
	if len(res.Commits) != 2 {
		t.Errorf("expected fallback SearchCommits to return 2 commits, got %+v", res.Commits)
	}
}

func TestDiscover_JSONNoTicketReturnsEmptyArrays(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, stderr, code, err := runDiscoverCLI(t, e.dir, "--json")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}

	if !strings.Contains(stdout, `"candidateBranches": []`) ||
		!strings.Contains(stdout, `"commits": []`) ||
		!strings.Contains(stdout, `"warnings": []`) {
		t.Errorf("expected empty JSON arrays (never null):\n%s", stdout)
	}
}

func TestDiscover_JSONMissingConfigReturnsErrorDoc(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, code, err := runDiscoverCLI(t, dir, "--json")
	if err != nil || code != 1 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}
	var doc jsonError
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("invalid error JSON: %v\n%s", err, stdout)
	}
	if doc.Error == "" {
		t.Errorf("expected non-empty error message in %s", stdout)
	}
}

func TestDiscover_JSONFlagErrorReturnsErrorDoc(t *testing.T) {
	stdout, stderr, code, err := runDiscoverCLI(t, t.TempDir(), "--bogus", "--json")
	if err != nil || code != 1 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}
	var doc jsonError
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("invalid error JSON: %v\n%s", err, stdout)
	}
	if doc.Error != "unknown flag: --bogus" {
		t.Errorf("error = %q, want unknown flag: --bogus", doc.Error)
	}
}

func TestDiscover_HumanOutput(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	planGit(t, e.dir, "checkout", "-b", "feature/PROJ-1", "origin/feature/PROJ-1")

	stdout, stderr, code, err := runDiscoverCLI(t, e.dir)
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("code=%d err=%v stderr=%q stdout=%s", code, err, stderr, stdout)
	}
	for _, want := range []string{"Current branch:", "feature/PROJ-1", "Suggested ticket:", "PROJ-1", "Targets:", "UAT_SBX", "Commits:", "PROJ-1 add A"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in output:\n%s", want, stdout)
		}
	}
}

func TestDiscover_Helpers(t *testing.T) {
	if got := equivalenceName(git.NotApplied); got != "pending" {
		t.Errorf("NotApplied = %q", got)
	}
	if got := equivalenceName(git.AlreadyAppliedBySHA); got != "sha" {
		t.Errorf("AlreadyAppliedBySHA = %q", got)
	}
	if got := equivalenceName(git.EquivalentByCherry); got != "cherry" {
		t.Errorf("EquivalentByCherry = %q", got)
	}
	if got := equivalenceName(git.EquivalentByPatchID); got != "patch_id" {
		t.Errorf("EquivalentByPatchID = %q", got)
	}
	if !strings.HasPrefix(formatCommitDate(time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("X", 3600))), "2026-01-02T02:04:05Z") {
		t.Errorf("expected UTC RFC3339 date")
	}
	if formatCommitDate(time.Time{}) != "" {
		t.Errorf("expected empty date for zero time")
	}
}
