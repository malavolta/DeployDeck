package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/release"
)

// newReleaseCmd builds the `release` command group (HU-021). Like `runs`,
// it needs nothing from Deps: its single subcommand composes config and git
// directly from the resolved cwd.
func newReleaseCmd() *cobra.Command {
	releaseCmd := &cobra.Command{
		Use:          "release",
		Short:        "Inspect the state of stories against the next release",
		SilenceUsage: true,
	}
	releaseCmd.AddCommand(newReleaseStatusCmd())
	return releaseCmd
}

// newReleaseStatusCmd builds `release status`: the read-only release board,
// or the detail of one ticket when TICKET is given. RunE only resolves the
// working directory and the flags; runReleaseStatus is the testable core.
func newReleaseStatusCmd() *cobra.Command {
	var args releaseStatusArgs

	cmd := &cobra.Command{
		Use:   "status [TICKET]",
		Short: "Show in which environment branches each story is merged and which are release candidates",
		Long: "Prints the release board: per story, the environment branches it is merged into and\n" +
			"whether it is a release candidate. With TICKET, prints the detail of that story instead.\n\n" +
			"Read-only: it reads the remote-tracking refs (origin/<branch>) as they are and never\n" +
			"fetches, so run `git fetch` first for fresh data. Configured under `release:` in\n" +
			"deploydeck.yaml.",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, positional []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("release status: resolving working directory: %w", err)
			}
			if len(positional) == 1 {
				args.Ticket = positional[0]
			}
			return runReleaseStatus(cmd.OutOrStdout(), dir, args, time.Now())
		},
	}

	cmd.Flags().StringVar(&args.Since, "since", "", "window start: Nd, Nw, Nm (days, weeks, months ago) or YYYY-MM-DD; overrides release.window")
	cmd.Flags().StringVar(&args.Release, "release", "", "release branch (without origin/) whose merged stories show as EN RELEASE")
	cmd.Flags().BoolVar(&args.All, "all", false, "list the EN MAIN stories instead of only counting them")

	return cmd
}

// releaseStatusArgs carries the positional TICKET and the flags of
// `release status`. Empty strings mean "not given".
type releaseStatusArgs struct {
	Ticket  string
	Since   string
	Release string
	All     bool
}

// runReleaseStatus is the testable core of `deploydeck release status`. It
// resolves dir's roots from the RAW cwd (same composition as runPrune),
// derives the board options from the configuration and the flags, reads the
// facts from the git root's remote-tracking refs and writes the board — or
// the detail of args.Ticket — to w. It is read-only: no fetch, no writes.
// Nothing is written to w unless the whole command succeeds.
func runReleaseStatus(w io.Writer, dir string, args releaseStatusArgs, now time.Time) error {
	ctx := context.Background()
	g := git.New(exec.NewOSRunner())

	r, cfg, err := resolveRoots(ctx, g, dir)
	if err != nil {
		return fmt.Errorf("release status: %w", err)
	}

	opts := release.Options{
		Environments:      cfg.ReleaseEnvironments(),
		Production:        cfg.Branches["production"],
		ReleasePattern:    cfg.ReleaseBranchPattern(),
		CandidateRequires: cfg.ReleaseCandidateRequires(),
		TicketPatterns:    cfg.TicketPatterns,
		ReleaseBranch:     args.Release,
		Now:               now,
	}
	// DeployDeck's own promotion branches do not carry their base in their
	// name (S6b). The matcher is built for names without origin/, which is
	// how the board sees every branch. No usable branchFormat: no predicate.
	if matcher := git.PromotionBranchMatcher(cfg); matcher != nil {
		opts.IsPromotionBranch = matcher.MatchString
	}
	if opts.Production == "" {
		return fmt.Errorf("release status: branches.production is not configured")
	}
	if len(opts.Environments) == 0 {
		return fmt.Errorf("release status: no environment branches configured")
	}

	// Window precedence (S5): --since, else release.window, else the zero
	// time, which makes Collect resolve the automatic window.
	view := releaseBoardView{All: args.All}
	switch {
	case args.Since != "":
		opts.Since, err = config.ParseReleaseWindow(args.Since, now)
		if err != nil {
			return fmt.Errorf("release status: invalid --since %q (use Nd, Nw, Nm or YYYY-MM-DD)", args.Since)
		}
		view.WindowSource, view.WindowValue = "--since", args.Since
	case cfg.Release.Window != "":
		opts.Since, err = config.ParseReleaseWindow(cfg.Release.Window, now)
		if err != nil {
			return fmt.Errorf("release status: config: release.window %q is invalid (use Nd, Nw, Nm or YYYY-MM-DD)", cfg.Release.Window)
		}
		view.WindowSource, view.WindowValue = "release.window", cfg.Release.Window
	}

	facts, err := release.Collect(ctx, g, r.GitRoot, opts)
	if err != nil {
		return fmt.Errorf("release status: %w", err)
	}
	board := release.Classify(facts, opts)
	release.CompareBases(ctx, g, r.GitRoot, &board, facts, opts)

	if args.Ticket != "" {
		if err := renderReleaseDetail(w, board, normalizeReleaseTicket(args.Ticket, cfg.TicketPatterns)); err != nil {
			return fmt.Errorf("release status: %w", err)
		}
		return nil
	}

	view.Board = board
	// The fetch time is informative: failing to read it is not fatal.
	if fetched, ok, err := g.LastFetch(ctx, r.GitRoot); err == nil && ok {
		view.LastFetch, view.FetchKnown = fetched, true
	}
	renderReleaseBoard(w, view)
	return nil
}

// normalizeReleaseTicket applies the board's ticket rule (S2) to the TICKET
// argument, so `proyecto2371` finds PROYECTO-2371. An argument no
// ticketPatterns entry matches is only trimmed and upper-cased: it will not
// be found, and the error names it as the user wrote it.
func normalizeReleaseTicket(arg string, patterns []string) string {
	if ticket := release.TicketOf(arg, patterns); ticket != "" {
		return ticket
	}
	return strings.ToUpper(strings.TrimSpace(arg))
}
