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
	opts    Options
}

func newNamer(opts Options) namer {
	return namer{
		tickets: compileTicketPatterns(opts.TicketPatterns),
		suffix:  compileSuffix(opts.Environments),
		opts:    opts,
	}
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

// stripSuffix is the pure suffix rule of S6: branch without its trailing
// environment suffix.
func (n namer) stripSuffix(branch string) string {
	if n.suffix == nil {
		return branch
	}
	if loc := n.suffix.FindStringIndex(branch); loc != nil {
		return branch[:loc[0]]
	}
	return branch
}

func (n namer) isPromotion(branch string) bool {
	return n.opts.IsPromotionBranch != nil && n.opts.IsPromotionBranch(branch)
}

// base is the base name of a merge source: the suffix rule, except that a
// promotion branch does not carry its base in its name and is left
// unchanged (S6b). Every base name derived from a merge source goes through
// here.
func (n namer) base(source string) string {
	if n.isPromotion(source) {
		return source
	}
	return n.stripSuffix(source)
}

// baseBranches returns the remote branches that can be the base branch of a
// merge source, in the remote's own spelling.
//
// For a promotion branch (S6b) they are looked up by ticket: every remote
// branch with the source's ticket that is not itself a promotion branch,
// that the suffix rule leaves unchanged, that is not a release branch and
// that is neither an environment nor the production branch. Any number may
// come back; the caller decides what none and several mean.
//
// For any other source it is the remote branch named like its base name,
// case-insensitively (at most one; see remoteBranch).
func (n namer) baseBranches(source string, remotes []string) []string {
	if !n.isPromotion(source) {
		if branch, ok := remoteBranch(remotes, n.stripSuffix(source)); ok {
			return []string{branch}
		}
		return nil
	}

	ticket := n.ticket(source)
	if ticket == "" {
		return nil
	}

	var candidates []string
	for _, remote := range remotes {
		if n.ticket(remote) != ticket ||
			n.isPromotion(remote) ||
			n.stripSuffix(remote) != remote ||
			isIgnoredSource(remote, n.opts) {
			continue
		}
		candidates = append(candidates, remote)
	}
	return candidates
}

// displayBranch is what RAMA shows for a row whose most recent merge source
// is source: its base name, or, for a promotion branch, its unique base
// branch; with none or several the promotion branch itself.
func (n namer) displayBranch(source string, remotes []string) string {
	if n.isPromotion(source) {
		if candidates := n.baseBranches(source, remotes); len(candidates) == 1 {
			return candidates[0]
		}
	}
	return n.base(source)
}

// TicketOf returns the ticket of a source branch: the match of the first
// pattern that matches, case-insensitively, upper-cased, and with a dash
// inserted when it is LETTERS + DIGITS ("otacupyr2371" -> "OTACUPYR-2371").
// It returns "" when no pattern matches; invalid patterns are skipped.
func TicketOf(branch string, patterns []string) string {
	return namer{tickets: compileTicketPatterns(patterns)}.ticket(branch)
}

// BaseName returns branch with its trailing environment suffix removed
// ("x-UAT", "x-INT2", "x-UAT-V2" -> "x"). The suffix is built from the
// environment names without their trailing digits and is case-insensitive.
// A branch with no such suffix is returned unchanged.
//
// It is the pure suffix rule. The board does not apply it to DeployDeck's
// own promotion branches (Options.IsPromotionBranch), whose base is looked
// up by ticket instead.
func BaseName(branch string, environments []string) string {
	return namer{suffix: compileSuffix(environments)}.stripSuffix(branch)
}
