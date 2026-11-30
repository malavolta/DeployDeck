package release

import (
	"context"
	"strings"
)

// CompareBases fills Story.Base on every StateCandidate row of board: each
// of the row's merges into a CandidateRequires environment is compared with
// its base branch: the remote branch named like the merge source's base
// name, case-insensitively, or, for a promotion branch, the single remote
// branch of the same ticket (S6b; see namer.baseBranches). With merge commit M, Total adds the merge's
// commits, i.e. the non-merge commits of M^1..M^2, and Unmatched adds the
// `+` lines of `git cherry origin/<base> M^2 M^1`. The two come from
// different commands on purpose: git cherry omits the commits the base
// already contains by identity (a -UAT branch built by merging its base
// in), so its line count is not the total.
//
// It never changes a state and never fails: a row none of whose merges has
// a base branch is BaseMissing, and a comparison that cannot be made, or a
// promotion merge with several possible base branches, makes its row
// BaseUnknown.
func CompareBases(ctx context.Context, g GitReader, dir string, board *Board, facts Facts, opts Options) {
	names := newNamer(opts)

	for i := range board.Stories {
		story := &board.Stories[i]
		if story.State != StateCandidate {
			continue
		}
		story.Base = compareStory(ctx, g, dir, *story, facts.RemoteBranches, names, opts)
	}
}

func compareStory(ctx context.Context, g GitReader, dir string, story Story, remotes []string, names namer, opts Options) BaseCheck {
	check := BaseCheck{Status: BaseMissing}

	seen := make(map[string]bool, len(opts.CandidateRequires))
	for _, environment := range opts.CandidateRequires {
		if seen[environment] {
			continue
		}
		seen[environment] = true

		for _, m := range story.Merges[environment] {
			bases := names.baseBranches(m.Branch, remotes)
			if len(bases) == 0 {
				continue
			}
			if len(bases) > 1 {
				return BaseCheck{Status: BaseUnknown}
			}
			base := bases[0]
			if len(m.Parents) < 2 {
				return BaseCheck{Status: BaseUnknown}
			}

			marks, err := g.CherryLimited(ctx, dir, originPrefix+base, m.Parents[1], m.Parents[0])
			if err != nil {
				return BaseCheck{Status: BaseUnknown}
			}

			total, err := g.CountNonMergeCommits(ctx, dir, m.Parents[0]+".."+m.Parents[1])
			if err != nil {
				return BaseCheck{Status: BaseUnknown}
			}

			check.Status = BaseMatches
			check.Total += total
			for _, mark := range marks {
				if mark == '+' {
					check.Unmatched++
				}
			}
		}
	}

	if check.Unmatched > 0 {
		check.Status = BaseDiffers
	}
	return check
}

// remoteBranch finds name among the remote branches case-insensitively and
// returns the remote's own spelling. An exact match wins over a
// case-insensitive one.
func remoteBranch(remotes []string, name string) (string, bool) {
	found, ok := "", false
	for _, remote := range remotes {
		if remote == name {
			return remote, true
		}
		if !ok && strings.EqualFold(remote, name) {
			found, ok = remote, true
		}
	}
	return found, ok
}
