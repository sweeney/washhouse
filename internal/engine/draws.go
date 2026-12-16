package engine

import (
	"slices"

	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/meter"
)

// The draw pipeline: the meter's events to the tanks, thermal and the
// attributor, and the attributor's results to draw_ended and draw_balanced.

// meterEvents passes the meter consumer's events on: draws to the tracker
// and the attributor, and out as the engine's events.
func (e *Engine) meterEvents(out []Event, ev []meter.Event) []Event {
	for _, x := range ev {
		e.startAndAdvanceTo(x.At)
		switch x.Type {
		case meter.EventDrawStarted, meter.EventDrawUpdated:
			out = append(out, Event{Type: EventType(x.Type), At: x.At, Draw: activeOf(*x.Draw)})
			if x.Type == meter.EventDrawStarted {
				e.drawStarts(*x.Draw)
				out = e.thermalEvents(out, e.thermal.MeteredDraw(x.At, true))
			}
			out = e.attributions(out, e.attr.Meter(x))
		case meter.EventDrawEnded:
			e.outlet.ended(x.Draw.End)
			for _, slot := range e.tanks {
				slot.model.Flow(false, x.Draw.End)
			}
			e.held = append(e.held, *x.Draw)
			out = e.thermalEvents(out, e.thermal.MeteredDraw(x.At, false))
			out = e.attributions(out, e.attr.Meter(x))
		case meter.EventContinuousFlowStarted, meter.EventContinuousFlowEnded:
			f := flowOf(*x.Flow)
			out = append(out, Event{Type: EventType(x.Type), At: x.At, Flow: &f})
		}
	}
	return out
}

// attributions turns the attributor's results into draw_ended and
// draw_balanced, at the event time that completed them, and keeps them in
// the ring. draw_ended releases the draw the state held as active.
func (e *Engine) attributions(out []Event, rs []draw.Result) []Event {
	for _, r := range rs {
		switch r.Stage {
		case draw.StageEnded:
			d := endedOf(r.Draw)
			e.held = slices.DeleteFunc(e.held, func(h meter.Draw) bool { return h.ID == d.DrawID })
			e.recent.ended(d)
			out = append(out, Event{Type: EventDrawEnded, At: e.now, Ended: &d})
		case draw.StageBalanced:
			e.learnOutlet(r)
			b := balancedOf(r.Attribution)
			e.recent.balanced(b)
			out = append(out, Event{Type: EventDrawBalanced, At: e.now, Balanced: &b})
		}
	}
	return out
}

// drawStarts tells each tank water is flowing, and keeps the outlets'
// resting readings if the draw followed a rest (outletLearner.rested).
func (e *Engine) drawStarts(d meter.Draw) {
	rested := e.outlet.rested(d.Start, e.started)
	for id, slot := range e.tanks {
		slot.model.Flow(true, e.outlet.lastDrawEnd)
		if o := slot.last.Outlet(); rested && slot.ok && o != nil {
			e.outlet.keep(d.ID, id, *o)
		}
	}
}

// learnOutlet teaches each tank what a balanced draw says of its outlet
// under-read (outletLearner.learn).
func (e *Engine) learnOutlet(r draw.Result) {
	for id, k := range e.outlet.learn(r, e.est.ColdFeedC()) {
		if slot := e.tanks[id]; slot != nil {
			slot.model.LearnOutletUnderread(k)
		}
	}
}
