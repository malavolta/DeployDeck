package headless

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/app"
	"github.com/malavolta/DeployDeck/internal/prereq"
)

// fake is a model whose behavior each test scripts: update decides what a
// message does, waiting whether the model needs a key.
type fake struct {
	seen    []string
	update  func(f fake, msg tea.Msg) (fake, tea.Cmd)
	waiting func(f fake) bool
}

func (f fake) Init() tea.Cmd { return nil }
func (f fake) View() string  { panic("the headless driver must never render") }

func (f fake) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if s, ok := msg.(string); ok {
		f.seen = append(f.seen, s)
	}
	if f.update == nil {
		return f, nil
	}
	return f.update(f, msg)
}

func (f fake) Waiting() bool {
	if f.waiting == nil {
		return true
	}
	return f.waiting(f)
}

func send(s string) tea.Cmd { return func() tea.Msg { return s } }

type tick struct{}

func isTick(msg tea.Msg) bool { _, ok := msg.(tick); return ok }

// drive runs Drive under a deadline, so a driver that never returns fails the
// test instead of hanging it.
func drive(t *testing.T, ctx context.Context, m Model, cmd tea.Cmd, opts ...Option) (fake, error) {
	t.Helper()
	type result struct {
		m   Model
		err error
	}
	done := make(chan result, 1)
	go func() {
		m, err := Drive(ctx, m, cmd, opts...)
		done <- result{m, err}
	}()
	select {
	case r := <-done:
		return r.m.(fake), r.err
	case <-time.After(5 * time.Second):
		t.Fatal("Drive did not return")
		return fake{}, nil
	}
}

func TestDrive_FeedsMessagesUntilTheModelWaits(t *testing.T) {
	m := fake{
		update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
			switch msg {
			case "one":
				return f, send("two")
			case "two":
				return f, send("three")
			}
			return f, nil
		},
		waiting: func(f fake) bool { return len(f.seen) >= 3 },
	}

	got, err := drive(t, context.Background(), m, send("one"))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if want := []string{"one", "two", "three"}; !reflect.DeepEqual(got.seen, want) {
		t.Errorf("messages = %v, want %v", got.seen, want)
	}
}

func TestDrive_AWaitingModelWithNothingRunningReturnsAtOnce(t *testing.T) {
	got, err := drive(t, context.Background(), fake{}, nil)
	if err != nil || len(got.seen) != 0 {
		t.Fatalf("got %v, err %v", got.seen, err)
	}
}

func TestDrive_WaitsForTheResultsStillRunning(t *testing.T) {
	// The model already waits for a key, but a command it started has not
	// reported yet: its result belongs to what the caller reads.
	slow := func() tea.Msg {
		time.Sleep(50 * time.Millisecond)
		return "late"
	}

	got, err := drive(t, context.Background(), fake{}, slow)
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if !reflect.DeepEqual(got.seen, []string{"late"}) {
		t.Errorf("messages = %v, want the late result", got.seen)
	}
}

func TestDrive_RunsABatchConcurrently(t *testing.T) {
	// Each command of the batch waits for the other to have started.
	var started atomic.Int32
	together := func(name string) tea.Cmd {
		return func() tea.Msg {
			started.Add(1)
			for deadline := time.Now().Add(2 * time.Second); started.Load() < 2; {
				if time.Now().After(deadline) {
					return name + " ran alone"
				}
				time.Sleep(time.Millisecond)
			}
			return name
		}
	}
	nested := tea.Batch(together("a"), tea.Batch(together("b"), send("c")))

	got, err := drive(t, context.Background(), fake{}, nested)
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	seen := map[string]bool{}
	for _, s := range got.seen {
		seen[s] = true
	}
	if !reflect.DeepEqual(seen, map[string]bool{"a": true, "b": true, "c": true}) {
		t.Errorf("messages = %v, want a, b and c", got.seen)
	}
}

func TestDrive_RunsASequenceInOrder(t *testing.T) {
	slowFirst := func() tea.Msg {
		time.Sleep(30 * time.Millisecond)
		return "first"
	}
	seq := tea.Sequence(slowFirst, tea.Batch(send("second"), send("second")), send("third"))

	got, err := drive(t, context.Background(), fake{}, seq)
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if want := []string{"first", "second", "second", "third"}; !reflect.DeepEqual(got.seen, want) {
		t.Errorf("messages = %v, want %v", got.seen, want)
	}
}

func TestDrive_ARecurringTickDoesNotKeepItAlive(t *testing.T) {
	// A tick that re-arms itself forever, each time with a command that
	// reports too, as the cherry-pick re-poll does.
	var ticks atomic.Int32
	var tickCmd tea.Cmd
	tickCmd = func() tea.Msg {
		time.Sleep(5 * time.Millisecond)
		return tick{}
	}
	m := fake{update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
		if isTick(msg) {
			ticks.Add(1)
			return f, tea.Batch(send("poll"), tickCmd)
		}
		return f, nil
	}}

	got, err := drive(t, context.Background(), m, tea.Batch(send("result"), tickCmd), WithRecurring(isTick))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if len(got.seen) == 0 || got.seen[0] != "result" {
		t.Errorf("messages = %v, want the result delivered", got.seen)
	}
	if n := ticks.Load(); n > 3 {
		t.Errorf("the driver followed %d ticks of a waiting model", n)
	}
}

// What the re-poll of a waiting model starts must not run at all: it would
// still be at work when the caller takes its next step (an action, a
// checkout) over the same repository.
func TestDrive_ARecurringTickOfAWaitingModelStartsNothing(t *testing.T) {
	var polls atomic.Int32
	poll := func() tea.Msg {
		polls.Add(1)
		return "poll"
	}
	slow := func() tea.Msg {
		time.Sleep(30 * time.Millisecond)
		return "result"
	}
	m := fake{update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
		if isTick(msg) {
			return f, poll
		}
		return f, nil
	}}

	// The tick lands while a result is still due.
	got, err := drive(t, context.Background(), m, tea.Batch(slow, func() tea.Msg { return tick{} }), WithRecurring(isTick))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := polls.Load(); n != 0 {
		t.Errorf("the re-poll of a waiting model ran %d time(s)", n)
	}
	if !reflect.DeepEqual(got.seen, []string{"result"}) {
		t.Errorf("messages = %v, want only the result", got.seen)
	}
}

// A re-poll held back while the model waited starts again when a result still
// due puts the model back to work.
func TestDrive_AHeldBackTickResumesWhenTheModelIsBusyAgain(t *testing.T) {
	slow := func() tea.Msg {
		time.Sleep(30 * time.Millisecond)
		return "busy"
	}
	m := fake{
		update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
			if isTick(msg) {
				return f, send("poll")
			}
			return f, nil
		},
		// Waits until "busy" lands, then works until its poll reports.
		waiting: func(f fake) bool {
			return len(f.seen) == 0 || f.seen[len(f.seen)-1] == "poll"
		},
	}

	got, err := drive(t, context.Background(), m, tea.Batch(slow, func() tea.Msg { return tick{} }), WithRecurring(isTick))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if !reflect.DeepEqual(got.seen, []string{"busy", "poll"}) {
		t.Errorf("messages = %v, want the held-back poll to run once the model was busy", got.seen)
	}
}

func TestDrive_ATickKeepsABusyModelMoving(t *testing.T) {
	// A model that is not waiting advances on its ticks, as the validation
	// poll does: they must be followed, and what they start is awaited.
	tickCmd := func() tea.Msg { return tick{} }
	m := fake{
		update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
			if !isTick(msg) {
				return f, nil
			}
			if len(f.seen) < 2 {
				return f, tea.Batch(send("report"), tickCmd)
			}
			return f, nil
		},
		waiting: func(f fake) bool { return len(f.seen) >= 2 },
	}

	got, err := drive(t, context.Background(), m, tickCmd, WithRecurring(isTick))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if len(got.seen) < 2 {
		t.Errorf("messages = %v, want both reports", got.seen)
	}
}

func TestDrive_StopsOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	blocked := func() tea.Msg {
		<-release
		return "never"
	}
	m := fake{waiting: func(fake) bool { return false }}

	time.AfterFunc(20*time.Millisecond, cancel)
	got, err := drive(t, ctx, m, blocked)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(got.seen) != 0 {
		t.Errorf("messages = %v, want none", got.seen)
	}
}

func TestDrive_AQuitCommandEndsTheRunNotTheProcess(t *testing.T) {
	m := fake{
		update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
			if msg == "bye" {
				return f, tea.Quit
			}
			return f, nil
		},
		waiting: func(fake) bool { return false },
	}

	got, err := drive(t, context.Background(), m, send("bye"))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	// Still here: the quit ended the run and handed the model back.
	if !reflect.DeepEqual(got.seen, []string{"bye"}) {
		t.Errorf("messages = %v", got.seen)
	}
}

func TestDrive_ABusyModelWithNothingRunningIsAnError(t *testing.T) {
	m := fake{waiting: func(fake) bool { return false }}

	_, err := drive(t, context.Background(), m, nil)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want ErrStalled", err)
	}
}

func TestDrive_NilMessagesAreDropped(t *testing.T) {
	var updates atomic.Int32
	m := fake{update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
		updates.Add(1)
		return f, nil
	}}

	if _, err := drive(t, context.Background(), m, func() tea.Msg { return nil }); err != nil {
		t.Fatalf("Drive: %v", err)
	}
	if updates.Load() != 0 {
		t.Error("a nil message must not reach Update")
	}
}

func TestRun_DrivesTheRealModel(t *testing.T) {
	// Without a checker the prerequisites screen waits for its caller.
	m := app.New(app.Deps{})

	got, err := Run(context.Background(), m, m.Init())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.State() != app.StatePrereqCheck || !got.Waiting() {
		t.Errorf("state = %v waiting = %v", got.State(), got.Waiting())
	}
}

func TestPrepare_SelectionErrorsComeBack(t *testing.T) {
	m := app.New(app.Deps{})

	got, err := Prepare(context.Background(), m, app.Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err == nil || err.Error() != `unknown target "UAT"; no target is configured` {
		t.Fatalf("err = %v", err)
	}
	if got.State() != app.StateMainMenu {
		t.Errorf("state = %v, want the main menu the selection was refused on", got.State())
	}
}

func TestStart_TakesAFreshModelPastItsPrerequisites(t *testing.T) {
	got, err := Start(context.Background(), app.New(app.Deps{}))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got.State() != app.StateMainMenu || !got.Waiting() || got.PickInProgress() {
		t.Errorf("state = %v waiting = %v", got.State(), got.Waiting())
	}

	// From there the selection goes on as Prepare does.
	_, err = Select(context.Background(), got, app.Selection{Ticket: "PROJ-1", Target: "UAT"})
	if err == nil || err.Error() != `unknown target "UAT"; no target is configured` {
		t.Fatalf("Select: err = %v", err)
	}
}

func TestStart_AFailedPrerequisiteCheckIsTheError(t *testing.T) {
	deps := app.Deps{NewChecker: func() (*prereq.Checker, error) { return nil, errors.New("checker unavailable") }}

	got, err := Start(context.Background(), app.New(deps))
	if err == nil || err.Error() != "checker unavailable" {
		t.Fatalf("err = %v", err)
	}
	if got.State() != app.StateError {
		t.Errorf("state = %v, want the error screen", got.State())
	}
}

func TestDrive_WithOnUpdateObservesEachTransition(t *testing.T) {
	m := fake{
		update: func(f fake, msg tea.Msg) (fake, tea.Cmd) {
			switch msg {
			case "one":
				return f, send("two")
			case "two":
				return f, send("three")
			}
			return f, nil
		},
		waiting: func(f fake) bool { return len(f.seen) >= 3 },
	}

	var snapshots [][]string
	got, err := drive(t, context.Background(), m, send("one"), WithOnUpdate(func(cur Model) {
		f := cur.(fake)
		cp := make([]string, len(f.seen))
		copy(cp, f.seen)
		snapshots = append(snapshots, cp)
	}))
	if err != nil {
		t.Fatalf("Drive: %v", err)
	}
	want := [][]string{{"one"}, {"one", "two"}, {"one", "two", "three"}}
	if !reflect.DeepEqual(snapshots, want) {
		t.Errorf("snapshots = %v, want %v", snapshots, want)
	}
	if !reflect.DeepEqual(got.seen, []string{"one", "two", "three"}) {
		t.Errorf("final seen = %v", got.seen)
	}
}

func TestRunWithOptions_CallsObserverOnAppModel(t *testing.T) {
	var states []app.State
	deps := app.Deps{NewChecker: func() (*prereq.Checker, error) { return nil, errors.New("checker unavailable") }}
	got, err := StartWithOptions(context.Background(), app.New(deps), WithOnUpdate(func(cur Model) {
		states = append(states, cur.(app.Model).State())
	}))
	if err == nil || err.Error() != "checker unavailable" {
		t.Fatalf("err = %v, want checker unavailable", err)
	}
	if got.State() != app.StateError {
		t.Fatalf("state = %v, want StateError", got.State())
	}
	if len(states) == 0 {
		t.Fatal("expected observer to be called at least once")
	}
}
