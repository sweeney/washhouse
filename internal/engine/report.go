package engine

import (
	"github.com/sweeney/common/wire/boiler"
	"github.com/sweeney/washhouse/internal/tank"
	"github.com/sweeney/washhouse/internal/thermal"
)

// What the engine reports: State, each tank's part of it, and the totals.

// State reports the system as of the latest input.
func (e *Engine) State() State {
	s := State{At: e.now, Tanktemp: e.tanktemp, SweepPending: e.sweepPending()}
	for _, id := range e.order {
		s.Tanks = append(s.Tanks, e.tankState(id))
	}
	if sys, ok := e.system(); ok {
		s.StoredKWh, s.UsableL40, s.UsableL40Low = &sys.storedKWh, &sys.usableL40, &sys.usableL40Low
		s.LowHotWater = e.low.value() // judged at the end of every input
	} else if p := e.partial(); p != nil {
		s.Partial = p
		if e.low.enough(p.UsableL40Low) {
			low := false
			s.LowHotWater = &low
		}
	}
	s.Boiler = Boiler{HW: switchOf(e.prog.hw), CH: switchOf(e.prog.ch)}
	if c, ok := e.room.latest(e.now, e.thermal.AmbientStale()); ok {
		s.AmbientC = &c
	}
	s.ActiveDraw = e.activeDraw()
	s.System = e.sys.state
	if !e.sys.since.IsZero() {
		since := e.sys.since
		s.SystemSince = &since
	}
	if e.meterSeen {
		at, n, since, l := e.meterAt, e.meterCount, e.countingSince, e.meter.Health().Litres
		s.Meter = MeterState{Count: &n, CountingSince: &since, Litres: &l}
		if !at.IsZero() {
			s.Meter.At = &at
		}
		if f, ok := e.meter.Flow(); ok {
			x := flowOf(f)
			s.Meter.ContinuousFlow = &x
		}
	}
	return s
}

// systemTotals is the system's stored energy and usable litres.
type systemTotals struct {
	storedKWh, usableL40, usableL40Low float64
}

// system is the totals, if every tank's estimate is known: the stored
// energy and the usable litres, each the tanks' summed. The usable litres
// are summed, not drawn at a fixed split: the owner's experience is that
// with one tank cold and the other hot the taps still run hot (24 Nov
// 2026), so the hot tank's water reaches the tap.
func (e *Engine) system() (systemTotals, bool) {
	var out systemTotals
	if len(e.order) == 0 {
		return out, false
	}
	for _, id := range e.order {
		slot := e.tanks[id]
		if !e.estimated(slot) {
			return out, false
		}
		est := slot.last.Estimate
		out.storedKWh += est.KWh
		out.usableL40 += est.UsableL40
		out.usableL40Low += est.UsableL40Low
	}
	return out, true
}

// partial is the estimated tanks' totals while some but not all are, and
// every one that isn't is blind (standing); nil otherwise. A tank not yet
// heard from at a start isn't missing yet, so there is no partial.
func (e *Engine) partial() *Partial {
	p := &Partial{}
	for _, id := range e.order {
		slot := e.tanks[id]
		if !e.estimated(slot) {
			if !e.standing(slot).blind {
				return nil
			}
			p.Missing = append(p.Missing, id)
			continue
		}
		est := slot.last.Estimate
		p.StoredKWh += est.KWh
		p.UsableL40 += est.UsableL40
		p.UsableL40Low += est.UsableL40Low
	}
	if len(p.Missing) == 0 || len(p.Missing) == len(e.order) {
		return nil
	}
	return p
}

// estimated says whether slot's latest sweep was estimated and isn't stale.
func (e *Engine) estimated(slot *tankRecord) bool {
	return slot.seen && slot.ok && e.now.Sub(slot.last.At) <= e.thermal.StaleAfter()
}

func (e *Engine) tankState(id string) TankState {
	slot := e.tanks[id]
	ts := TankState{DeviceID: id, State: thermal.StateUnknown}
	if st, ok := e.thermal.Tank(id); ok {
		ts.State, ts.HeatSource, ts.PowerKW = st.State, sourceOf(st.Source), st.PowerKW
		heatLoss := st.HeatLoss.WPerK
		ts.HeatLossWPerK = &heatLoss
	}
	ts.Fault, ts.LostSince = slot.spell.report(e.standing(slot), slot.errs)
	if !slot.seen {
		return ts
	}
	sw := slot.last
	at, okN, total := sw.At, sw.ProbesOK, sw.ProbesTotal
	ts.At, ts.ProbesOK, ts.ProbesTotal = &at, &okN, &total
	if !e.estimated(slot) {
		return ts
	}
	x := sw.Estimate
	ts.StoredKWh, ts.MeanC, ts.TopC = &x.KWh, &x.MeanC, &x.TopC
	ts.HotL, ts.UsableL40, ts.UsableL40Low = &x.HotL, &x.UsableL40, &x.UsableL40Low
	return ts
}

// activeDraw is State's active_draw: the running draw, or else the one the
// meter has ended whose draw_ended isn't given yet; nil when neither.
func (e *Engine) activeDraw() *ActiveDraw {
	if d, ok := e.meter.Draw(); ok {
		return activeOf(d)
	}
	if len(e.held) > 0 {
		return activeOf(e.held[0])
	}
	return nil
}

func switchOf(s boiler.Switch) *bool {
	switch s {
	case boiler.On:
		b := true
		return &b
	case boiler.Off:
		b := false
		return &b
	}
	return nil
}

// Recent returns the ended draws kept (the last RecentDraws), oldest
// first, each with its balance once given. The slice is the caller's.
func (e *Engine) Recent() []DrawRecord { return e.recent.list() }

// LastSweep returns tank id's latest estimated sweep, with its probes and
// profile.
func (e *Engine) LastSweep(id string) (tank.Sweep, bool) {
	slot := e.tanks[id]
	if slot == nil || !slot.seen || !slot.ok {
		return tank.Sweep{}, false
	}
	return slot.last, true
}
