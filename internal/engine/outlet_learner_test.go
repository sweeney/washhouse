package engine

import (
	"math"
	"testing"
	"time"

	"github.com/sweeney/washhouse/internal/draw"
	"github.com/sweeney/washhouse/internal/meter"
)

// A draw follows a rest when no draw ended within quiet before it starts,
// or, before any draw, the engine started at least quiet before it.
func TestOutletLearnerRested(t *testing.T) {
	t0 := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	o := newOutletLearner(time.Hour)
	if !o.rested(t0.Add(time.Hour), t0) || o.rested(t0.Add(59*time.Minute), t0) {
		t.Error("from the start")
	}
	o.ended(t0.Add(2 * time.Hour))
	if !o.rested(t0.Add(3*time.Hour), t0) || o.rested(t0.Add(179*time.Minute), t0) {
		t.Error("from the last draw's end")
	}
}

// A balanced draw that followed a rest teaches each tank that gave at
// least outletLearnLitres (peak − rest)/(peak − cold); a masked draw, a
// tank short of the litres, or a peak no warmer than the rest teaches
// nothing; and a draw's rest is used once.
func TestOutletLearnerLearn(t *testing.T) {
	o := newOutletLearner(time.Hour)
	o.keep("d1", "a", 40)
	o.keep("d1", "b", 40)
	o.keep("d1", "c", 50)
	f := func(v float64) *float64 { return &v }
	r := draw.Result{Draw: meter.Draw{ID: "d1"}, Attribution: draw.Attribution{Tanks: []draw.TankAttribution{
		{DeviceID: "a", OutletPeakC: f(50), Litres: f(outletLearnLitres)},
		{DeviceID: "b", OutletPeakC: f(50), Litres: f(outletLearnLitres - 0.1)},
		{DeviceID: "c", OutletPeakC: f(50), Litres: f(10)},
	}}}
	got := o.learn(r, 10)
	if len(got) != 1 || math.Abs(got["a"]-0.25) > 1e-12 {
		t.Errorf("learned %v, want a 0.25 only", got)
	}
	if again := o.learn(r, 10); len(again) != 0 {
		t.Errorf("learned twice: %v", again)
	}
	o.keep("d2", "a", 40)
	r.Draw.ID, r.Attribution.MaskedByReheat = "d2", true
	if got := o.learn(r, 10); len(got) != 0 {
		t.Errorf("masked: %v", got)
	}
}
