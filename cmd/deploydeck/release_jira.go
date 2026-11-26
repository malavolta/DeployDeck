package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/release"
)

// The Jira side of `release status` (jira-status, HU-023): it reads what
// Jira says about the board's stories and hands it to the renderers as
// plain values. It only reads, and it cannot fail the command: every
// problem becomes the reason of the board's "Jira: no disponible (…)" line.

// releaseJiraDeadline is the time limit of everything one `release status`
// run asks Jira (S9b). A variable so that a test can shorten it.
var releaseJiraDeadline = 30 * time.Second

// fetchReleaseJira asks Jira about stories with cfg's server and project,
// in the order of S3: identity first (Jira answers a search made with
// rejected credentials with 200 and no issues), then the issues, then the
// project's versions when withVersions. Any failure at any step returns a
// view that is only its reason; nothing fetched before it is kept. All of
// it runs under releaseJiraDeadline, and running out of time is one more
// failure. Every string of the view that came from Jira is already clean
// (releaseJiraText) and free of the credentials.
//
// provider is Deps.Jira. Nil means the command tree was built without Jira
// collaborators: the answer is then a fixed reason, never the real
// credential store.
func fetchReleaseJira(ctx context.Context, cfg config.JiraConfig, provider func() jiraDeps, stories []release.Story, withVersions bool, now time.Time) releaseJiraView {
	if provider == nil {
		return releaseJiraView{Unavailable: errNoJiraDeps.Error()}
	}
	deps := provider()

	creds, err := jira.Resolve(cfg.Host(), deps.Getenv, deps.Store)
	if err != nil {
		// No credentials were returned, so the environment's are the only
		// ones this process can know and keep out of the reason.
		redact := newJiraRedactor(deps.Getenv(jira.EnvEmail), deps.Getenv(jira.EnvToken))
		return releaseJiraView{Unavailable: redact.text(printable(err.Error()))}
	}
	if creds.Source == jira.SourceNone {
		return releaseJiraView{Unavailable: releaseJiraNoCredentials}
	}

	// From here on the token is in hand: every error and every piece of
	// remote text is cleaned and redacted before it can be shown.
	redact := newJiraRedactor(creds.Email, creds.Token)
	// clean is for what Jira says (S9). The secret is replaced as it came,
	// before collapsing whitespace could turn it into a near copy, and
	// again once the characters that could split it to hide it are gone.
	clean := func(s string) string { return redact.text(releaseJiraText(redact.text(s))) }
	unavailable := func(err error) releaseJiraView {
		if errors.Is(err, jira.ErrUnauthorized) {
			return releaseJiraView{Unavailable: releaseJiraRejected}
		}
		// An error is this program's text, not Jira's: it only loses its
		// control characters, which go first so they cannot split a secret.
		return releaseJiraView{Unavailable: redact.text(printable(err.Error()))}
	}

	// One time limit for the identity check, every search request and the
	// versions (S9b), on top of the client's own limit per request. Past
	// it the request under way fails and the rest fail without being sent.
	ctx, cancel := context.WithTimeout(ctx, releaseJiraDeadline)
	defer cancel()

	client, err := jira.NewClient(cfg.Server, creds, deps.HTTPClient)
	if err != nil {
		return unavailable(err)
	}
	if _, err := client.Myself(ctx); err != nil {
		return unavailable(err)
	}

	// The keys asked for are rebuilt by the client from the validated
	// project key and these integers: nothing of a branch name travels.
	var numbers []int
	asked := make(map[string]int, len(stories)) // Story.Ticket -> issue number
	for _, story := range stories {
		if number, ok := releaseJiraNumber(cfg.Project, story.Ticket); ok {
			numbers = append(numbers, number)
			asked[story.Ticket] = number
		}
	}
	found, err := client.Issues(ctx, cfg.Project, numbers)
	if err != nil {
		return unavailable(err)
	}

	view := releaseJiraView{
		Fetched:       true,
		Host:          cfg.Host(),
		Today:         now,
		Issues:        make(map[string]releaseJiraIssue, len(found)),
		ReadyStatuses: cfg.ReadyStatuses,
		DoneStatuses:  cfg.DoneStatuses,
	}
	for ticket, number := range asked {
		issue, ok := found[cfg.Project+"-"+strconv.Itoa(number)]
		if !ok {
			continue
		}
		shown := releaseJiraIssue{Summary: clean(issue.Summary), Status: clean(issue.Status)}
		for _, version := range issue.FixVersions {
			shown.FixVersions = append(shown.FixVersions, clean(version))
		}
		view.Issues[ticket] = shown
	}

	if !withVersions {
		return view
	}
	versions, err := client.Versions(ctx, cfg.Project)
	if err != nil {
		return unavailable(err)
	}
	if next, ok := jira.PickNextRelease(versions, cfg.EffectiveReleaseVersionPattern(), now); ok {
		view.HasNext, view.NextName, view.NextDate = true, clean(next.Name), next.Date
	}
	return view
}

// releaseJiraNumber returns the issue number of ticket when ticket is
// exactly "<project>-<digits>" with a positive number that fits an int
// (S3). A ticket of another project, a row without ticket, or anything
// else a loose ticketPatterns entry let through is not a key of project.
func releaseJiraNumber(project, ticket string) (int, bool) {
	digits, ok := strings.CutPrefix(ticket, project+"-")
	if !ok || digits == "" || project == "" {
		return 0, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	number, err := strconv.Atoi(digits)
	if err != nil || number <= 0 {
		return 0, false
	}
	return number, true
}
