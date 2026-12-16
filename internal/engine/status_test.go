package engine

import (
	"testing"
	"time"

	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/common/wire/tanktemp"
	"github.com/sweeney/washhouse/internal/thermal"
)

// heartbeat is tanktemp's status heartbeat at at.
func heartbeat(at time.Time) tanktemp.Status {
	return tanktemp.Status{Online: true, Event: tanktemp.EventHeartbeat, Timestamp: &at, Ready: true}
}

// A status is time passing, as a Tick is: tanks that went stale by it are
// unknown there, and the system follows them, all at the status's time and
// in that order. Before, the status judged the system at the new time but
// left the tanks to the next tick, so system_state_changed came first
// (tanktemp's review of #36; sweeney/washhouse#33).
func TestAStaleTankOnAStatusComesBeforeTheSystem(t *testing.T) {
	c := faultCfg()
	e := newEngine(t, c)
	end := t0.Add(10 * time.Minute)
	sweepEvery(t, e, t0, end, 60, hot)
	if s := e.State().System; s != SystemCooling {
		t.Fatalf("both sweeping: system %s, want cooling", s)
	}
	at := end.Add(e.thermal.StaleAfter() + time.Minute)
	ev := e.Status(heartbeat(at))
	var got []string
	for _, x := range ev {
		got = append(got, string(x.Type))
		if !x.At.Equal(at) {
			t.Errorf("%s at %v, want at the status, %v", x.Type, x.At, at)
		}
	}
	want := []string{string(EventTankStateChanged), string(EventTankStateChanged), string(EventSystemStateChanged)}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("the status returned %v, want %v", got, want)
	}
	for _, x := range ev[:2] {
		if x.Tank.State != thermal.StateUnknown || x.Tank.Prev != thermal.StateCooling {
			t.Errorf("%s %s → %s, want cooling → unknown", x.Tank.DeviceID, x.Tank.Prev, x.Tank.State)
		}
	}
	if x := ev[2].System; x.State != SystemUnknown || x.Prev != SystemCooling {
		t.Errorf("system %s → %s, want cooling → unknown", x.Prev, x.State)
	}
}

// The programmer's silence can come due on a status too: HW and CH go
// unknown at the limit, and what that changes in a heating tank (its
// source) is returned, not dropped (tanktemp's review of #36).
func TestAProgrammerSilenceOnAStatusIsSent(t *testing.T) {
	c := faultCfg()
	limit := time.Duration(float64(c.BoilerHeartbeat) * c.BoilerMissedHeartbeats)
	e := newEngine(t, c)
	e.BoilerSystem(hb(t0, boiler.On, boiler.Off))
	at := t0
	for i := 0; !at.After(t0.Add(limit)); i++ {
		e.TankState(uniform(left, at, 50))
		e.TankState(uniform(right, at, 20+float64(i)*0.5)) // gaining fast
		at = at.Add(30 * time.Second)
	}
	if s := e.State().Tanks[1]; s.State != thermal.StateHeating || s.HeatSource == nil || *s.HeatSource != thermal.SourceHW {
		t.Fatalf("right %s from %v, want heating from hw", s.State, s.HeatSource)
	}
	ev := e.Status(heartbeat(t0.Add(limit + time.Second)))
	if b := e.State().Boiler; b.HW != nil || b.CH != nil {
		t.Fatalf("after the status: hw %s ch %s, want unknown", boolStr(b.HW), boolStr(b.CH))
	}
	var hw []Event
	for _, x := range ofType(ev, EventTankStateChanged) {
		if x.Tank.DeviceID == right {
			hw = append(hw, x)
		}
	}
	if len(hw) != 1 || !hw[0].At.Equal(t0.Add(limit)) || hw[0].Tank.Source != nil {
		t.Errorf("right's tank_state_changed %+v, want one at the limit, %v, with no source (events %v)", hw, t0.Add(limit), ev)
	}
}

// tanktemp's last will has no timestamp: it says tanktemp is offline and
// moves no time, so it ends nothing and makes nothing stale.
func TestATanktempLastWillMovesNoTime(t *testing.T) {
	e := newEngine(t, faultCfg())
	if ev := e.Status(tanktemp.Status{Online: false, Event: tanktemp.EventLWT}); len(ev) != 0 {
		t.Errorf("a last will before any input returned %v", ev)
	}
	end := t0.Add(10 * time.Minute)
	sweepEvery(t, e, t0, end, 60, hot)
	before := e.State()
	if ev := e.Status(tanktemp.Status{Online: false, Event: tanktemp.EventLWT}); len(ev) != 0 {
		t.Errorf("a last will returned %v", ev)
	}
	s := e.State()
	if !s.At.Equal(before.At) || s.System != before.System {
		t.Errorf("after the last will: at %v system %s, want %v %s", s.At, s.System, before.At, before.System)
	}
	if s.Tanktemp.Online == nil || *s.Tanktemp.Online {
		t.Errorf("tanktemp online %v, want false", s.Tanktemp.Online)
	}
}
