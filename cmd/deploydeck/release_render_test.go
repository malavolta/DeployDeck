package main

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/release"
)

// localDay is noon of a local calendar day, so the rendered date never
// depends on the machine's time zone.
func localDay(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 12, 0, 0, 0, time.Local)
}

// mergedIn builds a Story.Merges map with one merge in each environment.
func mergedIn(environments ...string) map[string][]release.Merge {
	merges := make(map[string][]release.Merge, len(environments))
	for _, environment := range environments {
		merges[environment] = []release.Merge{{Env: environment, Date: localDay(2026, time.November, 23)}}
	}
	return merges
}

// productionStories builds n EN MAIN rows, PROD-001 onwards.
func productionStories(n int) []release.Story {
	var stories []release.Story
	for i := 1; i <= n; i++ {
		key := fmt.Sprintf("PROD-%03d", i)
		stories = append(stories, release.Story{
			Key:          key,
			Ticket:       key,
			State:        release.StateInProduction,
			Merges:       mergedIn("INT", "UAT"),
			InProduction: true,
			Branch:       "feature/" + key,
		})
	}
	return stories
}

// sampleWindow is the window of the S8 sample.
func sampleWindow() release.Window {
	return release.Window{Start: localDay(2026, time.October, 23), PreviousRelease: "Release/Octubre2026"}
}

// sampleView wraps a board with the fetch time of the S8 sample.
func sampleView(board release.Board) releaseBoardView {
	return releaseBoardView{
		Board:      board,
		LastFetch:  time.Date(2026, time.November, 26, 12, 55, 0, 0, time.Local),
		FetchKnown: true,
	}
}

// candidate, inProgress and noTicket build the rows the tests share.
func candidate(key, branch string, base release.BaseCheck, environments ...string) release.Story {
	return release.Story{Key: key, Ticket: key, State: release.StateCandidate, Merges: mergedIn(environments...), Branch: branch, Base: base}
}

func inProgress(key, branch string, missing []string, environments ...string) release.Story {
	return release.Story{Key: key, Ticket: key, State: release.StateInProgress, Merges: mergedIn(environments...), Branch: branch, Missing: missing}
}

func assertRendered(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("rendered output mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func renderBoard(view releaseBoardView) string {
	var buf bytes.Buffer
	renderReleaseBoard(&buf, view)
	return buf.String()
}

// TestRenderReleaseBoard_SpecSample reproduces the S8 sample byte for byte.
func TestRenderReleaseBoard_SpecSample(t *testing.T) {
	stories := []release.Story{
		candidate("PROYECTO-2354", "UserStory/PROYECTO-2354-V2", release.BaseCheck{Status: release.BaseDiffers, Total: 6, Unmatched: 5}, "INT", "UAT"),
		candidate("PROYECTO-2371", "refactor/PROYECTO-2371", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "INT", "UAT"),
		inProgress("PROYECTO-2138", "UserStory/PROYECTO-2138", []string{"UAT"}, "INT"),
		{Key: "feature/AREA_Agente_VirtualV6", State: release.StateNoTicket, Merges: mergedIn("INT", "UAT"), Branch: "feature/AREA_Agente_VirtualV6"},
	}
	stories = append(stories, productionStories(39)...)

	got := renderBoard(sampleView(release.Board{
		Environments: []string{"INT", "INTEG", "UAT"},
		Window:       sampleWindow(),
		Stories:      stories,
	}))

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

CANDIDATAS (2)
  HISTORIA       INT  INTEG  UAT  MAIN  RAMA
  PROYECTO-2354  ✔    ·      ✔    ·     UserStory/PROYECTO-2354-V2  ⚠ base ≠ UAT (5 de 6 commits sin equivalente)
  PROYECTO-2371  ✔    ·      ✔    ·     refactor/PROYECTO-2371

EN CURSO (1)
  HISTORIA       INT  INTEG  UAT  MAIN  RAMA
  PROYECTO-2138  ✔    ·      ·    ·     UserStory/PROYECTO-2138  falta UAT

SIN TICKET (1)
  HISTORIA                       INT  INTEG  UAT  MAIN  RAMA
  feature/AREA_Agente_VirtualV6  ✔    ·      ✔    ·     feature/AREA_Agente_VirtualV6

EN MAIN (39) — usar --all para listarlas

Resumen: 2 candidatas · 1 en curso · 0 en release · 1 sin ticket · 39 en main
`
	assertRendered(t, got, want)
}

// TestRenderReleaseBoard_All lists EN MAIN like any other section.
func TestRenderReleaseBoard_All(t *testing.T) {
	stories := append([]release.Story{
		candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "UAT"),
	}, productionStories(2)...)

	view := sampleView(release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), Stories: stories})
	view.All = true

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-7    ·    ✔    ·     feature/PROJ-7

EN MAIN (2)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROD-001  ✔    ✔    ✔     feature/PROD-001
  PROD-002  ✔    ✔    ✔     feature/PROD-002

Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 2 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_ReleaseBranch covers the RELEASE column, the
// `Rama de release:` line and the EN RELEASE section.
func TestRenderReleaseBoard_ReleaseBranch(t *testing.T) {
	stories := []release.Story{
		candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "UAT"),
		{Key: "PROJ-8", Ticket: "PROJ-8", State: release.StateInRelease, Merges: mergedIn("INT", "UAT"), InRelease: true, Branch: "feature/PROJ-8"},
		{Key: "PROJ-9", Ticket: "PROJ-9", State: release.StateInRelease, InRelease: true, Branch: "feature/PROJ-9"},
	}

	view := sampleView(release.Board{
		Environments:  []string{"INT", "UAT"},
		Window:        sampleWindow(),
		ReleaseBranch: "Release/Diciembre2026",
		Stories:       stories,
	})

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55
Rama de release: Release/Diciembre2026

CANDIDATAS (1)
  HISTORIA  INT  UAT  RELEASE  MAIN  RAMA
  PROJ-7    ·    ✔    ·        ·     feature/PROJ-7

EN RELEASE (2)
  HISTORIA  INT  UAT  RELEASE  MAIN  RAMA
  PROJ-8    ✔    ✔    ✔        ·     feature/PROJ-8
  PROJ-9    ·    ·    ✔        ·     feature/PROJ-9

Resumen: 1 candidatas · 0 en curso · 2 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_WindowLine covers the three other window origins
// (the previous-release one is the S8 sample).
func TestRenderReleaseBoard_WindowLine(t *testing.T) {
	start := localDay(2026, time.September, 26)
	cases := []struct {
		name   string
		window release.Window
		source string
		value  string
		want   string
	}{
		{"since flag", release.Window{Start: start, Explicit: true}, "--since", "2m", "Ventana: desde 2026-09-26 (--since 2m)"},
		{"config window", release.Window{Start: start, Explicit: true}, "release.window", "2026-09-26", "Ventana: desde 2026-09-26 (release.window 2026-09-26)"},
		{"no previous release", release.Window{Start: start}, "", "", "Ventana: desde 2026-09-26 (sin release anterior: 60 días)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := sampleView(release.Board{Environments: []string{"UAT"}, Window: tc.window})
			view.WindowSource, view.WindowValue = tc.source, tc.value

			want := "Tablero de release\n" + tc.want + "\nÚltimo fetch: 2026-11-26 12:55\n\nNo hay historias en la ventana.\n"
			assertRendered(t, renderBoard(view), want)
		})
	}
}

// TestRenderReleaseBoard_UnknownFetch prints `desconocido` when the
// repository never fetched (or its fetch time could not be read).
func TestRenderReleaseBoard_UnknownFetch(t *testing.T) {
	view := releaseBoardView{Board: release.Board{Environments: []string{"UAT"}, Window: sampleWindow()}}

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: desconocido

No hay historias en la ventana.
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_Annotations covers the annotations the S8 sample
// does not show.
func TestRenderReleaseBoard_Annotations(t *testing.T) {
	stories := []release.Story{
		candidate("PROJ-1", "feature/PROJ-1", release.BaseCheck{Status: release.BaseMissing}, "UAT"),
		candidate("PROJ-2", "feature/PROJ-2", release.BaseCheck{Status: release.BaseUnknown}, "UAT2"),
		candidate("PROJ-3", "feature/PROJ-3", release.BaseCheck{}, "UAT"),
		inProgress("PROJ-4", "feature/PROJ-4", []string{"UAT", "UAT2"}, "INT"),
	}

	view := sampleView(release.Board{Environments: []string{"INT", "UAT", "UAT2"}, Window: sampleWindow(), Stories: stories})

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

CANDIDATAS (3)
  HISTORIA  INT  UAT  UAT2  MAIN  RAMA
  PROJ-1    ·    ✔    ·     ·     feature/PROJ-1  ⚠ sin rama base
  PROJ-2    ·    ·    ✔     ·     feature/PROJ-2  ⚠ base no comparable
  PROJ-3    ·    ✔    ·     ·     feature/PROJ-3

EN CURSO (1)
  HISTORIA  INT  UAT  UAT2  MAIN  RAMA
  PROJ-4    ✔    ·    ·     ·     feature/PROJ-4  falta UAT o UAT2

Resumen: 3 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_NoTicketInMain shows MAIN on a no-ticket row whose
// base name reached production (S7).
func TestRenderReleaseBoard_NoTicketInMain(t *testing.T) {
	stories := []release.Story{
		{Key: "hotfix/20261104", State: release.StateNoTicket, Merges: mergedIn("UAT"), InProduction: true, Branch: "hotfix/20261104"},
	}

	view := sampleView(release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), Stories: stories})

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55

SIN TICKET (1)
  HISTORIA         INT  UAT  MAIN  RAMA
  hotfix/20261104  ·    ✔    ✔     hotfix/20261104

Resumen: 0 candidatas · 0 en curso · 0 en release · 1 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_Empty is the empty-board variant: header, the
// single line, no summary.
func TestRenderReleaseBoard_Empty(t *testing.T) {
	view := sampleView(release.Board{
		Environments:  []string{"INT", "UAT"},
		Window:        sampleWindow(),
		ReleaseBranch: "Release/Diciembre2026",
	})

	want := `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55
Rama de release: Release/Diciembre2026

No hay historias en la ventana.
`
	assertRendered(t, renderBoard(view), want)
}

// --- detail (S9) -------------------------------------------------------------

func renderDetail(t *testing.T, board release.Board, ticket string) string {
	t.Helper()
	var buf bytes.Buffer
	if err := renderReleaseDetail(&buf, board, ticket); err != nil {
		t.Fatalf("renderReleaseDetail(%s): %v", ticket, err)
	}
	return buf.String()
}

// sampleDetailStory is the story of the S9 sample.
func sampleDetailStory() release.Story {
	day := localDay(2026, time.November, 23)
	return release.Story{
		Key:    "PROYECTO-2371",
		Ticket: "PROYECTO-2371",
		State:  release.StateCandidate,
		Merges: map[string][]release.Merge{
			"INT": {{Env: "INT", Branch: "refactor/PROYECTO-2371-INT", PR: 926, Date: day}},
			"UAT": {{Env: "UAT", Branch: "refactor/PROYECTO-2371-UAT", PR: 927, Date: day}},
		},
		Branch: "refactor/PROYECTO-2371",
		Base:   release.BaseCheck{Status: release.BaseMatches, Total: 1},
	}
}

func detailBoard(stories ...release.Story) release.Board {
	return release.Board{Environments: []string{"INT", "INTEG", "UAT"}, Window: sampleWindow(), Stories: stories}
}

// TestRenderReleaseDetail_SpecSample reproduces the S9 sample byte for byte.
func TestRenderReleaseDetail_SpecSample(t *testing.T) {
	want := `PROYECTO-2371
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
	assertRendered(t, renderDetail(t, detailBoard(sampleDetailStory()), "PROYECTO-2371"), want)
}

// TestRenderReleaseDetail_MergeWithoutPR prints `-` in the PR column and
// keeps the columns after it aligned.
func TestRenderReleaseDetail_MergeWithoutPR(t *testing.T) {
	story := sampleDetailStory()
	story.Merges["INT"][0].PR = 0

	want := `PROYECTO-2371
   INT    MERGEADO  -     2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
	assertRendered(t, renderDetail(t, detailBoard(story), "PROYECTO-2371"), want)
}

// TestRenderReleaseDetail_TwoMergesInOneEnvironment prints one line per
// merge, in the order the board carries them (newest first).
func TestRenderReleaseDetail_TwoMergesInOneEnvironment(t *testing.T) {
	story := sampleDetailStory()
	story.Merges["UAT"] = []release.Merge{
		{Env: "UAT", Branch: "refactor/PROYECTO-2371-UAT-V2", PR: 1001, Date: localDay(2026, time.November, 25)},
		{Env: "UAT", Branch: "refactor/PROYECTO-2371-UAT", PR: 927, Date: localDay(2026, time.November, 23)},
	}

	want := `PROYECTO-2371
   INT    MERGEADO  #926   2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #1001  2026-11-25  refactor/PROYECTO-2371-UAT-V2
   UAT    MERGEADO  #927   2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
	assertRendered(t, renderDetail(t, detailBoard(story), "PROYECTO-2371"), want)
}

// TestRenderReleaseDetail_StateLines covers every state line other than the
// candidate one of the S9 sample.
func TestRenderReleaseDetail_StateLines(t *testing.T) {
	day := localDay(2026, time.November, 23)
	intMerge := map[string][]release.Merge{"INT": {{Env: "INT", Branch: "feature/PROJ-1-INT", PR: 5, Date: day}}}

	t.Run("in progress, one required", func(t *testing.T) {
		story := release.Story{Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInProgress, Merges: intMerge, Missing: []string{"UAT"}}
		want := `PROJ-1
   INT    MERGEADO  #5  2026-11-23  feature/PROJ-1-INT
   INTEG  —
   UAT    —
   MAIN   NO ESTÁ
EN CURSO — falta UAT
`
		assertRendered(t, renderDetail(t, detailBoard(story), "PROJ-1"), want)
	})

	t.Run("in progress, two required", func(t *testing.T) {
		story := release.Story{Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInProgress, Merges: intMerge, Missing: []string{"UAT", "UAT2"}}
		board := release.Board{Environments: []string{"INT", "UAT", "UAT2"}, Window: sampleWindow(), Stories: []release.Story{story}}
		want := `PROJ-1
   INT   MERGEADO  #5  2026-11-23  feature/PROJ-1-INT
   UAT   —
   UAT2  —
   MAIN  NO ESTÁ
EN CURSO — falta UAT o UAT2
`
		assertRendered(t, renderDetail(t, board, "PROJ-1"), want)
	})

	t.Run("in release", func(t *testing.T) {
		story := release.Story{Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInRelease, Merges: intMerge, InRelease: true}
		board := detailBoard(story)
		board.ReleaseBranch = "Release/Diciembre2026"
		want := `PROJ-1
   INT      MERGEADO  #5  2026-11-23  feature/PROJ-1-INT
   INTEG    —
   UAT      —
   RELEASE  MERGEADO
   MAIN     NO ESTÁ
EN RELEASE — Release/Diciembre2026
`
		assertRendered(t, renderDetail(t, board, "PROJ-1"), want)
	})

	t.Run("release given, story not in it", func(t *testing.T) {
		board := detailBoard(sampleDetailStory())
		board.ReleaseBranch = "Release/Diciembre2026"
		want := `PROYECTO-2371
   INT      MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG    —
   UAT      MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   RELEASE  —
   MAIN     NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
		assertRendered(t, renderDetail(t, board, "PROYECTO-2371"), want)
	})

	t.Run("in main", func(t *testing.T) {
		story := release.Story{Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInProduction, Merges: intMerge, InProduction: true}
		want := `PROJ-1
   INT    MERGEADO  #5  2026-11-23  feature/PROJ-1-INT
   INTEG  —
   UAT    —
   MAIN   MERGEADO
EN MAIN
`
		assertRendered(t, renderDetail(t, detailBoard(story), "PROJ-1"), want)
	})
}

// TestRenderReleaseDetail_BaseWarning adds the S8 annotation as a last line.
func TestRenderReleaseDetail_BaseWarning(t *testing.T) {
	cases := []struct {
		name string
		base release.BaseCheck
		want string
	}{
		{"differs", release.BaseCheck{Status: release.BaseDiffers, Total: 6, Unmatched: 5}, "⚠ base ≠ UAT (5 de 6 commits sin equivalente)"},
		{"missing", release.BaseCheck{Status: release.BaseMissing}, "⚠ sin rama base"},
		{"unknown", release.BaseCheck{Status: release.BaseUnknown}, "⚠ base no comparable"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			story := sampleDetailStory()
			story.Base = tc.base

			want := `PROYECTO-2371
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
` + tc.want + "\n"
			assertRendered(t, renderDetail(t, detailBoard(story), "PROYECTO-2371"), want)
		})
	}
}

// TestRenderReleaseDetail_NoData fails without writing anything when the
// ticket has no row; a no-ticket row never answers for a ticket.
func TestRenderReleaseDetail_NoData(t *testing.T) {
	board := detailBoard(sampleDetailStory(), release.Story{Key: "PROJ-9", State: release.StateNoTicket})

	for _, ticket := range []string{"PROYECTO-9999", "PROJ-9"} {
		var buf bytes.Buffer
		err := renderReleaseDetail(&buf, board, ticket)
		if err == nil {
			t.Fatalf("renderReleaseDetail(%s) = nil, want an error", ticket)
		}
		if want := "no data for " + ticket + " in the window"; err.Error() != want {
			t.Errorf("error = %q, want %q", err.Error(), want)
		}
		if buf.Len() != 0 {
			t.Errorf("a failed detail must write nothing, got:\n%s", buf.String())
		}
	}
}
