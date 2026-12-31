package analyzer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/malavolta/DeployDeck/internal/exec"
)

// Service wraps `sf code-analyzer run` behind internal/exec.Runner (no shell).
type Service struct {
	runner exec.Runner
}

// New returns a Service backed by runner.
func New(runner exec.Runner) *Service {
	return &Service{runner: runner}
}

// Scan runs `sf code-analyzer run` against targets inside workspaceDir and
// parses its JSON output file. A non-zero exit code is tolerated when a
// non-empty JSON report was written (Code Analyzer may exit non-zero when
// violations are present).
func (s *Service) Scan(ctx context.Context, workspaceDir, configFile, ruleSelector string, maxSeverity *int, targets []string) ([]Violation, error) {
	if len(targets) == 0 {
		return nil, nil
	}

	tmpDir, err := os.MkdirTemp("", "deploydeck-code-analyzer-*")
	if err != nil {
		return nil, fmt.Errorf("analyzer: creating temp output dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outPath := filepath.Join(tmpDir, "report.json")
	args := []string{
		"code-analyzer", "run",
		"--workspace", workspaceDir,
		"--output-file", outPath,
	}
	if configFile != "" {
		args = append(args, "--config-file", configFile)
	}
	if ruleSelector != "" {
		args = append(args, "--rule-selector", ruleSelector)
	}
	for _, t := range targets {
		args = append(args, "--target", t)
	}

	result, err := s.runner.Run(ctx, exec.CommandRequest{
		Name: "sf",
		Args: args,
		Dir:  workspaceDir,
	})
	if err != nil {
		return nil, fmt.Errorf("analyzer: running sf code-analyzer run: %w", err)
	}

	raw, readErr := os.ReadFile(outPath)
	if readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		return ParseReport(raw, workspaceDir, maxSeverity)
	}

	if result.ExitCode != 0 {
		detail := strings.TrimSpace(string(result.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(result.Stdout))
		}
		return nil, fmt.Errorf("analyzer: sf code-analyzer run exited %d: %s", result.ExitCode, detail)
	}

	if readErr != nil {
		return nil, fmt.Errorf("analyzer: reading report %s: %w", outPath, readErr)
	}
	return nil, nil
}
