package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/runs"
)

const (
	runDelivered = "PROJ-1-to-UAT-20260105100000"
	runHeld      = "PROJ-2-to-UAT-20260104100000"
	runFailed    = "PROJ-3-to-QA-20260103100000"
	runDelta     = "delta-main-20260102100000"
	runOld       = "PROJ-9-to-UAT-20250101100000"

	runsShaA = "aaaaaaa1111111111111111111111111111111aa"
	runsShaB = "bbbbbbb2222222222222222222222222222222bb"
)

func runsDay(day int) time.Time { return time.Date(2026, time.January, day, 10, 0, 0, 0, time.UTC) }

// seedRunsStore writes a store with one run of each kind and returns its
// directory: delivered with a PR, held on a conflict, failed validation,
// standalone delta, and a record in the format of before the growth fields.
func seedRunsStore(t *testing.T) string {
	t.Helper()
	// Resolved, as the command resolves its roots: the report path is printed.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writePruneConfig(t, dir, 50, 30)
	w := runs.NewWriter(dir)
	save := func(rec runs.Record) {
		t.Helper()
		if err := w.Save(rec); err != nil {
			t.Fatalf("seeding %s: %v", rec.RunID, err)
		}
	}
	report := func(rec runs.Record, raw string) {
		t.Helper()
		save(rec)
		if _, err := w.AppendReport(rec.RunID, rec.Status, []byte(raw)); err != nil {
			t.Fatalf("seeding the report of %s: %v", rec.RunID, err)
		}
		// AppendReport stamps the record with the real clock.
		save(rec)
	}

	report(runs.Record{
		RunID: runDelivered, Ticket: "PROJ-1", Target: "UAT", Alias: "UAT_SBX", JobID: "0Af000000000001AAA",
		Status: "Succeeded", Phase: "done", PRUrl: "https://github.com/acme/repo/pull/12", Auto: true,
		Commits: []string{runsShaA, runsShaB}, CommitSubjects: []string{"PROJ-1 add A", "PROJ-1 add B"},
		CreatedAt: runsDay(5), UpdatedAt: runsDay(5).Add(time.Hour),
	}, `{"status":0,"result":{"status":"Succeeded","numberComponentsTotal":2,"numberComponentsDeployed":2}}`)
	save(runs.Record{
		RunID: runHeld, Ticket: "PROJ-2", Target: "UAT", Alias: "UAT_SBX", Phase: "git-conflict",
		HoldPoint: "cherry_pick_conflict", Auto: true, Commits: []string{runsShaA},
		CreatedAt: runsDay(4), UpdatedAt: runsDay(4),
	})
	report(runs.Record{
		RunID: runFailed, Ticket: "PROJ-3", Target: "QA", Alias: "QA_SBX", JobID: "0Af000000000003AAA",
		Status: "Failed", Phase: "validating", HoldPoint: "failed",
		CreatedAt: runsDay(3), UpdatedAt: runsDay(3),
	}, `{"status":1,"result":`+failedReport+`}`)
	save(runs.Record{
		RunID: runDelta, Ticket: "standalone-main", Target: "main", Mode: "delta",
		ManifestPath: "/tmp/package.xml", CreatedAt: runsDay(2), UpdatedAt: runsDay(2),
	})

	oldDir := filepath.Join(dir, ".deploydeck", "runs", runOld)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"schemaVersion":1,"runId":"` + runOld + `","ticket":"PROJ-9","target":"UAT","alias":"UAT_SBX",` +
		`"jobId":"0Af000000000009AAA","status":"Succeeded","createdAt":"2025-01-01T10:00:00Z","updatedAt":"2025-01-01T11:00:00Z"}`
	if err := os.WriteFile(filepath.Join(oldDir, "run.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runRunsCmd runs `deploydeck args...` from dir and returns stdout, stderr,
// the exit code and the error main would print.
func runRunsCmd(t *testing.T, dir string, args ...string) (stdout, stderr string, code int, err error) {
	t.Helper()
	t.Chdir(dir)
	var out, errOut bytes.Buffer
	root := newRootCmd(Deps{})
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err = root.Execute()
	var ee exitError
	if errors.As(err, &ee) {
		return out.String(), errOut.String(), ee.code, nil
	}
	return out.String(), errOut.String(), exitCodeFor(err), err
}

// decodeStrict fails unless raw is exactly one JSON document that fits v.
func decodeStrict(t *testing.T, raw string, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("stdout is not the expected JSON: %v\n%s", err, raw)
	}
	if rest, _ := io.ReadAll(dec.Buffered()); strings.TrimSpace(string(rest)) != "" || dec.More() {
		t.Fatalf("stdout carries more than the JSON document:\n%s", raw)
	}
}

// storeSnapshot is every file of the run store with its content.
func storeSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(filepath.Join(dir, ".deploydeck"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, rerr := os.ReadFile(path)
		b.WriteString(path + "\n" + string(raw) + "\n")
		return rerr
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestRunsList_JSON(t *testing.T) {
	dir := seedRunsStore(t)
	before := storeSnapshot(t, dir)

	stdout, stderr, code, err := runRunsCmd(t, dir, "runs", "list", "--json")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("runs list --json: code %d, err %v, stderr %q", code, err, stderr)
	}
	var got runListView
	decodeStrict(t, stdout, &got)

	want := runListView{Runs: []runView{
		{ID: runDelivered, Ticket: "PROJ-1", Target: "UAT", Org: "UAT_SBX", Mode: "promotion", Status: "Succeeded", Phase: "done",
			JobID: "0Af000000000001AAA", PRURL: "https://github.com/acme/repo/pull/12", Auto: true,
			CreatedAt: runsDay(5), UpdatedAt: runsDay(5).Add(time.Hour)},
		{ID: runHeld, Ticket: "PROJ-2", Target: "UAT", Org: "UAT_SBX", Mode: "promotion", Phase: "git-conflict",
			HoldPoint: "cherry_pick_conflict", Auto: true, CreatedAt: runsDay(4), UpdatedAt: runsDay(4)},
		{ID: runFailed, Ticket: "PROJ-3", Target: "QA", Org: "QA_SBX", Mode: "promotion", Status: "Failed", Phase: "validating",
			HoldPoint: "failed", JobID: "0Af000000000003AAA", CreatedAt: runsDay(3), UpdatedAt: runsDay(3)},
		{ID: runDelta, Ticket: "standalone-main", Target: "main", Mode: "delta", CreatedAt: runsDay(2), UpdatedAt: runsDay(2)},
		{ID: runOld, Ticket: "PROJ-9", Target: "UAT", Org: "UAT_SBX", Mode: "promotion", Status: "Succeeded", JobID: "0Af000000000009AAA",
			CreatedAt: time.Date(2025, time.January, 1, 10, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2025, time.January, 1, 11, 0, 0, 0, time.UTC)},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("runs =\n%+v\nwant\n%+v", got, want)
	}
	// The list carries no detail.
	if strings.Contains(stdout, `"commits"`) || strings.Contains(stdout, `"report"`) {
		t.Errorf("the list must not carry commits or reports:\n%s", stdout)
	}
	// The contract an agent parses: these names, auto always present.
	for _, name := range []string{`"id"`, `"ticket"`, `"target"`, `"org"`, `"mode"`, `"status"`, `"phase"`, `"holdPoint"`, `"jobId"`, `"prUrl"`, `"createdAt"`, `"updatedAt"`, `"auto": false`, `"auto": true`} {
		if !strings.Contains(stdout, name) {
			t.Errorf("the JSON lacks %s:\n%s", name, stdout)
		}
	}
	if after := storeSnapshot(t, dir); after != before {
		t.Error("runs list must not change the store")
	}
}

func TestRunsList_Human(t *testing.T) {
	dir := seedRunsStore(t)

	stdout, stderr, code, err := runRunsCmd(t, dir, "runs", "list")
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("runs list: code %d, err %v, stderr %q", code, err, stderr)
	}
	want := [][]string{
		{"ID", "MODE", "TICKET", "TARGET", "ORG", "STATUS", "PHASE", "HOLD", "PILOT", "JOB", "CREATED", "UPDATED", "PR"},
		{runDelivered, "promotion", "PROJ-1", "UAT", "UAT_SBX", "Succeeded", "done", "-", "auto", "0Af000000000001AAA", "2026-01-05T10:00:00Z", "2026-01-05T11:00:00Z", "https://github.com/acme/repo/pull/12"},
		{runHeld, "promotion", "PROJ-2", "UAT", "UAT_SBX", "-", "git-conflict", "cherry_pick_conflict", "auto", "-", "2026-01-04T10:00:00Z", "2026-01-04T10:00:00Z", "-"},
		{runFailed, "promotion", "PROJ-3", "QA", "QA_SBX", "Failed", "validating", "failed", "manual", "0Af000000000003AAA", "2026-01-03T10:00:00Z", "2026-01-03T10:00:00Z", "-"},
		{runDelta, "delta", "standalone-main", "main", "-", "-", "-", "-", "manual", "-", "2026-01-02T10:00:00Z", "2026-01-02T10:00:00Z", "-"},
		{runOld, "promotion", "PROJ-9", "UAT", "UAT_SBX", "Succeeded", "-", "-", "manual", "0Af000000000009AAA", "2025-01-01T10:00:00Z", "2025-01-01T11:00:00Z", "-"},
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("the table has %d line(s), want %d:\n%s", len(lines), len(want), stdout)
	}
	for i, line := range lines {
		if got := strings.Fields(line); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("line %d = %q\nwant  %q", i, got, want[i])
		}
		if line != strings.TrimRight(line, " ") {
			t.Errorf("line %d ends in spaces: %q", i, line)
		}
	}
	// Columns line up: every ticket starts where the TICKET header does.
	col := strings.Index(lines[0], "TICKET")
	for i, line := range lines[1:] {
		if len(line) <= col || line[col-1] != ' ' || line[col] == ' ' {
			t.Errorf("row %d is not aligned under TICKET:\n%s", i+1, stdout)
		}
	}
}

func TestRunsList_EmptyStore(t *testing.T) {
	dir := t.TempDir()
	writePruneConfig(t, dir, 50, 30)

	stdout, _, code, err := runRunsCmd(t, dir, "runs", "list")
	if err != nil || code != 0 || stdout != "No runs.\n" {
		t.Errorf("runs list: code %d, err %v, stdout %q", code, err, stdout)
	}
	stdout, _, code, err = runRunsCmd(t, dir, "runs", "list", "--json")
	if err != nil || code != 0 || stdout != "{\n  \"runs\": []\n}\n" {
		t.Errorf("runs list --json: code %d, err %v, stdout %q", code, err, stdout)
	}
	if _, err := os.Stat(filepath.Join(dir, ".deploydeck")); !os.IsNotExist(err) {
		t.Errorf("listing an empty store must create nothing (stat err = %v)", err)
	}
}

func TestRunsShow_JSON(t *testing.T) {
	dir := seedRunsStore(t)
	before := storeSnapshot(t, dir)
	show := func(id string) runView {
		t.Helper()
		stdout, stderr, code, err := runRunsCmd(t, dir, "runs", "show", id, "--json")
		if err != nil || code != 0 || stderr != "" {
			t.Fatalf("runs show %s --json: code %d, err %v, stderr %q", id, code, err, stderr)
		}
		var got runView
		decodeStrict(t, stdout, &got)
		return got
	}
	reportOf := func(id string) string {
		return filepath.Join(dir, ".deploydeck", "runs", id, "report-001.json")
	}

	want := runView{
		ID: runDelivered, Ticket: "PROJ-1", Target: "UAT", Org: "UAT_SBX", Mode: "promotion", Status: "Succeeded", Phase: "done",
		JobID: "0Af000000000001AAA", PRURL: "https://github.com/acme/repo/pull/12", Auto: true,
		CreatedAt: runsDay(5), UpdatedAt: runsDay(5).Add(time.Hour),
		Commits:    []runCommit{{SHA: runsShaA, Subject: "PROJ-1 add A"}, {SHA: runsShaB, Subject: "PROJ-1 add B"}},
		ReportPath: reportOf(runDelivered),
		Report:     &app.ValidationSummary{Status: "Succeeded", Summary: "Validación exitosa", ComponentsTotal: 2, ComponentsDeployed: 2},
	}
	if got := show(runDelivered); !reflect.DeepEqual(got, want) {
		t.Errorf("delivered run =\n%+v (report %+v)\nwant\n%+v", got, got.Report, want)
	}

	held := show(runHeld)
	if held.HoldPoint != "cherry_pick_conflict" || held.Phase != "git-conflict" || !held.Auto || held.Report != nil || held.ReportPath != "" ||
		!reflect.DeepEqual(held.Commits, []runCommit{{SHA: runsShaA}}) {
		t.Errorf("held run = %+v", held)
	}

	failed := show(runFailed)
	if failed.Status != "Failed" || failed.Auto || failed.ReportPath != reportOf(runFailed) || failed.Report == nil {
		t.Fatalf("failed run = %+v", failed)
	}
	if r := failed.Report; r.Summary != "Falló por errores de metadata: 1 componente(s)" || r.ComponentErrors != 1 || r.TestErrors != 1 ||
		len(r.ComponentFailures) != 1 || r.ComponentFailures[0].Component != "A" || len(r.TestFailures) != 1 || r.TestFailures[0].Class != "ATest" {
		t.Errorf("report of the failed run = %+v", r)
	}

	if d := show(runDelta); d.Mode != "delta" || d.Ticket != "standalone-main" || d.Target != "main" || d.JobID != "" || d.Report != nil || d.Auto {
		t.Errorf("delta run = %+v", d)
	}
	if o := show(runOld); o.Mode != "promotion" || o.Status != "Succeeded" || o.JobID != "0Af000000000009AAA" || o.Auto || o.Commits != nil || o.Report != nil ||
		!o.UpdatedAt.Equal(time.Date(2025, time.January, 1, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("old-format run = %+v", o)
	}
	if after := storeSnapshot(t, dir); after != before {
		t.Error("runs show must not change the store")
	}
}

func TestRunsShow_Human(t *testing.T) {
	dir := seedRunsStore(t)

	stdout, stderr, code, err := runRunsCmd(t, dir, "runs", "show", runDelivered)
	if err != nil || code != 0 || stderr != "" {
		t.Fatalf("runs show: code %d, err %v, stderr %q", code, err, stderr)
	}
	want := "Run:     " + runDelivered + "\n" +
		"Mode:    promotion\n" +
		"Ticket:  PROJ-1\n" +
		"Target:  UAT\n" +
		"Org:     UAT_SBX\n" +
		"Status:  Succeeded\n" +
		"Phase:   done\n" +
		"Job:     0Af000000000001AAA\n" +
		"PR:      https://github.com/acme/repo/pull/12\n" +
		"Pilot:   auto\n" +
		"Created: 2026-01-05T10:00:00Z\n" +
		"Updated: 2026-01-05T11:00:00Z\n" +
		"Commits:\n" +
		"  1. aaaaaaa  PROJ-1 add A\n" +
		"  2. bbbbbbb  PROJ-1 add B\n" +
		"Report:  " + filepath.Join(dir, ".deploydeck", "runs", runDelivered, "report-001.json") + "\n" +
		"Result:  Succeeded: Validación exitosa\n" +
		"Components: 2/2 (errors: 0)\n" +
		"Tests:   0/0 (errors: 0)\n"
	if stdout != want {
		t.Errorf("human form =\n%s\nwant\n%s", stdout, want)
	}

	stdout, _, code, err = runRunsCmd(t, dir, "runs", "show", runHeld)
	want = "Run:     " + runHeld + "\n" +
		"Mode:    promotion\n" +
		"Ticket:  PROJ-2\n" +
		"Target:  UAT\n" +
		"Org:     UAT_SBX\n" +
		"Phase:   git-conflict\n" +
		"Hold:    cherry_pick_conflict\n" +
		"Pilot:   auto\n" +
		"Created: 2026-01-04T10:00:00Z\n" +
		"Updated: 2026-01-04T10:00:00Z\n" +
		"Commits:\n" +
		"  1. aaaaaaa\n"
	if err != nil || code != 0 || stdout != want {
		t.Errorf("held run: code %d, err %v\n%s\nwant\n%s", code, err, stdout, want)
	}

	stdout, _, _, _ = runRunsCmd(t, dir, "runs", "show", runFailed)
	for _, part := range []string{
		"Pilot:   manual\n",
		"Result:  Failed: Falló por errores de metadata: 1 componente(s)\n",
		"Component failures:\n  - A (ApexClass): Variable does not exist: foo classes/A.cls:12:5\n",
		"Test failures:\n  - ATest.testInsert: Assertion failed\n",
	} {
		if !strings.Contains(stdout, part) {
			t.Errorf("the failed run lacks %q:\n%s", part, stdout)
		}
	}
}

func TestRunsShow_Errors(t *testing.T) {
	dir := seedRunsStore(t)
	before := storeSnapshot(t, dir)

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"runs", "show", "nope"}, `runs show: run "nope" not found`},
		{[]string{"runs", "show", "../runs/" + runDelivered}, `runs show: "../runs/` + runDelivered + `" is not a run id`},
		{[]string{"runs", "show", ".."}, `runs show: ".." is not a run id`},
	} {
		stdout, _, code, err := runRunsCmd(t, dir, tc.args...)
		if err == nil || err.Error() != tc.want || code != 1 || stdout != "" {
			t.Errorf("%v: code %d, err %v, stdout %q\nwant the error %s", tc.args, code, err, stdout, tc.want)
		}

		// With --json the error is the document, and stderr stays empty.
		stdout, stderr, code, err := runRunsCmd(t, dir, append(tc.args, "--json")...)
		var doc jsonError
		if err != nil {
			t.Errorf("%v --json: the error must be printed as JSON, got %v", tc.args, err)
			continue
		}
		decodeStrict(t, stdout, &doc)
		if doc.Error != tc.want || code != 1 || stderr != "" {
			t.Errorf("%v --json: code %d, error %q, stderr %q", tc.args, code, doc.Error, stderr)
		}
	}

	// show takes exactly one id.
	if _, _, code, err := runRunsCmd(t, dir, "runs", "show"); err == nil || code != 1 {
		t.Errorf("runs show without an id: code %d, err %v", code, err)
	}
	// A missing configuration fails like `runs prune`.
	if _, _, code, err := runRunsCmd(t, t.TempDir(), "runs", "list"); err == nil || code != 1 || !strings.HasPrefix(err.Error(), "runs list: ") {
		t.Errorf("runs list without a configuration: code %d, err %v", code, err)
	}
	if after := storeSnapshot(t, dir); after != before {
		t.Error("a failing runs command must not change the store")
	}
}

func TestRunsCmd_ListAndShowRegisteredNextToPrune(t *testing.T) {
	root := newRootCmd(Deps{})
	for _, name := range []string{"list", "show", "prune"} {
		c, _, err := root.Find([]string{"runs", name})
		if err != nil || c.Name() != name {
			t.Errorf("`runs %s` is not registered: %v", name, err)
		}
	}
	for _, name := range []string{"list", "show"} {
		c, _, _ := root.Find([]string{"runs", name})
		if c.Flags().Lookup("json") == nil {
			t.Errorf("`runs %s` should define --json", name)
		}
	}
	prune, _, _ := root.Find([]string{"runs", "prune"})
	if prune.Flags().Lookup("json") != nil {
		t.Error("`runs prune` stays as it is")
	}
}
