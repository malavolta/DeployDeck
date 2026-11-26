package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/malavolta/DeployDeck/internal/release"
)

// Text of the release board (HU-021). The board is Spanish; only the
// command's errors are English.
const (
	releaseDateLayout  = "2006-01-02"
	releaseFetchLayout = "2006-01-02 15:04"

	releaseMerged    = "✔"
	releaseNotMerged = "·"

	releaseStoryColumn      = "HISTORIA"
	releaseBranchColumn     = "RAMA"
	releaseReleaseColumn    = "RELEASE"
	releaseProductionColumn = "MAIN"
	releaseJiraColumn       = "JIRA"

	// releaseNoData fills a cell that has nothing to show.
	releaseNoData = "—"

	releaseColumnGap    = "  "
	releaseBoardIndent  = "  "
	releaseDetailIndent = "   "
)

// releaseBoardView is everything renderReleaseBoard prints: the classified
// board plus the facts only the command knows.
type releaseBoardView struct {
	Board release.Board
	// WindowSource names where an explicit window came from ("--since" or
	// "release.window") and WindowValue is the value as the user wrote it.
	// Both are empty for the automatic window, whose origin is read from
	// Board.Window.
	WindowSource string
	WindowValue  string
	// LastFetch is printed in local time when FetchKnown; otherwise the
	// board says the fetch time is unknown.
	LastFetch  time.Time
	FetchKnown bool
	// All lists the EN MAIN section instead of collapsing it to one line.
	All bool
	// Jira is what Jira says (jira-status, HU-023). The zero value means
	// Jira did not take part, and the board is the one of HU-021.
	Jira releaseJiraView
}

// The fixed reasons of the "Jira: no disponible (…)" line (S6).
const (
	releaseJiraNoCredentials = "sin credenciales; ejecutar: deploydeck jira login"
	releaseJiraRejected      = "credenciales rechazadas; ejecutar: deploydeck jira login"
)

// The disagreement warnings between the board and Jira (S7).
const (
	releaseJiraNotReady   = "⚠ Jira no la da por lista"
	releaseJiraDone       = "⚠ Jira la da por cerrada"
	releaseJiraReadyEarly = "⚠ Jira la da por lista"
	releaseJiraNotDone    = "⚠ Jira sin cerrar"
)

// releaseJiraStatusMax is the longest status the board's JIRA column
// prints whole (S9); a longer one is cut to one character less plus "…".
const releaseJiraStatusMax = 40

// releaseJiraText cleans a string that came from Jira (summary, status, fix
// version or version name) so that it cannot forge board lines or terminal
// sequences (S9): control characters (Cc), format characters (Cf: bidi
// overrides and isolates, zero-width characters, soft hyphen, BOM) and the
// line and paragraph separators are removed, then every run of whitespace
// becomes one space and the ends are trimmed, so the text cannot imitate
// the two-space gap between a row's cells and warnings. Cleaning a clean
// string changes nothing.
func releaseJiraText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, printable(s))
	return strings.Join(strings.Fields(s), " ")
}

// releaseJiraBoardStatus is a cleaned status as the board's JIRA column
// shows it: whole up to releaseJiraStatusMax characters, otherwise cut.
func releaseJiraBoardStatus(status string) string {
	if utf8.RuneCountInString(status) <= releaseJiraStatusMax {
		return status
	}
	return string([]rune(status)[:releaseJiraStatusMax-1]) + "…"
}

// releaseJiraIssue is what the renderers show of a Jira issue.
type releaseJiraIssue struct {
	Summary     string
	Status      string
	FixVersions []string
}

// releaseJiraView is the Jira side of the board and of the detail, as plain
// values: the renderers never see a client. Everything in it that came from
// Jira is remote text: the command cleans it when it fills the view, and
// the renderers clean it again before printing (releaseJiraText, S9).
type releaseJiraView struct {
	// Unavailable is why Jira was configured but could not be used. When
	// set, the board gains the "no disponible" line and nothing else.
	Unavailable string
	// Fetched says the Jira data was read: the board gains the header line
	// and the JIRA column, the detail its Jira lines.
	Fetched bool
	// Host is the host of jira.server.
	Host string
	// HasNext, NextName and NextDate are the next release; a zero NextDate
	// is a release without a date. Today is the day the count starts from.
	HasNext  bool
	NextName string
	NextDate time.Time
	Today    time.Time
	// Issues holds the issues Jira returned, by Story.Ticket.
	Issues map[string]releaseJiraIssue
	// ReadyStatuses and DoneStatuses are jira.readyStatuses and
	// jira.doneStatuses.
	ReadyStatuses []string
	DoneStatuses  []string
}

// active reports whether the Jira data is shown.
func (j releaseJiraView) active() bool {
	return j.Fetched && j.Unavailable == ""
}

// headerLine is the S6 line, or "" when Jira did not take part.
func (j releaseJiraView) headerLine() string {
	switch {
	case j.Unavailable != "":
		return "Jira: no disponible (" + printable(j.Unavailable) + ")"
	case !j.Fetched:
		return ""
	}

	line := "Jira: " + j.Host
	if !j.HasNext {
		return line
	}
	line += " · próxima release: " + releaseJiraText(j.NextName)
	if j.NextDate.IsZero() {
		return line
	}

	date := j.NextDate.Format(releaseDateLayout)
	switch days := calendarDaysBetween(j.Today, j.NextDate); {
	case days == 0:
		return line + " (" + date + ", es hoy)"
	case days == 1:
		return line + " (" + date + ", faltan 1 día)"
	case days > 1:
		return fmt.Sprintf("%s (%s, faltan %d días)", line, date, days)
	default:
		// A past date is never the next release; say the date and no count.
		return line + " (" + date + ")"
	}
}

// calendarDaysBetween counts the calendar days from the date of from to the
// date of to. Counting on UTC midnights keeps a daylight-saving change in
// between from adding or dropping a day.
func calendarDaysBetween(from, to time.Time) int {
	fromYear, fromMonth, fromDay := from.Date()
	toYear, toMonth, toDay := to.Date()
	start := time.Date(fromYear, fromMonth, fromDay, 0, 0, 0, 0, time.UTC)
	end := time.Date(toYear, toMonth, toDay, 0, 0, 0, 0, time.UTC)
	return int(end.Sub(start).Hours() / 24)
}

// issue returns the Jira data of a row. Rows without ticket never have any.
func (j releaseJiraView) issue(story release.Story) (releaseJiraIssue, bool) {
	if !j.active() || story.Ticket == "" {
		return releaseJiraIssue{}, false
	}
	issue, ok := j.Issues[story.Ticket]
	return issue, ok
}

// status is the Jira status of a row, cleaned and whole, or "" when there
// is none to show. The warning rules and the detail use it as it is; the
// board's JIRA cell is releaseJiraBoardStatus of it.
func (j releaseJiraView) status(story release.Story) string {
	issue, ok := j.issue(story)
	if !ok {
		return ""
	}
	return releaseJiraText(issue.Status)
}

// warning is the disagreement between the row's state and its Jira status
// (S7), or "". A rule needs the lists it mentions to be configured, and
// "Jira la da por cerrada" wins over the other warnings.
func (j releaseJiraView) warning(story release.Story) string {
	status := j.status(story)
	if status == "" {
		return ""
	}
	hasReady, hasDone := len(j.ReadyStatuses) > 0, len(j.DoneStatuses) > 0
	ready, done := releaseStatusIn(status, j.ReadyStatuses), releaseStatusIn(status, j.DoneStatuses)

	switch story.State {
	case release.StateCandidate, release.StateInRelease:
		switch {
		case hasDone && done:
			return releaseJiraDone
		case hasReady && !ready:
			return releaseJiraNotReady
		}
	case release.StateInProgress:
		switch {
		case hasDone && done:
			return releaseJiraDone
		case hasReady && ready:
			return releaseJiraReadyEarly
		}
	case release.StateInProduction:
		if hasDone && !done {
			return releaseJiraNotDone
		}
	}
	return ""
}

// releaseStatusIn compares status names case-insensitively after trimming.
// The configured names are cleaned like the status they are compared with
// (releaseJiraText), so one written with two spaces still matches.
func releaseStatusIn(status string, names []string) bool {
	status = releaseJiraText(status)
	for _, name := range names {
		if strings.EqualFold(status, releaseJiraText(name)) {
			return true
		}
	}
	return false
}

// releaseColumn is one ✔/· column of the board.
type releaseColumn struct {
	name   string
	merged func(release.Story) bool
}

// renderReleaseBoard writes the board (S8) to w. It is pure: it reads
// nothing but view.
func renderReleaseBoard(w io.Writer, view releaseBoardView) {
	board := view.Board

	fmt.Fprintln(w, "Tablero de release")
	fmt.Fprintf(w, "Ventana: desde %s (%s)\n", board.Window.Start.Local().Format(releaseDateLayout), releaseWindowOrigin(view))
	if view.FetchKnown {
		fmt.Fprintf(w, "Último fetch: %s\n", view.LastFetch.Local().Format(releaseFetchLayout))
	} else {
		fmt.Fprintln(w, "Último fetch: desconocido")
	}
	if board.ReleaseBranch != "" {
		fmt.Fprintf(w, "Rama de release: %s\n", board.ReleaseBranch)
	}
	if line := view.Jira.headerLine(); line != "" {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w)

	if len(board.Stories) == 0 {
		fmt.Fprintln(w, "No hay historias en la ventana.")
		return
	}

	columns := releaseColumns(board)
	candidates := board.ByState(release.StateCandidate)
	inProgress := board.ByState(release.StateInProgress)
	inRelease := board.ByState(release.StateInRelease)
	noTicket := board.ByState(release.StateNoTicket)
	inProduction := board.ByState(release.StateInProduction)

	renderReleaseSection(w, "CANDIDATAS", candidates, columns, view.Jira)
	renderReleaseSection(w, "EN CURSO", inProgress, columns, view.Jira)
	renderReleaseSection(w, "EN RELEASE", inRelease, columns, view.Jira)
	renderReleaseSection(w, "SIN TICKET", noTicket, columns, view.Jira)
	if view.All {
		renderReleaseSection(w, "EN MAIN", inProduction, columns, view.Jira)
	} else if len(inProduction) > 0 {
		fmt.Fprintf(w, "EN MAIN (%d) — usar --all para listarlas\n\n", len(inProduction))
	}

	fmt.Fprintf(w, "Resumen: %d candidatas · %d en curso · %d en release · %d sin ticket · %d en main\n",
		len(candidates), len(inProgress), len(inRelease), len(noTicket), len(inProduction))
}

// releaseWindowOrigin is the parenthesis of the window line.
func releaseWindowOrigin(view releaseBoardView) string {
	switch {
	case view.WindowSource != "":
		return view.WindowSource + " " + view.WindowValue
	case view.Board.Window.PreviousRelease != "":
		return "release anterior: " + view.Board.Window.PreviousRelease
	default:
		return "sin release anterior: 60 días"
	}
}

// releaseColumns are the environments, then RELEASE only when a release
// branch was given, then MAIN.
func releaseColumns(board release.Board) []releaseColumn {
	var columns []releaseColumn
	for _, environment := range board.Environments {
		columns = append(columns, releaseColumn{
			name:   environment,
			merged: func(story release.Story) bool { return len(story.Merges[environment]) > 0 },
		})
	}
	if board.ReleaseBranch != "" {
		columns = append(columns, releaseColumn{
			name:   releaseReleaseColumn,
			merged: func(story release.Story) bool { return story.InRelease },
		})
	}
	return append(columns, releaseColumn{
		name:   releaseProductionColumn,
		merged: func(story release.Story) bool { return story.InProduction },
	})
}

// renderReleaseSection writes one section followed by a blank line, or
// nothing when it has no rows. The HISTORIA column is as wide as the
// section's longest key (or the header word), every ✔/· column as wide as
// its name, and RAMA is last and unpadded. With Jira data a JIRA column sits
// between MAIN and RAMA, as wide as the section's longest status as printed
// (S7; a long one is cut, S9), and the row's Jira warning, which is decided
// on the whole status, follows its annotation.
func renderReleaseSection(w io.Writer, title string, stories []release.Story, columns []releaseColumn, jira releaseJiraView) {
	if len(stories) == 0 {
		return
	}
	withJira := jira.active()

	keyWidth := utf8.RuneCountInString(releaseStoryColumn)
	jiraWidth := utf8.RuneCountInString(releaseJiraColumn)
	statuses := make([]string, len(stories))
	for i, story := range stories {
		keyWidth = max(keyWidth, utf8.RuneCountInString(story.Key))
		if statuses[i] = releaseJiraBoardStatus(jira.status(story)); statuses[i] == "" {
			statuses[i] = releaseNoData
		}
		jiraWidth = max(jiraWidth, utf8.RuneCountInString(statuses[i]))
	}

	fmt.Fprintf(w, "%s (%d)\n", title, len(stories))

	header := []string{padRight(releaseStoryColumn, keyWidth)}
	for _, column := range columns {
		header = append(header, column.name)
	}
	if withJira {
		header = append(header, padRight(releaseJiraColumn, jiraWidth))
	}
	header = append(header, releaseBranchColumn)
	writeReleaseLine(w, releaseBoardIndent, header)

	for i, story := range stories {
		cells := []string{padRight(story.Key, keyWidth)}
		for _, column := range columns {
			mark := releaseNotMerged
			if column.merged(story) {
				mark = releaseMerged
			}
			cells = append(cells, padRight(mark, utf8.RuneCountInString(column.name)))
		}
		if withJira {
			cells = append(cells, padRight(statuses[i], jiraWidth))
		}
		cells = append(cells, story.Branch)
		if annotation := releaseAnnotation(story); annotation != "" {
			cells = append(cells, annotation)
		}
		if warning := jira.warning(story); warning != "" {
			cells = append(cells, warning)
		}
		writeReleaseLine(w, releaseBoardIndent, cells)
	}
	fmt.Fprintln(w)
}

// releaseAnnotation is the note that follows RAMA: the base warning of a
// candidate, or what an in-progress story is missing. Empty when there is
// nothing to say.
func releaseAnnotation(story release.Story) string {
	switch story.State {
	case release.StateCandidate:
		switch story.Base.Status {
		case release.BaseDiffers:
			return fmt.Sprintf("⚠ base ≠ UAT (%d de %d commits sin equivalente)", story.Base.Unmatched, story.Base.Total)
		case release.BaseMissing:
			return "⚠ sin rama base"
		case release.BaseUnknown:
			return "⚠ base no comparable"
		}
	case release.StateInProgress:
		if len(story.Missing) > 0 {
			return "falta " + strings.Join(story.Missing, " o ")
		}
	}
	return ""
}

// renderReleaseDetail writes the block of one ticket (S9) to w: one line
// per environment in column order (one per merge when there are several,
// newest first as the board carries them), RELEASE when a release branch
// was given, MAIN, and the state line. A ticket with no row is an error and
// writes nothing.
func renderReleaseDetail(w io.Writer, board release.Board, ticket string) error {
	return renderReleaseDetailWith(w, board, ticket, releaseJiraView{})
}

// renderReleaseDetailWith is renderReleaseDetail plus what Jira says about
// the ticket (jira-status S8): the summary on the first line, a JIRA line
// after MAIN and the Jira warning as the last line. Without Jira data for
// the ticket the block is exactly renderReleaseDetail's.
func renderReleaseDetailWith(w io.Writer, board release.Board, ticket string, jira releaseJiraView) error {
	story, ok := releaseStoryByTicket(board, ticket)
	if !ok {
		return fmt.Errorf("no data for %s in the window", ticket)
	}
	issue, withJira := jira.issue(story)

	withRelease := board.ReleaseBranch != ""

	labelWidth := utf8.RuneCountInString(releaseProductionColumn)
	if withJira {
		labelWidth = max(labelWidth, utf8.RuneCountInString(releaseJiraColumn))
	}
	if withRelease {
		labelWidth = max(labelWidth, utf8.RuneCountInString(releaseReleaseColumn))
	}
	prWidth := 0
	for _, environment := range board.Environments {
		labelWidth = max(labelWidth, utf8.RuneCountInString(environment))
		for _, merge := range story.Merges[environment] {
			prWidth = max(prWidth, len(releasePR(merge)))
		}
	}

	title := story.Key
	if summary := releaseJiraText(issue.Summary); summary != "" {
		title += " — " + summary
	}
	fmt.Fprintln(w, title)
	for _, environment := range board.Environments {
		label := padRight(environment, labelWidth)
		merges := story.Merges[environment]
		if len(merges) == 0 {
			writeReleaseLine(w, releaseDetailIndent, []string{label, "—"})
			continue
		}
		for _, merge := range merges {
			writeReleaseLine(w, releaseDetailIndent, []string{
				label,
				"MERGEADO",
				padRight(releasePR(merge), prWidth),
				merge.Date.Local().Format(releaseDateLayout),
				merge.Branch,
			})
		}
	}
	if withRelease {
		value := "—"
		if story.InRelease {
			value = "MERGEADO"
		}
		writeReleaseLine(w, releaseDetailIndent, []string{padRight(releaseReleaseColumn, labelWidth), value})
	}
	production := "NO ESTÁ"
	if story.InProduction {
		production = "MERGEADO"
	}
	writeReleaseLine(w, releaseDetailIndent, []string{padRight(releaseProductionColumn, labelWidth), production})
	if withJira {
		writeReleaseLine(w, releaseDetailIndent, []string{padRight(releaseJiraColumn, labelWidth), releaseJiraDetailValue(jira.status(story), issue.FixVersions)})
	}

	fmt.Fprintln(w, releaseStateLine(story, board.ReleaseBranch))
	if story.State == release.StateCandidate {
		if annotation := releaseAnnotation(story); annotation != "" {
			fmt.Fprintln(w, annotation)
		}
	}
	if warning := jira.warning(story); warning != "" {
		fmt.Fprintln(w, warning)
	}
	return nil
}

// releaseJiraDetailValue is the value of the detail's JIRA line: the status
// (— when there is none), then " · " and the fix versions joined by ", "
// when there are any. Version names are cleaned (releaseJiraText); one
// that is empty afterwards is left out.
func releaseJiraDetailValue(status string, fixVersions []string) string {
	if status == "" {
		status = releaseNoData
	}
	var versions []string
	for _, version := range fixVersions {
		if version = releaseJiraText(version); version != "" {
			versions = append(versions, version)
		}
	}
	if len(versions) == 0 {
		return status
	}
	return status + " · " + strings.Join(versions, ", ")
}

// releaseStoryByTicket finds the row of a ticket. No-ticket rows never
// answer: their key is a branch name, not a ticket.
func releaseStoryByTicket(board release.Board, ticket string) (release.Story, bool) {
	if ticket == "" {
		return release.Story{}, false
	}
	for _, story := range board.Stories {
		if story.Ticket == ticket {
			return story, true
		}
	}
	return release.Story{}, false
}

// releaseStateLine is the last line of the detail block.
func releaseStateLine(story release.Story, releaseBranch string) string {
	switch story.State {
	case release.StateCandidate:
		return "CANDIDATA A RELEASE — NO ESTÁ EN MAIN"
	case release.StateInProgress:
		if annotation := releaseAnnotation(story); annotation != "" {
			return "EN CURSO — " + annotation
		}
		return "EN CURSO"
	case release.StateInRelease:
		return "EN RELEASE — " + releaseBranch
	case release.StateInProduction:
		return "EN MAIN"
	default:
		return "SIN TICKET"
	}
}

// releasePR is the PR column of a detail line.
func releasePR(merge release.Merge) string {
	if merge.PR == 0 {
		return "-"
	}
	return "#" + strconv.Itoa(merge.PR)
}

// writeReleaseLine joins cells with the column gap and never leaves
// trailing spaces.
func writeReleaseLine(w io.Writer, indent string, cells []string) {
	fmt.Fprintln(w, strings.TrimRight(indent+strings.Join(cells, releaseColumnGap), " "))
}

// padRight pads s with spaces up to width columns, counting runes so that
// ✔ and · take one column.
func padRight(s string, width int) string {
	if missing := width - utf8.RuneCountInString(s); missing > 0 {
		return s + strings.Repeat(" ", missing)
	}
	return s
}
