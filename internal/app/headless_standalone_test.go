package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/delta"
	execpkg "github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// standaloneSteps calls step until it launches the mode, feeding each
// command's message back, the way the headless driver does.
func standaloneSteps(t *testing.T, m Model, step func(Model) (Model, tea.Cmd, bool, error)) (Model, tea.Cmd, error) {
	t.Helper()
	for i := 0; i < 8; i++ {
		next, cmd, launched, err := step(m)
		if err != nil {
			return next, nil, err
		}
		if launched {
			return next, cmd, nil
		}
		m = next
		if cmd = withoutTicks(cmd); cmd != nil {
			m = advance(t, m, cmd())
		}
	}
	t.Fatal("the standalone mode was never launched")
	return m, nil, nil
}

func TestApplyDelta_PicksTheBaseAndLaunchesTheDelta(t *testing.T) {
	branches := []git.Branch{{Name: "main"}, {Name: "origin/main", Remote: true}, {Name: "origin/release/1.0", Remote: true}}

	for _, base := range []string{"release/1.0", "origin/release/1.0"} {
		m := deltaSourceSelectModel(branches, 0)
		next, cmd, launched, err := m.ApplyDelta(base)
		if err != nil || !launched || cmd == nil {
			t.Fatalf("ApplyDelta(%q): launched %v, cmd nil %v, err %v", base, launched, cmd == nil, err)
		}
		if next.State() != StateDeltaGeneration || next.Plan().TargetBranch != "release/1.0" || next.Plan().Ticket != "standalone-release-1.0" {
			t.Errorf("ApplyDelta(%q): state %v, plan %+v", base, next.State(), next.Plan())
		}
	}
}

func TestApplyDelta_Errors(t *testing.T) {
	branches := []git.Branch{{Name: "main"}, {Name: "origin/main", Remote: true}}

	m := deltaSourceSelectModel(branches, 1)
	next, cmd, launched, err := m.ApplyDelta("nope")
	if err == nil || err.Error() != `unknown base branch "nope": it is neither a local branch nor a branch of origin` {
		t.Errorf("unknown base: err = %v", err)
	}
	if launched || cmd != nil || next.State() != StateDeltaSourceSelect || next.branchCursor != 1 {
		t.Errorf("a refused base must leave the model as it was: launched %v, state %v, cursor %d", launched, next.State(), next.branchCursor)
	}

	if _, _, _, err := m.ApplyDelta("  "); err == nil || err.Error() != "a base branch is required" {
		t.Errorf("empty base: err = %v", err)
	}

	// The menu refuses a standalone delta in the middle of a cherry-pick.
	menu := freshAtMainMenu(t, Deps{Dir: "/repo", Config: testConfig()})
	menu.repoState.InProgress = true
	if _, _, _, err := menu.ApplyDelta("main"); err == nil ||
		err.Error() != "the standalone delta cannot start: resuelve el cherry-pick en curso antes de iniciar un delta independiente" {
		t.Errorf("pick in progress: err = %v", err)
	}

	// A branch list that could not be read is the error, not an unknown base.
	menu = freshAtMainMenu(t, Deps{Dir: "/repo", Config: testConfig()})
	_, _, err = standaloneSteps(t, menu, func(m Model) (Model, tea.Cmd, bool, error) { return m.ApplyDelta("main") })
	if err == nil || !strings.HasPrefix(err.Error(), "no se pudieron listar las ramas: ") {
		t.Errorf("unreadable branch list: err = %v", err)
	}

	busy := deltaSourceSelectModel(branches, 0)
	busy.state = StateDeltaGeneration
	if _, _, _, err := busy.ApplyDelta("main"); !errors.Is(err, errNotWaiting) {
		t.Errorf("a busy model: err = %v", err)
	}
}

func TestOutcome_StandaloneDelta(t *testing.T) {
	dir := t.TempDir()
	writer := runs.NewWriter(dir)
	m := New(Deps{Dir: dir, Config: validationConfig(), Runs: writer, Now: (&fakeClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}).now})
	m.state = StateDeltaSourceSelect
	m.standaloneMode = "delta"
	m.branchList = []git.Branch{{Name: "origin/main", Remote: true}}

	m, _, launched, err := m.ApplyDelta("main")
	if err != nil || !launched {
		t.Fatalf("ApplyDelta: launched %v, err %v", launched, err)
	}
	if m.Waiting() {
		t.Fatal("a delta being generated does not wait for a key")
	}

	result := delta.Result{PackageXMLPath: filepath.Join(dir, "package.xml"), DestructiveChangesPath: filepath.Join(dir, "destructiveChanges.xml")}
	summary := delta.PackageSummary{
		Types:             []delta.MetadataTypeSummary{{Name: "ApexClass", Count: 2}, {Name: "Profile", Count: 1}},
		DestructiveTypes:  []delta.MetadataTypeSummary{{Name: "CustomField", Count: 3}},
		HasDestructive:    true,
		SensitiveTypes:    []string{"Profile", "CustomField"},
		OutsideSourceDirs: []string{"docs/readme.md"},
	}
	done := advance(t, m, deltaDoneMsg{result: result, summary: summary})

	out := done.Outcome()
	want := Outcome{
		Status:                 StatusDelivered,
		Mode:                   ModeDelta,
		Ticket:                 "standalone-main",
		Target:                 "main",
		Screen:                 "package_review",
		RunID:                  "delta-main-20260102030405",
		PackageXMLPath:         result.PackageXMLPath,
		DestructiveChangesPath: result.DestructiveChangesPath,
		Package: &OutcomePackage{
			Types:             []OutcomePackageType{{Name: "ApexClass", Members: 2}, {Name: "Profile", Members: 1}},
			DestructiveTypes:  []OutcomePackageType{{Name: "CustomField", Members: 3}},
			SensitiveTypes:    []string{"Profile", "CustomField"},
			OutsideSourceDirs: []string{"docs/readme.md"},
		},
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("outcome =\n%+v\nwant\n%+v", out, want)
	}
	if out.ExitCode() != 0 {
		t.Errorf("a generated delta exits %d, want 0", out.ExitCode())
	}

	// An empty package is still a generated one: the summary says so.
	empty := advance(t, m, deltaDoneMsg{result: delta.Result{PackageXMLPath: result.PackageXMLPath}, summary: delta.PackageSummary{Empty: true}})
	out = empty.Outcome()
	if out.Status != StatusDelivered || out.Package == nil || !out.Package.Empty || out.Package.Types == nil || len(out.AllowedActions) != 0 || out.HoldReason != "" {
		t.Errorf("empty delta outcome = %+v (package %+v)", out, out.Package)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"package":{"types":[],"empty":true}`) || !strings.Contains(string(raw), `"mode":"delta"`) {
		t.Errorf("JSON of an empty delta = %s", raw)
	}

	failed := advance(t, m, deltaDoneMsg{err: errors.New("sgd exploded")})
	out = failed.Outcome()
	if out.Status != StatusError || out.Error != "sgd exploded" || out.ExitCode() != 1 || out.Package != nil || out.HoldReason != "" || len(out.Steps) != 0 {
		t.Errorf("failed delta outcome = %+v", out)
	}
}

// standaloneValidated drives the standalone validation of a real manifest
// against target over a fake sf, up to the job's terminal report.
func standaloneValidated(t *testing.T, terminalStatus string) (Model, string, *runs.Writer) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "package.xml")
	if err := os.WriteFile(path, []byte(validPackageXML), 0o644); err != nil {
		t.Fatal(err)
	}
	writer := runs.NewWriter(dir)
	clk := &fakeClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	sf := fakeStandaloneValidateSF(t, path, "UAT_SBX", "RunLocalTests", "0Af000000000STANDALONE", terminalStatus)
	deps := Deps{Dir: dir, Config: standaloneValidateConfig(), SF: sf, Runs: writer, Now: clk.now}

	m, cmd, err := standaloneSteps(t, freshAtMainMenu(t, deps), func(m Model) (Model, tea.Cmd, bool, error) {
		return m.ApplyValidation(path, "UAT")
	})
	if err != nil || cmd == nil {
		t.Fatalf("ApplyValidation: cmd nil %v, err %v", cmd == nil, err)
	}
	if m.State() != StateValidationStart || m.Plan().SandboxAlias != "UAT_SBX" || m.Plan().TestLevel != "RunLocalTests" || m.Plan().PackageXMLPath != path {
		t.Fatalf("launched validation: state %v, plan %+v", m.State(), m.Plan())
	}
	m = advance(t, m, run(t, cmd))
	if m.State() != StateValidationPolling {
		t.Fatalf("after the job id the flow polls, got %v", m.State())
	}
	return advance(t, m, run(t, m.reportCmd())), path, writer
}

func TestOutcome_StandaloneValidation(t *testing.T) {
	for _, tc := range []struct {
		terminal, status, screen string
		exit                     int
	}{
		{"Succeeded", StatusDelivered, "succeeded", 0},
		{"Failed", StatusValidationFailed, "failed", 3},
		{"Canceled", StatusCanceled, "canceled", 3},
	} {
		m, path, writer := standaloneValidated(t, tc.terminal)
		out := m.Outcome()

		if out.Status != tc.status || out.ExitCode() != tc.exit || out.Screen != tc.screen {
			t.Errorf("%s: status %q exit %d screen %q, want %q %d %q", tc.terminal, out.Status, out.ExitCode(), out.Screen, tc.status, tc.exit, tc.screen)
		}
		if out.Mode != ModeValidate || out.Org != "UAT_SBX" || out.JobID != "0Af000000000STANDALONE" || out.PackageXMLPath != path ||
			out.RunID != "validate-UAT_SBX-20260102030405" {
			t.Errorf("%s: outcome = %+v", tc.terminal, out)
		}
		if len(out.AllowedActions) != 0 || out.HoldReason != "" || len(out.Steps) != 0 || out.Package != nil || out.PRURL != "" {
			t.Errorf("%s: a standalone validation waits for nothing and delivers no PR: %+v", tc.terminal, out)
		}
		if out.Validation == nil || out.Validation.Status != tc.terminal || out.Validation.ComponentsTotal != 5 || out.Validation.ComponentsDeployed != 5 {
			t.Errorf("%s: validation = %+v", tc.terminal, out.Validation)
		}
		rec, err := writer.Load(out.RunID)
		if err != nil || rec.Mode != "validate" {
			t.Fatalf("%s: run record %+v, err %v", tc.terminal, rec, err)
		}
		if want := filepath.Join(filepath.Dir(path), ".deploydeck", "runs", out.RunID, "report-001.json"); out.ReportPath != want {
			t.Errorf("%s: reportPath = %q, want %q", tc.terminal, out.ReportPath, want)
		}
	}
}

func TestOutcome_StandaloneValidationThatCouldNotStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "package.xml")
	if err := os.WriteFile(path, []byte(validPackageXML), 0o644); err != nil {
		t.Fatal(err)
	}
	// A sf with no canned answer: the validation cannot be started.
	deps := Deps{Dir: dir, Config: standaloneValidateConfig(), SF: salesforce.New(execpkg.NewFakeRunner()), Runs: runs.NewWriter(dir)}
	m, cmd, err := standaloneSteps(t, freshAtMainMenu(t, deps), func(m Model) (Model, tea.Cmd, bool, error) {
		return m.ApplyValidation(path, "UAT")
	})
	if err != nil {
		t.Fatalf("ApplyValidation: %v", err)
	}
	m = advance(t, m, run(t, cmd))

	out := m.Outcome()
	if out.Status != StatusError || out.Error == "" || out.ExitCode() != 1 || out.Validation != nil || out.HoldReason != "" {
		t.Errorf("outcome = %+v", out)
	}
	if !m.Waiting() {
		t.Error("a validation that could not start waits")
	}
}

func TestApplyValidation_Errors(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "package.xml")
	if err := os.WriteFile(good, []byte(validPackageXML), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.xml")
	if err := os.WriteFile(bad, []byte("not xml at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	fr := execpkg.NewFakeRunner()
	writer := runs.NewWriter(dir)
	deps := Deps{Dir: dir, Config: standaloneValidateConfig(), SF: salesforce.New(fr), Runs: writer}

	for _, tc := range []struct {
		name, manifest, target, want string
		prefix                       bool
	}{
		{name: "no manifest", manifest: " ", target: "UAT", want: "a manifest is required"},
		{name: "no target", manifest: good, target: "", want: "a target branch is required"},
		{name: "unknown target", manifest: good, target: "PROD", want: `unknown target "PROD"; valid targets: INT, UAT`},
		{name: "missing manifest", manifest: filepath.Join(dir, "nope.xml"), target: "UAT",
			want: `manifest "` + filepath.Join(dir, "nope.xml") + `" was not accepted: no se pudo leer el package.xml: `, prefix: true},
		{name: "malformed manifest", manifest: bad, target: "UAT",
			want: `manifest "` + bad + `" was not accepted: no se pudo leer el package.xml: `, prefix: true},
	} {
		_, _, err := standaloneSteps(t, freshAtMainMenu(t, deps), func(m Model) (Model, tea.Cmd, bool, error) {
			return m.ApplyValidation(tc.manifest, tc.target)
		})
		switch {
		case err == nil:
			t.Errorf("%s: no error", tc.name)
		case tc.prefix && !strings.HasPrefix(err.Error(), tc.want):
			t.Errorf("%s: err = %q, want the prefix %q", tc.name, err, tc.want)
		case !tc.prefix && err.Error() != tc.want:
			t.Errorf("%s: err = %q, want %q", tc.name, err, tc.want)
		}
	}
	if n := len(fr.Calls); n != 0 {
		t.Errorf("a refused validation must not reach sf, got %d call(s)", n)
	}
	if recs, _ := writer.List(); len(recs) != 0 {
		t.Errorf("a refused validation must leave no run, got %d", len(recs))
	}

	menu := freshAtMainMenu(t, deps)
	menu.repoState.InProgress = true
	if _, _, _, err := menu.ApplyValidation(good, "UAT"); err == nil ||
		err.Error() != "the standalone validation cannot start: resuelve el cherry-pick en curso antes de iniciar una validación independiente" {
		t.Errorf("pick in progress: err = %v", err)
	}
}

func TestSummarizeReport(t *testing.T) {
	report := salesforce.DeployReport{
		Status:                   "Failed",
		NumberComponentsTotal:    4,
		NumberComponentsDeployed: 3,
		NumberComponentErrors:    1,
		NumberTestsTotal:         10,
		NumberTestsCompleted:     9,
		NumberTestErrors:         1,
		ComponentFailures: []salesforce.ComponentFailure{
			{Component: "AccountService", Type: "ApexClass", Message: "Variable does not exist:\tfoo\x1b[31m", FileName: "classes/AccountService.cls", LineNumber: 12, ColumnNumber: 5, ProblemType: "Error"},
		},
		TestFailures: []salesforce.TestFailure{
			{Class: "AccountServiceTest", Method: "testInsert", Message: "Assertion failed", StackTrace: "Class.AccountServiceTest.testInsert: line 8\nClass.Other: line 1"},
		},
		CodeCoverageWarnings: []salesforce.CodeCoverageWarning{{Message: "Average test coverage across all Apex Classes is 60%, at least 75% test coverage is required."}},
	}

	got := SummarizeReport(report)
	want := ValidationSummary{
		Status:             "Failed",
		Summary:            "Falló por errores de metadata: 1 componente(s)",
		ComponentsTotal:    4,
		ComponentsDeployed: 3,
		ComponentErrors:    1,
		TestsTotal:         10,
		TestsCompleted:     9,
		TestErrors:         1,
		ComponentFailures: []ValidationComponentFailure{
			{Component: "AccountService", Type: "ApexClass", Message: "Variable does not exist: foo[31m", File: "classes/AccountService.cls", Line: 12, Column: 5, ProblemType: "Error"},
		},
		TestFailures: []ValidationTestFailure{
			{Class: "AccountServiceTest", Method: "testInsert", Message: "Assertion failed", StackTrace: "Class.AccountServiceTest.testInsert: line 8"},
		},
		CoverageWarnings: []ValidationCoverageWarning{{Message: "Average test coverage across all Apex Classes is 60%, at least 75% test coverage is required."}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("summary =\n%+v\nwant\n%+v", got, want)
	}

	ok := SummarizeReport(salesforce.DeployReport{Status: "Succeeded", NumberComponentsTotal: 1, NumberComponentsDeployed: 1})
	if ok.Summary != "Validación exitosa" || ok.ComponentFailures != nil || ok.TestFailures != nil {
		t.Errorf("succeeded summary = %+v", ok)
	}
	canceled := SummarizeReport(salesforce.DeployReport{Status: "Canceled", CanceledByName: "Ana"})
	if canceled.Summary != "Cancelado por Ana" || canceled.CanceledBy != "Ana" {
		t.Errorf("canceled summary = %+v", canceled)
	}
	org := SummarizeReport(salesforce.DeployReport{Status: "Failed", ErrorMessage: "UNKNOWN_EXCEPTION", ErrorStatusCode: "UNKNOWN"})
	if org.ErrorMessage != "UNKNOWN_EXCEPTION" || org.ErrorStatusCode != "UNKNOWN" || org.Summary != "Falló: UNKNOWN_EXCEPTION" {
		t.Errorf("org error summary = %+v", org)
	}
}

// A promotion's outcome carries none of the standalone fields.
func TestOutcome_PromotionHasNoStandaloneFields(t *testing.T) {
	m := reviewedModel(t, Deps{Dir: "/repo", Config: validationConfig()}, false)
	out := m.Outcome()
	if out.Mode != "" || out.Package != nil || out.Validation != nil || out.PackageXMLPath != "" || out.DestructiveChangesPath != "" {
		t.Errorf("promotion outcome = %+v", out)
	}
	if out.Status != StatusHeld || len(out.AllowedActions) == 0 || len(out.Steps) == 0 {
		t.Errorf("a promotion on its package review is held with its timeline: %+v", out)
	}
}
