package prereq

import (
	"time"

	"github.com/malavolta/DeployDeck/internal/ai"
	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/github"
	"github.com/malavolta/DeployDeck/internal/jira"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// Status is the outcome of one PrereqCheck.
type Status string

const (
	StatusOK       Status = "OK"
	StatusWarning  Status = "warning"
	StatusBlocking Status = "blocking"
)

// PrereqCheck reports the outcome of one local-prerequisite check: HU-001
// AC ("Status = OK/warning/blocking, Detail, FixCommand").
type PrereqCheck struct {
	Name       string
	Status     Status
	Detail     string
	FixCommand string
}

// Checker runs HU-001 local-prerequisite checks composing git.Service,
// salesforce.Client and config.Config. It is reused by both the TUI and the
// `deploydeck doctor` CLI subcommand so their results never drift.
type Checker struct {
	// GitRoot MUST be the resolved repository root (directory-resolution
	// design.md ADR-4): repository/working-tree/hooks/gpgsign checks run
	// against it, and the gitignore FALLBACK read consumes it directly
	// instead of re-resolving it via c.Git.RepoRoot.
	GitRoot string

	// ArtifactsRoot is where .deploydeck/ actually lives — the gitignore
	// check's PRIMARY probe and its AddGitignoreEntry fix target (ADR-2:
	// .deploydeck/ must never relocate for an existing install).
	ArtifactsRoot string

	// ProjectDir is the SFDX project root (holds sfdx-project.json and
	// code-analyzer.yml). When empty, CheckCodeAnalyzer falls back to GitRoot.
	ProjectDir string

	Git *git.Service
	SF  salesforce.Client

	// Config MUST have been produced by config.Load, i.e. applyDefaults has
	// already run (config-validation-wiring ADR-6). CheckConfig calls
	// Config.Validate(), whose pollIntervalSeconds/pollTimeoutSeconds rules
	// reject the ZERO value — and omitting both keys is the normal way to
	// author deploydeck.yaml, so an un-defaulted Config fails spuriously on
	// EVERY real config (verified by execution against three of them).
	// Never assign a bare config.Config{} literal here outside a test that
	// intends the block.
	Config config.Config

	// ConfigPath is the absolute path of the deploydeck.yaml Config was
	// loaded from, used only to build CheckConfig's FixCommand
	// (config-validation-wiring ADR-3). config.Locate searches UPWARD, so a
	// bare filename would be ambiguous in a nested layout. The zero value
	// degrades to config.FileName — never an empty path, never a panic.
	ConfigPath string

	// Lock is the single-instance lock to acquire as part of Check(). A nil
	// Lock skips lock acquisition entirely (useful for tests/dry runs of
	// the other checks).
	Lock *Lock

	// GH is the gh CLI client backing the informative, non-blocking gh
	// availability/auth doctor check (HU-014, CheckGH). A nil GH — every
	// Checker built before HU-014, and every existing checker test that
	// never sets it — skips CheckGH entirely, reporting OK.
	GH github.Client

	// GHTimeout bounds the gh auth probe. Zero means defaultGHTimeout (5s).
	GHTimeout time.Duration

	// AI is the local-model client backing the informative, non-blocking
	// AI endpoint/model availability doctor check (ai-pr-summary,
	// CheckAI). A nil AI — every Checker built before this slice, and
	// every existing checker test that never sets it — skips CheckAI
	// entirely, reporting OK.
	AI ai.Client

	// Jira backs the informative, non-blocking Jira doctor check (jira-auth,
	// HU-022, CheckJira). Given the configured `jira:` section it resolves
	// the credentials and returns a session for them plus where they came
	// from; a nil session with a nil error means "there are no credentials".
	// It is injected (cmd/deploydeck wires credential resolution and the
	// REST client) so this package never reaches the operating system's
	// credential store itself, and it is only called when jira.server is
	// configured. A nil Jira — every Checker built before this slice —
	// skips CheckJira, reporting OK.
	Jira func(cfg config.JiraConfig) (JiraSession, jira.Source, error)
}
