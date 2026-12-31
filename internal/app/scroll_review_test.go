package app

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/analyzer"
	"github.com/malavolta/DeployDeck/internal/delta"
	"github.com/malavolta/DeployDeck/internal/profileguard"
)

func TestPackageReview_ScrollsWhenOverflowing(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: autoConfig()})
	m.state = StatePackageReview
	m.width = 100
	m.height = 14
	for i := 0; i < 30; i++ {
		m.summary.Types = append(m.summary.Types, delta.MetadataTypeSummary{
			Name:  fmt.Sprintf("Type%02d", i),
			Count: i + 1,
		})
	}

	view := m.View()
	if !strings.Contains(view, "↓ ") || !strings.Contains(view, " más") {
		t.Fatalf("expected down overflow indicator in:\n%s", view)
	}
	if !strings.Contains(view, "↑/↓ desplazar") {
		t.Fatalf("expected scroll hint in footer:\n%s", view)
	}
	if !strings.Contains(view, "Type00") || strings.Contains(view, "Type29") {
		t.Fatalf("expected top item visible and bottom item hidden:\n%s", view)
	}

	// Scroll down one row.
	m, _ = send(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.packageScroll != 1 {
		t.Fatalf("expected packageScroll=1, got %d", m.packageScroll)
	}
	view = m.View()
	if !strings.Contains(view, "↑ 1 más") {
		t.Fatalf("expected up overflow indicator after scrolling down:\n%s", view)
	}

	// Page down until bottom is visible.
	for i := 0; i < 10; i++ {
		m, _ = send(m, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	view = m.View()
	if !strings.Contains(view, "Type29") {
		t.Fatalf("expected last item visible after pgdown:\n%s", view)
	}

	// Page up back to top.
	for i := 0; i < 10; i++ {
		m, _ = send(m, tea.KeyMsg{Type: tea.KeyPgUp})
	}
	if m.packageScroll != 0 {
		t.Fatalf("expected packageScroll=0 after pgup, got %d", m.packageScroll)
	}
}

func TestCodeAnalyzer_ScrollsWhenOverflowing(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: codeAnalyzerConfig()})
	m.state = StateCodeAnalyzer
	m.width = 120
	m.height = 14
	m.analyzerResult = analyzer.DiffResult{
		Passed:             false,
		AffectedFiles:      15,
		TargetScannedFiles: 10,
	}
	for i := 0; i < 30; i++ {
		m.analyzerResult.NewViolations = append(m.analyzerResult.NewViolations, analyzer.Violation{
			File:     fmt.Sprintf("force-app/main/default/classes/Class%02d.cls", i),
			Line:     i + 1,
			Severity: 2,
			Rule:     "ApexDoc",
			Message:  fmt.Sprintf("violation %02d", i),
		})
	}

	view := m.View()
	if !strings.Contains(view, "↓ ") || !strings.Contains(view, "↑/↓ desplazar") {
		t.Fatalf("expected down overflow and scroll hint in:\n%s", view)
	}
	if strings.Contains(view, "violation 29") {
		t.Fatalf("expected last violation hidden initially:\n%s", view)
	}

	for i := 0; i < 10; i++ {
		m, _ = send(m, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	view = m.View()
	if !strings.Contains(view, "violation 29") {
		t.Fatalf("expected last violation visible after pgdown:\n%s", view)
	}
	if !strings.Contains(view, "↑ ") {
		t.Fatalf("expected up overflow indicator after pgdown:\n%s", view)
	}

	for i := 0; i < 10; i++ {
		m, _ = send(m, tea.KeyMsg{Type: tea.KeyPgUp})
	}
	if m.analyzerScroll != 0 {
		t.Fatalf("expected analyzerScroll=0 after pgup, got %d", m.analyzerScroll)
	}
}

func TestProfileGuard_ScrollsWhenOverflowing(t *testing.T) {
	m := New(Deps{Dir: "/repo", Config: profileGuardConfig()})
	m.state = StateProfileGuard
	m.width = 120
	m.height = 14
	m.profileGuardResult = profileguard.CheckResult{ProfilesScanned: 3}
	for i := 0; i < 30; i++ {
		m.profileGuardResult.Changes = append(m.profileGuardResult.Changes, profileguard.PermissionChange{
			File:     "Admin.profile-meta.xml",
			Category: "fieldPermissions",
			Name:     fmt.Sprintf("Account.Field%02d__c", i),
			Kind:     "added",
			Detail:   "readable=true",
		})
	}

	view := m.View()
	if !strings.Contains(view, "↓ ") || !strings.Contains(view, "↑/↓ desplazar") {
		t.Fatalf("expected down overflow and scroll hint in:\n%s", view)
	}

	for i := 0; i < 10; i++ {
		m, _ = send(m, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	view = m.View()
	if !strings.Contains(view, "Field29__c") {
		t.Fatalf("expected last profile change visible after pgdown:\n%s", view)
	}

	// Verify hint omitted when content fits.
	m.height = 60
	view = m.View()
	if strings.Contains(view, "↑/↓ desplazar") {
		t.Fatalf("expected scroll hint omitted when content fits:\n%s", view)
	}
}
