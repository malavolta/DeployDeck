// Package release is the engine of the read-only release board (HU-021):
// it reads merge commits through a small git interface, groups them into
// stories and classifies each story. It renders nothing and loads no
// configuration; the command supplies Options and prints the Board.
package release

import (
	"context"
	"time"

	"github.com/malavolta/DeployDeck/internal/git"
)

// originPrefix is the remote-tracking prefix of every ref the board reads.
const originPrefix = "origin/"

// GitReader is the read-only slice of git the board needs. *git.Service
// satisfies it; tests supply a fake.
type GitReader interface {
	FirstParentMerges(ctx context.Context, dir, rev string, since time.Time) ([]git.Commit, error)
	ReachableMerges(ctx context.Context, dir, rev string) ([]git.Commit, error)
	CherryLimited(ctx context.Context, dir, upstream, head, limit string) (map[string]byte, error)
	CountNonMergeCommits(ctx context.Context, dir, rev string) (int, error)
	RemoteBranchNames(ctx context.Context, dir string) ([]string, error)
}

// Options is everything the board needs to know, already resolved by the
// caller (configuration and flags).
type Options struct {
	Environments      []string  // environment branch names, column order
	Production        string    // production branch name
	ReleasePattern    string    // glob for release branches (path.Match)
	CandidateRequires []string  // any of these makes a candidate
	TicketPatterns    []string  // regexes from config
	ReleaseBranch     string    // optional, the --release branch (no origin/ prefix)
	Since             time.Time // zero = automatic window
	Now               time.Time
	// IsPromotionBranch reports whether a branch name (no origin/ prefix) is
	// one of DeployDeck's own promotion branches, whose base is not in their
	// name (S6b). nil means "never".
	IsPromotionBranch func(branch string) bool
}

// Merge is one merge commit whose subject names a source branch.
type Merge struct {
	Env     string // environment branch; "" for production/release facts
	Branch  string // source branch as written in the merge subject
	PR      int    // 0 when the merge has no PR number
	Date    time.Time
	SHA     string
	Parents []string
}

// Window is the period the board looks at and where its start came from.
type Window struct {
	Start           time.Time
	Explicit        bool   // Options.Since was set
	PreviousRelease string // release branch that set the start; "" when the 60-day fallback applied
}

// Facts is what Collect read from git, before any classification.
type Facts struct {
	Window           Window
	EnvMerges        []Merge  // inside the window, already source-filtered
	ProductionMerges []Merge  // every merge reachable from production, source-filtered
	ReleaseMerges    []Merge  // first-parent merges of origin/<production>..origin/<ReleaseBranch>; nil without ReleaseBranch
	RemoteBranches   []string // origin branch names without the origin/ prefix
}

// State is the single state of a board row.
type State int

const (
	// StateCandidate: merged, within the window, into a required environment.
	StateCandidate State = iota
	// StateInProgress: merged into some environment, none of them required.
	StateInProgress
	// StateInRelease: found in the --release branch.
	StateInRelease
	// StateNoTicket: the source branch has no ticket.
	StateNoTicket
	// StateInProduction: reachable from production.
	StateInProduction
)

// BaseStatus is the outcome of comparing a candidate with its base branch.
type BaseStatus int

const (
	// BaseNotChecked: the row was not compared (not a candidate, or
	// CompareBases did not run).
	BaseNotChecked BaseStatus = iota
	// BaseMatches: every compared commit has an equivalent in the base.
	BaseMatches
	// BaseDiffers: at least one compared commit has no equivalent in the base.
	BaseDiffers
	// BaseMissing: no compared merge has a base branch on the remote.
	BaseMissing
	// BaseUnknown: a comparison could not be made.
	BaseUnknown
)

// BaseCheck is the base comparison of a row: Total is the number of
// non-merge commits the compared merges brought in (M^1..M^2 of each), and
// Unmatched how many of them have no equivalent in the base. Both are zero
// unless Status is BaseMatches or BaseDiffers.
type BaseCheck struct {
	Status           BaseStatus
	Total, Unmatched int
}

// Story is one board row.
type Story struct {
	Key          string // ticket, or base branch name for no-ticket rows
	Ticket       string // "" for no-ticket rows
	State        State
	Merges       map[string][]Merge // environment -> merges inside the window, newest first
	InProduction bool
	InRelease    bool
	Branch       string   // base name of the most recent merge source of the row; for a promotion source, its unique base branch
	Missing      []string // StateInProgress only: the CandidateRequires list
	Base         BaseCheck
}

// Board is the classified result, ready to render.
type Board struct {
	Environments  []string
	Window        Window
	ReleaseBranch string
	Stories       []Story // sorted by Key
}

// ByState returns the stories in state s, in board order.
func (b Board) ByState(s State) []Story {
	var stories []Story
	for _, story := range b.Stories {
		if story.State == s {
			stories = append(stories, story)
		}
	}
	return stories
}
