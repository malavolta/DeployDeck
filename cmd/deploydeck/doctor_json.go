package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/prereq"
)

// doctorJSON is the JSON document of `doctor --json`: the checks the human
// form prints, in the same order. The JSON names are a contract.
type doctorJSON struct {
	// Blocking: at least one check is blocking, and the exit status is 1.
	Blocking bool              `json:"blocking"`
	Checks   []doctorCheckJSON `json:"checks"`
}

// doctorCheckJSON is one prerequisite check. Status is OK, warning or
// blocking.
type doctorCheckJSON struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	FixCommand string `json:"fixCommand,omitempty"`
}

// doctorChecks runs every prerequisite check from the working directory.
func doctorChecks(cmd *cobra.Command, deps Deps) ([]prereq.PrereqCheck, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("doctor: resolving working directory: %w", err)
	}
	checker, err := deps.NewChecker(dir)
	if err != nil {
		return nil, fmt.Errorf("doctor: %w", err)
	}
	checks, err := checker.Check(cmd.Context())
	if err != nil {
		return nil, fmt.Errorf("doctor: %w", err)
	}
	return checks, nil
}

// runDoctorJSON is `doctor --json`: the checks as one JSON document, with the
// exit status of the human form. A failure to check is the document too.
func runDoctorJSON(cmd *cobra.Command, deps Deps) error {
	checks, err := doctorChecks(cmd, deps)
	if err != nil {
		return jsonFailure(cmd, err)
	}
	doc := doctorJSON{Checks: make([]doctorCheckJSON, len(checks))}
	for i, c := range checks {
		doc.Checks[i] = doctorCheckJSON{Name: c.Name, Status: string(c.Status), Detail: c.Detail, FixCommand: c.FixCommand}
		doc.Blocking = doc.Blocking || c.Status == prereq.StatusBlocking
	}
	if err := writeJSONDoc(cmd.OutOrStdout(), doc); err != nil {
		return fmt.Errorf("doctor: %w", err)
	}
	if doc.Blocking {
		// The document already says it: only the exit status is left.
		cmd.SilenceErrors = true
		return exitError{code: 1}
	}
	return nil
}
