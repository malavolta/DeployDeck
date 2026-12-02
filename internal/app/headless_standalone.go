package app

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/git"
	"github.com/malavolta/DeployDeck/internal/salesforce"
)

// The two standalone modes of the menu, run without a terminal: the delta
// package of a base branch, and the validation of a manifest against a
// sandbox. As with a promotion, every step presses the key the screen itself
// offers, so neither mode can do here what it cannot do in the TUI.

// Outcome.Mode of a standalone run. A promotion has none.
const (
	ModeDelta    = "delta"
	ModeValidate = "validate"
)

// ApplyDelta takes the next step from a waiting model towards the standalone
// delta against base ("Generar delta package"). The caller runs cmd until the
// model waits again and calls back, until launched reports that the delta is
// being generated: once cmd has run, the model is on the package review or
// shows why the generation failed. A choice that cannot be made is an error
// and leaves the model as it was.
func (m Model) ApplyDelta(base string) (next Model, cmd tea.Cmd, launched bool, err error) {
	base = strings.TrimPrefix(strings.TrimSpace(base), "origin/")
	switch {
	case base == "":
		return m, nil, false, errors.New("a base branch is required")
	case !m.Waiting():
		return m, nil, false, errNotWaiting
	}

	switch m.state {
	case StateRunHistory:
		// A resumable run is offered at startup; a standalone run declines it.
		next, cmd = m.send(tea.KeyMsg{Type: tea.KeyEsc})
		return next, cmd, false, nil
	case StateMainMenu:
		next = m
		next.menuCursor = menuIndex(StateDeltaSourceSelect)
		next, cmd = next.send(keyEnter)
		if next.state != StateDeltaSourceSelect {
			return m, nil, false, fmt.Errorf("the standalone delta cannot start: %s", next.notice)
		}
		return next, cmd, false, nil
	case StateDeltaSourceSelect:
		for i, b := range m.branchList {
			if sourceRefName(b) != base {
				continue
			}
			next = m
			next.branchCursor = i
			next, cmd = next.send(keyEnter)
			if next.state != StateDeltaGeneration {
				return m, nil, false, fmt.Errorf("base branch %q was not accepted: %s", base, next.notice)
			}
			return next, cmd, true, nil
		}
		if len(m.branchList) == 0 && m.notice != "" {
			// The list could not be read: that, not the base, is the problem.
			return m, nil, false, errors.New(m.notice)
		}
		return m, nil, false, fmt.Errorf("unknown base branch %q: it is neither a local branch nor a branch of origin", base)
	}
	return m, nil, false, fmt.Errorf("no standalone delta can start from the %s screen", screenName(m.state))
}

// ApplyValidation takes the next step from a waiting model towards the
// standalone validation of manifest against the sandbox of the target branch
// ("Validar package contra sandbox"), with the contract of ApplyDelta: once
// the launched cmd has run to rest, the model is on the validation's result
// or shows why it could not start.
func (m Model) ApplyValidation(manifest, target string) (next Model, cmd tea.Cmd, launched bool, err error) {
	manifest, target = strings.TrimSpace(manifest), strings.TrimSpace(target)
	switch {
	case manifest == "":
		return m, nil, false, errors.New("a manifest is required")
	case target == "":
		return m, nil, false, errors.New("a target branch is required")
	case !m.Waiting():
		return m, nil, false, errNotWaiting
	}
	if err := validateTarget(m.deps.Config, target); err != nil {
		return m, nil, false, err
	}

	switch m.state {
	case StateRunHistory:
		next, cmd = m.send(tea.KeyMsg{Type: tea.KeyEsc})
		return next, cmd, false, nil
	case StateMainMenu:
		next = m
		next.menuCursor = menuIndex(StatePackageSelect)
		next, cmd = next.send(keyEnter)
		if next.state != StatePackageSelect {
			return m, nil, false, fmt.Errorf("the standalone validation cannot start: %s", next.notice)
		}
		return next, cmd, false, nil
	case StatePackageSelect:
		// The path is typed text on this screen; enter runs its pre-check.
		next = m
		next.packagePath = manifest
		next, cmd = next.send(keyEnter)
		if next.state != StateSandboxSelect {
			return m, nil, false, fmt.Errorf("manifest %q was not accepted: %s", manifest, next.notice)
		}
		return next, cmd, false, nil
	case StateSandboxSelect:
		sandbox, _, err := git.ResolveSandbox(m.deps.Config, target)
		if err != nil {
			return m, nil, false, err
		}
		for i, alias := range m.sandboxList {
			if alias != sandbox.Alias {
				continue
			}
			next = m
			next.sandboxCursor = i
			next, cmd = next.send(keyEnter)
			if next.state != StateValidationStart {
				return m, nil, false, fmt.Errorf("target %q was not accepted: %s", target, next.notice)
			}
			return next, cmd, true, nil
		}
		return m, nil, false, fmt.Errorf("target %q: its sandbox alias %q is not among the configured sandboxes", target, sandbox.Alias)
	}
	return m, nil, false, fmt.Errorf("no standalone validation can start from the %s screen", screenName(m.state))
}

// OutcomePackage is the summary the package review shows.
type OutcomePackage struct {
	// Types and DestructiveTypes are the member counts per metadata type of
	// package.xml and of destructiveChanges.xml.
	Types             []OutcomePackageType `json:"types"`
	DestructiveTypes  []OutcomePackageType `json:"destructiveTypes,omitempty"`
	SensitiveTypes    []string             `json:"sensitiveTypes,omitempty"`
	OutsideSourceDirs []string             `json:"outsideSourceDirs,omitempty"`
	// Empty: package.xml has no member.
	Empty bool `json:"empty"`
}

// OutcomePackageType is one metadata type and how many members it has.
type OutcomePackageType struct {
	Name    string `json:"name"`
	Members int    `json:"members"`
}

func outcomePackage(s delta.PackageSummary) *OutcomePackage {
	types := func(in []delta.MetadataTypeSummary) []OutcomePackageType {
		out := make([]OutcomePackageType, len(in))
		for i, t := range in {
			out[i] = OutcomePackageType{Name: t.Name, Members: t.Count}
		}
		return out
	}
	p := &OutcomePackage{
		Types:             types(s.Types),
		SensitiveTypes:    s.SensitiveTypes,
		OutsideSourceDirs: s.OutsideSourceDirs,
		Empty:             s.Empty,
	}
	if len(s.DestructiveTypes) > 0 {
		p.DestructiveTypes = types(s.DestructiveTypes)
	}
	return p
}

// ValidationSummary is a deploy report as the result screen and the run
// detail show it: the verdict, the counters and the failures. Text that came
// from the org is cleaned of control characters, as on those screens.
type ValidationSummary struct {
	// Status is the job's status as Salesforce names it.
	Status string `json:"status"`
	// Summary is the one-line verdict; Hint explains it when there is more
	// to say (a coverage failure).
	Summary string `json:"summary,omitempty"`
	Hint    string `json:"hint,omitempty"`

	ComponentsTotal    int `json:"componentsTotal"`
	ComponentsDeployed int `json:"componentsDeployed"`
	ComponentErrors    int `json:"componentErrors"`
	TestsTotal         int `json:"testsTotal"`
	TestsCompleted     int `json:"testsCompleted"`
	TestErrors         int `json:"testErrors"`

	ComponentFailures []ValidationComponentFailure `json:"componentFailures,omitempty"`
	TestFailures      []ValidationTestFailure      `json:"testFailures,omitempty"`
	CoverageWarnings  []ValidationCoverageWarning  `json:"coverageWarnings,omitempty"`

	ErrorMessage    string `json:"errorMessage,omitempty"`
	ErrorStatusCode string `json:"errorStatusCode,omitempty"`
	CanceledBy      string `json:"canceledBy,omitempty"`
	// TimedOut: the wait for the job ran out before it finished.
	TimedOut bool `json:"timedOut,omitempty"`
}

// ValidationComponentFailure is one metadata error or warning.
type ValidationComponentFailure struct {
	Component string `json:"component"`
	Type      string `json:"type,omitempty"`
	Message   string `json:"message"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Column    int    `json:"column,omitempty"`
	// ProblemType is Error or Warning.
	ProblemType string `json:"problemType,omitempty"`
}

// ValidationTestFailure is one failed Apex test. StackTrace is its first
// frame; the whole trace is in the persisted report.
type ValidationTestFailure struct {
	Class      string `json:"class"`
	Method     string `json:"method,omitempty"`
	Message    string `json:"message"`
	StackTrace string `json:"stackTrace,omitempty"`
}

// ValidationCoverageWarning is one coverage shortfall. An empty Name means
// the whole org, not one class.
type ValidationCoverageWarning struct {
	Name    string `json:"name,omitempty"`
	Message string `json:"message"`
}

// SummarizeReport turns a parsed deploy report into its summary, with the
// verdict of the result screen's classifier. It is pure.
func SummarizeReport(r salesforce.DeployReport) ValidationSummary {
	v := classify(r)
	s := ValidationSummary{
		Status:             r.Status,
		Summary:            plainHeadline(v.headline),
		Hint:               v.hint,
		ComponentsTotal:    r.NumberComponentsTotal,
		ComponentsDeployed: r.NumberComponentsDeployed,
		ComponentErrors:    r.NumberComponentErrors,
		TestsTotal:         r.NumberTestsTotal,
		TestsCompleted:     r.NumberTestsCompleted,
		TestErrors:         r.NumberTestErrors,
		ErrorMessage:       sanitizeTermLine(r.ErrorMessage),
		ErrorStatusCode:    sanitizeTermLine(r.ErrorStatusCode),
		CanceledBy:         sanitizeTermLine(r.CanceledByName),
	}
	for _, f := range r.ComponentFailures {
		s.ComponentFailures = append(s.ComponentFailures, ValidationComponentFailure{
			Component:   sanitizeTermLine(f.Component),
			Type:        sanitizeTermLine(f.Type),
			Message:     sanitizeTermLine(f.Message),
			File:        sanitizeTermLine(f.FileName),
			Line:        f.LineNumber,
			Column:      f.ColumnNumber,
			ProblemType: sanitizeTermLine(f.ProblemType),
		})
	}
	for _, f := range r.TestFailures {
		s.TestFailures = append(s.TestFailures, ValidationTestFailure{
			Class:      sanitizeTermLine(f.Class),
			Method:     sanitizeTermLine(f.Method),
			Message:    sanitizeTermLine(f.Message),
			StackTrace: sanitizeTermLine(firstStackFrame(f.StackTrace)),
		})
	}
	for _, w := range r.CodeCoverageWarnings {
		s.CoverageWarnings = append(s.CoverageWarnings, ValidationCoverageWarning{
			Name:    sanitizeTermLine(w.Name),
			Message: sanitizeTermLine(w.Message),
		})
	}
	return s
}

// plainHeadline is a verdict headline without the styled "[XX]" mark the
// screens put in front of it.
func plainHeadline(headline string) string {
	plain := strings.TrimSpace(ansi.Strip(headline))
	if strings.HasPrefix(plain, "[") {
		if _, rest, ok := strings.Cut(plain, "] "); ok {
			return rest
		}
	}
	return plain
}

// standaloneOutcome turns the outcome of the screen a standalone mode ended
// on into that mode's result. A standalone run has no decision left to take:
// its last screen is its result, where a promotion on the same screen waits.
// Any other screen is left as the promotion describes it.
func (m Model) standaloneOutcome(o Outcome) Outcome {
	switch m.standaloneMode {
	case ModeDelta:
		switch {
		case m.state == StatePackageReview:
			o.Status = StatusDelivered
			o.PackageXMLPath = m.plan.PackageXMLPath
			o.DestructiveChangesPath = m.plan.DestructiveChangesPath
			o.Package = outcomePackage(m.summary)
		case m.state == StateDeltaGeneration && m.deltaErr != nil:
			o.Status = StatusError
		default:
			return o
		}
	case ModeValidate:
		switch {
		case m.state == StateSucceeded:
			o.Status = StatusDelivered
		case m.state == StateFailed || m.state == StateCanceled:
		case m.state == StateValidationStart && m.validateErr != nil:
			o.Status = StatusError
			// The raw answer of the launch that failed, when it was kept.
			o.ReportPath = m.validateRawPath
		default:
			return o
		}
		o.PackageXMLPath = m.plan.PackageXMLPath
		if o.Status != StatusError {
			summary := SummarizeReport(m.report)
			summary.TimedOut = m.timedOut
			o.Validation = &summary
		}
	default:
		return o
	}
	o.Mode = m.standaloneMode
	// The timeline is the promotion's, and nothing here waits for an action.
	o.Steps, o.HoldReason, o.AllowedActions = nil, "", nil
	return o
}
