package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/prereq"
)

// What the non-interactive commands share: how the flow's dependencies are
// composed for them and how its result is printed and turned into an exit
// status.

// defaultAgentDeps composes the same services as the TUI for a command that
// runs the flow without a terminal. The returned cleanup releases the
// instance lock the prerequisite check takes: the TUI holds it for as long
// as it is open, and a command that has ended must not look like one.
func defaultAgentDeps(dir string) (app.Deps, func(), error) {
	runner := exec.NewOSRunner()
	g := git.New(runner)
	r, cfg, err := resolveRoots(context.Background(), g, dir)
	if err != nil {
		return app.Deps{}, func() {}, err
	}
	deps := composeAppDeps(runner, g, cfg, r)

	// The check runs on the flow's own goroutine.
	var mu sync.Mutex
	var lock *prereq.Lock
	deps.NewChecker = func() (*prereq.Checker, error) {
		checker, err := newChecker(cfg, r)
		if err == nil {
			mu.Lock()
			lock = checker.Lock
			mu.Unlock()
		}
		return checker, err
	}
	cleanup := func() {
		mu.Lock()
		defer mu.Unlock()
		if lock != nil {
			// Release only removes a lock this process owns.
			_ = lock.Release()
		}
	}
	return deps, cleanup, nil
}

// emitOutcome prints out to w and returns the error that gives the process
// the outcome's exit status. With asJSON every outcome, errors included, is
// one JSON document on w. Without it an error outcome is returned as a
// plain error, which main prints to stderr like any other command's.
func emitOutcome(w io.Writer, command string, out app.Outcome, asJSON bool) error {
	code := out.ExitCode()
	switch {
	case asJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			return fmt.Errorf("%s: writing the result: %w", command, err)
		}
	case out.Status == app.StatusError:
		return fmt.Errorf("%s: %s", command, out.Error)
	default:
		renderOutcome(w, out)
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
}

// errNoAgentDeps is what a command built without its composition fails with.
var errNoAgentDeps = errors.New("no flow dependencies configured")

// leaveRun is the outcome of a command that ran or resumed a run and is about
// to exit: where the run stands and the branch the repository is left on. A
// run that ended is taken off its promotion branch first; one that waits
// keeps it checked out for the resume.
func leaveRun(ctx context.Context, m app.Model) app.Outcome {
	out := m.Outcome()
	out.Branch = m.LeaveRun(ctx)
	return out
}

// interruptedOutcome is the error outcome of a command whose run was cut
// short (an interrupt, or a flow that stopped moving). Whatever the run
// already did stays done, so the outcome names it.
func interruptedOutcome(ctx context.Context, m app.Model, err error) app.Outcome {
	at := m.Outcome()
	msg := err.Error()
	if ctx.Err() != nil {
		msg = "interrupted: " + msg
	}
	if at.RunID != "" {
		msg += " (run " + at.RunID + ")"
	}
	return app.Outcome{Status: app.StatusError, Ticket: at.Ticket, Target: at.Target, RunID: at.RunID, Error: msg}
}

// renderOutcome writes the human-readable form of out: one labelled line per
// field that has a value, lists indented under their label.
func renderOutcome(w io.Writer, out app.Outcome) {
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "%-8s %s\n", label+":", value)
		}
	}
	list := func(label string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(w, "%s:\n", label)
		for _, item := range items {
			fmt.Fprintf(w, "  %s\n", item)
		}
	}

	line("Status", out.Status)
	line("Ticket", out.Ticket)
	line("Target", out.Target)
	line("Org", out.Org)
	line("Branch", out.PromotionBranch)
	commits := make([]string, len(out.Commits))
	for i, c := range out.Commits {
		short := c.ShortSHA
		if short == "" {
			short = c.SHA
		}
		commits[i] = strings.TrimRight(fmt.Sprintf("%d. %s  %s", i+1, short, c.Subject), " ")
	}
	list("Commits", commits)
	list("Warnings", bulleted(out.Warnings))
	steps := make([]string, len(out.Steps))
	for i, s := range out.Steps {
		steps[i] = fmt.Sprintf("[%s] %s", s.Status, s.Label)
	}
	list("Steps", steps)
	line("Hold", out.HoldReason)
	line("Actions", strings.Join(out.AllowedActions, ", "))
	list("Conflicts", bulleted(out.ConflictedFiles))
	line("Run", out.RunID)
	line("Job", out.JobID)
	line("PR", out.PRURL)
	line("Compare", out.CompareURL)
	line("Report", out.ReportPath)
	line("HEAD", out.Branch)
	line("Error", out.Error)
}

func bulleted(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = "- " + item
	}
	return out
}
