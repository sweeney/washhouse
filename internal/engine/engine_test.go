package engine

import (
	"math"
	"sort"
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/meter"
)

func bp(b bool) *bool { return &b }

func boolStr(p *bool) string {
	switch {
	case p == nil:
		return "nil"
	case *p:
		return "on"
	}
	return "off"
}

func hb(at time.Time, hw, ch boiler.Switch) boiler.System {
	return boiler.System{Shape: boiler.ShapeStatus, Event: boiler.SystemHeartbeat, Timestamp: at, HW: hw, CH: ch, Ready: bp(true)}
}

func lastWill(at time.Time) boiler.System {
	return boiler.System{Shape: boiler.ShapeSystem, Event: boiler.SystemShutdown, Reason: "MQTT_DISCONNECT", Source: "last_will", Timestamp: at}
}

// Before any input everything is unknown: nil, never 0.
func TestNothingKnownIsNil(t *testing.T) {
	e := newEngine(t, planConfig())
	s := e.State()
	if s.StoredKWh != nil || s.UsableL40 != nil || s.UsableL40Low != nil || s.LowHotWater != nil ||
		s.AmbientC != nil || s.ActiveDraw != nil || s.Boiler.HW != nil || s.Boiler.CH != nil {
		t.Errorf("system state %+v: want every value nil", s)
	}
	m := s.Meter
	if m.At != nil || m.Count != nil || m.CountingSince != nil || m.Litres != nil || m.ContinuousFlow != nil {
		t.Errorf("meter %+v: want nil", m)
	}
	if s.Tanktemp.At != nil || s.Tanktemp.Online != nil || s.Tanktemp.Version != nil {
		t.Errorf("tanktemp %+v: want nil", s.Tanktemp)
	}
	if len(s.Tanks) != 2 || s.Tanks[0].DeviceID != left || s.Tanks[1].DeviceID != right {
		t.Fatalf("tanks %+v, want left and right in config order", s.Tanks)
	}
	for _, tk := range s.Tanks {
		if tk.At != nil || tk.StoredKWh != nil || tk.MeanC != nil || tk.TopC != nil || tk.HotL != nil ||
			tk.UsableL40 != nil || tk.UsableL40Low != nil || tk.PowerKW != nil || tk.ProbesOK != nil ||
			tk.ProbesTotal != nil || tk.HeatSource != nil || tk.State != "unknown" {
			t.Errorf("tank %+v: want unknown and nil", tk)
		}
	}
}

// A cold tank's estimate is a known 0, not unknown; a stale tank's is
// unknown again, and so are the totals.
func TestKnownZeroAndStale(t *testing.T) {
	e := newEngine(t, planConfig())
	for _, id := range []string{left, right} {
		if _, err := e.TankState(uniform(id, t0, 10)); err != nil {
			t.Fatal(err)
		}
	}
	s := e.State()
	for _, tk := range s.Tanks {
		if tk.StoredKWh == nil || *tk.StoredKWh != 0 || tk.UsableL40 == nil || *tk.UsableL40 != 0 ||
			tk.HotL == nil || *tk.HotL != 0 || tk.MeanC == nil || tk.TopC == nil || *tk.TopC != 10 {
			t.Errorf("cold tank %+v: want known zeros", tk)
		}
		if tk.At == nil || !tk.At.Equal(t0) || tk.ProbesOK == nil || *tk.ProbesOK != 5 || tk.ProbesTotal == nil || *tk.ProbesTotal != 5 {
			t.Errorf("tank %s: at %v probes %v/%v", tk.DeviceID, tk.At, tk.ProbesOK, tk.ProbesTotal)
		}
		if tk.PowerKW != nil {
			t.Errorf("tank %s: power %v from one sweep, want nil", tk.DeviceID, *tk.PowerKW)
		}
		if tk.HeatLossWPerK == nil {
			t.Errorf("tank %s: no heat loss (the starting value is known)", tk.DeviceID)
		}
	}
	if s.UsableL40Low == nil || *s.UsableL40Low != 0 || s.LowHotWater == nil || !*s.LowHotWater {
		t.Errorf("totals %v, low %v: want a known 0, and low", fm(s.UsableL40Low, "%v"), s.LowHotWater)
	}
	// The left tank goes on reporting; the right falls silent.
	stale := e.thermal.StaleAfter()
	for at := t0.Add(30 * time.Second); !at.After(t0.Add(stale + time.Minute)); at = at.Add(30 * time.Second) {
		if _, err := e.TankState(uniform(left, at, 60)); err != nil {
			t.Fatal(err)
		}
	}
	s = e.State()
	if r := s.Tanks[1]; r.StoredKWh != nil || r.UsableL40Low != nil || r.State != "unknown" {
		t.Errorf("stale right tank %+v: want its estimate nil", r)
	}
	if r := s.Tanks[1]; r.At == nil || !r.At.Equal(t0) {
		t.Errorf("stale right tank at %v, want its last sweep's time", r.At)
	}
	if l := s.Tanks[0]; l.StoredKWh == nil || *l.StoredKWh <= 0 {
		t.Errorf("left tank %+v: want its estimate", l)
	}
	if s.StoredKWh != nil || s.UsableL40Low != nil {
		t.Errorf("totals with a stale tank: %v %v, want nil", s.StoredKWh, s.UsableL40Low)
	}
	// The left tank alone clears the level and margin, so low_hot_water is
	// false from the partial (the right can only add to it), where it was
	// unknown before sweeney/washhouse#17.
	if s.Partial == nil || s.LowHotWater == nil || *s.LowHotWater {
		t.Errorf("partial %+v, low %v: want the left's, and not low", s.Partial, s.LowHotWater)
	}
}

// A sweep the model can't estimate (one usable probe) is an error, and the
// tank's estimate is unknown; one from an unconfigured tank is an error.
func TestUnusableSweep(t *testing.T) {
	e := newEngine(t, planConfig())
	if _, err := e.TankState(uniform(left, t0, 50)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.TankState(sweep(left, t0.Add(30*time.Second), f(50), nil, nil, nil, nil)); err == nil {
		t.Error("a one-probe sweep: no error")
	}
	if tk := e.State().Tanks[0]; tk.StoredKWh != nil || tk.ProbesOK == nil || *tk.ProbesOK != 1 {
		t.Errorf("after an unusable sweep: %+v, want the estimate nil and 1 probe ok", tk)
	}
	if _, err := e.TankState(uniform("hot_water_cylinder_middle", t0.Add(time.Minute), 50)); err == nil {
		t.Error("an unconfigured tank: no error")
	}
}

// A sweep with an unsynced clock is skipped, as is one no later than the
// tank's last.
func TestSkippedSweeps(t *testing.T) {
	e := newEngine(t, planConfig())
	if _, err := e.TankState(uniform(left, t0, 50)); err != nil {
		t.Fatal(err)
	}
	first := *e.State().Tanks[0].MeanC
	un := uniform(left, t0.Add(time.Hour), 20)
	un.ClockSynced = false
	old := uniform(left, t0, 20)
	for _, st := range []tanktemp.State{un, old} {
		if _, err := e.TankState(st); err != nil {
			t.Fatal(err)
		}
	}
	s := e.State()
	if l := s.Tanks[0]; !l.At.Equal(t0) || math.Abs(*l.MeanC-first) > 1e-9 {
		t.Errorf("left %v at %v, want the first sweep kept", *l.MeanC, l.At)
	}
	if !s.At.Equal(t0) {
		t.Errorf("state at %v: an unsynced sweep moved time", s.At)
	}
}

// lowFeed is two tanks' sweeps at at: the left hot at the top, the right
// at right's temperatures.
func lowFeed(t *testing.T, e *Engine, at time.Time, right5 [5]float64) {
	t.Helper()
	if _, err := e.TankState(sweep(left, at, f(15), f(20), f(45), f(50), f(55))); err != nil {
		t.Fatal(err)
	}
	r := right5
	if _, err := e.TankState(sweep(right, at, &r[0], &r[1], &r[2], &r[3], &r[4])); err != nil {
		t.Fatal(err)
	}
}

var (
	rightLow  = [5]float64{15, 15, 20, 38, 41}
	rightMid  = [5]float64{15, 20, 45, 50, 52}
	rightHigh = [5]float64{15, 30, 55, 60, 62}
)

// systemUsable is what the engine reports for the system with the right
// tank at right5.
func systemUsable(t *testing.T, right5 [5]float64) float64 {
	e := newEngine(t, planConfig())
	lowFeed(t, e, t0, right5)
	return *e.State().UsableL40Low
}

// The system's usable litres are the tanks' summed, as the stored energy
// is: the owner's experience is that with one tank cold and the other hot
// the taps still run hot (24 Nov 2026), so no fixed split limits the tap.
// With the right tank nearly spent, the system has what the left holds.
func TestSystemUsableIsTheTanksSummed(t *testing.T) {
	e := newEngine(t, planConfig())
	lowFeed(t, e, t0, rightLow)
	s := e.State()
	l, r := s.Tanks[0], s.Tanks[1]
	if want := *l.UsableL40 + *r.UsableL40; s.UsableL40 == nil || *s.UsableL40 != want {
		t.Errorf("system usable_l40 %s, want the tanks summed %.2f", fm(s.UsableL40, "%.2f"), want)
	}
	if want := *l.UsableL40Low + *r.UsableL40Low; s.UsableL40Low == nil || *s.UsableL40Low != want {
		t.Errorf("system usable_l40_low %s, want the tanks summed %.2f", fm(s.UsableL40Low, "%.2f"), want)
	}
	if !(*s.UsableL40 >= *l.UsableL40) {
		t.Errorf("system usable %.1f L, less than the left tank alone (%.1f L)", *s.UsableL40, *l.UsableL40)
	}
	if sum := *l.StoredKWh + *r.StoredKWh; s.StoredKWh == nil || *s.StoredKWh != sum {
		t.Errorf("stored %s, want the tanks summed %.3f", fm(s.StoredKWh, "%.3f"), sum)
	}
	t.Logf("left usable_l40 %.1f L, right %.1f L; system %.1f L", *l.UsableL40, *r.UsableL40, *s.UsableL40)
}

func TestAmbientAndStatus(t *testing.T) {
	e := newEngine(t, planConfig())
	e.Ambient(t0, 24.5)
	if s := e.State(); s.AmbientC == nil || *s.AmbientC != 24.5 || !s.At.Equal(t0) {
		t.Errorf("ambient %v at %v", s.AmbientC, s.At)
	}
	ts := t0.Add(time.Minute)
	e.Status(tanktemp.Status{Online: true, Event: tanktemp.EventHeartbeat, Timestamp: &ts, Version: "fixture", Ready: true})
	s := e.State()
	if s.Tanktemp.Online == nil || !*s.Tanktemp.Online || s.Tanktemp.Version == nil || *s.Tanktemp.Version != "fixture" ||
		s.Tanktemp.At == nil || !s.Tanktemp.At.Equal(ts) {
		t.Errorf("tanktemp %+v", s.Tanktemp)
	}
	e.Status(tanktemp.Status{Online: false, Event: tanktemp.EventLWT})
	s = e.State()
	if s.Tanktemp.Online == nil || *s.Tanktemp.Online || s.Tanktemp.Version != nil || s.Tanktemp.At != nil {
		t.Errorf("after the last will: %+v, want offline with no version or time", s.Tanktemp)
	}
	// The room reading is unknown once older than AmbientStale.
	e.Tick(t0.Add(e.thermal.AmbientStale()))
	if s := e.State(); s.AmbientC == nil {
		t.Error("ambient unknown at exactly AmbientStale")
	}
	e.Tick(t0.Add(e.thermal.AmbientStale() + time.Second))
	if s := e.State(); s.AmbientC != nil {
		t.Errorf("ambient %v after AmbientStale, want nil", *s.AmbientC)
	}
}

// meterSim makes meter messages as tanktemp's WIRE.md describes them: a
// pulse on each closing, an open when the reed opens, numbered by seq.
type meterSim struct {
	since time.Time
	seq   uint64
	count uint64
}

func (m *meterSim) msg(at time.Time, tr tanktemp.Trigger, lv tanktemp.Level) tanktemp.Meter {
	m.seq++
	return tanktemp.Meter{DeviceID: "hot_water_meter", Timestamp: at.Truncate(time.Second), ClockSynced: true,
		Trigger: tr, Seq: m.seq, LitresPerPulse: 1, Level: lv, CountingSince: m.since, Count: m.count}
}

// litre is one litre closing at at, held closed for closed.
func (m *meterSim) litre(at time.Time, closed time.Duration) []tanktemp.Meter {
	m.count++
	p := m.msg(at, tanktemp.TriggerPulse, tanktemp.LevelClosed)
	lp := at
	p.LastPulseAt = &lp
	o := m.msg(at.Add(closed), tanktemp.TriggerOpen, tanktemp.LevelOpen)
	o.LastPulseAt = &lp
	ms := closed.Milliseconds()
	o.LastClosedMS = &ms
	return []tanktemp.Meter{p, o}
}

// draw feeds n litres every gap from start into e and returns the events.
func (m *meterSim) draw(e *Engine, start time.Time, n int, gap time.Duration) []Event {
	var ev []Event
	for i := 0; i < n; i++ {
		for _, x := range m.litre(start.Add(time.Duration(i)*gap), 2*time.Second) {
			ev = append(ev, e.Meter(x)...)
		}
	}
	return ev
}

// A running draw is in the state with draw_started's id and start. It
// stays there after the meter ends it (DrawEnd after its last litre) until
// draw_ended, and leaves in the same input that gives draw_ended: once
// every tank's share sweep is in, or (here, with no sweeps) the wait for
// them is over. draw_ended carries the meter's draw and no balance;
// draw_balanced follows with the attribution, the same draw_id and the
// same ended_at.
func TestDrawEndedThenBalanced(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen)) // the baseline
	start := t0.Add(time.Minute)
	ev := m.draw(e, start, 5, 10*time.Second)
	st := ofType(ev, EventDrawStarted)
	if len(st) != 1 {
		t.Fatalf("draw_started %d, want 1: %+v", len(st), ev)
	}
	a := e.State().ActiveDraw
	if a == nil || a.DrawID != st[0].Draw.DrawID || !a.StartedAt.Equal(st[0].Draw.StartedAt) || !st[0].At.Equal(start) ||
		!a.StartedAt.Equal(start) || a.LitresSoFar != 5 || a.FlowLPerMin == nil || *a.FlowLPerMin != 6 {
		t.Fatalf("active %+v, draw_started %+v at %v", a, st[0].Draw, st[0].At)
	}
	if want := meter.DrawID(meter.Ref{CountingSince: m.since, Seq: 2}); a.DrawID != want {
		t.Errorf("draw id %s, want %s", a.DrawID, want)
	}
	if s := e.State(); s.Meter.Count == nil || *s.Meter.Count != 5 || s.Meter.Litres == nil || *s.Meter.Litres != 5 ||
		s.Meter.CountingSince == nil || !s.Meter.CountingSince.Equal(m.since) {
		t.Errorf("meter %+v", s.Meter)
	}
	last := start.Add(40 * time.Second)
	ev = e.Tick(last.Add(e.meter.DrawEnd()))
	if n := len(ofType(ev, EventDrawEnded)); n != 0 {
		t.Errorf("draw_ended at the meter's end, before the share sweeps' wait: %d", n)
	}
	if a := e.State().ActiveDraw; a == nil || a.DrawID != st[0].Draw.DrawID || a.LitresSoFar != 5 {
		t.Fatalf("active %+v after the meter's end, want it held until draw_ended", a)
	}
	deadline := last.Add(shareWait)
	if ev = e.Tick(deadline); len(ofType(ev, EventDrawEnded)) != 0 || e.State().ActiveDraw == nil {
		t.Fatalf("draw_ended at the deadline itself")
	}
	ev = e.Tick(deadline.Add(time.Second))
	end := ofType(ev, EventDrawEnded)
	if len(end) != 1 || e.State().ActiveDraw != nil {
		t.Fatalf("draw_ended %d, active %+v past the share sweeps' wait, want one and the draw gone", len(end), e.State().ActiveDraw)
	}
	d := end[0].Ended
	if d.DrawID != a.DrawID || !d.StartedAt.Equal(start) || !d.EndedAt.Equal(last) || d.Litres != 5 || d.VolumeKind != "metered" ||
		d.Kind != meter.KindTap || d.DurationS != 40 || d.From.Seq != 2 || d.To.Seq != 10 || d.FlowLPerMin == nil {
		t.Errorf("draw_ended %+v", d)
	}
	if !end[0].At.Equal(deadline.Add(time.Second)) {
		t.Errorf("draw_ended at %v, want %v", end[0].At, deadline.Add(time.Second))
	}
	if n := len(ofType(ev, EventDrawBalanced)); n != 0 {
		t.Errorf("draw_balanced with draw_ended: %d", n)
	}
	ev = e.Tick(last.Add(e.attr.Settle() + time.Second))
	bal := ofType(ev, EventDrawBalanced)
	if len(bal) != 1 {
		t.Fatalf("draw_balanced %d after the attribution's wait, want 1", len(bal))
	}
	b := bal[0].Balanced
	if b.DrawID != d.DrawID || !b.EndedAt.Equal(d.EndedAt) || len(b.Tanks) != 2 {
		t.Errorf("draw_balanced %+v, want draw %s ended at %v", b, d.DrawID, d.EndedAt)
	}
	if b.HeatBalanceReliable || len(b.Reasons) == 0 {
		t.Errorf("no sweeps, yet reliable %v %v", b.HeatBalanceReliable, b.Reasons)
	}
	if e.Pending() {
		t.Error("still pending")
	}
}

// The next draw starting gives the previous draw's draw_ended in the same
// input, so active_draw moves straight from one to the next.
func TestNextDrawEndsTheHeldDraw(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	start := t0.Add(time.Minute)
	m.draw(e, start, 3, 10*time.Second)
	last := start.Add(20 * time.Second)
	e.Tick(last.Add(e.meter.DrawEnd() + time.Second))
	held := e.State().ActiveDraw
	if held == nil {
		t.Fatal("no held draw")
	}
	ev := m.draw(e, last.Add(e.meter.DrawEnd()+20*time.Second), 3, 10*time.Second)
	end, st := ofType(ev, EventDrawEnded), ofType(ev, EventDrawStarted)
	if len(end) != 1 || end[0].Ended.DrawID != held.DrawID || len(st) != 1 {
		t.Fatalf("draw_ended %+v, draw_started %+v: want the held draw ended as the next starts", end, st)
	}
	if a := e.State().ActiveDraw; a == nil || a.DrawID != st[0].Draw.DrawID {
		t.Errorf("active %+v, want the new draw", a)
	}
}

// Every call's events come in event-time order.
func TestEventsSorted(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	var all [][]Event
	for i := 0; i < 40; i++ {
		at := t0.Add(time.Duration(i) * 30 * time.Second)
		for _, id := range []string{left, right} {
			ev, err := e.TankState(uniform(id, at, 50-float64(i)/10))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, ev)
		}
		if i == 4 {
			all = append(all, m.draw(e, at.Add(time.Second), 30, 10*time.Second))
		}
	}
	all = append(all, e.Tick(t0.Add(time.Hour)))
	n := 0
	for _, ev := range all {
		n += len(ev)
		if !sort.SliceIsSorted(ev, func(i, j int) bool { return ev[i].At.Before(ev[j].At) }) {
			t.Errorf("unsorted: %+v", ev)
		}
	}
	if n == 0 {
		t.Fatal("no events")
	}
}

// A draw's end reaches the tanks from the sweeps alone: with no meter
// message after the last litre, the meter is ticked to each sweep's time,
// so the draw ends DrawEnd after its last litre and the tanks stop drawing
// DrawSettle after that.
func TestDrawEndReachesTheTanksOnSweeps(t *testing.T) {
	c := planConfig()
	e := newEngine(t, c)
	m := &meterSim{since: t0.Add(-time.Hour)}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	start := t0.Add(5 * time.Minute)
	last := start.Add(40 * time.Second)
	fed := false
	for at := t0; at.Before(t0.Add(20 * time.Minute)); at = at.Add(30 * time.Second) {
		if !fed && at.After(start) {
			m.draw(e, start, 5, 10*time.Second)
			fed = true
		}
		for _, id := range []string{left, right} {
			if _, err := e.TankState(uniform(id, at, 55-at.Sub(t0).Hours())); err != nil {
				t.Fatal(err)
			}
		}
		s := e.State()
		switch {
		case at.After(start) && at.Before(last):
			if s.ActiveDraw == nil || s.Tanks[0].State != "drawing" || s.Tanks[1].State != "drawing" {
				t.Errorf("+%v during the draw: active %v, tanks %s %s", at.Sub(t0), s.ActiveDraw, s.Tanks[0].State, s.Tanks[1].State)
			}
		case at.After(last.Add(e.meter.DrawEnd() + time.Minute)): // and thermal's DrawSettle, a minute
			if s.ActiveDraw != nil || s.Tanks[0].State == "drawing" || s.Tanks[1].State == "drawing" {
				t.Errorf("+%v after the draw: active %v, tanks %s %s", at.Sub(t0), s.ActiveDraw, s.Tanks[0].State, s.Tanks[1].State)
			}
		}
	}
}

// The state's meter time is the latest synced message's: an unsynced one
// (tanktemp booted without NTP) still counts, but its time can't be
// trusted, so it doesn't move meter.timestamp.
func TestMeterTimeOnlyFromSyncedMessages(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0}
	e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
	u := m.msg(t0.Add(-time.Hour), tanktemp.TriggerSweep, tanktemp.LevelOpen)
	u.ClockSynced = false
	m.count = 3
	u.Count = 3
	e.Meter(u)
	s := e.State().Meter
	if s.At == nil || !s.At.Equal(t0) {
		t.Errorf("meter time %v, want the synced %v", s.At, t0)
	}
	if s.Count == nil || *s.Count != 3 {
		t.Errorf("count %v, want the unsynced message's 3", s.Count)
	}
}

// With only unsynced meter messages, the meter time is unknown, not zero.
func TestMeterTimeUnknownWhenNeverSynced(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0}
	u := m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen)
	u.ClockSynced = false
	e.Meter(u)
	if s := e.State().Meter; s.At != nil || s.Count == nil {
		t.Errorf("meter time %v count %v, want an unknown time and a count", s.At, s.Count)
	}
}

// When the next draw starts before the last one's draw_ended is out (it
// waits for the tanks' sweeps after the meter's end), active_draw goes
// from one draw straight to the next, never null. It still changes only
// in an input that also gives the last one's draw_ended, so a consumer
// reconciling from State never loses a draw unended.
func TestNextDrawReplacesActiveDrawWithItsPredecessorsEnd(t *testing.T) {
	e := newEngine(t, planConfig())
	m := &meterSim{since: t0}
	var msgs []tanktemp.Meter
	for i := 0; i < 5; i++ { // draw A: 5 litres, 10 s apart
		msgs = append(msgs, m.litre(t0.Add(time.Duration(i)*10*time.Second), 2*time.Second)...)
	}
	b := t0.Add(40*time.Second + 90*time.Second) // B 90 s after A's last litre: A ended, not yet given
	for i := 0; i < 3; i++ {
		msgs = append(msgs, m.litre(b.Add(time.Duration(i)*10*time.Second), 2*time.Second)...)
	}
	var prev string
	sawA, sawB := false, false
	for _, x := range msgs {
		ev := e.Meter(x)
		cur := ""
		if d := e.State().ActiveDraw; d != nil {
			cur = d.DrawID
		}
		if prev != "" && cur != prev {
			ended := false
			for _, v := range ev {
				ended = ended || (v.Type == EventDrawEnded && v.Ended.DrawID == prev)
			}
			if !ended {
				t.Errorf("active_draw went %q → %q without %q's draw_ended in that input (%v)", prev, cur, prev, ev)
			}
			if cur == "" {
				t.Errorf("active_draw went null between the draws")
			}
			sawB = cur != ""
		}
		if cur != "" && prev == "" {
			sawA = true
		}
		prev = cur
	}
	if !sawA || !sawB {
		t.Fatalf("saw A %v, B replacing it %v: the scenario didn't happen", sawA, sawB)
	}
}
