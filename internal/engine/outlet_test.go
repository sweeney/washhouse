package engine

import (
	"math"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/meter"
)

// rested gives e a sweep of each tank (the left's outlet at 55 °C, the
// right's at 41) and a draw starting HeatLossQuiet after them, so it followed a
// rest; it returns the draw.
func rested(t *testing.T, e *Engine, litres float64) meter.Draw {
	t.Helper()
	lowFeed(t, e, t0, rightLow)
	start := t0.Add(e.thermal.HeatLossQuiet())
	d := meter.Draw{ID: "d1", Start: start, End: start.Add(time.Minute), Litres: litres}
	if litres >= 2 {
		x := 6.0
		d.FlowLPerMin = &x
	}
	return d
}

// balanced is d balanced with the left outlet peaking at 63 °C and the
// right's at 47, half the litres from each, masked by a reheat or not.
func balanced(d meter.Draw, masked bool) draw.Result {
	l, r, half := 63.0, 47.0, d.Litres/2
	return draw.Result{Stage: draw.StageBalanced, Draw: d, Attribution: draw.Attribution{
		MaskedByReheat: masked,
		Tanks: []draw.TankAttribution{{DeviceID: left, OutletPeakC: &l, Litres: &half},
			{DeviceID: right, OutletPeakC: &r, Litres: &half}},
	}}
}

// topAfter is each tank's estimate top, an hour after d ended, at rest.
func topAfter(t *testing.T, e *Engine, d meter.Draw) (lt, rt float64) {
	t.Helper()
	for _, slot := range e.tanks {
		slot.model.Flow(false, d.End)
	}
	lowFeed(t, e, d.End.Add(e.thermal.HeatLossQuiet()+time.Minute), rightLow)
	return e.tanks[left].last.Estimate.TopC, e.tanks[right].last.Estimate.TopC
}

// A rested, flowing, unmasked draw teaches each tank its under-read (the
// reading at rest just before, 55 and 41, below the peak, 63 and 47: 8/53
// and 6/37 of the way to the 10 °C feed), which the median takes with the
// prior (planConfig's 0.16 and 0.17); a reheat-masked draw, a one-litre
// one, or one that didn't follow a rest teaches nothing, and the prior
// holds.
func TestOutletOffsetLearning(t *testing.T) {
	priorL, priorR := withK(55, 0.16), withK(41, 0.17)
	learnL, learnR := withK(55, (0.16+8.0/53)/2), withK(41, (0.17+6.0/37)/2)
	cases := []struct {
		name         string
		litres       float64
		masked       bool
		restless     bool
		wantL, wantR float64
	}{
		{"rested, flowing, unmasked", 6, false, false, learnL, learnR},
		{"masked by a reheat", 6, true, false, priorL, priorR},
		{"one litre", 1, false, false, priorL, priorR},
		{"no rest before it", 6, false, true, priorL, priorR},
	}
	for _, c := range cases {
		e := newEngine(t, planConfig())
		d := rested(t, e, c.litres)
		if c.restless {
			e.outlet.lastDrawEnd = d.Start.Add(-time.Minute)
		}
		e.drawStarts(d)
		e.learnOutlet(balanced(d, c.masked))
		if l, r := topAfter(t, e, d); math.Abs(l-c.wantL) > 1e-9 || math.Abs(r-c.wantR) > 1e-9 {
			t.Errorf("%s: tops %v / %v °C, want %v / %v", c.name, l, r, c.wantL, c.wantR)
		}
	}
}

// While water flows the outlet reads true, so no offset is added.
func TestOutletOffsetNotWhileFlowing(t *testing.T) {
	e := newEngine(t, planConfig())
	d := rested(t, e, 6)
	e.drawStarts(d)
	e.learnOutlet(balanced(d, false))
	// The first draw ended, as the meter's draw_ended tells the engine.
	e.outlet.lastDrawEnd = d.End
	for _, slot := range e.tanks {
		slot.model.Flow(false, d.End)
	}
	e.drawStarts(meter.Draw{ID: "d2", Start: d.End.Add(2 * time.Hour)})
	lowFeed(t, e, d.End.Add(2*time.Hour+time.Second), rightLow)
	if l, r := e.tanks[left].last.Estimate.TopC, e.tanks[right].last.Estimate.TopC; l != 55 || r != 41 {
		t.Errorf("tops while flowing %v / %v °C, want the raw 55 / 41", l, r)
	}
}

// withK is an outlet reading read corrected by under-read k (cold feed 10).
func withK(read, k float64) float64 { return read + k/(1-k)*(read-10) }
