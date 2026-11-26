package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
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

	renderReleaseSection(w, "CANDIDATAS", candidates, columns)
	renderReleaseSection(w, "EN CURSO", inProgress, columns)
	renderReleaseSection(w, "EN RELEASE", inRelease, columns)
	renderReleaseSection(w, "SIN TICKET", noTicket, columns)
	if view.All {
		renderReleaseSection(w, "EN MAIN", inProduction, columns)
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
// its name, and RAMA is last and unpadded.
func renderReleaseSection(w io.Writer, title string, stories []release.Story, columns []releaseColumn) {
	if len(stories) == 0 {
		return
	}

	keyWidth := utf8.RuneCountInString(releaseStoryColumn)
	for _, story := range stories {
		keyWidth = max(keyWidth, utf8.RuneCountInString(story.Key))
	}

	fmt.Fprintf(w, "%s (%d)\n", title, len(stories))

	header := []string{padRight(releaseStoryColumn, keyWidth)}
	for _, column := range columns {
		header = append(header, column.name)
	}
	header = append(header, releaseBranchColumn)
	writeReleaseLine(w, releaseBoardIndent, header)

	for _, story := range stories {
		cells := []string{padRight(story.Key, keyWidth)}
		for _, column := range columns {
			mark := releaseNotMerged
			if column.merged(story) {
				mark = releaseMerged
			}
			cells = append(cells, padRight(mark, utf8.RuneCountInString(column.name)))
		}
		cells = append(cells, story.Branch)
		if annotation := releaseAnnotation(story); annotation != "" {
			cells = append(cells, annotation)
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
	story, ok := releaseStoryByTicket(board, ticket)
	if !ok {
		return fmt.Errorf("no data for %s in the window", ticket)
	}

	withRelease := board.ReleaseBranch != ""

	labelWidth := utf8.RuneCountInString(releaseProductionColumn)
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

	fmt.Fprintln(w, story.Key)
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

	fmt.Fprintln(w, releaseStateLine(story, board.ReleaseBranch))
	if story.State == release.StateCandidate {
		if annotation := releaseAnnotation(story); annotation != "" {
			fmt.Fprintln(w, annotation)
		}
	}
	return nil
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
