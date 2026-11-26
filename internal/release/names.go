package release

import (
	"regexp"
	"sort"
	"strings"
)

// undashedTicket is a ticket written without its dash: LETTERS + DIGITS.
var undashedTicket = regexp.MustCompile(`^([A-Z]+)([0-9]+)$`)

// namer applies the ticket and base-name rules with the regexes compiled
// once, so classifying a whole history does not recompile them per merge.
type namer struct {
	tickets []*regexp.Regexp
	suffix  *regexp.Regexp // nil when there is no environment suffix to strip
}

func newNamer(ticketPatterns, environments []string) namer {
	return namer{tickets: compileTicketPatterns(ticketPatterns), suffix: compileSuffix(environments)}
}

// compileTicketPatterns compiles patterns case-insensitively, keeping their
// order and silently skipping the ones that do not compile.
func compileTicketPatterns(patterns []string) []*regexp.Regexp {
	var compiled []*regexp.Regexp
	for _, pattern := range patterns {
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			continue
		}
		compiled = append(compiled, re)
	}
	return compiled
}

// compileSuffix builds the trailing environment-suffix regex from the
// environment names with their trailing digits removed.
func compileSuffix(environments []string) *regexp.Regexp {
	var stems []string
	seen := make(map[string]bool, len(environments))
	for _, environment := range environments {
		stem := strings.TrimRight(environment, "0123456789")
		if stem == "" || seen[stem] {
			continue
		}
		seen[stem] = true
		stems = append(stems, regexp.QuoteMeta(stem))
	}
	if len(stems) == 0 {
		return nil
	}

	// Longest first, so "INTEG" is tried before "INT".
	sort.SliceStable(stems, func(i, j int) bool { return len(stems[i]) > len(stems[j]) })

	return regexp.MustCompile(`(?i)[-_](` + strings.Join(stems, "|") + `)[0-9]*([-_]?v?[0-9]+)*$`)
}

func (n namer) ticket(branch string) string {
	for _, re := range n.tickets {
		match := re.FindString(branch)
		if match == "" {
			continue
		}
		ticket := strings.ToUpper(match)
		if parts := undashedTicket.FindStringSubmatch(ticket); parts != nil {
			return parts[1] + "-" + parts[2]
		}
		return ticket
	}
	return ""
}

func (n namer) base(branch string) string {
	if n.suffix == nil {
		return branch
	}
	if loc := n.suffix.FindStringIndex(branch); loc != nil {
		return branch[:loc[0]]
	}
	return branch
}

// TicketOf returns the ticket of a source branch: the match of the first
// pattern that matches, case-insensitively, upper-cased, and with a dash
// inserted when it is LETTERS + DIGITS ("proyecto2371" -> "PROYECTO-2371").
// It returns "" when no pattern matches; invalid patterns are skipped.
func TicketOf(branch string, patterns []string) string {
	return namer{tickets: compileTicketPatterns(patterns)}.ticket(branch)
}

// BaseName returns branch with its trailing environment suffix removed
// ("x-UAT", "x-INT2", "x-UAT-V2" -> "x"). The suffix is built from the
// environment names without their trailing digits and is case-insensitive.
// A branch with no such suffix is returned unchanged.
func BaseName(branch string, environments []string) string {
	return namer{suffix: compileSuffix(environments)}.base(branch)
}
