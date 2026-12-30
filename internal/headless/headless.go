// Package headless runs the promotion flow without a terminal. It is the
// program loop of the TUI with the terminal taken out: it executes the
// commands the model returns and feeds their messages back, never reads a
// key, never renders, and hands the model back as soon as only a person (or
// an agent) can decide what happens next.
package headless

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/malavolta/DeployDeck/internal/app"
)

// Model is a Bubble Tea model that can tell when it needs a key.
type Model interface {
	tea.Model
	// Waiting reports that nothing more happens until a key is pressed.
	Waiting() bool
}

// ErrStalled means the model expects a result that no running command will
// bring: returning it beats waiting forever.
var ErrStalled = errors.New("headless: the flow expects a result but no command is running")

// maxSelectionSteps bounds Prepare. The longest selection takes eight steps.
const maxSelectionSteps = 32

type options struct {
	recurring func(tea.Msg) bool
	onUpdate  func(Model)
}

// Option configures Drive.
type Option func(*options)

// WithRecurring tells Drive which messages are ticks that re-arm themselves
// for as long as their screen is shown. On a waiting model what such a tick
// starts is held back: it runs only if a result still due puts the model back
// to work, and never once Drive has returned.
func WithRecurring(recurring func(tea.Msg) bool) Option {
	return func(o *options) { o.recurring = recurring }
}

// WithOnUpdate tells Drive to call fn after each model Update transition.
// fn runs synchronously on the Drive loop goroutine, so it should be fast and
// non-blocking.
func WithOnUpdate(fn func(Model)) Option {
	return func(o *options) { o.onUpdate = fn }
}

// event is what a running command reports to the loop.
type event struct {
	msg tea.Msg
	// done: the command, and everything it batched or sequenced, finished.
	done bool
	// idle: the command descends from a recurring tick of a waiting model.
	idle bool
}

type driver struct {
	events chan event
	// stop is closed when Drive returns, releasing the commands still running.
	stop chan struct{}
}

// Drive executes cmd and every command the model returns for the messages
// they produce, until the model is Waiting and every command that could still
// change what it shows has reported. A quit command ends the run and returns
// the model; it never ends the process. Cancelling ctx returns the model as
// it stands with ctx's error; commands already running are left to finish on
// their own.
func Drive(ctx context.Context, m Model, cmd tea.Cmd, opts ...Option) (Model, error) {
	cfg := options{recurring: func(tea.Msg) bool { return false }}
	for _, opt := range opts {
		opt(&cfg)
	}
	d := driver{events: make(chan event), stop: make(chan struct{})}
	defer close(d.stop)

	// running counts every command in flight, awaited those whose result
	// the caller must see.
	running, awaited := 0, 0
	start := func(cmd tea.Cmd, idle bool) {
		if cmd == nil {
			return
		}
		running++
		if !idle {
			awaited++
		}
		go func() {
			d.execute(cmd, func(msg tea.Msg) { d.report(event{msg: msg, idle: idle}) })
			d.report(event{done: true, idle: idle})
		}()
	}
	start(cmd, false)

	// held are the commands of recurring ticks that landed on a waiting
	// model. Running them would leave a re-poll at work over the repository
	// after Drive returns, racing the caller's next step.
	var held []tea.Cmd

	for {
		if m.Waiting() && awaited == 0 {
			return m, nil
		}
		if !m.Waiting() {
			for _, c := range held {
				start(c, true)
			}
			held = nil
		}
		if running == 0 {
			return m, ErrStalled
		}
		select {
		case <-ctx.Done():
			return m, ctx.Err()
		case ev := <-d.events:
			if ev.done {
				running--
				if !ev.idle {
					awaited--
				}
				continue
			}
			if ev.msg == nil {
				continue
			}
			if _, quit := ev.msg.(tea.QuitMsg); quit {
				return m, nil
			}
			next, cmd := m.Update(ev.msg)
			nm, ok := next.(Model)
			if !ok {
				return m, fmt.Errorf("headless: Update returned %T, which cannot report whether it waits", next)
			}
			m = nm
			if cfg.onUpdate != nil {
				cfg.onUpdate(m)
			}
			// What a re-poll starts on a waiting model is more re-polling.
			// Once the model is busy again its commands count like any other.
			if m.Waiting() && (ev.idle || cfg.recurring(ev.msg)) {
				if cmd != nil {
					held = append(held, cmd)
				}
				continue
			}
			start(cmd, false)
		}
	}
}

// execute runs cmd to completion, expanding batches (concurrently) and
// sequences (in order) the way Bubble Tea does, and emits every message.
func (d driver) execute(cmd tea.Cmd, emit func(tea.Msg)) {
	if cmd == nil || d.stopped() {
		return
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var wg sync.WaitGroup
		for _, c := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.execute(c, emit)
			}()
		}
		wg.Wait()
		return
	}
	if seq, ok := sequenceOf(msg); ok {
		for _, c := range seq {
			d.execute(c, emit)
		}
		return
	}
	emit(msg)
}

func (d driver) report(ev event) {
	select {
	case d.events <- ev:
	case <-d.stop:
	}
}

func (d driver) stopped() bool {
	select {
	case <-d.stop:
		return true
	default:
		return false
	}
}

var cmdSliceType = reflect.TypeOf([]tea.Cmd(nil))

// sequenceOf recognizes the message of tea.Sequence, whose type Bubble Tea
// does not export: a named slice of commands that is not a BatchMsg.
func sequenceOf(msg tea.Msg) ([]tea.Cmd, bool) {
	if msg == nil {
		return nil, false
	}
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || !v.Type().ConvertibleTo(cmdSliceType) {
		return nil, false
	}
	return v.Convert(cmdSliceType).Interface().([]tea.Cmd), true
}

// Run drives the promotion flow from cmd until it waits for a decision.
func Run(ctx context.Context, m app.Model, cmd tea.Cmd) (app.Model, error) {
	return RunWithOptions(ctx, m, cmd)
}

// RunWithOptions drives the promotion flow from cmd until it waits for a
// decision, applying any additional Drive options (such as WithOnUpdate).
func RunWithOptions(ctx context.Context, m app.Model, cmd tea.Cmd, opts ...Option) (app.Model, error) {
	allOpts := make([]Option, 0, len(opts)+1)
	allOpts = append(allOpts, WithRecurring(app.Recurring))
	allOpts = append(allOpts, opts...)
	final, err := Drive(ctx, m, cmd, allOpts...)
	// The app model's Update always returns an app.Model.
	return final.(app.Model), err
}

// Prepare starts a fresh model and takes it to the plan preview of sel, as if
// the user had typed the ticket and picked the commits and the target. A
// choice that cannot be made is returned as the error, with the model on the
// screen that refused it.
func Prepare(ctx context.Context, m app.Model, sel app.Selection) (app.Model, error) {
	return PrepareWithOptions(ctx, m, sel)
}

// PrepareWithOptions is Prepare with additional Drive options.
func PrepareWithOptions(ctx context.Context, m app.Model, sel app.Selection, opts ...Option) (app.Model, error) {
	m, err := RunWithOptions(ctx, m, m.Init(), opts...)
	if err != nil {
		return m, err
	}
	return SelectWithOptions(ctx, m, sel, opts...)
}

// Select takes a model that has run its Init to the plan preview of sel.
func Select(ctx context.Context, m app.Model, sel app.Selection) (app.Model, error) {
	return SelectWithOptions(ctx, m, sel)
}

// SelectWithOptions is Select with additional Drive options.
func SelectWithOptions(ctx context.Context, m app.Model, sel app.Selection, opts ...Option) (app.Model, error) {
	for step := 0; step < maxSelectionSteps; step++ {
		next, cmd, done, err := m.ApplySelection(sel)
		if err != nil || done {
			return next, err
		}
		if m, err = RunWithOptions(ctx, next, cmd, opts...); err != nil {
			return m, err
		}
	}
	return m, errors.New("headless: the selection did not reach the plan preview")
}

// Start starts a fresh model and takes it past its prerequisites, to where
// the TUI shows its menu (or offers a run in flight): the repository and its
// runs have been read and nothing has been chosen. A blocking prerequisite is
// the error. Uncommitted changes are accepted only in the files of the commit
// a cherry-pick in progress is applying, which is how a run held on a
// conflict looks; any other changed file is named in the error.
func Start(ctx context.Context, m app.Model) (app.Model, error) {
	return StartWithOptions(ctx, m)
}

// StartWithOptions is Start with additional Drive options.
func StartWithOptions(ctx context.Context, m app.Model, opts ...Option) (app.Model, error) {
	m, err := RunWithOptions(ctx, m, m.Init(), opts...)
	if err != nil {
		return m, err
	}
	next, cmd, dirty, err := m.PassPrereqs()
	if err != nil {
		return m, err
	}
	if m, err = RunWithOptions(ctx, next, cmd, opts...); err != nil {
		return m, err
	}
	if !m.PickInProgress() {
		return m, dirty
	}
	stray, err := m.StrayChanges(ctx)
	if err != nil {
		return m, err
	}
	if len(stray) > 0 {
		return m, fmt.Errorf("uncommitted changes outside the cherry-pick in progress: %s; commit, stash or discard them first",
			strings.Join(stray, ", "))
	}
	return m, nil
}
