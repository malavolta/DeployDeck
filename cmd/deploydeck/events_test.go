package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/malavolta/DeployDeck/internal/app"
)

func (e *agentEnv) execWithStderr(ctx context.Context, args ...string) (stdout, stderr string, code int, err error) {
	e.t.Helper()
	e.t.Chdir(e.dir)
	var out, errOut bytes.Buffer
	root := newRootCmd(Deps{AgentDeps: e.compose})
	root.SetOut(&out)
	root.SetErr(&errOut)
	err = execute(ctx, root, args)
	var ee exitError
	if errors.As(err, &ee) {
		return out.String(), errOut.String(), ee.code, nil
	}
	return out.String(), errOut.String(), exitCodeFor(err), err
}

func parseNDJSON(t *testing.T, raw string) []progressEvent {
	t.Helper()
	var events []progressEvent
	for i, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev progressEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not valid JSON: %v\nline=%q", i+1, err, line)
		}
		events = append(events, ev)
	}
	return events
}

func TestEventEmitter_DeduplicatesAndFormatsNDJSON(t *testing.T) {
	var buf bytes.Buffer
	em := newEventEmitter(&buf)
	fixed := time.Date(2026, 12, 30, 17, 50, 0, 123000000, time.UTC)
	em.now = func() time.Time { return fixed }

	out := app.Outcome{
		Status: app.StatusHeld,
		Screen: "cherry_pick_conflict",
		RunID:  "run-1",
		HoldReason: "el cherry-pick tiene conflictos",
		Steps: []app.OutcomeStep{
			{Label: "rama de promoción", Status: "done"},
			{Label: "cherry-picks", Status: "held"},
		},
	}
	em.emitOutcome(out)
	em.emitOutcome(out) // duplicate must be dropped

	events := parseNDJSON(t, buf.String())
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1: %s", len(events), buf.String())
	}
	ev := events[0]
	if ev.Type != "phase" || ev.Phase != "cherry_pick_conflict" || ev.Status != "held" || ev.RunID != "run-1" || ev.Message != "el cherry-pick tiene conflictos" {
		t.Errorf("unexpected event: %+v", ev)
	}
	if ev.Timestamp != "2026-12-30T17:50:00.123Z" {
		t.Errorf("timestamp = %q", ev.Timestamp)
	}
	if len(ev.Steps) != 2 {
		t.Errorf("steps = %+v", ev.Steps)
	}

	// Nil emitter must be a safe no-op.
	var nilEm *eventEmitter
	nilEm.emitOutcome(out)
}

func TestPromote_EventsEmitsNDJSONToStderrAndOutcomeToStdout(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, stderr, code, err := e.execWithStderr(context.Background(), with(promoteUAT, "--yes", "--json", "--events")...)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\nstdout=%s\nstderr=%s", code, err, stdout, stderr)
	}

	var out app.Outcome
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout is not valid single Outcome JSON: %v\nstdout=%s", err, stdout)
	}
	if out.Status != app.StatusDelivered {
		t.Fatalf("status = %q, want delivered", out.Status)
	}

	events := parseNDJSON(t, stderr)
	if len(events) < 2 {
		t.Fatalf("expected multiple progress events on stderr, got %d:\n%s", len(events), stderr)
	}
	seenPhases := map[string]bool{}
	for _, ev := range events {
		if ev.Type != "phase" || ev.Phase == "" || ev.Status == "" || ev.Timestamp == "" {
			t.Errorf("invalid event fields: %+v", ev)
		}
		seenPhases[ev.Phase] = true
	}
	for _, want := range []string{"branch_creation", "cherry_picking", "delta_generation"} {
		if !seenPhases[want] {
			t.Errorf("expected phase %q in stderr events; saw %v", want, seenPhases)
		}
	}
	last := events[len(events)-1]
	if last.Status != app.StatusDelivered {
		t.Errorf("last event status = %q, want delivered", last.Status)
	}
}

func TestPromote_WithoutEventsLeavesStderrEmpty(t *testing.T) {
	e := newAgentEnv(t, agentRepo{})

	stdout, stderr, code, err := e.execWithStderr(context.Background(), with(promoteUAT, "--yes", "--json")...)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\nstdout=%s\nstderr=%s", code, err, stdout, stderr)
	}
	if stderr != "" {
		t.Errorf("expected empty stderr without --events, got:\n%s", stderr)
	}
	var out app.Outcome
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout is not valid Outcome JSON: %v", err)
	}
}

func TestPromoteAndResume_EventsOnConflictHoldAndContinue(t *testing.T) {
	e := newAgentEnv(t, agentRepo{conflict: true})

	// Hold on conflict with --events.
	stdout, stderr, code, err := e.execWithStderr(context.Background(), with(promoteUAT, "--yes", "--json", "--events")...)
	if err != nil || code != 2 {
		t.Fatalf("promote conflict: code=%d err=%v\nstdout=%s\nstderr=%s", code, err, stdout, stderr)
	}
	var held app.Outcome
	if err := json.Unmarshal([]byte(stdout), &held); err != nil {
		t.Fatalf("held stdout JSON invalid: %v\n%s", err, stdout)
	}
	heldEvents := parseNDJSON(t, stderr)
	if len(heldEvents) == 0 {
		t.Fatal("expected held progress events on stderr")
	}
	if last := heldEvents[len(heldEvents)-1]; last.Status != app.StatusHeld || last.Phase != "cherry_pick_conflict" || last.RunID != held.RunID {
		t.Errorf("unexpected final held event: %+v (held=%+v)", last, held)
	}

	// Resolve conflict to match the source commit and resume with --events.
	if err := os.WriteFile(filepath.Join(e.dir, "a.cls"), []byte("content A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	planGit(t, e.dir, "add", "a.cls")
	stdout, stderr, code, err = e.execWithStderr(context.Background(), "resume", "--run", held.RunID, "--action", "continue", "--json", "--events")
	if err != nil || code != 0 {
		t.Fatalf("resume continue: code=%d err=%v\nstdout=%s\nstderr=%s", code, err, stdout, stderr)
	}
	var delivered app.Outcome
	if err := json.Unmarshal([]byte(stdout), &delivered); err != nil {
		t.Fatalf("resume stdout JSON invalid: %v\n%s", err, stdout)
	}
	if delivered.Status != app.StatusDelivered {
		t.Fatalf("resume status = %q, want delivered", delivered.Status)
	}
	resumeEvents := parseNDJSON(t, stderr)
	if len(resumeEvents) < 2 {
		t.Fatalf("expected multiple resume progress events, got %d:\n%s", len(resumeEvents), stderr)
	}
	if last := resumeEvents[len(resumeEvents)-1]; last.Status != app.StatusDelivered || last.RunID != held.RunID {
		t.Errorf("unexpected final resume event: %+v", last)
	}
}
