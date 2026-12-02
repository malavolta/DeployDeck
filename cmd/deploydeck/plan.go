package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/headless"
)

// planArgs carries the flags of `plan`. Empty means "not given".
type planArgs struct {
	Ticket  string
	Target  string
	Source  string
	Commits []string
	JSON    bool
}

// newPlanCmd builds `plan`: the promotion flow run without a terminal up to
// its plan preview, where it stops. RunE only resolves the working directory
// and the flags; planOutcome is the testable core.
func newPlanCmd(deps Deps) *cobra.Command {
	var args planArgs

	cmd := &cobra.Command{
		Use:   "plan --ticket TICKET --target BRANCH",
		Short: "Build the promotion plan of a ticket without changing anything",
		Long: "Runs the promotion flow without a terminal up to its plan: the commits it would\n" +
			"cherry-pick, the promotion branch it would create, the target org and the warnings.\n" +
			"It never asks: what the interactive flow would ask for is a flag, and a choice that\n" +
			"cannot be made is an error naming what is missing.\n\n" +
			"Nothing is changed: no branch, no run record, no push. Commits are read from the\n" +
			"remote-tracking refs (origin/<branch>) as they are, without fetching, so run\n" +
			"`git fetch` first for fresh data.\n\n" +
			"Without --commits the plan takes the commits the selection screen preselects (those\n" +
			"that are neither merges nor already applied to the target). --source is needed only\n" +
			"when several branches carry the ticket.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"Exit status: 0 planned, 1 error.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("plan: resolving working directory: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return emitOutcome(cmd.OutOrStdout(), "plan", planOutcome(ctx, dir, deps.AgentDeps, args), args.JSON)
		},
	}

	cmd.Flags().StringVar(&args.Ticket, "ticket", "", "ticket to promote (required)")
	cmd.Flags().StringVar(&args.Target, "target", "", "destination branch, one of the configured branches (required)")
	cmd.Flags().StringVar(&args.Source, "source", "", "source branch, with or without origin/; required when several branches carry the ticket")
	cmd.Flags().StringSliceVar(&args.Commits, "commits", nil, "commits to promote, as SHAs or unique prefixes, comma-separated; default: the preselected ones")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")

	return cmd
}

// selection turns the flags into the choices of the flow, or names the
// required ones that are missing.
func (args planArgs) selection() (app.Selection, error) {
	sel := app.Selection{
		Ticket:  strings.TrimSpace(args.Ticket),
		Target:  strings.TrimSpace(args.Target),
		Source:  strings.TrimSpace(args.Source),
		Commits: args.Commits,
	}
	var missing []string
	if sel.Ticket == "" {
		missing = append(missing, "--ticket")
	}
	if sel.Target == "" {
		missing = append(missing, "--target")
	}
	switch len(missing) {
	case 0:
		return sel, nil
	case 1:
		return sel, fmt.Errorf("required flag %s not set", missing[0])
	}
	return sel, fmt.Errorf("required flags %s not set", strings.Join(missing, ", "))
}

// planOutcome runs the flow rooted at dir up to the plan preview of args and
// returns where it stopped. Every failure (a missing flag, the
// configuration, a prerequisite, a choice that cannot be made) is an outcome
// with status error.
func planOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args planArgs) app.Outcome {
	sel, err := args.selection()
	fail := func(err error) app.Outcome {
		return app.Outcome{Status: app.StatusError, Ticket: sel.Ticket, Target: sel.Target, Error: err.Error()}
	}
	if err != nil {
		return fail(err)
	}

	if compose == nil {
		return fail(errNoAgentDeps)
	}
	deps, cleanup, err := compose(dir)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		return fail(err)
	}

	m, err := headless.Prepare(ctx, app.New(deps), sel)
	if err != nil {
		return fail(err)
	}
	return m.Outcome()
}
