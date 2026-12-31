package app

import (
	"strings"
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
	"github.com/malavolta/DeployDeck/internal/profileguard"
)

func profileGuardConfig() config.Config {
	cfg := autoConfig()
	enabled := true
	cfg.ProfileGuard = config.ProfileGuardConfig{Enabled: &enabled}
	return cfg
}

func TestProfileGuard_AutoAdvancesWhenClean(t *testing.T) {
	m := New(Deps{
		Dir:          "/repo",
		Config:       profileGuardConfig(),
		ProfileGuard: profileguard.New(),
	})
	m.pilot = pilot{auto: true}
	m.state = StatePackageReview
	m.plan.TargetBranch = "UAT"

	m, cmd := m.confirmPackageReview()
	if m.State() != StateProfileGuard || !m.profileGuardLoading || cmd == nil {
		t.Fatalf("expected StateProfileGuard loading, got state=%v loading=%v cmd=%v", m.State(), m.profileGuardLoading, cmd != nil)
	}

	m, _ = send(m, profileGuardDoneMsg{result: profileguard.CheckResult{ProfilesScanned: 1}})
	if m.State() != StateQueueReview {
		t.Fatalf("expected auto-advance to StateQueueReview when clean, got %v", m.State())
	}
}

func TestProfileGuard_WarnsAndAllowsContinuing(t *testing.T) {
	m := New(Deps{
		Dir:          "/repo",
		Config:       profileGuardConfig(),
		ProfileGuard: profileguard.New(),
	})
	m.pilot = pilot{auto: true}
	m.state = StateProfileGuard
	m.profileGuardLoading = true

	res := profileguard.CheckResult{
		ProfilesScanned: 1,
		Changes: []profileguard.PermissionChange{
			{
				File:     "force-app/profiles/Admin.profile-meta.xml",
				Category: profileguard.CategoryObject,
				Name:     "Account",
				Kind:     profileguard.KindModified,
				Detail:   "allowDelete: false → true",
			},
		},
	}

	m, _ = send(m, profileGuardDoneMsg{result: res})
	if m.State() != StateProfileGuard {
		t.Fatalf("expected pilot pause on StateProfileGuard, got %v", m.State())
	}
	if !m.pilot.paused || m.pilot.hold != holdProfileGuardChanges {
		t.Fatalf("pilot = %+v, want paused with %q", m.pilot, holdProfileGuardChanges)
	}

	view := m.View()
	for _, want := range []string{
		"automático en pausa: " + holdProfileGuardChanges,
		"force-app/profiles/Admin.profile-meta.xml · objectPermissions · Account: modified (allowDelete: false → true)",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}

	// Headless Outcome must be held with allowedActions=["continue"] and profileGuard payload.
	out := m.Outcome()
	if out.Status != StatusHeld || out.ExitCode() != 2 {
		t.Fatalf("outcome status=%q exit=%d, want held/2", out.Status, out.ExitCode())
	}
	if len(out.AllowedActions) != 1 || out.AllowedActions[0] != ActionContinue {
		t.Fatalf("allowedActions = %v, want [continue]", out.AllowedActions)
	}
	if out.ProfileGuard == nil || len(out.ProfileGuard.Changes) != 1 {
		t.Fatalf("unexpected outcome profileGuard payload: %+v", out.ProfileGuard)
	}

	// Pressing Enter MUST allow advancing (warning-only).
	m, cmd := press(m, "enter")
	if m.State() != StateQueueReview || cmd == nil {
		t.Fatalf("expected Enter to advance to StateQueueReview, got state=%v cmd=%v", m.State(), cmd != nil)
	}
}
