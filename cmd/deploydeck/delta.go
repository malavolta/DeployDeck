package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/headless"
)

// deltaArgs carries the flags of `delta`. Empty means "not given".
type deltaArgs struct {
	Base string
	JSON bool
}

// newDeltaCmd builds `delta`: the menu's standalone delta run without a
// terminal. RunE only resolves the working directory and the flags;
// deltaOutcome is the testable core.
func newDeltaCmd(deps Deps) *cobra.Command {
	var args deltaArgs

	cmd := &cobra.Command{
		Use:   "delta --base BRANCH",
		Short: "Generate the delta package against a base branch, without a terminal",
		Long: "Runs the interactive menu's \"Generar delta package\" without a terminal: it\n" +
			"generates the delta package of what is checked out (HEAD) against origin/BRANCH and\n" +
			"prints where package.xml and destructiveChanges.xml were written and the summary\n" +
			"the package review shows: members per metadata type, destructive types, sensitive\n" +
			"types and whether the package is empty. The comparison reads origin/BRANCH as it\n" +
			"is, without fetching, so run `git fetch` first for fresh data.\n\n" +
			"It only writes local files (the manifests and a run record): it validates\n" +
			"nothing, pushes nothing and leaves the checked out branch as it is. It never asks.\n" +
			"Only one command at a time runs on a repository (.deploydeck/lock).\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"Exit status: 0 delivered (the package was generated, even an empty one), 1 error.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("delta: resolving working directory: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return emitOutcome(cmd.OutOrStdout(), "delta", deltaOutcome(ctx, dir, deps.AgentDeps, args), args.JSON)
		},
	}

	cmd.Flags().StringVar(&args.Base, "base", "", "base branch to compare HEAD against, with or without origin/ (required)")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")

	return cmd
}

// deltaOutcome generates the delta of the repository at dir against the base
// of args and returns how it ended. A base that cannot be chosen is refused
// before anything is generated.
func deltaOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args deltaArgs) app.Outcome {
	base := strings.TrimPrefix(strings.TrimSpace(args.Base), "origin/")
	fail := func(err error) app.Outcome {
		return app.Outcome{Status: app.StatusError, Mode: app.ModeDelta, Target: base, Error: err.Error()}
	}
	if base == "" {
		return fail(errors.New("required flag --base not set"))
	}
	return standaloneOutcome(ctx, dir, compose, fail, func(m app.Model) (app.Model, tea.Cmd, bool, error) {
		return m.ApplyDelta(base)
	})
}

// maxStandaloneSteps bounds the choices of a standalone mode. The longest,
// the validation after a declined resume offer, takes five.
const maxStandaloneSteps = 16

// standaloneOutcome runs a standalone mode of the menu in the repository at
// dir: step is one choice towards launching it (app.Model.ApplyDelta or
// ApplyValidation), pressed until the mode is launched, which is then driven
// until it ends. A refused choice is fail's outcome and has no effect.
func standaloneOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error),
	fail func(error) app.Outcome, step func(app.Model) (app.Model, tea.Cmd, bool, error)) app.Outcome {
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

	m, err := headless.Start(ctx, app.New(deps))
	if err != nil {
		return fail(err)
	}
	for i := 0; ; i++ {
		if i == maxStandaloneSteps {
			return fail(errors.New("the standalone mode was never launched"))
		}
		next, cmd, launched, err := step(m)
		if err != nil {
			return fail(err)
		}
		if m, err = headless.Run(ctx, next, cmd); err != nil {
			out := interruptedOutcome(ctx, m, err)
			out.Mode, out.Target = fail(err).Mode, fail(err).Target
			return out
		}
		if launched {
			break
		}
	}

	out := leaveRun(ctx, m)
	if out.Mode == "" {
		// Launched, yet the flow rests on a screen that is not the mode's end.
		return fail(fmt.Errorf("the flow stopped on the %s screen", out.Screen))
	}
	return out
}
