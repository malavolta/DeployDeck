package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/secret"
)

// fixedReleaseRepo is the fixture of TestRunReleaseStatus_FixedClock: the
// repository dated 2026-11-23, a six-week window, a fetch on 2026-11-26.
func fixedReleaseRepo(t *testing.T) (dir string, now, fetched time.Time) {
	t.Helper()
	dir = newReleaseRepo(t, localDay(2026, time.November, 23))
	writeReleaseConfig(t, dir, releaseConfigBody+"release:\n  window: 6w\n")
	fetched = time.Date(2026, time.November, 26, 11, 30, 0, 0, time.Local)
	fetchHead := filepath.Join(dir, ".git", "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fetchHead, fetched, fetched); err != nil {
		t.Fatal(err)
	}
	return dir, localDay(2026, time.November, 26), fetched
}

func releaseStatusOutput(t *testing.T, dir string, args releaseStatusArgs, now time.Time) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runReleaseStatus(&buf, dir, args, now); err != nil {
		t.Fatalf("runReleaseStatus(%+v): %v", args, err)
	}
	return buf.String()
}

func boolPtr(b bool) *bool { return &b }

func TestRunReleaseStatus_JSON_Board(t *testing.T) {
	dir, now, fetched := fixedReleaseRepo(t)
	before := repoState(t, dir)

	var got releaseBoardJSON
	decodeStrict(t, releaseStatusOutput(t, dir, releaseStatusArgs{JSON: true}, now), &got)

	if day := got.Window.Start.Local().Format("2006-01-02"); day != "2026-10-15" || got.Window.Source != "release.window" || got.Window.Value != "6w" {
		t.Errorf("window = %+v (starts %s)", got.Window, day)
	}
	if got.LastFetch == nil || !got.LastFetch.Equal(fetched) {
		t.Errorf("lastFetch = %v, want %v", got.LastFetch, fetched)
	}
	got.Window.Start, got.LastFetch = time.Time{}, nil
	want := releaseBoardJSON{
		Window:       releaseWindowJSON{Source: "release.window", Value: "6w"},
		Environments: []string{"INT", "UAT"},
		Stories: []releaseStoryJSON{
			{Key: "PROJ-1", Ticket: "PROJ-1", State: "candidate", Branch: "feature/PROJ-1",
				Merged: map[string]bool{"INT": true, "UAT": true}, Base: &releaseBaseJSON{Status: "matches", Total: 1}},
			{Key: "PROJ-2", Ticket: "PROJ-2", State: "in_progress", Branch: "feature/PROJ-2",
				Merged: map[string]bool{"INT": true, "UAT": false}, Missing: []string{"UAT"}, Note: "falta UAT"},
		},
		Summary: releaseSummaryJSON{Candidates: 1, InProgress: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("board =\n%+v\nwant\n%+v", got, want)
	}

	// The human form of the same fixture is the board it has always been.
	human := `Tablero de release
Ventana: desde 2026-10-15 (release.window 6w)
Último fetch: 2026-11-26 11:30

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-1    ✔    ✔    ·     feature/PROJ-1

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-2    ✔    ·    ·     feature/PROJ-2  falta UAT

Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, releaseStatusOutput(t, dir, releaseStatusArgs{}, now), human)

	if after := repoState(t, dir); after != before {
		t.Error("release status --json must be read-only")
	}
}

func TestRunReleaseStatus_JSON_ReleaseBranchSinceAndEmptyWindow(t *testing.T) {
	dir, now, _ := fixedReleaseRepo(t)

	var got releaseBoardJSON
	decodeStrict(t, releaseStatusOutput(t, dir, releaseStatusArgs{JSON: true, Release: "Release/Next", All: true}, now), &got)
	if got.ReleaseBranch != "Release/Next" || len(got.Stories) != 3 || got.Summary != (releaseSummaryJSON{Candidates: 1, InProgress: 1, InRelease: 1}) {
		t.Fatalf("board = %+v", got)
	}
	wantThird := releaseStoryJSON{Key: "PROJ-3", Ticket: "PROJ-3", State: "in_release", Branch: "feature/PROJ-3",
		Merged: map[string]bool{"INT": false, "UAT": false}, InRelease: boolPtr(true)}
	if !reflect.DeepEqual(got.Stories[2], wantThird) {
		t.Errorf("third story = %+v\nwant %+v", got.Stories[2], wantThird)
	}
	if first := got.Stories[0]; first.InRelease == nil || *first.InRelease {
		t.Errorf("with a release branch every story says whether it is in it: %+v", first)
	}

	var empty releaseBoardJSON
	stdout := releaseStatusOutput(t, dir, releaseStatusArgs{JSON: true, Since: "2026-11-25"}, now)
	decodeStrict(t, stdout, &empty)
	if empty.Window.Source != "--since" || empty.Window.Value != "2026-11-25" || len(empty.Stories) != 0 || empty.Summary != (releaseSummaryJSON{}) {
		t.Errorf("empty board = %+v", empty)
	}
	if !strings.Contains(stdout, `"stories": []`) {
		t.Errorf("an empty board lists no stories, as an empty array:\n%s", stdout)
	}
}

func TestRunReleaseStatus_JSON_Detail(t *testing.T) {
	dir, now, _ := fixedReleaseRepo(t)

	var got releaseDetailJSON
	decodeStrict(t, releaseStatusOutput(t, dir, releaseStatusArgs{JSON: true, Ticket: "proj1"}, now), &got)

	story := got.Story
	if len(story.Merges) != 2 {
		t.Fatalf("merges = %+v", story.Merges)
	}
	for i, m := range story.Merges {
		if m.Date.Local().Format("2006-01-02") != "2026-11-23" || len(m.SHA) != 40 {
			t.Errorf("merge %d = %+v", i, m)
		}
		story.Merges[i].Date, story.Merges[i].SHA = time.Time{}, ""
	}
	want := releaseDetailJSON{
		Environments: []string{"INT", "UAT"},
		Story: releaseStoryJSON{
			Key: "PROJ-1", Ticket: "PROJ-1", State: "candidate", Branch: "feature/PROJ-1",
			Merged: map[string]bool{"INT": true, "UAT": true}, Base: &releaseBaseJSON{Status: "matches", Total: 1},
			Merges: []releaseMergeJSON{
				{Environment: "INT", Branch: "feature/PROJ-1-INT", PR: 11},
				{Environment: "UAT", Branch: "feature/PROJ-1-UAT", PR: 12},
			},
		},
	}
	got.Story = story
	if !reflect.DeepEqual(got, want) {
		t.Errorf("detail =\n%+v\nwant\n%+v", got, want)
	}

	// The human form of the same ticket, unchanged.
	human := `PROJ-1
   INT   MERGEADO  #11  2026-11-23  feature/PROJ-1-INT
   UAT   MERGEADO  #12  2026-11-23  feature/PROJ-1-UAT
   MAIN  NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
	assertRendered(t, releaseStatusOutput(t, dir, releaseStatusArgs{Ticket: "proj1"}, now), human)
}

func TestRunReleaseStatus_JSON_Jira(t *testing.T) {
	r := newReleaseJiraRun(t)

	stdout, err := r.run(t, releaseStatusArgs{JSON: true})
	if err != nil {
		t.Fatalf("release status --json: %v", err)
	}
	var got releaseBoardJSON
	decodeStrict(t, stdout, &got)

	days := 20
	wantJira := &releaseJiraJSON{Available: true, Host: r.fake.host(),
		NextRelease: &releaseNextJSON{Name: "Release 2026-12-16", Date: "2026-12-16", DaysLeft: &days}}
	if !reflect.DeepEqual(got.Jira, wantJira) {
		t.Errorf("jira = %+v (next %+v)\nwant %+v", got.Jira, got.Jira.NextRelease, wantJira)
	}
	if len(got.Stories) != 2 {
		t.Fatalf("stories = %+v", got.Stories)
	}
	if j := got.Stories[0].Jira; !reflect.DeepEqual(j, &releaseStoryJiraJSON{Status: "En Progreso", Warning: "⚠ Jira no la da por lista"}) {
		t.Errorf("jira of PROJ-1 = %+v", j)
	}
	if j := got.Stories[1].Jira; !reflect.DeepEqual(j, &releaseStoryJiraJSON{Status: "Listo para liberar", Warning: "⚠ Jira la da por lista"}) {
		t.Errorf("jira of PROJ-2 = %+v", j)
	}
	r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)

	// The detail carries the summary and the fix versions.
	stdout, err = r.run(t, releaseStatusArgs{JSON: true, Ticket: "PROJ-1"})
	if err != nil {
		t.Fatalf("release status PROJ-1 --json: %v", err)
	}
	var detail releaseDetailJSON
	decodeStrict(t, stdout, &detail)
	wantStory := &releaseStoryJiraJSON{Status: "En Progreso", Summary: "Alta de expedientes", FixVersions: []string{"Release 2026-12-16"}, Warning: "⚠ Jira no la da por lista"}
	if !reflect.DeepEqual(detail.Story.Jira, wantStory) {
		t.Errorf("jira of the detail = %+v\nwant %+v", detail.Story.Jira, wantStory)
	}

	// Jira that cannot be used never fails the command: the document says why.
	r.env = map[string]string{}
	r.store = secret.NewMemory()
	stdout, err = r.run(t, releaseStatusArgs{JSON: true})
	if err != nil {
		t.Fatalf("release status --json without credentials: %v", err)
	}
	var unavailable releaseBoardJSON
	decodeStrict(t, stdout, &unavailable)
	if j := unavailable.Jira; j == nil || j.Available || j.Unavailable != releaseJiraNoCredentials || len(unavailable.Stories) != 2 || unavailable.Stories[0].Jira != nil {
		t.Errorf("board without credentials = %+v (jira %+v)", unavailable, unavailable.Jira)
	}

	// --no-jira: Jira takes no part, and the document has no jira at all.
	stdout, err = r.run(t, releaseStatusArgs{JSON: true, NoJira: true})
	if err != nil || strings.Contains(stdout, `"jira"`) {
		t.Errorf("--no-jira --json: err %v\n%s", err, stdout)
	}
}

func TestReleaseStatusCmd_JSON_ThroughTheCommandTree(t *testing.T) {
	dir := newReleaseRepo(t, recentStamp())
	run := func(args ...string) (stdout, stderr string, err error) {
		t.Helper()
		t.Chdir(dir)
		var out, errOut bytes.Buffer
		cmd := newRootCmd(Deps{})
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(args)
		err = cmd.Execute()
		return out.String(), errOut.String(), err
	}

	stdout, stderr, err := run("release", "status", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("release status --json: err %v, stderr %q", err, stderr)
	}
	var board releaseBoardJSON
	decodeStrict(t, stdout, &board)
	if board.Window.Source != "default" || board.LastFetch != nil || len(board.Stories) != 2 || board.Jira != nil {
		t.Errorf("board = %+v", board)
	}
	for _, name := range []string{`"window"`, `"start"`, `"source"`, `"environments"`, `"stories"`, `"key"`, `"ticket"`, `"state"`, `"branch"`, `"merged"`, `"inProduction"`, `"missing"`, `"note"`, `"summary"`, `"candidates"`, `"inProgress"`, `"inRelease"`, `"noTicket"`} {
		if !strings.Contains(stdout, name) {
			t.Errorf("the JSON lacks %s:\n%s", name, stdout)
		}
	}

	// Failures keep their exit status; with --json they are the document.
	const unknown = "release status: no data for PROJ-999 in the window"
	stdout, stderr, err = run("release", "status", "proj-999")
	assertReleaseFailure(t, stdout, err, unknown)
	if stderr != "Error: "+unknown+"\n" {
		t.Errorf("stderr of the human form changed: %q", stderr)
	}
	stdout, stderr, err = run("release", "status", "proj-999", "--json")
	var ee exitError
	var doc jsonError
	decodeStrict(t, stdout, &doc)
	if !errors.As(err, &ee) || exitCodeFor(err) != 1 || doc.Error != unknown || stderr != "" {
		t.Errorf("unknown ticket --json: err %v, error %q, stderr %q", err, doc.Error, stderr)
	}
	stdout, _, err = run("release", "status", "--since", "soon", "--json")
	decodeStrict(t, stdout, &doc)
	if exitCodeFor(err) != 1 || doc.Error != `release status: invalid --since "soon" (use Nd, Nw, Nm or YYYY-MM-DD)` {
		t.Errorf("invalid --since --json: err %v, error %q", err, doc.Error)
	}

	statusCmd, _, err := newRootCmd(Deps{}).Find([]string{"release", "status"})
	if err != nil {
		t.Fatal(err)
	}
	if flag := statusCmd.Flags().Lookup("json"); flag == nil || flag.DefValue != "false" || !strings.Contains(statusCmd.Long, "--json") {
		t.Errorf("`release status` should define and document --json, off by default")
	}
}
