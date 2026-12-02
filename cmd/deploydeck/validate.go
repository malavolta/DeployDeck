package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
)

// validateArgs carries the flags of `validate`. Empty means "not given".
type validateArgs struct {
	Manifest string
	Target   string
	JSON     bool
}

// newValidateCmd builds `validate`: the menu's standalone validation run
// without a terminal. RunE only resolves the working directory and the
// flags; validateOutcome is the testable core.
func newValidateCmd(deps Deps) *cobra.Command {
	var args validateArgs

	cmd := &cobra.Command{
		Use:   "validate --manifest PATH --target BRANCH",
		Short: "Validate a package.xml against the sandbox of a target branch, without a terminal",
		Long: "Runs the interactive menu's \"Validar package contra sandbox\" without a terminal:\n" +
			"it validates the manifest PATH against the sandbox configured for BRANCH (check\n" +
			"only, with that sandbox's test level), waits for the job to finish and prints its\n" +
			"result: the job id, the path of the persisted report, the component and test\n" +
			"counts and the failures. A relative PATH is taken from the working directory.\n\n" +
			"It never deploys, never pushes and never opens a pull request, and it leaves the\n" +
			"checked out branch as it is. It never asks. Only one command at a time runs on a\n" +
			"repository (.deploydeck/lock). An interrupt stops the wait, not the job: the\n" +
			"error names the run, and `deploydeck runs show` reads what was persisted of it.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"Exit status: 0 delivered (the validation succeeded), 3 validation failed or\n" +
			"canceled, 1 error.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("validate: resolving working directory: %w", err)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return emitOutcome(cmd.OutOrStdout(), "validate", validateOutcome(ctx, dir, deps.AgentDeps, args), args.JSON)
		},
	}

	cmd.Flags().StringVar(&args.Manifest, "manifest", "", "path of the package.xml to validate (required)")
	cmd.Flags().StringVar(&args.Target, "target", "", "branch whose sandbox validates the package, one of the configured branches (required)")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")

	return cmd
}

// validateOutcome validates the manifest of args against the sandbox of its
// target, from the repository at dir, and returns how the validation ended.
// A manifest or a target that cannot be chosen is refused before the org is
// reached.
func validateOutcome(ctx context.Context, dir string, compose func(string) (app.Deps, func(), error), args validateArgs) app.Outcome {
	manifest, target := strings.TrimSpace(args.Manifest), strings.TrimSpace(args.Target)
	fail := func(err error) app.Outcome {
		return app.Outcome{Status: app.StatusError, Mode: app.ModeValidate, Target: target, Error: err.Error()}
	}
	var missing []string
	if manifest == "" {
		missing = append(missing, "--manifest")
	}
	if target == "" {
		missing = append(missing, "--target")
	}
	switch len(missing) {
	case 0:
	case 1:
		return fail(fmt.Errorf("required flag %s not set", missing[0]))
	default:
		return fail(fmt.Errorf("required flags %s not set", strings.Join(missing, ", ")))
	}
	if !filepath.IsAbs(manifest) {
		// The flow reads the manifest here and sf reads it from the project
		// directory: an absolute path means the same file to both.
		manifest = filepath.Join(dir, manifest)
	}

	out := standaloneOutcome(ctx, dir, compose, fail, func(m app.Model) (app.Model, tea.Cmd, bool, error) {
		return m.ApplyValidation(manifest, target)
	})
	// The standalone validation knows its sandbox, not the branch it came from.
	out.Target = target
	return out
}
