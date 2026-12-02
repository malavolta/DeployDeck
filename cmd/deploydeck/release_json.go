package main

import (
	"io"
	"time"

	"github.com/malavolta/DeployDeck/internal/release"
)

// `release status --json`: what the board and the detail print, as data. The
// JSON names are a contract; the texts that come from the board (notes,
// Jira warnings, reasons) are the board's own.

// releaseBoardJSON is the document of the board.
type releaseBoardJSON struct {
	Window releaseWindowJSON `json:"window"`
	// LastFetch is absent when the repository's fetch time is unknown.
	LastFetch     *time.Time `json:"lastFetch,omitempty"`
	ReleaseBranch string     `json:"releaseBranch,omitempty"`
	// Environments are the environment branches, in column order.
	Environments []string `json:"environments"`
	// Jira is absent when Jira takes no part (not configured, or --no-jira).
	Jira *releaseJiraJSON `json:"jira,omitempty"`
	// Stories are the rows the board prints, section by section: the EN MAIN
	// ones only with --all. Summary counts every story.
	Stories []releaseStoryJSON `json:"stories"`
	Summary releaseSummaryJSON `json:"summary"`
}

// releaseDetailJSON is the document of one ticket's detail.
type releaseDetailJSON struct {
	ReleaseBranch string           `json:"releaseBranch,omitempty"`
	Environments  []string         `json:"environments"`
	Story         releaseStoryJSON `json:"story"`
}

// releaseWindowJSON is the window of the board. Source says where its start
// came from: --since or release.window (Value is what the user wrote),
// previous-release (Value is that release branch), or default (60 days).
type releaseWindowJSON struct {
	Start  time.Time `json:"start"`
	Source string    `json:"source"`
	Value  string    `json:"value,omitempty"`
}

// releaseJiraJSON is the board's Jira line. Unavailable is why a configured
// Jira could not be used.
type releaseJiraJSON struct {
	Available   bool             `json:"available"`
	Unavailable string           `json:"unavailable,omitempty"`
	Host        string           `json:"host,omitempty"`
	NextRelease *releaseNextJSON `json:"nextRelease,omitempty"`
}

// releaseNextJSON is the next release. Date (YYYY-MM-DD) and DaysLeft are
// absent for a release without a date; DaysLeft also for a date in the past.
type releaseNextJSON struct {
	Name     string `json:"name"`
	Date     string `json:"date,omitempty"`
	DaysLeft *int   `json:"daysLeft,omitempty"`
}

// releaseStoryJSON is one row. State is candidate, in_progress, in_release,
// no_ticket or in_production.
type releaseStoryJSON struct {
	Key    string `json:"key"`
	Ticket string `json:"ticket,omitempty"`
	State  string `json:"state"`
	Branch string `json:"branch,omitempty"`
	// Merged says, per environment, whether the story was merged into it
	// inside the window (the board's ✔/·).
	Merged map[string]bool `json:"merged"`
	// InRelease is present only when a release branch was given.
	InRelease    *bool `json:"inRelease,omitempty"`
	InProduction bool  `json:"inProduction"`
	// Missing are the environments an in-progress story lacks to be a
	// candidate (any of them).
	Missing []string `json:"missing,omitempty"`
	// Base is the comparison of a candidate with its base branch.
	Base *releaseBaseJSON `json:"base,omitempty"`
	// Note is the board's annotation of the row, as printed.
	Note string                `json:"note,omitempty"`
	Jira *releaseStoryJiraJSON `json:"jira,omitempty"`
	// Merges is filled by the detail only: every merge inside the window.
	Merges []releaseMergeJSON `json:"merges,omitempty"`
}

// releaseBaseJSON: Status is matches, differs, missing or unknown; Unmatched
// of Total commits have no equivalent in the base.
type releaseBaseJSON struct {
	Status    string `json:"status"`
	Unmatched int    `json:"unmatched"`
	Total     int    `json:"total"`
}

// releaseStoryJiraJSON is what Jira says about a row. Summary and
// FixVersions are filled by the detail only.
type releaseStoryJiraJSON struct {
	Status      string   `json:"status,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	FixVersions []string `json:"fixVersions,omitempty"`
	// Warning is the disagreement between the row's state and Jira.
	Warning string `json:"warning,omitempty"`
}

type releaseMergeJSON struct {
	Environment string    `json:"environment"`
	Branch      string    `json:"branch"`
	PR          int       `json:"pr,omitempty"`
	Date        time.Time `json:"date"`
	SHA         string    `json:"sha"`
}

type releaseSummaryJSON struct {
	Candidates   int `json:"candidates"`
	InProgress   int `json:"inProgress"`
	InRelease    int `json:"inRelease"`
	NoTicket     int `json:"noTicket"`
	InProduction int `json:"inProduction"`
}

var releaseStateNames = map[release.State]string{
	release.StateCandidate:    "candidate",
	release.StateInProgress:   "in_progress",
	release.StateInRelease:    "in_release",
	release.StateNoTicket:     "no_ticket",
	release.StateInProduction: "in_production",
}

var releaseBaseNames = map[release.BaseStatus]string{
	release.BaseMatches: "matches",
	release.BaseDiffers: "differs",
	release.BaseMissing: "missing",
	release.BaseUnknown: "unknown",
}

// writeReleaseBoardJSON writes what renderReleaseBoard prints of view.
func writeReleaseBoardJSON(w io.Writer, view releaseBoardView) error {
	board := view.Board
	doc := releaseBoardJSON{
		Window:        releaseWindowDoc(view),
		ReleaseBranch: board.ReleaseBranch,
		Environments:  releaseEnvironments(board),
		Jira:          releaseJiraDoc(view.Jira),
		Stories:       []releaseStoryJSON{},
	}
	if view.FetchKnown {
		doc.LastFetch = &view.LastFetch
	}

	// The board's sections, in its order; EN MAIN is listed only with --all.
	sections := []release.State{release.StateCandidate, release.StateInProgress, release.StateInRelease, release.StateNoTicket}
	if view.All {
		sections = append(sections, release.StateInProduction)
	}
	for _, state := range sections {
		for _, story := range board.ByState(state) {
			doc.Stories = append(doc.Stories, releaseStoryDoc(board, story, view.Jira, false))
		}
	}
	doc.Summary = releaseSummaryJSON{
		Candidates:   len(board.ByState(release.StateCandidate)),
		InProgress:   len(board.ByState(release.StateInProgress)),
		InRelease:    len(board.ByState(release.StateInRelease)),
		NoTicket:     len(board.ByState(release.StateNoTicket)),
		InProduction: len(board.ByState(release.StateInProduction)),
	}
	return writeJSONDoc(w, doc)
}

// writeReleaseDetailJSON writes what renderReleaseDetailWith prints of
// story, the board's row of the requested ticket.
func writeReleaseDetailJSON(w io.Writer, board release.Board, story release.Story, jira releaseJiraView) error {
	return writeJSONDoc(w, releaseDetailJSON{
		ReleaseBranch: board.ReleaseBranch,
		Environments:  releaseEnvironments(board),
		Story:         releaseStoryDoc(board, story, jira, true),
	})
}

func releaseEnvironments(board release.Board) []string {
	return append([]string{}, board.Environments...)
}

func releaseWindowDoc(view releaseBoardView) releaseWindowJSON {
	window := releaseWindowJSON{Start: view.Board.Window.Start}
	switch {
	case view.WindowSource != "":
		window.Source, window.Value = view.WindowSource, view.WindowValue
	case view.Board.Window.PreviousRelease != "":
		window.Source, window.Value = "previous-release", view.Board.Window.PreviousRelease
	default:
		window.Source = "default"
	}
	return window
}

func releaseJiraDoc(jira releaseJiraView) *releaseJiraJSON {
	switch {
	case jira.Unavailable != "":
		return &releaseJiraJSON{Unavailable: printable(jira.Unavailable)}
	case !jira.Fetched:
		return nil
	}
	doc := &releaseJiraJSON{Available: true, Host: jira.Host}
	if !jira.HasNext {
		return doc
	}
	doc.NextRelease = &releaseNextJSON{Name: releaseJiraText(jira.NextName)}
	if !jira.NextDate.IsZero() {
		doc.NextRelease.Date = jira.NextDate.Format(releaseDateLayout)
		if days := calendarDaysBetween(jira.Today, jira.NextDate); days >= 0 {
			doc.NextRelease.DaysLeft = &days
		}
	}
	return doc
}

// releaseStoryDoc is one row; detail adds what only the detail block shows.
func releaseStoryDoc(board release.Board, story release.Story, jira releaseJiraView, detail bool) releaseStoryJSON {
	doc := releaseStoryJSON{
		Key:          story.Key,
		Ticket:       story.Ticket,
		State:        releaseStateNames[story.State],
		Branch:       story.Branch,
		Merged:       make(map[string]bool, len(board.Environments)),
		InProduction: story.InProduction,
		Note:         releaseAnnotation(story),
	}
	for _, environment := range board.Environments {
		doc.Merged[environment] = len(story.Merges[environment]) > 0
		if !detail {
			continue
		}
		for _, merge := range story.Merges[environment] {
			doc.Merges = append(doc.Merges, releaseMergeJSON{
				Environment: environment, Branch: merge.Branch, PR: merge.PR, Date: merge.Date, SHA: merge.SHA,
			})
		}
	}
	if board.ReleaseBranch != "" {
		inRelease := story.InRelease
		doc.InRelease = &inRelease
	}
	if story.State == release.StateInProgress {
		doc.Missing = story.Missing
	}
	if name, checked := releaseBaseNames[story.Base.Status]; checked {
		doc.Base = &releaseBaseJSON{Status: name, Unmatched: story.Base.Unmatched, Total: story.Base.Total}
	}

	if issue, ok := jira.issue(story); ok {
		storyJira := releaseStoryJiraJSON{Status: jira.status(story), Warning: jira.warning(story)}
		if detail {
			storyJira.Summary = releaseJiraText(issue.Summary)
			for _, version := range issue.FixVersions {
				if version = releaseJiraText(version); version != "" {
					storyJira.FixVersions = append(storyJira.FixVersions, version)
				}
			}
		}
		doc.Jira = &storyJira
	}
	return doc
}
