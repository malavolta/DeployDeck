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

// newReleaseCmd builds the `release` command group (HU-021). Its single
// subcommand composes config and git directly from the resolved cwd; the
// only thing it takes from Deps is deps.Jira, the collaborators it reads
// Jira with (HU-023), the same ones the `jira` commands use.
func newReleaseCmd(deps Deps) *cobra.Command {
	releaseCmd := &cobra.Command{
		Use:          "release",
		Short:        "Inspect the state of stories against the next release",
		SilenceUsage: true,
	}
	releaseCmd.AddCommand(newReleaseStatusCmd(deps))
	return releaseCmd
}

// newReleaseStatusCmd builds `release status`: the read-only release board,
// or the detail of one ticket when TICKET is given. RunE only resolves the
// working directory and the flags; runReleaseStatus is the testable core.
func newReleaseStatusCmd(deps Deps) *cobra.Command {
	// Without deps.Jira (every command tree a test builds without it) Jira
	// is reported as unavailable: there is no fallback to the keychain.
	args := releaseStatusArgs{Jira: deps.Jira}

	cmd := &cobra.Command{
		Use:   "status [TICKET]",
		Short: "Show in which environment branches each story is merged and which are release candidates",
		Long: "Prints the release board: per story, the environment branches it is merged into and\n" +
			"whether it is a release candidate. With TICKET, prints the detail of that story instead.\n\n" +
			"Read-only: it reads the remote-tracking refs (origin/<branch>) as they are and never\n" +
			"fetches, so run `git fetch` first for fresh data. Configured under `release:` in\n" +
			"deploydeck.yaml.\n\n" +
			"When `jira.server` and `jira.project` are configured and credentials are available\n" +
			"(see `deploydeck jira login`), the board also shows each story's Jira status, where\n" +
			"Jira and git disagree, and the next release. Jira is only read, and it never makes\n" +
			"the command fail: when it cannot be used the board says so in one line. --no-jira\n" +
			"skips Jira altogether.\n\n" +
			"With --json the same information, an error included, is one JSON document on\n" +
			"standard output; the exit status is unchanged.",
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
			err = runReleaseStatus(cmd.OutOrStdout(), dir, args, time.Now())
			if err != nil && args.JSON {
				return jsonFailure(cmd, err)
			}
			return err
		},
	}

	cmd.Flags().StringVar(&args.Since, "since", "", "window start: Nd, Nw, Nm (days, weeks, months ago) or YYYY-MM-DD; overrides release.window")
	cmd.Flags().StringVar(&args.Release, "release", "", "release branch (without origin/) whose merged stories show as EN RELEASE")
	cmd.Flags().BoolVar(&args.All, "all", false, "list the EN MAIN stories instead of only counting them")
	cmd.Flags().BoolVar(&args.NoJira, "no-jira", false, "do not contact Jira: print the board from git alone")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the board, or the detail, as JSON")

	return cmd
}

// releaseStatusArgs carries the positional TICKET and the flags of
// `release status`. Empty strings mean "not given".
type releaseStatusArgs struct {
	Ticket  string
	Since   string
	Release string
	All     bool
	NoJira  bool
	// JSON prints the board or the detail as a JSON document.
	JSON bool
	// Jira is not a flag: it returns the collaborators Jira is read with
	// (credential store, environment, HTTP client), from Deps.Jira. Nil
	// means there are none, and a configured Jira is then unavailable.
	Jira func() jiraDeps
}

// runReleaseStatus is the testable core of `deploydeck release status`. It
// resolves dir's roots from the RAW cwd (same composition as runPrune),
// derives the board options from the configuration and the flags, reads the
// facts from the git root's remote-tracking refs and writes the board — or
// the detail of args.Ticket — to w. It is read-only: no fetch, no writes.
// Nothing is written to w unless the whole command succeeds.
//
// With jira.server and jira.project configured and without --no-jira it
// then asks Jira about the stories it is going to print (jira-status,
// HU-023). The jira section is validated before anything else; past that,
// Jira never makes the command fail.
func runReleaseStatus(w io.Writer, dir string, args releaseStatusArgs, now time.Time) error {
	ctx := context.Background()
	g := git.New(exec.NewOSRunner())

	r, cfg, err := resolveRoots(ctx, g, dir)
	if err != nil {
		return fmt.Errorf("release status: %w", err)
	}
	// Loading does not validate. An invalid jira section is a configuration
	// error, not an availability problem (S2): it fails here, before any
	// credential, request or board work, and whatever --no-jira says.
	if err := cfg.Jira.Validate(); err != nil {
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

	// Jira takes part only when it is configured for a project and was not
	// switched off (S2). Otherwise nothing below touches a credential.
	withJira := !args.NoJira && cfg.Jira.Server != "" && cfg.Jira.Project != ""

	if args.Ticket != "" {
		ticket := normalizeReleaseTicket(args.Ticket, cfg.TicketPatterns)
		// Only the requested ticket is asked for, and only when it has a row
		// and is a key of jira.project; versions are not needed here. An
		// unavailable Jira leaves the block as it is without Jira (S8).
		var detailJira releaseJiraView
		if story, found := releaseStoryByTicket(board, ticket); found && withJira {
			if _, ok := releaseJiraNumber(cfg.Jira.Project, story.Ticket); ok {
				detailJira = fetchReleaseJira(ctx, cfg.Jira, args.Jira, []release.Story{story}, false, now)
			}
		}
		if args.JSON {
			story, found := releaseStoryByTicket(board, ticket)
			if !found {
				return fmt.Errorf("release status: no data for %s in the window", ticket)
			}
			return writeReleaseDetailJSON(w, board, story, detailJira)
		}
		if err := renderReleaseDetailWith(w, board, ticket, detailJira); err != nil {
			return fmt.Errorf("release status: %w", err)
		}
		return nil
	}

	view.Board = board
	if withJira {
		view.Jira = fetchReleaseJira(ctx, cfg.Jira, args.Jira, releasePrintedStories(board, args.All), true, now)
	}
	// The fetch time is informative: failing to read it is not fatal.
	if fetched, ok, err := g.LastFetch(ctx, r.GitRoot); err == nil && ok {
		view.LastFetch, view.FetchKnown = fetched, true
	}
	if args.JSON {
		return writeReleaseBoardJSON(w, view)
	}
	renderReleaseBoard(w, view)
	return nil
}

// releasePrintedStories are the rows the board prints one by one: every
// story, minus the EN MAIN ones while that section is collapsed to a count.
func releasePrintedStories(board release.Board, all bool) []release.Story {
	if all {
		return board.Stories
	}
	var stories []release.Story
	for _, story := range board.Stories {
		if story.State != release.StateInProduction {
			stories = append(stories, story)
		}
	}
	return stories
}

// normalizeReleaseTicket applies the board's ticket rule (S2) to the TICKET
// argument, so `otacupyr2371` finds OTACUPYR-2371. An argument no
// ticketPatterns entry matches is only trimmed and upper-cased: it will not
// be found, and the error names it as the user wrote it.
func normalizeReleaseTicket(arg string, patterns []string) string {
	if ticket := release.TicketOf(arg, patterns); ticket != "" {
		return ticket
	}
	return strings.ToUpper(strings.TrimSpace(arg))
}
