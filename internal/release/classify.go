package release

import (
	"sort"
	"strings"
)

// row accumulates one story while the facts are grouped.
type row struct {
	key    string
	ticket string
	merges map[string][]Merge
}

// Classify groups the facts into stories and gives each one its state. It
// is pure: no git, and no clock other than what facts and opts carry.
//
// A row exists for every ticket (or no-ticket base name) with an
// environment merge, or a production merge dated inside the window, plus
// every ticket found in the release branch. Facts.EnvMerges are taken as
// already inside the window.
func Classify(facts Facts, opts Options) Board {
	names := newNamer(opts.TicketPatterns, opts.Environments)

	// identify returns the grouping id of a source branch, its ticket and
	// its base name. Tickets and base names live in separate id spaces.
	identify := func(branch string) (id, ticket, base string) {
		base = names.base(branch)
		if ticket = names.ticket(branch); ticket != "" {
			return "t:" + ticket, ticket, base
		}
		return "b:" + base, "", base
	}

	rows := make(map[string]*row)
	ensure := func(id, ticket, base string) *row {
		if existing, ok := rows[id]; ok {
			return existing
		}
		created := &row{key: base, ticket: ticket, merges: make(map[string][]Merge)}
		if ticket != "" {
			created.key = ticket
		}
		rows[id] = created
		return created
	}

	// Where each story is outside the environments: by ticket, and by
	// lower-cased base name for the no-ticket rows.
	inProduction := make(map[string]bool)
	inRelease := make(map[string]bool)
	// newest production/release merge per id, for rows with no environment merge.
	newestOther := make(map[string]Merge)
	noteOther := func(id string, m Merge) {
		if current, ok := newestOther[id]; !ok || m.Date.After(current.Date) {
			newestOther[id] = m
		}
	}

	for _, m := range facts.EnvMerges {
		id, ticket, base := identify(m.Branch)
		r := ensure(id, ticket, base)
		r.merges[m.Env] = append(r.merges[m.Env], m)
	}

	for _, m := range facts.ProductionMerges {
		id, ticket, base := identify(m.Branch)
		inProduction[placeKey(ticket, base)] = true
		noteOther(id, m)
		if !m.Date.Before(facts.Window.Start) {
			ensure(id, ticket, base)
		}
	}

	for _, m := range facts.ReleaseMerges {
		id, ticket, base := identify(m.Branch)
		inRelease[placeKey(ticket, base)] = true
		noteOther(id, m)
		if ticket != "" {
			ensure(id, ticket, base)
		}
	}

	board := Board{
		Environments:  append([]string(nil), opts.Environments...),
		Window:        facts.Window,
		ReleaseBranch: opts.ReleaseBranch,
	}

	for id, r := range rows {
		story := Story{Key: r.key, Ticket: r.ticket, Merges: r.merges}

		newest, found := Merge{}, false
		for _, merges := range r.merges {
			sort.SliceStable(merges, func(i, j int) bool { return merges[i].Date.After(merges[j].Date) })
			if !found || merges[0].Date.After(newest.Date) ||
				(merges[0].Date.Equal(newest.Date) && merges[0].Branch < newest.Branch) {
				newest, found = merges[0], true
			}
		}
		if !found {
			newest = newestOther[id]
		}
		story.Branch = names.base(newest.Branch)

		place := placeKey(r.ticket, r.key)
		story.InProduction = inProduction[place]
		story.InRelease = inRelease[place]

		switch {
		case r.ticket == "":
			story.State = StateNoTicket
		case story.InProduction:
			story.State = StateInProduction
		case story.InRelease:
			story.State = StateInRelease
		case mergedIntoAny(r.merges, opts.CandidateRequires):
			story.State = StateCandidate
		default:
			story.State = StateInProgress
			story.Missing = append([]string(nil), opts.CandidateRequires...)
		}

		board.Stories = append(board.Stories, story)
	}

	sort.Slice(board.Stories, func(i, j int) bool {
		a, b := board.Stories[i], board.Stories[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		// Only a ticket row and a no-ticket row can share a key.
		return a.Ticket > b.Ticket
	})

	return board
}

// placeKey is how a story is looked up in production and in the release:
// by ticket, or by case-insensitive base name when it has none.
func placeKey(ticket, base string) string {
	if ticket != "" {
		return "t:" + ticket
	}
	return "b:" + strings.ToLower(base)
}

func mergedIntoAny(merges map[string][]Merge, environments []string) bool {
	for _, environment := range environments {
		if len(merges[environment]) > 0 {
			return true
		}
	}
	return false
}
