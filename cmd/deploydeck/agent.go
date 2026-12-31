package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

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
	line("Mode", out.Mode)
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
	line("Requires", strings.Join(out.Requires, ", "))
	list("Conflicts", bulleted(out.ConflictedFiles))
	line("Package", out.PackageXMLPath)
	line("Destructive", out.DestructiveChangesPath)
	if p := out.Package; p != nil {
		list("Types", packageTypeLines(p.Types))
		list("Destructive types", packageTypeLines(p.DestructiveTypes))
		line("Sensitive", strings.Join(p.SensitiveTypes, ", "))
		list("Outside source dirs", bulleted(p.OutsideSourceDirs))
		if p.Empty {
			line("Empty", "yes")
		}
	}
	if out.Validation != nil {
		renderValidation(w, *out.Validation)
	}
	if ca := out.CodeAnalyzer; ca != nil && len(ca.Increased) > 0 {
		items := make([]string, 0, len(ca.Increased))
		for _, d := range ca.Increased {
			items = append(items, fmt.Sprintf("%s · %s (%s): %d → %d (+%d)", d.File, d.Rule, d.Engine, d.Before, d.After, d.Delta))
		}
		list("Code Analyzer", bulleted(items))
	}
	if ca := out.CodeAnalyzer; ca != nil && len(ca.Violations) > 0 {
		items := make([]string, 0, len(ca.Violations))
		for _, v := range ca.Violations {
			items = append(items, fmt.Sprintf("%s:%d · [sev %d] %s · %s", v.File, v.Line, v.Severity, v.Rule, v.Message))
		}
		list("Violations", bulleted(items))
	}
	if pg := out.ProfileGuard; pg != nil && len(pg.Changes) > 0 {
		items := make([]string, 0, len(pg.Changes))
		for _, ch := range pg.Changes {
			items = append(items, fmt.Sprintf("%s · %s · %s: %s (%s)", ch.File, ch.Category, ch.Name, ch.Kind, ch.Detail))
		}
		list("Profile Guard", bulleted(items))
	}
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

func packageTypeLines(types []app.OutcomePackageType) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = fmt.Sprintf("%s  %d", t.Name, t.Members)
	}
	return out
}

// renderValidation writes a validation result in the layout of
// renderOutcome: the verdict, the counters and one line per failure.
func renderValidation(w io.Writer, v app.ValidationSummary) {
	result := v.Status
	if v.Summary != "" {
		result += ": " + v.Summary
	}
	if v.TimedOut {
		result += " (timed out)"
	}
	fmt.Fprintf(w, "%-8s %s\n", "Result:", result)
	if v.Hint != "" {
		fmt.Fprintf(w, "%-8s %s\n", "Hint:", v.Hint)
	}
	fmt.Fprintf(w, "Components: %d/%d (errors: %d)\n", v.ComponentsDeployed, v.ComponentsTotal, v.ComponentErrors)
	fmt.Fprintf(w, "%-8s %d/%d (errors: %d)\n", "Tests:", v.TestsCompleted, v.TestsTotal, v.TestErrors)

	section := func(label string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(w, "%s:\n", label)
		for _, l := range lines {
			fmt.Fprintf(w, "  - %s\n", l)
		}
	}
	var components, tests, coverage []string
	for _, f := range v.ComponentFailures {
		l := fmt.Sprintf("%s (%s): %s", f.Component, f.Type, f.Message)
		if f.ProblemType == "Warning" {
			l = "warning: " + l
		}
		if f.File != "" {
			l += " " + f.File
			if f.Line > 0 {
				l += fmt.Sprintf(":%d", f.Line)
				if f.Column > 0 {
					l += fmt.Sprintf(":%d", f.Column)
				}
			}
		}
		components = append(components, l)
	}
	for _, f := range v.TestFailures {
		tests = append(tests, fmt.Sprintf("%s.%s: %s", f.Class, f.Method, f.Message))
	}
	for _, c := range v.CoverageWarnings {
		if c.Name != "" {
			coverage = append(coverage, fmt.Sprintf("[%s] %s", c.Name, c.Message))
		} else {
			coverage = append(coverage, c.Message)
		}
	}
	section("Component failures", components)
	section("Test failures", tests)
	section("Coverage", coverage)
	if v.ErrorMessage != "" {
		msg := v.ErrorMessage
		if v.ErrorStatusCode != "" {
			msg = "(" + v.ErrorStatusCode + ") " + msg
		}
		fmt.Fprintf(w, "Org error: %s\n", msg)
	}
}

// writeJSONDoc writes v as the one JSON document of a --json command.
func writeJSONDoc(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("writing the result: %w", err)
	}
	return nil
}

// jsonError is the JSON document of a read-only command that failed.
type jsonError struct {
	Error string `json:"error"`
}

// jsonFailure reports err the --json way for the commands that do not print
// an app.Outcome: the error is the document on standard output, nothing goes
// to standard error, and the exit status is 1.
func jsonFailure(cmd *cobra.Command, err error) error {
	// The document is the report: neither cobra nor main prints it again.
	cmd.SilenceErrors = true
	if werr := writeJSONDoc(cmd.OutOrStdout(), jsonError{Error: err.Error()}); werr != nil {
		return werr
	}
	return exitError{code: 1}
}

// wantsJSON reports whether --json is given on the command line args. A
// "--json" after the "--" terminator is an argument, not the flag.
func wantsJSON(args []string) bool {
	on := false
	for _, a := range args {
		switch {
		case a == "--":
			return on
		case a == "--json":
			on = true
		case strings.HasPrefix(a, "--json="):
			v, err := strconv.ParseBool(strings.TrimPrefix(a, "--json="))
			on = err == nil && v
		}
	}
	return on
}

// outcomeCommands are the commands whose --json document is an app.Outcome.
var outcomeCommands = map[string]bool{"plan": true, "promote": true, "resume": true, "delta": true, "validate": true}

// jsonArgErrors makes cmd and every command under it report the arguments it
// refuses the way jsonFlagError reports a flag.
func jsonArgErrors(cmd *cobra.Command) {
	if validate := cmd.Args; validate != nil {
		cmd.Args = func(c *cobra.Command, args []string) error {
			if err := validate(c, args); err != nil {
				return jsonFlagError(c, err)
			}
			return nil
		}
	}
	for _, sub := range cmd.Commands() {
		jsonArgErrors(sub)
	}
}

// jsonFlagError reports a flag or argument error of cmd as the document its
// --json failures have: an error outcome, or the error alone.
func jsonFlagError(cmd *cobra.Command, err error) error {
	if !outcomeCommands[cmd.Name()] {
		return jsonFailure(cmd, err)
	}
	cmd.SilenceErrors = true
	if werr := writeJSONDoc(cmd.OutOrStdout(), app.Outcome{Status: app.StatusError, Error: err.Error()}); werr != nil {
		return werr
	}
	return exitError{code: 1}
}
