package engine

import (
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
)

// tanktemp sends a sweep as three messages with one timestamp: the meter's
// sweep reading, then each tank's state. The state is pending until every
// tank (that isn't stale) has swept at that time, so the publisher can send
// one state per sweep (the owner, 24 Nov 2026).
func TestSweepPending(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0.Add(-time.Hour)}
	lowFeed(t, e, t0, rightLow)
	if e.State().SweepPending {
		t.Error("both tanks swept at t0: pending")
	}
	at := t0.Add(30 * time.Second)
	e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	if !e.State().SweepPending {
		t.Error("the meter's sweep reading, no tank yet: not pending")
	}
	if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
		t.Fatal(err)
	}
	if !e.State().SweepPending {
		t.Error("the left tank swept, the right not yet: not pending")
	}
	r := rightLow
	if _, err := e.TankState(sweep(right, at, &r[0], &r[1], &r[2], &r[3], &r[4])); err != nil {
		t.Fatal(err)
	}
	if e.State().SweepPending {
		t.Error("both tanks swept: pending")
	}
	// A litre is no sweep: its state goes at once.
	for _, x := range m.litre(at.Add(5*time.Second), 2*time.Second) {
		e.Meter(x)
		if e.State().SweepPending {
			t.Errorf("a %s meter message: pending", x.Trigger)
		}
	}
}

// A tank that has gone silent while tanktemp sweeps on (a dead bus, or a
// tank whose messages stopped) isn't waited for once it is stale, so it
// can't hold every sweep's state.
func TestSweepPendingSkipsATankThatWentSilent(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0.Add(-time.Hour)}
	lowFeed(t, e, t0, rightLow)
	// The left tank sweeps every 30 s; the right sends nothing more.
	for at := t0.Add(30 * time.Second); !at.After(t0.Add(e.cfg.Thermal.StaleAfter + time.Minute)); at = at.Add(30 * time.Second) {
		e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
			t.Fatal(err)
		}
		stale := at.Sub(t0) > e.cfg.Thermal.StaleAfter
		if got := e.State().SweepPending; got == stale {
			t.Errorf("sweep at +%v, the right tank stale %v: pending %v", at.Sub(t0), stale, got)
		}
	}
}

// The first sweep after tanktemp has sent none for longer than StaleAfter
// (an outage, or a restart) waits for every tank heard from, though all
// are stale by then: they come back together, so State still goes out
// once, complete (sweeney/washhouse#34). Before, the first tank's state
// published State with the other missing, then the other's published it
// again.
func TestSweepPendingWaitsForEveryTankAfterAnOutage(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0.Add(-time.Hour)}
	lowFeed(t, e, t0, rightLow)
	at := t0.Add(97 * time.Minute) // tanktemp silent since t0
	e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	if !e.State().SweepPending {
		t.Error("the meter's reading after the outage, no tank yet: not pending")
	}
	if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
		t.Fatal(err)
	}
	if !e.State().SweepPending {
		t.Error("the left tank back, the right not yet: not pending")
	}
	r := rightLow
	if _, err := e.TankState(sweep(right, at, &r[0], &r[1], &r[2], &r[3], &r[4])); err != nil {
		t.Fatal(err)
	}
	if e.State().SweepPending {
		t.Error("both tanks back: still pending")
	}
}

// A tank that doesn't come back after an outage holds only that first
// sweep, and only up to the usual bound; the next sweep, 30 s on, is no
// longer after an outage, so the tank, stale, isn't waited for.
func TestSweepPendingAfterAnOutageIsBounded(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0.Add(-time.Hour)}
	lowFeed(t, e, t0, rightLow)
	at := t0.Add(97 * time.Minute)
	for i, sw := range []time.Time{at, at.Add(30 * time.Second)} {
		e.Meter(m.msg(sw, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		if _, err := e.TankState(sweep(left, sw, f(15), f(20), f(45), f(50), f(55))); err != nil {
			t.Fatal(err)
		}
		if want := i == 0; e.State().SweepPending != want {
			t.Errorf("sweep %d after the outage, only the left back: pending %v, want %v", i+1, !want, want)
		}
	}
	e = newEngine(t, planConfig())
	lowFeed(t, e, t0, rightLow)
	e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	e.Tick(at.Add(e.cfg.Thermal.StaleAfter + time.Second))
	if e.State().SweepPending {
		t.Error("the first sweep after the outage still pending past StaleAfter")
	}
}

// Real gaps between tanktemp's sweeps land near StaleAfter (2 min), not
// at an hour: these are gaps seen on the wire (tanktemp's review of #38).
// Up to StaleAfter every tank is still fresh, so the normal rule waits for
// them; past it the outage rule does. Either way the sweep's state waits
// for the right tank, and the two rules hand over at StaleAfter.
func TestSweepPendingAcrossTheOutageThreshold(t *testing.T) {
	for _, c := range []struct {
		gap    time.Duration
		outage bool
	}{
		{2 * time.Minute, false},  // a few sweeps lost: the normal rule
		{150 * time.Second, true}, // just past the threshold: the outage rule
		{211 * time.Second, true}, // a short Wi-Fi drop
		{450 * time.Second, true},
	} {
		e := newEngine(t, planConfig())
		if e.cfg.Thermal.StaleAfter != 2*time.Minute {
			t.Fatalf("StaleAfter %v: the gaps are set against 2 min", e.cfg.Thermal.StaleAfter)
		}
		m := &meterSim{since: t0.Add(-time.Hour)}
		lowFeed(t, e, t0, rightLow)
		at := t0.Add(c.gap)
		e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		if e.afterOutage != c.outage {
			t.Errorf("a %v gap: after an outage %v, want %v", c.gap, e.afterOutage, c.outage)
		}
		if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
			t.Fatal(err)
		}
		if !e.State().SweepPending {
			t.Errorf("a %v gap, the left tank back, the right not yet: not pending", c.gap)
		}
		r := rightLow
		if _, err := e.TankState(sweep(right, at, &r[0], &r[1], &r[2], &r[3], &r[4])); err != nil {
			t.Fatal(err)
		}
		if e.State().SweepPending {
			t.Errorf("a %v gap, both tanks back: still pending", c.gap)
		}
	}
}

// A behaviour reload carries whether the latest sweep came after an outage
// (TakeSweep, tanktemp's review of #38): the replay of the latest inputs
// doesn't decide it again. Both tanks have gone silent while tanktemp's
// meter sweeps on; the replay has the tanks' last states, minutes old,
// then the meter's latest sweep reading, which on its own looks like the
// first sweep after an outage and would hold State for the tanks.
func TestAReloadKeepsWhetherTheSweepIsAfterAnOutage(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	m := &meterSim{since: t0.Add(-time.Hour)}
	lowFeed(t, e, t0, rightLow)
	var at time.Time
	for at = t0.Add(30 * time.Second); !at.After(t0.Add(c.Thermal.StaleAfter + 2*time.Minute)); at = at.Add(30 * time.Second) {
		e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	}
	if e.State().SweepPending {
		t.Fatal("before the reload: pending, with both tanks stale and the meter sweeping")
	}
	n := newEngine(t, c)
	n.TakeSweep(e)
	lowFeed(t, n, t0, rightLow) // the replay of the latest, in order
	n.Meter(m.msg(at.Add(-30*time.Second), tanktemp.TriggerSweep, tanktemp.LevelOpen))
	if n.State().SweepPending {
		t.Error("after the reload: pending, the replayed sweep taken as after an outage")
	}
}

// A lone meter sweep reading with no tank states after it (a sweep
// cancelled at shutdown, tanktemp's last reading at SHUTDOWN, a lost tank
// message) mustn't hold State indefinitely: the hold ends StaleAfter past
// the sweep's time, and tanktemp's status or the programmer end it at once
// (tanktemp's review of #14).
func TestSweepPendingIsBounded(t *testing.T) {
	setup := func() *Engine {
		e := newEngine(t, planConfig())
		lowFeed(t, e, t0, rightLow)
		m := &meterSim{since: t0.Add(-time.Hour)}
		e.Meter(m.msg(t0.Add(30*time.Second), tanktemp.TriggerSweep, tanktemp.LevelOpen))
		if !e.State().SweepPending {
			t.Fatal("a lone meter sweep reading: not pending")
		}
		return e
	}
	e := setup()
	// The clock moves event time only after a silence; a minute past the
	// bound is past both.
	e.Tick(t0.Add(30*time.Second + e.cfg.Thermal.StaleAfter + time.Minute))
	if e.State().SweepPending {
		t.Error("still pending after the clock moved on")
	}
	e = setup()
	e.Status(tanktemp.Status{Online: false, Event: tanktemp.EventShutdown})
	if e.State().SweepPending {
		t.Error("still pending after tanktemp's status")
	}
	e = setup()
	e.BoilerEvent(boiler.Event{Timestamp: t0.Add(31 * time.Second), HW: boiler.On, CH: boiler.Off})
	if e.State().SweepPending {
		t.Error("still pending after a programmer event")
	}
	// A room reading doesn't end it; the bound does.
	e = setup()
	e.Ambient(t0.Add(31*time.Second), 18)
	if !e.State().SweepPending {
		t.Error("a room reading ended the hold")
	}
	e.Tick(t0.Add(31*time.Second + e.cfg.Thermal.StaleAfter + time.Minute))
	if e.State().SweepPending {
		t.Error("still pending past StaleAfter")
	}
}

// A tank state the model refuses (too few probes) still counts as that
// tank's part of the sweep.
func TestARefusedSweepCountsForTheSweep(t *testing.T) {
	e := newEngine(t, planConfig())
	lowFeed(t, e, t0, rightLow)
	at := t0.Add(30 * time.Second)
	if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.TankState(sweep(right, at, f(40), nil, nil, nil, nil)); err == nil {
		t.Fatal("a one-probe sweep: no error")
	}
	if e.State().SweepPending {
		t.Error("the right tank's refused state didn't count: still pending")
	}
}
