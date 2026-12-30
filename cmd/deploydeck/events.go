package main

import (
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/headless"
)

// progressEvent is one newline-delimited JSON progress event emitted to stderr
// when --events is enabled on `promote` or `resume`.
type progressEvent struct {
	Type      string            `json:"type"`
	Phase     string            `json:"phase"`
	Status    string            `json:"status"`
	Message   string            `json:"message,omitempty"`
	RunID     string            `json:"runId,omitempty"`
	Steps     []app.OutcomeStep `json:"steps,omitempty"`
	Timestamp string            `json:"timestamp"`
}

// eventEmitter writes deduplicated NDJSON progress events to w. A nil
// *eventEmitter is a no-op so callers without --events incur no overhead.
type eventEmitter struct {
	mu      sync.Mutex
	w       io.Writer
	lastKey string
	now     func() time.Time
}

func newEventEmitter(w io.Writer) *eventEmitter {
	if w == nil {
		return nil
	}
	return &eventEmitter{
		w:   w,
		now: time.Now,
	}
}

func (e *eventEmitter) observeModel(m headless.Model) {
	if e == nil {
		return
	}
	am, ok := m.(app.Model)
	if !ok {
		return
	}
	e.observeApp(am)
}

func (e *eventEmitter) observeApp(m app.Model) {
	if e == nil {
		return
	}
	out := m.Outcome()
	// Intermediate waiting screens (e.g. main_menu, commit_selection) are
	// stepped through programmatically; only report them as running while the
	// driver is actively advancing. Final settled status is emitted by
	// emitOutcome.
	status := "running"
	if out.Screen == "" {
		return
	}
	ev := progressEvent{
		Type:    "phase",
		Phase:   out.Screen,
		Status:  status,
		Message: phaseMessage(out),
		RunID:   out.RunID,
		Steps:   out.Steps,
	}
	e.emit(ev)
}

func (e *eventEmitter) emitOutcome(out app.Outcome) {
	if e == nil {
		return
	}
	phase := out.Screen
	if phase == "" {
		if out.Status == app.StatusError {
			phase = "error"
		} else {
			phase = out.Status
		}
	}
	ev := progressEvent{
		Type:    "phase",
		Phase:   phase,
		Status:  out.Status,
		Message: outcomeMessage(out),
		RunID:   out.RunID,
		Steps:   out.Steps,
	}
	e.emit(ev)
}

func (e *eventEmitter) emit(ev progressEvent) {
	key := eventKey(ev)

	e.mu.Lock()
	defer e.mu.Unlock()
	if key == e.lastKey {
		return
	}
	e.lastKey = key

	now := time.Now
	if e.now != nil {
		now = e.now
	}
	ev.Timestamp = now().UTC().Format(time.RFC3339Nano)

	enc := json.NewEncoder(e.w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(ev)
}

func eventKey(ev progressEvent) string {
	var b strings.Builder
	b.WriteString(ev.Type)
	b.WriteByte('|')
	b.WriteString(ev.Phase)
	b.WriteByte('|')
	b.WriteString(ev.Status)
	b.WriteByte('|')
	b.WriteString(ev.Message)
	b.WriteByte('|')
	b.WriteString(ev.RunID)
	for _, s := range ev.Steps {
		b.WriteByte('|')
		b.WriteString(s.Label)
		b.WriteByte(':')
		b.WriteString(s.Status)
	}
	return b.String()
}

func phaseMessage(out app.Outcome) string {
	if out.Error != "" {
		return out.Error
	}
	for _, s := range out.Steps {
		if s.Status == "running" {
			return s.Label
		}
	}
	for _, s := range out.Steps {
		if s.Status == "held" || s.Status == "failed" {
			return s.Label
		}
	}
	return out.Screen
}

func outcomeMessage(out app.Outcome) string {
	if out.Error != "" {
		return out.Error
	}
	if out.Status == app.StatusHeld && out.HoldReason != "" {
		return out.HoldReason
	}
	if out.Status == app.StatusDelivered && out.PRURL != "" {
		return out.PRURL
	}
	return phaseMessage(out)
}
