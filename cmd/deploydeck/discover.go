package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/exec"
	"github.com/malavolta/DeployDeck/internal/git"
)

// discoverArgs carries the flags of `discover`.
type discoverArgs struct {
	Ticket string
	Target string
	Source string
	JSON   bool
}

// discoverResult is the JSON document of `discover --json`. The JSON names are
// a contract: editors and agents parse them.
type discoverResult struct {
	GitRoot           string           `json:"gitRoot"`
	ProjectDir        string           `json:"projectDir"`
	ArtifactsRoot     string           `json:"artifactsRoot"`
	ConfigDir         string           `json:"configDir"`
	ConfigPath        string           `json:"configPath"`
	CurrentBranch     string           `json:"currentBranch,omitempty"`
	SuggestedTicket   string           `json:"suggestedTicket,omitempty"`
	Ticket            string           `json:"ticket,omitempty"`
	Target            string           `json:"target,omitempty"`
	SourceBranch      string           `json:"sourceBranch,omitempty"`
	CandidateBranches []discoverBranch `json:"candidateBranches"`
	Targets           []discoverTarget `json:"targets"`
	Commits           []discoverCommit `json:"commits"`
	Warnings          []string         `json:"warnings"`
}

// discoverBranch is one candidate source branch.
type discoverBranch struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
}

// discoverTarget is one configured destination environment/branch.
type discoverTarget struct {
	Environment     string `json:"environment"`
	Branch          string `json:"branch"`
	Org             string `json:"org,omitempty"`
	TestLevel       string `json:"testLevel,omitempty"`
	SandboxResolved bool   `json:"sandboxResolved"`
	Auto            bool   `json:"auto"`
}

// discoverCommit is one candidate commit for the promotion form.
type discoverCommit struct {
	SHA            string `json:"sha"`
	ShortSHA       string `json:"shortSha,omitempty"`
	Subject        string `json:"subject,omitempty"`
	Author         string `json:"author,omitempty"`
	Date           string `json:"date,omitempty"`
	Merge          bool   `json:"merge"`
	AlreadyApplied bool   `json:"alreadyApplied"`
	Selectable     bool   `json:"selectable"`
	Equivalence    string `json:"equivalence,omitempty"`
}

// newDiscoverCmd builds the read-only `discover` command: resolves roots and
// deploydeck.yaml, suggests the ticket from the current branch, lists
// configured targets, resolves candidate source branches, and returns
// candidate commits.
func newDiscoverCmd() *cobra.Command {
	var args discoverArgs

	cmd := &cobra.Command{
		Use:   "discover",
		Short: "Discover roots, ticket, target environments, source branch and candidate commits",
		Long: "Resolves the repository roots and deploydeck.yaml, suggests the ticket from the\n" +
			"current branch, lists configured target branches/environments, resolves candidate\n" +
			"source branches, and lists candidate commits. Read-only: no fetch, no lock, no\n" +
			"branch or run changes.\n\n" +
			"With --json the result, errors included, is one JSON document on standard output.\n" +
			"Exit status: 0, or 1 on error.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runReadOnly(cmd, args.JSON, func(dir string) (any, func(io.Writer), error) {
				res, err := discoverData(cmd.Context(), dir, args)
				if err != nil {
					return nil, nil, fmt.Errorf("discover: %w", err)
				}
				return res, func(w io.Writer) { renderDiscover(w, res) }, nil
			})
		},
	}

	cmd.Flags().StringVar(&args.Ticket, "ticket", "", "ticket to search for (defaults to the ticket parsed from the current branch)")
	cmd.Flags().StringVar(&args.Target, "target", "", "target branch for default-source suggestion and commit classification")
	cmd.Flags().StringVar(&args.Source, "source", "", "source branch override for commit classification")
	cmd.Flags().BoolVar(&args.JSON, "json", false, "print the result as JSON")

	return cmd
}

func discoverData(ctx context.Context, dir string, args discoverArgs) (discoverResult, error) {
	g := git.New(exec.NewOSRunner())
	r, cfg, err := resolveRoots(ctx, g, dir)
	if err != nil {
		return discoverResult{}, err
	}
	return buildDiscoverResult(ctx, g, r, cfg, args)
}

func buildDiscoverResult(ctx context.Context, g *git.Service, r roots, cfg config.Config, args discoverArgs) (discoverResult, error) {
	res := discoverResult{
		GitRoot:           r.GitRoot,
		ProjectDir:        r.ProjectDir,
		ArtifactsRoot:     r.ArtifactsRoot,
		ConfigDir:         r.ConfigDir,
		ConfigPath:        filepath.Join(r.ConfigDir, config.FileName),
		Target:            strings.TrimSpace(args.Target),
		CandidateBranches: []discoverBranch{},
		Targets:           []discoverTarget{},
		Commits:           []discoverCommit{},
		Warnings:          []string{},
	}

	if branch, err := g.CurrentBranch(ctx, r.GitRoot); err == nil {
		res.CurrentBranch = branch
		res.SuggestedTicket = git.TicketFromBranch(branch, cfg.TicketPatterns)
	}

	ticket := strings.TrimSpace(args.Ticket)
	if ticket == "" {
		ticket = res.SuggestedTicket
	}
	res.Ticket = ticket

	for _, d := range git.ListDestinations(cfg) {
		res.Targets = append(res.Targets, discoverTarget{
			Environment:     d.Environment,
			Branch:          d.Branch,
			Org:             d.Sandbox.Alias,
			TestLevel:       d.Sandbox.TestLevel,
			SandboxResolved: d.SandboxResolved,
			Auto:            cfg.AutomationFor(d.Branch).Auto,
		})
	}

	if ticket == "" {
		return res, nil
	}

	candidates, err := g.CandidateBranches(ctx, r.GitRoot, ticket, cfg)
	if err != nil {
		return discoverResult{}, err
	}
	for _, b := range candidates {
		res.CandidateBranches = append(res.CandidateBranches, discoverBranch{
			Name:   b.Name,
			Remote: b.Remote,
		})
	}

	source := strings.TrimSpace(args.Source)
	if source == "" && res.Target != "" {
		if suggested, ok := git.SuggestDefaultSource(candidates, cfg, res.Target); ok {
			source = suggested.Name
		}
	}
	if source == "" && len(candidates) == 1 {
		source = candidates[0].Name
	}
	res.SourceBranch = source

	if res.Target != "" && res.SourceBranch != "" {
		dr, err := g.Discover(ctx, r.GitRoot, git.DiscoverOptions{
			Ticket: ticket,
			Target: strings.TrimPrefix(res.Target, "origin/"),
			Source: strings.TrimPrefix(res.SourceBranch, "origin/"),
			Cfg:    cfg,
		})
		if err == nil {
			res.Warnings = append(res.Warnings, dr.Warnings...)
			for _, dc := range dr.OrderedCommits {
				res.Commits = append(res.Commits, discoverCommitFromDiscovered(dc))
			}
			return res, nil
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("range %s..%s unavailable: %v", res.Target, res.SourceBranch, err))
	}

	matched, err := g.SearchCommits(ctx, r.GitRoot, ticket)
	if err != nil {
		return discoverResult{}, err
	}
	for _, c := range matched {
		res.Commits = append(res.Commits, discoverCommitFromCommit(c))
	}
	if git.DeletedSourceBranchWarning(matched, candidates) {
		res.Warnings = append(res.Warnings, "deleted-source-branch")
	}

	return res, nil
}

func discoverCommitFromCommit(c git.Commit) discoverCommit {
	merge := c.IsMerge()
	return discoverCommit{
		SHA:            c.SHA,
		ShortSHA:       c.ShortSHA,
		Subject:        c.Subject,
		Author:         c.Author,
		Date:           formatCommitDate(c.Date),
		Merge:          merge,
		AlreadyApplied: false,
		Selectable:     !merge,
	}
}

func discoverCommitFromDiscovered(dc git.DiscoveredCommit) discoverCommit {
	return discoverCommit{
		SHA:            dc.SHA,
		ShortSHA:       dc.ShortSHA,
		Subject:        dc.Subject,
		Author:         dc.Author,
		Date:           formatCommitDate(dc.Date),
		Merge:          dc.Merge,
		AlreadyApplied: dc.AlreadyApplied(),
		Selectable:     dc.SelectableByDefault(),
		Equivalence:    equivalenceName(dc.Equivalence),
	}
}

func formatCommitDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func equivalenceName(s git.EquivalenceStatus) string {
	switch s {
	case git.AlreadyAppliedBySHA:
		return "sha"
	case git.EquivalentByCherry:
		return "cherry"
	case git.EquivalentByPatchID:
		return "patch_id"
	default:
		return "pending"
	}
}

func renderDiscover(w io.Writer, res discoverResult) {
	line := func(label, value string) {
		if value != "" {
			fmt.Fprintf(w, "%-16s %s\n", label+":", value)
		}
	}
	line("Git root", res.GitRoot)
	line("Project dir", res.ProjectDir)
	line("Config", res.ConfigPath)
	line("Current branch", res.CurrentBranch)
	line("Suggested ticket", res.SuggestedTicket)
	line("Ticket", res.Ticket)
	line("Target", res.Target)
	line("Source branch", res.SourceBranch)

	if len(res.Targets) > 0 {
		fmt.Fprintln(w, "Targets:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, t := range res.Targets {
			mode := "manual"
			if t.Auto {
				mode = "auto"
			}
			org := t.Org
			if org == "" {
				org = "-"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", t.Environment, t.Branch, org, mode)
		}
		_ = tw.Flush()
	}

	if len(res.CandidateBranches) > 0 {
		fmt.Fprintln(w, "Candidate branches:")
		for _, b := range res.CandidateBranches {
			fmt.Fprintf(w, "  %s\n", b.Name)
		}
	}

	if len(res.Commits) > 0 {
		fmt.Fprintln(w, "Commits:")
		for _, c := range res.Commits {
			short := c.ShortSHA
			if short == "" {
				short = c.SHA
			}
			fmt.Fprintf(w, "  %s  %s (%s, %s)\n", short, c.Subject, c.Author, c.Date)
		}
	}

	if len(res.Warnings) > 0 {
		fmt.Fprintln(w, "Warnings:")
		for _, warn := range res.Warnings {
			fmt.Fprintf(w, "  - %s\n", warn)
		}
	}
}
