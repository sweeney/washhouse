package engine

import (
	"slices"
	"testing"
	"time"
)

// low_hot_water's latch: unknown until judged; set below the level; once
// set, cleared only above the level plus the margin. A partial total
// that clears both clears it; one that doesn't leaves it held.
func TestLowLatch(t *testing.T) {
	l := newLowLatch(30, 10)
	if l.value() != nil {
		t.Fatal("judged before any total")
	}
	steps := []struct {
		partial bool
		u       float64
		want    bool
	}{
		{false, 31, false},
		{false, 29.9, true},
		{false, 39, true},   // inside the margin: held
		{false, 40, true},   // at level + margin: held
		{true, 35, true},    // a partial inside: held
		{true, 40.1, false}, // a partial clear of both: cleared
		{false, 29, true},
		{false, 40.1, false},
		{false, 35, false}, // inside the margin, from clear: stays clear
	}
	for i, s := range steps {
		if s.partial {
			l.judgePartial(s.u)
		} else {
			l.judge(s.u)
		}
		if v := l.value(); v == nil || *v != s.want {
			t.Fatalf("step %d (%+v): %v", i, s, v)
		}
	}
	v := l.value()
	*v = true
	if *l.value() {
		t.Error("value shares the latch")
	}
	if !l.enough(40.1) || l.enough(40) {
		t.Error("enough is above level + margin")
	}
}

// low_hot_water sets when the system's usable_l40_low falls below
// LowHotWaterLitres (not at it), and clears only when it rises above
// LowHotWaterLitres + LowHotWaterClearMarginLitres (not at it), holding its value in
// between.
func TestLowHotWaterHysteresis(t *testing.T) {
	uLow, uMid, uHigh := systemUsable(t, rightLow), systemUsable(t, rightMid), systemUsable(t, rightHigh)
	t.Logf("system usable_l40_low: %.2f, %.2f, %.2f L", uLow, uMid, uHigh)
	if !(uLow < uMid && uMid < uHigh) {
		t.Fatalf("fixture: %.2f, %.2f, %.2f should rise", uLow, uMid, uHigh)
	}
	const eps = 1e-6
	run := func(l, margin float64, rights ...[5]float64) []string {
		cfg := planConfig()
		cfg.LowHotWaterLitres, cfg.LowHotWaterClearMarginLitres = l, margin
		e := newEngine(t, cfg)
		var out []string
		for i, r := range rights {
			lowFeed(t, e, t0.Add(time.Duration(i)*30*time.Second), r)
			out = append(out, boolStr(e.State().LowHotWater))
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		l, m   float64
		rights [][5]float64
		want   []string
	}{
		{"sets just below", uLow + eps, 0, [][5]float64{rightLow}, []string{"on"}},
		{"not at the threshold", uLow, 0, [][5]float64{rightLow}, []string{"off"}},
		{"holds inside the margin", uLow + eps, uMid - uLow, [][5]float64{rightLow, rightMid}, []string{"on", "on"}},
		{"holds at the clear level", uLow + eps, uHigh - uLow - eps, [][5]float64{rightLow, rightHigh}, []string{"on", "on"}},
		{"clears just above", uLow + eps, uHigh - uLow - 3*eps, [][5]float64{rightLow, rightHigh}, []string{"on", "off"}},
		{"off stays off inside the margin", uLow - eps, uHigh, [][5]float64{rightMid, rightLow}, []string{"off", "off"}},
		{"sets again after clearing", uMid + eps, 0, [][5]float64{rightLow, rightHigh, rightLow}, []string{"on", "off", "on"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.l, tc.m, tc.rights...); !slices.Equal(got, tc.want) {
				t.Errorf("low %v, want %v", got, tc.want)
			}
		})
	}
}

// Unknown while a tank's estimate is (stale), and the held value comes
// back when it is known again: a value inside the margin after the gap
// keeps what was set before it.
func TestLowHotWaterUnknownHolds(t *testing.T) {
	uLow, uMid := systemUsable(t, rightLow), systemUsable(t, rightMid)
	cfg := planConfig()
	cfg.LowHotWaterLitres, cfg.LowHotWaterClearMarginLitres = uLow+1e-6, uMid-uLow+1
	e := newEngine(t, cfg)
	lowFeed(t, e, t0, rightLow)
	if got := boolStr(e.State().LowHotWater); got != "on" {
		t.Fatalf("low %s, want on", got)
	}
	e.Tick(t0.Add(e.thermal.StaleAfter() + time.Second))
	if s := e.State(); s.LowHotWater != nil || s.UsableL40Low != nil {
		t.Fatalf("stale: low %s usable %s, want unknown", boolStr(s.LowHotWater), fm(s.UsableL40Low, "%.1f"))
	}
	lowFeed(t, e, t0.Add(e.thermal.StaleAfter()+time.Minute), rightMid)
	if got := boolStr(e.State().LowHotWater); got != "on" {
		t.Errorf("known again inside the margin: low %s, want the held on", got)
	}
}
