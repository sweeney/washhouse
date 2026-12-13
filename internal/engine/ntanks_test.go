package engine

import (
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
)

// The engine names no tank and assumes no count: these run it with one
// tank and with three, synthetic inputs, as the house's two run in the
// fixtures.

// tankIDs is n tank names.
func tankIDs(n int) []string {
	ids := make([]string, n)
	for k := range ids {
		ids[k] = fmt.Sprintf("tank_%d", k+1)
	}
	return ids
}

// nTankConfig is planConfig with n tanks, alike but for their names, the
// draw split evenly.
func nTankConfig(n int) settings {
	c := planConfig()
	base, therm := c.Tanks[0], c.Thermal.Tanks[0]
	ids := tankIDs(n)
	c.Tanks, c.Thermal.Tanks, c.Draw.Tanks = nil, nil, ids
	c.OutletSplit, c.Draw.OutletSplit = nil, nil
	for _, id := range ids {
		tc := base
		tc.DeviceID = id
		c.Tanks = append(c.Tanks, tc)
		th := therm
		th.DeviceID = id
		c.Thermal.Tanks = append(c.Thermal.Tanks, th)
		c.OutletSplit = append(c.OutletSplit, 1/float64(n))
	}
	c.Draw.OutletSplit = c.OutletSplit
	return c
}

// input is one timed input to the engine.
type input struct {
	at   time.Time
	feed func(*Engine) ([]Event, error)
}

// feedAll gives e the inputs in time order (a sweep's meter reading
// before its tanks', as tanktemp sends them) and returns the events.
func feedAll(t *testing.T, e *Engine, in []input) []Event {
	t.Helper()
	sort.SliceStable(in, func(i, j int) bool { return in[i].at.Before(in[j].at) })
	var ev []Event
	for _, x := range in {
		got, err := x.feed(e)
		if err != nil {
			t.Fatal(err)
		}
		ev = append(ev, got...)
	}
	return ev
}

func meterIn(m tanktemp.Meter) input {
	return input{m.Timestamp, func(e *Engine) ([]Event, error) { return e.Meter(m), nil }}
}

func tankIn(st tanktemp.State) input {
	return input{st.Timestamp, func(e *Engine) ([]Event, error) { return e.TankState(st) }}
}

// blindIn is a sweep with every probe failed: refused, which is the point.
func blindIn(id string, at time.Time) input {
	return input{at, func(e *Engine) ([]Event, error) {
		ev, _ := e.TankState(blind(id, at, "crc_mismatch"))
		return ev, nil
	}}
}

// drawScenario: every tank hot at 60 °C, swept every 30 s; a 30 L draw
// from just after t0+5m, a litre every 6 s; from the sweep after it
// starts, tank k's bottom two probes are 3*(k+1) K cooler (staying above
// the thermocline), so each tank gives a different share. Sweeps run on to
// t0+25m, past the balance sweep.
func drawScenario(ids []string) []input {
	m := &meterSim{since: t0.Add(-time.Hour)}
	var in []input
	start := t0.Add(5 * time.Minute)
	for at := t0; !at.After(t0.Add(25 * time.Minute)); at = at.Add(30 * time.Second) {
		in = append(in, meterIn(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen)))
		for k, id := range ids {
			low := 60.0
			if at.After(start) {
				low = 60 - 3*float64(k+1)
			}
			in = append(in, tankIn(sweep(id, at, f(low), f(low), f(60), f(60), f(60))))
		}
	}
	for i := 0; i < 30; i++ {
		for _, x := range m.litre(start.Add(time.Duration(i)*6*time.Second+time.Second), 2*time.Second) {
			in = append(in, meterIn(x))
		}
	}
	return in
}

func TestNTanksDrawToBalance(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d tanks", n), func(t *testing.T) {
			ids := tankIDs(n)
			e := newEngine(t, nTankConfig(n))
			e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
			ev := feedAll(t, e, drawScenario(ids))
			ev = append(ev, e.Tick(t0.Add(26*time.Minute))...)
			ended, bal := ofType(ev, EventDrawEnded), ofType(ev, EventDrawBalanced)
			if len(ended) != 1 || len(bal) != 1 {
				t.Fatalf("draw_ended %d, draw_balanced %d, want 1 each", len(ended), len(bal))
			}
			if ended[0].Ended.Litres != 30 {
				t.Errorf("litres %v, want 30", ended[0].Ended.Litres)
			}
			b := bal[0].Balanced
			if len(b.Tanks) != n {
				t.Fatalf("%d tanks in draw_balanced, want %d", len(b.Tanks), n)
			}
			sum, litres := 0.0, 0.0
			for k, ta := range b.Tanks {
				if ta.DeviceID != ids[k] || ta.Share == nil || ta.Litres == nil {
					t.Fatalf("tank %d: %+v, want %s with a share (reasons %v)", k, ta, ids[k], b.Reasons)
				}
				sum += *ta.Share
				litres += *ta.Litres
			}
			if math.Abs(sum-1) > 1e-9 || math.Abs(litres-30) > 1e-9 {
				t.Errorf("shares sum to %v, litres to %v; want 1 and 30", sum, litres)
			}
			if n > 1 && !(*b.Tanks[0].Share < *b.Tanks[n-1].Share) {
				t.Errorf("shares %v: the tank that lost most should give most", sharesOf(b.Tanks))
			}
			s := e.State()
			if len(s.Tanks) != n {
				t.Fatalf("%d tanks in the state", len(s.Tanks))
			}
			var stored, usable float64
			for k, ts := range s.Tanks {
				if ts.DeviceID != ids[k] || ts.StoredKWh == nil || ts.UsableL40 == nil {
					t.Fatalf("tank %d: %+v", k, ts)
				}
				stored += *ts.StoredKWh
				usable += *ts.UsableL40
			}
			if s.StoredKWh == nil || s.UsableL40 == nil || math.Abs(*s.StoredKWh-stored) > 1e-9 || math.Abs(*s.UsableL40-usable) > 1e-9 {
				t.Errorf("system stored %v usable %v, want the tanks' sums %v %v", fm(s.StoredKWh, "%.3f"), fm(s.UsableL40, "%.1f"), stored, usable)
			}
		})
	}
}

func sharesOf(ts []TankShare) []string {
	var out []string
	for _, x := range ts {
		out = append(out, fm(x.Share, "%.3f"))
	}
	return out
}

// The last tank's probes all fail: tank_lost for it alone after
// TankFaultAfter, the others still estimated (a partial when there are
// others; none, and nothing known, when it is the only tank).
func TestNTanksOneLost(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d tanks", n), func(t *testing.T) {
			ids := tankIDs(n)
			c := nTankConfig(n)
			e := newEngine(t, c)
			e.BoilerSystem(hb(t0, boiler.Off, boiler.Off))
			m := &meterSim{since: t0.Add(-time.Hour)}
			var in []input
			blindFrom := t0.Add(2 * time.Minute)
			for at := t0; !at.After(t0.Add(10 * time.Minute)); at = at.Add(30 * time.Second) {
				in = append(in, meterIn(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen)))
				for k, id := range ids {
					if k == n-1 && !at.Before(blindFrom) {
						in = append(in, blindIn(id, at))
						continue
					}
					in = append(in, tankIn(uniform(id, at, 60)))
				}
			}
			lost := ofType(feedAll(t, e, in), EventTankLost)
			if len(lost) != 1 || lost[0].Lost.DeviceID != ids[n-1] || !lost[0].Lost.Since.Equal(blindFrom) {
				t.Fatalf("tank_lost %+v, want one for %s since %v", lost, ids[n-1], blindFrom)
			}
			if lost[0].At.Before(blindFrom.Add(c.TankFaultAfter)) {
				t.Errorf("tank_lost at %v, before TankFaultAfter", lost[0].At)
			}
			s := e.State()
			if s.Tanks[n-1].Fault == nil || s.Tanks[n-1].StoredKWh != nil {
				t.Errorf("the blind tank: fault %+v, stored %v", s.Tanks[n-1].Fault, fm(s.Tanks[n-1].StoredKWh, "%.3f"))
			}
			if n == 1 {
				if s.StoredKWh != nil || s.Partial != nil {
					t.Errorf("the only tank blind: stored %v, partial %+v; want nothing known", fm(s.StoredKWh, "%.3f"), s.Partial)
				}
				return
			}
			if s.StoredKWh != nil || s.Partial == nil {
				t.Fatalf("one of %d blind: stored %v, partial %+v; want a partial", n, fm(s.StoredKWh, "%.3f"), s.Partial)
			}
			want := 0.0
			for _, ts := range s.Tanks[:n-1] {
				want += *ts.StoredKWh
			}
			if math.Abs(s.Partial.StoredKWh-want) > 1e-9 {
				t.Errorf("partial stored %v, want the seeing tanks' %v", s.Partial.StoredKWh, want)
			}
		})
	}
}

// After tanktemp has been silent past StaleAfter, the first sweep waits
// for every tank, however many there are.
func TestNTanksSweepAfterAnOutageWaitsForAll(t *testing.T) {
	for _, n := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d tanks", n), func(t *testing.T) {
			ids := tankIDs(n)
			e := newEngine(t, nTankConfig(n))
			m := &meterSim{since: t0.Add(-time.Hour)}
			e.Meter(m.msg(t0, tanktemp.TriggerSweep, tanktemp.LevelOpen))
			for _, id := range ids {
				if _, err := e.TankState(uniform(id, t0, 60)); err != nil {
					t.Fatal(err)
				}
			}
			at := t0.Add(97 * time.Minute)
			e.Meter(m.msg(at, tanktemp.TriggerSweep, tanktemp.LevelOpen))
			for k, id := range ids {
				if !e.State().SweepPending {
					t.Fatalf("after the outage, %d of %d tanks back: not pending", k, n)
				}
				if _, err := e.TankState(uniform(id, at, 60)); err != nil {
					t.Fatal(err)
				}
			}
			if e.State().SweepPending {
				t.Errorf("all %d tanks back: still pending", n)
			}
		})
	}
}
