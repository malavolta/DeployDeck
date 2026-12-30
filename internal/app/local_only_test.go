package app

import (
	"testing"

	"github.com/malavolta/DeployDeck/internal/config"
)

func TestAdvanceToPush_LocalOnly_StaysOnSucceeded(t *testing.T) {
	m := New(Deps{Config: config.Config{LocalOnly: true}})
	m.state = StateSucceeded
	m.plan.PromotionBranch = "deploy/PROJ-1-to-UAT"

	next, cmd := m.advanceToPush()
	if cmd != nil {
		t.Fatalf("expected nil cmd in localOnly mode, got %v", cmd)
	}
	if next.state != StateSucceeded {
		t.Fatalf("next.state = %v, want StateSucceeded", next.state)
	}
	if next.notice == "" {
		t.Fatalf("expected non-empty notice explaining skipped push/PR")
	}
}

func TestProgressSteps_LocalOnly_OmitsPushAndPR(t *testing.T) {
	m := New(Deps{Config: config.Config{LocalOnly: true}})
	m.state = StateSucceeded

	steps := progressSteps(m)
	for _, s := range steps {
		if s.label == "push" || s.label == "PR" {
			t.Fatalf("unexpected remote step %q in localOnly progressSteps: %+v", s.label, steps)
		}
	}
}
