// Command deploydeck is a TUI + CLI that guides Salesforce commit promotion
// through Git cherry-picks: prerequisite check, commit discovery, selection,
// target/sandbox selection, promotion branch creation and controlled
// cherry-pick with post-pick verification.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/ai"
	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/prereq"
	"github.com/malavolta/DeployDeck/internal/profileguard"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
	"github.com/malavolta/DeployDeck/internal/secret"
	"github.com/malavolta/DeployDeck/internal/update"
	"github.com/malavolta/DeployDeck/internal/version"
)

// githubAPIBaseURL is the production GitHub API root newCheckUpdate
// queries for the latest release tag.
const githubAPIBaseURL = "https://api.github.com"

// Deps carries the constructed application dependencies injected into the
// Cobra command tree.
type Deps struct {
	// NewChecker builds a prereq.Checker rooted at dir. main() wires real
	// OS-backed dependencies (NewOSRunner, config.Load, a real
	// ProcessProber); tests inject fakes without changing this signature.
	NewChecker func(dir string) (*prereq.Checker, error)
	// RunTUI launches the Bubble Tea promotion flow rooted at dir. main()
	// wires the real program; tests inject a fake to assert routing without
	// launching a terminal program.
	RunTUI func(dir string) error
	// Jira returns the collaborators of the `jira` commands and of the Jira
	// part of `release status` (credential store, environment, HTTP client,
	// terminal). main() wires defaultJiraDeps; tests inject fakes. Nil makes
	// every jira command fail, and `release status` report Jira as
	// unavailable, instead of reaching for the real credential store.
	Jira func() jiraDeps
	// AgentDeps composes the app.Deps the non-interactive commands (`plan`,
	// `promote`, `resume`, `delta`, `validate`) run the flow with, rooted at dir, and a cleanup to call when
	// the command ends. main() wires defaultAgentDeps; tests swap out what a
	// test machine lacks. Nil makes those commands fail.
	AgentDeps func(dir string) (app.Deps, func(), error)
}

// newRootCmd builds the deploydeck Cobra root command and registers its
// subcommands. With no subcommand, the root launches the Bubble Tea TUI; the
// `doctor` subcommand remains for the CLI prerequisite check.
func newRootCmd(deps Deps) *cobra.Command {
	root := &cobra.Command{
		Use:          "deploydeck",
		Short:        "Guides Salesforce commit promotion through controlled Git cherry-picks",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("resolving working directory: %w", err)
			}
			if deps.RunTUI == nil {
				return errors.New("no TUI runner configured")
			}
			return deps.RunTUI(dir)
		},
	}

	root.AddCommand(newDoctorCmd(deps))
	root.AddCommand(newRunsCmd())
	root.AddCommand(newReleaseCmd(deps))
	root.AddCommand(newPRCmd())
	root.AddCommand(newJiraCmd(deps))
	root.AddCommand(newPlanCmd(deps))
	root.AddCommand(newPromoteCmd(deps))
	root.AddCommand(newResumeCmd(deps))
	root.AddCommand(newDeltaCmd(deps))
	root.AddCommand(newValidateCmd(deps))

	root.Version = version.String()

	return root
}

// newRunsCmd builds the `runs` command group managing the local run history
// under .deploydeck/runs/. It needs nothing from Deps — its subcommands
// compose config.Load + runs.NewWriter directly from the resolved cwd.
func newRunsCmd() *cobra.Command {
	runsCmd := &cobra.Command{
		Use:          "runs",
		Short:        "Manage the local run history under .deploydeck/runs/",
		SilenceUsage: true,
	}
	runsCmd.AddCommand(newRunsPruneCmd())
	runsCmd.AddCommand(newRunsListCmd())
	runsCmd.AddCommand(newRunsShowCmd())
	return runsCmd
}

// newRunsPruneCmd builds the `runs prune` subcommand (HU-013 run-retention:
// "aplicar politica de retencion configurable ... con comando deploydeck runs
// prune"). It resolves the working directory, loads the configured
// keepLast/keepDays bounds, and prunes only the runs outside BOTH conditions,
// printing what was removed. A load/prune failure returns a non-zero exit,
// mirroring newDoctorCmd's error path.
func newRunsPruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:          "prune",
		Short:        "Prune local runs outside the configured retention window",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("runs prune: resolving working directory: %w", err)
			}
			return runPrune(cmd.OutOrStdout(), dir)
		},
	}
}

// runPrune resolves dir's (gitRoot, projectDir, artifactsRoot) triple and
// prunes the local run history under artifactsRoot/.deploydeck/runs/,
// writing a summary of what was removed to w. It is the testable core of
// `deploydeck runs prune`: RunE only supplies the resolved working
// directory, and resolveRoots is called from that RAW cwd — same
// composition-root pattern as defaultChecker/defaultRunTUI (design.md's
// Resolution Sequence). Prune touches ONLY per-run directories enumerated
// by the writer — never arbitrary paths (runs package's threat-matrix
// guarantee).
func runPrune(w io.Writer, dir string) error {
	g := git.New(exec.NewOSRunner())
	r, cfg, err := resolveRoots(context.Background(), g, dir)
	if err != nil {
		return fmt.Errorf("runs prune: %w", err)
	}

	removed, err := runs.NewWriter(r.ArtifactsRoot).Prune(cfg.Runs.KeepLast, cfg.Runs.KeepDays, time.Now())
	if err != nil {
		return fmt.Errorf("runs prune: %w", err)
	}

	if len(removed) == 0 {
		fmt.Fprintln(w, "runs prune: nothing to prune (all runs are within the retention window)")
		return nil
	}
	fmt.Fprintf(w, "runs prune: removed %d run(s):\n", len(removed))
	for _, id := range removed {
		fmt.Fprintf(w, "  %s\n", id)
	}
	return nil
}

// errDoctorBlocked is returned by the doctor RunE when at least one
// PrereqCheck is blocking, giving `deploydeck doctor` a non-zero exit code
// distinct from the success case (HU-001: "deploydeck doctor CLI
// Subcommand").
var errDoctorBlocked = errors.New("doctor: one or more blocking prerequisites failed")

// newDoctorCmd builds the doctor subcommand, running every HU-001
// local-prerequisite check via deps.NewChecker and reporting the result.
func newDoctorCmd(deps Deps) *cobra.Command {
	var asJSON bool

	cmd := &cobra.Command{
		Use:          "doctor",
		Short:        "Checks local prerequisites for running deploydeck",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON {
				return runDoctorJSON(cmd, deps)
			}
			checks, err := doctorChecks(cmd, deps)
			if err != nil {
				return err
			}

			if renderPrereqChecks(cmd.OutOrStdout(), checks) {
				return errDoctorBlocked
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&asJSON, "json", false, "print the checks as one JSON document; the exit status is unchanged")

	return cmd
}

// renderPrereqChecks writes one line per check to w and reports whether any
// check is blocking.
func renderPrereqChecks(w io.Writer, checks []prereq.PrereqCheck) (blocking bool) {
	for _, c := range checks {
		fmt.Fprintf(w, "[%s] %s: %s\n", c.Status, c.Name, c.Detail)
		if c.FixCommand != "" {
			fmt.Fprintf(w, "    fix: %s\n", c.FixCommand)
		}
		if c.Status == prereq.StatusBlocking {
			blocking = true
		}
	}
	return blocking
}

// defaultChecker builds a prereq.Checker backed by real OS processes,
// resolving the (gitRoot, projectDir, artifactsRoot) triple from dir (the
// UNCHANGED func(dir string) signature — design.md ADR-5's
// cmd/deploydeck.Deps.NewChecker contract) before composing it via
// newChecker.
func defaultChecker(dir string) (*prereq.Checker, error) {
	g := git.New(exec.NewOSRunner())
	r, cfg, err := resolveRoots(context.Background(), g, dir)
	if err != nil {
		return nil, err
	}
	checker, err := newChecker(cfg, r)
	if err != nil {
		return nil, err
	}
	// Jira backs the informative, non-blocking Jira doctor check
	// (jira-auth, HU-022). Like AI it is wired ONLY when configured, so a
	// project without a `jira:` section holds no path to the operating
	// system's credential store.
	if cfg.Jira.Server != "" {
		checker.Jira = composeJiraConnect(os.Getenv, secret.NewKeyring(), nil)
	}
	return checker, nil
}

// composeAIClient builds the real internal/ai.Client backing Checker.AI/
// Deps.GenerateSummary when cfg.AI is enabled, else nil (design ADR-7:
// "main wires Deps.GenerateSummary and Checker.AI ONLY when
// cfg.AI.Enabled" — the same nil-degrades convention every other optional
// dep in this file follows). composeGenerateSummary calls this same helper
// so the ai.New(...) construction is defined once and shared by both call
// sites.
// aiHTTPClientTimeout backstops the AI HTTP client so no request is ever fully
// unbounded, even if a future call site forgets its own context deadline. The
// per-call contexts still govern normal operation (Doctor: doctorProbeTimeout;
// GenerateSummary: aiSuggestCmd's 15s); this is the outer safety net.
const aiHTTPClientTimeout = 30 * time.Second

func composeAIClient(cfg config.Config) ai.Client {
	if !cfg.AI.Enabled {
		return nil
	}
	return ai.New(cfg.AI.Endpoint, cfg.AI.Model, &http.Client{Timeout: aiHTTPClientTimeout})
}

// composeGenerateSummary builds the scalar app.Deps.GenerateSummary closure
// (design ADR-1) over composeAIClient's real internal/ai.Client. It is the
// real service wired into app.Deps.GenerateSummary; internal/app never
// imports net/http/internal/ai directly (boundary_test.go).
func composeGenerateSummary(cfg config.Config) func(ctx context.Context, ticket string, commitSubjects []string, componentSummary string) (title, description string, err error) {
	client := composeAIClient(cfg)
	if client == nil {
		return nil
	}
	return func(ctx context.Context, ticket string, commitSubjects []string, componentSummary string) (string, string, error) {
		result, err := client.GenerateSummary(ctx, ai.SummaryRequest{
			Ticket:           ticket,
			CommitSubjects:   commitSubjects,
			ComponentSummary: componentSummary,
		})
		return result.Title, result.Description, err
	}
}

// defaultRunTUI composes the real NewOSRunner-backed services and launches the
// Bubble Tea promotion flow. The interactive editor handoff (tea.ExecProcess)
// is built HERE — main may import os/exec, so internal/app never has to (it
// stays behind the service seam, enforced by internal/app/boundary_test.go).
func defaultRunTUI(dir string) error {
	runner := exec.NewOSRunner()
	g := git.New(runner)
	r, cfg, err := resolveRoots(context.Background(), g, dir)
	if err != nil {
		return err
	}

	// Cache dir failure leaves cacheDir "" so every check is live.
	cacheDir, _ := os.UserCacheDir()
	if cacheDir != "" {
		cacheDir = filepath.Join(cacheDir, "deploydeck")
	}
	exe := resolveExePath()
	uw := composeUpdate(githubAPIBaseURL, cacheDir, version.Version, exe, runtime.GOOS, os.Getenv, osexec.LookPath)

	// The terminal-only collaborators are added to the flow's own.
	deps := composeAppDeps(runner, g, cfg, r)
	deps.Edit = editHandoff
	deps.CheckUpdate = uw.CheckUpdate
	deps.CanUpgrade = uw.CanUpgrade
	deps.ReleasesURL = update.ReleasesURL

	program := tea.NewProgram(app.New(deps))
	final, err := program.Run()
	if err != nil {
		return err
	}
	postRun(final, uw.Method, runtime.GOOS, os.Stdout, os.Stderr, runInherited)
	return nil
}

// composeAppDeps builds the services the promotion flow runs with, shared by
// the TUI and the non-interactive commands so both drive the same flow. What
// only a terminal session uses (editor handoff, update check) is added by
// defaultRunTUI.
func composeAppDeps(runner exec.Runner, g *git.Service, cfg config.Config, r roots) app.Deps {
	return app.Deps{
		Git:          g,
		SF:           salesforce.New(runner),
		Delta:        delta.New(runner),
		Analyzer:     analyzer.New(runner),
		ProfileGuard: profileguard.New(),
		GH:           github.New(runner),
		// Runs binds to the ARTIFACTS root — .deploydeck/ must never
		// relocate for an existing install (design.md ADR-2).
		Runs:   runs.NewWriter(r.ArtifactsRoot),
		Config: cfg,
		// GitRoot/ProjectDir/ArtifactsRoot are set explicitly; Dir is left
		// unset (design.md ADR-3 — Dir is only the test-literal
		// compatibility base, never set by production).
		GitRoot:       r.GitRoot,
		ProjectDir:    r.ProjectDir,
		ArtifactsRoot: r.ArtifactsRoot,
		// NewChecker is a ZERO-ARG closure over the already-resolved
		// (cfg, r) pair (design.md ADR-5): internal/app must not choose —
		// or re-choose — a directory itself.
		NewChecker: func() (*prereq.Checker, error) { return newChecker(cfg, r) },
		// GenerateSummary backs the optional ai-pr-summary suggestion
		// affordance; nil (composeGenerateSummary's degrade) when cfg.AI is
		// disabled/absent.
		GenerateSummary: composeGenerateSummary(cfg),
		// Now is left nil: production uses the real time.Now clock.
	}
}

// decideUpdate is the pure decision newCheckUpdate delegates to: a fetch error
// degrades silently (Silent Skip on Check Failure), otherwise update.HasNewer
// compares current against latest (no-nag on "dev" or a malformed tag).
func decideUpdate(current, latest string, fetchErr error) (bool, string, error) {
	if fetchErr != nil {
		return false, "", fetchErr
	}
	return update.HasNewer(current, latest), latest, nil
}

// editHandoff returns a tea.Cmd that suspends the TUI and opens $EDITOR on
// path for manual conflict resolution (the mockup's `e` affordance). It is the
// ONLY sanctioned use of tea.ExecProcess — an interactive editor handoff,
// never a git/sf command — and lives in main so internal/app stays exec-free.
func editHandoff(path string) tea.Cmd {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	return tea.ExecProcess(osexec.Command(editor, path), func(error) tea.Msg { return nil })
}

// exitCodeFor maps newRootCmd(...).Execute()'s returned error to the
// process exit code: an exitError (pr-provenance's `pr verify` RunE wrapper)
// propagates its OWN code verbatim, so runPRVerify's distinct outcomes
// (0-4) are never collapsed into the generic failure code 1 — every other
// non-nil error keeps the pre-existing exit 1, and nil keeps exit 0.
func exitCodeFor(err error) int {
	if err == nil {
		return 0
	}
	var ee exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return 1
}

// execute runs root with the command line args. With --json on it, a flag
// cobra itself refuses is reported the --json way too: a program that asked
// for JSON reads its failures on standard output. Cobra hands a flag error
// over without the command line, so whether --json was asked for is read
// from args here.
func execute(ctx context.Context, root *cobra.Command, args []string) error {
	root.SetArgs(args)
	if wantsJSON(args) {
		root.SetFlagErrorFunc(jsonFlagError)
		jsonArgErrors(root)
	}
	return root.ExecuteContext(ctx)
}

func main() {
	deps := Deps{
		NewChecker: defaultChecker,
		RunTUI:     defaultRunTUI,
		Jira:       defaultJiraDeps,
		AgentDeps:  defaultAgentDeps,
	}

	err := execute(context.Background(), newRootCmd(deps), os.Args[1:])
	code := exitCodeFor(err)
	if code != 0 {
		// exitError's own message was already written to stdout by
		// runPRVerify; only the generic failure path still prints the raw
		// error to stderr, exactly as before this pr-provenance addition.
		var ee exitError
		if !errors.As(err, &ee) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(code)
	}
}
