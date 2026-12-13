package engine

import (
	"math"
	"testing"
	"time"
)

// A reading older than the latest is refused; the latest is shown only
// while it is no older than the limit.
func TestRoomLatest(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	r := newRoom(time.Hour)
	if _, ok := r.latest(t0, time.Minute); ok {
		t.Error("a reading before any")
	}
	if !r.take(t0, 15) || r.take(t0.Add(-time.Second), 20) {
		t.Fatal("take order")
	}
	if c, ok := r.latest(t0.Add(time.Minute), time.Minute); !ok || c != 15 {
		t.Errorf("at the limit: %v %v", c, ok)
	}
	if _, ok := r.latest(t0.Add(time.Minute+time.Second), time.Minute); ok {
		t.Error("past the limit")
	}
}

// The smoothed room: the first reading seeds it; a later one moves it
// 1 − exp(−Δt/τ) of the way, Δt capped at τ; a reading at the same time,
// or one not a number, leaves it.
func TestRoomSmoothed(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	tau := time.Hour
	r := newRoom(tau)
	if _, ok := r.smoothed(); ok {
		t.Error("smoothed before any reading")
	}
	r.take(t0, math.NaN())
	if _, ok := r.smoothed(); ok {
		t.Error("NaN seeded it")
	}
	r.take(t0, 10)
	r.take(t0, 30)
	if c, _ := r.smoothed(); c != 10 {
		t.Errorf("same time moved it: %v", c)
	}
	r.take(t0.Add(30*time.Minute), 20)
	want := 10 + (1-math.Exp(-0.5))*10
	if c, _ := r.smoothed(); math.Abs(c-want) > 1e-9 {
		t.Errorf("half τ: %v, want %v", c, want)
	}
	r.take(t0.Add(30*time.Hour), 0)
	want2 := want + (1-math.Exp(-1))*(0-want)
	if c, _ := r.smoothed(); math.Abs(c-want2) > 1e-9 {
		t.Errorf("a long gap: %v, want %v (capped at τ)", c, want2)
	}
}
