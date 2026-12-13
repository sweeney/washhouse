package engine

import (
	"testing"
	"time"
)

// A sweep is pending while a tank heard from, not stale at the sweep's
// time, hasn't swept at it yet; after an outage every tank heard from is
// waited for. The hold ends with end, or once the sweep is older than
// stale.
func TestSweepGroup(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	stale := 2 * time.Minute
	g := newSweepGroup(stale)
	if g.pending(t0, nil) {
		t.Error("pending before any sweep")
	}
	g.in(t0) // the first sweep of all counts as after an outage
	if !g.afterOutage || !g.pending(t0, []time.Time{t0.Add(-time.Hour)}) {
		t.Error("first sweep: a tank heard long ago is waited for")
	}
	if g.pending(t0, []time.Time{t0}) {
		t.Error("every tank has swept: pending")
	}
	g.in(t0.Add(30 * time.Second))
	at := t0.Add(30 * time.Second)
	if g.afterOutage {
		t.Error("30 s after the last: after an outage")
	}
	if !g.pending(at, []time.Time{at, t0}) {
		t.Error("a tank 30 s behind isn't waited for")
	}
	if g.pending(at, []time.Time{at, at.Add(-stale - time.Second)}) {
		t.Error("a stale tank holds the sweep")
	}
	if g.pending(at.Add(stale+time.Second), []time.Time{at, t0}) {
		t.Error("held past stale")
	}
	g.end()
	if g.pending(at, []time.Time{at, t0}) {
		t.Error("held after end")
	}
	g.in(t0) // an older sweep's input changes nothing but the hold
	if g.last != at {
		t.Errorf("last went back: %v", g.last)
	}
	g.in(at.Add(stale + time.Second))
	if !g.afterOutage {
		t.Error("more than stale after the last: not after an outage")
	}
}
