package thermal

import (
	"testing"
	"time"
)

// A metered draw makes every tank drawing from its start until DrawingHold
// after its end.
func TestDrawingWhileMeteredAndSettling(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	_, tl := s.ramp(tr, left, t0, 15*time.Minute, 30*time.Second, 50, -0.1)
	_, tr2 := s.ramp(tr, right, t0, 15*time.Minute, 30*time.Second, 40, -0.1)
	start := t0.Add(15 * time.Minute)
	ev := tr.MeteredDraw(start, true)
	sc := ofType(ev, EventStateChanged)
	if len(sc) != 2 || sc[0].State != StateDrawing || sc[1].State != StateDrawing || !sc[0].At.Equal(start) {
		t.Fatalf("draw start: %+v", ev)
	}
	// The draw takes heat out fast: that is the draw's energy (draw
	// attribution), so the tank's power is unknown meanwhile.
	ev, _ = s.ramp(tr, left, start, 5*time.Minute, 10*time.Second, tl, -20)
	_, _ = s.ramp(tr, right, start, 5*time.Minute, 10*time.Second, tr2, -20)
	if len(ev) != 0 {
		t.Fatalf("events during the draw: %+v", ev)
	}
	st := mustStatus(t, tr, left)
	if st.State != StateDrawing || st.Source != SourceNone || st.PowerKW != nil {
		t.Fatalf("during the draw: %+v", st)
	}
	end := start.Add(5 * time.Minute)
	if ev := tr.MeteredDraw(end, false); len(ev) != 0 {
		t.Fatalf("draw end, inside settle: %+v", ev)
	}
	if ev := tr.Tick(end.Add(cfg.DrawingHold)); len(ev) != 0 || lastState(t, tr, left) != StateDrawing {
		t.Fatalf("at the end of settle: %s %+v", lastState(t, tr, left), ev)
	}
	ev = tr.Tick(end.Add(cfg.DrawingHold + time.Second))
	sc = ofType(ev, EventStateChanged)
	if len(sc) != 2 || sc[0].State != StateCooling || sc[0].Prev != StateDrawing {
		t.Fatalf("after settle: %+v", ev)
	}
}

// A draw before the tank's power is known is still drawing.
func TestDrawingBeforePowerIsKnown(t *testing.T) {
	s := newSynth(t)
	tr := newTracker(t, planConfig())
	s.ramp(tr, left, t0, time.Minute, 30*time.Second, 50, 0)
	tr.MeteredDraw(t0.Add(time.Minute), true)
	if st := lastState(t, tr, left); st != StateDrawing {
		t.Fatalf("state %s", st)
	}
}

// A stale tank is unknown even while a draw runs.
func TestStaleBeatsDrawing(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	s.ramp(tr, left, t0, 15*time.Minute, 30*time.Second, 50, 0)
	last := mustStatus(t, tr, left).At
	tr.MeteredDraw(last.Add(time.Second), true)
	tr.Tick(last.Add(cfg.StaleAfter + time.Second))
	if st := lastState(t, tr, left); st != StateUnknown {
		t.Fatalf("state %s", st)
	}
}

// A draw during a reheat: drawing while it runs, then heating again, with no
// heating_ended/started in between, although the power window still holds
// the draw's loss for a while after it.
func TestDrawDuringAReheatHoldsHeating(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	tr.Programmer(t0, on, off)
	_, c := s.ramp(tr, left, t0, 20*time.Minute, 30*time.Second, 40, 3)
	if lastState(t, tr, left) != StateHeating {
		t.Fatal("not heating")
	}
	start := t0.Add(20 * time.Minute)
	var ev []Event
	ev = append(ev, tr.MeteredDraw(start, true)...)
	e, c := s.ramp(tr, left, start, 4*time.Minute, 10*time.Second, c, -15)
	ev = append(ev, e...)
	end := start.Add(4 * time.Minute)
	ev = append(ev, tr.MeteredDraw(end, false)...)
	e, _ = s.ramp(tr, left, end, 30*time.Minute, 30*time.Second, c, 3)
	ev = append(ev, e...)
	if n := len(ofType(ev, EventHeatingEnded)) + len(ofType(ev, EventHeatingStarted)); n != 0 {
		t.Fatalf("heating events across the draw: %+v", ev)
	}
	var states []State
	for _, e := range ofType(ev, EventStateChanged) {
		states = append(states, e.State)
	}
	if len(states) != 2 || states[0] != StateDrawing || states[1] != StateHeating {
		t.Fatalf("states %v, want drawing then heating", states)
	}
	if st := mustStatus(t, tr, left); st.State != StateHeating || st.Source != SourceHW {
		t.Fatalf("after: %+v", st)
	}
}

// After a draw, a window that still holds the draw doesn't decide heating:
// the fitting or mixing gain after it isn't a reheat.
func TestNoHeatingJudgedFromADrawWindow(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	_, c := s.ramp(tr, left, t0, 15*time.Minute, 30*time.Second, 50, -0.1)
	start := t0.Add(15 * time.Minute)
	tr.MeteredDraw(start, true)
	// The probes lag the meter: the drop lands late, and the window then
	// shows a steep rise from its trough.
	_, c = s.ramp(tr, left, start, 2*time.Minute, 10*time.Second, c, 0)
	end := start.Add(2 * time.Minute)
	tr.MeteredDraw(end, false)
	_, c = s.ramp(tr, left, end, 30*time.Second, 10*time.Second, c, -40)
	ev, _ := s.ramp(tr, left, end.Add(30*time.Second), cfg.PowerWindow, 10*time.Second, c, 2)
	if hs := ofType(ev, EventHeatingStarted); len(hs) != 0 {
		t.Fatalf("heating judged from a window with the draw in it: %+v", hs)
	}
	// Once the window is clear of the draw and its catch-up (PowerWaitAfterDraw),
	// a real gain is heating.
	ev, _ = s.ramp(tr, left, end.Add(30*time.Second+cfg.PowerWindow), cfg.PowerWaitAfterDraw+5*time.Minute, 10*time.Second, c+2/kwhPerK*cfg.PowerWindow.Hours(), 2)
	if hs := ofType(ev, EventHeatingStarted); len(hs) != 1 {
		t.Fatalf("no heating once clear: %+v", ev)
	}
}

// After a draw, the bulk probes keep falling for about ten minutes with no
// flow: the inlet plume settling, and the probes' lag (the right tank's
// energy fell 1 kWh in the 12 minutes after the 50 L shower). That isn't
// heat lost, so power is
// unknown, and heating isn't judged, until the power window starts
// PowerWaitAfterDraw after the draw's end. During the draw too: its extraction is
// the draw's energy, reported by the draw attribution, not a tank power.
func TestPowerUnknownWhileItsWindowHoldsADrawOrItsCatchUp(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	_, c := s.ramp(tr, right, t0, 15*time.Minute, 30*time.Second, 50, -0.1)
	if st := mustStatus(t, tr, right); st.PowerKW == nil {
		t.Fatal("no power before the draw")
	}
	start := t0.Add(15 * time.Minute)
	tr.MeteredDraw(start, true)
	_, c = s.ramp(tr, right, start, 5*time.Minute, 30*time.Second, c, -20)
	if st := mustStatus(t, tr, right); st.PowerKW != nil {
		t.Errorf("power %v during the draw, want unknown", *st.PowerKW)
	}
	end := start.Add(5 * time.Minute)
	tr.MeteredDraw(end, false)
	// The catch-up: still falling fast after the meter stopped.
	_, c = s.ramp(tr, right, end, cfg.PowerWaitAfterDraw, 30*time.Second, c, -6)
	if st := mustStatus(t, tr, right); st.PowerKW != nil || st.State == StateCooling && st.PowerKW != nil {
		t.Errorf("power %v inside PowerWaitAfterDraw, want unknown", *st.PowerKW)
	}
	// A full window after PowerWaitAfterDraw: known again, and the real loss.
	s.ramp(tr, right, end.Add(cfg.PowerWaitAfterDraw), cfg.PowerWindow+time.Minute, 30*time.Second, c, -0.1)
	st := mustStatus(t, tr, right)
	if st.PowerKW == nil || *st.PowerKW < -0.3 || *st.PowerKW > 0 {
		t.Errorf("after the settle: power %v, want about -0.1 kW", st.PowerKW)
	}
	if st.State != StateCooling {
		t.Errorf("after the settle: state %s, want cooling", st.State)
	}
}

// Once a sweep is past the draw's end + PowerWaitAfterDraw, the samples from inside
// the settle are dropped, as for a probe-set change, so power returns after
// about PowerWaitAfterDraw + PowerMinSpan, not PowerWaitAfterDraw + PowerWindow. With the
// plan config and 30 s sweeps from the draw's end: the first sample kept is
// at end + 12.5 min, so the first known power is at end + 17.5 min.
func TestPowerReturnsAfterSettlePlusMinSpan(t *testing.T) {
	cfg := planConfig()
	s := newSynth(t)
	tr := newTracker(t, cfg)
	_, c := s.ramp(tr, right, t0, 15*time.Minute, 30*time.Second, 50, -0.1)
	start := t0.Add(15 * time.Minute)
	tr.MeteredDraw(start, true)
	_, c = s.ramp(tr, right, start, 5*time.Minute, 30*time.Second, c, -20)
	end := start.Add(5 * time.Minute)
	tr.MeteredDraw(end, false)
	_, c = s.ramp(tr, right, end, cfg.PowerWaitAfterDraw+30*time.Second, 30*time.Second, c, -6)
	var first time.Time
	for at := end.Add(cfg.PowerWaitAfterDraw + 30*time.Second); at.Before(end.Add(cfg.PowerWaitAfterDraw + cfg.PowerWindow + time.Minute)); at = at.Add(30 * time.Second) {
		c -= 0.1 / kwhPerK / 120
		if _, err := tr.Sweep(s.sweep(right, at, c)); err != nil {
			t.Fatal(err)
		}
		st := mustStatus(t, tr, right)
		if st.PowerKW == nil {
			continue
		}
		first = at
		if !near(*st.PowerKW, -0.1, 0.01) || st.State != StateCooling {
			t.Errorf("first power after the settle %v, state %s; want -0.1 kW, cooling (the catch-up dropped)", *st.PowerKW, st.State)
		}
		break
	}
	want := cfg.PowerWaitAfterDraw + 30*time.Second + cfg.PowerMinSpan
	if first.IsZero() || first.Sub(end) != want {
		t.Fatalf("power first known %v after the draw's end, want %v", first.Sub(end), want)
	}
}

// A tank's judgement is its heating decision without the draw: it holds
// under drawing (and its settle) as heating or cooling, as it was before
// the draw, and is unknown only when the tank is unknown (never judged,
// or stale). The system state is judged from it (sweeney/washhouse#25),
// so the minute after draw_ended isn't unknown.
func TestJudgementHoldsUnderDrawing(t *testing.T) {
	cfg := planConfig()
	for _, c := range []struct {
		name string
		kw   float64
		want State
	}{{"cooling", -0.1, StateCooling}, {"heating", 3, StateHeating}} {
		s := newSynth(t)
		tr := newTracker(t, cfg)
		tr.Programmer(t0, on, off)
		if j := mustStatus(t, tr, left).Judgement; j != StateUnknown {
			t.Errorf("%s: before any sweep, judgement %s, want unknown", c.name, j)
		}
		_, temp := s.ramp(tr, left, t0, 15*time.Minute, 30*time.Second, 40, c.kw)
		if st := mustStatus(t, tr, left); st.State != c.want || st.Judgement != c.want {
			t.Fatalf("%s: before the draw: %+v", c.name, st)
		}
		start := t0.Add(15 * time.Minute)
		tr.MeteredDraw(start, true)
		s.ramp(tr, left, start, 2*time.Minute, 10*time.Second, temp, -20)
		if st := mustStatus(t, tr, left); st.State != StateDrawing || st.Judgement != c.want {
			t.Errorf("%s: during the draw: state %s judgement %s, want drawing and %s", c.name, st.State, st.Judgement, c.want)
		}
		end := start.Add(2 * time.Minute)
		tr.MeteredDraw(end, false)
		tr.Tick(end.Add(cfg.DrawingHold / 2))
		if st := mustStatus(t, tr, left); st.State != StateDrawing || st.Judgement != c.want {
			t.Errorf("%s: in the settle: state %s judgement %s, want drawing and %s", c.name, st.State, st.Judgement, c.want)
		}
		tr.Tick(end.Add(cfg.StaleAfter + time.Second))
		if st := mustStatus(t, tr, left); st.State != StateUnknown || st.Judgement != StateUnknown {
			t.Errorf("%s: stale: state %s judgement %s, want unknown for both", c.name, st.State, st.Judgement)
		}
	}
}
