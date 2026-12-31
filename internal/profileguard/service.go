package profileguard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/malavolta/DeployDeck/internal/git"
)

// Service checks Salesforce profile XML diffs using an injected git.Service.
type Service struct{}

// New returns a new profile guard Service.
func New() *Service {
	return &Service{}
}

// CheckDiff inspects every changed *.profile-meta.xml between
// origin/<TargetBranch>...HEAD scoped to ProjectDir and returns all monitored
// permission changes (objectPermissions, fieldPermissions, classAccesses).
func (s *Service) CheckDiff(ctx context.Context, g *git.Service, req CheckRequest) (CheckResult, error) {
	if g == nil {
		return CheckResult{}, fmt.Errorf("profileguard: git service is nil")
	}
	if req.TargetBranch == "" {
		return CheckResult{}, fmt.Errorf("profileguard: target branch is required")
	}
	if req.ProjectDir == "" {
		req.ProjectDir = req.GitRoot
	}

	changed, err := g.ChangedFilesFilter(ctx, req.GitRoot, "origin/"+req.TargetBranch, "HEAD", "ACMR")
	if err != nil {
		return CheckResult{}, fmt.Errorf("profileguard: listing changed files: %w", err)
	}

	prefix := projectPrefix(req.GitRoot, req.ProjectDir)
	var allChanges []PermissionChange
	scanned := 0

	for _, gitPath := range changed {
		slash := filepath.ToSlash(filepath.Clean(gitPath))
		if !strings.HasSuffix(strings.ToLower(slash), ".profile-meta.xml") {
			continue
		}
		displayPath := slash
		if prefix != "" {
			if !strings.HasPrefix(slash, prefix) {
				continue
			}
			displayPath = strings.TrimPrefix(slash, prefix)
		}

		scanned++
		targetXML, exists, err := g.ShowFile(ctx, req.GitRoot, "origin/"+req.TargetBranch, slash)
		if err != nil {
			return CheckResult{}, fmt.Errorf("profileguard: reading %s on origin/%s: %w", slash, req.TargetBranch, err)
		}
		if !exists {
			targetXML = nil
		}
		sourceXML, err := os.ReadFile(filepath.Join(req.GitRoot, filepath.FromSlash(slash)))
		if err != nil {
			return CheckResult{}, fmt.Errorf("profileguard: reading %s on HEAD: %w", slash, err)
		}
		diff, err := CompareProfiles(displayPath, targetXML, sourceXML)
		if err != nil {
			return CheckResult{}, err
		}
		allChanges = append(allChanges, diff...)
	}

	return CheckResult{
		ProfilesScanned: scanned,
		Changes:         allChanges,
	}, nil
}

func projectPrefix(gitRoot, projectDir string) string {
	rel, err := filepath.Rel(gitRoot, projectDir)
	if err != nil || rel == "." || rel == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(rel)) + "/"
}
