package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/headless"
)

// resumeActions are the decisions `resume --action` accepts, in help order.
// Which of them a run takes depends on the screen it waits on.
var resumeActions = []string{app.ActionContinue, app.ActionAbort, app.ActionReuse, app.ActionRecreate, app.ActionOverride}

// resumeArgs carries the flags of `resume`. Empty means "not given".
type resumeArgs struct {
	Run             string
	Action          string
	ConfirmRecreate bool
	// AllowUnvalidated confirms pushing a branch the run did not validate.
	AllowUnvalidated bool
	JSON             bool
	Events           bool
}

// newResumeCmd builds `resume`: a held run brought back to the screen it
// waits on and, with --action, the decision taken there. RunE only resolves
// the working directory and the flags; resumeOutcome is the testable core.
func newResumeCmd(deps Deps) *cobra.Command {
	var args resumeArgs

	cmd := &cobra.Command{
		Use:   "resume --run ID [--action ACTION]",
		Short: "Resume a held run with a decision, without a terminal",
		Long: "Brings the run ID back to the point where it stopped and takes the decision ACTION\n" +
			"there, with the key the interactive screen offers for it; the run then goes on until\n" +
			"it ends or waits again. Without --action nothing is decided: the run's outcome and\n" +
			"its allowed actions are printed. A run that was cut off while its validation was\n" +
			"running is waited for first, and stops on the result.\n\n" +
			"Actions, by where the run waits:\n" +
			"  branch already exists   reuse | recreate | abort\n" +
			"  cherry-pick conflict    continue | abort\n" +
			"  pick verification, deploy queue, validation succeeded, push, pull request\n" +
			"                          continue\n" +
			"  package review          continue, or override for an empty package\n" +
			"Any other action is an error that lists the allowed ones and changes nothing. A run\n" +
			"whose validation failed or was canceled, or that was delivered or aborted, takes no\n" +
			"action.\n\n" +
			"continue on a conflict is refused while files are unresolved or still carry\n" +
			"conflict markers: resolve them in the repository, `git add` them, and resume.\n" +
			"abort on a conflict aborts the cherry-pick and ends the run; on an existing branch\n" +
			"it only gives up the promotion, leaving the branch and its pull request untouched.\n" +
			"recreate deletes the existing branch, locally and on origin, which closes its pull\n" +
			"request: it also needs --confirm-recreate.\n" +
			"continue on the push of a run with no successful validation of its own (it reused a\n" +
			"branch that already had every commit) also needs --allow-unvalidated.\n" +
			"The outcome names the flag an allowed action needs in its field requires.\n\n" +
			"An action is refused, before anything changes, for a run whose target is now manual\n" +
			"(automation.mode). A standalone delta or validation run cannot be resumed.\n\n" +
			"There is no deploy action and no action cancels a validation or deletes a run's\n" +
			"branch: those stay in the interactive flow.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"With --events, newline-delimited JSON progress events are written to standard error.\n" +
			"Exit status: 0 delivered, 2 held, 3 validation failed, canceled or aborted,\n" +
			"4 delivered without a pull request, 1 error.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("resume: resolving working directory: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			var emit *eventEmitter
			if args.Events {
				emit = newEventEmitter(cmd.ErrOrStderr())
			}
			return emitOutcome(cmd.OutOrStdout(), "resume", resumeOutcomeWithObserver(ctx, dir, deps.AgentDeps, args, emit), args.JSON)
		},
	}

	cmd.Flags().StringVar(&args.Run, "run", "", "id of the run to resume (required)")
	cmd.Flags().StringVar(&args.Action, "action", "", "decision to take: "+strings.Join(resumeActions, ", ")+"; without it the run's outcome is printed")
	cmd.Flags().BoolVar(&args.ConfirmRecreate, "confirm-recreate", false, "confirm --action recreate, which deletes the existing branch and closes its pull request")
	cmd.Flags().BoolVar(&args.AllowUnvalidated, "allow-unvalidated", false, "confirm --action continue on a push this run has no successful validation for (a reused branch with nothing new to apply)")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")
	cmd.Flags().BoolVar(&args.Events, "events", false, "emit newline-delimited JSON progress events to stderr")

	return cmd
}

// resumeOutcome resumes the run of args in the repository at dir, takes the
// decision when one is given, and returns where the run stopped. A decision
// the run's screen does not accept is an error outcome and has no effect.
func resumeOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args resumeArgs) app.Outcome {
	return resumeOutcomeWithObserver(ctx, dir, compose, args, nil)
}

func resumeOutcomeWithObserver(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args resumeArgs, emit *eventEmitter) app.Outcome {
	finish := func(out app.Outcome) app.Outcome {
		emit.emitOutcome(out)
		return out
	}
	runID, action := strings.TrimSpace(args.Run), strings.TrimSpace(args.Action)
	fail := func(err error) app.Outcome {
		return finish(app.Outcome{Status: app.StatusError, RunID: runID, Error: err.Error()})
	}
	if runID == "" {
		return fail(errors.New("required flag --run not set"))
	}
	if action != "" && !knownAction(action) {
		return fail(fmt.Errorf("unknown action %q; actions: %s", action, strings.Join(resumeActions, ", ")))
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
	next, cmd, err := m.ResumeRun(runID)
	if err != nil {
		return fail(err)
	}
	if action != "" && deps.Runs != nil {
		// Before anything of the run is rebuilt: the refusal has no effect.
		if rec, lerr := deps.Runs.Load(runID); lerr == nil && !deps.Config.AutomationFor(rec.Target).Auto {
			return fail(errManualTarget(rec.Target))
		}
	}
	emit.observeApp(next)
	if m, err = headless.RunWithOptions(ctx, next, cmd, opts...); err != nil {
		return finish(interruptedOutcome(ctx, m, err))
	}
	if err := m.ResumeErr(); err != nil {
		return fail(err)
	}
	if action == "" {
		return finish(leaveRun(ctx, m))
	}

	next, cmd, err = m.ApplyActionWith(action, app.Consent{Recreate: args.ConfirmRecreate, Unvalidated: args.AllowUnvalidated})
	if err != nil {
		// Refused: the run is where the resume found it.
		at := leaveRun(ctx, m)
		return finish(app.Outcome{Status: app.StatusError, Ticket: at.Ticket, Target: at.Target, RunID: runID, Branch: at.Branch, Error: err.Error()})
	}
	emit.observeApp(next)
	if m, err = headless.RunWithOptions(ctx, next, cmd, opts...); err != nil {
		return finish(interruptedOutcome(ctx, m, err))
	}
	out := leaveRun(ctx, m)
	if action == app.ActionAbort && out.Status == app.StatusPlanned {
		// A cancelled collision is back on its plan with no run left: for the
		// caller the promotion was given up, not planned.
		out.Status = app.StatusAborted
	}
	return finish(out)
}

func knownAction(action string) bool {
	for _, a := range resumeActions {
		if a == action {
			return true
		}
	}
	return false
}
