package engine

import (
	"maps"
	"math"
	"time"

	"github.com/sweeney/washhouse/internal/thermal"
)

// The judgements finishInput makes at the end of every input, at event time.

// standing says whether slot is estimated at event time, or blind, since
// when it would have become so, and why. A tank never heard from is blind
// only once Thermal.StaleAfter has passed since the engine's first input:
// at a start it is only not heard from yet.
func (e *Engine) standing(slot *tankRecord) blindness {
	stale := e.thermal.StaleAfter()
	b := blindness{blind: true}
	switch {
	case e.estimated(slot):
		return blindness{estimated: true}
	case !slot.seen:
		if e.started.IsZero() || e.now.Sub(e.started) <= stale {
			return blindness{}
		}
		b.since, b.reason = e.started.Add(stale), FaultStale
	case e.now.Sub(slot.last.At) > stale:
		b.since, b.reason = slot.last.At.Add(stale), FaultStale
	default:
		b.since, b.reason = slot.last.At, FaultProbes // refused: too few usable probes
	}
	if b.reason == FaultStale && e.tanktemp.Online != nil && !*e.tanktemp.Online {
		b.reason = FaultTanktempOffline
	}
	return b
}

// updateFaults follows each tank's blind spell (faultSpell.judge) and
// appends its tank_lost or tank_restored.
func (e *Engine) updateFaults(out []Event) []Event {
	d := faultDelays{after: e.cfg.TankFaultAfter, restoreAfter: e.cfg.TankRestoreAfter}
	for _, id := range e.order {
		slot := e.tanks[id]
		b := e.standing(slot)
		c := slot.spell.judge(e.now, b, slot.last.At, d)
		switch {
		case c.lost:
			errs := maps.Clone(slot.errs)
			if errs == nil {
				errs = map[string]int{}
			}
			out = append(out, Event{Type: EventTankLost, At: e.now, Lost: &TankLost{DeviceID: id, Reason: b.reason,
				Errors: errs, Since: c.since}})
		case c.restored:
			out = append(out, Event{Type: EventTankRestored, At: e.now, Restored: &TankRestored{DeviceID: id,
				LostSince: c.since, Duration: c.duration}})
		}
	}
	return out
}

// updateLowHotWater updates low_hot_water's held value from the system's
// usable_l40_low, with hysteresis; while that is unknown the value is held.
func (e *Engine) updateLowHotWater() {
	if sys, ok := e.system(); ok {
		e.low.judge(sys.usableL40Low)
	} else if p := e.partial(); p != nil {
		e.low.judgePartial(p.UsableL40Low)
	}
}

// updateSystemState judges the system state at event time (systemJudge) and
// appends its change. drawing is the meter's: while State has an active
// draw. The rest come from each tank's held judgement
// (thermal.Status.Judgement), which a draw and its settle don't hide, so
// the minute after draw_ended isn't unknown; a tank not estimated now
// counts as unknown whatever its judgement.
func (e *Engine) updateSystemState(out []Event) []Event {
	in := systemInputs{cooling: true, settled: true, warmest: math.Inf(-1)}
	for _, id := range e.order {
		slot := e.tanks[id]
		j := thermal.StateUnknown
		st, ok := e.thermal.Tank(id)
		if ok && e.estimated(slot) {
			j = st.Judgement
		}
		in.heating = in.heating || j == thermal.StateHeating
		in.cooling = in.cooling && j == thermal.StateCooling
		in.settled = in.settled && ok && st.PowerKW != nil
		if j != thermal.StateUnknown {
			in.warmest = math.Max(in.warmest, slot.last.Estimate.MeanC)
		}
	}
	in.room, in.roomOK = e.SmoothedRoom()
	if d := e.activeDraw(); d != nil {
		in.drawing, in.drawStart = true, d.StartedAt
	}
	if c, ok := e.sys.judge(e.now, in); ok {
		out = append(out, Event{Type: EventSystemStateChanged, At: c.Since, System: &c})
	}
	return out
}

// sweepPending says whether State should wait for the rest of the sweep
// the latest input was part of (sweepGroup.pending).
func (e *Engine) sweepPending() bool {
	var heard []time.Time
	for _, slot := range e.tanks {
		if slot.seen { // never heard: nothing to wait for
			heard = append(heard, slot.last.At)
		}
	}
	return e.sweep.pending(e.now, heard)
}
