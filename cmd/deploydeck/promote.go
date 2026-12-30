package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/headless"
)

// promoteArgs carries the flags of `promote`: those of `plan`, and the
// confirmation of the plan.
type promoteArgs struct {
	planArgs
	Yes    bool
	Events bool
}

// newPromoteCmd builds `promote`: the promotion flow run without a terminal
// from the plan to the PR, stopping wherever the TUI would wait for a person.
// RunE only resolves the working directory and the flags; promoteOutcome is
// the testable core.
func newPromoteCmd(deps Deps) *cobra.Command {
	var args promoteArgs

	cmd := &cobra.Command{
		Use:   "promote --ticket TICKET --target BRANCH --yes",
		Short: "Promote a ticket up to its pull request, without a terminal",
		Long: "Runs the promotion flow without a terminal: it creates the promotion branch,\n" +
			"cherry-picks the commits, generates the delta, validates it against the target org\n" +
			"(check only), pushes the branch and opens the pull request. It never deploys.\n\n" +
			"--yes is the confirmation of the plan. Without it nothing is changed and the plan\n" +
			"is printed, exactly as `deploydeck plan` does. The other flags are those of `plan`.\n\n" +
			"It never asks. Where the interactive flow would wait for a decision (a conflict, a\n" +
			"branch that already exists, a partial promotion, a configured stop) it exits with\n" +
			"status held, the reason, the allowed actions and the run id; decide and call\n" +
			"`deploydeck resume --run ID --action ACTION`. While a run is held the repository\n" +
			"stays on its promotion branch; when it ends, the branch that was checked out when\n" +
			"it started is checked out again.\n\n" +
			"It refuses, before changing anything, a target whose automation mode is manual and\n" +
			"a promotion whose run is still in flight. Only one command at a time runs on a\n" +
			"repository (.deploydeck/lock).\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"With --events, newline-delimited JSON progress events are written to standard error.\n" +
			"Exit status: 0 delivered (or planned), 2 held, 3 validation failed or canceled,\n" +
			"4 delivered without a pull request (push done, gh unavailable), 1 error.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("promote: resolving working directory: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			var emit *eventEmitter
			if args.Events {
				emit = newEventEmitter(cmd.ErrOrStderr())
			}
			return emitOutcome(cmd.OutOrStdout(), "promote", promoteOutcomeWithObserver(ctx, dir, deps.AgentDeps, args, emit), args.JSON)
		},
	}

	cmd.Flags().StringVar(&args.Ticket, "ticket", "", "ticket to promote (required)")
	cmd.Flags().StringVar(&args.Target, "target", "", "destination branch, one of the configured branches (required)")
	cmd.Flags().StringVar(&args.Source, "source", "", "source branch, with or without origin/; required when several branches carry the ticket")
	cmd.Flags().StringSliceVar(&args.Commits, "commits", nil, "commits to promote, as SHAs or unique prefixes, comma-separated; default: the preselected ones")
	cmd.Flags().BoolVar(&args.Yes, "yes", false, "confirm the plan and run the promotion; without it only the plan is printed")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")
	cmd.Flags().BoolVar(&args.Events, "events", false, "emit newline-delimited JSON progress events to stderr")

	return cmd
}

// errManualTarget refuses a command that would decide on target's behalf: a
// manual target is confirmed step by step, by a person.
func errManualTarget(target string) error {
	return fmt.Errorf("target %q is manual (automation.mode); promote it from the TUI or set it to auto", target)
}

// promoteOutcome runs the promotion of args in the repository at dir until
// the flow waits for a decision or ends, and returns where it stopped.
// Without the confirmation it is planOutcome. Every refusal comes before the
// plan is confirmed, so it leaves no trace.
func promoteOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args promoteArgs) app.Outcome {
	return promoteOutcomeWithObserver(ctx, dir, compose, args, nil)
}

func promoteOutcomeWithObserver(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args promoteArgs, emit *eventEmitter) app.Outcome {
	finish := func(out app.Outcome) app.Outcome {
		emit.emitOutcome(out)
		return out
	}
	if !args.Yes {
		return finish(planOutcome(ctx, dir, compose, args.planArgs))
	}
	sel, err := args.selection()
	fail := func(err error) app.Outcome {
		return finish(app.Outcome{Status: app.StatusError, Ticket: sel.Ticket, Target: sel.Target, Error: err.Error()})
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

	var opts []headless.Option
	if emit != nil {
		opts = append(opts, headless.WithOnUpdate(emit.observeModel))
	}

	m, err := headless.StartWithOptions(ctx, app.New(deps), opts...)
	if err != nil {
		return fail(err)
	}
	if id, ok := m.RunInFlight(sel.Ticket, sel.Target); ok {
		return fail(fmt.Errorf("run %s for ticket %s and target %s is in flight; resume it with `deploydeck resume --run %s`",
			id, sel.Ticket, sel.Target, id))
	}
	if m.PickInProgress() {
		// Start let the unresolved files through for a resume, not for this.
		return fail(errors.New("a cherry-pick is in progress in the repository; resume or abort its run first"))
	}
	if m, err = headless.SelectWithOptions(ctx, m, sel, opts...); err != nil {
		return fail(err)
	}
	if !deps.Config.AutomationFor(sel.Target).Auto {
		return fail(errManualTarget(sel.Target))
	}

	next, cmd, err := m.ConfirmPlan()
	if err != nil {
		return fail(err)
	}
	emit.observeApp(next)
	if m, err = headless.RunWithOptions(ctx, next, cmd, opts...); err != nil {
		return finish(interruptedOutcome(ctx, m, err))
	}
	return finish(leaveRun(ctx, m))
}
