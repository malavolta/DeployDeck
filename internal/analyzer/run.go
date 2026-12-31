package analyzer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/malavolta/DeployDeck/internal/git"
)

// RunDiff executes the differential Code Analyzer check:
//  1. Computes ACMR files between origin/<targetBranch>...HEAD scoped to ProjectDir.
//  2. Validates the target branch FIRST using a temporary detached git worktree
//     (only scanning files that already exist on target), cleaning it up before
//     returning.
//  3. Validates HEAD (source/promotion branch) second.
//  4. Compares violation counts per (file, engine, rule).
func (s *Service) RunDiff(ctx context.Context, g *git.Service, req DiffRequest) (DiffResult, error) {
	if g == nil {
		return DiffResult{}, fmt.Errorf("analyzer: git service is nil")
	}
	if req.TargetBranch == "" {
		return DiffResult{}, fmt.Errorf("analyzer: target branch is required")
	}
	if req.ProjectDir == "" {
		req.ProjectDir = req.GitRoot
	}

	srcConfigPath := resolveConfigPath(req.ProjectDir, req.ConfigFile)
	if srcConfigPath == "" {
		return DiffResult{}, fmt.Errorf("analyzer: config file is required")
	}
	if _, err := os.Stat(srcConfigPath); err != nil {
		return DiffResult{}, fmt.Errorf("analyzer: config file %q not found: %w", srcConfigPath, err)
	}

	changed, err := g.ChangedFilesFilter(ctx, req.GitRoot, "origin/"+req.TargetBranch, "HEAD", "ACMR")
	if err != nil {
		return DiffResult{}, fmt.Errorf("analyzer: listing changed files: %w", err)
	}

	affected := scopeToProjectDir(changed, req.GitRoot, req.ProjectDir)
	if len(affected) == 0 {
		return DiffResult{Passed: true, AffectedFiles: 0}, nil
	}

	// 1. Validate target branch FIRST in a detached temporary worktree.
	var targetViolations []Violation
	targetScanned := 0

	wtPath, cleanup, err := g.AddDetachedWorktree(ctx, req.GitRoot, "origin/"+req.TargetBranch)
	if err != nil {
		return DiffResult{}, fmt.Errorf("analyzer: creating target worktree: %w", err)
	}
	defer func() { _ = cleanup() }()

	destProjectDir := worktreeProjectDir(wtPath, req.GitRoot, req.ProjectDir)
	var destTargets []string
	for _, rel := range affected {
		if _, err := os.Stat(filepath.Join(destProjectDir, filepath.FromSlash(rel))); err == nil {
			destTargets = append(destTargets, rel)
		}
	}
	targetScanned = len(destTargets)
	if len(destTargets) > 0 {
		destConfigPath := srcConfigPath
		if !filepath.IsAbs(req.ConfigFile) {
			candidate := filepath.Join(destProjectDir, filepath.FromSlash(req.ConfigFile))
			if _, err := os.Stat(candidate); err == nil {
				destConfigPath = candidate
			}
		}
		targetViolations, err = s.Scan(ctx, destProjectDir, destConfigPath, req.RuleSelector, req.MaxSeverity, destTargets)
		if err != nil {
			return DiffResult{}, fmt.Errorf("analyzer: scanning target branch %s: %w", req.TargetBranch, err)
		}
	}

	// 2. Validate source branch (HEAD) second.
	sourceViolations, err := s.Scan(ctx, req.ProjectDir, srcConfigPath, req.RuleSelector, req.MaxSeverity, affected)
	if err != nil {
		return DiffResult{}, fmt.Errorf("analyzer: scanning source branch HEAD: %w", err)
	}

	res := Compare(targetViolations, sourceViolations, req.FailOnIncrease)
	res.AffectedFiles = len(affected)
	res.TargetScannedFiles = targetScanned
	return res, nil
}

func resolveConfigPath(projectDir, configFile string) string {
	if configFile == "" {
		return ""
	}
	if filepath.IsAbs(configFile) {
		return configFile
	}
	return filepath.Join(projectDir, filepath.FromSlash(configFile))
}

func scopeToProjectDir(gitPaths []string, gitRoot, projectDir string) []string {
	relPrefix, err := filepath.Rel(gitRoot, projectDir)
	if err != nil || relPrefix == "." || relPrefix == "" {
		out := make([]string, len(gitPaths))
		copy(out, gitPaths)
		return out
	}
	prefix := filepath.ToSlash(filepath.Clean(relPrefix)) + "/"
	var scoped []string
	for _, p := range gitPaths {
		slash := filepath.ToSlash(filepath.Clean(p))
		if strings.HasPrefix(slash, prefix) {
			scoped = append(scoped, strings.TrimPrefix(slash, prefix))
		}
	}
	return scoped
}

func worktreeProjectDir(wtRoot, gitRoot, projectDir string) string {
	rel, err := filepath.Rel(gitRoot, projectDir)
	if err != nil || rel == "." || rel == "" {
		return wtRoot
	}
	return filepath.Join(wtRoot, rel)
}
