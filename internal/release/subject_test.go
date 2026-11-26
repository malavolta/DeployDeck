package release_test

import (
	"testing"

	"github.com/malavolta/DeployDeck/internal/release"
)

func TestParseMergeSubject(t *testing.T) {
	tests := []struct {
		name       string
		subject    string
		wantBranch string
		wantPR     int
		wantOK     bool
	}{
		{
			name:       "pull request",
			subject:    "Merge pull request #926 from acme-salesforce/refactor/PROYECTO-2371-INT",
			wantBranch: "refactor/PROYECTO-2371-INT",
			wantPR:     926,
			wantOK:     true,
		},
		{
			name:       "pull request branch with several slashes",
			subject:    "Merge pull request #12 from acme/acme-salesforce/feature/X-UAT",
			wantBranch: "acme-salesforce/feature/X-UAT",
			wantPR:     12,
			wantOK:     true,
		},
		{
			name:       "pull request branch without slashes",
			subject:    "Merge pull request #7 from acme/hotfix",
			wantBranch: "hotfix",
			wantPR:     7,
			wantOK:     true,
		},
		{
			name:       "branch into",
			subject:    "Merge branch 'UserStory/PROYECTO-2138-INT' into INT",
			wantBranch: "UserStory/PROYECTO-2138-INT",
			wantOK:     true,
		},
		{
			name:       "branch of url into",
			subject:    "Merge branch 'Release/Octubre2026' of https://github.com/acme-salesforce/salesforce into main",
			wantBranch: "Release/Octubre2026",
			wantOK:     true,
		},
		{
			name:       "remote-tracking branch",
			subject:    "Merge remote-tracking branch 'origin/feature/PROJ-1' into UAT",
			wantBranch: "feature/PROJ-1",
			wantOK:     true,
		},
		{
			name:       "remote-tracking branch without target",
			subject:    "Merge remote-tracking branch 'origin/feature/PROJ-1'",
			wantBranch: "feature/PROJ-1",
			wantOK:     true,
		},
		{name: "plain commit", subject: "fix: handle empty manifest"},
		{name: "empty", subject: ""},
		{name: "merge tag", subject: "Merge tag 'v1.2.0' into main"},
		{name: "merge commit sha", subject: "Merge commit 'abc1234' into UAT"},
		{name: "pull request without number", subject: "Merge pull request from acme/feature/X"},
		{name: "pull request without owner", subject: "Merge pull request #5 from feature"},
		{name: "revert of a merge", subject: "Revert \"Merge pull request #5 from acme/feature/X\""},
		{name: "mentions a merge mid-subject", subject: "docs: Merge branch 'x' into y explained"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			branch, pr, ok := release.ParseMergeSubject(tt.subject)
			if branch != tt.wantBranch || pr != tt.wantPR || ok != tt.wantOK {
				t.Fatalf("ParseMergeSubject(%q) = (%q, %d, %v), want (%q, %d, %v)",
					tt.subject, branch, pr, ok, tt.wantBranch, tt.wantPR, tt.wantOK)
			}
		})
	}
}
