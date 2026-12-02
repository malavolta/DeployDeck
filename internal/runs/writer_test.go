package runs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/runs"
)

func TestWriter_Create_WritesRunJSONAndValidateJSON(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	rec := runs.Record{
		RunID:     "TICKET-123-to-UAT-20260727120000",
		Ticket:    "TICKET-123",
		Target:    "UAT",
		Alias:     "UAT_SANDBOX",
		JobID:     "0Af000000000001EAA",
		Status:    "Queued",
		CreatedAt: now,
		UpdatedAt: now,
	}
	validateRaw := []byte(`{"status":0,"result":{"id":"0Af000000000001EAA"}}`)

	dir, err := w.Create(rec, validateRaw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantDir := filepath.Join(base, ".deploydeck", "runs", rec.RunID)
	if dir != wantDir {
		t.Fatalf("expected run dir %q, got %q", wantDir, dir)
	}

	runJSONPath := filepath.Join(dir, "run.json")
	data, err := os.ReadFile(runJSONPath)
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var got runs.Record
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if got.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion %d, got %d", runs.SchemaVersion1, got.SchemaVersion)
	}
	if got.RunID != rec.RunID || got.Ticket != rec.Ticket || got.Target != rec.Target || got.Alias != rec.Alias {
		t.Fatalf("expected identifying fields to round-trip, got %+v", got)
	}
	if got.JobID != rec.JobID {
		t.Fatalf("expected JobID %q, got %q", rec.JobID, got.JobID)
	}
	if got.Status != rec.Status {
		t.Fatalf("expected Status %q, got %q", rec.Status, got.Status)
	}
	if !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("expected CreatedAt/UpdatedAt to round-trip as %v, got CreatedAt=%v UpdatedAt=%v", now, got.CreatedAt, got.UpdatedAt)
	}

	validateJSONPath := filepath.Join(dir, "validate.json")
	gotValidate, err := os.ReadFile(validateJSONPath)
	if err != nil {
		t.Fatalf("expected validate.json to exist: %v", err)
	}
	if string(gotValidate) != string(validateRaw) {
		t.Fatalf("expected validate.json to hold the raw validate response verbatim, got %q", gotValidate)
	}
}

func TestWriter_Create_AlwaysWritesCurrentSchemaVersion(t *testing.T) {
	// Triangulation: an explicitly wrong caller-supplied SchemaVersion must
	// still be overwritten with SchemaVersion1, proving Create is the
	// authority on the schema version rather than trusting the caller.
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{
		SchemaVersion: 99,
		RunID:         "TICKET-999-to-INT-20260101000000",
		Ticket:        "TICKET-999",
		Target:        "INT",
		Alias:         "INT_SANDBOX",
		JobID:         "0Af000000000002EAA",
		Status:        "Queued",
	}

	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var got runs.Record
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if got.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion forced to %d, got %d", runs.SchemaVersion1, got.SchemaVersion)
	}
}

func TestWriter_Create_CreatesRunDirectoryTree(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	dir, err := w.Create(runs.Record{RunID: "T-to-INT-20260101000000"}, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected %q to be a created directory, err=%v info=%v", dir, err, info)
	}
}

func TestWriter_AppendReport_PersistsEachPollAsNumberedReport(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{
		RunID:     "TICKET-1-to-UAT-20260727120000",
		Ticket:    "TICKET-1",
		Target:    "UAT",
		Alias:     "UAT_SANDBOX",
		JobID:     "0Af000000000003EAA",
		Status:    "Queued",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	report1 := []byte(`{"status":"InProgress","numberComponentsDeployed":1}`)
	if _, err := w.AppendReport(rec.RunID, "InProgress", report1); err != nil {
		t.Fatalf("unexpected error on first AppendReport: %v", err)
	}
	report2 := []byte(`{"status":"Succeeded","numberComponentsDeployed":10}`)
	if _, err := w.AppendReport(rec.RunID, "Succeeded", report2); err != nil {
		t.Fatalf("unexpected error on second AppendReport: %v", err)
	}

	got1, err := os.ReadFile(filepath.Join(dir, "report-001.json"))
	if err != nil {
		t.Fatalf("expected report-001.json to exist: %v", err)
	}
	if string(got1) != string(report1) {
		t.Fatalf("expected report-001.json to hold the first raw report, got %q", got1)
	}

	got2, err := os.ReadFile(filepath.Join(dir, "report-002.json"))
	if err != nil {
		t.Fatalf("expected report-002.json to exist: %v", err)
	}
	if string(got2) != string(report2) {
		t.Fatalf("expected report-002.json to hold the second raw report, got %q", got2)
	}

	// report-001.json must never be overwritten by the second poll.
	got1Again, err := os.ReadFile(filepath.Join(dir, "report-001.json"))
	if err != nil {
		t.Fatalf("expected report-001.json to still exist after a second poll: %v", err)
	}
	if string(got1Again) != string(report1) {
		t.Fatalf("report-001.json was overwritten: got %q, want %q", got1Again, report1)
	}

	runData, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var gotRec runs.Record
	if err := json.Unmarshal(runData, &gotRec); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if gotRec.Status != "Succeeded" {
		t.Fatalf("expected run.json Status updated to %q, got %q", "Succeeded", gotRec.Status)
	}
	if !gotRec.UpdatedAt.After(rec.UpdatedAt) {
		t.Fatalf("expected UpdatedAt to advance past the original CreatedAt, got %v (original %v)", gotRec.UpdatedAt, rec.UpdatedAt)
	}
	// Identifying fields must be preserved across AppendReport calls.
	if gotRec.RunID != rec.RunID || gotRec.Ticket != rec.Ticket || gotRec.JobID != rec.JobID {
		t.Fatalf("expected identifying fields preserved, got %+v", gotRec)
	}
}

// TestWriter_AppendReport_ReturnsExactReportPath is the deploy-error-detail
// RED (task 2.1): AppendReport returns the exact report-NNN.json path it
// wrote, so callers (D5) can surface it without recomputing the numbering
// scheme.
func TestWriter_AppendReport_ReturnsExactReportPath(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "TICKET-20-to-UAT-20260727120000", Status: "Queued"}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	gotPath1, err := w.AppendReport(rec.RunID, "InProgress", []byte(`{"n":1}`))
	if err != nil {
		t.Fatalf("unexpected error on first AppendReport: %v", err)
	}
	wantPath1 := filepath.Join(dir, "report-001.json")
	if gotPath1 != wantPath1 {
		t.Fatalf("expected first AppendReport path %q, got %q", wantPath1, gotPath1)
	}

	gotPath2, err := w.AppendReport(rec.RunID, "Succeeded", []byte(`{"n":2}`))
	if err != nil {
		t.Fatalf("unexpected error on second AppendReport: %v", err)
	}
	wantPath2 := filepath.Join(dir, "report-002.json")
	if gotPath2 != wantPath2 {
		t.Fatalf("expected second AppendReport path %q, got %q", wantPath2, gotPath2)
	}
}

func TestWriter_AppendReport_UnknownRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	_, err := w.AppendReport("does-not-exist", "InProgress", []byte(`{}`))
	if err == nil {
		t.Fatal("expected an error for an unknown runID, got nil")
	}
}

func TestWriter_MarkCanceled_WritesCancelJSONAndSetsCanceledStatus(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{
		RunID:     "TICKET-7-to-UAT-20260727120000",
		Ticket:    "TICKET-7",
		Target:    "UAT",
		Alias:     "UAT_SANDBOX",
		JobID:     "0Af000000000007EAA",
		Status:    "InProgress",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	cancelRaw := []byte(`{"status":0,"result":{"id":"0Af000000000007EAA","status":"Canceled"}}`)
	if err := w.MarkCanceled(rec.RunID, cancelRaw); err != nil {
		t.Fatalf("unexpected error on MarkCanceled: %v", err)
	}

	// cancel.json companion holds the raw cancel response verbatim.
	gotCancel, err := os.ReadFile(filepath.Join(dir, "cancel.json"))
	if err != nil {
		t.Fatalf("expected cancel.json to exist: %v", err)
	}
	if string(gotCancel) != string(cancelRaw) {
		t.Fatalf("expected cancel.json to hold the raw cancel response verbatim, got %q", gotCancel)
	}

	// run.json Status transitions to Canceled, UpdatedAt advances, identity
	// fields preserved.
	runData, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var gotRec runs.Record
	if err := json.Unmarshal(runData, &gotRec); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if gotRec.Status != "Canceled" {
		t.Fatalf("expected run.json Status updated to %q, got %q", "Canceled", gotRec.Status)
	}
	if !gotRec.UpdatedAt.After(rec.UpdatedAt) {
		t.Fatalf("expected UpdatedAt to advance, got %v (original %v)", gotRec.UpdatedAt, rec.UpdatedAt)
	}
	if gotRec.RunID != rec.RunID || gotRec.JobID != rec.JobID || gotRec.Ticket != rec.Ticket {
		t.Fatalf("expected identifying fields preserved, got %+v", gotRec)
	}
}

// TestWriter_MarkCanceled_DoesNotConsumeReportNumbering proves a cancel is
// persisted as cancel.json, NOT as a new report-<NNN>.json — it must not
// misrepresent a cancel as a poll nor perturb the poll numbering (HU-012
// run-persistence spec).
func TestWriter_MarkCanceled_DoesNotConsumeReportNumbering(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "TICKET-8-to-UAT-20260727120000", Status: "InProgress"}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	// Two prior polls exist as report-001/002.json.
	if _, err := w.AppendReport(rec.RunID, "InProgress", []byte(`{"n":1}`)); err != nil {
		t.Fatalf("seeding report 1: %v", err)
	}
	if _, err := w.AppendReport(rec.RunID, "InProgress", []byte(`{"n":2}`)); err != nil {
		t.Fatalf("seeding report 2: %v", err)
	}

	if err := w.MarkCanceled(rec.RunID, []byte(`{"canceled":true}`)); err != nil {
		t.Fatalf("unexpected error on MarkCanceled: %v", err)
	}

	// The cancel must NOT have been written as report-003.json.
	if _, err := os.Stat(filepath.Join(dir, "report-003.json")); err == nil {
		t.Fatal("MarkCanceled must NOT consume report numbering (report-003.json should not exist)")
	}
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err != nil {
		t.Fatalf("the cancel must be written as cancel.json: %v", err)
	}

	// A subsequent poll still numbers as report-003.json (cancel did not
	// perturb the sequence).
	if _, err := w.AppendReport(rec.RunID, "InProgress", []byte(`{"n":3}`)); err != nil {
		t.Fatalf("appending report 3: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "report-003.json")); err != nil {
		t.Fatalf("the next poll should still number as report-003.json: %v", err)
	}
}

func TestWriter_MarkCanceled_UnknownRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	err := w.MarkCanceled("does-not-exist", []byte(`{}`))
	if err == nil {
		t.Fatal("expected an error for an unknown runID, got nil")
	}
}

// --- deploy-error-detail: SaveRawCompanion + additive companion growth -----

// TestWriter_SaveRawCompanion_WritesVerbatimBytesAndReturnsPath is the
// deploy-error-detail RED (task 2.2): SaveRawCompanion writes raw bytes
// verbatim to the given const filename under the run dir and returns its
// path (design.md Interfaces/Contracts, gap7/D7 companion pattern).
func TestWriter_SaveRawCompanion_WritesVerbatimBytesAndReturnsPath(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "TICKET-21-to-UAT-20260727120000", Status: "InProgress"}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	raw := []byte(`{"status":1,"name":"UnexpectedError","message":"cancel failed"}`)
	gotPath, err := w.SaveRawCompanion(rec.RunID, "cancel-error.json", raw)
	if err != nil {
		t.Fatalf("unexpected error on SaveRawCompanion: %v", err)
	}
	wantPath := filepath.Join(dir, "cancel-error.json")
	if gotPath != wantPath {
		t.Fatalf("expected path %q, got %q", wantPath, gotPath)
	}

	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", wantPath, err)
	}
	if string(got) != string(raw) {
		t.Fatalf("expected companion bytes to be verbatim, got %q want %q", got, raw)
	}
}

// TestWriter_SaveRawCompanion_UnknownRunIDErrors is the deploy-error-detail
// RED (task 2.2): SaveRawCompanion errors on an unknown runID rather than a
// silent no-op, mirroring MarkCanceled's and MarkPRCreated's behavior.
func TestWriter_SaveRawCompanion_UnknownRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	_, err := w.SaveRawCompanion("does-not-exist", "quick-error.json", []byte(`{}`))
	if err == nil {
		t.Fatal("expected an error for an unknown runID, got nil")
	}
}

// TestWriter_List_UnaffectedByNewCompanionTypes is the deploy-error-detail
// RED (task 2.3): a run directory persisted before the failed-cancel/quick/
// validate-launch companions existed still List/Load()s unchanged — adding a
// new SaveRawCompanion-written file must not perturb Record decoding, and no
// SchemaVersion bump accompanies this growth (run-persistence spec:
// "Companion Growth Stays Additive And Backward Compatible").
func TestWriter_List_UnaffectedByNewCompanionTypes(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-22-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	// Old-shape run.json, written before any of the new companion types
	// existed — no cancel-error.json/quick-error.json/validate.json present.
	oldShape := `{"schemaVersion":1,"runId":"TICKET-22-to-UAT-20260101000000","ticket":"TICKET-22","target":"UAT","status":"Succeeded"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	// Now a new failure companion is appended, mirroring a run that predates
	// the feature getting its first failed-cancel/quick/validate-launch event.
	if _, err := w.SaveRawCompanion(runID, "cancel-error.json", []byte(`{"failed":true}`)); err != nil {
		t.Fatalf("unexpected error on SaveRawCompanion: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json with a new companion should still Load cleanly: %v", err)
	}
	if rec.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion unchanged at %d, got %d", runs.SchemaVersion1, rec.SchemaVersion)
	}
	if rec.RunID != runID || rec.Ticket != "TICKET-22" || rec.Status != "Succeeded" {
		t.Fatalf("expected existing fields preserved, got %+v", rec)
	}

	list, err := w.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].RunID != runID {
		t.Fatalf("expected the run unaffected in List, got %+v", list)
	}
}

// --- HU-014: additive PRUrl + MarkPRCreated ---------------------------------

// TestRecord_PRUrl_RoundTripsThroughWriteReload is task 3.1 (RED): a record
// with PRUrl set round-trips unchanged through Save then Load
// (run-persistence spec: "PRUrl round-trips through a full write/reload").
func TestRecord_PRUrl_RoundTripsThroughWriteReload(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "run-prurl", PRUrl: "https://github.com/org/repo/pull/1"}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := w.Load(rec.RunID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.PRUrl != rec.PRUrl {
		t.Fatalf("expected PRUrl to round-trip as %q, got %q", rec.PRUrl, got.PRUrl)
	}
}

// TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroPRUrl is task 3.1
// (RED): a run.json written before PRUrl existed still Loads cleanly with
// PRUrl zero-valued, and with NO SchemaVersion bump (run-persistence spec:
// "Prior-slice run.json still loads without PRUrl").
func TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroPRUrl(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-9-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	oldShape := `{"schemaVersion":1,"runId":"TICKET-9-to-UAT-20260101000000","ticket":"TICKET-9","target":"UAT","status":"Succeeded"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json should still Load cleanly: %v", err)
	}
	if rec.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion unchanged at %d, got %d", runs.SchemaVersion1, rec.SchemaVersion)
	}
	if rec.PRUrl != "" {
		t.Fatalf("expected PRUrl zero-valued on an old-shape record, got %q", rec.PRUrl)
	}
}

// TestRecord_SourceRunID_RoundTripsThroughWriteReload is task 1.1 (RED): a
// record with SourceRunID set round-trips unchanged through Save then Load
// (run-persistence spec: "SourceRunID round-trips through a full
// write/reload").
func TestRecord_SourceRunID_RoundTripsThroughWriteReload(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "run-x", SourceRunID: "prior-run-id"}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := w.Load(rec.RunID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.SourceRunID != rec.SourceRunID {
		t.Fatalf("expected SourceRunID to round-trip as %q, got %q", rec.SourceRunID, got.SourceRunID)
	}
}

// TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroSourceRunID is task 1.2
// (RED): a run.json written before SourceRunID existed still Loads cleanly
// with SourceRunID zero-valued, and with NO SchemaVersion bump
// (run-persistence spec: "Prior-slice run.json still loads without
// SourceRunID").
func TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroSourceRunID(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-11-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	oldShape := `{"schemaVersion":1,"runId":"TICKET-11-to-UAT-20260101000000","ticket":"TICKET-11","target":"UAT","status":"Succeeded"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json should still Load cleanly: %v", err)
	}
	if rec.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion unchanged at %d, got %d", runs.SchemaVersion1, rec.SchemaVersion)
	}
	if rec.SourceRunID != "" {
		t.Fatalf("expected SourceRunID zero-valued on an old-shape record, got %q", rec.SourceRunID)
	}
}

// TestWriter_MarkPRCreated_PersistsPRUrl is task 3.3 (RED): MarkPRCreated
// persists the given PR URL to run.json, mirroring MarkCanceled's method
// shape (load -> mutate -> save) (run-persistence spec: "MarkPRCreated
// persists the PR URL").
func TestWriter_MarkPRCreated_PersistsPRUrl(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{
		RunID:     "TICKET-10-to-UAT-20260727120000",
		Ticket:    "TICKET-10",
		Target:    "UAT",
		Status:    "Succeeded",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	prURL := "https://github.com/org/repo/pull/99"
	if err := w.MarkPRCreated(rec.RunID, prURL); err != nil {
		t.Fatalf("unexpected error on MarkPRCreated: %v", err)
	}

	runData, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var gotRec runs.Record
	if err := json.Unmarshal(runData, &gotRec); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if gotRec.PRUrl != prURL {
		t.Fatalf("expected run.json PRUrl updated to %q, got %q", prURL, gotRec.PRUrl)
	}
	if !gotRec.UpdatedAt.After(rec.UpdatedAt) {
		t.Fatalf("expected UpdatedAt to advance, got %v (original %v)", gotRec.UpdatedAt, rec.UpdatedAt)
	}
	if gotRec.RunID != rec.RunID || gotRec.Ticket != rec.Ticket {
		t.Fatalf("expected identifying fields preserved, got %+v", gotRec)
	}
}

// --- HU-015: additive TestLevel + QuickDeployedAt ---------------------------

// TestRecord_TestLevelAndQuickDeployedAt_RoundTripThroughWriteReload is task
// 1.1 (RED): a record with TestLevel and QuickDeployedAt set round-trips
// unchanged through Save then Load (run-persistence spec: "TestLevel
// round-trips through a full write/reload").
func TestRecord_TestLevelAndQuickDeployedAt_RoundTripThroughWriteReload(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	fixedTime := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	rec := runs.Record{RunID: "run-quickdeploy", TestLevel: "RunLocalTests", QuickDeployedAt: fixedTime}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := w.Load(rec.RunID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.TestLevel != rec.TestLevel {
		t.Fatalf("expected TestLevel to round-trip as %q, got %q", rec.TestLevel, got.TestLevel)
	}
	if !got.QuickDeployedAt.Equal(rec.QuickDeployedAt) {
		t.Fatalf("expected QuickDeployedAt to round-trip as %v, got %v", rec.QuickDeployedAt, got.QuickDeployedAt)
	}
}

// TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroTestLevelAndQuickDeployedAt
// is task 1.2 (RED): a run.json written before TestLevel/QuickDeployedAt
// existed still Loads cleanly with both zero-valued, and with NO
// SchemaVersion bump (run-persistence spec: "Prior-slice run.json still
// loads without TestLevel"; quick-deploy spec: "Old run.json without
// TestLevel fails safe").
func TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroTestLevelAndQuickDeployedAt(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-12-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	oldShape := `{"schemaVersion":1,"runId":"TICKET-12-to-UAT-20260101000000","ticket":"TICKET-12","target":"UAT","status":"Succeeded"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json should still Load cleanly: %v", err)
	}
	if rec.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion unchanged at %d, got %d", runs.SchemaVersion1, rec.SchemaVersion)
	}
	if rec.TestLevel != "" {
		t.Fatalf("expected TestLevel zero-valued on an old-shape record, got %q", rec.TestLevel)
	}
	if !rec.QuickDeployedAt.IsZero() {
		t.Fatalf("expected QuickDeployedAt zero-valued on an old-shape record, got %v", rec.QuickDeployedAt)
	}
}

// --- HU-018: additive Mode + ManifestPath ------------------------------------

// TestRecord_ModeAndManifestPath_RoundTripThroughWriteReload is task 1.1
// (RED): a record with Mode and ManifestPath set round-trips unchanged
// through Save then Load (run-persistence spec: "Mode round-trips through a
// full write/reload").
func TestRecord_ModeAndManifestPath_RoundTripThroughWriteReload(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{RunID: "run-standalone", Mode: "delta", ManifestPath: "pkg/package.xml"}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := w.Load(rec.RunID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Mode != rec.Mode {
		t.Fatalf("expected Mode to round-trip as %q, got %q", rec.Mode, got.Mode)
	}
	if got.ManifestPath != rec.ManifestPath {
		t.Fatalf("expected ManifestPath to round-trip as %q, got %q", rec.ManifestPath, got.ManifestPath)
	}
}

// TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroModeAndManifestPath is
// task 1.1 (RED): a run.json written before Mode/ManifestPath existed still
// Loads cleanly with both zero-valued, and with NO SchemaVersion bump
// (run-persistence spec: "Prior-slice run.json still loads without Mode").
func TestRecord_BackwardCompat_PriorRunJSONLoadsWithZeroModeAndManifestPath(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-12-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	oldShape := `{"schemaVersion":1,"runId":"TICKET-12-to-UAT-20260101000000","ticket":"TICKET-12","target":"UAT","status":"Succeeded"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json should still Load cleanly: %v", err)
	}
	if rec.SchemaVersion != runs.SchemaVersion1 {
		t.Fatalf("expected SchemaVersion unchanged at %d, got %d", runs.SchemaVersion1, rec.SchemaVersion)
	}
	if rec.Mode != "" {
		t.Fatalf("expected Mode zero-valued on an old-shape record, got %q", rec.Mode)
	}
	if rec.ManifestPath != "" {
		t.Fatalf("expected ManifestPath zero-valued on an old-shape record, got %q", rec.ManifestPath)
	}
}

// TestWriter_MarkPRCreated_UnknownRunIDErrors is task 3.3 (RED):
// MarkPRCreated errors on an unknown runID rather than a silent no-op,
// mirroring MarkCanceled's own unknown-runID behavior.
func TestWriter_MarkPRCreated_UnknownRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	err := w.MarkPRCreated("does-not-exist", "https://github.com/org/repo/pull/1")
	if err == nil {
		t.Fatal("expected an error for an unknown runID, got nil")
	}
}

// --- HU-015: MarkQuickDeployed -----------------------------------------

// TestWriter_MarkQuickDeployed_WritesQuickJSONKeepsStatusSetsQuickDeployedAt
// is task 3.1 (RED): MarkQuickDeployed writes the raw quick-deploy response
// verbatim as a quick.json companion (mirroring MarkCanceled's cancel.json),
// sets QuickDeployedAt to a fresh time, and — unlike MarkCanceled — does NOT
// overwrite Status, preserving the "Succeeded" provenance (ADR-4; design.md
// "MarkQuickDeployed companion-file shape"). Spec: quick-deploy "Opt-In
// Execution Runs Quick Deploy And Registers The Action".
func TestWriter_MarkQuickDeployed_WritesQuickJSONKeepsStatusSetsQuickDeployedAt(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{
		RunID:     "TICKET-15-to-UAT-20260727120000",
		Ticket:    "TICKET-15",
		Target:    "UAT",
		Alias:     "UAT_SANDBOX",
		JobID:     "0Af000000000015EAA",
		Status:    "Succeeded",
		TestLevel: "RunLocalTests",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	dir, err := w.Create(rec, []byte(`{}`))
	if err != nil {
		t.Fatalf("unexpected error creating run: %v", err)
	}

	quickRaw := []byte(`{"status":0,"result":{"id":"0Af000000000015EAA","status":"Succeeded"}}`)
	if err := w.MarkQuickDeployed(rec.RunID, quickRaw); err != nil {
		t.Fatalf("unexpected error on MarkQuickDeployed: %v", err)
	}

	// quick.json companion holds the raw quick-deploy response verbatim.
	gotQuick, err := os.ReadFile(filepath.Join(dir, "quick.json"))
	if err != nil {
		t.Fatalf("expected quick.json to exist: %v", err)
	}
	if string(gotQuick) != string(quickRaw) {
		t.Fatalf("expected quick.json to hold the raw quick-deploy response verbatim, got %q", gotQuick)
	}

	// run.json Status is UNCHANGED (still "Succeeded"), QuickDeployedAt is
	// set, identity fields preserved.
	runData, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("expected run.json to exist: %v", err)
	}
	var gotRec runs.Record
	if err := json.Unmarshal(runData, &gotRec); err != nil {
		t.Fatalf("run.json is not valid JSON: %v", err)
	}
	if gotRec.Status != "Succeeded" {
		t.Fatalf("expected run.json Status to remain %q (provenance preserved), got %q", "Succeeded", gotRec.Status)
	}
	if gotRec.QuickDeployedAt.IsZero() {
		t.Fatal("expected QuickDeployedAt to be set (non-zero)")
	}
	if gotRec.RunID != rec.RunID || gotRec.JobID != rec.JobID || gotRec.Ticket != rec.Ticket {
		t.Fatalf("expected identifying fields preserved, got %+v", gotRec)
	}
}

// TestWriter_MarkQuickDeployed_UnknownRunIDErrors is task 3.2 (RED):
// MarkQuickDeployed errors on an unknown runID rather than a silent no-op,
// mirroring MarkCanceled's and MarkPRCreated's unknown-runID behavior.
func TestWriter_MarkQuickDeployed_UnknownRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	err := w.MarkQuickDeployed("does-not-exist", []byte(`{}`))
	if err == nil {
		t.Fatal("expected an error for an unknown runID, got nil")
	}
}

// --- HU-013: additive Record growth + List/Load/Save/Prune -----------------

// mustSave is a small seeding helper for the tests below: it calls Save and
// fails the test on error.
func mustSave(t *testing.T, w *runs.Writer, rec runs.Record) {
	t.Helper()
	if err := w.Save(rec); err != nil {
		t.Fatalf("seeding run %s: %v", rec.RunID, err)
	}
}

// TestRecord_BackwardCompat_OldShapeRunJSONStillLoads is task 1.1 (RED):
// a run.json written before PickIndex/PickTotal/CurrentCommit/Phase/Commits
// existed must still Load cleanly, with the new fields zero-valued
// (run-persistence spec: "Additive Record Growth With Backward Compatibility").
func TestRecord_BackwardCompat_OldShapeRunJSONStillLoads(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	runID := "TICKET-1-to-UAT-20260101000000"
	dir := filepath.Join(base, ".deploydeck", "runs", runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("seeding run dir: %v", err)
	}
	// Old-shape run.json: exactly the pre-HU-013 field set, nothing more.
	oldShape := `{"schemaVersion":1,"runId":"TICKET-1-to-UAT-20260101000000","ticket":"TICKET-1","target":"UAT","alias":"UAT_SANDBOX","jobId":"0Af1","status":"Queued","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(oldShape), 0o644); err != nil {
		t.Fatalf("seeding old-shape run.json: %v", err)
	}

	rec, err := w.Load(runID)
	if err != nil {
		t.Fatalf("an old-shape run.json should still Load cleanly: %v", err)
	}
	if rec.RunID != runID || rec.Ticket != "TICKET-1" || rec.Target != "UAT" || rec.JobID != "0Af1" {
		t.Fatalf("expected the existing fields to round-trip, got %+v", rec)
	}
	if rec.PickIndex != 0 || rec.PickTotal != 0 || rec.CurrentCommit != "" || rec.Phase != "" || rec.Commits != nil {
		t.Fatalf("expected every new field zero-valued on an old-shape record, got %+v", rec)
	}
}

// TestRecord_NewFields_RoundTripUnchanged is task 1.1 (RED): a record with
// PickIndex/PickTotal/CurrentCommit/Phase/Commits set round-trips unchanged
// through Save then Load.
func TestRecord_NewFields_RoundTripUnchanged(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	rec := runs.Record{
		RunID:         "TICKET-2-to-UAT-20260727120000",
		Ticket:        "TICKET-2",
		Target:        "UAT",
		Commits:       []string{"aaa111", "bbb222"},
		PickIndex:     1,
		PickTotal:     2,
		CurrentCommit: "aaa111",
		Phase:         "git-conflict",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := w.Load(rec.RunID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Commits) != 2 || got.Commits[0] != "aaa111" || got.Commits[1] != "bbb222" {
		t.Errorf("Commits did not round-trip, got %+v", got.Commits)
	}
	if got.PickIndex != 1 || got.PickTotal != 2 || got.CurrentCommit != "aaa111" || got.Phase != "git-conflict" {
		t.Errorf("new fields did not round-trip, got %+v", got)
	}
}

// TestWriter_List_ReturnsNewestFirstAndSkipsMalformed is task 1.3 (RED):
// List scans .deploydeck/runs/*/run.json and returns records newest-first by
// CreatedAt; a malformed run dir is skipped rather than failing the listing
// (run-persistence spec: "List Runs Newest First").
func TestWriter_List_ReturnsNewestFirstAndSkipsMalformed(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	middle := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	newest := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	mustSave(t, w, runs.Record{RunID: "run-old", CreatedAt: older})
	mustSave(t, w, runs.Record{RunID: "run-mid", CreatedAt: middle})
	mustSave(t, w, runs.Record{RunID: "run-new", CreatedAt: newest})

	// A malformed run dir (unparseable run.json) must be skipped, not fail
	// the whole listing.
	badDir := filepath.Join(base, ".deploydeck", "runs", "run-bad")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("seeding malformed run dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "run.json"), []byte("not json"), 0o644); err != nil {
		t.Fatalf("seeding malformed run.json: %v", err)
	}

	got, err := w.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 valid runs (malformed skipped), got %d: %+v", len(got), got)
	}
	wantOrder := []string{"run-new", "run-mid", "run-old"}
	for i, id := range wantOrder {
		if got[i].RunID != id {
			t.Errorf("position %d = %q, want %q (newest-first)", i, got[i].RunID, id)
		}
	}
}

// TestWriter_List_NoRunsDirReturnsEmpty proves List degrades to an empty
// (nil, nil) result rather than erroring when .deploydeck/runs/ does not
// exist yet (a fresh repo with no runs ever created).
func TestWriter_List_NoRunsDirReturnsEmpty(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	got, err := w.List()
	if err != nil {
		t.Fatalf("List on a repo with no runs dir should not error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected an empty list, got %+v", got)
	}
}

// TestWriter_Load_ReturnsPersistedRecord is task 1.5 (RED): Load(runID)
// returns the persisted Record for an existing run (run-persistence spec:
// "Load A Single Run By ID").
func TestWriter_Load_ReturnsPersistedRecord(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	mustSave(t, w, runs.Record{RunID: "run-1", Ticket: "T-1"})

	got, err := w.Load("run-1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.RunID != "run-1" || got.Ticket != "T-1" {
		t.Errorf("unexpected record: %+v", got)
	}
}

// TestWriter_Load_MissingRunIDErrors is task 1.5 (RED): Load errors on an
// unknown runID rather than returning a silent zero Record.
func TestWriter_Load_MissingRunIDErrors(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	if _, err := w.Load("does-not-exist"); err == nil {
		t.Fatal("expected an error for a missing runID, got nil")
	}
}

// TestWriter_Save_UpsertsRunJSONAndForcesSchemaVersion is task 1.7 (RED):
// Save upserts run.json (creating the run dir if needed) and forces
// SchemaVersion to SchemaVersion1, exactly like Create.
func TestWriter_Save_UpsertsRunJSONAndForcesSchemaVersion(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	rec := runs.Record{SchemaVersion: 99, RunID: "run-save", Ticket: "T-1", Status: "Queued"}
	if err := w.Save(rec); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := w.Load("run-save")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.SchemaVersion != runs.SchemaVersion1 {
		t.Errorf("expected SchemaVersion forced to %d, got %d", runs.SchemaVersion1, got.SchemaVersion)
	}
	if got.Status != "Queued" {
		t.Errorf("expected Status %q, got %q", "Queued", got.Status)
	}

	// A second Save upserts (overwrites) rather than duplicating.
	got.Status = "InProgress"
	if err := w.Save(got); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	got2, err := w.Load("run-save")
	if err != nil {
		t.Fatalf("Load after upsert: %v", err)
	}
	if got2.Status != "InProgress" {
		t.Errorf("expected upserted Status %q, got %q", "InProgress", got2.Status)
	}
	entries, err := os.ReadDir(filepath.Join(base, ".deploydeck", "runs"))
	if err != nil {
		t.Fatalf("reading runs dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 run dir after upsert (no duplicate), got %d", len(entries))
	}
}

// TestWriter_Prune_RemovesOnlyRunsOutsideRetentionWindow is task 1.11 (RED):
// a mixed fixture removes only the runs outside BOTH keepLast and keepDays,
// returns their IDs, and leaves every other run untouched (run-persistence
// spec: "Prune Removes Runs Outside The Retention Window").
func TestWriter_Prune_RemovesOnlyRunsOutsideRetentionWindow(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	mustSave(t, w, runs.Record{RunID: "keep-recent", CreatedAt: now.Add(-1 * day)})
	mustSave(t, w, runs.Record{RunID: "keep-by-age", CreatedAt: now.Add(-3 * day)})
	mustSave(t, w, runs.Record{RunID: "prune-me", CreatedAt: now.Add(-100 * day)})

	removed, err := w.Prune(2, 5, now)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if len(removed) != 1 || removed[0] != "prune-me" {
		t.Fatalf("expected only prune-me removed, got %v", removed)
	}

	if _, err := os.Stat(filepath.Join(base, ".deploydeck", "runs", "prune-me")); !os.IsNotExist(err) {
		t.Error("prune-me directory should have been removed")
	}
	for _, keep := range []string{"keep-recent", "keep-by-age"} {
		if _, err := os.Stat(filepath.Join(base, ".deploydeck", "runs", keep)); err != nil {
			t.Errorf("%s should still exist untouched: %v", keep, err)
		}
	}
}

// TestWriter_Prune_NeverTouchesArbitraryPaths is the threat-matrix guard
// (design.md: "Prune removes ONLY <baseDir>/.deploydeck/runs/<runID>
// directories enumerated by List — never arbitrary or user-supplied paths"):
// a sibling directory OUTSIDE .deploydeck/runs/ must survive Prune even when
// every real run is pruned.
func TestWriter_Prune_NeverTouchesArbitraryPaths(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)

	mustSave(t, w, runs.Record{RunID: "prune-me", CreatedAt: now.Add(-100 * 24 * time.Hour)})

	sibling := filepath.Join(base, "some-other-dir")
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatalf("seeding sibling dir: %v", err)
	}

	if _, err := w.Prune(0, 0, now); err != nil {
		t.Fatalf("Prune: %v", err)
	}

	if _, err := os.Stat(sibling); err != nil {
		t.Errorf("Prune must never touch paths outside .deploydeck/runs/, sibling dir gone: %v", err)
	}
}

// TestRecord_Auto_RoundTripsAndIsOmittedWhenFalse: Auto survives Save/Load,
// and a manual run's run.json does not carry the field at all.
func TestRecord_Auto_RoundTripsAndIsOmittedWhenFalse(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)

	for _, tc := range []struct {
		runID string
		auto  bool
	}{{"run-auto", true}, {"run-manual", false}} {
		if err := w.Save(runs.Record{RunID: tc.runID, Auto: tc.auto}); err != nil {
			t.Fatalf("Save: %v", err)
		}
		got, err := w.Load(tc.runID)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got.Auto != tc.auto {
			t.Fatalf("%s: Auto = %v, want %v", tc.runID, got.Auto, tc.auto)
		}
		raw, err := os.ReadFile(filepath.Join(base, ".deploydeck", "runs", tc.runID, "run.json"))
		if err != nil {
			t.Fatalf("reading run.json: %v", err)
		}
		if has := strings.Contains(string(raw), `"auto"`); has != tc.auto {
			t.Fatalf("%s: run.json carries \"auto\" = %v, want %v\n%s", tc.runID, has, tc.auto, raw)
		}
	}
}

// holdKeys are the JSON keys of the fields a held run adds to run.json.
var holdKeys = []string{
	"holdPoint", "sourceBranch", "commitSubjects", "reused", "pushed",
	"emptyOverride", "packageXmlPath", "destructiveChangesPath", "originalBranch",
}

// TestRecord_HoldFields_RoundTripThroughSaveLoad: everything a held run
// stores to be rebuilt survives Save/Load under its documented JSON key.
func TestRecord_HoldFields_RoundTripThroughSaveLoad(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	want := runs.Record{
		RunID:                  "run-held",
		Ticket:                 "PROJ-1",
		Target:                 "UAT",
		Commits:                []string{"aaa", "bbb"},
		HoldPoint:              "package_review",
		SourceBranch:           "origin/feature/PROJ-1",
		CommitSubjects:         []string{"PROJ-1 add A", "PROJ-1 add B"},
		Reused:                 true,
		Pushed:                 true,
		EmptyOverride:          true,
		PackageXMLPath:         "/repo/.deploydeck/delta/package/package.xml",
		DestructiveChangesPath: "/repo/.deploydeck/delta/destructiveChanges/destructiveChanges.xml",
		OriginalBranch:         "feature/PROJ-1",
	}
	mustSave(t, w, want)

	got, err := w.Load("run-held")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.HoldPoint != want.HoldPoint || got.SourceBranch != want.SourceBranch ||
		got.Reused != want.Reused || got.Pushed != want.Pushed || got.EmptyOverride != want.EmptyOverride ||
		got.PackageXMLPath != want.PackageXMLPath || got.DestructiveChangesPath != want.DestructiveChangesPath ||
		got.OriginalBranch != want.OriginalBranch ||
		strings.Join(got.CommitSubjects, "|") != strings.Join(want.CommitSubjects, "|") {
		t.Fatalf("hold fields did not round-trip:\n got %+v\nwant %+v", got, want)
	}

	raw, err := os.ReadFile(filepath.Join(base, ".deploydeck", "runs", "run-held", "run.json"))
	if err != nil {
		t.Fatalf("reading run.json: %v", err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatalf("parsing run.json: %v", err)
	}
	for _, k := range holdKeys {
		if _, ok := keys[k]; !ok {
			t.Errorf("run.json lacks the key %q\n%s", k, raw)
		}
	}
}

// TestRecord_HoldFields_OmittedWhenEmpty: a run that was never held writes
// the same run.json as before these fields existed.
func TestRecord_HoldFields_OmittedWhenEmpty(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	mustSave(t, w, runs.Record{RunID: "run-plain", Ticket: "PROJ-1", Target: "UAT", Phase: "done"})

	raw, err := os.ReadFile(filepath.Join(base, ".deploydeck", "runs", "run-plain", "run.json"))
	if err != nil {
		t.Fatalf("reading run.json: %v", err)
	}
	for _, k := range holdKeys {
		if strings.Contains(string(raw), `"`+k+`"`) {
			t.Errorf("run.json carries %q for a run that was never held\n%s", k, raw)
		}
	}
}

// TestRecord_BackwardCompat_TodaysRunJSONLoadsWithoutHoldFields: a run.json
// written before the hold fields existed loads with every known field intact
// and every hold field at its zero value.
func TestRecord_BackwardCompat_TodaysRunJSONLoadsWithoutHoldFields(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, ".deploydeck", "runs", "PROJ-1-to-UAT-20260701101400")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const today = `{
  "schemaVersion": 1,
  "runId": "PROJ-1-to-UAT-20260701101400",
  "ticket": "PROJ-1",
  "target": "UAT",
  "alias": "UAT_SBX",
  "jobId": "0Af000000000042EAA",
  "status": "Succeeded",
  "createdAt": "2026-07-01T10:14:00Z",
  "updatedAt": "2026-07-01T10:20:00Z",
  "commits": ["aaa", "bbb"],
  "pickTotal": 2,
  "phase": "validating",
  "prUrl": "https://github.com/org/repo/pull/7",
  "testLevel": "RunLocalTests",
  "auto": true
}`
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(today), 0o644); err != nil {
		t.Fatal(err)
	}

	w := runs.NewWriter(base)
	got, err := w.Load("PROJ-1-to-UAT-20260701101400")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Ticket != "PROJ-1" || got.Target != "UAT" || got.Alias != "UAT_SBX" || got.JobID != "0Af000000000042EAA" ||
		got.Status != "Succeeded" || got.Phase != "validating" || got.PickTotal != 2 || len(got.Commits) != 2 ||
		got.PRUrl != "https://github.com/org/repo/pull/7" || got.TestLevel != "RunLocalTests" || !got.Auto {
		t.Fatalf("known fields changed on load: %+v", got)
	}
	if got.HoldPoint != "" || got.SourceBranch != "" || got.CommitSubjects != nil || got.Reused || got.Pushed ||
		got.EmptyOverride || got.PackageXMLPath != "" || got.DestructiveChangesPath != "" || got.OriginalBranch != "" {
		t.Fatalf("hold fields must be zero for a record written before them: %+v", got)
	}
	listed, err := w.List()
	if err != nil || len(listed) != 1 || listed[0].RunID != got.RunID {
		t.Fatalf("List must still return the record: %v (err %v)", listed, err)
	}
}

// TestWriter_Discard_RemovesOnlyARunThatNeverValidated: a run that stopped on
// a branch collision and was abandoned leaves no record; a run with a job id
// is never discarded.
func TestWriter_Discard_RemovesOnlyARunThatNeverValidated(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	mustSave(t, w, runs.Record{RunID: "collided", HoldPoint: "branch_collision"})
	mustSave(t, w, runs.Record{RunID: "validated", JobID: "0Af1", Status: "Succeeded"})

	if err := w.Discard("collided"); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if _, err := w.Load("collided"); err == nil {
		t.Fatal("the discarded run must be gone")
	}
	if err := w.Discard("validated"); err == nil {
		t.Fatal("a run with a job id must not be discarded")
	}
	if _, err := w.Load("validated"); err != nil {
		t.Fatalf("the refused run must be untouched: %v", err)
	}
	for _, id := range []string{"", "missing", "../collided", "a/b"} {
		if err := w.Discard(id); err == nil {
			t.Errorf("Discard(%q) must fail", id)
		}
	}
	if _, err := os.Stat(filepath.Join(base, ".deploydeck", "runs")); err != nil {
		t.Fatalf("the runs directory must survive: %v", err)
	}
}

// TestWriter_Discard_RejectsAnythingThatIsNotARunID: Discard only ever
// removes one run directory of its own store, whatever it is handed.
func TestWriter_Discard_RejectsAnythingThatIsNotARunID(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	root := filepath.Join(base, ".deploydeck", "runs")
	other := filepath.Join(base, ".deploydeck", "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	mustSave(t, w, runs.Record{RunID: "a", Ticket: "T"})
	for _, p := range []string{filepath.Join(other, "run.json"), filepath.Join(root, "run.json")} {
		if err := os.WriteFile(p, []byte(`{"runId":"x"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, id := range []string{"", ".", "..", "../other", "a/../a", "a/", "/a", "./a", "a/.", "..\\other", "nope"} {
		if err := w.Discard(id); err == nil {
			t.Errorf("Discard(%q) must fail", id)
		}
	}
	for _, p := range []string{filepath.Join(other, "run.json"), filepath.Join(root, "a", "run.json"), filepath.Join(root, "run.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed", p)
		}
	}
}

// TestWriter_Discard_RefusesARecordThatIsMoreThanACollision: only the bare
// record of a branch collision may be discarded. Anything that says the run
// went further (a job, a phase, a PR, a mode, a status, persisted reports or
// any other file next to run.json) is refused and left untouched.
func TestWriter_Discard_RefusesARecordThatIsMoreThanACollision(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	root := filepath.Join(base, ".deploydeck", "runs")

	for id, rec := range map[string]runs.Record{
		"job":      {RunID: "job", JobID: "J"},
		"phase":    {RunID: "phase", Phase: "done", Commits: []string{"a"}, HoldPoint: "package_review"},
		"conflict": {RunID: "conflict", Phase: "git-conflict", Commits: []string{"a"}},
		"mode":     {RunID: "mode", Mode: "delta", ManifestPath: "p"},
		"status":   {RunID: "status", Status: "Failed"},
		"pr":       {RunID: "pr", PRUrl: "https://x/pull/1", CreatedAt: time.Now()},
	} {
		mustSave(t, w, rec)
		before, _ := os.ReadFile(filepath.Join(root, id, "run.json"))
		if err := w.Discard(id); err == nil {
			t.Errorf("Discard(%s) must be refused", id)
		}
		if after, err := os.ReadFile(filepath.Join(root, id, "run.json")); err != nil || string(after) != string(before) {
			t.Errorf("%s: a refused record must be left untouched (err %v)", id, err)
		}
	}

	for _, companion := range []string{"report-001.json", "validate.json", "cancel.json"} {
		id := "with-" + companion
		mustSave(t, w, runs.Record{RunID: id, HoldPoint: "branch_collision"})
		if err := os.WriteFile(filepath.Join(root, id, companion), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := w.Discard(id); err == nil {
			t.Errorf("a record with %s must not be discarded", companion)
		}
		if _, err := os.Stat(filepath.Join(root, id, companion)); err != nil {
			t.Errorf("%s was removed", companion)
		}
	}

	mustSave(t, w, runs.Record{RunID: "bare", Ticket: "PROJ-1", Target: "UAT", Commits: []string{"a"}, HoldPoint: "branch_collision", CreatedAt: time.Now()})
	if err := w.Discard("bare"); err != nil {
		t.Fatalf("a bare collision record is discarded: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "bare")); !os.IsNotExist(err) {
		t.Fatalf("the bare record must be gone (err %v)", err)
	}
}

// TestRecord_Blocker_RoundTripsAndIsOmittedWhenEmpty: the blocker of a held
// run is stored under "blocker"; a run without one writes no such key, and a
// run.json written before the field existed loads with none.
func TestRecord_Blocker_RoundTripsAndIsOmittedWhenEmpty(t *testing.T) {
	base := t.TempDir()
	w := runs.NewWriter(base)
	read := func(runID string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(base, ".deploydeck", "runs", runID, "run.json"))
		if err != nil {
			t.Fatalf("reading run.json: %v", err)
		}
		return string(raw)
	}

	mustSave(t, w, runs.Record{RunID: "run-blocked", Ticket: "PROJ-1", Target: "UAT", HoldPoint: "push_preparation", Blocker: "push_failed"})
	got, err := w.Load("run-blocked")
	if err != nil || got.Blocker != "push_failed" {
		t.Fatalf("Load: blocker %q, err %v", got.Blocker, err)
	}
	if raw := read("run-blocked"); !strings.Contains(raw, `"blocker": "push_failed"`) {
		t.Errorf("run.json lacks the blocker:\n%s", raw)
	}

	mustSave(t, w, runs.Record{RunID: "run-plain", Ticket: "PROJ-1", Target: "UAT", HoldPoint: "succeeded"})
	if raw := read("run-plain"); strings.Contains(raw, `"blocker"`) {
		t.Errorf("run.json carries a blocker for a run that has none:\n%s", raw)
	}
	if got, err := w.Load("run-plain"); err != nil || got.Blocker != "" {
		t.Fatalf("Load: blocker %q, err %v", got.Blocker, err)
	}
}
