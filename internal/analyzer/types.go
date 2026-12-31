// Package analyzer runs differential Salesforce Code Analyzer
// (`sf code-analyzer run`) checks comparing a promotion's target branch
// against HEAD via internal/exec.Runner (no shell).
package analyzer

// Violation is one Code Analyzer finding normalized relative to the SFDX
// project workspace.
type Violation struct {
	File     string `json:"file"`
	Engine   string `json:"engine"`
	Rule     string `json:"rule"`
	Severity int    `json:"severity"`
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Message  string `json:"message"`
}

// RuleKey groups violations by (file, engine, rule).
type RuleKey struct {
	File   string
	Engine string
	Rule   string
}

// RuleDelta reports a violation count increase for one (file, engine, rule).
type RuleDelta struct {
	File   string `json:"file"`
	Engine string `json:"engine"`
	Rule   string `json:"rule"`
	Before int    `json:"before"`
	After  int    `json:"after"`
	Delta  int    `json:"delta"`
}

// DiffRequest describes one differential Code Analyzer run.
type DiffRequest struct {
	GitRoot        string
	ProjectDir     string
	TargetBranch   string
	ConfigFile     string
	RuleSelector   string
	MaxSeverity    *int
	FailOnIncrease bool
}

// DiffResult is the outcome of comparing target vs. source Code Analyzer runs.
type DiffResult struct {
	Passed             bool        `json:"passed"`
	AffectedFiles      int         `json:"affectedFiles"`
	TargetScannedFiles int         `json:"targetScannedFiles"`
	Increased          []RuleDelta `json:"increased,omitempty"`
	NewViolations      []Violation `json:"violations,omitempty"`
}
