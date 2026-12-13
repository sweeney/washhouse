package engine

import (
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
)

// The programmer applies inputs in time order: an older one changes
// nothing, an equal or later one sets both switches.
func TestProgrammerOrder(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	if !p.apply(t0, boiler.On, boiler.Off) || p.hw != boiler.On || p.ch != boiler.Off {
		t.Fatalf("first: %+v", p)
	}
	if p.apply(t0.Add(-time.Second), boiler.Off, boiler.On) || p.hw != boiler.On {
		t.Errorf("older applied: %+v", p)
	}
	if !p.apply(t0, boiler.Off, boiler.On) || p.hw != boiler.Off || p.ch != boiler.On {
		t.Errorf("equal: %+v", p)
	}
}

// A heartbeat's interval applies unless the heartbeat is older.
func TestProgrammerInterval(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	p.apply(t0, boiler.On, boiler.On)
	p.setInterval(t0.Add(-time.Second), 5*time.Minute)
	if p.interval != time.Minute {
		t.Errorf("older heartbeat set the interval: %v", p.interval)
	}
	p.setInterval(t0, 5*time.Minute)
	if p.interval != 5*time.Minute {
		t.Errorf("interval %v", p.interval)
	}
}

// Silence: unknown once now is more than missed intervals past the later
// of the last input and the clock's start, dated at that limit, once; not
// before tanktemp starts the clock, nor before any input; and nothing to
// change when both are unknown already.
func TestProgrammerSilence(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	p := newProgrammer(time.Minute, 2.5)
	if _, ok := p.silence(t0.Add(time.Hour), t0); ok {
		t.Error("silent before any input")
	}
	p.apply(t0, boiler.On, boiler.Off)
	if _, ok := p.silence(t0.Add(time.Hour), time.Time{}); ok {
		t.Error("silent before the clock started")
	}
	started := t0.Add(time.Minute)
	if _, ok := p.silence(started.Add(150*time.Second), started); ok {
		t.Error("silent at the limit")
	}
	at, ok := p.silence(started.Add(151*time.Second), started)
	if !ok || !at.Equal(started.Add(150*time.Second)) {
		t.Errorf("silence %v %v, want at the limit from the clock's start", at, ok)
	}
	if _, ok := p.silence(started.Add(time.Hour), started); ok {
		t.Error("silent twice")
	}
	p.apply(t0.Add(time.Hour), boiler.Unknown, boiler.Unknown)
	if _, ok := p.silence(t0.Add(2*time.Hour), started); ok {
		t.Error("silence changed switches already unknown")
	}
}
