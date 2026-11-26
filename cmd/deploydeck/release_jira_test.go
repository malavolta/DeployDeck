package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/release"
	"github.com/malavolta/DeployDeck/internal/secret"
)

// --- renderer: fixtures ------------------------------------------------------

// The status lists of the S4 sample.
var (
	sampleReady = []string{"LISTO PARA LIBERAR"}
	sampleDone  = []string{"COMPLETADO"}
)

// fetchedJira is the Jira part of a view whose data was fetched on
// 2026-11-26 from acme.atlassian.net, with the S4 status lists and no next
// release.
func fetchedJira(issues map[string]releaseJiraIssue) releaseJiraView {
	return releaseJiraView{
		Fetched:       true,
		Host:          "acme.atlassian.net",
		Today:         localDay(2026, time.November, 26),
		Issues:        issues,
		ReadyStatuses: sampleReady,
		DoneStatuses:  sampleDone,
	}
}

func withStatus(status string) releaseJiraIssue { return releaseJiraIssue{Status: status} }

// midnight is the calendar date PickNextRelease returns: 00:00 local time.
func midnight(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.Local)
}

func inReleaseStory(key string) release.Story {
	return release.Story{Key: key, Ticket: key, State: release.StateInRelease, Merges: mergedIn("INT"), InRelease: true, Branch: "feature/" + key}
}

func inMainStory(key string) release.Story {
	return release.Story{Key: key, Ticket: key, State: release.StateInProduction, Merges: mergedIn("INT", "UAT"), InProduction: true, Branch: "feature/" + key}
}

const sampleBoardHeader = `Tablero de release
Ventana: desde 2026-10-23 (release anterior: Release/Octubre2026)
Último fetch: 2026-11-26 12:55
`

// --- renderer: S7 ------------------------------------------------------------

// TestRenderReleaseBoard_JiraSpecSample reproduces the S7 example byte for
// byte, under the S6 header line of the same day.
func TestRenderReleaseBoard_JiraSpecSample(t *testing.T) {
	view := sampleView(release.Board{
		Environments: []string{"INT", "INTEG", "UAT", "UAT2"},
		Window:       sampleWindow(),
		Stories: []release.Story{
			candidate("PROYECTO-1996", "feature/PROYECTO-1996-Informe-Demo-Ejemplo", release.BaseCheck{Status: release.BaseMissing}, "INT", "INTEG", "UAT", "UAT2"),
			inProgress("PROYECTO-2138", "UserStory/PROYECTO-2138", []string{"UAT", "UAT2"}, "INT"),
			candidate("PROYECTO-2371", "refactor/PROYECTO-2371", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "INT", "UAT"),
		},
	})
	view.Jira = fetchedJira(map[string]releaseJiraIssue{
		"PROYECTO-1996": withStatus("EN PROGRESO"),
		"PROYECTO-2138": withStatus("LISTO PARA LIBERAR"),
		"PROYECTO-2371": withStatus("LISTO PARA LIBERAR"),
	})
	view.Jira.HasNext = true
	view.Jira.NextName = "Release 2026-12-16"
	view.Jira.NextDate = midnight(2026, time.December, 16)

	want := sampleBoardHeader + `Jira: acme.atlassian.net · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)

CANDIDATAS (2)
  HISTORIA       INT  INTEG  UAT  UAT2  MAIN  JIRA                RAMA
  PROYECTO-1996  ✔    ✔      ✔    ✔     ·     EN PROGRESO         feature/PROYECTO-1996-Informe-Demo-Ejemplo  ⚠ sin rama base  ⚠ Jira no la da por lista
  PROYECTO-2371  ✔    ·      ✔    ·     ·     LISTO PARA LIBERAR  refactor/PROYECTO-2371

EN CURSO (1)
  HISTORIA       INT  INTEG  UAT  UAT2  MAIN  JIRA                RAMA
  PROYECTO-2138  ✔    ·      ·    ·     ·     LISTO PARA LIBERAR  UserStory/PROYECTO-2138  falta UAT o UAT2  ⚠ Jira la da por lista

Resumen: 2 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_JiraHeaderLine covers every variant of the S6 line
// and its position.
func TestRenderReleaseBoard_JiraHeaderLine(t *testing.T) {
	next := func(name string, date time.Time) releaseJiraView {
		view := fetchedJira(nil)
		view.HasNext, view.NextName, view.NextDate = true, name, date
		return view
	}
	unavailable := func(reason string) releaseJiraView { return releaseJiraView{Unavailable: reason} }

	cases := []struct {
		name string
		jira releaseJiraView
		want string
	}{
		{"twenty days", next("Release 2026-12-16", midnight(2026, time.December, 16)),
			"Jira: acme.atlassian.net · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)"},
		{"one day", next("Release 2026-11-27", midnight(2026, time.November, 27)),
			"Jira: acme.atlassian.net · próxima release: Release 2026-11-27 (2026-11-27, faltan 1 día)"},
		{"today", next("Release 2026-11-26", midnight(2026, time.November, 26)),
			"Jira: acme.atlassian.net · próxima release: Release 2026-11-26 (2026-11-26, es hoy)"},
		{"across a daylight-saving change", next("Release Abril", midnight(2027, time.April, 5)),
			"Jira: acme.atlassian.net · próxima release: Release Abril (2027-04-05, faltan 130 días)"},
		{"no date", next("Release Diciembre", time.Time{}),
			"Jira: acme.atlassian.net · próxima release: Release Diciembre"},
		{"no next release", fetchedJira(nil), "Jira: acme.atlassian.net"},
		{"no credentials", unavailable(releaseJiraNoCredentials),
			"Jira: no disponible (sin credenciales; ejecutar: deploydeck jira login)"},
		{"rejected", unavailable(releaseJiraRejected),
			"Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)"},
		{"other failure", unavailable("jira: unexpected status 500 from /rest/api/3/search/jql"),
			"Jira: no disponible (jira: unexpected status 500 from /rest/api/3/search/jql)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := sampleView(release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow()})
			view.Jira = tc.jira
			want := sampleBoardHeader + tc.want + "\n\nNo hay historias en la ventana.\n"
			assertRendered(t, renderBoard(view), want)
		})
	}

	t.Run("after the release-branch line", func(t *testing.T) {
		view := sampleView(release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), ReleaseBranch: "Release/Diciembre2026"})
		view.Jira = fetchedJira(nil)
		want := sampleBoardHeader + "Rama de release: Release/Diciembre2026\nJira: acme.atlassian.net\n\nNo hay historias en la ventana.\n"
		assertRendered(t, renderBoard(view), want)
	})
}

// TestRenderReleaseBoard_JiraUnavailable_BoardAsWithoutJira: an unusable
// Jira adds the header line and nothing else, even if the view carries
// issues.
func TestRenderReleaseBoard_JiraUnavailable_BoardAsWithoutJira(t *testing.T) {
	board := release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories: []release.Story{
			candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMissing}, "UAT"),
		},
	}
	plain := renderBoard(sampleView(board))

	view := sampleView(board)
	view.Jira = releaseJiraView{
		Unavailable:   releaseJiraRejected,
		Issues:        map[string]releaseJiraIssue{"PROJ-7": withStatus("EN PROGRESO")},
		ReadyStatuses: sampleReady,
	}

	line := "Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)\n"
	want := strings.Replace(plain, sampleBoardHeader, sampleBoardHeader+line, 1)
	assertRendered(t, renderBoard(view), want)
	if !strings.Contains(want, line) || strings.Contains(want, "JIRA") {
		t.Fatalf("the expectation itself is wrong:\n%s", want)
	}
}

// TestRenderReleaseBoard_JiraWarningRules covers every row of the S7 table
// in one board: each state, each outcome, `—` for rows without data, the
// base warning before the Jira one, `falta …` first, EN MAIN with --all,
// and the case-insensitive, trimmed comparison.
func TestRenderReleaseBoard_JiraWarningRules(t *testing.T) {
	matches := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	view := sampleView(release.Board{
		Environments:  []string{"INT", "UAT"},
		Window:        sampleWindow(),
		ReleaseBranch: "Release/Dic",
		Stories: []release.Story{
			candidate("C-1", "feature/C-1", release.BaseCheck{Status: release.BaseDiffers, Total: 6, Unmatched: 5}, "INT", "UAT"),
			candidate("C-2", "feature/C-2", matches, "INT", "UAT"),
			candidate("C-3", "feature/C-3", matches, "INT", "UAT"),
			candidate("C-4", "feature/C-4", matches, "INT", "UAT"),
			candidate("C-5", "feature/C-5", release.BaseCheck{Status: release.BaseUnknown}, "INT", "UAT"),
			inMainStory("M-1"),
			inMainStory("M-2"),
			inMainStory("M-3"),
			inProgress("P-1", "feature/P-1", []string{"UAT"}, "INT"),
			inProgress("P-2", "feature/P-2", []string{"UAT"}, "INT"),
			inProgress("P-3", "feature/P-3", []string{"UAT"}, "INT"),
			inReleaseStory("R-1"),
			inReleaseStory("R-2"),
			inReleaseStory("R-3"),
			{Key: "feature/loose", State: release.StateNoTicket, Merges: mergedIn("INT"), Branch: "feature/loose"},
		},
	})
	view.All = true
	view.Jira = fetchedJira(map[string]releaseJiraIssue{
		"C-1": withStatus("EN PROGRESO"),
		"C-2": withStatus("completado"),            // in D, other case: wins over "not in R"
		"C-3": withStatus("  Listo Para Liberar "), // in R, other case, untrimmed
		// C-4: Jira did not return it.
		"C-5": withStatus("LISTO PARA LIBERAR"),
		"M-1": withStatus("EN PROGRESO"),
		"M-2": withStatus("Completado"),
		// M-3: no data.
		"P-1": withStatus("listo para liberar"),
		"P-2": withStatus("COMPLETADO"),
		"P-3": withStatus("EN PROGRESO"),
		"R-1": withStatus("EN PROGRESO"),
		"R-2": withStatus("COMPLETADO"),
		"R-3": withStatus("LISTO PARA LIBERAR"),
		// A row without ticket never has data, whatever the map holds.
		"feature/loose": withStatus("EN PROGRESO"),
	})

	want := sampleBoardHeader + `Rama de release: Release/Dic
Jira: acme.atlassian.net

CANDIDATAS (5)
  HISTORIA  INT  UAT  RELEASE  MAIN  JIRA                RAMA
  C-1       ✔    ✔    ·        ·     EN PROGRESO         feature/C-1  ⚠ base ≠ UAT (5 de 6 commits sin equivalente)  ⚠ Jira no la da por lista
  C-2       ✔    ✔    ·        ·     completado          feature/C-2  ⚠ Jira la da por cerrada
  C-3       ✔    ✔    ·        ·     Listo Para Liberar  feature/C-3
  C-4       ✔    ✔    ·        ·     —                   feature/C-4
  C-5       ✔    ✔    ·        ·     LISTO PARA LIBERAR  feature/C-5  ⚠ base no comparable

EN CURSO (3)
  HISTORIA  INT  UAT  RELEASE  MAIN  JIRA                RAMA
  P-1       ✔    ·    ·        ·     listo para liberar  feature/P-1  falta UAT  ⚠ Jira la da por lista
  P-2       ✔    ·    ·        ·     COMPLETADO          feature/P-2  falta UAT  ⚠ Jira la da por cerrada
  P-3       ✔    ·    ·        ·     EN PROGRESO         feature/P-3  falta UAT

EN RELEASE (3)
  HISTORIA  INT  UAT  RELEASE  MAIN  JIRA                RAMA
  R-1       ✔    ·    ✔        ·     EN PROGRESO         feature/R-1  ⚠ Jira no la da por lista
  R-2       ✔    ·    ✔        ·     COMPLETADO          feature/R-2  ⚠ Jira la da por cerrada
  R-3       ✔    ·    ✔        ·     LISTO PARA LIBERAR  feature/R-3

SIN TICKET (1)
  HISTORIA       INT  UAT  RELEASE  MAIN  JIRA  RAMA
  feature/loose  ✔    ·    ·        ·     —     feature/loose

EN MAIN (3)
  HISTORIA  INT  UAT  RELEASE  MAIN  JIRA         RAMA
  M-1       ✔    ✔    ·        ✔     EN PROGRESO  feature/M-1  ⚠ Jira sin cerrar
  M-2       ✔    ✔    ·        ✔     Completado   feature/M-2
  M-3       ✔    ✔    ·        ✔     —            feature/M-3

Resumen: 5 candidatas · 3 en curso · 3 en release · 1 sin ticket · 3 en main
`
	assertRendered(t, renderBoard(view), want)
}

// TestRenderReleaseBoard_JiraWarnings_NeedTheirLists: a rule only applies
// when the lists it mentions are configured.
func TestRenderReleaseBoard_JiraWarnings_NeedTheirLists(t *testing.T) {
	matches := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	board := release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories: []release.Story{
			candidate("C-1", "feature/C-1", matches, "INT", "UAT"),
			candidate("C-2", "feature/C-2", matches, "INT", "UAT"),
			inMainStory("M-1"),
			inProgress("P-1", "feature/P-1", []string{"UAT"}, "INT"),
			inProgress("P-2", "feature/P-2", []string{"UAT"}, "INT"),
		},
	}
	issues := map[string]releaseJiraIssue{
		"C-1": withStatus("EN PROGRESO"),
		"C-2": withStatus("COMPLETADO"),
		"M-1": withStatus("EN PROGRESO"),
		"P-1": withStatus("LISTO PARA LIBERAR"),
		"P-2": withStatus("COMPLETADO"),
	}

	// The rows up to RAMA are the same in the three cases.
	const (
		c1 = "  C-1       ✔    ✔    ·     EN PROGRESO  feature/C-1"
		c2 = "  C-2       ✔    ✔    ·     COMPLETADO   feature/C-2"
		p1 = "  P-1       ✔    ·    ·     LISTO PARA LIBERAR  feature/P-1  falta UAT"
		p2 = "  P-2       ✔    ·    ·     COMPLETADO          feature/P-2  falta UAT"
		m1 = "  M-1       ✔    ✔    ✔     EN PROGRESO  feature/M-1"
	)
	body := func(c1Note, c2Note, p1Note, p2Note, m1Note string) string {
		return sampleBoardHeader + "Jira: acme.atlassian.net\n\n" +
			"CANDIDATAS (2)\n  HISTORIA  INT  UAT  MAIN  JIRA         RAMA\n" + c1 + c1Note + "\n" + c2 + c2Note + "\n\n" +
			"EN CURSO (2)\n  HISTORIA  INT  UAT  MAIN  JIRA                RAMA\n" + p1 + p1Note + "\n" + p2 + p2Note + "\n\n" +
			"EN MAIN (1)\n  HISTORIA  INT  UAT  MAIN  JIRA         RAMA\n" + m1 + m1Note + "\n\n" +
			"Resumen: 2 candidatas · 2 en curso · 0 en release · 0 sin ticket · 1 en main\n"
	}

	cases := []struct {
		name        string
		ready, done []string
		want        string
	}{
		{"neither list", nil, nil, body("", "", "", "", "")},
		{"only readyStatuses", sampleReady, nil,
			body("  ⚠ Jira no la da por lista", "  ⚠ Jira no la da por lista", "  ⚠ Jira la da por lista", "", "")},
		{"only doneStatuses", nil, sampleDone,
			body("", "  ⚠ Jira la da por cerrada", "", "  ⚠ Jira la da por cerrada", "  ⚠ Jira sin cerrar")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := sampleView(board)
			view.All = true
			view.Jira = fetchedJira(issues)
			view.Jira.ReadyStatuses, view.Jira.DoneStatuses = tc.ready, tc.done
			assertRendered(t, renderBoard(view), tc.want)
		})
	}
}

// TestRenderReleaseBoard_JiraCollapsedMain keeps the one-line EN MAIN of the
// default board.
func TestRenderReleaseBoard_JiraCollapsedMain(t *testing.T) {
	view := sampleView(release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories:      []release.Story{inMainStory("M-1")},
	})
	view.Jira = fetchedJira(map[string]releaseJiraIssue{"M-1": withStatus("EN PROGRESO")})

	want := sampleBoardHeader + `Jira: acme.atlassian.net

EN MAIN (1) — usar --all para listarlas

Resumen: 0 candidatas · 0 en curso · 0 en release · 0 sin ticket · 1 en main
`
	assertRendered(t, renderBoard(view), want)
}

// --- renderer: S8 ------------------------------------------------------------

func renderJiraDetail(t *testing.T, board release.Board, ticket string, jiraView releaseJiraView) string {
	t.Helper()
	var buf bytes.Buffer
	if err := renderReleaseDetailWith(&buf, board, ticket, jiraView); err != nil {
		t.Fatalf("renderReleaseDetailWith(%s): %v", ticket, err)
	}
	return buf.String()
}

// TestRenderReleaseDetail_JiraSpecSample reproduces the S8 example. The
// example's label column is five wide although its longest label has four
// letters: it is the real board (INT, INTEG, UAT, UAT2) with the INTEG and
// UAT2 lines left out. Every environment prints a line and the column is as
// wide as the longest label (HU-021 S9), so both shapes are pinned: the
// real one, whose lines are the example's byte for byte plus those two, and
// the two-environment one, whose column is four wide.
func TestRenderReleaseDetail_JiraSpecSample(t *testing.T) {
	story := release.Story{
		Key:    "PROYECTO-2320",
		Ticket: "PROYECTO-2320",
		State:  release.StateInProduction,
		Merges: map[string][]release.Merge{
			"INT": {{Env: "INT", Branch: "UserStory/PROYECTO-2320-INT", PR: 846, Date: localDay(2026, time.November, 11)}},
		},
		InProduction: true,
	}
	board := release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), Stories: []release.Story{story}}
	jiraView := fetchedJira(map[string]releaseJiraIssue{
		"PROYECTO-2320": {
			Summary:     "AREA - Provincia de derivación dinámica para TRAMITE",
			Status:      "COMPLETADO",
			FixVersions: []string{"Release 2026-11-18"},
		},
	})

	want := `PROYECTO-2320 — AREA - Provincia de derivación dinámica para TRAMITE
   INT    MERGEADO  #846  2026-11-11  UserStory/PROYECTO-2320-INT
   INTEG  —
   UAT    —
   UAT2   —
   MAIN   MERGEADO
   JIRA   COMPLETADO · Release 2026-11-18
EN MAIN
`
	board.Environments = []string{"INT", "INTEG", "UAT", "UAT2"}
	assertRendered(t, renderJiraDetail(t, board, "PROYECTO-2320", jiraView), want)

	want = `PROYECTO-2320 — AREA - Provincia de derivación dinámica para TRAMITE
   INT   MERGEADO  #846  2026-11-11  UserStory/PROYECTO-2320-INT
   UAT   —
   MAIN  MERGEADO
   JIRA  COMPLETADO · Release 2026-11-18
EN MAIN
`
	board.Environments = []string{"INT", "UAT"}
	assertRendered(t, renderJiraDetail(t, board, "PROYECTO-2320", jiraView), want)
}

func TestRenderReleaseDetail_Jira(t *testing.T) {
	t.Run("no fix versions, base warning then Jira warning", func(t *testing.T) {
		story := sampleDetailStory()
		story.Base = release.BaseCheck{Status: release.BaseMissing}
		jiraView := fetchedJira(map[string]releaseJiraIssue{
			"PROYECTO-2371": {Summary: "Refactor del alta", Status: "EN PROGRESO"},
		})
		want := `PROYECTO-2371 — Refactor del alta
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
   JIRA   EN PROGRESO
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
⚠ sin rama base
⚠ Jira no la da por lista
`
		assertRendered(t, renderJiraDetail(t, detailBoard(story), "PROYECTO-2371", jiraView), want)
	})

	t.Run("several fix versions, JIRA widens the label column", func(t *testing.T) {
		story := release.Story{
			Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInProgress, Missing: []string{"QA"},
			Merges: map[string][]release.Merge{"IT": {{Env: "IT", Branch: "feature/PROJ-1-IT", PR: 5, Date: localDay(2026, time.November, 23)}}},
		}
		// Production is "MAIN" in the renderer; with two-letter environments
		// the label column is as wide as MAIN and JIRA.
		board := release.Board{Environments: []string{"IT", "QA"}, Window: sampleWindow(), Stories: []release.Story{story}}
		jiraView := fetchedJira(map[string]releaseJiraIssue{
			"PROJ-1": {Summary: "Alta", Status: "LISTO PARA LIBERAR", FixVersions: []string{"Release 2026-12-16", "Hotfix 3"}},
		})
		want := `PROJ-1 — Alta
   IT    MERGEADO  #5  2026-11-23  feature/PROJ-1-IT
   QA    —
   MAIN  NO ESTÁ
   JIRA  LISTO PARA LIBERAR · Release 2026-12-16, Hotfix 3
EN CURSO — falta QA
⚠ Jira la da por lista
`
		assertRendered(t, renderJiraDetail(t, board, "PROJ-1", jiraView), want)
	})

	t.Run("with a release branch, JIRA follows MAIN", func(t *testing.T) {
		story := release.Story{
			Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateInRelease, InRelease: true,
			Merges: map[string][]release.Merge{"INT": {{Env: "INT", Branch: "feature/PROJ-1-INT", PR: 5, Date: localDay(2026, time.November, 23)}}},
		}
		board := detailBoard(story)
		board.ReleaseBranch = "Release/Diciembre2026"
		jiraView := fetchedJira(map[string]releaseJiraIssue{"PROJ-1": {Summary: "Alta", Status: "COMPLETADO"}})
		want := `PROJ-1 — Alta
   INT      MERGEADO  #5  2026-11-23  feature/PROJ-1-INT
   INTEG    —
   UAT      —
   RELEASE  MERGEADO
   MAIN     NO ESTÁ
   JIRA     COMPLETADO
EN RELEASE — Release/Diciembre2026
⚠ Jira la da por cerrada
`
		assertRendered(t, renderJiraDetail(t, board, "PROJ-1", jiraView), want)
	})

	// Without data for the ticket, with Jira unavailable, or with no Jira
	// at all, the block is exactly today's.
	today := renderDetail(t, detailBoard(sampleDetailStory()), "PROYECTO-2371")
	for name, jiraView := range map[string]releaseJiraView{
		"no jira":             {},
		"ticket not returned": fetchedJira(map[string]releaseJiraIssue{"PROYECTO-1": withStatus("EN PROGRESO")}),
		"unavailable": {
			Unavailable: releaseJiraRejected,
			Issues:      map[string]releaseJiraIssue{"PROYECTO-2371": withStatus("EN PROGRESO")},
		},
	} {
		t.Run(name+" prints today's block", func(t *testing.T) {
			assertRendered(t, renderJiraDetail(t, detailBoard(sampleDetailStory()), "PROYECTO-2371", jiraView), today)
		})
	}

	t.Run("unknown ticket still fails and writes nothing", func(t *testing.T) {
		var buf bytes.Buffer
		err := renderReleaseDetailWith(&buf, detailBoard(sampleDetailStory()), "PROYECTO-9999", fetchedJira(nil))
		if err == nil || err.Error() != "no data for PROYECTO-9999 in the window" || buf.Len() != 0 {
			t.Fatalf("err = %v, output = %q", err, buf.String())
		}
	})
}

// --- renderer: S9 ------------------------------------------------------------

// hostileText tries to forge a board line and clear the screen.
const hostileText = "line1\nCANDIDATAS (99)\x1b[2J"

// assertNoControlBytes fails when out carries a control character other
// than the newlines that end its lines.
func assertNoControlBytes(t *testing.T, out string) {
	t.Helper()
	if strings.ContainsAny(out, "\x1b\r\t\x00\x07\u0085\u009b") {
		t.Errorf("output carries control characters: %q", out)
	}
}

func TestRenderReleaseBoard_JiraControlCharactersRemoved(t *testing.T) {
	view := sampleView(release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories: []release.Story{
			candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "UAT"),
		},
	})
	view.Jira = fetchedJira(map[string]releaseJiraIssue{"PROJ-7": withStatus(hostileText)})
	view.Jira.HasNext = true
	view.Jira.NextName = "Release\r\n\x1b[31mCANDIDATAS (7)\t"

	want := sampleBoardHeader + `Jira: acme.atlassian.net · próxima release: Release[31mCANDIDATAS (7)

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  JIRA                     RAMA
  PROJ-7    ·    ✔    ·     line1CANDIDATAS (99)[2J  feature/PROJ-7  ⚠ Jira no la da por lista

Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 0 en main
`
	got := renderBoard(view)
	assertRendered(t, got, want)
	assertNoControlBytes(t, got)
}

func TestRenderReleaseBoard_JiraUnavailableReasonIsOneLine(t *testing.T) {
	view := sampleView(release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow()})
	view.Jira = releaseJiraView{Unavailable: "boom\nCANDIDATAS (99)\x1b[2J"}

	want := sampleBoardHeader + "Jira: no disponible (boomCANDIDATAS (99)[2J)\n\nNo hay historias en la ventana.\n"
	got := renderBoard(view)
	assertRendered(t, got, want)
	assertNoControlBytes(t, got)
}

func TestRenderReleaseDetail_JiraControlCharactersRemoved(t *testing.T) {
	jiraView := fetchedJira(map[string]releaseJiraIssue{
		"PROYECTO-2371": {
			Summary:     hostileText,
			Status:      hostileText,
			FixVersions: []string{"Release\n1", "\x1b\r\n", "v2\t"},
		},
	})
	// A fix version that is only control characters disappears.
	want := `PROYECTO-2371 — line1CANDIDATAS (99)[2J
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
   JIRA   line1CANDIDATAS (99)[2J · Release1, v2
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
⚠ Jira no la da por lista
`
	got := renderJiraDetail(t, detailBoard(sampleDetailStory()), "PROYECTO-2371", jiraView)
	assertRendered(t, got, want)
	assertNoControlBytes(t, got)
}

// TestRenderRelease_JiraEmptyText pins the degenerate values: a status that
// is empty once cleaned shows `—` and raises no warning; an empty summary
// leaves the first line of the detail alone.
func TestRenderRelease_JiraEmptyText(t *testing.T) {
	jiraView := fetchedJira(map[string]releaseJiraIssue{"PROYECTO-2371": {Summary: " \n", Status: "\x1b \t"}})

	wantDetail := `PROYECTO-2371
   INT    MERGEADO  #926  2026-11-23  refactor/PROYECTO-2371-INT
   INTEG  —
   UAT    MERGEADO  #927  2026-11-23  refactor/PROYECTO-2371-UAT
   MAIN   NO ESTÁ
   JIRA   —
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`
	assertRendered(t, renderJiraDetail(t, detailBoard(sampleDetailStory()), "PROYECTO-2371", jiraView), wantDetail)

	view := sampleView(detailBoard(sampleDetailStory()))
	view.Jira = jiraView
	wantBoard := sampleBoardHeader + `Jira: acme.atlassian.net

CANDIDATAS (1)
  HISTORIA       INT  INTEG  UAT  MAIN  JIRA  RAMA
  PROYECTO-2371  ✔    ·      ✔    ·     —     refactor/PROYECTO-2371

Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), wantBoard)
}

// --- command: fixtures -------------------------------------------------------

// releaseJiraFake is a TLS test server standing in for Jira Cloud's
// identity, search and versions endpoints. It records every request.
type releaseJiraFake struct {
	srv *httptest.Server

	mu             sync.Mutex
	paths          []string
	jqls           []string
	myselfStatus   int
	searchStatus   int
	versionsStatus int
	issues         map[string]releaseJiraIssue
	versions       []jira.Version
	// echoAuth makes every text field the server returns carry the
	// request's Authorization header and the decoded token.
	echoAuth bool
	// delay is slept before answering every request. stall is a path whose
	// request is held until the client gives up (or fakeStallCap passes)
	// and then answered with an empty 200.
	delay time.Duration
	stall string
	// splitLeak, with echoAuth, is inserted in the middle of the echoed
	// token, to hide it from a redactor that looks before cleaning.
	splitLeak string
}

// fakeStallCap bounds a stalled request, so a client that never gives up
// fails its test instead of hanging it.
const fakeStallCap = 3 * time.Second

func newReleaseJiraFake(t *testing.T) *releaseJiraFake {
	t.Helper()
	f := &releaseJiraFake{
		myselfStatus:   http.StatusOK,
		searchStatus:   http.StatusOK,
		versionsStatus: http.StatusOK,
		issues:         map[string]releaseJiraIssue{},
	}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

var fakeJQLPattern = regexp.MustCompile(`^key in \(([^()]*)\)$`)

func (f *releaseJiraFake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.URL.Path)

	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.stall != "" && r.URL.Path == f.stall {
		select {
		case <-r.Context().Done():
		case <-time.After(fakeStallCap):
		}
		return
	}

	_, token, ok := r.BasicAuth()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	leak := ""
	if f.echoAuth {
		leak = " " + r.Header.Get("Authorization") + " " + token[:len(token)/2] + f.splitLeak + token[len(token)/2:]
	}

	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/rest/api/3/myself":
		w.WriteHeader(f.myselfStatus)
		_, _ = io.WriteString(w, `{"accountId":"abc","displayName":"Nombre Apellido"}`)

	case r.URL.Path == "/rest/api/3/search/jql":
		jql := r.URL.Query().Get("jql")
		f.jqls = append(f.jqls, jql)
		w.WriteHeader(f.searchStatus)

		type named struct {
			Name string `json:"name"`
		}
		type fields struct {
			Summary     string  `json:"summary"`
			Status      named   `json:"status"`
			FixVersions []named `json:"fixVersions"`
		}
		type issue struct {
			Key    string `json:"key"`
			Fields fields `json:"fields"`
		}
		found := []issue{}
		if match := fakeJQLPattern.FindStringSubmatch(jql); match != nil {
			for _, key := range strings.Split(match[1], ", ") {
				stored, known := f.issues[key]
				if !known {
					continue
				}
				entry := issue{Key: key, Fields: fields{Summary: stored.Summary + leak, Status: named{stored.Status + leak}}}
				for _, version := range stored.FixVersions {
					entry.Fields.FixVersions = append(entry.Fields.FixVersions, named{version + leak})
				}
				found = append(found, entry)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": found, "isLast": true})

	case strings.HasPrefix(r.URL.Path, "/rest/api/3/project/") && strings.HasSuffix(r.URL.Path, "/versions"):
		w.WriteHeader(f.versionsStatus)
		type version struct {
			Name        string `json:"name"`
			Released    bool   `json:"released"`
			Archived    bool   `json:"archived"`
			ReleaseDate string `json:"releaseDate,omitempty"`
		}
		versions := []version{}
		for _, v := range f.versions {
			versions = append(versions, version{Name: v.Name + leak, Released: v.Released, Archived: v.Archived, ReleaseDate: v.ReleaseDate})
		}
		_ = json.NewEncoder(w).Encode(versions)

	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func (f *releaseJiraFake) host() string { return strings.TrimPrefix(f.srv.URL, "https://") }

func (f *releaseJiraFake) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.paths...)
}

func (f *releaseJiraFake) searched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.jqls...)
}

const (
	fakeMyself   = "/rest/api/3/myself"
	fakeSearch   = "/rest/api/3/search/jql"
	fakeVersions = "/rest/api/3/project/PROJ/versions"
)

// releaseJiraRun is one `release status` scenario: the repository of
// newReleaseRepo dated 2026-11-23, a fake Jira that knows PROJ-1 and PROJ-2,
// a memory store holding the fixture credentials, and a fixed clock.
type releaseJiraRun struct {
	fake  *releaseJiraFake
	dir   string
	store secret.Store
	env   map[string]string
	now   time.Time

	stdout, stderr bytes.Buffer
}

// releaseJiraConfig is releaseConfigBody plus a fixed window and the jira
// section pointing at server.
func releaseJiraConfig(server string) string {
	return releaseConfigBody + "release:\n  window: 6w\n" +
		"jira:\n  server: " + server + "\n  project: PROJ\n" +
		"  readyStatuses: [\"LISTO PARA LIBERAR\"]\n  doneStatuses: [\"COMPLETADO\"]\n"
}

func newReleaseJiraRun(t *testing.T) *releaseJiraRun {
	t.Helper()
	dir := newReleaseRepo(t, localDay(2026, time.November, 23))

	fake := newReleaseJiraFake(t)
	fake.issues["PROJ-1"] = releaseJiraIssue{Summary: "Alta de expedientes", Status: "En Progreso", FixVersions: []string{"Release 2026-12-16"}}
	fake.issues["PROJ-2"] = releaseJiraIssue{Summary: "Baja de expedientes", Status: "Listo para liberar"}
	fake.versions = []jira.Version{
		{Name: "Release 2026-11-18", Released: true, ReleaseDate: "2026-11-18"},
		{Name: "Release 2026-12-16"},
	}
	writeReleaseConfig(t, dir, releaseJiraConfig(fake.srv.URL))

	store := secret.NewMemory()
	if err := jira.Save(fake.host(), store, jiraTestEmail, jiraTestToken); err != nil {
		t.Fatalf("seeding the memory store: %v", err)
	}
	return &releaseJiraRun{fake: fake, dir: dir, store: store, env: map[string]string{}, now: localDay(2026, time.November, 26)}
}

func (r *releaseJiraRun) deps() jiraDeps {
	return jiraDeps{
		Store:      r.store,
		Getenv:     func(key string) string { return r.env[key] },
		HTTPClient: r.fake.srv.Client(),
	}
}

// run executes the command core with the fixed clock and ALWAYS applies the
// leak assertion, so every command test doubles as a leak test for its path.
func (r *releaseJiraRun) run(t *testing.T, args releaseStatusArgs) (string, error) {
	t.Helper()
	args.Jira = r.deps
	r.stdout.Reset()
	err := runReleaseStatus(&r.stdout, r.dir, args, r.now)
	assertNoLeak(t, r.stdout.String(), r.stderr.String(), err)
	return r.stdout.String(), err
}

// execute runs `deploydeck <args>` through the root command with the fakes
// injected through Deps, the way main() injects the real ones.
func (r *releaseJiraRun) execute(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Chdir(r.dir)
	r.stdout.Reset()

	root := newRootCmd(Deps{Jira: r.deps})
	root.SetOut(&r.stdout)
	root.SetErr(&r.stderr)
	root.SetArgs(args)
	err := root.Execute()
	assertNoLeak(t, r.stdout.String(), r.stderr.String(), err)
	return r.stdout.String(), err
}

func (r *releaseJiraRun) wantRequests(t *testing.T, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := r.fake.requested(); !reflect.DeepEqual(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

func (r *releaseJiraRun) wantJQL(t *testing.T, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := r.fake.searched(); !reflect.DeepEqual(got, want) {
		t.Errorf("decoded jql = %q, want %q", got, want)
	}
}

// plainBoard is the board of the scenario's repository without Jira:
// exactly what the command printed before this change.
const plainBoard = `Tablero de release
Ventana: desde 2026-10-15 (release.window 6w)
Último fetch: desconocido

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-1    ✔    ✔    ·     feature/PROJ-1

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  RAMA
  PROJ-2    ✔    ·    ·     feature/PROJ-2  falta UAT

Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`

// plainBoardWith is plainBoard plus one Jira header line.
func plainBoardWith(line string) string {
	const anchor = "Último fetch: desconocido\n"
	return strings.Replace(plainBoard, anchor, anchor+line+"\n", 1)
}

const plainDetail = `PROJ-1
   INT   MERGEADO  #11  2026-11-23  feature/PROJ-1-INT
   UAT   MERGEADO  #12  2026-11-23  feature/PROJ-1-UAT
   MAIN  NO ESTÁ
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
`

// addReleaseMerge commits one file on a new local branch cut from target
// and merges it into target with the given merge subject, then publishes
// target's remote-tracking ref.
func addReleaseMerge(t *testing.T, dir string, stamp time.Time, target, localBranch, subject string) {
	t.Helper()
	git := func(args ...string) { t.Helper(); releaseGit(t, dir, stamp, args...) }

	git("checkout", "-b", localBranch, target)
	file := strings.ReplaceAll(localBranch, "/", "_") + ".txt"
	if err := os.WriteFile(filepath.Join(dir, file), []byte(subject+"\n"), 0o644); err != nil {
		t.Fatalf("writing %s: %v", file, err)
	}
	git("add", file)
	git("commit", "-m", "work on "+localBranch)
	git("checkout", target)
	git("merge", "--no-ff", "-m", subject, localBranch)
	git("update-ref", "refs/remotes/origin/"+target, target)
	git("checkout", "main")
}

// --- command: S2, S3, S6, S7, S8 ---------------------------------------------

func TestReleaseStatusCmd_NoJiraFlagRegistered(t *testing.T) {
	root := newRootCmd(Deps{})
	statusCmd, _, err := root.Find([]string{"release", "status"})
	if err != nil {
		t.Fatalf("release status not registered: %v", err)
	}
	flag := statusCmd.Flags().Lookup("no-jira")
	if flag == nil {
		t.Fatal("`release status` should define --no-jira")
	}
	if flag.DefValue != "false" {
		t.Errorf("--no-jira default = %q, want false", flag.DefValue)
	}
	if !strings.Contains(statusCmd.Long, "--no-jira") {
		t.Errorf("the help should document --no-jira:\n%s", statusCmd.Long)
	}
}

func TestRunReleaseStatus_Jira_HappyPath(t *testing.T) {
	r := newReleaseJiraRun(t)
	before := repoState(t, r.dir)

	stdout, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("release status: %v", err)
	}

	want := `Tablero de release
Ventana: desde 2026-10-15 (release.window 6w)
Último fetch: desconocido
Jira: ` + r.fake.host() + ` · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  JIRA         RAMA
  PROJ-1    ✔    ✔    ·     En Progreso  feature/PROJ-1  ⚠ Jira no la da por lista

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  JIRA                RAMA
  PROJ-2    ✔    ·    ·     Listo para liberar  feature/PROJ-2  falta UAT  ⚠ Jira la da por lista

Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, stdout, want)
	r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)
	r.wantJQL(t, "key in (PROJ-1, PROJ-2)")

	if after := repoState(t, r.dir); after != before {
		t.Errorf("release status must stay read-only\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// TestReleaseStatusCmd_Jira_ThroughTheCommandTree proves the wiring of
// Deps.Jira and of the flag with the real clock.
func TestReleaseStatusCmd_Jira_ThroughTheCommandTree(t *testing.T) {
	r := newReleaseJiraRun(t)
	// Dated relative to the real clock, in the commit's own repository.
	r.dir = newReleaseRepo(t, recentStamp())
	writeReleaseConfig(t, r.dir, releaseJiraConfig(r.fake.srv.URL))
	r.fake.versions = nil

	stdout, err := r.execute(t, "release", "status")
	if err != nil {
		t.Fatalf("release status: %v", err)
	}
	for _, want := range []string{
		"\nÚltimo fetch: desconocido\nJira: " + r.fake.host() + "\n\n",
		"  PROJ-1    ✔    ✔    ·     En Progreso  feature/PROJ-1  ⚠ Jira no la da por lista\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("board is missing %q:\n%s", want, stdout)
		}
	}
	r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)

	r.fake.mu.Lock()
	r.fake.paths = nil
	r.fake.mu.Unlock()

	stdout, err = r.execute(t, "release", "status", "--no-jira")
	if err != nil {
		t.Fatalf("release status --no-jira: %v", err)
	}
	if strings.Contains(stdout, "Jira") || strings.Contains(stdout, "JIRA") {
		t.Errorf("--no-jira must print the board without Jira:\n%s", stdout)
	}
	r.wantRequests(t)
}

func TestRunReleaseStatus_NoJiraFlag_SendsNothing(t *testing.T) {
	r := newReleaseJiraRun(t)

	stdout, err := r.run(t, releaseStatusArgs{NoJira: true})
	if err != nil {
		t.Fatalf("release status --no-jira: %v", err)
	}
	assertRendered(t, stdout, plainBoard)

	stdout, err = r.run(t, releaseStatusArgs{NoJira: true, Ticket: "PROJ-1"})
	if err != nil {
		t.Fatalf("release status --no-jira PROJ-1: %v", err)
	}
	assertRendered(t, stdout, plainDetail)
	r.wantRequests(t)
}

// countingStore proves whether the credential store was consulted.
type countingStore struct {
	secret.Store
	gets int
}

func (s *countingStore) Get(service, account string) (string, error) {
	s.gets++
	return s.Store.Get(service, account)
}

func TestRunReleaseStatus_NoJiraFlag_NeverReadsTheStore(t *testing.T) {
	r := newReleaseJiraRun(t)
	counting := &countingStore{Store: r.store}
	r.store = counting

	if _, err := r.run(t, releaseStatusArgs{NoJira: true}); err != nil {
		t.Fatalf("release status --no-jira: %v", err)
	}
	if counting.gets != 0 {
		t.Errorf("--no-jira read the credential store %d times", counting.gets)
	}

	if _, err := r.run(t, releaseStatusArgs{}); err != nil {
		t.Fatalf("release status: %v", err)
	}
	if counting.gets != 1 {
		t.Errorf("a Jira board should read the store once, read it %d times", counting.gets)
	}
}

func TestRunReleaseStatus_Jira_NoCredentials(t *testing.T) {
	r := newReleaseJiraRun(t)
	r.store = secret.NewMemory()

	stdout, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("Jira must never make release status fail, got: %v", err)
	}
	assertRendered(t, stdout, plainBoardWith("Jira: no disponible (sin credenciales; ejecutar: deploydeck jira login)"))
	r.wantRequests(t)
}

func TestRunReleaseStatus_Jira_Rejected_NeverSearches(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			r := newReleaseJiraRun(t)
			r.fake.myselfStatus = status

			stdout, err := r.run(t, releaseStatusArgs{})
			if err != nil {
				t.Fatalf("Jira must never make release status fail, got: %v", err)
			}
			assertRendered(t, stdout, plainBoardWith("Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)"))
			r.wantRequests(t, fakeMyself)
		})
	}
}

func TestRunReleaseStatus_Jira_RequestFailures(t *testing.T) {
	t.Run("500 on search", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.searchStatus = http.StatusInternalServerError

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith("Jira: no disponible (jira: unexpected status 500 from /rest/api/3/search/jql)"))
		r.wantRequests(t, fakeMyself, fakeSearch)
	})

	t.Run("500 on myself", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.myselfStatus = http.StatusInternalServerError

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith("Jira: no disponible (jira: unexpected status 500 from /rest/api/3/myself)"))
		r.wantRequests(t, fakeMyself)
	})

	t.Run("404 on versions discards the issues too", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.versionsStatus = http.StatusNotFound

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith("Jira: no disponible (jira: unexpected status 404 from /rest/api/3/project/PROJ/versions)"))
	})

	t.Run("search answered 401 after a good identity", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.searchStatus = http.StatusUnauthorized

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith("Jira: no disponible (credenciales rechazadas; ejecutar: deploydeck jira login)"))
	})

	t.Run("server down", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.srv.Close()

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		const prefix = "Jira: no disponible (jira: requesting /rest/api/3/myself: "
		lines := strings.Split(stdout, "\n")
		if len(lines) < 4 || !strings.HasPrefix(lines[3], prefix) || !strings.HasSuffix(lines[3], ")") {
			t.Fatalf("expected the fourth line to start with %q:\n%s", prefix, stdout)
		}
		assertRendered(t, stdout, plainBoardWith(lines[3]))
	})

	t.Run("detail: a failure prints today's block", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.searchStatus = http.StatusInternalServerError

		stdout, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainDetail)
	})

	t.Run("detail: no credentials prints today's block", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.store = secret.NewMemory()

		stdout, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainDetail)
		r.wantRequests(t)
	})
}

func TestRunReleaseStatus_Jira_CredentialResolutionErrors(t *testing.T) {
	t.Run("only some variables set", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.env[jira.EnvToken] = jiraTestToken

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith("Jira: no disponible (jira: set DEPLOYDECK_JIRA_HOST, DEPLOYDECK_JIRA_EMAIL and DEPLOYDECK_JIRA_TOKEN together, or none)"))
		r.wantRequests(t)
	})

	t.Run("environment credentials are for another host", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.env[jira.EnvHost] = "other.atlassian.net"
		r.env[jira.EnvEmail] = jiraTestEmail
		r.env[jira.EnvToken] = jiraTestToken

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertRendered(t, stdout, plainBoardWith(`Jira: no disponible (jira: DEPLOYDECK_JIRA_HOST is "other.atlassian.net" but jira.server is "`+r.fake.host()+`"; refusing to send the credentials)`))
		r.wantRequests(t)
	})

	t.Run("environment credentials are used when bound to the host", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.store = secret.NewMemory()
		r.env[jira.EnvHost] = r.fake.host()
		r.env[jira.EnvEmail] = jiraTestEmail
		r.env[jira.EnvToken] = jiraTestToken

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		if !strings.Contains(stdout, "\nJira: "+r.fake.host()+" · próxima release: Release 2026-12-16 (") {
			t.Errorf("expected the Jira header line:\n%s", stdout)
		}
		r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)
	})
}

// TestReleaseStatusCmd_Jira_NoInjectedDeps_NeverReachesTheKeychain: a
// command tree built without Deps.Jira has no fallback to the real
// credential store or network; Jira is just unavailable.
func TestReleaseStatusCmd_Jira_NoInjectedDeps_NeverReachesTheKeychain(t *testing.T) {
	dir := newReleaseRepo(t, localDay(2026, time.November, 23))
	writeReleaseConfig(t, dir, releaseJiraConfig("https://jira.invalid"))

	var buf bytes.Buffer
	if err := runReleaseStatus(&buf, dir, releaseStatusArgs{}, localDay(2026, time.November, 26)); err != nil {
		t.Fatalf("release status: %v", err)
	}
	assertRendered(t, buf.String(), plainBoardWith("Jira: no disponible (jira: no dependencies configured)"))

	stdout, err := executeRelease(t, dir, "release", "status", "PROJ-1", "--since", "2026-10-15")
	if err != nil {
		t.Fatalf("release status PROJ-1: %v", err)
	}
	assertRendered(t, stdout, plainDetail)
}

func TestRunReleaseStatus_Jira_NotConfigured_SendsNothing(t *testing.T) {
	t.Run("no project", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		writeReleaseConfig(t, r.dir, strings.Replace(releaseJiraConfig(r.fake.srv.URL), "  project: PROJ\n", "", 1))
		counting := &countingStore{Store: r.store}
		r.store = counting

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		assertRendered(t, stdout, plainBoard)
		r.wantRequests(t)
		if counting.gets != 0 {
			t.Errorf("the credential store was read %d times without jira.project", counting.gets)
		}
	})

	t.Run("no jira section", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		writeReleaseConfig(t, r.dir, releaseConfigBody+"release:\n  window: 6w\n")

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		assertRendered(t, stdout, plainBoard)
		r.wantRequests(t)
	})
}

func TestRunReleaseStatus_Jira_InvalidSection_FailsBeforeAnything(t *testing.T) {
	cases := []struct {
		name, section, want string
	}{
		{"http server", "jira:\n  server: http://jira.example.com\n  project: PROJ\n",
			`release status: config: jira.server "http://jira.example.com" must be an https URL with a host and no path, query or credentials`},
		{"project without server", "jira:\n  project: PROJ\n",
			"release status: config: jira.server is required when jira is configured"},
		{"statuses without server", "jira:\n  readyStatuses: [\"LISTO\"]\n",
			"release status: config: jira.server is required when jira is configured"},
		{"bad project key", "jira:\n  server: https://jira.example.com\n  project: \"PROJ) OR 1=1\"\n",
			`release status: config: jira.project "PROJ) OR 1=1" must look like a Jira project key (for example PROYECTO)`},
		{"empty status entry", "jira:\n  server: https://jira.example.com\n  doneStatuses: [\" \"]\n",
			"release status: config: jira.doneStatuses has an empty entry"},
		{"bad glob", "jira:\n  server: https://jira.example.com\n  releaseVersionPattern: \"[\"\n",
			`release status: config: jira.releaseVersionPattern "[" is not a valid glob`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No git repository at all: the section is rejected before any
			// git work, and with or without --no-jira.
			dir := t.TempDir()
			writeReleaseConfig(t, dir, releaseConfigBody+tc.section)
			counting := &countingStore{Store: secret.NewMemory()}
			provider := func() jiraDeps {
				return jiraDeps{Store: counting, Getenv: func(string) string { return "" }}
			}

			for _, noJira := range []bool{false, true} {
				var buf bytes.Buffer
				err := runReleaseStatus(&buf, dir, releaseStatusArgs{NoJira: noJira, Jira: provider}, time.Now())
				assertReleaseFailure(t, buf.String(), err, tc.want)
			}
			if counting.gets != 0 {
				t.Errorf("an invalid jira section must not reach the credential store (%d reads)", counting.gets)
			}
		})
	}
}

// TestRunReleaseStatus_Jira_OnlyTheProjectsKeysAreSent: tickets of another
// project and rows without ticket never reach the JQL.
func TestRunReleaseStatus_Jira_OnlyTheProjectsKeysAreSent(t *testing.T) {
	r := newReleaseJiraRun(t)
	stamp := localDay(2026, time.November, 23)
	addReleaseMerge(t, r.dir, stamp, "INT", "feature/OTHER-5-INT", "Merge pull request #21 from acme/feature/OTHER-5-INT")
	addReleaseMerge(t, r.dir, stamp, "INT", "feature/loose-INT", "Merge pull request #22 from acme/feature/loose-INT")
	writeReleaseConfig(t, r.dir, strings.Replace(releaseJiraConfig(r.fake.srv.URL),
		"ticketPatterns:\n", "ticketPatterns:\n  - \"OTHER-[0-9]+\"\n", 1))
	// The fake would answer for them if they were asked for.
	r.fake.issues["OTHER-5"] = releaseJiraIssue{Status: "COMPLETADO"}

	stdout, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("release status: %v", err)
	}
	r.wantJQL(t, "key in (PROJ-1, PROJ-2)")

	for _, want := range []string{
		"EN CURSO (2)\n" +
			"  HISTORIA  INT  UAT  MAIN  JIRA                RAMA\n" +
			"  OTHER-5   ✔    ·    ·     —                   feature/OTHER-5  falta UAT\n" +
			"  PROJ-2    ✔    ·    ·     Listo para liberar  feature/PROJ-2  falta UAT  ⚠ Jira la da por lista\n",
		"SIN TICKET (1)\n" +
			"  HISTORIA       INT  UAT  MAIN  JIRA  RAMA\n" +
			"  feature/loose  ✔    ·    ·     —     feature/loose\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("board is missing %q:\n%s", want, stdout)
		}
	}

	t.Run("detail of another project's ticket is today's block", func(t *testing.T) {
		r.fake.mu.Lock()
		r.fake.paths, r.fake.jqls = nil, nil
		r.fake.mu.Unlock()

		withJira, err := r.run(t, releaseStatusArgs{Ticket: "OTHER-5"})
		if err != nil {
			t.Fatalf("release status OTHER-5: %v", err)
		}
		r.wantRequests(t)

		withoutJira, err := r.run(t, releaseStatusArgs{Ticket: "OTHER-5", NoJira: true})
		if err != nil {
			t.Fatalf("release status OTHER-5 --no-jira: %v", err)
		}
		assertRendered(t, withJira, withoutJira)
		assertRendered(t, withJira, "OTHER-5\n"+
			"   INT   MERGEADO  #21  2026-11-23  feature/OTHER-5-INT\n"+
			"   UAT   —\n"+
			"   MAIN  NO ESTÁ\n"+
			"EN CURSO — falta UAT\n")
	})
}

// newHostileRepo builds a repository whose only story reached UAT through a
// merge commit naming the branch `feature/PROJ-1) OR project = SECRET (--UAT`.
// A git ref cannot be called that, but the board reads branch names from
// merge subjects, which anyone who can push a merge commit controls.
func newHostileRepo(t *testing.T, stamp time.Time) string {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: builds a real git repository")
	}
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	dir := t.TempDir()
	git := func(args ...string) { t.Helper(); releaseGit(t, dir, stamp, args...) }
	git("init", "-b", "main")
	git("config", "user.name", "Release Board")
	git("config", "user.email", "release-board@example.com")
	git("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "root.txt"), []byte("root\n"), 0o644); err != nil {
		t.Fatalf("writing root.txt: %v", err)
	}
	git("add", "root.txt")
	git("commit", "-m", "root")
	git("branch", "INT", "main")
	git("branch", "UAT", "main")
	git("update-ref", "refs/remotes/origin/main", "main")
	git("update-ref", "refs/remotes/origin/INT", "INT")

	addReleaseMerge(t, dir, stamp, "UAT", "hostile", "Merge branch 'feature/PROJ-1) OR project = SECRET (--UAT' into UAT")
	return dir
}

func TestRunReleaseStatus_Jira_HostileBranchNameCannotAlterTheJQL(t *testing.T) {
	t.Run("the ticket pattern extracts the key", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.dir = newHostileRepo(t, localDay(2026, time.November, 23))
		writeReleaseConfig(t, r.dir, releaseJiraConfig(r.fake.srv.URL))

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		if !strings.Contains(stdout, "CANDIDATAS (1)\n") || !strings.Contains(stdout, "\n  PROJ-1    ·    ✔    ·     En Progreso  feature/PROJ-1) OR project = SECRET (-") {
			t.Fatalf("expected the hostile branch as the one candidate row:\n%s", stdout)
		}
		r.wantJQL(t, "key in (PROJ-1)")
		r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)
	})

	t.Run("a loose ticket pattern keeps the junk out of the request", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.dir = newHostileRepo(t, localDay(2026, time.November, 23))
		// The whole hostile text becomes the row's ticket.
		writeReleaseConfig(t, r.dir, strings.Replace(releaseJiraConfig(r.fake.srv.URL),
			`"PROJ-?[0-9]+"`, `"PROJ-[0-9]+\\).*SECRET"`, 1))

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		if !strings.Contains(stdout, "\n  PROJ-1) OR PROJECT = SECRET  ·    ✔    ·     —     ") {
			t.Fatalf("expected the hostile ticket as a row without Jira data:\n%s", stdout)
		}
		// No key qualifies: no search at all.
		r.wantJQL(t)
		r.wantRequests(t, fakeMyself, fakeVersions)
	})
}

func TestRunReleaseStatus_Jira_AllSendsTheMainRows(t *testing.T) {
	r := newReleaseJiraRun(t)
	stamp := localDay(2026, time.November, 23)
	// PROJ-4 goes straight to production.
	addReleaseMerge(t, r.dir, stamp, "main", "feature/PROJ-4", "Merge pull request #30 from acme/feature/PROJ-4")
	r.fake.issues["PROJ-4"] = releaseJiraIssue{Status: "En Progreso"}

	stdout, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("release status: %v", err)
	}
	if !strings.Contains(stdout, "\nEN MAIN (1) — usar --all para listarlas\n") {
		t.Fatalf("expected the collapsed EN MAIN line:\n%s", stdout)
	}
	// A collapsed row is not printed, so it is not asked for.
	r.wantJQL(t, "key in (PROJ-1, PROJ-2)")

	stdout, err = r.run(t, releaseStatusArgs{All: true})
	if err != nil {
		t.Fatalf("release status --all: %v", err)
	}
	want := "EN MAIN (1)\n" +
		"  HISTORIA  INT  UAT  MAIN  JIRA         RAMA\n" +
		"  PROJ-4    ·    ·    ✔     En Progreso  feature/PROJ-4  ⚠ Jira sin cerrar\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("board is missing %q:\n%s", want, stdout)
	}
	r.wantJQL(t, "key in (PROJ-1, PROJ-2)", "key in (PROJ-1, PROJ-2, PROJ-4)")
}

func TestRunReleaseStatus_Jira_Detail(t *testing.T) {
	r := newReleaseJiraRun(t)

	stdout, err := r.run(t, releaseStatusArgs{Ticket: "proj1"})
	if err != nil {
		t.Fatalf("release status proj1: %v", err)
	}
	want := `PROJ-1 — Alta de expedientes
   INT   MERGEADO  #11  2026-11-23  feature/PROJ-1-INT
   UAT   MERGEADO  #12  2026-11-23  feature/PROJ-1-UAT
   MAIN  NO ESTÁ
   JIRA  En Progreso · Release 2026-12-16
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
⚠ Jira no la da por lista
`
	assertRendered(t, stdout, want)
	// Only that key, and no versions request.
	r.wantJQL(t, "key in (PROJ-1)")
	r.wantRequests(t, fakeMyself, fakeSearch)

	t.Run("a ticket Jira does not return prints today's block", func(t *testing.T) {
		delete(r.fake.issues, "PROJ-1")
		stdout, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
		if err != nil {
			t.Fatalf("release status PROJ-1: %v", err)
		}
		assertRendered(t, stdout, plainDetail)
	})

	t.Run("an unknown ticket fails before any Jira work", func(t *testing.T) {
		r.fake.mu.Lock()
		r.fake.paths = nil
		r.fake.mu.Unlock()

		stdout, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-999"})
		assertReleaseFailure(t, stdout, err, "release status: no data for PROJ-999 in the window")
		r.wantRequests(t)
	})
}

// TestRunReleaseStatus_Jira_NextRelease checks the version filter, the
// configured pattern and the day count against the command's own clock.
func TestRunReleaseStatus_Jira_NextRelease(t *testing.T) {
	headerLine := func(t *testing.T, r *releaseJiraRun) string {
		t.Helper()
		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		return strings.TrimPrefix(strings.Split(stdout, "\n")[3], "Jira: "+r.fake.host())
	}

	r := newReleaseJiraRun(t)
	r.fake.versions = []jira.Version{
		{Name: "Sprint 40", ReleaseDate: "2026-11-27"},
		{Name: "Release 2026-11-20"},                           // past
		{Name: "Release Enero", ReleaseDate: "2027-01-20"},     // later
		{Name: "Release 2026-11-26"},                           // today
		{Name: "Release archivada 2026-11-26", Archived: true}, // archived
	}
	wantText(t, "header", headerLine(t, r), " · próxima release: Release 2026-11-26 (2026-11-26, es hoy)")

	r.now = localDay(2026, time.November, 27)
	wantText(t, "header a day later", headerLine(t, r), " · próxima release: Release Enero (2027-01-20, faltan 54 días)")

	r.fake.versions = []jira.Version{{Name: "Release pendiente"}}
	wantText(t, "header without date", headerLine(t, r), " · próxima release: Release pendiente")

	r.fake.versions = nil
	wantText(t, "header without versions", headerLine(t, r), "")

	writeReleaseConfig(t, r.dir, releaseJiraConfig(r.fake.srv.URL)+"  releaseVersionPattern: \"Sprint *\"\n")
	r.fake.versions = []jira.Version{{Name: "Release 2026-12-16"}, {Name: "Sprint 41", ReleaseDate: "2026-11-28"}}
	wantText(t, "header with a custom pattern", headerLine(t, r), " · próxima release: Sprint 41 (2026-11-28, faltan 1 día)")
}

// --- command: S9 -------------------------------------------------------------

// TestRunReleaseStatus_Jira_HostileServer: remote text cannot forge lines
// or terminal sequences, and a server that echoes the credentials back into
// every field does not get them printed.
func TestRunReleaseStatus_Jira_HostileServer(t *testing.T) {
	r := newReleaseJiraRun(t)
	r.fake.echoAuth = true
	r.fake.issues["PROJ-1"] = releaseJiraIssue{Summary: hostileText, Status: hostileText, FixVersions: []string{"v1\r\n\x1b[1mEN MAIN"}}
	r.fake.versions = []jira.Version{{Name: "Release 2026-12-16\nCANDIDATAS (7)"}}

	board, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("release status: %v", err)
	}
	detail, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
	if err != nil {
		t.Fatalf("release status PROJ-1: %v", err)
	}

	for name, out := range map[string]string{"board": board, "detail": detail} {
		assertNoControlBytes(t, out)
		if !strings.Contains(out, "[redacted]") {
			t.Errorf("%s: the echoed credentials should be redacted:\n%s", name, out)
		}
		if strings.Contains(out, jiraTestToken) {
			t.Errorf("%s leaks the token:\n%s", name, out)
		}
	}
	// Same number of lines as the clean board and detail: nothing was forged.
	if got, want := strings.Count(board, "\n"), strings.Count(plainBoard, "\n")+1; got != want {
		t.Errorf("board has %d lines, want %d:\n%s", got, want, board)
	}
	if got, want := strings.Count(detail, "\n"), strings.Count(plainDetail, "\n")+2; got != want {
		t.Errorf("detail has %d lines, want %d:\n%s", got, want, detail)
	}
	if !strings.HasPrefix(detail, "PROJ-1 — line1CANDIDATAS (99)[2J ") {
		t.Errorf("detail should start with the cleaned summary:\n%s", detail)
	}
}

// TestRunReleaseStatus_Jira_NothingButStdout: what is read from Jira goes to
// stdout only; nothing reaches stderr and no file is created.
func TestRunReleaseStatus_Jira_NothingButStdout(t *testing.T) {
	r := newReleaseJiraRun(t)
	if _, err := r.execute(t, "release", "status", "--since", "2026-10-15"); err != nil {
		t.Fatalf("release status: %v", err)
	}
	if r.stderr.Len() != 0 {
		t.Errorf("release status wrote to stderr:\n%s", r.stderr.String())
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		t.Fatalf("reading %s: %v", r.dir, err)
	}
	for _, entry := range entries {
		if entry.Name() == ".deploydeck" {
			t.Errorf("release status created %s", entry.Name())
		}
	}
}

// --- T4: hardening after the independent verification (S9, S9b) --------------

// hiddenText carries one of each character S9 removes besides the control
// characters: a bidirectional override and an isolate, a zero-width space,
// a BOM, a soft hyphen, and the line and paragraph separators. Cleaned, it
// is "ABCDEFGH".
const hiddenText = "A\u202eB\u2066C\u200bD\ufeffE\u00adF\u2028G\u2029H"

// forgedWarningStatus imitates the two-space separator that precedes a
// warning; cleaned, it is forgedWarningCell.
const (
	forgedWarningStatus = "X  ⚠ Jira la da por cerrada"
	forgedWarningCell   = "X ⚠ Jira la da por cerrada"
)

// longStatus has 60 characters, two of them outside ASCII; in the board it
// is cut to longStatusCell (39 characters and the ellipsis).
const (
	longStatus     = "LISTO PARA LIBERAR TRAS LA VALIDACIÓN DEL COMITÉ DE CAMBIOS."
	longStatusCell = "LISTO PARA LIBERAR TRAS LA VALIDACIÓN D…"
)

// assertCleanJiraText fails when text carries anything S9 removes: a
// control character (newlines are allowed only when lines is true, for a
// whole output), a format character, or a line or paragraph separator.
func assertCleanJiraText(t *testing.T, name, text string, lines bool) {
	t.Helper()
	for _, r := range text {
		if r == '\n' && lines {
			continue
		}
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			t.Errorf("%s carries %U: %q", name, r, text)
			return
		}
	}
}

func TestReleaseJiraNumber_Boundaries(t *testing.T) {
	accepted := map[string]int{"PROJ-1": 1, "PROJ-007": 7}
	for ticket, want := range accepted {
		if got, ok := releaseJiraNumber("PROJ", ticket); !ok || got != want {
			t.Errorf("releaseJiraNumber(PROJ, %q) = %d, %v; want %d, true", ticket, got, ok, want)
		}
	}
	rejected := []string{
		"PROJ-0", "PROJ-99999999999999999999", "PROJ--1", "PROJ-+1", "PROJ-１２", "PROJ-٣",
		"proj-1", "PROJ-1 ", "PROJ-1\n", "PROJ-", "PROJ-1) OR x", "XPROJ-1", "PROJ-1-2",
		"PROJ-5&maxResults=9", "",
	}
	for _, ticket := range rejected {
		if got, ok := releaseJiraNumber("PROJ", ticket); ok || got != 0 {
			t.Errorf("releaseJiraNumber(PROJ, %q) = %d, %v; want 0, false", ticket, got, ok)
		}
	}
}

// TestRenderReleaseBoard_JiraDoneWinsOnInProgress: a status that is in both
// lists on an EN CURSO row is the second row of the S7 table, not the third.
func TestRenderReleaseBoard_JiraDoneWinsOnInProgress(t *testing.T) {
	view := sampleView(release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories:      []release.Story{inProgress("P-1", "feature/P-1", []string{"UAT"}, "INT")},
	})
	view.Jira = fetchedJira(map[string]releaseJiraIssue{"P-1": withStatus("HECHO")})
	view.Jira.ReadyStatuses = []string{"HECHO"}
	view.Jira.DoneStatuses = []string{"hecho"}

	want := sampleBoardHeader + `Jira: acme.atlassian.net

EN CURSO (1)
  HISTORIA  INT  UAT  MAIN  JIRA   RAMA
  P-1       ✔    ·    ·     HECHO  feature/P-1  falta UAT  ⚠ Jira la da por cerrada

Resumen: 0 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main
`
	assertRendered(t, renderBoard(view), want)
}

func TestRenderRelease_JiraFormatCharactersRemoved(t *testing.T) {
	story := candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "UAT")
	board := release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), Stories: []release.Story{story}}
	jiraView := fetchedJira(map[string]releaseJiraIssue{
		"PROJ-7": {Summary: hiddenText, Status: hiddenText, FixVersions: []string{"v\u202e1", "\u200b\ufeff", "v\u20282"}},
	})
	jiraView.HasNext = true
	jiraView.NextName = "Release\u202e 2026\u2029\u200b"

	view := sampleView(board)
	view.Jira = jiraView
	wantBoard := sampleBoardHeader + `Jira: acme.atlassian.net · próxima release: Release 2026

CANDIDATAS (1)
  HISTORIA  INT  UAT  MAIN  JIRA      RAMA
  PROJ-7    ·    ✔    ·     ABCDEFGH  feature/PROJ-7  ⚠ Jira no la da por lista

Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 0 en main
`
	got := renderBoard(view)
	assertRendered(t, got, wantBoard)
	assertCleanJiraText(t, "board", got, true)

	// A fix version that is only format characters disappears.
	wantDetail := `PROJ-7 — ABCDEFGH
   INT   —
   UAT   MERGEADO  -  2026-11-23
   MAIN  NO ESTÁ
   JIRA  ABCDEFGH · v1, v2
CANDIDATA A RELEASE — NO ESTÁ EN MAIN
⚠ Jira no la da por lista
`
	got = renderJiraDetail(t, board, "PROJ-7", jiraView)
	assertRendered(t, got, wantDetail)
	assertCleanJiraText(t, "detail", got, true)
}

// TestRenderRelease_JiraWhitespaceCollapsed: a status cannot imitate the
// two-space gap that separates a row's cells and warnings, whatever
// whitespace it is written with.
func TestRenderRelease_JiraWhitespaceCollapsed(t *testing.T) {
	story := candidate("PROJ-7", "feature/PROJ-7", release.BaseCheck{Status: release.BaseMatches, Total: 1}, "UAT")
	board := release.Board{Environments: []string{"INT", "UAT"}, Window: sampleWindow(), Stories: []release.Story{story}}

	wantBoard := sampleBoardHeader + "Jira: acme.atlassian.net · próxima release: Release 2026\n\n" +
		"CANDIDATAS (1)\n" +
		"  HISTORIA  INT  UAT  MAIN  JIRA" + strings.Repeat(" ", utf8.RuneCountInString(forgedWarningCell)-4) + "  RAMA\n" +
		"  PROJ-7    ·    ✔    ·     " + forgedWarningCell + "  feature/PROJ-7  ⚠ Jira no la da por lista\n\n" +
		"Resumen: 1 candidatas · 0 en curso · 0 en release · 0 sin ticket · 0 en main\n"
	wantDetail := "PROJ-7 — Alta de expedientes\n" +
		"   INT   —\n" +
		"   UAT   MERGEADO  -  2026-11-23\n" +
		"   MAIN  NO ESTÁ\n" +
		"   JIRA  " + forgedWarningCell + " · Release 2026, v 2\n" +
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n" +
		"⚠ Jira no la da por lista\n"

	for name, gap := range map[string]string{
		"two spaces":               "  ",
		"no-break spaces":          "\u00a0\u00a0",
		"ideographic and em space": "\u3000\u2003",
		"a zero-width between two": " \u200b ",
		"a tab between two":        " \t ",
	} {
		t.Run(name, func(t *testing.T) {
			status := strings.Replace(forgedWarningStatus, "  ", gap, 1)
			jiraView := fetchedJira(map[string]releaseJiraIssue{
				"PROJ-7": {
					Summary:     gap + "Alta" + gap + "de" + gap + "expedientes" + gap,
					Status:      gap + status + gap,
					FixVersions: []string{"Release" + gap + "2026", "v" + gap + "2"},
				},
			})
			jiraView.HasNext = true
			jiraView.NextName = "Release" + gap + "2026"

			view := sampleView(board)
			view.Jira = jiraView
			assertRendered(t, renderBoard(view), wantBoard)
			assertRendered(t, renderJiraDetail(t, board, "PROJ-7", jiraView), wantDetail)
		})
	}
}

// TestRenderRelease_JiraLongStatus: the board cuts a status longer than 40
// characters to 39 and an ellipsis and sizes the column from the cut value;
// the warning rules still see the whole status; the detail prints it whole.
func TestRenderRelease_JiraLongStatus(t *testing.T) {
	if utf8.RuneCountInString(longStatus) != 60 || utf8.RuneCountInString(longStatusCell) != 40 {
		t.Fatalf("the fixtures are wrong: %d and %d characters", utf8.RuneCountInString(longStatus), utf8.RuneCountInString(longStatusCell))
	}
	forty := strings.Repeat("Ñ", 40)
	fortyOne := strings.Repeat("Ñ", 41)
	// Same first 39 characters as longStatus, another ending: not ready.
	lookalike := strings.TrimSuffix(longStatus, "CAMBIOS.") + "CAMBIOS?"

	matches := release.BaseCheck{Status: release.BaseMatches, Total: 1}
	board := release.Board{
		Environments: []string{"INT", "UAT"},
		Window:       sampleWindow(),
		Stories: []release.Story{
			candidate("C-1", "feature/C-1", matches, "INT", "UAT"),
			candidate("C-2", "feature/C-2", matches, "INT", "UAT"),
			candidate("C-3", "feature/C-3", matches, "INT", "UAT"),
			candidate("C-4", "feature/C-4", matches, "INT", "UAT"),
			inProgress("P-1", "feature/P-1", []string{"UAT"}, "INT"),
		},
	}
	jiraView := fetchedJira(map[string]releaseJiraIssue{
		"C-1": withStatus(forty),
		"C-2": withStatus(fortyOne),
		"C-3": withStatus(longStatus),
		"C-4": withStatus(lookalike),
		"P-1": withStatus(longStatus),
	})
	jiraView.ReadyStatuses = []string{longStatus}

	view := sampleView(board)
	view.Jira = jiraView
	header := "  HISTORIA  INT  UAT  MAIN  JIRA" + strings.Repeat(" ", 36) + "  RAMA\n"
	want := sampleBoardHeader + "Jira: acme.atlassian.net\n\n" +
		"CANDIDATAS (4)\n" + header +
		"  C-1       ✔    ✔    ·     " + forty + "  feature/C-1  ⚠ Jira no la da por lista\n" +
		"  C-2       ✔    ✔    ·     " + strings.Repeat("Ñ", 39) + "…  feature/C-2  ⚠ Jira no la da por lista\n" +
		"  C-3       ✔    ✔    ·     " + longStatusCell + "  feature/C-3\n" +
		"  C-4       ✔    ✔    ·     " + longStatusCell + "  feature/C-4  ⚠ Jira no la da por lista\n\n" +
		"EN CURSO (1)\n" + header +
		"  P-1       ✔    ·    ·     " + longStatusCell + "  feature/P-1  falta UAT  ⚠ Jira la da por lista\n\n" +
		"Resumen: 4 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main\n"
	assertRendered(t, renderBoard(view), want)

	wantDetail := "C-3\n" +
		"   INT   MERGEADO  -  2026-11-23\n" +
		"   UAT   MERGEADO  -  2026-11-23\n" +
		"   MAIN  NO ESTÁ\n" +
		"   JIRA  " + longStatus + "\n" +
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n"
	assertRendered(t, renderJiraDetail(t, board, "C-3", jiraView), wantDetail)

	wantDetail = "C-4\n" +
		"   INT   MERGEADO  -  2026-11-23\n" +
		"   UAT   MERGEADO  -  2026-11-23\n" +
		"   MAIN  NO ESTÁ\n" +
		"   JIRA  " + lookalike + "\n" +
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n" +
		"⚠ Jira no la da por lista\n"
	assertRendered(t, renderJiraDetail(t, board, "C-4", jiraView), wantDetail)
}

// fetchAlone calls the fetch layer directly, with credentials from the
// environment and an empty store: no repository and no renderer take part.
func fetchAlone(t *testing.T, fake *releaseJiraFake, token string, withVersions bool) releaseJiraView {
	t.Helper()
	env := map[string]string{jira.EnvHost: fake.host(), jira.EnvEmail: jiraTestEmail, jira.EnvToken: token}
	provider := func() jiraDeps {
		return jiraDeps{
			Store:      secret.NewMemory(),
			Getenv:     func(key string) string { return env[key] },
			HTTPClient: fake.srv.Client(),
		}
	}
	cfg := config.JiraConfig{Server: fake.srv.URL, Project: "PROJ"}
	stories := []release.Story{{Key: "PROJ-1", Ticket: "PROJ-1", State: release.StateCandidate}}
	return fetchReleaseJira(context.Background(), cfg, provider, stories, withVersions, localDay(2026, time.November, 26))
}

// fetchedTexts are the strings of a view that came from Jira.
func fetchedTexts(t *testing.T, view releaseJiraView) map[string]string {
	t.Helper()
	if view.Unavailable != "" || !view.Fetched {
		t.Fatalf("Jira should have been fetched: %+v", view)
	}
	issue, ok := view.Issues["PROJ-1"]
	if !ok || len(issue.FixVersions) != 1 || !view.HasNext {
		t.Fatalf("the view should hold PROJ-1 with one fix version and a next release: %+v", view)
	}
	return map[string]string{
		"summary":     issue.Summary,
		"status":      issue.Status,
		"fix version": issue.FixVersions[0],
		"next name":   view.NextName,
	}
}

// TestFetchReleaseJira_CleansAndRedactsOnItsOwn pins the fetch layer by
// itself: what it stores in the view is already clean and redacted, without
// counting on the renderer's own cleaning.
func TestFetchReleaseJira_CleansAndRedactsOnItsOwn(t *testing.T) {
	fake := newReleaseJiraFake(t)
	fake.echoAuth = true
	fake.issues["PROJ-1"] = releaseJiraIssue{Summary: hostileText, Status: hostileText, FixVersions: []string{"v1\r\n\x1b[1mEN MAIN"}}
	fake.versions = []jira.Version{{Name: "Release 2026-12-16\nCANDIDATAS (7)\x1b[2J"}}

	view := fetchAlone(t, fake, jiraTestToken, true)
	basic := base64.StdEncoding.EncodeToString([]byte(jiraTestEmail + ":" + jiraTestToken))
	for name, text := range fetchedTexts(t, view) {
		assertCleanJiraText(t, name, text, false)
		if strings.Contains(text, jiraTestToken) || strings.Contains(text, basic) {
			t.Errorf("%s holds the credentials: %q", name, text)
		}
		if !strings.Contains(text, "[redacted]") {
			t.Errorf("%s should hold [redacted] where the credentials were echoed: %q", name, text)
		}
	}
	wantText(t, "summary", view.Issues["PROJ-1"].Summary, "line1CANDIDATAS (99)[2J Basic [redacted] [redacted]")
}

// TestFetchReleaseJira_FullCleaning: format characters, separators and
// runs of whitespace are already gone from what the fetch layer stores; the
// status is stored whole (the cap belongs to the board).
func TestFetchReleaseJira_FullCleaning(t *testing.T) {
	fake := newReleaseJiraFake(t)
	fake.issues["PROJ-1"] = releaseJiraIssue{
		Summary:     " " + hiddenText + " \u00a0\t x ",
		Status:      "\u200b" + longStatus + "  \u202e",
		FixVersions: []string{"Release\u3000\u3000 2026\u2028"},
	}
	fake.versions = []jira.Version{{Name: "Release  \u2066" + forgedWarningStatus + "\u2029"}}

	view := fetchAlone(t, fake, jiraTestToken, true)
	got := fetchedTexts(t, view)
	for name, want := range map[string]string{
		"summary":     "ABCDEFGH x",
		"status":      longStatus,
		"fix version": "Release 2026",
		"next name":   "Release " + forgedWarningCell,
	} {
		wantText(t, name, got[name], want)
	}
}

// TestFetchReleaseJira_TokenWithSpacesIsNotLeakedCollapsed: collapsing
// whitespace must not turn an echoed secret into a near copy the redactor
// no longer recognises.
func TestFetchReleaseJira_TokenWithSpacesIsNotLeakedCollapsed(t *testing.T) {
	const spaced = "fixture  token  with  spaces-0123456789"
	fake := newReleaseJiraFake(t)
	fake.echoAuth = true
	fake.issues["PROJ-1"] = releaseJiraIssue{Summary: "s", Status: "t", FixVersions: []string{"v"}}
	fake.versions = []jira.Version{{Name: "Release 2026-12-16"}}

	view := fetchAlone(t, fake, spaced, true)
	for name, text := range fetchedTexts(t, view) {
		if strings.Contains(text, "spaces-0123456789") || strings.Contains(text, "fixture") {
			t.Errorf("%s holds the token with its whitespace collapsed: %q", name, text)
		}
		if !strings.Contains(text, "[redacted]") {
			t.Errorf("%s should hold [redacted]: %q", name, text)
		}
	}
}

// TestFetchReleaseJira_SplitTokenIsRedacted: a server cannot get the token
// printed by echoing it with a removable character in the middle, which
// the cleaning would then take out.
func TestFetchReleaseJira_SplitTokenIsRedacted(t *testing.T) {
	for name, split := range map[string]string{
		"escape":           "\x1b",
		"newline":          "\n",
		"zero-width space": "\u200b",
		"bidi override":    "\u202e",
		"line separator":   "\u2028",
	} {
		t.Run(name, func(t *testing.T) {
			fake := newReleaseJiraFake(t)
			fake.echoAuth, fake.splitLeak = true, split
			fake.issues["PROJ-1"] = releaseJiraIssue{Summary: "s", Status: "t", FixVersions: []string{"v"}}
			fake.versions = []jira.Version{{Name: "Release 2026-12-16"}}

			view := fetchAlone(t, fake, jiraTestToken, true)
			for field, text := range fetchedTexts(t, view) {
				if strings.Contains(text, jiraTestToken) {
					t.Errorf("%s holds the token once its %s is removed: %q", field, name, text)
				}
				if got := strings.Count(text, "[redacted]"); got != 2 {
					t.Errorf("%s should hold [redacted] twice (header and token), has %d: %q", field, got, text)
				}
			}
		})
	}
}

// TestRunReleaseStatus_Jira_HiddenCharactersAndLongStatus runs S9 through
// the whole command: fake Jira, fetch layer and both renderers.
func TestRunReleaseStatus_Jira_HiddenCharactersAndLongStatus(t *testing.T) {
	r := newReleaseJiraRun(t)
	writeReleaseConfig(t, r.dir, strings.Replace(releaseJiraConfig(r.fake.srv.URL),
		`readyStatuses: ["LISTO PARA LIBERAR"]`, `readyStatuses: ["`+longStatus+`"]`, 1))
	r.fake.issues["PROJ-1"] = releaseJiraIssue{
		Summary:     hiddenText + "  resumen",
		Status:      "\ufeff" + forgedWarningStatus,
		FixVersions: []string{"Release\u202e\u00a0\u00a02026-12-16"},
	}
	r.fake.issues["PROJ-2"] = releaseJiraIssue{Summary: "Baja", Status: longStatus + "\u2029"}
	r.fake.versions = []jira.Version{{Name: "Release  \u20662026-12-16\u2028"}}

	board, err := r.run(t, releaseStatusArgs{})
	if err != nil {
		t.Fatalf("release status: %v", err)
	}
	want := "Tablero de release\n" +
		"Ventana: desde 2026-10-15 (release.window 6w)\n" +
		"Último fetch: desconocido\n" +
		"Jira: " + r.fake.host() + " · próxima release: Release 2026-12-16 (2026-12-16, faltan 20 días)\n\n" +
		"CANDIDATAS (1)\n" +
		"  HISTORIA  INT  UAT  MAIN  JIRA" + strings.Repeat(" ", utf8.RuneCountInString(forgedWarningCell)-4) + "  RAMA\n" +
		"  PROJ-1    ✔    ✔    ·     " + forgedWarningCell + "  feature/PROJ-1  ⚠ Jira no la da por lista\n\n" +
		"EN CURSO (1)\n" +
		"  HISTORIA  INT  UAT  MAIN  JIRA" + strings.Repeat(" ", 36) + "  RAMA\n" +
		"  PROJ-2    ✔    ·    ·     " + longStatusCell + "  feature/PROJ-2  falta UAT  ⚠ Jira la da por lista\n\n" +
		"Resumen: 1 candidatas · 1 en curso · 0 en release · 0 sin ticket · 0 en main\n"
	assertRendered(t, board, want)
	assertCleanJiraText(t, "board", board, true)

	detail, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
	if err != nil {
		t.Fatalf("release status PROJ-1: %v", err)
	}
	assertRendered(t, detail, "PROJ-1 — ABCDEFGH resumen\n"+
		"   INT   MERGEADO  #11  2026-11-23  feature/PROJ-1-INT\n"+
		"   UAT   MERGEADO  #12  2026-11-23  feature/PROJ-1-UAT\n"+
		"   MAIN  NO ESTÁ\n"+
		"   JIRA  "+forgedWarningCell+" · Release 2026-12-16\n"+
		"CANDIDATA A RELEASE — NO ESTÁ EN MAIN\n"+
		"⚠ Jira no la da por lista\n")
	assertCleanJiraText(t, "detail", detail, true)

	detail, err = r.run(t, releaseStatusArgs{Ticket: "PROJ-2"})
	if err != nil {
		t.Fatalf("release status PROJ-2: %v", err)
	}
	assertRendered(t, detail, "PROJ-2 — Baja\n"+
		"   INT   MERGEADO  -  2026-11-23  feature/PROJ-2-INT\n"+
		"   UAT   —\n"+
		"   MAIN  NO ESTÁ\n"+
		"   JIRA  "+longStatus+"\n"+
		"EN CURSO — falta UAT\n"+
		"⚠ Jira la da por lista\n")
}

// shortenReleaseJiraDeadline replaces the S9b time limit for one test.
func shortenReleaseJiraDeadline(t *testing.T, limit time.Duration) {
	t.Helper()
	previous := releaseJiraDeadline
	releaseJiraDeadline = limit
	t.Cleanup(func() { releaseJiraDeadline = previous })
}

// assertDeadlineBoard checks the board of a run whose Jira step ran out of
// time: the board without Jira plus ONE unavailable line naming the
// expired deadline.
func assertDeadlineBoard(t *testing.T, stdout string) {
	t.Helper()
	lines := strings.Split(stdout, "\n")
	if len(lines) < 4 || !strings.HasPrefix(lines[3], "Jira: no disponible (") || !strings.HasSuffix(lines[3], ")") {
		t.Fatalf("expected the fourth line to be the unavailable line:\n%s", stdout)
	}
	if !strings.Contains(lines[3], "context deadline exceeded") {
		t.Errorf("the reason should name the expired deadline: %q", lines[3])
	}
	assertRendered(t, stdout, plainBoardWith(lines[3]))
	if got := strings.Count(stdout, "Jira"); got != 1 {
		t.Errorf("the board mentions Jira %d times, want only its one line:\n%s", got, stdout)
	}
}

func TestReleaseJiraDeadline_IsThirtySeconds(t *testing.T) {
	if releaseJiraDeadline != 30*time.Second {
		t.Errorf("releaseJiraDeadline = %s, want 30s", releaseJiraDeadline)
	}
}

// TestRunReleaseStatus_Jira_Deadline: everything one run asks Jira shares
// one time limit (S9b). Past it Jira is unavailable and the board is
// printed without it; the command still succeeds.
func TestRunReleaseStatus_Jira_Deadline(t *testing.T) {
	for _, stalled := range []string{fakeMyself, fakeSearch, fakeVersions} {
		t.Run("stalled "+stalled, func(t *testing.T) {
			r := newReleaseJiraRun(t)
			r.fake.stall = stalled
			shortenReleaseJiraDeadline(t, 150*time.Millisecond)

			start := time.Now()
			stdout, err := r.run(t, releaseStatusArgs{})
			if err != nil {
				t.Fatalf("Jira must never make release status fail, got: %v", err)
			}
			if elapsed := time.Since(start); elapsed >= fakeStallCap {
				t.Errorf("the run waited %s for the stalled server; the deadline should have cut it", elapsed)
			}
			assertDeadlineBoard(t, stdout)
		})
	}

	// Each request is well inside the limit; the three together are not.
	t.Run("the limit is shared by the requests", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.delay = 250 * time.Millisecond
		shortenReleaseJiraDeadline(t, 500*time.Millisecond)

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		assertDeadlineBoard(t, stdout)
	})

	t.Run("detail prints today's block", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.stall = fakeSearch
		shortenReleaseJiraDeadline(t, 150*time.Millisecond)

		start := time.Now()
		stdout, err := r.run(t, releaseStatusArgs{Ticket: "PROJ-1"})
		if err != nil {
			t.Fatalf("Jira must never make release status fail, got: %v", err)
		}
		if elapsed := time.Since(start); elapsed >= fakeStallCap {
			t.Errorf("the run waited %s for the stalled server; the deadline should have cut it", elapsed)
		}
		assertRendered(t, stdout, plainDetail)
	})

	t.Run("a generous limit changes nothing", func(t *testing.T) {
		r := newReleaseJiraRun(t)
		r.fake.delay = 20 * time.Millisecond
		shortenReleaseJiraDeadline(t, 30*time.Second)

		stdout, err := r.run(t, releaseStatusArgs{})
		if err != nil {
			t.Fatalf("release status: %v", err)
		}
		if !strings.Contains(stdout, "\nJira: "+r.fake.host()+" · próxima release: Release 2026-12-16 (") {
			t.Errorf("expected the Jira header line:\n%s", stdout)
		}
		r.wantRequests(t, fakeMyself, fakeSearch, fakeVersions)
	})
}
