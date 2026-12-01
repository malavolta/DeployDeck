package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/runs"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// `runs list` and `runs show`: the run history and the run detail of the
// TUI, read from .deploydeck/runs without touching it.

// modePromotion names a run of the full flow, whose record has no mode.
const modePromotion = "promotion"

// runView is one run as `runs list` and `runs show` print it. The JSON names
// are a contract: agents parse them.
type runView struct {
	ID     string `json:"id"`
	Ticket string `json:"ticket,omitempty"`
	Target string `json:"target,omitempty"`
	// Org is the alias of the org the run validates against.
	Org string `json:"org,omitempty"`
	// Mode is promotion, delta or validate.
	Mode string `json:"mode"`
	// Status is the validation job's last known status, as Salesforce names
	// it; Phase is the step of the flow the run reached.
	Status string `json:"status,omitempty"`
	Phase  string `json:"phase,omitempty"`
	// HoldPoint is the screen a held run waits on (app.Outcome's screen
	// names); `deploydeck resume` takes it from there.
	HoldPoint string    `json:"holdPoint,omitempty"`
	JobID     string    `json:"jobId,omitempty"`
	PRURL     string    `json:"prUrl,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// Auto: the run was launched with the automatic pilot.
	Auto bool `json:"auto"`

	// Only `runs show` fills the fields below.
	Commits []runCommit `json:"commits,omitempty"`
	// ReportPath is the latest persisted deploy report that can be read and
	// Report its summary.
	ReportPath string                 `json:"reportPath,omitempty"`
	Report     *app.ValidationSummary `json:"report,omitempty"`
}

// runCommit is one commit a run promotes.
type runCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject,omitempty"`
}

// runListView is the JSON document of `runs list`.
type runListView struct {
	Runs []runView `json:"runs"`
}

func newRunView(rec runs.Record) runView {
	mode := rec.Mode
	if mode == "" {
		mode = modePromotion
	}
	return runView{
		ID:        rec.RunID,
		Ticket:    rec.Ticket,
		Target:    rec.Target,
		Org:       rec.Alias,
		Mode:      mode,
		Status:    rec.Status,
		Phase:     rec.Phase,
		HoldPoint: rec.HoldPoint,
		JobID:     rec.JobID,
		PRURL:     rec.PRUrl,
		CreatedAt: rec.CreatedAt.UTC(),
		UpdatedAt: rec.UpdatedAt.UTC(),
		Auto:      rec.Auto,
	}
}

func (v runView) pilot() string {
	if v.Auto {
		return "auto"
	}
	return "manual"
}

// runsWriter opens the run store of the project dir belongs to, resolved
// like `runs prune` resolves it.
func runsWriter(dir string) (*runs.Writer, error) {
	g := git.New(exec.NewOSRunner())
	r, _, err := resolveRoots(context.Background(), g, dir)
	if err != nil {
		return nil, err
	}
	return runs.NewWriter(r.ArtifactsRoot), nil
}

func newRunsListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the local runs, newest first",
		Long: "Prints the runs under .deploydeck/runs/, newest first, as the interactive run\n" +
			"history shows them: id, mode (promotion, delta or validate), ticket, target, org\n" +
			"alias, validation status, phase, hold point, automatic or manual pilot, job id,\n" +
			"creation and update times and pull request. Read-only.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output:\n" +
			"{\"runs\": [...]}. Exit status: 0, or 1 on error.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runReadOnly(cmd, asJSON, func(dir string) (any, func(io.Writer), error) {
				views, err := listRuns(dir)
				if err != nil {
					return nil, nil, fmt.Errorf("runs list: %w", err)
				}
				return runListView{Runs: views}, func(w io.Writer) { renderRunList(w, views) }, nil
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

func newRunsShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show ID",
		Short: "Show one local run: its record, its commits and its latest report",
		Long: "Prints the run ID as the interactive run detail shows it: the fields of\n" +
			"`runs list`, the commits it promotes, and the summary and path of its latest\n" +
			"persisted deploy report (counts and failures). Read-only.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"Exit status: 0, or 1 on error (an unknown id included).",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runReadOnly(cmd, asJSON, func(dir string) (any, func(io.Writer), error) {
				view, err := showRun(dir, args[0])
				if err != nil {
					return nil, nil, fmt.Errorf("runs show: %w", err)
				}
				return view, func(w io.Writer) { renderRunDetail(w, view) }, nil
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

// listRuns reads every run of the store dir belongs to, newest first.
func listRuns(dir string) ([]runView, error) {
	w, err := runsWriter(dir)
	if err != nil {
		return nil, err
	}
	recs, err := w.List()
	if err != nil {
		return nil, err
	}
	views := make([]runView, len(recs))
	for i, rec := range recs {
		views[i] = newRunView(rec)
	}
	return views, nil
}

// showRun reads one run with its commits and its latest readable report.
func showRun(dir, id string) (runView, error) {
	// An id is one directory name under the runs root, never a path.
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		return runView{}, fmt.Errorf("%q is not a run id", id)
	}
	w, err := runsWriter(dir)
	if err != nil {
		return runView{}, err
	}
	rec, err := w.Load(id)
	if errors.Is(err, fs.ErrNotExist) {
		return runView{}, fmt.Errorf("run %q not found", id)
	}
	if err != nil {
		return runView{}, err
	}

	view := newRunView(rec)
	for i, sha := range rec.Commits {
		c := runCommit{SHA: sha}
		if i < len(rec.CommitSubjects) {
			c.Subject = rec.CommitSubjects[i]
		}
		view.Commits = append(view.Commits, c)
	}
	// The same read the run detail does: the newest report that parses.
	var parsed salesforce.DeployReport
	file, _, err := w.LatestReport(id, func(raw []byte) bool {
		r, perr := salesforce.ParseDeployReport(raw)
		if perr != nil {
			return false
		}
		parsed = r
		return true
	})
	if err == nil {
		summary := app.SummarizeReport(parsed)
		view.ReportPath, view.Report = file.Path, &summary
	}
	return view, nil
}

func renderRunList(w io.Writer, views []runView) {
	if len(views) == 0 {
		fmt.Fprintln(w, "No runs.")
		return
	}
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tMODE\tTICKET\tTARGET\tORG\tSTATUS\tPHASE\tHOLD\tPILOT\tJOB\tCREATED\tUPDATED\tPR")
	for _, v := range views {
		fmt.Fprintln(tw, strings.Join([]string{
			v.ID, v.Mode, dash(v.Ticket), dash(v.Target), dash(v.Org), dash(v.Status), dash(v.Phase), dash(v.HoldPoint),
			v.pilot(), dash(v.JobID), v.CreatedAt.Format(time.RFC3339), v.UpdatedAt.Format(time.RFC3339), dash(v.PRURL),
		}, "\t"))
	}
	_ = tw.Flush()
}

func renderRunDetail(w io.Writer, v runView) {
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "%-8s %s\n", label+":", value)
		}
	}
	line("Run", v.ID)
	line("Mode", v.Mode)
	line("Ticket", v.Ticket)
	line("Target", v.Target)
	line("Org", v.Org)
	line("Status", v.Status)
	line("Phase", v.Phase)
	line("Hold", v.HoldPoint)
	line("Job", v.JobID)
	line("PR", v.PRURL)
	line("Pilot", v.pilot())
	line("Created", v.CreatedAt.Format(time.RFC3339))
	line("Updated", v.UpdatedAt.Format(time.RFC3339))
	if len(v.Commits) > 0 {
		fmt.Fprintln(w, "Commits:")
		for i, c := range v.Commits {
			short := c.SHA
			if len(short) > 7 {
				short = short[:7]
			}
			fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("  %d. %s  %s", i+1, short, c.Subject), " "))
		}
	}
	line("Report", v.ReportPath)
	if v.Report != nil {
		renderValidation(w, *v.Report)
	}
}

// runReadOnly runs a read-only command from the working directory: build
// returns the result as a JSON document and as its human form. With asJSON
// the document, or the error as {"error": ...}, is all standard output gets.
func runReadOnly(cmd *cobra.Command, asJSON bool, build func(dir string) (doc any, human func(io.Writer), err error)) error {
	dir, err := os.Getwd()
	if err != nil {
		err = fmt.Errorf("resolving working directory: %w", err)
	}
	var doc any
	var human func(io.Writer)
	if err == nil {
		doc, human, err = build(dir)
	}
	switch {
	case err != nil && asJSON:
		return jsonFailure(cmd, err)
	case err != nil:
		return err
	case asJSON:
		return writeJSONDoc(cmd.OutOrStdout(), doc)
	}
	human(cmd.OutOrStdout())
	return nil
}
