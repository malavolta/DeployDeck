// Package config loads, validates and queries deploydeck.yaml, the per-repo
// configuration for branches, Salesforce sandboxes, ticket patterns, the
// promotion-branch naming format and minimum tool versions.
package config

// DefaultBranchFormat is applied when branchFormat is omitted from
// deploydeck.yaml. It is rendered (Phase 9, internal/git) via a literal
// strings.NewReplacer token substitution, never Go text/template.
const DefaultBranchFormat = "deploy/{{ticket}}-to-{{target}}"

// DefaultRunsKeepLast/DefaultRunsKeepDays are applied when the runs section
// (or its fields) are omitted from deploydeck.yaml.
const (
	DefaultRunsKeepLast = 30
	DefaultRunsKeepDays = 90
)

// DefaultPollIntervalSeconds/DefaultPollTimeoutSeconds are applied when
// pollIntervalSeconds/pollTimeoutSeconds are omitted (or zero) from
// deploydeck.yaml. They drive HU-011's Salesforce deploy-report polling
// loop (internal/app's ValidationPolling state): how often a tea.Tick
// re-polls, and the hard deadline after which a still-in-progress
// validation is treated as failed (timeout).
const (
	DefaultPollIntervalSeconds = 10
	DefaultPollTimeoutSeconds  = 3600
)

// DefaultDeltaOutputDir is applied when delta.outputDir is omitted. It is
// the BASE directory HU-007's delta artifacts are written under; the final
// per-run directory (<base>/<ticket>-to-<target>) is composed by the
// caller (internal/app), not by this package.
const DefaultDeltaOutputDir = ".deploydeck/manifest/delta"

// AllowedBranchFormatTokens are the only "{{...}}" substitution tokens
// permitted in branchFormat. Validate (this package) and the Phase 9
// branch-name renderer (internal/git) both check against this exact list so
// the two agree by construction — rendering is a literal
// strings.NewReplacer substitution, never Go text/template (which would
// fail parsing "{{ticket}}" as a function node).
var AllowedBranchFormatTokens = []string{"{{ticket}}", "{{target}}"}

// SandboxConfig associates a branch (or a glob like "Release/*") with a
// Salesforce sandbox alias and the deploy test level to use against it.
type SandboxConfig struct {
	Alias     string `yaml:"alias"`
	TestLevel string `yaml:"testLevel"`
}

// RunsConfig controls local run-history retention under .deploydeck/runs.
type RunsConfig struct {
	KeepLast int `yaml:"keepLast"`
	KeepDays int `yaml:"keepDays"`
}

// DeltaConfig configures HU-007's sgd-backed delta generation: the base
// output directory delta artifacts are written under, which source
// directories `sf sgd source delta` scans (each becomes a repeated
// --source-dir flag), and optional gitignore-style files passed through as
// sgd's --ignore-file/--ignore-destructive-file.
type DeltaConfig struct {
	OutputDir             string   `yaml:"outputDir"`
	SourceDirs            []string `yaml:"sourceDirs"`
	IgnoreFile            string   `yaml:"ignoreFile"`
	IgnoreDestructiveFile string   `yaml:"ignoreDestructiveFile"`
}

// QuickDeployConfig gates HU-015's opt-in Salesforce quick deploy
// execution. Both fields default to false (the zero value) — suggest-only
// and production-blocked — which is already the safe default, so Load
// applies no defaulting entry for this section (design.md ADR-3).
type QuickDeployConfig struct {
	// AllowExecution enables quick deploy EXECUTION at all; false (default)
	// means DeployDeck only ever displays the suggested command.
	AllowExecution bool `yaml:"allowExecution"`
	// AllowProduction permits quick deploy execution against a production
	// target; false (default) blocks it regardless of AllowExecution.
	AllowProduction bool `yaml:"allowProduction"`
}

// AIConfig gates the optional local-model PR title/description suggestion
// (ai-pr-summary, closing HU-014's deferred "Idea Futura"). Zero-value-safe
// like QuickDeployConfig: the zero value (Enabled=false, empty
// Endpoint/Model) IS the safe "feature off" default, so Load applies no
// defaulting entry for this section — an entirely omitted `ai:` block is
// exactly as valid as an explicit `enabled: false`.
type AIConfig struct {
	// Endpoint is the local, HTTP-reachable, OpenAI-compatible model
	// server root (e.g. "http://localhost:11434" for Ollama). Required
	// when Enabled is true.
	Endpoint string `yaml:"endpoint"`
	// Model is the configured model name/tag (e.g. "qwen2.5-coder:3b").
	// Required when Enabled is true.
	Model string `yaml:"model"`
	// Enabled turns the AI-suggestion affordance and CheckAI doctor check
	// on; false (default) means neither is wired at all (main.go leaves
	// Deps.GenerateSummary and Checker.AI nil).
	Enabled bool `yaml:"enabled"`
}

// GateConfig is one per-environment deploy-gate entry (deploy-gate spec:
// "Per-Environment Gate Configuration"): a governance check DeployDeck
// evaluates locally, after the typed strong confirmation and before quick
// deploy actually runs. Zero-value-safe and default-off — an entry that is
// absent, or present with Enabled==false, means the target deploys exactly
// as the quick-deploy capability already describes.
//
// MinApprovals and the three Require* fields are *int/*bool so Load can
// distinguish "omitted" (nil) from an explicit value: MinApprovals==nil
// resolves to 1 elsewhere (design's "MinApprovals default" decision); each
// Require* toggle defaults to ON when omitted (nil) and is OFF only on an
// explicit `false` — a plain bool's zero value could never mean "on".
// Approval itself is NEVER toggleable: it always applies once Enabled.
type GateConfig struct {
	Enabled   bool     `yaml:"enabled"`
	Approvers []string `yaml:"approvers"`
	// MinApprovals nil/omitted resolves to 1; Validate rejects an explicit
	// value < 1 on an enabled gate.
	MinApprovals *int `yaml:"minApprovals"`
	// RequireResolvedThreads/RequireValidationComment/RequireSignature: nil
	// (omitted) means the condition is evaluated (ON) whenever the gate is
	// Enabled; an explicit `false` turns that ONE condition off.
	RequireResolvedThreads   *bool `yaml:"requireResolvedThreads"`
	RequireValidationComment *bool `yaml:"requireValidationComment"`
	RequireSignature         *bool `yaml:"requireSignature"`
}

// Config is the parsed, defaulted deploydeck.yaml.
type Config struct {
	// Branches maps a logical environment name (e.g. "integration", "uat",
	// "production") to the Git branch that represents it.
	Branches map[string]string `yaml:"branches"`

	// Sandboxes maps a branch name or glob (e.g. "Release/*") to the
	// Salesforce sandbox it deploys to. See SandboxFor.
	Sandboxes map[string]SandboxConfig `yaml:"sandboxes"`

	// TicketPatterns are regexes used to recognize ticket identifiers in
	// commit messages/branch names.
	TicketPatterns []string `yaml:"ticketPatterns"`

	// BranchFormat is the promotion-branch naming template. See
	// AllowedBranchFormatTokens.
	BranchFormat string `yaml:"branchFormat"`

	// MinVersions maps a tool name (git, sf, sfdx-git-delta) to the minimum
	// version required by prereq checks.
	MinVersions map[string]string `yaml:"minVersions"`

	// Runs controls local run-history retention.
	Runs RunsConfig `yaml:"runs"`

	// Delta configures HU-007's sgd-backed delta generation.
	Delta DeltaConfig `yaml:"delta"`

	// CodeAnalyzer configures differential Salesforce Code Analyzer
	// (`sf code-analyzer run`) validation between PackageReview and
	// QueueReview. Optional; Load defaults Enabled and FailOnIncrease to true
	// and ConfigFile to DefaultCodeAnalyzerConfigFile.
	CodeAnalyzer CodeAnalyzerConfig `yaml:"codeAnalyzer"`

	// ProfileGuard configures warning-only detection of permission changes in
	// Salesforce profile files (*.profile-meta.xml) between origin/<target>
	// and HEAD. Optional; Load defaults Enabled to true.
	ProfileGuard ProfileGuardConfig `yaml:"profileGuard"`

	// PollIntervalSeconds/PollTimeoutSeconds control HU-011's Salesforce
	// deploy-report polling loop: how often (seconds) to poll, and the
	// hard timeout (seconds) after which a still-in-progress validation is
	// treated as failed. See DefaultPollIntervalSeconds/
	// DefaultPollTimeoutSeconds for the values applied when omitted.
	PollIntervalSeconds int `yaml:"pollIntervalSeconds"`
	PollTimeoutSeconds  int `yaml:"pollTimeoutSeconds"`

	// QuickDeploy gates HU-015's opt-in Salesforce quick deploy execution.
	// Both fields zero-value-safe (false); see QuickDeployConfig.
	QuickDeploy QuickDeployConfig `yaml:"quickDeploy"`

	// AI gates the optional local-model PR title/description suggestion.
	// Zero-value-safe (Enabled=false); see AIConfig.
	AI AIConfig `yaml:"ai"`

	// Release configures the read-only release board (HU-021). Optional
	// and zero-value-safe: deliberately NOT defaulted in applyDefaults, so
	// an omitted section stays the zero value — read the effective values
	// through ReleaseEnvironments/ReleaseBranchPattern/
	// ReleaseCandidateRequires. See ReleaseConfig.
	Release ReleaseConfig `yaml:"release"`
	// Jira points DeployDeck at a Jira Cloud site. Zero-value-safe (an
	// omitted section means "not configured"); never holds credentials.
	// See JiraConfig.
	Jira JiraConfig `yaml:"jira"`

	// Automation decides whether the promotion flow advances on its own
	// after the plan is confirmed. Load defaults it to auto; see
	// AutomationConfig and AutomationFor.
	Automation AutomationConfig `yaml:"automation"`

	// Gates maps a branch name or glob (e.g. "Release/*") to a per-
	// environment deploy-gate entry — mirrors Sandboxes' own keying
	// convention (see GateFor). An entirely omitted section, or every entry
	// left Enabled==false, is zero-value-safe: no target is gated (deploy-
	// gate spec: "default-off and zero-value-safe").
	Gates map[string]GateConfig `yaml:"gates"`

	// ProjectDir is the SFDX project's location RELATIVE TO THE GIT ROOT
	// (e.g. "up_saln0001_giss_salesforce"), not relative to the directory
	// deploydeck.yaml was found in. Empty (the default, and every existing
	// install's implicit value) means "the directory deploydeck.yaml was
	// found in IS the SFDX project root" — today's behavior, unchanged
	// (directory-resolution spec: "projectDir Configuration Key"). See
	// ProjectRoot for how this resolves, and validateProjectDir for the
	// absolute/".." rejection applied on that resolution path. Deliberately
	// NOT defaulted in applyDefaults: an empty value already carries its
	// own meaning, so there is nothing to default it TO.
	ProjectDir string `yaml:"projectDir"`
}
