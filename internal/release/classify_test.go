package release_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/release"
)

var (
	testNow     = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	windowStart = time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC)
)

// day returns a date n days after the start of the test window (negative n
// is before the window).
func day(n int) time.Time {
	return windowStart.AddDate(0, 0, n)
}

func baseOptions() release.Options {
	return release.Options{
		Environments:      []string{"INT", "INTEG", "UAT", "UAT2"},
		Production:        "main",
		ReleasePattern:    "Release/*",
		CandidateRequires: []string{"UAT", "UAT2"},
		TicketPatterns:    []string{`OTACUPYR-?[0-9]+`},
		Now:               testNow,
	}
}

func merge(env, branch string, pr int, date time.Time) release.Merge {
	return release.Merge{Env: env, Branch: branch, PR: pr, Date: date, SHA: "sha-" + env + "-" + branch}
}

func factsWith(env, production, rel []release.Merge) release.Facts {
	return release.Facts{
		Window:           release.Window{Start: windowStart, PreviousRelease: "Release/Octubre2026"},
		EnvMerges:        env,
		ProductionMerges: production,
		ReleaseMerges:    rel,
	}
}

func storyByKey(t *testing.T, board release.Board, key string) release.Story {
	t.Helper()
	for _, story := range board.Stories {
		if story.Key == key {
			return story
		}
	}
	t.Fatalf("no story %q on the board; keys = %v", key, keysOf(board.Stories))
	return release.Story{}
}

func keysOf(stories []release.Story) []string {
	keys := make([]string, 0, len(stories))
	for _, story := range stories {
		keys = append(keys, story.Key)
	}
	return keys
}

func TestClassifyCandidate(t *testing.T) {
	opts := baseOptions()
	facts := factsWith([]release.Merge{
		merge("INT", "refactor/OTACUPYR-2371-INT", 926, day(30)),
		merge("UAT", "refactor/OTACUPYR-2371-UAT", 927, day(31)),
	}, nil, nil)

	board := release.Classify(facts, opts)

	if len(board.Stories) != 1 {
		t.Fatalf("stories = %v, want exactly one", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if story.Key != "OTACUPYR-2371" || story.Ticket != "OTACUPYR-2371" {
		t.Errorf("Key/Ticket = %q/%q, want OTACUPYR-2371", story.Key, story.Ticket)
	}
	if story.State != release.StateCandidate {
		t.Errorf("State = %v, want StateCandidate", story.State)
	}
	if story.InProduction || story.InRelease {
		t.Errorf("InProduction/InRelease = %v/%v, want false/false", story.InProduction, story.InRelease)
	}
	if story.Branch != "refactor/OTACUPYR-2371" {
		t.Errorf("Branch = %q, want refactor/OTACUPYR-2371", story.Branch)
	}
	if story.Missing != nil {
		t.Errorf("Missing = %v, want nil for a candidate", story.Missing)
	}
	if story.Base.Status != release.BaseNotChecked {
		t.Errorf("Base.Status = %v, want BaseNotChecked", story.Base.Status)
	}
	if got := story.Merges["UAT"]; len(got) != 1 || got[0].PR != 927 {
		t.Errorf("Merges[UAT] = %+v, want the single PR 927 merge", got)
	}
	if got := story.Merges["INT"]; len(got) != 1 || got[0].PR != 926 {
		t.Errorf("Merges[INT] = %+v, want the single PR 926 merge", got)
	}
	if got := story.Merges["INTEG"]; len(got) != 0 {
		t.Errorf("Merges[INTEG] = %+v, want none", got)
	}
}

func TestClassifyCandidateThroughAnyRequiredEnvironment(t *testing.T) {
	facts := factsWith([]release.Merge{merge("UAT2", "feature/OTACUPYR-10-UAT2", 1, day(3))}, nil, nil)

	story := storyByKey(t, release.Classify(facts, baseOptions()), "OTACUPYR-10")

	if story.State != release.StateCandidate {
		t.Fatalf("State = %v, want StateCandidate", story.State)
	}
}

func TestClassifyInProgressRecordsWhatIsMissing(t *testing.T) {
	opts := baseOptions()
	facts := factsWith([]release.Merge{merge("INT", "UserStory/OTACUPYR-2138-INT", 900, day(5))}, nil, nil)

	story := storyByKey(t, release.Classify(facts, opts), "OTACUPYR-2138")

	if story.State != release.StateInProgress {
		t.Fatalf("State = %v, want StateInProgress", story.State)
	}
	if !reflect.DeepEqual(story.Missing, []string{"UAT", "UAT2"}) {
		t.Errorf("Missing = %v, want [UAT UAT2]", story.Missing)
	}
	if story.Branch != "UserStory/OTACUPYR-2138" {
		t.Errorf("Branch = %q, want UserStory/OTACUPYR-2138", story.Branch)
	}
}

func TestClassifyInProductionWinsOverRequiredEnvironment(t *testing.T) {
	facts := factsWith(
		[]release.Merge{merge("UAT", "feature/OTACUPYR-1-UAT", 10, day(4))},
		// Older than the window: it still makes the ticket "in production".
		[]release.Merge{merge("", "feature/otacupyr1", 3, day(-200))},
		nil,
	)

	story := storyByKey(t, release.Classify(facts, baseOptions()), "OTACUPYR-1")

	if story.State != release.StateInProduction {
		t.Fatalf("State = %v, want StateInProduction", story.State)
	}
	if !story.InProduction {
		t.Errorf("InProduction = false, want true")
	}
	if story.Missing != nil {
		t.Errorf("Missing = %v, want nil", story.Missing)
	}
}

func TestClassifyInReleaseWinsOverRequiredEnvironment(t *testing.T) {
	opts := baseOptions()
	opts.ReleaseBranch = "Release/Noviembre2026"
	facts := factsWith(
		[]release.Merge{merge("UAT", "feature/OTACUPYR-2-UAT", 11, day(4))},
		nil,
		[]release.Merge{merge("", "feature/OTACUPYR-2", 12, day(6))},
	)

	board := release.Classify(facts, opts)
	story := storyByKey(t, board, "OTACUPYR-2")

	if story.State != release.StateInRelease {
		t.Fatalf("State = %v, want StateInRelease", story.State)
	}
	if !story.InRelease || story.InProduction {
		t.Errorf("InRelease/InProduction = %v/%v, want true/false", story.InRelease, story.InProduction)
	}
	if board.ReleaseBranch != "Release/Noviembre2026" {
		t.Errorf("Board.ReleaseBranch = %q, want Release/Noviembre2026", board.ReleaseBranch)
	}
}

func TestClassifyInProductionWinsOverInRelease(t *testing.T) {
	opts := baseOptions()
	opts.ReleaseBranch = "Release/Noviembre2026"
	facts := factsWith(
		nil,
		[]release.Merge{merge("", "feature/OTACUPYR-3", 20, day(2))},
		[]release.Merge{merge("", "feature/OTACUPYR-3", 21, day(3))},
	)

	story := storyByKey(t, release.Classify(facts, opts), "OTACUPYR-3")

	if story.State != release.StateInProduction {
		t.Fatalf("State = %v, want StateInProduction", story.State)
	}
	if !story.InProduction || !story.InRelease {
		t.Errorf("InProduction/InRelease = %v/%v, want true/true", story.InProduction, story.InRelease)
	}
}

func TestClassifyProductionOnlyMergeInsideWindowGetsARow(t *testing.T) {
	facts := factsWith(nil, []release.Merge{
		merge("", "hotfix/OTACUPYR-50", 30, day(1)),
		// Exactly at the window start counts as inside.
		merge("", "hotfix/OTACUPYR-51-UAT", 31, day(0)),
	}, nil)

	board := release.Classify(facts, baseOptions())

	if !reflect.DeepEqual(keysOf(board.Stories), []string{"OTACUPYR-50", "OTACUPYR-51"}) {
		t.Fatalf("keys = %v, want [OTACUPYR-50 OTACUPYR-51]", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if story.State != release.StateInProduction || !story.InProduction {
		t.Errorf("State/InProduction = %v/%v, want StateInProduction/true", story.State, story.InProduction)
	}
	if story.Branch != "hotfix/OTACUPYR-50" {
		t.Errorf("Branch = %q, want hotfix/OTACUPYR-50", story.Branch)
	}
	if len(story.Merges) != 0 {
		t.Errorf("Merges = %v, want no environment merges", story.Merges)
	}
	if board.Stories[1].Branch != "hotfix/OTACUPYR-51" {
		t.Errorf("Branch = %q, want the base name hotfix/OTACUPYR-51", board.Stories[1].Branch)
	}
}

func TestClassifyProductionMergeOlderThanWindowGetsNoRow(t *testing.T) {
	facts := factsWith(nil, []release.Merge{merge("", "feature/OTACUPYR-60", 40, day(-1))}, nil)

	board := release.Classify(facts, baseOptions())

	if len(board.Stories) != 0 {
		t.Fatalf("stories = %v, want none", keysOf(board.Stories))
	}
}

func TestClassifyReleaseOnlyTicketGetsARow(t *testing.T) {
	opts := baseOptions()
	opts.ReleaseBranch = "Release/Noviembre2026"
	// Dated before the window: release tickets get a row regardless.
	facts := factsWith(nil, nil, []release.Merge{merge("", "feature/OTACUPYR-70-UAT", 50, day(-10))})

	board := release.Classify(facts, opts)

	if len(board.Stories) != 1 {
		t.Fatalf("stories = %v, want exactly one", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if story.Key != "OTACUPYR-70" || story.State != release.StateInRelease || !story.InRelease {
		t.Errorf("story = %q %v InRelease=%v, want OTACUPYR-70 StateInRelease true", story.Key, story.State, story.InRelease)
	}
	if story.Branch != "feature/OTACUPYR-70" {
		t.Errorf("Branch = %q, want feature/OTACUPYR-70", story.Branch)
	}
}

func TestClassifyNoTicketRowIsKeyedByBaseName(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("INT", "feature/INSS_Agente_VirtualV6-INT", 60, day(8)),
		merge("UAT", "feature/INSS_Agente_VirtualV6-UAT", 61, day(9)),
	}, nil, nil)

	board := release.Classify(facts, baseOptions())

	if len(board.Stories) != 1 {
		t.Fatalf("stories = %v, want exactly one", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if story.Key != "feature/INSS_Agente_VirtualV6" || story.Ticket != "" {
		t.Errorf("Key/Ticket = %q/%q, want feature/INSS_Agente_VirtualV6 and no ticket", story.Key, story.Ticket)
	}
	// No ticket wins over every other state, even merged into a required
	// environment.
	if story.State != release.StateNoTicket {
		t.Errorf("State = %v, want StateNoTicket", story.State)
	}
	if story.InProduction {
		t.Errorf("InProduction = true, want false")
	}
	if story.Branch != "feature/INSS_Agente_VirtualV6" {
		t.Errorf("Branch = %q, want feature/INSS_Agente_VirtualV6", story.Branch)
	}
	if len(story.Merges["INT"]) != 1 || len(story.Merges["UAT"]) != 1 {
		t.Errorf("Merges = %v, want one in INT and one in UAT", story.Merges)
	}
}

func TestClassifyNoTicketRowInProductionByCaseInsensitiveBaseName(t *testing.T) {
	facts := factsWith(
		[]release.Merge{merge("UAT", "feature/Agente-UAT", 70, day(8))},
		// Different case, older than the window, no suffix.
		[]release.Merge{merge("", "FEATURE/agente", 71, day(-90))},
		nil,
	)

	board := release.Classify(facts, baseOptions())

	if !reflect.DeepEqual(keysOf(board.Stories), []string{"feature/Agente"}) {
		t.Fatalf("keys = %v, want [feature/Agente]", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if story.State != release.StateNoTicket {
		t.Errorf("State = %v, want StateNoTicket", story.State)
	}
	if !story.InProduction {
		t.Errorf("InProduction = false, want true")
	}
}

func TestClassifyCollapsesDifferentlyNamedBranchesOfATicket(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("INT", "UserStory/OTACUPYR-2354-INT", 1, day(1)),
		merge("INT", "fix/otacupyr2354-retry-INT", 2, day(3)),
		merge("UAT", "UserStory/OTACUPYR-2354-V2-UAT", 3, day(6)),
		merge("UAT", "UserStory/Otacupyr-2354-UAT", 4, day(2)),
	}, nil, nil)

	board := release.Classify(facts, baseOptions())

	if !reflect.DeepEqual(keysOf(board.Stories), []string{"OTACUPYR-2354"}) {
		t.Fatalf("keys = %v, want the single row OTACUPYR-2354", keysOf(board.Stories))
	}
	story := board.Stories[0]
	if len(story.Merges["INT"]) != 2 || len(story.Merges["UAT"]) != 2 {
		t.Fatalf("Merges = %v, want two in INT and two in UAT", story.Merges)
	}
	// Branch is the base name of the newest merge source of the row.
	if story.Branch != "UserStory/OTACUPYR-2354-V2" {
		t.Errorf("Branch = %q, want UserStory/OTACUPYR-2354-V2", story.Branch)
	}
}

func TestClassifyOrdersEnvironmentMergesNewestFirst(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("UAT", "feature/OTACUPYR-5-UAT", 1, day(2)),
		merge("UAT", "feature/OTACUPYR-5-UAT", 3, day(9)),
		merge("UAT", "feature/OTACUPYR-5-UAT", 2, day(5)),
	}, nil, nil)

	story := storyByKey(t, release.Classify(facts, baseOptions()), "OTACUPYR-5")

	var prs []int
	for _, m := range story.Merges["UAT"] {
		prs = append(prs, m.PR)
	}
	if !reflect.DeepEqual(prs, []int{3, 2, 1}) {
		t.Fatalf("PR order = %v, want [3 2 1] (newest first)", prs)
	}
}

func TestClassifySortsStoriesByKeyAndCarriesBoardHeader(t *testing.T) {
	opts := baseOptions()
	facts := factsWith([]release.Merge{
		merge("UAT", "feature/OTACUPYR-300-UAT", 1, day(2)),
		merge("INT", "feature/zeta-INT", 2, day(2)),
		merge("INT", "feature/OTACUPYR-100-INT", 3, day(2)),
		merge("UAT", "feature/OTACUPYR-200-UAT", 4, day(2)),
	}, nil, nil)

	board := release.Classify(facts, opts)

	want := []string{"OTACUPYR-100", "OTACUPYR-200", "OTACUPYR-300", "feature/zeta"}
	if !reflect.DeepEqual(keysOf(board.Stories), want) {
		t.Fatalf("keys = %v, want %v", keysOf(board.Stories), want)
	}
	if !reflect.DeepEqual(board.Environments, opts.Environments) {
		t.Errorf("Board.Environments = %v, want %v", board.Environments, opts.Environments)
	}
	if board.Window != facts.Window {
		t.Errorf("Board.Window = %+v, want %+v", board.Window, facts.Window)
	}
	if board.ReleaseBranch != "" {
		t.Errorf("Board.ReleaseBranch = %q, want empty", board.ReleaseBranch)
	}
}

func TestBoardByState(t *testing.T) {
	facts := factsWith([]release.Merge{
		merge("UAT", "feature/OTACUPYR-300-UAT", 1, day(2)),
		merge("INT", "feature/OTACUPYR-100-INT", 3, day(2)),
		merge("UAT", "feature/OTACUPYR-200-UAT", 4, day(2)),
	}, nil, nil)
	board := release.Classify(facts, baseOptions())

	if got := keysOf(board.ByState(release.StateCandidate)); !reflect.DeepEqual(got, []string{"OTACUPYR-200", "OTACUPYR-300"}) {
		t.Errorf("candidates = %v, want [OTACUPYR-200 OTACUPYR-300]", got)
	}
	if got := keysOf(board.ByState(release.StateInProgress)); !reflect.DeepEqual(got, []string{"OTACUPYR-100"}) {
		t.Errorf("in progress = %v, want [OTACUPYR-100]", got)
	}
	if got := board.ByState(release.StateInProduction); len(got) != 0 {
		t.Errorf("in production = %v, want none", keysOf(got))
	}
}
