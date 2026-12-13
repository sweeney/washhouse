package engine

import (
	"time"

	"github.com/sweeney/washhouse/internal/draw"
)

// outletLearnLitres: a tank teaches its outlet under-read only from a draw it
// gave at least this much of itself. Two litres is what a flow needs (the
// meter's); a tank the other supplies sees too little through its own
// outlet to bring the dome water past the probe (tanktemp's review of #12:
// the cool right tank showed 1.1 and 1.5 °C).
const outletLearnLitres = 2.0

// outletLearner learns the outlet probes' heat-sink offset: when the last
// draw ended, and each draw's outlet readings at rest just before it
// started, by draw then tank, kept only for a draw that followed a rest.
type outletLearner struct {
	lastDrawEnd time.Time
	rest        map[string]map[string]float64
	quiet       time.Duration // how long without a draw is a rest: the thermal HeatLossQuiet
}

func newOutletLearner(quiet time.Duration) outletLearner { return outletLearner{quiet: quiet} }

// rested says whether a draw starting at start followed a rest: no draw
// for quiet, counted from the last draw's end, or before one from started,
// the engine's start (what came before is unknown).
func (o *outletLearner) rested(start, started time.Time) bool {
	since := o.lastDrawEnd
	if since.IsZero() {
		since = started
	}
	return start.Sub(since) >= o.quiet
}

// keep keeps tank's outlet reading at rest just before draw started.
func (o *outletLearner) keep(drawID, tank string, c float64) {
	if o.rest == nil {
		o.rest = map[string]map[string]float64{}
	}
	if o.rest[drawID] == nil {
		o.rest[drawID] = map[string]float64{}
	}
	o.rest[drawID][tank] = c
}

// ended notes a draw's end.
func (o *outletLearner) ended(at time.Time) { o.lastDrawEnd = at }

// learn is what a balanced draw teaches, by tank: how far each tank's
// outlet reading at rest just before the draw sat below its peak during
// it (the same water, still and flowing), as a fraction of the peak's
// height above the cold feed, if the tank itself gave outletLearnLitres.
// A tank's litres are absent when its share is withheld (a reheat masked
// the draw, or HW was unknown), so those teach nothing either. The draw's
// rest readings are used once.
func (o *outletLearner) learn(r draw.Result, coldC float64) map[string]float64 {
	rest := o.rest[r.Draw.ID]
	delete(o.rest, r.Draw.ID)
	if rest == nil || r.Attribution.MaskedByReheat {
		return nil
	}
	out := map[string]float64{}
	for _, ta := range r.Attribution.Tanks {
		pre, ok := rest[ta.DeviceID]
		if ok && ta.OutletPeakC != nil && ta.Litres != nil && *ta.Litres >= outletLearnLitres {
			if peak := *ta.OutletPeakC; peak > pre && peak > coldC {
				out[ta.DeviceID] = (peak - pre) / (peak - coldC)
			}
		}
	}
	return out
}
