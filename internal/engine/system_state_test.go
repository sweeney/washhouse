package engine

import (
	"testing"
	"time"
)

// The system's state from its inputs: drawing first, then heating, then
// cold or cooling, else unknown; a change dated at event time, but
// drawing at its draw's start, never before the last change; cold set
// within onK of the room, cleared only past onK + margin, judged only
// while every tank is cooling and settled, and cleared by heating.
func TestSystemJudge(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	j := newSystemJudge(3, 2)
	if j.state != SystemUnknown {
		t.Fatalf("starts %v", j.state)
	}
	cool := func(warmest float64) systemInputs {
		return systemInputs{cooling: true, settled: true, warmest: warmest, room: 20, roomOK: true}
	}
	steps := []struct {
		at   time.Time
		in   systemInputs
		want SystemState
		cold bool
		date time.Time // the change's date; zero: no change
	}{
		{t0, systemInputs{}, SystemUnknown, false, time.Time{}},
		{t0.Add(time.Minute), cool(30), SystemCooling, false, t0.Add(time.Minute)},
		{t0.Add(2 * time.Minute), cool(23), SystemCold, true, t0.Add(2 * time.Minute)},
		{t0.Add(3 * time.Minute), cool(25), SystemCold, true, time.Time{}},                                                         // inside the margin
		{t0.Add(4 * time.Minute), systemInputs{cooling: true, warmest: 30, room: 20, roomOK: true}, SystemCold, true, time.Time{}}, // not settled: held
		{t0.Add(5 * time.Minute), cool(25.1), SystemCooling, false, t0.Add(5 * time.Minute)},
		{t0.Add(6 * time.Minute), systemInputs{drawing: true, drawStart: t0.Add(5*time.Minute + 30*time.Second)}, SystemDrawing, false, t0.Add(5*time.Minute + 30*time.Second)},
		{t0.Add(7 * time.Minute), cool(22), SystemCold, true, t0.Add(7 * time.Minute)},
		{t0.Add(8 * time.Minute), systemInputs{drawing: true, drawStart: t0}, SystemDrawing, true, t0.Add(7 * time.Minute)}, // never back
		{t0.Add(9 * time.Minute), systemInputs{heating: true, warmest: 22, room: 20, roomOK: true}, SystemHeating, false, t0.Add(9 * time.Minute)},
		{t0.Add(10 * time.Minute), systemInputs{cooling: true, settled: true, warmest: 22}, SystemCooling, false, t0.Add(10 * time.Minute)}, // no room: cold not judged
	}
	for i, s := range steps {
		c, ok := j.judge(s.at, s.in)
		if j.state != s.want || j.cold != s.cold {
			t.Fatalf("step %d: %v cold %v, want %v cold %v", i, j.state, j.cold, s.want, s.cold)
		}
		if ok != !s.date.IsZero() || (ok && (!c.Since.Equal(s.date) || c.State != s.want || !j.since.Equal(s.date))) {
			t.Fatalf("step %d: change %+v %v, want dated %v", i, c, ok, s.date)
		}
	}
}
