package engine

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/thermal"
)

// The system state (docs/WIRE.md, System state; sweeney/washhouse#25):
// drawing > heating > cold > cooling > unknown, judged from the meter's
// draw and each tank's held judgement; cold against a smoothed room.

// sweepBoth gives e a sweep of each tank every step from from to to
// (inclusive), each uniform at temp(id, at), with a room reading at each
// sweep when room isn't nil, and returns the events.
func sweepBoth(t *testing.T, e *Engine, from, to time.Time, step time.Duration,
	temp func(id string, at time.Time) float64, room func(at time.Time) float64) []Event {
	t.Helper()
	var ev []Event
	for at := from; !at.After(to); at = at.Add(step) {
		if room != nil {
			ev = append(ev, e.Ambient(at, room(at))...)
		}
		for _, id := range []string{left, right} {
			x, err := e.TankState(uniform(id, at, temp(id, at)))
			if err != nil {
				t.Fatal(err)
			}
			ev = append(ev, x...)
		}
	}
	return ev
}

func steady(c float64) func(string, time.Time) float64 {
	return func(string, time.Time) float64 { return c }
}

// warmest is the highest mean_c of the tanks, as cold compares it.
func warmest(t *testing.T, e *Engine) float64 {
	t.Helper()
	m := math.Inf(-1)
	for _, ts := range e.State().Tanks {
		if ts.MeanC == nil {
			t.Fatalf("tank %s has no mean_c", ts.DeviceID)
		}
		m = math.Max(m, *ts.MeanC)
	}
	return m
}

func changes(ev []Event) []Event { return ofType(ev, EventSystemStateChanged) }

func sinceOf(s State) string {
	if s.SystemSince == nil {
		return "nil"
	}
	return s.SystemSince.Format(time.RFC3339Nano)
}

// quickRoom is planConfig with the room's smoothing short enough that the
// smoothed room is the reading, for tests of the thresholds alone.
func quickRoom() settings {
	c := planConfig()
	c.ColdAmbientTau = time.Second
	return c
}

// Before anything is judged the system is unknown, with no since. The
// first judgement is a change like any other: an event from unknown, and
// state_since its time.
func TestSystemStateStartsUnknown(t *testing.T) {
	e := newEngine(t, planConfig())
	if s := e.State(); s.System != SystemUnknown || s.SystemSince != nil {
		t.Fatalf("at the start: %s since %s, want unknown since nil", s.System, sinceOf(s))
	}
	ev := changes(sweepBoth(t, e, t0, t0.Add(6*time.Minute), 30*time.Second, steady(50), nil))
	s := e.State()
	if len(ev) != 1 || ev[0].System.Prev != SystemUnknown || ev[0].System.State != SystemCooling ||
		!ev[0].System.Since.Equal(ev[0].At) || s.System != SystemCooling || s.SystemSince == nil || !s.SystemSince.Equal(ev[0].At) {
		t.Fatalf("first judgement: events %+v, state %s since %s; want one unknown→cooling, since its time", ev, s.System, sinceOf(s))
	}
	if ev[0].At.Before(t0.Add(5 * time.Minute)) { // thermal's PowerMinSpan
		t.Errorf("judged at %v, before the tanks' power could be", ev[0].At)
	}
}

// record is the engine after one input of a timeline.
type record struct {
	at      time.Time
	sys     SystemState
	active  bool
	drawing bool // some tank's own state is drawing
}

// TestSystemDrawingIsTheMeters: drawing while active_draw is set, dated at
// the draw's first litre; after draw_ended the tanks are still drawing for
// a while, and the system is back to what it was (cooling here), never
// unknown: it is judged from each tank's held judgement, not its state.
func TestSystemDrawingIsTheMeters(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen)) // the baseline
	sweepBoth(t, e, t0, t0.Add(6*time.Minute), 30*time.Second, steady(50), nil)
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("before the draw: %s", s)
	}
	start := t0.Add(6*time.Minute + 5*time.Second)
	var litres []tanktemp.Meter
	for i := range 6 {
		litres = append(litres, m.litre(start.Add(time.Duration(i)*10*time.Second), 2*time.Second)...)
	}
	var ev []Event
	var recs []record
	note := func(x []Event) {
		ev = append(ev, x...)
		s := e.State()
		r := record{at: s.At, sys: s.System, active: s.ActiveDraw != nil}
		for _, ts := range s.Tanks {
			r.drawing = r.drawing || ts.State == thermal.StateDrawing
		}
		recs = append(recs, r)
	}
	next := t0.Add(6*time.Minute + 30*time.Second)
	for _, l := range litres {
		for ; next.Before(l.Timestamp); next = next.Add(30 * time.Second) {
			for _, id := range []string{left, right} {
				x, _ := e.TankState(uniform(id, next, 50))
				note(x)
			}
		}
		note(e.Meter(l))
	}
	for end := next.Add(5 * time.Minute); next.Before(end); next = next.Add(10 * time.Second) {
		note(e.Tick(next))
		if next.Sub(t0)%(30*time.Second) == 0 {
			for _, id := range []string{left, right} {
				x, _ := e.TankState(uniform(id, next, 50))
				note(x)
			}
		}
	}
	got := changes(ev)
	if len(got) != 2 || got[0].System.State != SystemDrawing || got[0].System.Prev != SystemCooling ||
		!got[0].At.Equal(start) || got[1].System.State != SystemCooling || got[1].System.Prev != SystemDrawing {
		t.Fatalf("changes %+v, want cooling→drawing at the first litre %v, then drawing→cooling", got, start)
	}
	tail := false
	for _, r := range recs {
		if r.sys == SystemUnknown {
			t.Errorf("at %v the system is unknown", r.at)
		}
		if (r.sys == SystemDrawing) != r.active {
			t.Errorf("at %v the system is %s with active_draw %v", r.at, r.sys, r.active)
		}
		tail = tail || (!r.active && r.drawing)
	}
	if !tail {
		t.Error("no moment after draw_ended with a tank still drawing: the test doesn't reach the case it is for")
	}
}

// A change to drawing is dated at the draw's first litre, unless the last
// change came after it: state_since never goes back.
func TestSystemDrawingNeverDatesBack(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	judged := t0.Add(5 * time.Minute) // the tanks' first judgement: PowerMinSpan of sweeps
	first := judged.Add(-2 * time.Second)
	var ev []Event
	for at := t0; !at.After(t0.Add(6 * time.Minute)); at = at.Add(30 * time.Second) {
		var after []tanktemp.Meter
		if at.Equal(judged) {
			// The first litre closes before the judging sweep; its open, and
			// the next litre that confirms the draw, come after it.
			l := m.litre(first, 2*time.Second)
			ev = append(ev, e.Meter(l[0])...)
			after = append(l[1:], m.litre(judged.Add(5*time.Second), 2*time.Second)...)
		}
		ev = append(ev, sweepBoth(t, e, at, at, time.Second, steady(50), nil)...)
		ev = append(ev, m.feed(e, after)...)
	}
	got := changes(ev)
	if len(got) < 2 || got[0].System.State != SystemCooling || got[1].System.State != SystemDrawing {
		t.Fatalf("changes %+v, want unknown→cooling then →drawing", got)
	}
	if !got[0].At.Equal(judged) || !got[1].At.Equal(judged) {
		t.Errorf("cooling dated %v, drawing %v: want both %v, never back to the first litre %v",
			got[0].At, got[1].At, judged, first)
	}
	if d := ofType(ev, EventDrawStarted); len(d) != 1 || !d[0].At.Equal(first) {
		t.Errorf("draw_started %+v, want one at the first litre %v", d, first)
	}
}

func (m *meterSim) feed(e *Engine, ms []tanktemp.Meter) []Event {
	var ev []Event
	for _, x := range ms {
		ev = append(ev, e.Meter(x)...)
	}
	return ev
}

// heating is the tanks' judgement, never the programmer's HW alone.
func TestSystemHeatingIsTheTanksNotTheProgrammer(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	sweepBoth(t, e, t0, t0.Add(8*time.Minute), 30*time.Second, steady(50), nil)
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("HW on, nothing gaining: %s, want cooling", s)
	}
	t1 := t0.Add(8*time.Minute + 30*time.Second)
	gain := func(id string, at time.Time) float64 {
		if id == right {
			return 50 + at.Sub(t1).Minutes()
		}
		return 50
	}
	ev := changes(sweepBoth(t, e, t1, t1.Add(10*time.Minute), 30*time.Second, gain, nil))
	if len(ev) != 1 || ev[0].System.State != SystemHeating || e.State().System != SystemHeating {
		t.Errorf("right gaining: changes %+v, state %s; want one →heating", ev, e.State().System)
	}
}

// A heating tank is a fact even when the other is blind; with none
// heating, a blind tank makes the system unknown.
func TestSystemHeatingBeatsABlindTank(t *testing.T) {
	e := newEngine(t, planConfig())
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	gain := func(at time.Time) float64 { return 40 + at.Sub(t0).Minutes() }
	var at time.Time
	for at = t0; at.Before(t0.Add(8 * time.Minute)); at = at.Add(30 * time.Second) {
		e.TankState(uniform(left, at, 50))
		e.TankState(uniform(right, at, gain(at)))
	}
	if s := e.State().System; s != SystemHeating {
		t.Fatalf("right gaining: %s", s)
	}
	for end := at.Add(3 * time.Minute); at.Before(end); at = at.Add(30 * time.Second) {
		e.TankState(blind(left, at, "bus_low"))
		e.TankState(uniform(right, at, gain(at)))
	}
	if s := e.State(); s.System != SystemHeating || s.Tanks[0].State != thermal.StateUnknown {
		t.Fatalf("left blind, right gaining: %s (left %s), want heating", s.System, s.Tanks[0].State)
	}
	top := gain(at)
	for end := at.Add(20 * time.Minute); at.Before(end); at = at.Add(30 * time.Second) {
		e.TankState(blind(left, at, "bus_low"))
		e.TankState(uniform(right, at, top))
	}
	if s := e.State(); s.System != SystemUnknown || s.Tanks[1].State != thermal.StateCooling {
		t.Errorf("left blind, right cooling: %s (right %s), want unknown", s.System, s.Tanks[1].State)
	}
}

// cold enters at cold_on_k above the room and leaves above cold_on_k +
// cold_margin_k, held between; a tank below the room is cold.
func TestColdHysteresis(t *testing.T) {
	c := quickRoom()
	e := newEngine(t, c)
	at := t0
	sweepBoth(t, e, at, at.Add(time.Minute), 30*time.Second, steady(20), nil)
	m := warmest(t, e)
	for _, step := range []struct {
		d    float64 // the warmest tank's mean_c above the room
		want SystemState
	}{
		{c.ColdOnK + 0.5, SystemCooling},
		{c.ColdOnK - 0.1, SystemCold},
		{c.ColdOnK + c.ColdMarginK - 0.1, SystemCold},
		{c.ColdOnK + c.ColdMarginK + 0.1, SystemCooling},
		{c.ColdOnK + 1, SystemCooling},
		{-6, SystemCold},
	} {
		at = at.Add(10 * time.Minute)
		room := m - step.d
		sweepBoth(t, e, at.Add(-9*time.Minute), at, 30*time.Second, steady(20), func(time.Time) float64 { return room })
		if s := e.State().System; s != step.want {
			t.Errorf("%.1f K above the room: %s, want %s", step.d, s, step.want)
		}
	}
}

// cold is judged against the smoothed room: a tank at equilibrium stays
// cold through the boiler room's swings, here a square wave of ±3 K and
// ±6 K every 12 h (tanktemp's review of #25: against the raw room, ±6 K
// would leave cold every evening).
func TestColdThroughTheRoomsSwings(t *testing.T) {
	for _, amp := range []float64{3, 6} {
		e := newEngine(t, planConfig())
		e.TankState(uniform(left, t0, 20))
		e.TankState(uniform(right, t0, 20))
		mid := warmest(t, e)
		room := func(at time.Time) float64 {
			if int(at.Sub(t0).Hours()/12)%2 == 0 {
				return mid + amp
			}
			return mid - amp
		}
		var ev []Event
		for at := t0; at.Before(t0.Add(4 * 24 * time.Hour)); at = at.Add(90 * time.Second) {
			if at.Sub(t0)%(10*time.Minute) == 0 {
				ev = append(ev, e.Ambient(at, room(at))...)
			}
			for _, id := range []string{left, right} {
				x, _ := e.TankState(uniform(id, at, 20))
				ev = append(ev, x...)
			}
		}
		got := changes(ev)
		if len(got) == 0 || got[0].System.State != SystemCold {
			t.Fatalf("±%v K: changes %+v, want the first to cold", amp, got)
		}
		if len(got) != 1 {
			t.Errorf("±%v K: %d changes after cold, want none: %+v", amp, len(got)-1, got[1:])
		}
	}
}

// The smoothing is weighted by time, not by readings: thirty readings a
// minute apart move it as far as one reading after thirty minutes
// (statehouse's review of #25: the sensor reports on change).
func TestTheRoomIsWeightedByTime(t *testing.T) {
	c := planConfig()
	busy, quiet := newEngine(t, c), newEngine(t, c)
	busy.Ambient(t0, 0)
	quiet.Ambient(t0, 0)
	for i := 1; i <= 30; i++ {
		busy.Ambient(t0.Add(time.Duration(i)*time.Minute), 10)
	}
	quiet.Ambient(t0.Add(30*time.Minute), 10)
	want := 10 * (1 - math.Exp(-30*time.Minute.Seconds()/c.ColdAmbientTau.Seconds()))
	for name, e := range map[string]*Engine{"busy": busy, "quiet": quiet} {
		if got, ok := e.Room(); !ok || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: room %v (%v), want %v", name, got, ok, want)
		}
	}
}

// After a long gap the first reading moves the smoothed room at most
// 1 − 1/e of the way, in case it lands on a swing's peak (tanktemp's
// review of #25); a reading at the same time as the last moves it not at
// all.
func TestTheRoomsGapIsCapped(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	if _, ok := e.Room(); ok {
		t.Fatal("a room before any reading")
	}
	e.Ambient(t0, 0)
	e.Ambient(t0.Add(3*c.ColdAmbientTau), 10)
	want := 10 * (1 - math.Exp(-1))
	if got, _ := e.Room(); math.Abs(got-want) > 1e-9 {
		t.Errorf("after 3τ: room %v, want %v", got, want)
	}
	e.Ambient(t0.Add(3*c.ColdAmbientTau), 30)
	if got, _ := e.Room(); math.Abs(got-want) > 1e-9 {
		t.Errorf("a second reading at the same time moved the room to %v", got)
	}
}

// The room's gaps are normal (tanktemp's review: no reading in a third of
// a week's 15-minute buckets): the smoothed room is held across them, so
// a tank cooling for days while ambient_c is null still reaches cold.
func TestColdIsJudgedWhileTheRoomIsSilent(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	cool := func(_ string, at time.Time) float64 {
		return 20.5 + 9.5*math.Exp(-at.Sub(t0).Hours()/24)
	}
	room := func(at time.Time) float64 { return 20 }
	sweepBoth(t, e, t0, t0.Add(2*time.Hour), 90*time.Second, cool, room)
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("after 2 h: %s, want cooling", s)
	}
	t1 := t0.Add(2*time.Hour + 90*time.Second)
	ev := changes(sweepBoth(t, e, t1, t0.Add(4*24*time.Hour), 90*time.Second, cool, nil))
	s := e.State()
	if s.AmbientC != nil || s.System != SystemCold || len(ev) != 1 {
		t.Errorf("after days with no room reading: ambient %v, %s, changes %+v; want null ambient and one change to cold",
			s.AmbientC, s.System, ev)
	}
}

// With no room read since the start, the resting state is cooling, never
// cold, however cold the tanks.
func TestNoRoomNoCold(t *testing.T) {
	e := newEngine(t, planConfig())
	sweepBoth(t, e, t0, t0.Add(10*time.Minute), 30*time.Second, steady(12), nil)
	if s := e.State().System; s != SystemCooling {
		t.Errorf("no room reading: %s, want cooling", s)
	}
}

// A heating spell clears cold: held inside the margin before it, the
// system is cooling after it until cold is judged again.
func TestHeatingClearsCold(t *testing.T) {
	c := quickRoom()
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	sweepBoth(t, e, t0, t0.Add(time.Minute), 30*time.Second, steady(20), nil)
	m := warmest(t, e)
	at := t0.Add(90 * time.Second)
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return m - 2 })
	at = at.Add(10 * time.Minute)
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return m - 4 })
	if s := e.State().System; s != SystemCold {
		t.Fatalf("4 K above the room, held: %s, want cold", s)
	}
	// Right gains for 8 min, then rests; the room is kept 4 K below the
	// warmest tank throughout, inside cold's margin.
	at = at.Add(10 * time.Minute)
	t1 := at
	temp := func(id string, x time.Time) float64 {
		if id == left {
			return 20
		}
		return 20 + math.Min(x.Sub(t1).Minutes(), 8)
	}
	var heated bool
	for end := at.Add(30 * time.Minute); at.Before(end); at = at.Add(30 * time.Second) {
		e.TankState(uniform(left, at, temp(left, at)))
		e.TankState(uniform(right, at, temp(right, at)))
		e.Ambient(at, warmest(t, e)-4)
		heated = heated || e.State().System == SystemHeating
	}
	if s := e.State(); !heated || s.System != SystemCooling || s.Tanks[1].State != thermal.StateCooling {
		t.Errorf("after the heating spell: heated %v, %s (right %s); want cooling: heating cleared cold", heated, s.System, s.Tanks[1].State)
	}
}

// A draw doesn't clear cold, nor does a continuous flow, which is never
// drawing.
func TestDrawsAndCreepLeaveCold(t *testing.T) {
	c := quickRoom()
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	sweepBoth(t, e, t0, t0.Add(time.Minute), 30*time.Second, steady(20), nil)
	mid := warmest(t, e)
	at := t0.Add(90 * time.Second)
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return mid - 2 })
	at = at.Add(10 * time.Minute)
	room := func(time.Time) float64 { return mid - 4 } // held cold, inside the margin
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), room)
	if s := e.State().System; s != SystemCold {
		t.Fatalf("before the litres: %s, want cold", s)
	}
	// Creep: lone litres, the reed closed 15 s, every 5 min. The first
	// four are one-litre draws; the fifth starts a continuous flow.
	at = at.Add(10 * time.Minute)
	var ev []Event
	for i := range 6 {
		litre := at.Add(time.Duration(i) * 5 * time.Minute)
		ev = append(ev, sweepBoth(t, e, litre.Add(-4*time.Minute-30*time.Second), litre.Add(-30*time.Second), 30*time.Second, steady(20), room)...)
		ev = append(ev, m.feed(e, m.litre(litre, 15*time.Second))...)
	}
	end := at.Add(30 * time.Minute)
	ev = append(ev, sweepBoth(t, e, end.Add(-4*time.Minute-30*time.Second), end, 30*time.Second, steady(20), room)...)
	s := e.State()
	flow := slices.IndexFunc(ev, func(x Event) bool { return x.Type == EventContinuousFlowStarted })
	if flow < 0 || s.Meter.ContinuousFlow == nil {
		t.Fatal("no continuous flow: the test doesn't reach the case it is for")
	}
	drawing := func(x Event) bool { return x.Type == EventSystemStateChanged && x.System.State == SystemDrawing }
	if !slices.ContainsFunc(ev[:flow], drawing) {
		t.Error("the one-litre draws never made the system drawing")
	}
	if slices.ContainsFunc(ev[flow:], drawing) || s.System != SystemCold {
		t.Errorf("after the flow started: changes %+v, at the end %s; want no drawing, and cold kept", changes(ev[flow:]), s.System)
	}
	for _, c := range changes(ev) {
		if c.System.State == SystemCooling {
			t.Errorf("a one-litre draw cleared cold: %+v", c.System)
		}
	}
}

// A reload carries the smoothed room and cold's hysteresis on: a replayed
// reading at a trough 6 K below the smoothed room doesn't take a settled
// system out of cold (tanktemp's review of #25). It passes through
// unknown while the new engine judges the tanks again, as they do.
func TestAReloadKeepsTheRoomAndCold(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	e.TankState(uniform(left, t0, 20))
	e.TankState(uniform(right, t0, 20))
	mid := warmest(t, e)
	var at time.Time
	for at = t0; at.Before(t0.Add(24 * time.Hour)); at = at.Add(90 * time.Second) {
		if at.Sub(t0)%(9*time.Minute) == 0 {
			e.Ambient(at, mid-2)
		}
		e.TankState(uniform(left, at, 20))
		e.TankState(uniform(right, at, 20))
	}
	trough := mid - 8
	e.Ambient(at, trough)
	if s := e.State().System; s != SystemCold {
		t.Fatalf("before the reload: %s, want cold", s)
	}
	for _, carry := range []bool{true, false} {
		n := newEngine(t, c)
		if carry {
			n.TakeSystem(e)
		}
		n.Ambient(at, trough) // the reload's replay of the latest reading
		ev := changes(sweepBoth(t, n, at, at.Add(7*time.Minute), 30*time.Second, steady(20), nil))
		want := SystemCold
		if !carry {
			want = SystemCooling // seeded from the trough alone: 8 K above it
		}
		if len(ev) != 1 || ev[0].System.Prev != SystemUnknown || ev[0].System.State != want {
			t.Errorf("reload (carry %v): changes %+v, want one unknown→%s", carry, ev, want)
		}
	}
}

// The thresholds are required: cold_on_k above 0, cold_margin_k at or
// above 0, cold_ambient_tau above 0, all finite.
func TestColdConfigIsValidated(t *testing.T) {
	for name, edit := range map[string]func(*settings){
		"on 0":       func(c *settings) { c.ColdOnK = 0 },
		"on -1":      func(c *settings) { c.ColdOnK = -1 },
		"on NaN":     func(c *settings) { c.ColdOnK = math.NaN() },
		"on +Inf":    func(c *settings) { c.ColdOnK = math.Inf(1) },
		"margin -1":  func(c *settings) { c.ColdMarginK = -1 },
		"margin NaN": func(c *settings) { c.ColdMarginK = math.NaN() },
		"margin Inf": func(c *settings) { c.ColdMarginK = math.Inf(1) },
		"tau 0":      func(c *settings) { c.ColdAmbientTau = 0 },
		"tau -1s":    func(c *settings) { c.ColdAmbientTau = -time.Second },
	} {
		c := planConfig()
		edit(&c)
		if _, err := newWithTuning(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := planConfig()
	c.ColdMarginK = 0
	if _, err := newWithTuning(c); err != nil {
		t.Errorf("margin 0 refused: %v", err)
	}
}

// A tank that falls silent (no sweeps, not refused ones) is unknown once
// stale, while the other sweeps on: the system is unknown then, though
// the silent tank's tracker was last told it was cooling.
func TestASilentTankMakesTheSystemUnknown(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	sweepBoth(t, e, t0, t0.Add(6*time.Minute), 30*time.Second, steady(50), nil)
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("both sweeping: %s", s)
	}
	t1 := t0.Add(6*time.Minute + 30*time.Second)
	for at := t1; at.Before(t1.Add(e.thermal.StaleAfter() + time.Minute)); at = at.Add(30 * time.Second) {
		e.TankState(uniform(right, at, 50))
	}
	if s := e.State(); s.System != SystemUnknown || s.Tanks[0].StoredKWh != nil {
		t.Errorf("left silent past StaleAfter: %s (left stored %v), want unknown", s.System, s.Tanks[0].StoredKWh)
	}
}

// A draw can't set cold either: a tank's mean dips while cold water comes
// in and recovers once the inlet plume settles, so cold is judged only
// while every tank has settled (its power known again), the rule the power
// uses (statehouse's review of #25). Here the system rests 3.6 K above
// the room, outside cold_on_k; a draw dips the tanks 0.5 K for a few
// minutes beyond that, which would otherwise latch cold for good. (After
// a draw the outlet's correction ramps back in over the hour, which
// lowers mean_c by up to about 0.5 K at these temperatures meanwhile:
// 3.6 K keeps that outside cold_on_k, so the test sees only the dip.)
func TestADrawsDipDoesNotSetCold(t *testing.T) {
	c := quickRoom()
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	sweepBoth(t, e, t0, t0.Add(time.Minute), 30*time.Second, steady(20), nil)
	room := warmest(t, e) - (c.ColdOnK + 0.6)
	at := t0.Add(90 * time.Second)
	ev := sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return room })
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("3.6 K above the room: %s, want cooling", s)
	}
	start := at.Add(9*time.Minute + 35*time.Second)
	dipped := func(_ string, x time.Time) float64 {
		if !x.Before(start) && x.Before(start.Add(6*time.Minute)) {
			return 19.5
		}
		return 20
	}
	ev = append(ev, m.draw(e, start, 6, 10*time.Second)...)
	from := start.Add(55 * time.Second)
	ev = append(ev, sweepBoth(t, e, from, from.Add(40*time.Minute), 30*time.Second, dipped, func(time.Time) float64 { return room })...)
	for _, x := range changes(ev) {
		if x.System.State == SystemCold {
			t.Errorf("cold at %v, from the draw's dip", x.At)
		}
	}
	if s := e.State().System; s != SystemCooling {
		t.Errorf("after the draw has settled: %s, want cooling", s)
	}
}

// A reload carries cold's held judgement as well as the room: inside the
// hysteresis band (cold_on_k < d ≤ cold_on_k + cold_margin_k) the room
// alone would judge cooling afresh, and a reload would turn a held cold
// into cooling (tanktemp's review of #25).
func TestAReloadKeepsColdInsideTheBand(t *testing.T) {
	c := quickRoom()
	e := newEngine(t, c)
	sweepBoth(t, e, t0, t0.Add(time.Minute), 30*time.Second, steady(20), nil)
	mid := warmest(t, e)
	at := t0.Add(90 * time.Second)
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return mid - (c.ColdOnK - 1) })
	band := mid - (c.ColdOnK + c.ColdMarginK/2)
	at = at.Add(10 * time.Minute)
	sweepBoth(t, e, at, at.Add(9*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return band })
	if s := e.State().System; s != SystemCold {
		t.Fatalf("inside the band: %s, want cold held", s)
	}
	at = at.Add(9 * time.Minute)
	n := newEngine(t, c)
	n.TakeSystem(e)
	n.Ambient(at, band) // the reload's replay
	ev := changes(sweepBoth(t, n, at.Add(30*time.Second), at.Add(7*time.Minute), 30*time.Second, steady(20), func(time.Time) float64 { return band }))
	if len(ev) != 1 || ev[0].System.State != SystemCold {
		t.Errorf("after the reload, inside the band: changes %+v, want one to cold", ev)
	}
}

// drip feeds e one creep litre (the reed closed 15 s) every 5 min from
// from, n of them, and returns the events.
func (m *meterSim) drip(e *Engine, from time.Time, n int) []Event {
	var ev []Event
	for i := range n {
		ev = append(ev, m.feed(e, m.litre(from.Add(time.Duration(i)*5*time.Minute), 15*time.Second))...)
	}
	return ev
}

// A reload carries a drip's creep run and its continuous flow
// (TakeMeter, sweeney/washhouse#31): the litres after it continue the
// flow, rather than starting a new run whose first four are one-litre
// draws. Taken after the reload's replay, which publishes nothing, so a
// flow whose window ran out during the reload ends at the next input with
// its continuous_flow_ended, not inside the replay.
func TestAReloadKeepsTheCreep(t *testing.T) {
	c := planConfig()
	start := t0.Add(time.Minute)
	// settle is tanktemp's sweep message at at, which settles a lone litre
	// a minute old, as its 30 s sweeps do.
	settle := func(e *Engine, m *meterSim, at time.Time) []Event {
		return e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	}
	reload := func(e *Engine, m *meterSim, at time.Time) *Engine {
		n := newEngine(t, c)
		n.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen)) // the replay of the latest
		n.TakeMeter(e)
		return n
	}
	t.Run("mid-drip", func(t *testing.T) {
		e := newEngine(t, c)
		m := &meterSim{since: t0.Add(-time.Hour)}
		e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		ev := m.drip(e, start, 7)
		flows := ofType(ev, EventContinuousFlowStarted)
		if len(flows) != 1 {
			t.Fatalf("before the reload: %d continuous_flow_started, want 1", len(flows))
		}
		settle(e, m, start.Add(32*time.Minute))
		at := start.Add(33 * time.Minute)
		n := reload(e, m, at)
		after := m.drip(n, start.Add(35*time.Minute), 4)
		after = append(after, settle(n, m, start.Add(52*time.Minute))...)
		if d := ofType(after, EventDrawStarted); len(d) != 0 {
			t.Errorf("after the reload: %d draw_started, want none: the drip continues", len(d))
		}
		if f := ofType(after, EventContinuousFlowStarted); len(f) != 0 {
			t.Errorf("after the reload: %d continuous_flow_started, want none", len(f))
		}
		if f := n.State().Meter.ContinuousFlow; f == nil || !f.Since.Equal(flows[0].Flow.Since) || f.Litres != 7 {
			t.Errorf("after the reload: flow %+v, want the one since %v, 7 L", f, flows[0].Flow.Since)
		}
	})
	t.Run("mid-run, before the flow", func(t *testing.T) {
		// Three candidates before the reload, two after: the fifth still
		// completes the run and starts the flow.
		e := newEngine(t, c)
		m := &meterSim{since: t0.Add(-time.Hour)}
		e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		m.drip(e, start, 3)
		settle(e, m, start.Add(12*time.Minute))
		n := reload(e, m, start.Add(13*time.Minute))
		after := m.drip(n, start.Add(15*time.Minute), 2)
		after = append(after, settle(n, m, start.Add(22*time.Minute))...)
		if f := ofType(after, EventContinuousFlowStarted); len(f) != 1 || !f[0].Flow.Since.Equal(start.Add(20*time.Minute)) {
			t.Errorf("after the reload: continuous_flow_started %+v, want one at the fifth litre %v", f, start.Add(20*time.Minute))
		}
	})
	t.Run("an ordinary draw's first litre settling at the reload", func(t *testing.T) {
		// A tap: litres 10 s apart, the reed closed 2 s. The first waits
		// from its pulse to its open (which shows it short, so a draw's);
		// the reload comes in between, and carried, it is the draw's first.
		// (After its open it is a running draw, which a reload cuts.)
		e := newEngine(t, c)
		m := &meterSim{since: t0.Add(-time.Hour)}
		e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		first := start
		l := m.litre(first, 2*time.Second)
		e.Meter(l[0]) // the pulse
		n := newEngine(t, c)
		n.Meter(l[0]) // the replay of the latest: the pulse
		n.TakeMeter(e)
		ev := m.feed(n, l[1:])
		ev = append(ev, m.feed(n, m.litre(first.Add(10*time.Second), 2*time.Second))...)
		ev = append(ev, m.feed(n, m.litre(first.Add(20*time.Second), 2*time.Second))...)
		d := ofType(ev, EventDrawStarted)
		if len(d) != 1 || !d[0].Draw.StartedAt.Equal(first) {
			t.Errorf("after the reload: draw_started %+v, want one from the first litre %v", d, first)
		}
		if a := n.State().ActiveDraw; a == nil || a.LitresSoFar != 3 {
			t.Errorf("after the reload: active draw %+v, want all 3 L", a)
		}
	})
	t.Run("the flow's window runs out during the reload", func(t *testing.T) {
		e := newEngine(t, c)
		m := &meterSim{since: t0.Add(-time.Hour)}
		e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
		m.drip(e, start, 6)
		last := start.Add(25 * time.Minute)
		settle(e, m, last.Add(2*time.Minute))
		at := last.Add(e.meter.CreepWindow() + 5*time.Minute)
		n := reload(e, m, at)
		ev := n.Meter(m.msg(at.Add(30*time.Second), tanktemp.TriggerSweep, tanktemp.LevelOpen))
		end := ofType(ev, EventContinuousFlowEnded)
		// The flow is the run's fifth and sixth litres: it starts at the fifth.
		if len(end) != 1 || !end[0].At.Equal(last.Add(e.meter.CreepWindow())) || end[0].Flow.Litres != 2 {
			t.Errorf("the next input after the reload: continuous_flow_ended %+v, want one at %v, 2 L", end, last.Add(e.meter.CreepWindow()))
		}
	})
}
