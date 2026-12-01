package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/exec"
)

// manifestRel is where the tests keep the manifest to validate: under the
// ignored .deploydeck/, so the working tree stays clean.
const manifestRel = ".deploydeck/pkg/package.xml"

func writeManifest(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(manifestRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(agentPackageXML), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// reportAnswers scripts the deploy report of the validation job.
func reportAnswers(result string) func(exec.CommandRequest) (exec.CommandResult, bool) {
	return func(req exec.CommandRequest) (exec.CommandResult, bool) {
		if sfArgs(req, "project", "deploy", "report") {
			return exec.CommandResult{Stdout: []byte(`{"status":0,"result":` + result + `}`)}, true
		}
		return exec.CommandResult{}, false
	}
}

const failedReport = `{"status":"Failed","numberComponentsTotal":2,"numberComponentsDeployed":1,"numberComponentErrors":1,
"numberTestsTotal":4,"numberTestsCompleted":3,"numberTestErrors":1,
"details":{"componentFailures":[{"fullName":"A","componentType":"ApexClass","problem":"Variable does not exist: foo","fileName":"classes/A.cls","lineNumber":12,"columnNumber":5,"problemType":"Error"}],
"runTestResult":{"failures":[{"name":"ATest","methodName":"testInsert","message":"Assertion failed","stackTrace":"Class.ATest.testInsert: line 8\nClass.Other: line 1"}],
"codeCoverageWarnings":[{"name":"B","message":"Test coverage of selected Apex Class is 0%, at least 75% test coverage is required"}]}}}`

func reportPath(dir, runID string) string {
	return filepath.Join(dir, ".deploydeck", "runs", runID, "report-001.json")
}

// latestReportPath is the newest persisted report of a run. Two validations
// started within the same second share their run, as in the TUI: its id is
// the sandbox and the time to the second.
func latestReportPath(t *testing.T, dir, runID string) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, ".deploydeck", "runs", runID, "report-*.json"))
	if err != nil || len(found) == 0 {
		t.Fatalf("no report persisted for %s (err %v)", runID, err)
	}
	return found[len(found)-1]
}

func TestValidate_JSON(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	manifest := writeManifest(t, e.dir)

	// The manifest is given relative to the working directory.
	out, code := e.runJSON("validate", "--manifest", manifestRel, "--target", "UAT")

	recs := storedRuns(t, e.dir)
	if len(recs) != 1 || recs[0].Mode != "validate" || !strings.HasPrefix(recs[0].RunID, "validate-UAT_SBX-") ||
		recs[0].JobID != agentJob || recs[0].Status != "Succeeded" {
		t.Fatalf("runs = %+v, want the one validate run", recs)
	}
	want := app.Outcome{
		Status:         app.StatusDelivered,
		Mode:           app.ModeValidate,
		Target:         "UAT",
		Org:            "UAT_SBX",
		Screen:         "succeeded",
		RunID:          recs[0].RunID,
		JobID:          agentJob,
		ReportPath:     reportPath(e.dir, recs[0].RunID),
		Branch:         "main",
		PackageXMLPath: manifest,
		Validation: &app.ValidationSummary{
			Status:             "Succeeded",
			Summary:            "Validación exitosa",
			ComponentsTotal:    1,
			ComponentsDeployed: 1,
		},
	}
	if code != 0 || !reflect.DeepEqual(out, want) {
		t.Errorf("code %d, outcome =\n%+v (validation %+v)\nwant\n%+v", code, out, out.Validation, want)
	}
	if _, err := os.Stat(out.ReportPath); err != nil {
		t.Errorf("the report of the outcome does not exist: %v", err)
	}

	// Check only, against the sandbox of the target, with its test level.
	var validate []string
	e.mu.Lock()
	for _, c := range e.calls {
		if c.Name == "sf" && sfArgs(c, "project", "deploy", "validate") {
			validate = c.Args
		}
	}
	e.mu.Unlock()
	wantArgs := []string{"project", "deploy", "validate", "--manifest", manifest, "--target-org", "UAT_SBX", "--test-level", "RunLocalTests", "--async", "--json"}
	if !reflect.DeepEqual(validate, wantArgs) {
		t.Errorf("validate args = %v\nwant %v", validate, wantArgs)
	}
	assertStandaloneLeftTheRepoAlone(t, e, 1)
}

func TestValidate_HumanForm(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	manifest := writeManifest(t, e.dir)

	stdout, code, err := e.run("validate", "--manifest", manifest, "--target", "UAT")
	if err != nil || code != 0 {
		t.Fatalf("validate: code %d, err %v\n%s", code, err, stdout)
	}
	runID := storedRuns(t, e.dir)[0].RunID
	want := "Status:  delivered\n" +
		"Mode:    validate\n" +
		"Target:  UAT\n" +
		"Org:     UAT_SBX\n" +
		"Package: " + manifest + "\n" +
		"Result:  Succeeded: Validación exitosa\n" +
		"Components: 1/1 (errors: 0)\n" +
		"Tests:   0/0 (errors: 0)\n" +
		"Run:     " + runID + "\n" +
		"Job:     " + agentJob + "\n" +
		"Report:  " + reportPath(e.dir, runID) + "\n" +
		"HEAD:    main\n"
	if stdout != want {
		t.Errorf("human form =\n%s\nwant\n%s", stdout, want)
	}
	assertStandaloneLeftTheRepoAlone(t, e, 1)
}

func TestValidate_FailedValidation(t *testing.T) {
	s := newScriptedEnv(t)
	manifest := writeManifest(t, s.dir)
	s.sf = reportAnswers(failedReport)

	out, code := s.runJSON("validate", "--manifest", manifest, "--target", "UAT")

	if out.Status != app.StatusValidationFailed || code != 3 || out.Screen != "failed" || out.JobID != agentJob || out.Branch != "main" {
		t.Fatalf("status %q code %d: %+v", out.Status, code, out)
	}
	want := &app.ValidationSummary{
		Status:             "Failed",
		Summary:            "Falló por errores de metadata: 1 componente(s)",
		ComponentsTotal:    2,
		ComponentsDeployed: 1,
		ComponentErrors:    1,
		TestsTotal:         4,
		TestsCompleted:     3,
		TestErrors:         1,
		ComponentFailures: []app.ValidationComponentFailure{
			{Component: "A", Type: "ApexClass", Message: "Variable does not exist: foo", File: "classes/A.cls", Line: 12, Column: 5, ProblemType: "Error"},
		},
		TestFailures: []app.ValidationTestFailure{
			{Class: "ATest", Method: "testInsert", Message: "Assertion failed", StackTrace: "Class.ATest.testInsert: line 8"},
		},
		CoverageWarnings: []app.ValidationCoverageWarning{
			{Name: "B", Message: "Test coverage of selected Apex Class is 0%, at least 75% test coverage is required"},
		},
	}
	if !reflect.DeepEqual(out.Validation, want) {
		t.Errorf("validation =\n%+v\nwant\n%+v", out.Validation, want)
	}
	if len(out.AllowedActions) != 0 || out.HoldReason != "" || out.Error != "" {
		t.Errorf("a failed validation waits for nothing: %+v", out)
	}
	assertStandaloneLeftTheRepoAlone(t, s.agentEnv, 1)

	stdout, code, err := s.run("validate", "--manifest", manifest, "--target", "UAT")
	if err != nil || code != 3 {
		t.Fatalf("human form: code %d, err %v\n%s", code, err, stdout)
	}
	runID := storedRuns(t, s.dir)[0].RunID
	wantHuman := "Status:  validation_failed\n" +
		"Mode:    validate\n" +
		"Target:  UAT\n" +
		"Org:     UAT_SBX\n" +
		"Package: " + manifest + "\n" +
		"Result:  Failed: Falló por errores de metadata: 1 componente(s)\n" +
		"Components: 1/2 (errors: 1)\n" +
		"Tests:   3/4 (errors: 1)\n" +
		"Component failures:\n  - A (ApexClass): Variable does not exist: foo classes/A.cls:12:5\n" +
		"Test failures:\n  - ATest.testInsert: Assertion failed\n" +
		"Coverage:\n  - [B] Test coverage of selected Apex Class is 0%, at least 75% test coverage is required\n" +
		"Run:     " + runID + "\n" +
		"Job:     " + agentJob + "\n" +
		"Report:  " + latestReportPath(t, s.dir, runID) + "\n" +
		"HEAD:    main\n"
	if stdout != wantHuman {
		t.Errorf("human form =\n%s\nwant\n%s", stdout, wantHuman)
	}
}

func TestValidate_CanceledValidation(t *testing.T) {
	s := newScriptedEnv(t)
	manifest := writeManifest(t, s.dir)
	s.sf = reportAnswers(`{"status":"Canceled","canceledByName":"Ana","numberComponentsTotal":1}`)

	out, code := s.runJSON("validate", "--manifest", manifest, "--target", "UAT")

	if out.Status != app.StatusCanceled || code != 3 || out.Screen != "canceled" {
		t.Fatalf("status %q code %d: %+v", out.Status, code, out)
	}
	if out.Validation == nil || out.Validation.Status != "Canceled" || out.Validation.CanceledBy != "Ana" || out.Validation.Summary != "Cancelado por Ana" {
		t.Errorf("validation = %+v", out.Validation)
	}
	assertStandaloneLeftTheRepoAlone(t, s.agentEnv, 1)
}

func TestValidate_ThatCannotStartIsAnError(t *testing.T) {
	s := newScriptedEnv(t)
	manifest := writeManifest(t, s.dir)
	s.sf = func(req exec.CommandRequest) (exec.CommandResult, bool) {
		if sfArgs(req, "project", "deploy", "validate") {
			return exec.CommandResult{ExitCode: 1, Stdout: []byte(`{"status":1,"name":"NoOrgFound","message":"No authorization information found for UAT_SBX."}`)}, true
		}
		return exec.CommandResult{}, false
	}

	out, code := s.runJSON("validate", "--manifest", manifest, "--target", "UAT")
	if out.Status != app.StatusError || code != 1 || !strings.Contains(out.Error, "No authorization information found for UAT_SBX.") {
		t.Errorf("status %q code %d error %q", out.Status, code, out.Error)
	}
	if out.Mode != app.ModeValidate || out.Target != "UAT" || out.Validation != nil || out.JobID != "" || out.Branch != "main" {
		t.Errorf("outcome = %+v", out)
	}
	if s.count("sf", "project", "deploy", "report") != 0 {
		t.Error("there is no job to report on")
	}

	stdout, code, err := s.run("validate", "--manifest", manifest, "--target", "UAT")
	if err == nil || !strings.HasPrefix(err.Error(), "validate: ") || code != 1 || stdout != "" {
		t.Errorf("human form: code %d, err %v, stdout %q", code, err, stdout)
	}
	assertStandaloneLeftTheRepoAlone(t, s.agentEnv, 2)
}

func TestValidate_FlagErrors(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	manifest := writeManifest(t, e.dir)
	missing := filepath.Join(e.dir, ".deploydeck", "pkg", "nope.xml")

	e.assertNoEffect("validate: required flags --manifest, --target not set", "validate")
	e.assertNoEffect("validate: required flag --manifest not set", "validate", "--target", "UAT")
	e.assertNoEffect("validate: required flag --target not set", "validate", "--manifest", manifest)
	e.assertNoEffect(`validate: unknown target "PROD"; valid targets: QA, UAT`, "validate", "--manifest", manifest, "--target", "PROD")

	before := e.snapshot()
	stdout, code, err := e.run("validate", "--manifest", missing, "--target", "UAT")
	if err == nil || code != 1 || stdout != "" ||
		!strings.HasPrefix(err.Error(), `validate: manifest "`+missing+`" was not accepted: no se pudo leer el package.xml: `) {
		t.Errorf("missing manifest: code %d, err %v, stdout %q", code, err, stdout)
	}
	if after := e.snapshot(); after != before {
		t.Errorf("a refused validation had an effect:\n%s\nwas\n%s", after, before)
	}

	out, code := e.runJSON("validate", "--manifest", manifest, "--target", "PROD")
	if out.Status != app.StatusError || code != 1 || out.Mode != app.ModeValidate || out.Target != "PROD" ||
		out.Error != `unknown target "PROD"; valid targets: QA, UAT` {
		t.Errorf("JSON of an unknown target: code %d, %+v", code, out)
	}
	if e.outward() != 0 {
		t.Error("a refused validation reaches nothing outside")
	}
	e.assertLockReleased()

	root := newRootCmd(Deps{})
	c, _, err := root.Find([]string{"validate"})
	if err != nil || c.Name() != "validate" {
		t.Fatalf("validate is not registered: %v", err)
	}
	for _, flag := range []string{"manifest", "target", "json"} {
		if c.Flags().Lookup(flag) == nil {
			t.Errorf("validate should define --%s", flag)
		}
	}
	for _, flag := range []string{"yes", "deploy", "quick-deploy", "push"} {
		if c.Flags().Lookup(flag) != nil {
			t.Errorf("validate must not have --%s", flag)
		}
	}
}

func TestValidate_LockAndCancellation(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})
	manifest := writeManifest(t, e.dir)

	// An interrupt ends the command with an error naming the run; the lock
	// is not left behind.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.onValidate = cancel
	stdout, code, err := e.exec(ctx, "validate", "--manifest", manifest, "--target", "UAT", "--json")
	if err != nil {
		t.Fatalf("with --json the interruption is an outcome, got %v", err)
	}
	out := decodeOutcome(t, stdout)
	if out.Status != app.StatusError || code != 1 || out.RunID == "" || out.Error != "interrupted: context canceled (run "+out.RunID+")" {
		t.Errorf("interrupted: code %d, %+v", code, out)
	}
	e.assertLockReleased()
	e.onValidate = nil

	validations := e.count("sf", "project", "deploy", "validate")
	seedForeignLock(t, e.lockPath())
	out, code = e.runJSON("validate", "--manifest", manifest, "--target", "UAT")
	if out.Status != app.StatusError || code != 1 || !strings.Contains(out.Error, "instance lock") {
		t.Errorf("locked out: status %q code %d error %q", out.Status, code, out.Error)
	}
	if e.count("sf", "project", "deploy", "validate") != validations {
		t.Error("a locked-out validation must not reach the org")
	}
}
