package analyzer

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

type reportEnvelope struct {
	Violations []reportViolation `json:"violations"`
}

type reportViolation struct {
	Rule                 string           `json:"rule"`
	Engine               string           `json:"engine"`
	Severity             int              `json:"severity"`
	Message              string           `json:"message"`
	PrimaryLocationIndex int              `json:"primaryLocationIndex"`
	Locations            []reportLocation `json:"locations"`
}

type reportLocation struct {
	File        string `json:"file"`
	StartLine   int    `json:"startLine"`
	StartColumn int    `json:"startColumn"`
}

// ParseReport decodes a `sf code-analyzer run --output-file <path>` JSON
// report, normalizes file paths relative to workspaceDir using forward
// slashes, and applies the optional maxSeverity upper bound (1 = Critical ..
// 5 = Info; violations with Severity > *maxSeverity are excluded).
func ParseReport(raw []byte, workspaceDir string, maxSeverity *int) ([]Violation, error) {
	var env reportEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("analyzer: parsing code-analyzer JSON report: %w", err)
	}

	resolvedWorkspace := evalPath(workspaceDir)
	out := make([]Violation, 0, len(env.Violations))
	for _, rv := range env.Violations {
		if maxSeverity != nil && rv.Severity > *maxSeverity {
			continue
		}
		var loc reportLocation
		if len(rv.Locations) > 0 {
			idx := rv.PrimaryLocationIndex
			if idx < 0 || idx >= len(rv.Locations) {
				idx = 0
			}
			loc = rv.Locations[idx]
		}
		out = append(out, Violation{
			File:     normalizeViolationPath(loc.File, workspaceDir, resolvedWorkspace),
			Engine:   rv.Engine,
			Rule:     rv.Rule,
			Severity: rv.Severity,
			Line:     loc.StartLine,
			Column:   loc.StartColumn,
			Message:  strings.TrimSpace(rv.Message),
		})
	}
	return out, nil
}

func evalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func normalizeViolationPath(file, workspaceDir, resolvedWorkspace string) string {
	if file == "" {
		return ""
	}
	if !filepath.IsAbs(file) {
		return filepath.ToSlash(filepath.Clean(file))
	}
	if rel, err := filepath.Rel(workspaceDir, file); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(filepath.Clean(rel))
	}
	if resolvedWorkspace != "" {
		resolvedFile := evalPath(file)
		if rel, err := filepath.Rel(resolvedWorkspace, resolvedFile); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(filepath.Clean(rel))
		}
	}
	return filepath.ToSlash(filepath.Clean(file))
}
